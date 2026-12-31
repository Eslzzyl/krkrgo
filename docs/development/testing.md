# Testing and replay

Run commands from the repository root. Choose packages for the surface being changed; use the [root development guide](../../README.md#development) for a full current-platform check and [platform documentation](../reference/platform.md) for launcher and mobile setup.

| Surface | Focused command |
| --- | --- |
| TJS, KAG and native services | `go test ./internal/tjs ./internal/kag ./internal/runtime` |
| Storage, resource formats and FFmpeg | `go test ./internal/assets ./internal/media/ffmpeg` |
| Host rendering and launch flags | `go test ./internal/host ./internal/krkrgocli` |

On a desktop with window and graphics access, enable the GPU pixel readback
comparison for clipped layers, overlapping blends, transitions, and videos:

```sh
KRKRGO_TEST_GPU_READBACK=1 go test ./internal/host -run '^TestGPUCompositorReadback$' -count=1
```

## Deterministic project replay

```sh
go run ./cmd/krkrgo-tool replay --project DIR --input replay.json --output temp/result.json --step-ms 1000 --budget 100000000
```

`--step-ms` advances the virtual clock; `--budget` limits instructions. The replay CLI defaults to a 16 ms step. Inspect errors and checkpoints in the result, and record the project, input, step, budget, and source revision when comparing runs. Headless replay exercises CPU frame capture and deterministic audio. For CPU/GPU differences and real-window measurements, see [graphics](../reference/graphics.md) and [the performance report](performance.md).

Use `--metrics FILE` for a separate headless timing and allocation report. The [performance baseline](performance-headless.md#通用回放基线) includes a self-contained project and replay input.

The semantic target is the official C++ [Kirikiri Z project](https://github.com/krkrz/krkrz). Current coverage and limitations are maintained in the [runtime](../reference/runtime.md), [graphics](../reference/graphics.md), [media](../reference/audio-video.md), and [platform](../reference/platform.md) reference guides.

## Historical build and test records

The [original verification record](https://github.com/eslzzyl/krkrgo/blob/77191ea/docs/verification-and-gaps.md) records a Darwin arm64 run associated with Ebitengine v2.10.4: `go test ./... -count=1`, `GOOS=darwin GOARCH=arm64 go build ./...`, and `go vet ./...` passed on that configuration. It also records earlier amd64 builds of `./...` for Windows, Linux, and Darwin before audio-adapter integration. These results apply to the historical builds described in the record. Current dependency versions come from [`go.mod`](../../go.mod).

## Recorded project acceptance

### Lovelyday

The project replay exited with status 0 after 120,000 ms of virtual time, using a 1,000 ms step and a 100,000,000-instruction budget. It exercised KAG macro arguments and line/comment handling, pointer-to-script interaction, TJS `Math`, virtual waits, native `Date` and `Storages.fstat`, XP3-backed media and resources, TLG6 images, universal transitions, and the macOS MS P Mincho to Hiragino Mincho ProN fallback. WMV/ASF playback was outside this replay's coverage.

A separate save/load recovery replay reached chapter two at stage 43: `@0002A_0030.ks`, line 675, `hitret_cnt=90`, exit status 0. Replaying the stage-42 checkpoint reproduced the same result. The record also captures the resolution of a 93-second Voice/ImageDraw script error and the focused `TextStream.write` offset/mode checks. These cover the recorded stages, up to the chapter-two checkpoint.

### CAWorks

This fixture is a local external project. The acceptance copy used Hiragino Mincho ProN in place of the unavailable Japanese MS Gothic family on Darwin. The empty-input path originally exposed the missing `Date` native in `startanchor`; the focused bookmark-timestamp test covers its registration.

- The first recorded replay clicked `(1147,462)`, `(28,34)`, and `(28,64)`, waited for the `boom.wav` stop callback, and clicked the page-break control at `(28,94)`. Checkpoints at 45,000, 48,000, 58,000, and 66,000 ms reported no error. This exercised `onHitTest`, constructed-instance identity, inherited sound callbacks, GC during native calls, and repeated-label jumping.
- The initial page-break failure, `KAG label not found: *1:2` in `1.ks`, came from `*1|` followed by repeated `*|` labels. The corrected lookup resolved `*1:2` to the second occurrence at line 30. That path also exercised the original `.asd` scenario storage, ASCII animation, and `Layer.copyRect`.
- The settings replay clicked `(1147,532)` and returned via `(1084,666)`. Its final checkpoint was `curStorage=0.ks`, `curLabel=*1:2`, `curLine=34`, `lastTagName=s`, `status=0`, with no replay error. It covered `ignoreCR`, message-layer Province hit testing, and dynamic KAG entity attributes for `storage` and `target`.

Focused checks from the same record covered `curLineStr`, `clear`, `assign`, `popMacroArgs`, `mp`/`macroParams`, nearest-neighbor and filtered ImageFunction sampling, HDA, matrix and three-point affine transformations, shadows, glyph masks below 256 levels, and updated rectangles.
