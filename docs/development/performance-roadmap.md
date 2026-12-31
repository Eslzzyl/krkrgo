# 引擎性能与兼容性后续计划

目标平台为 Windows、Linux、macOS、Android 和 iOS。CPU 合成、确定性回放和官方 Kirikiri Z 的脚本行为分别作为像素、时序和兼容性基准。下文记录待完成的工作，按依赖和风险排序。

| 优先级 | 先决条件 | 交付目标 |
| --- | --- | --- |
| P0 | 可复现的脚本、媒体样本或原生测试环境 | 解决存档完整性、权限、播放时序和脚本行为问题；建立可比的测量基线 |
| P1 | P0 中对应的正确性用例、统计与平台构建环境 | 五平台硬解首版、有界媒体队列、按需读取、图像缓存和增量渲染 |
| P2 | P1 的帧所有权、资源生命周期及设备数据 | YUV 直传、外部纹理、按需调度和低功耗路径 |

## 现有基础

GPU 路径可在第一次重复提交时复用已合成的画面。可见视频的 ID、位置、尺寸和帧缓冲区保持一致时，播放中的视频也可以复用渲染计划。全屏替换型着色器可以直接写入后备目标。每层独占的 Motion 资源与过渡端点随合成需求释放。输入命中先检查几何范围，再按需读取像素。TJS GC 标记可以直接访问有效成员值。

媒体路径仍采用 FFmpeg 软件解码。静态音频按批转换为 int16，最终 PCM 仍常驻内存。iOS 动态库候选包含应用内 Framework。五平台硬解的首个里程碑是**可观测的后端选择、可供 CPU 读取的帧，以及硬件失败后连续的软件播放**。

## P0：先建立正确性和测量基线

### 存档与移动端生命周期

| 问题与入口 | 方案和前置条件 | 验收 |
| --- | --- | --- |
| iOS 覆写短存档会留下旧尾部；`ios/SecurityScopedStorage.swift`、`internal/runtime/save_storage.go` | 区分整文件替换与区间写。整文件优先在同目录写临时文件并原子替换；验证文件提供方的协调、截断和安全作用域要求 | `abcdef` 覆写为 `xy` 后重新打开得到两字节；覆盖空文件、偏移写入、写入失败、重启读档与原存档完整性 |
| Android 目录授权；`MainActivity.kt`、`storage/ContentUriStorage.kt` | 按系统返回的读写授权持久化 URI 权限，明确提示授权失败、权限撤销及仅读目录的存档位置 | 分别选择可写和仅读的文档树；杀进程后读写存档；撤销权限后可重新授权 |
| Android 游戏退出；`mobile/krkrgo/bridge.go`、`MainActivity.kt` | 宿主观察 `GameExitRequested()`，按生命周期停止音频、关闭旧会话、解绑视图并返回启动器；对照 iOS `Views.swift` 和 `AppState.swift` | 连续启动、游戏内退出、重新打开十次；旧音频停止、会话计数归零、无重复回调；覆盖后台退出 |
| iOS 主线程启动；`ios/AppState.swift`、`internal/krkrgocli/runtime.go` | 将项目检查、读档和 `session.Startup` 移出 SwiftUI 主线程，主线程提交界面和图形状态。为取消、错误和打开新项目设计独立的作用域与会话归属 | 大型 XP3 启动期间界面响应取消，快速切换项目后呈现最后一次选择；失败后安全作用域及会话成对释放 |

前两项使用真实文件提供方、进程重启和失败注入验收。后两项需 Android 和 iOS 原生工具链、设备及生命周期跟踪。

### 播放、画面和脚本

- **视频循环与选帧**：`internal/runtime/video.go` 的循环会折返逻辑时钟。为 FFmpeg 同步执行 seek、清空旧音频和待呈现帧、重置解码状态；`internal/media/ffmpeg/decoder.go` 按目标 PTS 选择最新到期帧，保留未来帧。先准备带时间码和音频脉冲的测试流。覆盖整片循环、片段循环、跨多帧推进、非零首 PTS、倍速、暂停、跳转和 EOF；断言帧号、音频时间、period 与结束事件的次序。对照 `reference/krkrz/visual/win32/VideoOvlImpl.cpp` 和 krkr2 的相应实现。
- **VideoOverlay 缩放**：`internal/host/gpu_compositor.go` 目前按图像尺寸裁切，需按 `internal/runtime/video.go` 的 CPU 映射实现目标矩形到源像素的变换。用四色 2×2 帧验证放大、缩小、负坐标、局部裁剪、透明度和多视频叠放；比较 CPU 和 GPU 输出。
- **KAG 跳过的分支**：`internal/runtime/kag_execution.go` 在执行普通标签的 `cond` 前判定分支活跃状态；控制标签仍维护嵌套和 `elsif` 选择。用 `[if exp="false"][emit cond="missingFunction()"][endif]` 验证跳过表达式；另测有副作用的条件、嵌套和首个成立分支。对照 `reference/krkr2-main/cpp/core/base/KAGParser.cpp` 和 `reference/krkrz_rs/crates/krkrz_runtime/src/kag_parser.rs`。
- **Timer 事件参数**：对照 `reference/krkrz/utils/TimerIntf.cpp` 与 `base/EventIntf.h`，在 `internal/runtime/timer_native.go` 给 action owner 传一个事件字典，`type="onTimer"`，`target` 绑定定时器自身；定时器对象的 `onTimer` 仍接收零个参数。验证默认和自定义动作名、目标身份、回调内禁用与销毁。

### 测量方法

沿用 [窗口统计](performance.md) 和 [无窗口基准](performance-headless.md)。固定提交、构建选项、素材、逻辑时间、分辨率、显示刷新率及设备电源模式，分别记录冷启动和预热后的运行。每组报告 P50/P95/P99、最大值、分配量与峰值内存。构造静态对话、Opaque 根层加多张局部 Alpha 图、动态文字、Motion、含子层过渡、视频同时播放 BGM 等场景。

1. 记录 Update、脚本、捕获、合成、音频供给和提交时间。补充每帧完整目标复制字节、缓存命中、强制生成 CPU 像素的原因、Go GC 暂停与 TJS 标记耗时。`WritePixels` 以相邻累计值之差计算请求数和字节数。
2. 记录媒体后端、解码/转换时间、队列深度、丢帧、音频欠载、音画时间差和切换原因。以相同流、相同播放时长对比软件与硬件路径。
3. GPU 执行与实际显示时间由平台工具采集。移动设备补充持续播放时的温度、功耗与频率变化。Go 提交耗时和显存估算分别标注，硬件数据独立报告。

## P1：媒体、渲染和资源管线

### 五平台 FFmpeg 硬件解码

前置工作：在 `scripts/build-ffmpeg.sh` 按目标开启后端，检查系统依赖许可清单和打包结果，保留纯软件构建。`internal/media/ffmpeg/loader.go` 以可选能力绑定新接口，检查当前 ABI 的结构布局、回调生命周期和符号可用性。按实际编解码器、profile、像素格式和分辨率探测；保留现有 WMV、MPEG、软件回放及 AlphaMovie 路径。参考 [硬件解码调研](../research/ffmpeg-gpu-acceleration.md) 与 [FFmpeg 示例](https://github.com/FFmpeg/FFmpeg/blob/master/doc/examples/hw_decode.c)。

| 平台 | 首选后端 | 平台验收重点 |
| --- | --- | --- |
| Windows | D3D11VA | 系统 DLL、适配器选择、设备丢失、集显与独显 |
| Linux | VA-API | libva 依赖、渲染节点权限、无可用设备时的软件路径 |
| macOS | VideoToolbox | 动态库签名、设备支持的格式、硬件帧释放 |
| iOS | VideoToolbox | 应用 Framework 嵌入和签名、真机打开、后台恢复与内存压力 |
| Android | MediaCodec | JNI 环境、实际可取回的输出格式、Surface 生命周期、前后台切换 |

实现顺序：

1. 在 `decoder.go` 枚举解码器硬件配置，选择设备与输出格式；记录请求、实际后端和失败原因。提供明确的软件模式供对照与确定性回放使用。
2. 为设备、解码器、帧池和在途帧定义释放顺序。支持取回的硬件帧通过 `av_hwframe_transfer_data` 等后端接口进入 CPU 可读路径，再复用 `video.go` 的转换。Android 区分 MediaCodec 可读缓冲和 Surface 输出；仅提供 Surface 的设备先走软件兼容路径。
3. 初始化失败时进入软件解码。运行中设备失效时从可定位的关键帧重新解码到目标 PTS，丢弃旧队列，保持脚本时钟、音频和事件连续。向上层区分媒体损坏、缺少设备和格式不支持。

每个平台分别用一个硬件支持样本、一个软件兼容样本和一个强制失败场景验收。检查实际后端、首帧、时长、色彩、跳转、循环、音画同步、关闭释放和软件回退；对比 P0 指标后决定默认策略。候选文件名测试与设备播放测试各自记录。

### 有界解码与流式 I/O

- **后台视频队列**：`VideoOverlay` 锁内的同步 demux、decode 和 `sws_scale` 占用更新及混音等待时间。以每路单一解码所有者、有限帧数和字节数的 PTS 队列替代；seek、重开、关闭时按代次取消，主线程按逻辑时钟发布帧和事件，回放使用同步时钟。慢解码注入下检查混音线程等待、队列上限、旧帧泄漏、丢帧策略和退出后工作线程数量。
- **按区间读取**：`internal/runtime/video.go` 与 `internal/media/ffmpeg/avio.go` 当前整文件读取并再次复制，受 256 MiB 输入上限约束。为普通文件、URI 和 XP3 提供带长度的可定位读取器；`internal/assets/xp3.go` 对未压缩段按偏移读取，压缩段使用有界缓存，保持跨段及资源过滤语义。验证大于 256 MiB 的视频、随机 seek、短读、末尾、取消和错误传播；固定缓冲容量后，输入缓存峰值应与影片长度无关。参见[远程资源流式传输](../research/remote-asset-streaming.md)。
- **长音频**：在读取器和取消机制就绪后，为 BGM 和长语音增加 PCM 环形缓冲；短音效继续预解码。限制 `internal/runtime/services.go` 并发解码任务，取消已被新播放请求替代的任务。对比 `.sli` 循环点、标签、样本查询、seek、暂停和快速切曲；断言缓冲上限及无旧曲回调。

### 渲染和缓存

| 工作 | 前置条件与实现 | 验收 |
| --- | --- | --- |
| 局部 Alpha 合成 | 为 `internal/host/gpu_compositor_benchmark_test.go` 补充 Opaque 根层与嵌套层。以 CPU 混合公式筛选可直接绘制的组合，其余评估局部目标和分块合成 | 固定场景的 `gpu_target_copies` 和复制字节下降；逐像素覆盖半透明背景、holdAlpha、特殊混合、裁剪和前后顺序 |
| 增量 RenderPlan | `internal/runtime/render_plan.go` 维护拓扑、变换与内容版本、变更队列和过渡端点依赖；复用未变化的视频摘要和子树。先明确借用图像有效期与脚本直接写入行为 | 在千层静态场景移动一个叶节点时，记录访问节点数与分配量；重排、隐藏、换根、源 Bitmap 更新、嵌套过渡与全量捕获结果一致 |
| Motion 命中 | 有效范围内的指针仍可能要求整层像素。对简单变换做单点采样，复杂遮罩采用可失效命中图，保留精确 CPU 路径 | 与完整光栅结果比较透明阈值、province、mask、变换、父层外子层、`onHitTest` 拒绝与嵌套事件；统计每次移动的整层生成次数 |
| `graphicCacheLimit` | `internal/runtime/system_native.go` 将新值同步到实际存储缓存；明确图像和 XP3 的独立策略。缩小时立即逐出，零值禁用缓存读取与写入 | 预热后通过脚本降低限额、设零、恢复；检查条目数、驻留字节和重新读取行为，XP3 段缓存保持独立 |
| 图像加载与共享 | `layer_load_images_native.go` 先解析规范资源身份，再查处理后缓存；主图、mask、province、搜索顺序和资源版本共同决定有效性。`graphic_cache.go` 先判断大小再复制，缩短持锁时间，引入不可变像素与写时复制 | 重复命中无需重新读取内容；切换搜索路径、替换附图后获得新结果。修改一个 Layer 后其他实例像素保持原值；记录命中读字节及分配量 |
| 统一内存预算 | 分项计量 CPU 图像、每个 XP3、上传暂存、纹理池、Motion 图集、过渡、后处理与解码队列。现有普通纹理池上限 256 MiB、各图像缓存默认 64 MiB，需增加进程总预算和移动端内存告警处理 | 多次切换高分辨率场景后驻留量收敛；施加压力优先释放可重建资源，统计活动与空闲资源；恢复后画面和声音连续 |

## P2：减少传输与空闲唤醒

- **YUV 上传**：在帧格式和生命周期明确后，将 YUV420P/NV12 打包为纹理平面，由 Kage 转换。覆盖 stride、奇数尺寸、色度位置、BT.601/709、全幅与限幅。1920×1080 的 8 位紧密打包帧，RGBA 约 7.91 MiB，4:2:0 约 2.97 MiB，理论载荷减少 62.5%。验收以实际上传字节、色条误差、转换耗时和功耗为准。
- **外部纹理**：先验证 Ebitengine 后端能否导入、同步和释放解码资源，再分别评估 D3D 纹理、DMA-BUF、Metal/CoreVideo、AHardwareBuffer 与 Surface。验证跨线程同步、帧复用、设备重建、截图和 CPU 像素访问。保留可读帧路径作为兼容方案。
- **调度**：桌面 GPU 的 `SyncWithFPS` 会让静态画面随高刷新率执行整轮逻辑。先统计 `tickSnapshot` 分配、`advanceLayerTransitionsDeferred` 扫描和鼠标坐标祖先遍历；再引入活跃过渡集合、按需推导局部坐标、独立显示与逻辑时钟。检查 60/120/144 Hz 的静态唤醒、输入延迟、Timer 顺序、脚本可见坐标、音频连续性和确定性回放。参见[现代动画与渲染架构](../research/modern-animation-rendering.md)。
