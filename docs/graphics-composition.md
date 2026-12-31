# Graphics Composition: CPU and GPU

This document records the composition contract and the implementation facts used by
krkrgo. The CPU compositor remains the semantic reference for headless execution,
while interactive presentation uses the GPU path by default.

## Current architecture

The runtime owns layer state, image decoding, text rasterization, media decoding,
hit testing, and transition timing. `internal/runtime/compositor.go` retains the
complete CPU pixel compositor and `FrameSnapshot` API. It is used by replay,
explicit CPU presentation, and as the fallback when GPU initialization fails.

Interactive Ebitengine presentation captures a borrowed `runtime.RenderPlan` in one
update tick. A plan contains ordered nodes, child-index topology, clips, inherited
binder target information, image offsets, and transition inputs. It does not clone
frame RGBA data: node and transition slices are borrowed until the synchronous host
consumes the plan.

`RenderPlan.StateHash` summarizes the captured layer tree and its visible image content.
`RenderPlan.StateHashValid` marks a hash produced by the runtime capture path.
`RenderPlan.StateHashStable` marks a repeated capture with the same hash when
the caller reuses its plan storage.
The GPU compositor reuses its current target for stable hashes; changing hashes
and dynamic plans retain the full composition path.

The runtime uses the game's nominal resolution for layer RGBA buffers, root
composition, transition buffers, image operations, text rasterization, and hit
testing. The host presents that frame at 1:1 physical pixels by default; the
`-window-scale` option changes the requested physical window size without
changing runtime pixels or script-visible coordinates.

## Frame pipeline

Every frame follows the same runtime stages:

1. TJS/KAG updates layer state, decoded assets, text, video frames, audio state,
   and input state.
2. Image APIs that have a GPU implementation record an ordered operation on the
   destination layer. The record contains source pixels, source dimensions, draw
   face, hold-alpha state, clip, blend parameters, and source revision.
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
blending, Motion affine composition, and GPU transitions. A layer can use the GPU
operation path while its text or video source was prepared by the CPU.
State changes that alter an operation's pixel meaning materialize that operation
first; geometry and presentation-only changes remain in the render plan.


The GPU compositor uploads direct (non-premultiplied) runtime RGBA into cached
premultiplied textures. Uploads are selected by layer identity, dimensions, and the
runtime content hash, so callers may mutate an image directly and the next plan
observes the changed hash. Rule textures expand indexed rule bytes to RGBA with the
rule value in red and opaque alpha. Layer nodes carry the device-pixel dirty
rectangle from the runtime; a changed texture with a smaller dirty rectangle is
premultiplied and uploaded through a sub-image instead of replacing the whole
texture. Textures for layers absent from the current plan are returned to a
size-bucketed pool, which also releases textures for hidden layers until they are
visible again.

MotionPlayer source identities include the resource cache generation. `clearCache`
and `removeAllTextures` advance that generation, clear decoded and derived image
state, and invalidate the retained canvas before the next render plan is built.
GPU motion draws also carry the runtime viewport into target clipping; this keeps
the GPU path aligned with the CPU compositor's centered viewport coordinates.
SeparateLayerAdaptor uses source-backed GPU draw descriptors for ordinary motion
items, while grouped stencil content retains the baked path required for its
mask ordering.
Each loaded Motion resource retains its resolved PSB layer snapshot, so animated
frames reuse the layer index instead of rebuilding it during every descriptor
build.
During GPU capture, `Motion.Player.clear(target)` records an image-clear marker in
the render plan. The host clears the cached GPU texture directly, so a per-frame
Motion canvas clear does not write the full CPU RGBA canvas before the deferred
motion draw.

MotionPlayer item preparation follows KrKr2's mode-specific visibility masks:
regular Motion.Player content accepts node types 0, 11, and 12 (6145), while
emote-like content also accepts type 3 (6153). `completionType` remains part of
the render cache key but does not select the prepared-item mask.

## GPU composition contract

Interactive Ebitengine mode defaults to GPU. CPU composition remains available for
explicit CPU renderer, GPU initialization failure, and all headless replay. The GPU
compositor uses two render targets (ping-pong). A shader pass covering the whole
back target reads the front target directly. Partial passes copy front to back
first to preserve the surrounding pixels. `LayerOpaque` uses a dedicated GPU copy:
opacity 255 uses replace blending, while lower opacity uses source-over after the
source texture has been made opaque. Normal `LayerAlpha` layers directly under a
binder use Ebitengine source-over blending, preserving the CPU compositor's fade
semantics. Other supported layer modes and transitions use Kage shaders with
replace blending. Opaque-layer textures preserve RGB while forcing alpha to 1
during premultiplication. Offscreen and source images use unmanaged Ebitengine
images, matching krkr2's independently updated GPU textures.

Layer shaders receive the destination and source images plus uniforms for opacity,
source/destination rectangles, target layer type, and hold-alpha. Supported blend
modes are selected by the layer type, inherited binder target, and hold-alpha. Effect
and filter layers remain explicitly unsupported. Clip intersection, absolute
positions, child order, and transition-with-children semantics follow the CPU
compositor's observable rules.

Crossfade shaders receive destination/source textures and phase, including opaque
and zero-destination-opaque classifications. Mixed-alpha crossfade and universal
rule-reveal paths unpremultiply endpoint colors for the runtime's straight-alpha
interpolation, then premultiply the shader result before replace blending.
Withchildren endpoints track the live subtrees: whenever either subtree's content
changes, such as a script adding layers or a Motion player advancing a frame, the
subtree images are rebuilt before capture, matching `tTJSNI_BaseLayer`'s per-paint
`Complete()` calls. Transition ticks alone advance only the render-plan revision,
so static endpoints keep their cached textures.
Universal transition shaders receive destination/source/rule textures, phase,
vague, and the planned rule dimensions. Transitions are therefore presented
without a per-frame CPU readback. A transition that covers the complete target
writes the back target directly; partial transitions copy the front target first
so pixels outside the transition region remain intact.

## Reference implementation facts

The krkr2 renderer's compile-time default renderer is `software`. OpenGL is an
experimental renderer selected through configuration; it is not the default fact on
which krkrgo's presentation policy is based. krkrgo instead uses Ebitengine's
existing platform backends and Kage shaders, without adding an OpenGL, Direct3D,
Vulkan, Cocos2d-x, or cgo dependency.

## Performance and correctness notes

The CPU path still provides exact deterministic snapshots for replay and the stable
software reference used for parity tests. The GPU path avoids full-frame CPU copies
and readbacks during interactive presentation, while retaining CPU-side preparation
for text, bitmaps, video, and image APIs. Window layout follows the runtime frame
size, so presentation does not introduce an additional resampling step.
Interactive CPU presentation fingerprints runtime-owned layer revisions, while the
public exact capture API retains its full visible-pixel fingerprint for callers that
may mutate exported buffers directly.
GPU render-plan capture reuses its node and child-index storage between ticks.
A stable plan can reuse the last successfully composed target on its first repeat.
Playing overlays keep a plan reusable while their visible IDs, geometry and
immutable decoded frame buffers match. Per-layer Motion targets, private atlases,
baked frame textures and transition endpoints are released after the first
composition that no longer uses them. Shared Motion atlases have a separate
retention policy.
GPU `withchildren` crossfade and universal transitions carry two local subtree
plans into the host compositor. The host renders each endpoint into retained
off-screen textures and applies the transition shader over those textures, so
subtree completion never materializes a full CPU RGBA endpoint during GPU
presentation.

GPU output is compared with the CPU reference using per-channel tolerances. Exact
bytes can differ across graphics drivers, shader precision, and premultiplied
intermediate rounding; such differences are expected and must not alter layer order,
visibility, alpha semantics, transition phase, or hit testing.

Generic `Layer.copyRect`, `Layer.operateRect`, `Layer.affineCopy`, transparent
refresh fills, and supported filtered `Layer.stretchCopy` calls can stay in the GPU plan. Their CPU equivalents
remain the materialization path for replay, CPU presentation, hit testing, and
state-changing layer APIs. Source revisions and reusable ping-pong textures keep
successive operations ordered without a full CPU image copy per call.
`affineCopy(clear=true)` clears the target clip on the GPU before applying its
affine sample, matching the reference motion-layer refresh path.
Identity redraws through `Layer.assignImages` carry the source base pixels and
ordered deferred operations into the destination during GPU capture, preserving
the GPU plan across the reference layer-animation redraw loop. Alpha hit tests
sample the queued operations at the queried point, so a full layer materialization
is reserved for province hits or deferred forms that cannot be evaluated locally.
Static sources use the same copy-on-write base snapshot, so an identity redraw
does not allocate a second full RGBA surface. A full-layer clear supersedes older
queued image operations before the host submits the plan.

## Ten-item optimization status

### GPU RenderItem 与批量绘制（跳过）

当前 GPU path 已使用稳定 `RenderPlan`、纹理缓存和原生图层直接绘制；对应收益已在 `2bc4309` 和 `10fc6aa` 的 GPU benchmark 中测量。独立 RenderItem 批量绘制需要跨多个异构纹理组织 Ebitengine draw call，当前 backend 没有可复用的统一纹理槽，新增方案无法取得稳定的完整回放收益。本项跳过。

### CPU dirty-region / tile cache（跳过）

CPU compositor 的 layer mutation 当前没有统一的 dirty-rect 传播，父子 transform、clip、province、transition 和 `onPaint` 都会影响可见范围。新增区域缓存需要改变 layer 状态接口与失效流程，当前 `ComposeFullFrame` 基准没有可安全复用的区域信息。本项跳过。

### GPU transition 全量迁移（已具备，跳过重复改动）

当前 crossfade 和 universal transition 已由 Kage shader 处理，destination/source/rule 纹理直接参与 GPU 合成，transition path 没有逐帧 CPU readback。该能力已存在于当前实现，重复迁移没有新的可测量改动。本项记录为跳过。
