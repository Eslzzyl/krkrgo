# Graphics

This document records the graphics, layer, and text porting surface, the CPU/GPU
composition contract, and the frame upscaling feature used by krkrgo. The CPU
compositor remains the semantic reference for headless execution, while
interactive presentation uses the GPU path by default. Runtime-level context
(KAG, natives, asset storage) is covered in [runtime.md](runtime.md); media
decoding in [audio-video.md](audio-video.md); the launcher and host flags in
[platform.md](platform.md).

## Bitmap

The native adapter is `Services.bitmapNative` in
[`bitmap_native.go`](../../internal/runtime/bitmap_native.go). Current code uses
bounded pure-Go 32bpp RGBA storage and supports synchronous and asynchronous
storage-backed loads, pixel/alpha access, size/copy/independence operations,
header metadata, and lifecycle invalidation. Saving supports PNG, BMP, and JPEG.
`encodeBitmapBMP` writes 8-, 24-, and 32-bit BMP paths; JPEG uses Go's
`image/jpeg` encoder and recognizes `jpg`, `jpgN`, `.jpg`, `.jpeg`, and `.jif`
type names.

`jpg` and the extension aliases use quality 90; `jpgN` selects the suffix
quality, with values clamped to 1–100 and zero/empty parsed quality falling back
to 10. A `quality` metadata value overrides the mode and is clamped to 1–100.
`Bitmap.getSaveOption` declares only the `quality` range (1–100, default 90).
These describe quality-selection semantics, not byte-identical C++ codec output.

`Bitmap.loadAsync` decodes storage data on a background goroutine and posts a
main-session `onLoaded(meta, async, error, message)` callback. Object
finalization invalidates pending requests through a generation check.

Remaining limitations include constructor/load color-key transformation and C++
raw `buffer`/`bufferForWrite` pointers (`ErrUnsupportedDevice`). The Go JPEG
encoder cannot honor C++ `subsampling`, `dct`, or `progressive` controls;
explicitly supplying any of those metadata keys returns `ErrUnsupportedDevice`.
Other non-PNG encoders beyond BMP and JPEG are not implemented by this source.

## ImageFunction

[`image_function_native.go`](../../internal/runtime/image_function_native.go)
implements the ImageFunction pixel path over the runtime's tightly packed,
non-premultiplied RGBA bitmap storage. `operateRect` snapshots overlapping
source/destination data, applies the selected blend mode and draw face, and
honors `hda` by restoring the destination alpha after the color operation.
`operateStretch` accepts the Kirikiri stretch-type range, uses nearest sampling
for type 0, and dispatches each supported non-nearest filter to its
corresponding resampling kernel: bilinear, bicubic, Lanczos2, Lanczos3,
Spline16, Spline36, AreaAvg, Gaussian, or Blackman-Sinc. Bicubic honors
`typeopt`; AreaAvg follows the reference behavior and produces no pixel update
when either destination axis exceeds the source axis. `operateAffine` supports
both matrix mode and arbitrary three-point parallelogram mapping; matrix and
point paths share clipping, overlap snapshots, HDA handling, and filter
selection.

`adjustGamma` builds the same 256-entry inverse-gamma tables used by the layer
path. With `isaddalpha=true`, it applies the additive-alpha unpremultiplication
formula to partially transparent pixels and preserves their alpha channel.
`colorRect` supports `dfAlpha`, `dfOpaque`, `dfAddAlpha`, and `dfMask`; `dfMask`
writes the low byte of the supplied value to the bitmap alpha channel. The
existing flip, grayscale, fill, blur, and color operations remain clipped to the
supplied rectangle. Mutating operations return a clipped updated `Rect` when
pixels were processed and `void` when the effective update area is empty.

`drawText(bitmap, font, x, y, text, color, ...)` rasterizes through the supplied
native `Font`'s selected real `FontFace`, converts the coverage to an explicit
mask, and rotates that mask when `Font.angle` is nonzero. `drawGlyph` accepts
grayscale masks with any declared color count from 1 through 256, normalizes
reduced palettes to 8-bit coverage, accepts full RGBA glyph masks for color
counts above 256, and applies the Bitmap's current font metrics to the glyph
origin. Both paths support antialias selection, signed alpha-face opacity, HDA,
`dfAlpha`/`dfOpaque`/`dfAddAlpha` face behavior, fallback handling for other
draw-face values, optional shadow offsets, and shadow-width box filtering.
Shadow and rotated-mask rasterization use the same clipped pixel blender as
ordinary text.

The native adapter exposes the ImageFunction operations registered in
`imageFunctionNative`; unsupported operation names return
`ErrUnsupportedNative`.

## Layer and window

[`layer_native.go`](../../internal/runtime/layer_native.go) bridges a bounded
tree/property/pixel/clip/fill/color/text/hit-test surface. New and resized layer
images use the C++/Rust neutral pixel colors by layer type, including
transparent-white defaults for ordinary layers and transparent-black defaults
for additive families. Complete C++ `Layer` behavior is not present. `Effect`
and `Filter` can be retained as state types, but compositor execution returns
`ErrUnsupportedLayerType`
([`compositor.go`](../../internal/runtime/compositor.go)).

Layer image-size properties and `setSizeToImageSize()` return `ErrInvalidLayer`
when the layer has no image buffer.

`Layer.beginTransition("crossfade", withchildren, source, options)` implements
the built-in crossfade provider for same-tree layers with matching image sizes
and required `options.time`; `Layer.beginTransition("spin", ...)` implements the
extNagano line-rotation provider with `time`, `type1`, `type2`, and `accel`
options. Other provider names return an explicit unsupported-provider error. A
supplied `options.callback` is sampled on transition updates (not at begin) as a
transition-relative clock initialized at zero; without it, the host clock is
used. `options.selfupdate:false` advances during `Session.AdvanceClock`, while
`true` advances during frame composition. The compositor interpolates or
nearest-neighbour transforms the main-layer image pixels; child images are not
transformed. Completion or `stopTransition()` exchanges image data, position,
and visibility; `withchildren:true` also exchanges subtrees, while `false`
preserves children at their tree positions. Completion calls
`onTransitionCompleted(dest, src)` with the original objects. Stopping an idle
layer is harmless.

`Layer.beginTransition("universal", ...)` is also supported when given a rule
image through `options.rule`; its grayscale values drive the reveal, and
`options.vague` controls the transition edge width. Rule images load from
project storage and may be resized to the layer dimensions. These providers
remain a bounded transition surface rather than arbitrary C++ plugin coverage.

`Layer.loadImages(storage, key?)` reads through the session Storage, decodes
PNG, JPEG (`.jpg`, `.jpeg`, `.jif`), GIF (first frame), BMP/DIB, TLG5, and the
bounded TLG6 subset into the layer's tightly packed non-premultiplied RGBA
image, updates image dimensions/clip bounds, and returns the image's available
tag dictionary or `null`. An omitted key preserves decoded alpha; RGB,
adaptive, palette-index, and matte keys use the bounded Go image/key paths. When
present, the C++/Rust-compatible `_m` mask sidecar replaces the decoded alpha
channel, and `_p` province sidecars are decoded and tiled to the main image
dimensions. When the main image and any sidecars resolve to stable mounted
archive entries, a processed-image cache hit can skip reading their contents.
The main image and sidecars share directory and archive checks within one
lookup. Later loads still observe new save files and loose resources, and each
layer owns its pixels independently.
Missing storage preserves `assets.ErrNotFound`; malformed images
preserve `assets.ErrMalformed`; unsupported extensions/codecs preserve
`assets.ErrUnsupported`. JXR is recognized by the native graphic extension order
but is unsupported because no Go decoder is present.

[`window_native.go`](../../internal/runtime/window_native.go) connects
runtime-owned `Window`/`WindowEx`-related state, geometry, monitor queries, and
deterministic event registration. This describes runtime state, not every OS
window service in C++.

`Session.Input` resolves inherited window handlers and dispatches mouse events
to the foremost hit-tested layer using layer-local coordinates. It tracks
enter/leave transitions and per-button release capture, respects
`Layer.eventTransparent`, and provides no-op native mouse event methods as
`super` targets for TJS overrides. This is the bounded script input path for
graphical button layers, not full OS window-message parity.

`Layer.light(light, contrast)` adjusts clipped RGB channels, clamps transformed
values to 0–255, and preserves alpha. The focused native behavior test verifies
representative adjusted colors, clamping, alpha preservation, and
transparent-pixel handling.

## Font and text rendering

[`font_native.go`](../../internal/runtime/font_native.go),
[`font.go`](../../internal/runtime/font.go), and
[`font_system.go`](../../internal/runtime/font_system.go) provide explicit font
selection, pure-Go system font discovery, and C++-style fixed fallback.
`FontBook` preserves explicit registrations and ordered comma candidates.
`FontSystem` resolves the game-requested family first; at initialization it
selects one available CJK family from a platform-specific ordered list and keeps
that fallback for the session. Glyph rendering never scans all registered
families per character.

The fixed fallback lists prioritize Microsoft YaHei UI/Microsoft YaHei/DengXian
on Windows, PingFang SC/TC/HK on iOS, PingFang and Hiragino families on macOS,
Noto Sans CJK and Source Han families on Linux, and Noto Sans CJK/Noto Sans on
Android. Family lookup applies Unicode NFKC normalization, case folding,
whitespace normalization, and common localized aliases such as `MS Gothic`/
`ＭＳ ゴシック`.

TTC collections are read face-by-face, retaining each valid real OpenType face
and reporting unsupported faces without discarding other usable fonts. The
scanner reads real TTF/OTF/TTC/OTC/dfont files from conventional Darwin, Linux,
and Windows font directories and registers their family names through
`golang.org/x/image/font/sfnt` and `opentype`.

Discovered faces and `ParseOpenType` factories use 72-DPI pixel sizing and full
TrueType hinting with grayscale antialiasing: this matches C++
`LayerBitmapImpl.cpp` setting `font.Hinting = true` and
`FreeTypeFontRasterizer.cpp` retaining antialiasing while enabling hinting. Each
`Layer` lazily creates and retains a stable default `Font` object when its
`font` property is first read; replacing the binding or invalidating the layer
releases that layer-owned native Font state.

Runtime text is rasterized into the native layer/bitmap pixel grid with
integer-origin baselines before the compositor copies those pixels to the
frame. `host/ebiten.go` uploads that frame and Ebitengine presents its logical
canvas; when the window/client dimensions do not match the logical frame,
Ebitengine's presentation scaling can still soften or enlarge glyph edges. This
remains a limitation; the host does not resample text separately. Custom
registered `FontFace` values retain their own rasterization settings.

`Layer.drawText(x, y, text, color, opacity, antialias, shadowLevel,
shadowColor, shadowWidth, shadowOffsetX, shadowOffsetY)` follows the
[Kirikiroid2Yuri `LayerIntf.cpp` contract](https://github.com/YuriSizuku/Kirikiroid2Yuri/blob/yuri/src/core/visual/LayerIntf.cpp),
forwarding opacity, antialiasing, shadow strength/color/width, and offsets. Its
shadow mask uses the [reference normalized radial blur
weights](https://github.com/YuriSizuku/Kirikiroid2Yuri/blob/yuri/src/core/visual/gl/blend_function.cpp#L362-L399)
in a transparent-padded glyph surface; this preserves the blurred edge and
offset pixels rather than clipping them to the glyph bounds. Higher
edge-emphasis values are preserved through filtering so the resulting mask can
reach full coverage, and signed blur widths retain the reference origin-shift
behavior. This supports `EdgeShadowDrawText`-style calls that pass edge
emphasis/color/extent through the shadow slots.

Native `Font` exposes `getTextWidth`, `getTextHeight`, and all four
`getEscWidth/HeightX/Y` methods. Escapement components rotate measured text
width and the absolute configured font height by `angle` in tenths of a degree,
matching C++ `LayerBitmapImpl.cpp`/`LayerIntf.cpp`. Measurement and
rasterization require a real selected face. Ruby shaping, full vertical-font
shaping, graphical-character parity, and complete C++ `TextRenderBase` behavior
remain unsupported.

## Composition architecture

The runtime owns layer state, image decoding, text rasterization, media
decoding, hit testing, and transition timing.
[`compositor.go`](../../internal/runtime/compositor.go) retains the complete CPU
pixel compositor and `FrameSnapshot` API. It is used by replay, explicit CPU
presentation, and as the fallback when GPU initialization fails.

Interactive Ebitengine presentation captures a borrowed `runtime.RenderPlan` in
one update tick. A plan contains ordered nodes, child-index topology, clips,
inherited binder target information, image offsets, and transition inputs. It
does not clone frame RGBA data: node and transition slices are borrowed until
the synchronous host consumes the plan.

`RenderPlan.StateHash` summarizes the captured layer tree and its visible image
content. `RenderPlan.StateHashValid` marks a hash produced by the runtime
capture path. `RenderPlan.StateHashStable` marks a repeated capture with the
same hash when the caller reuses its plan storage. The GPU compositor reuses
its current target for stable hashes; changing hashes and dynamic plans retain
the full composition path.

The runtime uses the game's nominal resolution for layer RGBA buffers, root
composition, transition buffers, image operations, text rasterization, and hit
testing. The host presents that frame at 1:1 physical pixels by default; the
`-window-scale` option changes the requested physical window size without
changing runtime pixels or script-visible coordinates.

The retired optimization-decision list (GPU RenderItem batching, CPU
dirty-region/tile cache, GPU transition migration) is recorded in
[development/performance-headless.md](../development/performance-headless.md);
its GPU benchmark measurements (`2bc4309`, `10fc6aa`) are referenced from
[development/performance.md](../development/performance.md).

## Frame pipeline

Every frame follows the same runtime stages:

1. TJS/KAG updates layer state, decoded assets, text, video frames, audio
   state, and input state.
2. Image APIs that have a GPU implementation record an ordered operation on the
   destination layer. The record contains source pixels, source dimensions,
   draw face, hold-alpha state, clip, blend parameters, and source revision.
3. `RenderPlan` captures the tree and keeps the ordered image records for the
   interactive GPU host. Source buffers use copy-on-write protection: a later
   CPU mutation receives a private buffer, so the queued operation keeps the
   pixels seen at its original script position.
4. The GPU host uploads the base layer once, applies copy/operate/affine/stretch
   records through reusable textures and shaders, then composites the resulting
   layer with the normal layer shader path.
5. CPU capture materializes the same records in order before the existing pixel
   compositor runs. A CPU request therefore has no dependency on the GPU host.

The CPU-owned stages are asset decode, text rasterization, video frame decode,
audio mixing, hit testing, and script-visible bitmap state. The GPU-owned stages
are interactive presentation texture uploads, deferred image operations, layer
blending, Motion affine composition, and GPU transitions. A layer can use the
GPU operation path while its text or video source was prepared by the CPU.
State changes that alter an operation's pixel meaning materialize that
operation first; geometry and presentation-only changes remain in the render
plan.

The GPU compositor uploads direct (non-premultiplied) runtime RGBA into cached
premultiplied textures. Uploads are selected by layer identity, dimensions, and
the runtime content hash, so callers may mutate an image directly and the next
plan observes the changed hash. Rule textures expand indexed rule bytes to RGBA
with the rule value in red and opaque alpha. Layer nodes carry the
device-pixel dirty rectangle from the runtime; a changed texture with a smaller
dirty rectangle is premultiplied and uploaded through a sub-image instead of
replacing the whole texture. Textures for layers absent from the current plan
are returned to a size-bucketed pool, which also releases textures for hidden
layers until they are visible again.

MotionPlayer source identities include the resource cache generation.
`clearCache` and `removeAllTextures` advance that generation, clear decoded and
derived image state, and invalidate the retained canvas before the next render
plan is built. GPU motion draws also carry the runtime viewport into target
clipping; this keeps the GPU path aligned with the CPU compositor's centered
viewport coordinates. SeparateLayerAdaptor uses source-backed GPU draw
descriptors for ordinary motion items, while grouped stencil content retains the
baked path required for its mask ordering. Each loaded Motion resource retains
its resolved PSB layer snapshot, so animated frames reuse the layer index
instead of rebuilding it during every descriptor build. During GPU capture,
`Motion.Player.clear(target)` records an image-clear marker in the render plan.
The host clears the cached GPU texture directly, so a per-frame Motion canvas
clear does not write the full CPU RGBA canvas before the deferred motion draw.

MotionPlayer item preparation follows KrKr2's mode-specific visibility masks:
regular Motion.Player content accepts node types 0, 11, and 12 (6145), while
emote-like content also accepts type 3 (6153). `completionType` remains part of
the render cache key but does not select the prepared-item mask.

## GPU composition contract

Interactive Ebitengine mode defaults to GPU. CPU composition remains available
for explicit CPU renderer, GPU initialization failure, and all headless replay.
The GPU compositor uses two render targets (ping-pong). A shader pass covering
the whole back target reads the front target directly. Partial passes copy
front to back first to preserve the surrounding pixels. `LayerOpaque` uses a
dedicated GPU copy: opacity 255 uses replace blending, while lower opacity uses
source-over after the source texture has been made opaque. Normal `LayerAlpha`
layers directly under a binder use Ebitengine source-over blending, preserving
the CPU compositor's fade semantics. Other supported layer modes and
transitions use Kage shaders with replace blending. Opaque-layer textures
preserve RGB while forcing alpha to 1 during premultiplication. Offscreen and
source images use unmanaged Ebitengine images, matching krkr2's independently
updated GPU textures.

Layer shaders receive the destination and source images plus uniforms for
opacity, source/destination rectangles, target layer type, and hold-alpha.
Supported blend modes are selected by the layer type, inherited binder target,
and hold-alpha. Effect and filter layers remain explicitly unsupported. Clip
intersection, absolute positions, child order, and transition-with-children
semantics follow the CPU compositor's observable rules.

Crossfade shaders receive destination/source textures and phase, including
opaque and zero-destination-opaque classifications. Mixed-alpha crossfade and
universal rule-reveal paths unpremultiply endpoint colors for the runtime's
straight-alpha interpolation, then premultiply the shader result before replace
blending. Withchildren endpoints track the live subtrees: whenever either
subtree's content changes, such as a script adding layers or a Motion player
advancing a frame, the subtree images are rebuilt before capture, matching
`tTJSNI_BaseLayer`'s per-paint `Complete()` calls. Transition ticks alone
advance only the render-plan revision, so static endpoints keep their cached
textures. Universal transition shaders receive destination/source/rule
textures, phase, vague, and the planned rule dimensions. Transitions are
therefore presented without a per-frame CPU readback; crossfade and universal
transitions are handled entirely by Kage shaders with destination/source/rule
textures participating directly in GPU composition. A transition that covers
the complete target writes the back target directly; partial transitions copy
the front target first so pixels outside the transition region remain intact.

## Reference implementation facts

The krkr2 renderer's compile-time default renderer is `software`. OpenGL is an
experimental renderer selected through configuration; it is not the default
fact on which krkrgo's presentation policy is based. krkrgo instead uses
Ebitengine's existing platform backends and Kage shaders, without adding an
OpenGL, Direct3D, Vulkan, Cocos2d-x, or cgo dependency.

## Performance and correctness notes

The CPU path still provides exact deterministic snapshots for replay and the
stable software reference used for parity tests. The GPU path avoids full-frame
CPU copies and readbacks during interactive presentation, while retaining
CPU-side preparation for text, bitmaps, video, and image APIs. Window layout
follows the runtime frame size, so presentation does not introduce an
additional resampling step. Interactive CPU presentation fingerprints
runtime-owned layer revisions, while the public exact capture API retains its
full visible-pixel fingerprint for callers that may mutate exported buffers
directly.

GPU render-plan capture reuses its node and child-index storage between ticks.
A stable plan can reuse the last successfully composed target on its first
repeat. Playing overlays keep a plan reusable while their visible IDs, geometry
and immutable decoded frame buffers match. Per-layer Motion targets, private
atlases, baked frame textures and transition endpoints are released after the
first composition that no longer uses them. Shared Motion atlases have a
separate retention policy.

GPU `withchildren` crossfade and universal transitions carry two local subtree
plans into the host compositor. The host renders each endpoint into retained
off-screen textures and applies the transition shader over those textures, so
subtree completion never materializes a full CPU RGBA endpoint during GPU
presentation.

Destination-dependent layer and transition shaders render into a separate
GPU target. A full-frame result replaces the current target; a partial result
copies back only its clipped rectangle, preserving the surrounding pixels.

GPU output is compared with the CPU reference using per-channel tolerances.
Exact bytes can differ across graphics drivers, shader precision, and
premultiplied intermediate rounding; such differences are expected and must not
alter layer order, visibility, alpha semantics, transition phase, or hit
testing.

Generic `Layer.copyRect`, `Layer.operateRect`, `Layer.affineCopy`, transparent
refresh fills, and supported filtered `Layer.stretchCopy` calls can stay in the
GPU plan. Their CPU equivalents remain the materialization path for replay, CPU
presentation, hit testing, and state-changing layer APIs. Source revisions and
reusable ping-pong textures keep successive operations ordered without a full
CPU image copy per call. `affineCopy(clear=true)` clears the target clip on the
GPU before applying its affine sample, matching the reference motion-layer
refresh path. Identity redraws through `Layer.assignImages` carry the source
base pixels and ordered deferred operations into the destination during GPU
capture, preserving the GPU plan across the reference layer-animation redraw
loop. Alpha hit tests sample supported queued operations and Motion draws at
 the queried point. Simple Motion draws with integral device-pixel translations
keep their GPU state after a hit test. Province hits and complex deferred draws
use full layer materialization. Static sources use the same copy-on-write base
snapshot, so an identity redraw does not allocate a second full RGBA surface. A
full-layer clear supersedes older queued image operations before the host
submits the plan.

## C++ comparison

These bridges cover selected C++ APIs. Explicit errors preserve boundaries
where Go cannot safely expose C++ pointers or where corresponding rendering
behavior is not implemented.

**C++ reference:** [Kirikiri Z source](https://github.com/krkrz/krkrz),
including the project graphics/layer/text implementation.

## Frame upscaling

krkrgo supports optional 2× frame post-processing after GPU composition. The
feature is disabled by default and selected with `-upscaler`.

```sh
krkrgo run -project <dir> -upscaler bilinear
krkrgo run -project <dir> -upscaler bicubic
krkrgo run -project <dir> -upscaler anime4k
```

`-anime4k` is an alias for `-upscaler anime4k`.

### Modes

| Mode | Backend | Cost | Notes |
|---|---|---|---|
| `off` | — | none | Default; existing native path |
| `bilinear` | Ebitengine `DrawImage` | one scaled draw plus edge strips | Linear 2× scaling |
| `bicubic` | Kage shader | one full-frame pass, 4×4 taps | Catmull-Rom 2× scaling |
| `anime4k` | Kage shader chain | five full-frame passes | Anime4K Fast/S CNN |

All enabled modes require the GPU renderer. The runtime composes at the game's
nominal resolution and the post-processor produces a 2× presentation frame;
`-window-scale` then controls the requested physical window size for that
frame.

### Pipeline

1. The runtime composes the frame at the game's nominal resolution.
2. `GPUCompositor` returns the composed `*ebiten.Image`.
3. `Game.composeGPUPlan` applies the selected `PostProcessor`.
4. The 2× result is cached by `RenderPlan.StateHash`.
5. `Game.Draw` presents the 2× image; input coordinates are scaled by
   `Game.outputScale`.

The host keeps runtime pixels at the nominal resolution while the presentation
scale is `2`. `Game.SetOutputScale(2)` updates the presentation output and
`InputPoller.scale`, so mouse and touch coordinates continue to map to the
runtime layer coordinates.

### PostProcessor interface

```go
type PostProcessor interface {
    Process(src *ebiten.Image) (*ebiten.Image, error)
    Reset()
    Deallocate()
}
```

Implementations own their output texture. `Process` reuses preallocated
textures, vertices, and draw options when the source size is unchanged.

### Bilinear

[`scalers.go`](../../internal/host/scalers.go) draws the source to a 2× target
with linear sampling. A second set of edge strips copies the source's outer
rows and columns to the output border, keeping opaque frames opaque at the
edges.

### Bicubic

[`scalers.go`](../../internal/host/scalers.go) implements a Catmull-Rom 4×4
kernel in Kage:

- Destination pixel `(X, Y)` maps to source coordinate `(X / 2, Y / 2)`.
- Four source taps per axis are weighted with the Catmull-Rom kernel.
- Sampling is clamped to the source bounds.
- Edge strips are copied to the output border, matching the bilinear edge fix.

### Anime4K Fast/S

[`anime4k.go`](../../internal/host/anime4k.go) implements the upstream Anime4K
Fast/S network as five Kage passes:

| Pass | Operation |
|---|---|
| 1 | 4×3×3×3 convolution |
| 2 | 4×3×3×8 convolution with ReLU split |
| 3 | 4×3×3×8 convolution with ReLU split |
| 4 | 4×3×3×8 convolution with ReLU split |
| 5 | Depth-to-Space 2× and source blend |

Kage offscreen textures are RGBA8. Feature values are encoded with an offset
range of `[-2, 2]`, giving a quantization step of about `0.0157`. Passes 2–4
decode the previous pass, apply positive and negative ReLU branches, and encode
the result.

The final pass maps destination `(X, Y)` to source `(floor(X/2), floor(Y/2))`
and selects the feature channel with `(X mod 2) + (Y mod 2) * 2`. The selected
channel is added to a bilinear sample of the original frame.

The processor allocates two 1× feature textures and one 2× output texture. It
reuses vertices, indices, and draw options across frames. `DrawTrianglesShader`
still has fixed internal Ebitengine submission allocations; the host code adds
no per-frame maps or slices.

### Cache and fallback

- The 2× output is keyed by `RenderPlan.StateHash`.
- A stable hash reuses the cached output and skips all shader work.
- A source-size change reallocates the feature and output textures.
- Shader compilation failure, processing failure, or GPU initialization failure
  disables the upscaler and restores native scaling.
- `Reset` releases intermediate and output textures while keeping compiled
  shaders.

### Limitations

- GPU renderer only. `-renderer cpu` with an enabled upscaler is rejected.
- Fixed 2× output. `3×` and `4×` are not supported by these modes.
- Whole-frame processing includes text and UI.
- No temporal history, motion vectors, or per-layer processing.
- Anime4K uses RGBA8 intermediates; upstream uses FP16 and may produce slightly
  different results.
- Ebitengine does not expose native FP16 offscreen textures.

### Licensing

[`ANIME4K_LICENSE`](../../internal/host/ANIME4K_LICENSE) contains the MIT
notice for the Anime4K Fast/S weights and algorithm. Magpie is GPL-3.0 and is
not copied into this repository.

### Verification

```sh
go test ./internal/host
go test ./internal/krkrgocli
```

The host tests cover shader compilation, output size, reset, nil input, and
scaler mode dispatch. Cross-platform verification uses:

```sh
GOOS=darwin GOARCH=amd64 go build ./...
GOOS=windows GOARCH=amd64 go build ./...
GOOS=linux GOARCH=amd64 go build ./...
```
