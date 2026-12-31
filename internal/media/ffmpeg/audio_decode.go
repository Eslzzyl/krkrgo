package ffmpeg

import (
	"fmt"
	"math"
)

// PCM is the runtime-compatible signed-16 interleaved audio representation.
type PCM struct {
	Channels   uint8
	SampleRate uint32
	Samples    []int16
}

// DecodeAudioBytes decodes a WAVE, Ogg/Vorbis, ASF/WMA, or other enabled audio source.
func DecodeAudioBytes(name string, data []byte, maxFrames int) (PCM, error) {
	loader, err := DefaultLoader()
	if err != nil {
		return PCM{}, err
	}
	return loader.DecodeAudioBytes(name, data, maxFrames)
}

// DecodeAudioBytes decodes an audio source through this loader.
func (l *Loader) DecodeAudioBytes(name string, data []byte, maxFrames int) (PCM, error) {
	if maxFrames < 0 {
		return PCM{}, fmt.Errorf("%w: negative audio frame limit", ErrMalformed)
	}
	decoder, err := l.OpenAudioBytes(name, data)
	if err != nil {
		return PCM{}, err
	}
	defer decoder.Close()
	return decoder.DecodePCM(maxFrames)
}

// DecodePCM decodes the opened audio stream to signed 16-bit samples.
func (d *Decoder) DecodePCM(maxFrames int) (PCM, error) {
	if maxFrames < 0 {
		return PCM{}, fmt.Errorf("%w: negative audio frame limit", ErrMalformed)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return PCM{}, ErrClosed
	}
	if d.audio == nil {
		return PCM{}, fmt.Errorf("%w: source has no audio stream", ErrUnsupported)
	}
	d.audioUnlimited = true
	defer func() { d.audioUnlimited = false }()
	samples := make([]int16, 0, d.audioSampleHint(maxFrames))
	frames := 0
	convert := func(blocks []AudioBlock) error {
		for _, block := range blocks {
			blockFrames := len(block.Samples) / int(block.Channels)
			if blockFrames > maxFrames-frames {
				return fmt.Errorf("%w: decoded audio exceeds frame limit", ErrMalformed)
			}
			frames += blockFrames
			for _, sample := range block.Samples {
				samples = append(samples, floatToInt16(sample))
			}
		}
		return nil
	}
	for !d.eof {
		if err := d.readPacket(); err != nil {
			return PCM{}, err
		}
		if err := convert(d.takeAudio()); err != nil {
			return PCM{}, err
		}
	}
	if err := convert(d.takeAudio()); err != nil {
		return PCM{}, err
	}
	pcm := PCM{Channels: uint8(d.audio.channels), SampleRate: uint32(d.audio.sampleRate)}
	if pcm.Channels == 0 || pcm.SampleRate == 0 {
		return PCM{}, fmt.Errorf("%w: invalid audio metadata", ErrMalformed)
	}
	pcm.Samples = samples
	return pcm, nil
}

// maxAudioPreallocSamples bounds the int16 preallocation derived from media
// metadata: container durations are untrusted, so larger estimates fall back
// to append-driven growth instead of a speculative allocation.
const maxAudioPreallocSamples = 1 << 20

func (d *Decoder) audioSampleHint(maxFrames int) int {
	rate, channels := d.audio.sampleRate, d.audio.channels
	if rate <= 0 || rate > 768000 || channels <= 0 || channels > 2 || maxFrames <= 0 {
		return 0
	}
	// Even at one sample per second this duration fills the entire hint.
	// Clamp both untrusted factors before multiplying, including on 32-bit hosts.
	duration := min(d.metadata.DurationMS, maxAudioPreallocSamples*1000)
	samples := duration * uint64(rate) * uint64(channels) / 1000
	limit := min(maxFrames, maxAudioPreallocSamples/channels) * channels
	return int(min(samples, uint64(limit)))
}

func floatToInt16(sample float32) int16 {
	if math.IsNaN(float64(sample)) {
		return 0
	}
	if sample <= -1 {
		return -32768
	}
	if sample >= 1 {
		return 32767
	}
	return int16(sample * 32767)
}
