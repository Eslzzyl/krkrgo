# Audio and Video Porting Status

## Audio data and runtime path

[`internal/media/ffmpeg`](../../internal/media/ffmpeg) is the decoder for WAVE, Ogg/Vorbis, ASF/WMV/WMA, MPEG-1/2, and other formats enabled by the deployed FFmpeg libraries. It uses purego bindings with a bounded memory-backed AVIO reader, converts audio to interleaved signed-16 PCM for `WaveSoundBuffer`, and converts video to RGBA. A missing or ABI-incompatible sidecar is reported once and audio/video opens become no-ops. `runtime.SoundStream` and `WaveSoundBuffer` preserve source-rate transport and SLI loop/label state. The runtime mixer produces bounded 48 kHz stereo float32 data for session extraction/frame-sink delivery.

The script-native `WaveSoundBuffer` is defined in [`sound.go`](../../internal/runtime/sound.go) and attached to script objects through `Services.RegisterSound` in [`services.go`](../../internal/runtime/services.go). It includes storage/`openBytes`, transport, seek, fade, properties, and deterministic event delivery. This is headless state and sample generation; it does not itself open an OS audio device.

Realtime sound opens decode asynchronously. With FFmpeg, the format and SLI labels become readable when the decoder opens the source; the worker continues decoding PCM for playback. Position reads report zero while the new source is loading. Playback frequency can be set as soon as the format is ready. Seeking, reading the exact duration, and reading samples wait for the PCM to be ready. A waiting operation releases the audio lock and reports failures from the stage it needs. Pause and frequency changes made while a source is loading survive the worker commit.

TCWF0 sources are detected by the `TCWF0\x1a` signature and decoded in-process by `internal/assets/wutcwf.go` before the FFmpeg path. The decoder covers mono/stereo MS+IMA ADPCM blocks and peak corrections; TCWF carries no loop metadata.

Linking `getSample.dll` installs the source-backed `WaveSoundBuffer.sampleValue`, `sampleCount`, and `sampleAhead` properties plus the static `setDefaultCounts(count)` and `setDefaultAheads(ahead)` methods. Defaults are 100 frames and 0 frames ahead. Reading `sampleValue` enables `useVisBuffer` and returns `(peak / 32768)^2` from the configured window of decoded PCM on channel 1, starting at the current source frame plus `sampleAhead`; sampling does not advance or seek playback. `sampleCount` must be non-negative. The legacy `WaveSoundBuffer.getSample([n])` function is not exposed: that implementation calls `getVisBuffer(buffer, n, 1)` and averages only non-negative samples, while this runtime has no native `getVisBuffer` callback/buffer contract to reproduce that behavior faithfully.

## Video path

`VideoOverlay` in [`video.go`](../../internal/runtime/video.go) provides bounded source metadata, playback/event state, frame queues, and native-rate audio queues. Supported paths include AMV frame handling, FFmpeg-backed ASF/WMV/WMA, MPEG-1/2, H.264, and other enabled formats. FFmpeg video frames are converted to RGBA and queued with bounded ownership; decoded movie audio is mixed through the shared 48 kHz stereo mixer.

Non-AJPM sources are opened through the FFmpeg shared-library sidecar. `VideoOverlay.Open` selects the first decodable video and audio streams, reports stream metadata, converts video frames to RGBA, and queues bounded audio blocks. Decoder errors are returned with the source name and operation context. When the sidecar is missing or ABI-incompatible, the first failure is logged once and the open, transport, and seek calls become no-ops so the runtime keeps running. AlphaMovie (`AJPM`) sources remain on the repository decoder in [`assets/amv.go`](../../internal/assets/amv.go).

The FFmpeg decoder drains pending frames and retries codec packets on `EAGAIN`, including during end-of-stream flushing, preserving delayed frames. Packet read failures are reported with their FFmpeg error code. When a decoded audio batch reaches 32 blocks, compatible native-rate PCM blocks are coalesced in sample order. Each merged block is capped at 1,000,000 sample frames to remain within the runtime audio bound.

The runtime requires `avutil`, `avcodec`, `avformat`, and `swscale` from the deployed FFmpeg 9.1 ABI. The loader searches `KRKRGO_FFMPEG_DIR`, `lib/ffmpeg`, and the executable directory; the deployment workflow installs the libraries beside the application. On Windows, dependency lookup includes the directory containing each loaded FFmpeg DLL.

The current video model retains headless transport and frame/audio queue semantics. `Layer.openMovie`, `startMovie`, `stopMovie`, and `isPlayingMovie` reuse the same bounded `VideoOverlay` path and copy decoded frames into a Layer; `onStartMovie`, `onUpdateMovie`, and `onStopMovie` follow playback start, decoded frame updates, manual stop, and one-shot completion. Audio-stream selection beyond the first decodable stream, movie color/effect controls, and OS video-device parity remain outside this runtime contract.

Core `VideoOverlay` instances in `vomOverlay` (default) and `vomMixer` mode are composed over the captured layer frame using their visibility, position, and size; layer mode is rendered through its assigned layer targets instead. This keeps ordinary movie overlays visible to both headless frame capture and native host presentation without requiring a platform video surface.

The software video path chooses the newest frame due at the requested presentation time and retains future frames. Seeking and loop wraps reset the decoder and discard queued audio from the previous position. Both compositors map video overlays through the destination rectangle, including clipped and paused frames.

## Device output

`host.AudioOutput` in [`audio.go`](../../internal/host/audio.go) is the adapter for runtime's fixed 48 kHz stereo float32 output. The caller creates an Ebitengine `audio.Context`, passes it to `host.NewAudioOutput`, and attaches the output to `host.Game`. The adapter has a bounded queue. The default desktop `krkrgo run` entry point ([`internal/krkrgocli/runtime.go`](../../internal/krkrgocli/runtime.go)) performs this wiring itself: it creates an `audio.Context` at `runtime.OutputRate`, constructs the output (with diagnostics enabled by `KRKRGO_AUDIO_DIAGNOSTICS=1`), and attaches it to the host game, so an ordinary desktop run has device output. Library embedders construct and attach the adapter explicitly; headless and replay sessions create no audio device and keep mixing and decoding inside `Tick`. While an output is attached, `host.Game` runs a feeder goroutine that calls `Session.MixRealtimeAudio` and keeps roughly 60 ms queued, and `Tick` stops mixing; a script or image-loader stall on the game thread no longer starves the device. The feeder reports `audio.Player.Position` through `Session.SetAudioPlayedFrames`, so `WaveSoundBuffer.position`, `samplePosition`, and label/status events track the device playback position and exclude mixed audio that has not been heard yet. In realtime mode `WaveSoundBuffer.open` reads the source synchronously and decodes on a worker; a `play` request issued before the decode commits starts playback on commit. Oto is an indirect dependency; platform and dependency details are in [Platform and host](platform.md).

## C++ comparison and gaps

Current WAVE data omits C++ `WaveIntf` fields such as speaker mask, total sample/time fields, and seekability. Video/audio selection and processing semantics beyond the bounded routes above remain unavailable. Unsupported codecs and device operations are reported rather than presented as supported.

**C++ reference:** [Kirikiri Z source](https://github.com/krkrz/krkrz), including its sound and video subsystems.
