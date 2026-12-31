# Platform, Host, and Launcher

This document covers the desktop host and interactive/headless paths, the launcher architecture on desktop and mobile, dependency roles, and platform policy. The launcher process model is platform-specific because desktop and mobile expose different application-hosting APIs.

## Host and interactive paths

[`cmd/krkrgo`](../../cmd/krkrgo/main.go) is the combined desktop launcher and interactive game runtime. Running `krkrgo` opens the MyGo launcher; `krkrgo run -project DIR` opens a project-backed `runtime.Session` and runs its `startup.tjs` before entering Ebitengine's game loop. `-save-dir DIR` overrides the save-data location. `-renderer gpu|cpu` selects the interactive compositor, with GPU as the default; the headless routes below do not start Ebitengine and have no renderer. `-window-scale N` changes the requested physical window size with a default of `1.0`; runtime buffers and composition stay at the game's nominal resolution. Script execution has no global instruction-count limit by default, matching the C++ interpreter; `-budget N` applies an optional instruction limit for diagnostics and tests. [`internal/host.Game`](../../internal/host/ebiten.go) is the presentation boundary for one session: it samples input, sends deterministic runtime events, advances the session, and presents the latest bounded RGBA frame. VM and runtime state remain owned by `internal/runtime`.

Repeat `-game-arg=-name=value` to pass a Kirikiri command-line option into `System.getArgument`. For example, `krkrgo run -project DIR -game-arg=-debugwin=no` disables project debug-window scripts.

`Session.CaptureFrame` and `Services.CaptureFrame` return independently owned snapshots. The host instead uses `Session.CaptureFrameForPresentation`, whose RGBA and province slices are borrowed and may be reused by the next capture; the host consumes them synchronously and must not retain or mutate them.

`DIR` may be either the directory containing `startup.tjs` or a project root whose `data/` subdirectory contains it. `runtime.OpenSession` checks `DIR/startup.tjs` first and then `DIR/data/startup.tjs`.

[`cmd/krkrgo-tool replay`](../../cmd/krkrgo-tool/main.go) is the headless route and does not start Ebitengine. For a project replay, the command shape is:

```sh
go run ./cmd/krkrgo-tool replay --project DIR --input replay.json --output result.json
```

The tool opens project storage, runs `startup.tjs`, advances on a deterministic 16 ms tick by default, and writes frame/audio summaries and checkpoints. Replay `--budget N` sets the session's instruction budget (default `1048576`); it is not a duration or wall-clock timeout. `--step-ms` selects the tick step, and `--advance-ms` optionally advances the clock after the last input event.

[`cmd/krkrgo-tool extract --archive FILE --output DIR`](../../cmd/krkrgo-tool/main.go) extracts readable XP3 entries into a new output directory, verifies each Adler-32 checksum, and writes names using the storage layer's normalized lowercase paths; an existing output directory is rejected. Entries with a path component over the portable 255-byte limit are skipped rather than truncated or overwritten, with their original name, Adler-32, size, and reason recorded in `__xp3_extract_manifest.json` (or a collision-free suffixed variant) and a warning written to stderr. XP3 protected-flag/zlib entries are decompressed by `Archive.Read`; for lovelyday, startup script failure is separate from archive bytes and stems from Shift-JIS text decoding in nested `Init.tjs`. The long-name manifest filename can coincide with an existing archive entry, so extraction reserves a collision-free manifest name.

The runtime `Window.mainWindow` object is registered before `startup.tjs` executes, so startup scripts can access it. This describes runtime window state; Ebitengine's `RunGame` begins after startup returns.

The Ebitengine host resizes its presentation window to each newly observed runtime frame size. Keeping the window and logical canvas dimensions equal avoids resampling game pixels (including antialiased text) through a non-integer fit scale. The `-upscaler`/`-anime4k` post-processing pipeline composes at native resolution and presents a 2x frame; scale and upscaler specifics are in [Frame upscaling](graphics.md#frame-upscaling).

[`internal/host/input.go`](../../internal/host/input.go) converts Ebitengine keyboard, pointer, touch, wheel, text, and focus state into portable events. On backends that expose touch IDs, the primary contact maps to left-button down/move/up; release within a 10-logical-pixel slop also emits a click. Ebitengine's `AppendTouchIDs` returns no contacts on desktop, so direct touch polling is available only on backends that expose touch IDs. Audio device output is created and attached by the desktop `krkrgo run` entry point; the adapter itself remains explicit for library embedders, and headless sessions have no audio hardware. See [Audio and video](audio-video.md). Dialogs, file dialogs, and shell execution are host-injected services, not automatic OS integrations; the service boundary is described in [Runtime](runtime.md).

System cursor positioning uses the runtime's desktop coordinate state for deterministic reads. Interactive `System.setCursorPos` takes native desktop coordinates and delegates to CoreGraphics on macOS, User32 on Windows, and X11 on Linux. Headless sessions retain the requested coordinates without reading the host machine; pure Wayland environments report an unsupported cursor device because the platform has no general global pointer-warp API.

For the interactive game window, cursor conversion accounts for presentation scale, output scale, and centered letterboxing. Desktop coordinates are CoreGraphics points on macOS and screen pixels on Windows and X11. Ebitengine does not expose the desktop origin of the game window: the host estimates it once per update from the native cursor position and Ebitengine's last logical cursor sample. These samples are not atomic, so cursor motion between them can shift the estimate. A window move after the sample is reflected on the next update. Fullscreen dimensions and fractional framebuffer sizes are inferred from Ebitengine's rounded public window/monitor sizes, so transitions or rounding can also introduce error. Before an initial sample, when native sampling is unavailable, and for runtime windows other than the presented game window, conversion uses the runtime's deterministic client rectangle instead. X11 sampling and warping require a working X server; an XWayland session cannot control the compositor's general desktop cursor.

## Launcher

The launcher provides visual control for project selection, save-directory configuration, budget configuration, and game start.

The launcher and game runtime share one executable with explicit dispatch: no arguments (or launcher options) open the GUI, while `run` starts a game. Direct runtime and tool commands are:

```text
krkrgo run -project <directory> [-save-dir <directory>] [-budget <instructions>] [-renderer gpu|cpu] [-window-scale <multiplier>] [-upscaler off|bilinear|bicubic|anime4k]
krkrgo-tool replay|extract ...
```

`-window-scale` changes the requested physical window size and defaults to `1.0`. `-upscaler` selects the frame post-processor (`bilinear`, `bicubic`, or `anime4k`); `-anime4k` is an alias for `-upscaler anime4k`. Upscaler modes, the GPU-renderer requirement, and the 2x output scale are detailed in [Frame upscaling](graphics.md#frame-upscaling).

The game runtime, TJS VM, compositor, and presentation layer remain shared. The launcher supplies host-specific UI and lifecycle control.

### Desktop: separate process

The desktop launcher runs as an independent process.

```text
launcher process (cmd/krkrgo, MyGo native UI)
  - selects a project directory
  - configures save-dir and budget
  - starts the same krkrgo executable with `run` and constructed arguments
  - monitors the child process and its log

game process (cmd/krkrgo run)
  - parses -project, -save-dir, -budget, -renderer, -window-scale, -upscaler, -anime4k, and repeated -game-arg values
  - creates the runtime Session
  - creates the Ebitengine host
  - runs ebiten.RunGame
```

#### Why separate process

The launcher starts its own executable with a `run` subcommand and passes arguments as an array. Separate processes keep MyGo's native event loop and Ebitengine's game window independent. A TJS panic or native game failure leaves the launcher available for configuration and log inspection.

The model also fits a future streaming client in which the launcher selects a remote or cached project and starts a local game client. Streaming remains a future extension; it is not required by the current launcher implementation.

#### Window model

The launcher and game windows may remain open simultaneously. The launcher shows static configuration UI and the game owns the Ebitengine presentation window. The user can switch between them through normal OS window management.

The launcher can also hide its window while the game is active and restore it when the child process exits. This is a UI policy choice and does not change the process model.

#### GUI framework

The launcher is a native-UI application built with `github.com/egoist/mygo`:

- Go-native widgets, layouts, dialogs, text input, virtualized lists, and icons.
- Desktop APIs for menus, notifications, file associations, and window state.
- Native application packaging through the MyGo build tool.
- A CGO-disabled Go build path through MyGo's purego backend.

On Linux, MyGo Native UI uses system GTK3, GLib, Cairo, and related graphics components at runtime. These are platform prerequisites; the launcher does not ship an additional game library or webview.

The `internal/launcher` package does not import Ebitengine or the game runtime. The combined executable starts itself in `run` mode with `os/exec` and passes arguments without shell interpolation.

#### Localization

The launcher uses MyGo catalogs, the same mechanism as MyGo's controls and menus. The configuration lives in `mygo.json` at the repository root:

```json
{
  "name": "krkrgo",
  "identifier": "org.eu.eslzzyl.krkrgo",
  "main": "./cmd/krkrgo",
  "i18n": {
    "dir": "internal/launcher/locales",
    "source": "en"
  }
}
```

`main` names the launcher command package, so `mygo generate` can resolve the packages the app is built from and verify that the catalogs are imported.

The catalog directory holds one ARB-format JSON file per language:

```text
internal/launcher/locales/
├── en.json          source language, every message
├── zh-Hans.json     Simplified Chinese
├── catalog_gen.go   written by mygo generate
└── catalog_test.go  key parity and formatting checks
```

Messages use ICU MessageFormat. Keys are flat and named after generated functions: `launchGame` becomes `locales.LaunchGame()`. Placeholders carry types in the source catalog:

```json
"catalogLoadFailed": "Could not load game catalog: {error}",
"gamesReady": "{count, plural, one {1 game ready.} other {# games ready.}}",
"@gamesAddedWithFailures": {"placeholders": {"failures": {"type": "String"}}},
"gamesAddedWithFailures": "{count, plural, one {Added 1 game. {failures}} other {Added # games. {failures}}}"
```

The generator derives Go signatures from those declarations:

```go
locales.CatalogLoadFailed(err.Error())
locales.GamesReady(len(a.catalog.Games))
locales.GamesAddedWithFailures(failures, added)
locales.Instructions(strconv.FormatUint(game.Budget, 10))
```

`catalog_gen.go` registers the catalog in `init`, which makes the catalog's languages the application's languages. `cmd/krkrgo/main.go` imports the package with a blank import to make that registration explicit at the application entry point. The launcher reads the active language through MyGo's locale and does not call `SetLanguages`.

Language changes rebuild the application menu and reset the status line in `OnLocaleChanged`; message calls during rendering pick up the new catalog immediately.

After changing any JSON catalog, regenerate the accessors and commit both the catalog and the generated file:

```sh
go run github.com/egoist/mygo/cmd/mygo@v0.11.1 generate
go test ./internal/launcher/...
```

`catalog_test.go` checks that English and Chinese carry the same message keys, that no message is empty, and that plural and placeholder formatting matches the generated API.

### Mobile: native library in the application process

Mobile uses one application package and one main application process. The native launcher UI and the Go/Ebitengine game host belong to the same mobile application target.

```text
application process
├── native launcher UI
│   ├── Jetpack Compose on Android
│   └── SwiftUI on iOS
└── Go/Ebitengine native library
    ├── runtime.Session
    └── Ebitengine mobile view
```

#### Ebitengine mobile binding

The mobile host uses the official `ebitenmobile bind` workflow. The Go package registers the game with `github.com/hajimehoshi/ebiten/v2/mobile` through `mobile.SetGame`.

The mobile host does not call `ebiten.RunGame`. The generated bindings provide:

- Android: an AAR containing the `EbitenView` class.
- iOS: an XCFramework containing the generated Ebitengine view controller.

The official Ebitengine mobile backend currently uses OpenGL ES on Android and Metal on iOS. The native binding hides the backend choice from the host.

Reference: <https://ebitengine.org/en/documents/mobile.html>

#### Android implementation layout

The Android implementation is currently organized into two parts:

```text
mobile/krkrgo/       Go lifecycle bridge and mobile Ebitengine game
android/             Gradle project and Jetpack Compose launcher
android/app/libs/    generated krkrgo.aar binding
```

`android` owns the Activity, Compose screens, project catalog, and game view host. Its `preBuild` task generates the AAR from `mobile/krkrgo`, so a fresh checkout can build with the project Gradle Wrapper. Android build steps are in [android/README.md](../../android/README.md); iOS build steps are in [ios/README.md](../../ios/README.md).

#### Mobile lifecycle

The shared Go host exposes lifecycle operations for the native UI:

```text
OpenGame(project)
PauseGame()
ResumeGame()
CloseGame()
```

The native host forwards Activity or scene lifecycle events to the Go host. Both launchers observe `GameExitRequested`, release the game session and audio, and return to the library. iOS prepares the project and runs its startup script on a serial background queue. Canceling or choosing another project discards the outdated result and closes its security scope.

The runtime core and game logic are shared with desktop. The mobile entry point, native view binding, lifecycle forwarding, and file access adapter are mobile-specific.

#### Mobile project storage

The launcher imports or opens projects through the platform file picker:

- Android receives a Storage Access Framework URI.
- iOS receives a security-scoped document URL.

Android keeps the selected Storage Access Framework tree URI and persists the read and write access returned by the picker. Projects opened with read access use an app-private per-project save directory. A writable tree uses its `savedata/` directory unless the project already has an app-private save directory. Re-select the folder to restore revoked access without changing the project's catalog ID.

On iOS, a security-scoped bookmark grants access to the project tree and its `savedata/` directory. The host coordinates atomic file replacement with the storage provider. Both platforms expose random-access project reads to Go.

#### Mobile process choice

An Android package can technically declare additional private processes. The primary design uses one process because `ebitenmobile` supplies an in-process View designed for a native Activity, and the launcher/game lifecycle can remain in one application target.

iOS uses the main application process. App extensions and XPC services have different lifecycles and APIs, so they are not used as the game host.

### Resource contention

The mobile launcher screen is static while the game view is active. The launcher does not require a continuous 60 FPS redraw. CPU, GPU, audio, and memory usage still require profiling on low-end Android devices and older iOS hardware.

The former `~9 ms/frame` value is a measurement for a particular runtime scenario. It is not a platform-wide constant and does not belong in the architecture contract without device and workload details.

### Platform comparison

| | Desktop | Mobile |
| --- | --- | --- |
| Launcher UI | MyGo native UI process | Compose/SwiftUI in the app process |
| Game runtime | `krkrgo run` child process | Go/Ebitengine native library |
| Launcher → game | `os/exec` argument array | Host API and lifecycle callback |
| Process isolation | Yes | No |
| Runtime core | Shared | Shared |
| Host entry | `krkrgo` executable (`run` mode) | Android AAR / iOS XCFramework |

The launcher responsibilities remain consistent across platforms: select a project, configure runtime options, start the game, and present errors. Process monitoring means child-process monitoring on desktop and lifecycle callback monitoring on mobile.

### Future asset streaming

Future asset streaming can fit both host models. The launcher can obtain an asset manifest, configure a storage implementation with HTTP and local caching, then start the game.

The current launcher does not require a network service. Any streaming implementation must preserve the runtime storage contract and receive its own platform-specific verification. The research design is in [Remote asset streaming](../research/remote-asset-streaming.md).

## Dependencies

Versions below are declared by [`go.mod`](../../go.mod), whose module directive is `go 1.27.4`. A dependency declaration does not guarantee every backend or feature on every platform.

| Module | Version/status | Current role |
| --- | --- | --- |
| `github.com/hajimehoshi/ebiten/v2` | `v2.10.7` | Selected engine for host input, windowing, rendering, and optional audio. |
| `github.com/atotto/clipboard` | `v0.1.4` | Clipboard text reads/writes. |
| `golang.org/x/text` | `v0.45.0` | Shift_JIS/text decoding and transformation. |
| `golang.org/x/image` | `v0.49.0` | Font/OpenType interfaces and fixed-point text layout. |
| `github.com/ebitengine/oto/v3` | `v3.5.1` indirect | Ebitengine device-audio path, used through `host.AudioOutput` and the desktop run's attached output. |
| `github.com/jfreymuth/pulse` | `v0.1.3` indirect | Present in the Ebitengine audio dependency graph. |

## Platform policy and limits

The workspace execution contract identifies macOS, Linux, and Windows as first-class desktop targets and prioritizes a desktop path without cgo. It requires Android and iOS support and allows cgo/C/C++ toolchains on mobile. These are target policies, not evidence of a completed or verified mobile build. The current code and `go.mod` declare what is built; which platform/OS/architecture combinations have actually been built and verified, and when, is recorded in [Verification](../development/testing.md) rather than duplicated here. Ebitengine and device-backend behavior must be assessed per platform/version.

The contract records Oto v3.5.0 desktop Darwin/Linux/Windows driver paths as cgo-free and Android/console paths as using C/C++ toolchains; that dependency assessment does not prove all application audio features on all targets.

Linux `Clipboard` runtime use depends on external utilities. The pinned [`atotto/clipboard` v0.1.4 Unix backend](https://github.com/atotto/clipboard/blob/v0.1.4/clipboard_unix.go) uses `wl-copy`/`wl-paste` when available for Wayland, otherwise checks `xclip` and `xsel`; without a usable helper the calls fail. A successful build does not provide those utilities.

## C++ host comparison

The Go host uses Ebitengine for presentation and input rather than reimplementing the C++ host. Runtime window state and deterministic input do not imply all platform window-manager, dialog, or device behavior is present.

**C++ reference:** [Kirikiri Z source](https://github.com/krkrz/krkrz). The host/platform policy source is the workspace execution contract; Go dependency versions are in [`go.mod`](../../go.mod).
