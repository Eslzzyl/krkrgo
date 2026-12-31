package runtime

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/eslzzyl/krkrgo/internal/assets"
	"github.com/eslzzyl/krkrgo/internal/media/ffmpeg"
)

func requireFFmpegSidecar(t *testing.T) {
	t.Helper()
	if _, err := ffmpeg.DefaultLoader(); err != nil {
		t.Skipf("FFmpeg sidecar unavailable: %v", err)
	}
}

func testVideo(t *testing.T) *VideoOverlay {
	t.Helper()
	v := NewVideoOverlay()
	if err := v.SetSourceMetadata(VideoSource{Name: "memory.mpg", Format: "MPEG", Width: 2, Height: 1, FPS: 2, Frames: 4, DurationMS: 2000}); err != nil {
		t.Fatal(err)
	}
	for i := uint64(0); i < 4; i++ {
		if err := v.QueueFrame(VideoFrame{Index: i, Width: 2, Height: 1, RGBA: []byte{byte(i), 0, 0, 255, byte(i), 0, 0, 255}}); err != nil {
			t.Fatal(err)
		}
	}
	return v
}
func TestDefaultVideoOverlayComposesIntoCapturedFrame(t *testing.T) {
	services := DefaultServices()
	root := NewRootLayer(1, 3, 2)
	background := bytes.Repeat([]byte{0, 0, 255, 255}, 6)
	if err := root.SetRGBA(3, 2, background); err != nil {
		t.Fatal(err)
	}
	services.SetRoot(root)

	video := NewVideoOverlay()
	if err := video.SetSourceMetadata(VideoSource{Name: "overlay", Width: 2, Height: 1, FPS: 1, Frames: 1, DurationMS: 1000}); err != nil {
		t.Fatal(err)
	}
	if err := video.QueueFrame(VideoFrame{Index: 0, Width: 2, Height: 1, RGBA: []byte{
		255, 0, 0, 255,
		255, 255, 255, 0,
	}}); err != nil {
		t.Fatal(err)
	}
	if err := video.SetFrame(0); err != nil {
		t.Fatal(err)
	}
	if err := video.SetBounds(Rect{X: 1, Y: 0, Width: 2, Height: 2}); err != nil {
		t.Fatal(err)
	}
	if err := video.Play(); err != nil {
		t.Fatal(err)
	}
	services.Videos[1] = video

	frame, err := services.CaptureFrame()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := frame.RGBA, []byte{
		0, 0, 255, 255, 255, 0, 0, 255, 0, 0, 255, 255,
		0, 0, 255, 255, 255, 0, 0, 255, 0, 0, 255, 255,
	}; !bytes.Equal(got, want) {
		t.Fatalf("overlay-composed frame = %v, want %v", got, want)
	}

	video.SetVisible(false)
	hidden, err := services.CaptureFrame()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(hidden.RGBA, background) {
		t.Fatalf("hidden overlay frame = %v, want background %v", hidden.RGBA, background)
	}
}

func TestRenderPlanIncludesDynamicVideoOverlayAfterLayerTree(t *testing.T) {
	services := DefaultServices()
	root := NewRootLayer(1, 1, 1)
	services.SetRoot(root)
	video := NewVideoOverlay()
	if err := video.SetSourceMetadata(VideoSource{Name: "plan-overlay", Width: 1, Height: 1, FPS: 1, Frames: 2, DurationMS: 2000}); err != nil {
		t.Fatal(err)
	}
	for i, color := range [][]byte{{255, 0, 0, 255}, {0, 255, 0, 255}} {
		if err := video.QueueFrame(VideoFrame{Index: uint64(i), Width: 1, Height: 1, RGBA: color}); err != nil {
			t.Fatal(err)
		}
	}
	if err := video.SetFrame(0); err != nil {
		t.Fatal(err)
	}
	if err := video.Play(); err != nil {
		t.Fatal(err)
	}
	services.Videos[1] = video

	first, err := services.CaptureRenderPlan()
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Nodes) != 2 || first.Nodes[1].VideoOverlay != true ||
		first.Nodes[0].ChildCount != 1 || first.ChildIndices[first.Nodes[0].ChildStart] != 1 {
		t.Fatalf("video overlay plan = %#v, want final root child", first)
	}
	firstHash := first.StateHash
	if err := video.SetFrame(1); err != nil {
		t.Fatal(err)
	}
	second, err := services.CaptureRenderPlan()
	if err != nil {
		t.Fatal(err)
	}
	if second.StateHash == firstHash || second.Nodes[1].RGBA[1] != 255 {
		t.Fatalf("updated video plan hash/pixels = %x / %v, previous hash %x", second.StateHash, second.Nodes[1].RGBA, firstHash)
	}
	video.SetVisible(false)
	hidden, err := services.CaptureRenderPlan()
	if err != nil {
		t.Fatal(err)
	}
	if len(hidden.Nodes) != 1 || hidden.Nodes[0].ChildCount != 0 {
		t.Fatalf("hidden video plan nodes = %d with root children %d", len(hidden.Nodes), hidden.Nodes[0].ChildCount)
	}
}

func TestVideoSidecarUnavailableSkipsOpenAndTransport(t *testing.T) {
	v := NewVideoOverlay()
	if err := v.failOpen("movies/logo.wmv", ffmpeg.ErrUnavailable); err != nil {
		t.Fatalf("open with missing sidecar = %v; want nil", err)
	}
	if _, ok := v.Source(); ok {
		t.Fatal("skipped open installed a source")
	}
	calls := map[string]func() error{
		"play":    v.Play,
		"pause":   v.Pause,
		"stop":    v.Stop,
		"prepare": v.Prepare,
		"seek":    func() error { return v.Seek(500) },
	}
	for name, call := range calls {
		if err := call(); err != nil {
			t.Fatalf("%s on skipped sidecar = %v; want nil", name, err)
		}
	}
	if err := v.Advance(100); err != nil {
		t.Fatalf("advance on skipped sidecar = %v; want nil", err)
	}
}

func TestVideoPropertiesAndLayerAssociation(t *testing.T) {
	v := testVideo(t)
	if err := v.SetRate(0); err == nil {
		t.Fatal("zero rate accepted")
	}
	if err := v.SetRate(2); err != nil {
		t.Fatal(err)
	}
	if err := v.SetVolume(100001); err == nil {
		t.Fatal("invalid volume accepted")
	}
	if err := v.SetBalance(-100001); err == nil {
		t.Fatal("invalid balance accepted")
	}
	layer := NewLayer(7)
	if err := v.SetLayer(0, layer); err != nil {
		t.Fatal(err)
	}
	if err := v.SetFrame(1); err != nil {
		t.Fatal(err)
	}
	if got := layer.RGBA[0]; got != 1 {
		t.Fatalf("layer frame pixel = %d", got)
	}
	if layer.Bounds.Width != 2 || layer.Bounds.Height != 1 {
		t.Fatalf("layer bounds = %+v", layer.Bounds)
	}
	v.SetVisible(false)
	if layer.Visible {
		t.Fatal("layer remained visible")
	}
}

func TestVideoClockEventsAndEOF(t *testing.T) {
	v := testVideo(t)
	initial := v.Events()
	if len(initial) != 1 || initial[0].Kind != "status" || initial[0].Status != VideoStopped {
		t.Fatalf("initial events = %+v", initial)
	}
	if err := v.Play(); err != nil {
		t.Fatal(err)
	}
	if err := v.Advance(0); err != nil {
		t.Fatal(err)
	}
	if err := v.Advance(500); err != nil {
		t.Fatal(err)
	}
	if v.Frame() != 1 || v.Position() != 500 {
		t.Fatalf("clock state frame=%d position=%d", v.Frame(), v.Position())
	}
	events := v.Events()
	if len(events) != 2 || events[0].Kind != "status" || events[0].Status != VideoPlaying || events[1].Kind != "frame" || events[1].Frame != 1 {
		t.Fatalf("events = %+v", events)
	}
	if err := v.Advance(2500); err != nil {
		t.Fatal(err)
	}
	if v.Status() != VideoStopped || v.Position() != 2500 || v.Frame() != 3 {
		t.Fatalf("EOF state frame=%d position=%d status=%q", v.Frame(), v.Position(), v.Status())
	}
	eofEvents := v.Events()
	if len(eofEvents) != 2 || eofEvents[0].Kind != "frame" || eofEvents[0].Frame != 3 || eofEvents[1].Kind != "status" || eofEvents[1].Status != VideoStopped {
		t.Fatalf("EOF events = %+v", eofEvents)
	}
	if err := v.Advance(2000); !errors.Is(err, ErrClockBackwards) {
		t.Fatalf("backward clock = %v", err)
	}
}

func TestVideoLoopSegmentSeekAndPeriodOrdering(t *testing.T) {
	v := testVideo(t)
	v.Events()
	if err := v.SetSegmentLoop(1, 3); err != nil {
		t.Fatal(err)
	}
	if err := v.Play(); err != nil {
		t.Fatal(err)
	}
	if err := v.Advance(0); err != nil {
		t.Fatal(err)
	}
	if err := v.Advance(2000); err != nil {
		t.Fatal(err)
	}
	if v.Frame() != 2 || v.Position() != 1000 || v.Status() != VideoPlaying {
		t.Fatalf("segment state frame=%d position=%d status=%q", v.Frame(), v.Position(), v.Status())
	}
	events := v.Events()
	if len(events) != 3 || events[0].Kind != "status" || events[0].Status != VideoPlaying || events[1].Kind != "period" || events[1].Reason != 3 || events[2].Kind != "frame" || events[2].Frame != 2 {
		t.Fatalf("segment events = %+v", events)
	}
	v.CancelSegmentLoop()
	v.SetLoop(true)
	if err := v.Seek(0); err != nil {
		t.Fatal(err)
	}
	if err := v.Advance(4000); err != nil {
		t.Fatal(err)
	}
	if v.Status() != VideoPlaying || v.Position() != 0 || v.Frame() != 0 {
		t.Fatalf("loop state frame=%d position=%d status=%q", v.Frame(), v.Position(), v.Status())
	}
	loopEvents := v.Events()
	if len(loopEvents) != 1 || loopEvents[0].Kind != "period" || loopEvents[0].Reason != 0 {
		t.Fatalf("loop events = %+v", loopEvents)
	}
	if err := v.SetFrame(3); err != nil {
		t.Fatal(err)
	}
	if v.Frame() != 3 {
		t.Fatal("seek frame not applied")
	}
}

func TestVideoSeekDiscardsQueuedAndMixedAudio(t *testing.T) {
	video := testVideo(t)
	mixer := NewAudioMixer()
	mixer.AddVideo(video)
	if err := video.Play(); err != nil {
		t.Fatal(err)
	}
	add := func(samples ...float32) {
		t.Helper()
		if err := video.QueueAudio(VideoAudioBlock{Channels: 1, SampleRate: OutputRate, Samples: samples}); err != nil {
			t.Fatal(err)
		}
	}
	add(0.8, 0.8, 0.8)
	if got, err := mixer.Mix(1); err != nil || len(got) != 2 || got[0] != 0.8 {
		t.Fatalf("initial PCM = %v, %v", got, err)
	}
	add(0.9, 0.9, 0.9)
	if err := video.Pause(); err != nil {
		t.Fatal(err)
	}
	if got, err := mixer.Mix(1); err != nil || len(got) != 2 || got[0] != 0 {
		t.Fatalf("paused PCM = %v, %v", got, err)
	}
	if err := video.Seek(500); err != nil {
		t.Fatal(err)
	}
	if err := video.SetRate(2); err != nil {
		t.Fatal(err)
	}
	if err := video.Play(); err != nil {
		t.Fatal(err)
	}
	add(0.1, 0.2, 0.3, 0.4)
	if got, err := mixer.Mix(2); err != nil || len(got) != 4 || got[0] != 0.1 || got[2] != 0.3 {
		t.Fatalf("PCM at 2x after seek = %v, %v; want new samples at indices 0 and 2", got, err)
	}
}

func TestVideoOpenDegradesWithoutSidecar(t *testing.T) {
	if _, err := ffmpeg.DefaultLoader(); err == nil {
		t.Skip("FFmpeg sidecar is available")
	}
	v := NewVideoOverlay()
	if err := v.Open("movies/clip.wmv", []byte("not an ASF stream")); err != nil {
		t.Fatalf("open without sidecar = %v; want nil", err)
	}
	if _, ok := v.Source(); ok {
		t.Fatal("degraded open installed a source")
	}
	if err := v.Play(); err != nil {
		t.Fatalf("play after degraded open = %v; want nil", err)
	}
}

func TestVideoFFmpegMPEGOpen(t *testing.T) {
	requireFFmpegSidecar(t)
	v := NewVideoOverlay()
	if err := v.Open("movies/intro.mpg", runtimeMPEGFixture()); err != nil {
		t.Fatalf("open MPEG through FFmpeg: %v", err)
	}
	source, ok := v.Source()
	if !ok || source.Format != "FFmpeg" || source.Width != 16 || source.Height != 16 || source.Frames != 1 {
		t.Fatalf("MPEG source = %+v ok=%t", source, ok)
	}
	frame, ok := v.CurrentFrame()
	if !ok || frame.Width != 16 || frame.Height != 16 || len(frame.RGBA) != 16*16*4 {
		t.Fatalf("MPEG frame = %+v ok=%t", frame, ok)
	}
}

func TestVideoFFmpegDecodedTimeline(t *testing.T) {
	path := os.Getenv("KRKRGO_VIDEO_CLOCK_FIXTURE")
	if path == "" {
		t.Skip("requires the synthetic 10 fps MPEG-TS clock fixture")
	}
	requireFFmpegSidecar(t)
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	video := NewVideoOverlay()
	defer video.Close()
	if err := video.Open("clock.ts", data); err != nil {
		t.Fatal(err)
	}
	source, _ := video.Source()
	if source.FPS != 10 || !source.HasAudio || source.DurationMS < 1000 {
		t.Fatalf("unexpected test stream: %+v", source)
	}
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	frameAt := func(position uint64) VideoFrame {
		t.Helper()
		frame, ok := video.CurrentFrame()
		if !ok || frame.PTSMS > position || position-frame.PTSMS >= 100 || video.Frame() != frame.Index {
			t.Fatalf("position %d: frame %d at %d ms, current=%t", position, video.Frame(), frame.PTSMS, ok)
		}
		return frame
	}
	check(video.Play())
	check(video.Advance(0))
	check(video.Advance(740))
	frameAt(740)
	check(video.Seek(400))
	frameAt(400)
	check(video.SetSegmentLoop(2, 5))
	video.Events()
	check(video.Advance(940))
	if video.Position() != 300 {
		t.Fatalf("segment loop position = %d, want 300", video.Position())
	}
	frameAt(300)
	if events := video.Events(); len(events) != 2 || events[0].Kind != "period" || events[0].Reason != 3 || events[1].Kind != "frame" {
		t.Fatalf("segment loop events = %+v", events)
	}
	if pcm := video.AudioBlocks(); len(pcm) == 0 || pcm[0].StartMS < 300 {
		t.Fatalf("segment loop retained PCM from the previous position, or produced none")
	}
	video.CancelSegmentLoop()
	video.SetLoop(true)
	check(video.Seek(source.DurationMS - 100))
	video.Events()
	check(video.Advance(1120))
	if video.Position() != 80 {
		t.Fatalf("whole loop position = %d, want 80", video.Position())
	}
	frameAt(80)
	if events := video.Events(); len(events) != 2 || events[0].Kind != "period" || events[0].Reason != 0 || events[1].Kind != "frame" {
		t.Fatalf("whole loop events = %+v", events)
	}
	video.SetLoop(false)
	check(video.Pause())
	check(video.Advance(1220))
	if video.Position() != 80 {
		t.Fatalf("paused position changed to %d", video.Position())
	}
	check(video.SetRate(2))
	check(video.Play())
	check(video.Advance(1320))
	if video.Position() != 280 {
		t.Fatalf("position at double speed = %d, want 280", video.Position())
	}
	frameAt(280)
	video.Events()
	check(video.Advance(1320 + source.DurationMS))
	if events := video.Events(); len(events) != 2 || events[0].Kind != "frame" || events[1].Kind != "status" || events[1].Status != VideoStopped {
		t.Fatalf("EOF events = %+v", events)
	}
}

func runtimeMPEGFixture() []byte {
	sequence := []byte{0, 0, 1, 0xb3, 0x01, 0x00, 0x10, 0x32, 0, 0, 0x20, 0}
	picture := []byte{0, 0, 1, 0, 0, 0x08, 0, 0}
	slice := []byte{0, 0, 1, 0x01, 0x0b, 0x94, 0xa5, 0x22, 0x20}
	pesPayload := append(append(sequence, picture...), slice...)
	pts := uint64(90_000)
	stamp := [5]byte{byte(0x21 | ((pts >> 30) & 7 << 1)), byte(pts >> 22), byte(((pts>>15)&0x7f)<<1 | 1), byte(pts >> 7), byte((pts&0x7f)<<1 | 1)}
	body := append([]byte{0x80, 0x80, 5}, stamp[:]...)
	body = append(body, pesPayload...)
	pes := []byte{0, 0, 1, 0xe0, 0, 0}
	binary.BigEndian.PutUint16(pes[4:], uint16(len(body)))
	pes = append(pes, body...)
	packet := make([]byte, 188)
	packet[0], packet[1], packet[2], packet[3] = 0x47, 0x40, 0x01, 0x10
	copy(packet[4:], pes)
	for i := range packet[4+len(pes):] {
		packet[4+len(pes)+i] = 0xff
	}
	return packet
}

// heldFFmpegVideo opens the single-frame MPEG fixture, binds a layer and
// starts playback so the first publication has already happened.
func heldFFmpegVideo(t *testing.T) (*VideoOverlay, *Layer) {
	t.Helper()
	requireFFmpegSidecar(t)
	v := NewVideoOverlay()
	if err := v.Open("movies/hold.mpg", runtimeMPEGFixture()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(v.Close)
	layer := NewLayer(21)
	if err := v.SetLayer(0, layer); err != nil {
		t.Fatal(err)
	}
	if err := v.Play(); err != nil {
		t.Fatal(err)
	}
	if err := v.Advance(0); err != nil {
		t.Fatal(err)
	}
	return v, layer
}

func TestVideoFFmpegAdvanceSkipsDuplicateLayerPublication(t *testing.T) {
	v, layer := heldFFmpegVideo(t)
	if err := v.Advance(10); err != nil {
		t.Fatal(err)
	}
	pixel := layer.RGBA[0]
	layer.RGBA[0] ^= 0xff
	if err := v.Advance(20); err != nil {
		t.Fatal(err)
	}
	if layer.RGBA[0] == pixel {
		t.Fatal("Advance republished an unchanged frame to the layer")
	}
	frame, ok := v.CurrentFrame()
	if !ok || frame.Index != v.Frame() || frame.Width != 16 || len(frame.RGBA) != 16*16*4 {
		t.Fatalf("held frame = %+v ok=%t, want the frame at index %d", frame, ok, v.Frame())
	}
}

func TestVideoFFmpegLayerRebindForcesFramePublication(t *testing.T) {
	v, layer := heldFFmpegVideo(t)
	frame, _ := v.CurrentFrame()
	layer.RGBA[0] ^= 0xff
	if err := v.SetLayer(0, layer); err != nil {
		t.Fatal(err)
	}
	if layer.RGBA[0] != frame.RGBA[0] {
		t.Fatal("rebinding the same layer did not republish the held frame")
	}
	second := NewLayer(22)
	if err := v.SetLayer(0, second); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(second.RGBA, frame.RGBA) {
		t.Fatal("newly bound layer did not receive the held frame")
	}
}

func TestVideoFFmpegSeekAndSetFrameForceFramePublication(t *testing.T) {
	v, layer := heldFFmpegVideo(t)
	frame, _ := v.CurrentFrame()
	layer.RGBA[0] ^= 0xff
	if err := v.Seek(0); err != nil {
		t.Fatal(err)
	}
	if layer.RGBA[0] != frame.RGBA[0] {
		t.Fatal("Seek did not republish the frame to the layer")
	}
	layer.RGBA[0] ^= 0xff
	if err := v.SetFrame(0); err != nil {
		t.Fatal(err)
	}
	if layer.RGBA[0] != frame.RGBA[0] {
		t.Fatal("SetFrame did not republish the frame to the layer")
	}
}

func TestVideoLayerRebindRepublishesSoftwareFrame(t *testing.T) {
	v := testVideo(t)
	layer := NewLayer(23)
	if err := v.SetLayer(0, layer); err != nil {
		t.Fatal(err)
	}
	if err := v.SetFrame(1); err != nil {
		t.Fatal(err)
	}
	if layer.RGBA[0] != 1 {
		t.Fatalf("software frame pixel = %d, want 1", layer.RGBA[0])
	}
	layer.RGBA[0] = 200
	if err := v.SetLayerWithAlpha(0, layer, false); err != nil {
		t.Fatal(err)
	}
	if layer.RGBA[0] != 1 {
		t.Fatalf("rebound software frame pixel = %d, want 1", layer.RGBA[0])
	}
}

func TestRegisterVideoGuardsAudioMixerAgainstConcurrentMix(t *testing.T) {
	services := DefaultServices()
	if err := services.RegisterVideo(1, NewVideoOverlay()); err != nil {
		t.Fatal(err)
	}
	mixing := make(chan struct{})
	go func() {
		defer close(mixing)
		for range 500 {
			services.audioMu.Lock()
			_, err := services.AudioMixer.Mix(1)
			services.audioMu.Unlock()
			if err != nil {
				t.Errorf("concurrent mix: %v", err)
				return
			}
		}
	}()
	for range 200 {
		if err := services.RegisterVideo(1, NewVideoOverlay()); err != nil {
			t.Fatal(err)
		}
	}
	<-mixing
	video := testVideo(t)
	if err := services.RegisterVideo(1, video); err != nil {
		t.Fatal(err)
	}
	if err := video.QueueAudio(VideoAudioBlock{SampleRate: OutputRate, Channels: 1, Samples: []float32{0.25}}); err != nil {
		t.Fatal(err)
	}
	if err := video.Play(); err != nil {
		t.Fatal(err)
	}
	out, err := services.AudioMixer.Mix(1)
	if err != nil || len(out) != 2 || out[0] != 0.25 || out[1] != 0.25 {
		t.Fatalf("replacement video output = %v, err=%v", out, err)
	}
}

func TestVideoTickSnapshotRestoresFrameAndConsumedAudio(t *testing.T) {
	video := testVideo(t)
	if err := video.SetFrame(1); err != nil {
		t.Fatal(err)
	}
	if err := video.Play(); err != nil {
		t.Fatal(err)
	}
	if err := video.QueueAudio(VideoAudioBlock{SampleRate: OutputRate, Channels: 1, Samples: []float32{0.25}}); err != nil {
		t.Fatal(err)
	}
	snapshot := snapshotVideo(video)
	frame, _ := video.CurrentFrame()
	frame.RGBA[0] = 255
	video.AudioBlocks()[0].Samples[0] = -1
	mixer := NewAudioMixer()
	mixer.AddVideo(video)
	if _, err := mixer.Mix(1); err != nil {
		t.Fatal(err)
	}
	if err := video.QueueAudio(VideoAudioBlock{SampleRate: OutputRate, Channels: 1, Samples: []float32{-0.5}}); err != nil {
		t.Fatal(err)
	}
	if err := video.SetFrame(2); err != nil {
		t.Fatal(err)
	}
	restoreVideoSnapshot(snapshot)
	if got, ok := video.CurrentFrame(); !ok || got.Index != 1 || got.RGBA[0] != 1 {
		t.Fatalf("restored frame = %+v, ok=%t", got, ok)
	}
	if blocks := video.AudioBlocks(); len(blocks) != 1 || blocks[0].Samples[0] != 0.25 {
		t.Fatalf("restored audio = %+v", blocks)
	}
}

func TestVideoWindowsMediaRequiresFFmpeg(t *testing.T) {
	requireFFmpegSidecar(t)
	const asfHeader = "\x30\x26\xb2\x75\x8e\x66\xcf\x11\xa6\xd9\x00\xaa\x00\x62\xce\x6c"
	tests := []struct {
		name   string
		source string
		data   []byte
	}{
		{name: "signature without media extension", source: "movies/logo.bin", data: []byte(asfHeader)},
		{name: "WMV extension", source: "movies/LoGo.WmV", data: []byte("not an ASF stream")},
		{name: "ASF extension", source: "movies/clip.AsF", data: []byte("not an ASF stream")},
		{name: "WMA extension", source: "movies/audio.WmA", data: []byte("not an ASF stream")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v := NewVideoOverlay()
			err := v.Open(tt.source, tt.data)
			if err == nil {
				t.Fatal("invalid Windows Media input was accepted")
			}
			var ve *VideoError
			if !errors.As(err, &ve) || ve.Source != tt.source {
				t.Fatalf("source context = %v", err)
			}
			if _, ok := v.Source(); ok {
				t.Fatal("invalid Windows Media input installed metadata")
			}
			if _, ok := v.CurrentFrame(); ok {
				t.Fatal("invalid Windows Media input presented a frame")
			}
		})
	}
}

func runtimeAMV(entropies [][]byte, alphas []byte) []byte {
	const headerSize = 40 + 2*64
	b := make([]byte, headerSize)
	copy(b, []byte("AJPM"))
	binary.LittleEndian.PutUint32(b[8:], 0)
	binary.LittleEndian.PutUint32(b[12:], headerSize)
	binary.LittleEndian.PutUint32(b[20:], uint32(len(entropies)))
	binary.LittleEndian.PutUint32(b[24:], 1)
	binary.LittleEndian.PutUint32(b[28:], 2)
	binary.LittleEndian.PutUint16(b[32:], 16)
	binary.LittleEndian.PutUint16(b[34:], 16)
	b[36] = 2 // deflated alpha
	for i := 40; i < headerSize; i++ {
		b[i] = 1
	}
	for i, entropy := range entropies {
		var compressed bytes.Buffer
		zw := zlib.NewWriter(&compressed)
		alpha := bytes.Repeat([]byte{alphas[i]}, 16*16)
		_, _ = zw.Write(alpha)
		_ = zw.Close()
		b = append(b, []byte("FRAM")...)
		packetLength := 16 + compressed.Len() + len(entropy)
		var x [4]byte
		binary.LittleEndian.PutUint32(x[:], uint32(packetLength))
		b = append(b, x[:]...)
		base := len(b)
		b = append(b, make([]byte, 16)...)
		binary.LittleEndian.PutUint32(b[base:], uint32(i))
		binary.LittleEndian.PutUint16(b[base+8:], 16)
		binary.LittleEndian.PutUint16(b[base+10:], 16)
		binary.LittleEndian.PutUint32(b[base+12:], uint32(compressed.Len()))
		b = append(b, compressed.Bytes()...)
		b = append(b, entropy...)
	}
	binary.LittleEndian.PutUint32(b[4:], uint32(len(b)))
	return b
}

func runtimeAMVZeroEntropy() []byte {
	var out []byte
	var current byte
	used := 0
	put := func(value byte, width int) {
		for bit := width - 1; bit >= 0; bit-- {
			if value&(1<<uint(bit)) != 0 {
				current |= 1 << uint(7-used)
			}
			used++
			if used == 8 {
				out = append(out, current)
				current, used = 0, 0
			}
		}
	}
	put(0, 2)
	put(0, 2)
	put(0, 2)
	put(0, 2)
	for range 8 {
		put(0, 2)
		put(0xA, 4)
	}
	if used != 0 {
		out = append(out, current)
	}
	return out
}

func TestVideoOverlayLayerPropertiesBindRuntimeLayers(t *testing.T) {
	session := NewSession(DefaultServices(), 100_000)
	t.Cleanup(func() { _ = session.Close() })
	if _, err := session.executeSource("<video-layer-native-test>", `
		video = new VideoOverlay();
		window = new Window();
		layer = new Layer(window, null);
		video.layer1 = layer;
		attached = video.layer1 === layer;
		video.layer1 = null;
		detached = video.layer1 === null;
	`, false); err != nil {
		t.Fatal(err)
	}
	value, err := session.Evaluate("attached && detached")
	if err != nil {
		t.Fatal(err)
	}
	ok, err := value.Truth()
	if err != nil || !ok {
		t.Fatalf("VideoOverlay layer1 property state = %v, err=%v", value, err)
	}
}

func TestVideoAMVInitialSeekAndLayer(t *testing.T) {
	entropy := runtimeAMVZeroEntropy()
	data := runtimeAMV([][]byte{entropy, entropy}, []byte{17, 231})
	v := NewVideoOverlay()
	if err := v.Open("movies/alpha.amv", data); err != nil {
		t.Fatal(err)
	}
	data[0] = 0 // Open owns its bounded source representation.
	source, ok := v.Source()
	if !ok || source.Format != "AMV" || source.Frames != 2 {
		t.Fatalf("source = %+v, %v", source, ok)
	}
	frame, ok := v.CurrentFrame()
	if !ok || frame.Index != 0 || frame.Width != 16 || frame.RGBA[3] != 17 {
		t.Fatalf("initial frame = %+v, %v", frame, ok)
	}
	layer := NewLayer(9)
	if err := v.SetLayer(0, layer); err != nil {
		t.Fatal(err)
	}
	if layer.RGBA[3] != 17 {
		t.Fatalf("initial layer alpha = %d", layer.RGBA[3])
	}
	if err := v.SetFrame(1); err != nil {
		t.Fatal(err)
	}
	frame, ok = v.CurrentFrame()
	if !ok || frame.Index != 1 || frame.RGBA[3] != 231 || layer.RGBA[3] != 231 {
		t.Fatalf("seek frame = %+v, layer alpha=%d, ok=%v", frame, layer.RGBA[3], ok)
	}
}

func TestVideoAMVClockLoop(t *testing.T) {
	entropy := runtimeAMVZeroEntropy()
	v := NewVideoOverlay()
	if err := v.Open("movies/loop.amv", runtimeAMV([][]byte{entropy, entropy}, []byte{17, 231})); err != nil {
		t.Fatal(err)
	}
	v.Events()
	v.SetLoop(true)
	if err := v.Play(); err != nil {
		t.Fatal(err)
	}
	if err := v.Advance(0); err != nil {
		t.Fatal(err)
	}
	if err := v.Advance(500); err != nil {
		t.Fatal(err)
	}
	if v.Frame() != 1 {
		t.Fatalf("frame at half duration = %d", v.Frame())
	}
	if err := v.Advance(1000); err != nil {
		t.Fatal(err)
	}
	if v.Status() != VideoPlaying || v.Position() != 0 || v.Frame() != 0 {
		t.Fatalf("loop state status=%q position=%d frame=%d", v.Status(), v.Position(), v.Frame())
	}
	foundPeriod := false
	for _, event := range v.Events() {
		if event.Kind == "period" && event.Reason == 0 {
			foundPeriod = true
		}
	}
	if !foundPeriod {
		t.Fatal("loop did not emit period event")
	}
}

func TestVideoAMVMalformedPacketContext(t *testing.T) {
	data := runtimeAMV([][]byte{runtimeAMVZeroEntropy(), nil}, []byte{17, 231})
	v := NewVideoOverlay()
	if err := v.Open("movies/bad.amv", data); err != nil {
		t.Fatal(err)
	}
	err := v.SetFrame(1)
	if !errors.Is(err, assets.ErrAMVTruncated) {
		t.Fatalf("error = %v", err)
	}
	var ve *VideoError
	if !errors.As(err, &ve) || ve.Source != "movies/bad.amv" || !strings.Contains(err.Error(), "bad.amv") {
		t.Fatalf("source context = %v", err)
	}
}
