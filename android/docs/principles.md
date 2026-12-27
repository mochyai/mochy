# Android 设计原则与五层架构规范

这篇定义 `android/` 长期不变的工程规则：客户端如何对接后端三种形态、五层严格单向架构的边界、`WEB-PIXEL-PARITY` 与 `ANDROID-NATIVE-R1/R2` 的取舍边界，以及接口接缝与并发不变量。

每条规则都对应三件事：**规则是什么**、**违反会出什么后果**、**靠什么机械检查守住**。

## 1. 产品定位与三种服务端形态衔接

Mochy Android 客户端的职责是让用户离开电脑也能像在真人 IM 里一样掌控对话与 agent：实时跟进流式回复与工具执行、在对话树任意节点分叉并行、查看与管理云空间和远程电脑环境、接收后台运行进度与完成通知。

后端遵守“一份代码三种部署形态”，Android 客户端用**同一套代码**通过 `/api/capabilities` 动态感知服务端形态，不在业务层硬编码环境分支：

| 服务端形态 | `/api/capabilities` 特征 | Android 客户端行为 |
|---|---|---|
| `single`（单机自部署） | `identity` 为 `builtin` 或 `oidc` | 支持接入；通过 Custom Tabs / `AuthTabIntent` 走 OAuth2 Authorization Code + PKCE（`S256`，回调 `mochy://auth/callback`）完成登录，凭据密文存入 Android Keystore。 |
| `cloud`（云端多实例） | `identity` 为 `oidc`，可带 `cloud_space`、多机器等能力 | 默认官方快捷入口与自定义企业域名走同一套 `/api/capabilities` 探测与 PKCE 链路；断线续读依赖 AG-UI 1.0 游标与 remnant，不依赖单实例内存态。 |
| `desktop`（个人桌面进程） | `identity == "local"`（仅本机启动令牌） | 探测到 `identity == "local"` 时在连接面板给出明确友好的提示并阻断登录，引导用户连接 `single` 或 `cloud` 服务端，避免落入半残废鉴权态。 |

**多服务端与多账号隔离不变量**：一切会话态、缓存、SSE 连接与内存 Store 均以 `(serverId, userSub)` 二元组为隔离边界。侧栏顶部的服务端切换胶囊仅在已保存服务端数量 `servers.size > 1` 时渲染，单服务端用户零额外视觉干扰。

## 2. 五层严格单向架构（依赖方向等于调用方向）

Kotlin 的 `package` 本身不阻止跨包 `public` 访问；如果不把分层边界写成编译/单测门禁，UI 组件迟早直接抓 HTTP 客户端、Store 之间互相订阅形成死锁环、Feature 之间长出网状耦合。

因此 `com.mochy.android` 下所有生产源码必须且只能归属以下五层（含 `L2.1` 与 `L2.5` 两个纯粹视图底座子层），依赖箭头严格向下：

```mermaid
flowchart TD
    L4["L4 Composition Root (com.mochy.android.app.**)"]
    L3["L3 Isolated Features (com.mochy.android.features.&lt;name&gt;.**)"]
    L25["L2.5 Shared UI Panels &amp; Primitives (com.mochy.android.shared.**)"]
    L21["L2.1 DesignSystem (com.mochy.android.designsystem.**)"]
    L2["L2 Domain Stores (com.mochy.android.stores.**)"]
    L1["L1 Transport &amp; Persistence (com.mochy.android.transport.**)"]
    L0["L0 Domain (com.mochy.android.domain.**)"]

    L4 --> L3
    L4 --> L25
    L4 --> L21
    L4 --> L2
    L4 --> L1
    L4 --> L0

    L3 --> L25
    L3 --> L21
    L3 --> L2
    L3 --> L0

    L25 --> L21
    L25 --> L0

    L21 --> L0

    L2 --> L1
    L2 --> L0

    L1 --> L0
```

### 2.1 各层职责与硬边界

| 层级与包前缀 | 允许依赖的本模块层 | 核心职责与代表模块 | 硬性禁令（机械检查） |
|---|---|---|---|
| **L0 Domain**<br>`com.mochy.android.domain.**` | 无（`[]`） | 纯 Kotlin 领域模型、协议事件与契约、RFC 7636 `PKCE`、流式折叠器 `AGUIStreamReducer`、会话树二维有向图布局 `ConversationMapLayoutEngine`、定时规则 `MonitorSchedule`、云空间路径规范 `CloudSpacePathRules`、工具友好名目录 `MochyToolNameCatalog` | 严禁出现 `android.*`、`androidx.*`、`okhttp3.*`、`SharedPreferences`、`KeyStore`（`ArchitectureGuardTest`） |
| **L1 Transport & Persistence**<br>`com.mochy.android.transport.**` | `[domain]` | 外部 I/O 与平台凭据唯一出入口：`HTTPClient`、`SSEClient`、`TerminalSessionClient`（`terminal.v1` WebSocket）、`MediaDataClient`、各领域 API Client、`CredentialStore` 接口 + `KeystoreCredentialStore`（`AES/GCM/NoPadding`）与 `InMemoryCredentialStore` + 契约测试、`LocalPreferencesPersistence`、Custom Tabs 启动桥 | 唯一允许 import `okhttp3.*`、`SharedPreferences`、`java.security.KeyStore`、`javax.crypto.*`、`androidx.browser.*` 的层；严禁反向依赖 Store 或 UI（`ArchitectureGuardTest`） |
| **L2 Domain Stores**<br>`com.mochy.android.stores.**` | `[domain, transport]` | `StateFlow` 状态持有者与命令协调：持有 `private` 的 L1 Client 执行请求并将结果折叠进不可变 UI State；管理当前 `(serverId, userSub)` 绑定的 `CoroutineScope` | 1. 严禁 Store 之间互相 import 或引用任何其他 `*Store` 类型；<br>2. 严禁暴露非 `private` 的 `*Client` 属性或 getter；<br>3. 严禁触碰 Compose UI（`ArchitectureGuardTest`） |
| **L2.1 DesignSystem**<br>`com.mochy.android.designsystem.**` | `[domain]` | OKLCH 色彩数学与 7 组强调色预设 + 自定义色、明暗语义 Token、4 级中性墨水色、`.workspace-raised` 材质与顶边高光、Plus Jakarta Sans 字体（强制 `liga 0, clig 0, calt 0`）、18 家模型厂商徽标、114 枚对齐 Web 的矢量图标、Canvas 动态符号（`AgentSymbol`、`CompactSymbol`、`ThinkingSparks`、`StatusLamp`）、弹簧动效曲线 | 唯一允许定义 `Color(0x...)` 与 `.sp` 字面量的层；严禁 import `transport`、`stores`、`shared`、`features`、`app`（`ratchet.sh` + `ArchitectureGuardTest`） |
| **L2.5 Shared**<br>`com.mochy.android.shared.**` | `[domain, designsystem]` | 跨 Feature 复用的无状态/受控原语与面板：`navigation`、`feedback`、`media`、`markdown`、`workspace`（如 `FilePreviewPane`）、`pairing`（配对向导面板）、`serverconnect`（服务端连接面板） | 严禁 import `features`、`stores`、`transport`；一切数据经不可变参数传入、操作经函数回调传出（`ArchitectureGuardTest` + `composable_io`） |
| **L3 Isolated Features**<br>`com.mochy.android.features.<name>.**` | `[domain, stores, designsystem, shared]`（仅限自身 `<name>` 内部互引） | 六大独立业务特性：`sidebar`、`chat`、`cloudspace`、`environments`、`settings`、`onboarding`。订阅 L2 Store 的 `StateFlow`，组合 L2.1/L2.5 原语完成界面与交互状态机 | `allowedFeatureEdges = []`：严禁 import 任何其他 `features.<other>.**`；严禁直接 import `transport` 或 `okhttp3`（`ArchitectureGuardTest` + `composable_io`） |
| **L4 Composition Root**<br>`com.mochy.android.app.**` | `[domain, transport, stores, designsystem, shared, features.*]` | `MochyApplication`、`AppContainer`、`MainActivity`、`MochyRootShell` 及系统通知/深链协调器：手写构造函数组装、跨 Store 事件桥接、顶层导航与 `(serverId, userSub)` 作用域生命周期重置 | 只做组装与路由编排，不写业务规则、协议解析或散落视觉字面量（评审 + `raw_tokens`） |

### 2.2 为什么 Store 之间必须零引用

- **规则**：`L2 stores` 中的任何 Store 都不能 import 或在构造参数/属性中持有另一个 `*Store`。
- **为什么**：一旦 `ChatStore` 持有 `AuthStore`、`SessionStore` 又持有 `ChatStore`，状态刷新顺序与协程取消顺序就会交织成隐式有向环；切服务端或登出时，旧账号尾包极易写进新账号的内存态。把跨 Store 协调统一收口到 `L4 AppContainer`（例如检测到 `(serverId, userSub)` 变更时，由 `AppContainer` 原子取消旧会话作用域并实例化/重置整组会话级 Store），生命周期边界一处就能看清、一处就能测全。
- **怎么检查**：`ArchitectureGuardTest` 扫描 `stores` 层全部源码，既拦跨子包 `import com.mochy.android.stores.**Store`，也拦同包内对其他 `*Store` 标识符的直接引用。

### 2.3 为什么 Store 的 `*Client` 字段必须 `private`

- **规则**：Store 注入的所有 `*Client` 构造属性、成员属性与辅助方法一律 `private`。
- **为什么**：L3 Feature 允许依赖 `L2 stores`、禁止依赖 `L1 transport`。如果 Store 暴露了 `val client: ChatClient`，Feature 就能写出 `chatStore.client.fetchRaw(...)`，在无需 import `transport` 类型名的情况下绕过 Store 状态机发起野生网络请求。封死非 `private` 的 `*Client` 成员后，所有 I/O 副作用都被迫收敛在 Store 的公开意图方法内。
- **怎么检查**：`ArchitectureGuardTest` 检查 `stores` 层所有构造参数 `val`/`var`、成员属性及返回 `*Client` 的函数修饰符，缺 `private` 即判失败。

## 3. `WEB-PIXEL-PARITY` 默认基线与 `ANDROID-NATIVE-R1/R2` 治理

### 3.1 `WEB-PIXEL-PARITY` 是强制默认值

- **规则**：除明确登记的平台适配项外，Android 客户端在色彩（OKLCH 7 预设 + 自定义色 + 4 级中性墨水）、排版（Plus Jakarta Sans，`liga 0, clig 0, calt 0`）、材质（四层 Z 轴体系、`.workspace-raised` 浮起面、1px 顶部高光边、环境窗体柔光）、图标（114 枚矢量图标 + 18 家厂商徽标）、动效（`AgentSymbol` `11200ms`/`3600ms`、`CompactSymbol` `2600ms`、弹簧曲线）与 IM 对话结构上，与 `web/` 保持 1:1 对齐。
- **为什么**：Mochy 的产品辨识度来自克制的桌面/移动端一致材质与真人 IM 节奏。只要工程里保留 `androidx.compose.material3`，默认紫色色板、Roboto 字体、大水波纹和卡片堆叠就会渗入各个角落，破坏整体质感。因此在 Gradle 依赖层直接剔除 `material3` 与 `material-icons-*`，从根源上消除回退可能。
- **怎么检查**：`libs.versions.toml` 与 `app/build.gradle.kts` 不含 `material3`；`ratchet.sh` 的 `raw_tokens` 规则与 `ArchitectureGuardTest` 双重拦截 `androidx.compose.material*`、`MaterialTheme`、`Icons.` 以及越出 `designsystem/` 的 `Color(0x...)` 和 `.sp`。

### 3.2 `ANDROID-NATIVE-R1` 与 `ANDROID-NATIVE-R2` 决策账本治理

“对齐 Web”不等于把桌面网页硬塞进手机屏幕。所有合理的原生偏离必须归入两类账本并在 `../docs/android-ui-spec.md` 逐项编号登记：

1. **`ANDROID-NATIVE-R1`（移动端空间与系统手势人体工学）**：
   - 全屏边到边（`enableEdgeToEdge`）四层 Z 轴空间；
   - 底部悬浮毛玻璃胶囊 Dock（按服务端能力门控“消息 / 文件空间 / 环境 / 设置”四主入口，进入具体对话详情时自动收起以把纵向空间全数让给消息流与输入框）与顶部悬浮毛玻璃操作岛；
   - Android 15/16 预测式返回（`PredictiveBackHandler` / `OnBackInvokedCallback`）在浮层、抽屉、面板与会话返回侧栏间的跟手退场编排。
2. **`ANDROID-NATIVE-R2`（Android 硬件与操作系统原生能力）**：
   - 克制的 `VibrationEffect` 触觉刻度反馈与不抢音频焦点的环境微音效（`USAGE_ASSISTANCE_SONIFICATION`，绝不打断后台音乐或播客）；
   - Android 16 API 36 `Notification.ProgressStyle` 实时进度通知（Live Updates）及前台运行进度通知回退、`/api/push/devices/{id}` 推送注册、当前正在查看同 `branchId` 时的前台横幅抑制与点击深链直达；
   - Custom Tabs / `AuthTabIntent` OAuth2 + PKCE 登录与 Android Keystore `AES/GCM/NoPadding` 硬件级凭据加密存储；
   - 系统 Photo Picker、相机、SAF 文档选择器、`android.graphics.pdf.PdfRenderer` 原生 PDF 预览、`MediaStore` 存图与系统原生分享面板；
   - `WindowInsetsAnimationCompat` 下滑跟手收起软键盘，以及**点击发送按钮时强制保持输入框焦点（键盘不闪烁收起）**；
   - 设置页剔除仅桌面有效的死开关（`conversationPeek`、`fileInspectorStyle`），保留跨端 JSON 序列化兼容，确保界面上每一个可见开关全部实时生效。

任何未登记在账本中的视觉或行为偏离，一律视为实现缺陷。

## 4. 接缝契约与禁绝单实现仪式接口

- **规则**：`src/main` 中声明的每一个非 `sealed`、非 `fun` 的 `interface`，在 `src/main` + `src/test` 中必须至少有 **2 个**具名 `class` 或 `object` 实现；需要跨环境替换的接缝（如 `CredentialStore`）必须配备共享契约测试，让真实实现（`KeystoreCredentialStore`）与内存实现（`InMemoryCredentialStore`）跑同一套断言。
- **为什么**：为每一个具体类顺手包一层 `IXxxRepository` / `IXxxUseCase` 不会带来解耦，只会增加无意义的样板转发，并诱使测试用随意打桩的 mock 替代真实路径，导致测试全绿而线上协议解析崩溃。
  - 封闭代数数据类型用 `sealed interface`；
  - 单方法事件回调用 `fun interface`（或函数类型 `(Event) -> Unit`）；
  - 只有一个实现的传输客户端或领域计算器直接传具体类（测试时连本地 `MockWebServer` 跑真实序列化与状态码路径）；
  - 真有两套实现的平台接缝（如 Keystore 硬件加密 vs 纯 JVM 内存替身）才抽 `interface`，并用契约测试锁住语义等价。
- **怎么检查**：`ArchitectureGuardTest` 解析 `src/main` 全部接口声明并统计 `src/main` + `src/test` 中实现该接口的具名 `class`/`object` 数量，少于 2 个立即判失败。

## 5. 并发、流式恢复与错误处理不变量

1. **结构化并发与确定性作用域销毁**：
   - 全局进程级作用域只管应用生命周期内的只读系统监听；
   - 一切与服务端或用户绑定的轮询、SSE 流、WebSocket 终端和后台刷新都运行在 `(serverId, userSub)` 会话级 `CoroutineScope(SupervisorJob() + dispatcher)` 内；切换账号、切服务端或登出时单点 `cancel()`，杜绝跨账号状态串扰。
2. **绝不吞没 `CancellationException`**：
   - Kotlin 协程靠抛出 `CancellationException` 完成协作式取消。任何捕获泛化 `Exception` 或 `Throwable`（含 `runCatching`）的代码必须先判断 `if (e is CancellationException) throw e`，再将业务或网络异常映射为显式错误值并记日志。
   - 空 `catch (...) {}`、丢弃异常对象的 `catch (_: ...)` 与无 `.onFailure` 的裸 `runCatching { ... }.getOrNull()` 由 `ratchet.sh` 的 `silent_catch` 规则零容忍拦截。
3. **Crash-Only 流式续读**：
   - 手机锁屏、切后台、基站切 Wi-Fi 随时会掐断长连接。客户端不假设 SSE 连接能活完全程，而是以服务端历史加 AG-UI 1.0 `?profile=3&remnant=1` 续读协议为准：任意事件边界断流重连后，`AGUIStreamReducer` 折叠出的消息树、思考块与工具卡状态必须与不断流一次性播完的结果逐字段相等。
