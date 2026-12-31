# Documentation

See the [project README](../README.md) for quick start, builds, and packaging. The official C++ [Kirikiri Z project](https://github.com/krkrz/krkrz) is the semantic and acceptance target; the Rust port is a migration reference.

## Reference

Current behavior, implementation entry points, and compatibility limits:

- [Runtime](reference/runtime.md) — TJS, KAG, native services, storage, and resource formats.
- [Graphics](reference/graphics.md) — Bitmap, Layer, text, CPU/GPU composition, and [frame upscaling](reference/graphics.md#frame-upscaling).
- [Audio and video](reference/audio-video.md) — FFmpeg, script-native playback, and device output.
- [Platform and launcher](reference/platform.md) — desktop and mobile hosting, replay, and launcher localization.

## Development

- [Testing and replay](development/testing.md) — focused checks, deterministic replay, and recorded acceptance.
- [Performance report](development/performance.md) — real-window measurements, diagnostics, and implemented optimizations. Retains the full report from `77191ea`.
- [Headless performance baseline](development/performance-headless.md) — benchmark commands, measurements, and evaluated alternatives.
- [Performance and compatibility roadmap](development/performance-roadmap.md) — priorities, platform work, and acceptance criteria. Retains the full roadmap from `77191ea`.

## Research

Design proposals, historical investigations, and measured alternatives:

- [Built-in translation](research/builtin-translation.md)
- [Remote asset streaming](research/remote-asset-streaming.md)
- [Modern animation and rendering](research/modern-animation-rendering.md)
- [FFmpeg hardware acceleration](research/ffmpeg-gpu-acceleration.md)
- [TJS compiler and interpreter optimization](research/tjs-optimization.md)
- [TJS memory optimization](research/tjs-memory-optimization.md)
