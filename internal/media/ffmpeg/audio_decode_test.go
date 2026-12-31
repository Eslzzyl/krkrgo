package ffmpeg

import (
	"errors"
	"math"
	"runtime"
	"strings"
	"testing"
	"unsafe"
)

func TestFloatToInt16Conversion(t *testing.T) {
	cases := []struct {
		sample float32
		want   int16
	}{
		{sample: 0, want: 0},
		{sample: float32(math.NaN()), want: 0},
		{sample: 1, want: 32767},
		{sample: 0.5, want: 16383},
		{sample: -1, want: -32768},
		{sample: -1.5, want: -32768},
		{sample: 2, want: 32767},
		{sample: -0.5, want: -16383}, // truncates toward zero, not floor
		{sample: 0.25, want: 8191},
	}
	for _, tc := range cases {
		if got := floatToInt16(tc.sample); got != tc.want {
			t.Fatalf("floatToInt16(%v) = %d, want %d", tc.sample, got, tc.want)
		}
	}
}

func TestDecodeAllAudioConvertsEachBatchInOrder(t *testing.T) {
	decoder, state, frame, sample := newFakeAudioDecoder()
	state.index = 0
	packet := new(avPacketABI)
	packet.Size = 1
	packet.StreamIndex = 0
	decoder.packet = uintptr(unsafe.Pointer(packet))
	decoder.api.avPacketUnref = func(uintptr) {}
	reads := 0
	decoder.api.avReadFrame = func(uintptr, uintptr) int32 {
		reads++
		if reads == 1 {
			return 0
		}
		return avErrorEOF
	}
	decoder.api.avcodecSendPacket = func(uintptr, uintptr) int32 {
		return 0
	}
	receives := 0
	decoder.api.avcodecReceiveFrame = func(uintptr, uintptr) int32 {
		receives++
		switch receives {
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
	if reads != 2 {
		t.Fatalf("read packet calls = %d, want one data packet plus EOF", reads)
	}
	if pcm.Channels != 1 || pcm.SampleRate != 48000 {
		t.Fatalf("pcm metadata = (%d channels, %d rate), want (1, 48000)", pcm.Channels, pcm.SampleRate)
	}
	if len(pcm.Samples) != 2 || pcm.Samples[0] != 8191 || pcm.Samples[1] != 16383 {
		t.Fatalf("pcm samples = %v, want batch one then drain batch converted in order", pcm.Samples)
	}
	if len(decoder.audioOut) != 0 {
		t.Fatalf("audio queue = %d blocks after decode, want drained", len(decoder.audioOut))
	}
	runtime.KeepAlive(frame)
	runtime.KeepAlive(sample)
}

func TestDecodeAllAudioExceedsFrameLimit(t *testing.T) {
	decoder, _, frame, sample := newFakeAudioDecoder()
	decoder.packet = 1
	decoder.api.avReadFrame = func(uintptr, uintptr) int32 { return avErrorEOF }
	decoder.api.avcodecSendPacket = func(uintptr, uintptr) int32 { return 0 }
	receives := 0
	decoder.api.avcodecReceiveFrame = func(uintptr, uintptr) int32 {
		receives++
		if receives <= 2 {
			return 0
		}
		return avErrorEOF
	}

	_, err := decoder.decodeAllAudio(1)
	if !errors.Is(err, ErrMalformed) || !strings.Contains(err.Error(), "exceeds frame limit") {
		t.Fatalf("decode all audio = %v, want frame limit error", err)
	}
	runtime.KeepAlive(frame)
	runtime.KeepAlive(sample)
}

func TestDecodeAllAudioReportsDemuxError(t *testing.T) {
	decoder, _, frame, sample := newFakeAudioDecoder()
	decoder.packet = 1
	decoder.api.avReadFrame = func(uintptr, uintptr) int32 {
		return -1094995529 // AVERROR_INVALIDDATA
	}

	_, err := decoder.decodeAllAudio(16)
	if !errors.Is(err, ErrMalformed) || !strings.Contains(err.Error(), "av_read_frame returned -1094995529") {
		t.Fatalf("decode all audio = %v, want malformed input with the original demux error code", err)
	}
	runtime.KeepAlive(frame)
	runtime.KeepAlive(sample)
}

func TestAudioSampleHintBounds(t *testing.T) {
	cases := []struct {
		name      string
		rate      int
		channels  int
		duration  uint64
		maxFrames int
		want      int
	}{
		{name: "zero duration", rate: 48000, channels: 2, duration: 0, maxFrames: 1000, want: 0},
		{name: "zero rate", rate: 0, channels: 2, duration: 1000, maxFrames: 1000, want: 0},
		{name: "zero channels", rate: 48000, channels: 0, duration: 1000, maxFrames: 1000, want: 0},
		{name: "zero frame limit", rate: 48000, channels: 2, duration: 1000, maxFrames: 0, want: 0},
		{name: "duration estimate", rate: 48000, channels: 2, duration: 1000, maxFrames: 1_000_000, want: 96000},
		{name: "clamped to frame limit", rate: 48000, channels: 2, duration: 1000, maxFrames: 10, want: 20},
		{name: "clamped to absolute cap", rate: 768000, channels: 2, duration: math.MaxUint64, maxFrames: math.MaxInt, want: maxAudioPreallocSamples},
	}
	for _, tc := range cases {
		decoder := &Decoder{
			audio: &streamState{sampleRate: tc.rate, channels: tc.channels},
		}
		decoder.metadata.DurationMS = tc.duration
		if got := decoder.audioSampleHint(tc.maxFrames); got != tc.want {
			t.Fatalf("%s: audioSampleHint(%d) = %d, want %d", tc.name, tc.maxFrames, got, tc.want)
		}
	}
}
