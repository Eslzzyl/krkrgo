package ffmpeg

import (
	"errors"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"unsafe"
)

func testCodecAgain() int32 {
	if runtime.GOOS == "windows" {
		return -11 // AVERROR(EAGAIN) from the Windows FFmpeg DLL.
	}
	return -int32(syscall.EAGAIN)
}

func TestQueueVideoFrameRetainsEarliestPendingFrames(t *testing.T) {
	decoder := &Decoder{}
	for index := maxPendingFrames + 2; index >= 0; index-- {
		decoder.queueVideoFrame(Frame{PTSMS: uint64(index)})
	}

	if len(decoder.pending) != maxPendingFrames {
		t.Fatalf("pending frame count = %d, want %d", len(decoder.pending), maxPendingFrames)
	}
	for index, frame := range decoder.pending {
		if frame.PTSMS != uint64(index) {
			t.Fatalf("pending[%d].PTSMS = %d, want %d", index, frame.PTSMS, index)
		}
	}
}

func TestDecodePacketRetriesWhenSendReturnsAgain(t *testing.T) {
	decoder, state, frame, sample := newFakeAudioDecoder()
	sendCalls, receiveCalls := 0, 0
	decoder.packet = 1
	decoder.api.avcodecSendPacket = func(uintptr, uintptr) int32 {
		sendCalls++
		if sendCalls == 1 {
			return testCodecAgain()
		}
		return 0
	}
	decoder.api.avcodecReceiveFrame = func(uintptr, uintptr) int32 {
		receiveCalls++
		if receiveCalls == 1 {
			*sample = 0.25
			return 0
		}
		return testCodecAgain()
	}

	if err := decoder.decodePacket(state); err != nil {
		t.Fatalf("decode packet = %v", err)
	}
	if sendCalls != 2 {
		t.Fatalf("send calls = %d, want retry after EAGAIN", sendCalls)
	}
	if len(decoder.audioOut) != 1 || decoder.audioOut[0].Samples[0] != 0.25 {
		t.Fatalf("decoded audio = %+v, want the frame received before retry", decoder.audioOut)
	}
	runtime.KeepAlive(frame)
	runtime.KeepAlive(sample)
}

func TestDecodeUntilChoosesNewestDueFrameAndKeepsFutureFrames(t *testing.T) {
	decoder := &Decoder{eof: true, pending: []Frame{
		{Index: 4, PTSMS: 220}, {Index: 2, PTSMS: 120}, {Index: 5, PTSMS: 310}, {Index: 1, PTSMS: 80},
	}}
	for _, test := range []struct{ at, want uint64 }{{40, 0}, {160, 2}, {190, 2}, {309, 4}, {310, 5}, {320, 0}} {
		frame, _, err := decoder.DecodeUntil(test.at)
		var got uint64
		if frame != nil {
			got = frame.Index
		}
		if err != nil || got != test.want || (test.want == 0 && frame != nil) {
			t.Fatalf("frame at %d ms = %+v, %v; want index %d", test.at, frame, err, test.want)
		}
	}
}

func TestSeekUsesFormatStartAndDiscardsOldDecodeState(t *testing.T) {
	decoder, state, frame, sample := newFakeAudioDecoder()
	decoder.metadata.DurationMS = 800
	decoder.startTimeUS = 1_200_000
	decoder.packet = 1
	decoder.pending = []Frame{{PTSMS: 600}}
	decoder.last = &Frame{PTSMS: 580}
	decoder.audioOut = []AudioBlock{{StartMS: 590}}
	decoder.eof, decoder.drained = true, true
	decoder.api.avSeekFrame = func(_ uintptr, stream int32, target int64, flags int32) int32 {
		if stream != -1 || target != 1_202_000 || flags != avSeekBackward {
			t.Fatalf("seek arguments = %d, %d, %d", stream, target, flags)
		}
		return 0
	}
	decoder.api.avcodecFlushBuffers = func(uintptr) {}
	decoder.api.avPacketUnref = func(uintptr) {}
	if err := decoder.Seek(2); err != nil {
		t.Fatal(err)
	}
	if len(decoder.pending) != 0 || decoder.last != nil || len(decoder.audioOut) != 0 || decoder.eof || decoder.drained {
		t.Fatalf("seek retained stale state: pending=%v last=%v audio=%v eof=%v drained=%v", decoder.pending, decoder.last, decoder.audioOut, decoder.eof, decoder.drained)
	}
	pcm := []float32{0.1, 0.2, 0.3, 0.4}
	frame.SampleRate, frame.SampleCount = 1000, int32(len(pcm))
	frame.Data[0] = uintptr(unsafe.Pointer(&pcm[0]))
	frame.PTS, frame.TimeBase = 1201, avRational{Num: 1, Den: 1000}
	block, err := decoder.convertAudio(state)
	if err != nil || block == nil || block.StartMS != 2 || len(block.Samples) != 3 || block.Samples[0] != 0.2 {
		t.Fatalf("seek audio = %+v, %v; want samples starting at the seek target", block, err)
	}
	runtime.KeepAlive(pcm)
	runtime.KeepAlive(frame)
	runtime.KeepAlive(sample)
}

func TestDecodeUntilReplaysLastFrameWithSharedBacking(t *testing.T) {
	shared := make([]byte, 16)
	decoder := &Decoder{}
	decoder.last = &Frame{Index: 3, Width: 2, Height: 2, PTSMS: 0, RGBA: shared}
	decoder.pending = []Frame{{Index: 4, Width: 2, Height: 2, PTSMS: 500, RGBA: make([]byte, 16)}}

	frame, _, err := decoder.DecodeUntil(100)
	if err != nil {
		t.Fatalf("decode until = %v", err)
	}
	if frame == nil || frame.PTSMS != 0 || &frame.RGBA[0] != &shared[0] {
		t.Fatalf("replayed frame = %+v, want the last frame sharing its RGBA backing", frame)
	}
}

func TestDecodeUntilReturnsNoFrameAtEndOfStream(t *testing.T) {
	decoder := &Decoder{}
	decoder.last = &Frame{Index: 7, Width: 1, Height: 1, PTSMS: 400, RGBA: []byte{9, 0, 0, 255}}
	decoder.eof = true
	decoder.audioOut = []AudioBlock{{StartMS: 10, SampleRate: 48000, Channels: 1, Samples: []float32{0.5}}}

	frame, audio, err := decoder.DecodeUntil(1000)
	if err != nil || frame != nil {
		t.Fatalf("decode until = (%+v, %v), want no frame and no error", frame, err)
	}
	if len(audio) != 1 || audio[0].StartMS != 10 {
		t.Fatalf("audio = %+v, want the pending block drained at EOF", audio)
	}
}

func TestDecodeUntilReportsDemuxError(t *testing.T) {
	decoder := &Decoder{
		api: &api{avReadFrame: func(uintptr, uintptr) int32 {
			return -1094995529 // AVERROR_INVALIDDATA
		}},
		packet: 1,
	}
	_, _, err := decoder.DecodeUntil(0)
	if !errors.Is(err, ErrMalformed) || !strings.Contains(err.Error(), "av_read_frame returned -1094995529") {
		t.Fatalf("decode until = %v, want malformed input with the original demux error code", err)
	}
}

func TestDrainRetriesNullPacketAfterEAGAIN(t *testing.T) {
	decoder, _, frame, sample := newFakeAudioDecoder()
	sendCalls, receiveCalls := 0, 0
	decoder.packet = 1
	read := false
	decoder.api.avReadFrame = func(uintptr, uintptr) int32 {
		if read {
			t.Fatal("read packet again after demux EOF")
		}
		read = true
		return avErrorEOF
	}
	decoder.api.avcodecSendPacket = func(uintptr, uintptr) int32 {
		sendCalls++
		if sendCalls == 1 {
			return testCodecAgain()
		}
		return 0
	}
	decoder.api.avcodecReceiveFrame = func(uintptr, uintptr) int32 {
		receiveCalls++
		switch receiveCalls {
		case 1:
			*sample = 0.25
			return 0
		case 2:
			return testCodecAgain()
		case 3:
			*sample = 0.5
			return 0
		default:
			return avErrorEOF
		}
	}

	pcm, err := decoder.decodeAllAudio(2)
	if err != nil {
		t.Fatalf("decode all audio = %v", err)
	}
	if sendCalls != 2 {
		t.Fatalf("null packet send calls = %d, want retry after EAGAIN", sendCalls)
	}
	if len(pcm.Samples) != 2 || pcm.Samples[0] != 8191 || pcm.Samples[1] != 16383 {
		t.Fatalf("decoded audio = %v, want both pending samples in order", pcm.Samples)
	}
	runtime.KeepAlive(frame)
	runtime.KeepAlive(sample)
}

func TestReceiveFramesCoalescesOversizedAudioBurst(t *testing.T) {
	decoder, state, frame, sample := newFakeAudioDecoder()
	const blocks = MaxAudioBlocks + 19
	receiveCalls := 0
	decoder.api.avcodecReceiveFrame = func(uintptr, uintptr) int32 {
		receiveCalls++
		if receiveCalls > blocks {
			return testCodecAgain()
		}
		*sample = float32(receiveCalls)
		return 0
	}

	received, eof, err := decoder.receiveFrames(state)
	if err != nil {
		t.Fatalf("receive audio burst = %v", err)
	}
	if eof || received != blocks {
		t.Fatalf("receive status = (%d, eof=%t), want (%d, eof=false)", received, eof, blocks)
	}
	if len(decoder.audioOut) > MaxAudioBlocks {
		t.Fatalf("audio block count = %d, exceeds limit %d", len(decoder.audioOut), MaxAudioBlocks)
	}
	got := 0
	for _, block := range decoder.audioOut {
		for _, sample := range block.Samples {
			got++
			if sample != float32(got) {
				t.Fatalf("decoded sample %d = %g, want %d", got, sample, got)
			}
		}
	}
	if got != blocks {
		t.Fatalf("decoded sample count = %d, want %d", got, blocks)
	}
	runtime.KeepAlive(frame)
	runtime.KeepAlive(sample)
}

func newFakeAudioDecoder() (*Decoder, *streamState, *avFrameABI, *float32) {
	frame := new(avFrameABI)
	sample := new(float32)
	frame.Data[0] = uintptr(unsafe.Pointer(sample))
	frame.SampleCount = 1
	frame.Format = sampleFormatFLT
	state := &streamState{
		context:    1,
		frame:      uintptr(unsafe.Pointer(frame)),
		channels:   1,
		sampleRate: 48000,
	}
	decoder := &Decoder{api: &api{avFrameUnref: func(uintptr) {}}, audio: state}
	return decoder, state, frame, sample
}
