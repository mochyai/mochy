# Mochy Android 15/16+ 原生应用 UI 视觉与交互总规范（Master Spec）

本文档是 Mochy 原生 Android 15/16+ 客户端（`android/`，纯 Kotlin 2.1+ 与 Jetpack Compose，`minSdk = 35`、`compileSdk = 36`、`targetSdk = 36`）的**总纲索引、四层 Z 轴空间架构、五层单向代码映射、Android 原生特化决策台账与全量可审计资产清单**。`docs/android-ui-spec/` 下的四本分册均无条件继承本文档的治理原则、令牌口径与文件路径契约。

> **跨端总纲**：三端（iOS / Android / Web PWA）的共同品牌规范、最新色彩口径、原生第一性原理准则与平台差异台账以 [docs/mobile-design-system.md](mobile-design-system.md) 为最高共同契约；冲突时以该总纲的跨端规则与最新 `web/` 主线令牌为准。

---

## §0 最高产品治理原则（MANDATORY）

### 0.1 默认基线：`WEB-PIXEL-PARITY`（与线上 Web 像素级对齐）

除第 §2 节明确列示的白名单特化项外，Android 客户端的**每一块表面、布局几何、OKLCH 色彩方程、字号/字重/行高阶梯、定制图标与品牌图形、无边框与 135° 高光切边规则、控件尺寸、中文文案、功能路径与交互状态机**，必须与线上 Mochy Web（`web/`）保持 1:1 像素级一致。

**强制禁用清单（违反任意一条即不可合并，由 `android/scripts/guard/ratchet.sh`、`ArchitectureGuardTest.kt` 与代码审查联合拦截）：**

1. **禁止使用任何 Material 3 紫色/Tonal 视觉组件与材质**：严禁引入或调用 `androidx.compose.material3` / `androidx.compose.material` 的 `Card`、`ElevatedCard`、`OutlinedCard`、`Surface(tonalElevation = ...)`、`TopAppBar`、`CenterAlignedTopAppBar`、`NavigationBar`、`NavigationBarItem`、`Switch`、`Slider`、`FloatingActionButton`、`AlertDialog`、`ModalBottomSheet`（默认灰紫底）。所有页面与列表必须在顶层 `MochyWindowCanvas` 窗光画布之上使用 Mochy 自绘玻璃/实底原语与扁平透明行。
2. **禁止使用 Material 图标库、Roboto 字体与 Material 水波纹（Ripple Blobs）**：
   - 严禁使用 `Icons.Default.*`、`Icons.Rounded.*`、`Icons.Outlined.*` 或任何 `androidx.compose.material.icons` 资源；全站界面图标只能通过 `MochyHugeicon`（`HugeiconsCatalog.kt` 的 114 枚 24×24、`1.5.dp` 圆角描边矢量图标）与 `AgentSymbol`、`CompactSymbol`、`BrandMark` 渲染。
   - 严禁使用 `MaterialTheme.typography` 或系统默认 Roboto 西文字体；全站西文必须绑定自托管 `PlusJakartaSans-Variable.ttf` / `PlusJakartaSans-Italic-Variable.ttf` 并强制开启 `fontFeatureSettings = "liga 0, clig 0, calt 0"`。
   - 严禁在点击态叠加 Material 圆形扩散墨水波纹（`ripple()` / `rememberRipple()`）；所有可交互控件统一采用无水波纹 `MutableInteractionSource` 配合 Mochy 表面阶梯（透明 → `fill1` → `fill2`、`accentFill1` → `accentFill2`）或阻尼弹簧形变反馈。
3. **禁止在 `com.mochy.android.designsystem` 之外散写裸色值与裸字号**：`designsystem/` 以外任何生产代码出现 `Color(0x...)`、`.sp`、`Icons.`、`androidx.compose.material` 或 `MaterialTheme`，均由 `raw_tokens` 棘轮（基线 `0`）直接判失败。
4. **禁止在中性墨色（`ink` / `inkSoft` / `ink2` / `ink3`）上叠加透明度调淡**：除空首屏装饰水印 `tokens.watermark`（`ink` 叠加 `6%` alpha）、禁用态（`0.40f–0.45f`）与未选态外，严禁对中性文字调用 `.alpha(...)` 或 `Color.copy(alpha = ...)`；层级拉开必须通过切换低一档 ink 或小一档 `MochyTypography` 实现。
5. **禁止用主题色（`tokens.accent`）大面积填充主按钮或导航选中底色**：
   - 主按钮（`MochyButtonVariant.Primary`）必须使用前景色实底 `tokens.btnPrimaryBg` / `tokens.btnPrimaryFg`（悬停/按压 `tokens.btnPrimaryHover`）。
   - 列表选中行与底部悬浮导航坞当前标签底色必须使用中性 `tokens.fill2`（`tokens.selectedSurface`），主题色 `tokens.accentInk` 仅留在当前项的图标与文字上。
6. **禁止给静止消息气泡画可见描边，禁止给 `.workspace-raised` 输入层加模糊**：
   - 用户与助手气泡静止态边框恒为 `Color.Transparent`，层级仅由 `bubbleUser` / `bubbleAssistant` 半透明底色与 `MochyElevation.Bubble` 塑造。
   - `ComposerBar` 所在的 `.workspace-raised` 层（`tokens.raised`，不透明度 `0.94f`）严禁挂载 backdrop 模糊滤镜，避免其成为上方弹出层（模型选择、思考档位、环境菜单）的嵌套采样根。
7. **禁止 WebView 套壳、跨端引擎（Flutter / React Native）、单实现仪式接口（Single-Implementation Interface）、跨特性包互相导入（`allowedFeatureEdges = emptySet()`）、Store 间互相持有引用，以及任何未登记在 §2 台账中的“Android 自由发挥”改版。**

### 0.2 唯二允许的 Android 原生特化类别

| 类别代码 | 名称 | 边界定义 |
| --- | --- | --- |
| `ANDROID-NATIVE-R1` | **Android 15/16+ 全屏沉浸磨砂玻璃铬层、三档自适应壳与预测式返回（Predictive Back）** | 仅允许在全屏沉浸（`enableEdgeToEdge`）窗口下，对底部四标签悬浮导航坞、宽屏 Scheme A Liquid Glass 导航胶囊与多栏自适应外壳、聊天顶栏 `44.dp` 悬浮岛、回底 `45°` 水滴钮、以及悬浮菜单与 `8.dp` 内缩半屏底部抽屉采用半透明 OKLCH 玻璃底色 + 135° 高光切边 + 根层模态弹出时 `RenderEffect` 背景磨砂与 `PredictiveBackHandler` 跟手缩放退场编排；**内部排版、标签数量、能力门控、语义色与尺寸必须 100% 保持 `WEB-PIXEL-PARITY`**。 |
| `ANDROID-NATIVE-R2` | **Web 无法实现的硬件与 Android OS 原生能力** | 仅允许覆盖克制的 `VibrationEffect` 触感反馈、零焦点抢占 `USAGE_ASSISTANCE_SONIFICATION` 环境微音效、Android 16 API 36 `Notification.ProgressStyle` 实时进度通知（Live Updates）与 `/api/push/devices/{id}` 推送接缝、Custom Tabs（`CustomTabsIntent` + `ACTION_VIEW` 回退）OAuth2 PKCE + Android Keystore `AES/GCM/NoPadding` + 多服务器切换、原生 Photo Picker / Camera / SAF / `PdfRenderer` / 系统分享与相册保存、`WindowInsetsAnimationCompat` 跟手下拉收键盘与发送保活键盘、120Hz 原生 `Canvas` 会话地图与离屏分块长图渲染、原生 WebSocket `terminal.v1` ANSI 终端、Jetpack WindowManager `FoldingFeature` 姿态检测与无损开合连续性、平板/自由窗口停靠检查器与硬件快捷键/指针交互，以及桌面专属无效开关在移动端的显式省略。 |

---

## §1 总体空间层级与五层代码架构映射

### 1.1 精确四层 Z 轴空间栈（4-Layer Z-Stack）

所有主界面（消息侧栏、对话详情、文件空间、环境、设置、首次连接）在根容器 `MochyRootShell` 内严格共享同一套 4 层 Z 轴叠放模型，确保三束窗光透射、玻璃模糊采样与浮层交互在浅色清透（`light-clear`）、浅色经典（`light-classic`）与深色（`dark`）下完全一致：

```mermaid
flowchart TB
    L3["Layer 3: Sheets, Menus, ConversationMap, ImageLightbox & LIFO Workspace Panes"]
    L2["Layer 2: Floating Frosted Glass Islands, Droplet Button, ComposerBar & FloatingGlassDock"]
    L1["Layer 1: Content Stream (Transcript + 24.dp Bottom Dissolve / EmptyChatPoster + -12deg Watermark / Tab Lists)"]
    L0["Layer 0: Ambient Lit Window Canvas (MochyWindowCanvas: canvas + 3 Elliptical Radial Beams)"]
    L3 --> L2 --> L1 --> L0
```

| Z 轴层 | 名称与职责 | Web 基线出处 | Android Jetpack Compose 目标实现与精确几何约束 |
| --- | --- | --- | --- |
| **Layer 0** | **环境窗光画布（Ambient Lit Window Canvas）** | `web/src/assets/styles/base/base.css` (`body`) | `MochyWindowCanvas(Modifier.fillMaxSize())` 铺满 `enableEdgeToEdge()` 全窗口（延伸至状态栏与手势导航条下方），先绘制 `tokens.canvas`（浅 `L=0.948` / 深 `L=0.158`），再叠加三束椭圆径向渐变光：<br>1. 左上主光 `lightKey`：中心 `(0.22f * W, 0.12f * H)`，椭圆半径 `(0.90f * W, 1.05f * H)`，`0% → 72%` 渐隐至同 RGB 零透明色 `lightKeyZero`。<br>2. 右上环境光 `lightAmbient`：中心 `(0.72f * W, 0.18f * H)`，椭圆半径 `(0.76f * W, 0.82f * H)`，`0% → 72%` 渐隐至 `lightAmbientZero`。<br>3. 右下暗部 `lightShade`：中心 `(1.08f * W, 1.08f * H)`，椭圆半径 `(0.85f * W, 1.10f * H)`，`0% → 74%` 渐隐至 `lightShadeZero`。<br>`LocalReducedTransparency.current == true` 时关闭三束光，仅绘纯色 `tokens.canvas`。 |
| **Layer 1** | **内容流与空屏海报（Content Stream & Empty Poster）** | `ChatCard.vue`、`EmptyGreeting.vue`、`EmptyWatermark.vue` | 1. **对话消息流（`ChatTranscriptList`）**：顶部 `contentPadding` 为 `WindowInsets.statusBars + 58.dp`（`44.dp` 顶栏岛 + `8.dp` 顶距 + `6.dp` 呼吸净空），底部留白 `26.dp`，水平内边距 `16.dp`，行距 `10.dp`；视口底部叠加 `24.dp` 线性溶出遮罩（`graphicsLayer { compositingStrategy = CompositingStrategy.Offscreen }` + `BlendMode.DstIn` 从不透明到全透明），使滚向输入框上沿的消息柔和隐去。<br>2. **一级标签页列表（消息/文件空间/环境/设置）**：底部留出悬浮导航坞净空 `WindowInsets.navigationBars + 88.dp`（对齐 `--mobile-nav-clearance: 5.5rem`），贴底页脚留 `WindowInsets.navigationBars + 72.dp`（`4.5rem`）。<br>3. **空会话海报与水印（`EmptyChatPoster`）**：置于 `24.dp` 底部溶出遮罩之外；问候大标题（`MochyTypography.displayPoster(...)`，`32.sp..44.sp` 随 `390.dp..690.dp` 宽度线性插值，字重 `500`）定位在 `max(statusBarTop + 94.dp, viewportHeight * 0.28f)`，左内边距 `24.dp`；右下角 `-12°` 巨型水印（`MochyEmptyWatermark`，`0.65f` 描边缩放，`tokens.watermark`）锚定在输入框后方；**完全忽略 `WindowInsets.ime`**，软键盘弹起/收起时问候语与水印零位移。 |
| **Layer 2** | **悬浮磨砂玻璃岛、输入框与底栏坞（Floating Frosted Islands, Composer & Dock）** | `SidebarNavBar.vue`、`ChatCard.vue`、`ChatHeaderNotice.vue`、`BackToBottomButton.vue`、`ChatInput.vue` | 1. **一级悬浮玻璃底栏坞（`FloatingGlassDock`）**：高 `56.dp`（外内边距 `4.dp` 包裹 `48.dp` 内胶囊标签），距 `WindowInsets.navigationBars` 上沿 `8.dp`，水平居中（最大宽 `420.dp`，左右最小边距 `16.dp`），采用 `popoverGlass`（浅 `0.74f` / 深 `0.80f`）+ `20.dp` 背景模糊（饱和度 `1.25x / 1.15x`）+ 135° `1.dp` 高光切边 + `MochyElevation.Elev2`；进入 `ChatScreen` 或 Layer-3 全屏工作区时自动隐藏。<br>2. **聊天顶栏 `44.dp` 悬浮玻璃岛（`ChatHeaderIslands`）**：顶距 `statusBars + 8.dp`，左右距屏边 `12.dp`，采用 `island`（浅 `0.42f` / 深 `0.48f`）+ `10.dp` 背景模糊（饱和度 `1.70x / 1.55x`）+ 135° `1.dp` 切边 + `MochyElevation.Elev0`。左侧为标题胶囊（`44×44.dp` 返回区 + `28.dp` 头像 + 右端 `88%→100%` 渐隐遮罩标题；新草稿态收为 `44×44.dp` 独立圆形返回岛）；右侧为动作岛簇（`8.dp` 间距）。<br>3. **顶部语义提示胶囊（`ChatHeaderNotice`）**：顶栏岛下方 `8.dp`，`noticeGlass` + 语义 `*Soft` + 左上 `0%→48%` 定向高光 `noticeRim` + `MochyElevation.Notice`。<br>4. **回底 `45°` 悬浮水滴钮（`BackToBottomButton`）**：右下角（右距 `8.dp`、底距输入框 `6.dp`，热区 `44×48.dp`），本体 `34×34.dp` 旋转 `45°`，`waiting / completed / count` 态右下角收尖为 `4.dp` 圆角并上抬 `7.dp`。<br>5. **底部 `.workspace-raised` 输入框基座（`ComposerBar`）**：贴合 `max(WindowInsets.ime, WindowInsets.navigationBars)`，承载 `InboxQueueStrip` + `DockStatusRow`（`32.dp`）+ 圆角 `16.dp` 输入卡片（`tokens.raised` `0.94f` **无模糊**，`MochyElevation.Elev1`，失焦 135° 切边，聚焦切换 `1.dp tokens.mark` + `3.dp tokens.fill1` 外环）。 |
| **Layer 3** | **抽屉、菜单、会话地图、灯箱与全屏工作区栈（Sheets, Menus, Lightbox & Overlays）** | `MessageMenu.vue`、`BaseDialog.vue`、`ConversationMap.vue`、`useWorkspaceSlot.ts`、`ImageLightbox` | 1. **锚定浮层与移动端悬浮底部抽屉（`MochySheetScaffold`）**：遮罩层（`dialogBackdrop` 浅 `0.22f` / 深 `0.45f`）与面板作为**同级兄弟节点**叠放（不包裹面板，防止破坏模糊根）；底部抽屉距左右与底部安全区各内缩 `8.dp`，圆角 `20.dp`（`rounded-2xl`），采样 `popoverGlass` `20.dp` 磨砂玻璃；居中模态框（如 `SaveAgentDialog`）采用 `tokens.raised` `0.94f` 无模糊高遮蔽底。<br>2. **LIFO 工作区覆盖栈（`workspaceOverlays: WorkspaceOverlayStack`）**：当前承载 `FilePreviewPane`（Markdown/代码/CSV/图片/原生 `PdfRenderer`）与 `ToolSourcePane`，按打开顺序入栈，让出安全区，Predictive Back 依次弹出栈顶（`EnvironmentTerminalTabBody` 当前承载于「环境」目的地内，多标签全屏终端纳入工作区覆盖栈列为后续规划）。<br>3. **2D 会话树地图（`ConversationMapOverlay`）与图片灯箱（`ImageLightboxOverlay`）**：地图透明叠于 `Layer 0` 窗光之上（屏蔽 `Layer 1/2` 聊天交互）；灯箱采用 `media-theme-dark` 深色令牌作用域 + `rgba(0,0,0,0.70)` 遮罩。 |

### 1.2 五层单向代码架构映射（5-Layer Code Architecture）

Android 工程位于 `android/app/src/main/java/com/mochy/android/`，严格执行**依赖方向等于调用方向**，每个生产 `.kt` 文件 `<= 400` 行（软阈值 `320` 行）、测试 `.kt` 文件 `<= 800` 行、每个目录 `<= 25` 个文件（预警阈值 `20` 个）：

```mermaid
flowchart TD
    L4["L4 Composition Root: com.mochy.android.app"]
    L3["L3 Isolated Features: com.mochy.android.features.{onboarding,sidebar,chat,cloudspace,environments,settings}"]
    L25["L2.5 Cross-Feature Shared UI: com.mochy.android.shared"]
    L21["L2.1 DesignSystem: com.mochy.android.designsystem"]
    L2["L2 Domain Stores: com.mochy.android.stores"]
    L1["L1 Transport & Persistence: com.mochy.android.transport"]
    L0["L0 Pure Domain: com.mochy.android.domain"]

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

| 代码层 | 包名前缀 | 允许向下导入的本工程包 | 职责边界与机械门禁（`ArchitectureGuardTest.kt` + `ratchet.sh`） |
| --- | --- | --- | --- |
| **L0 Domain** | `com.mochy.android.domain.**` | `[]`（零内部依赖） | 纯 Kotlin 2.1 领域模型、不可变值对象、协议契约、`PKCE`、`AGUIStreamReducer`、`ConversationMapLayoutEngine`、`ConversationLabelRules`、`MonitorSchedule`、`CloudSpacePathRules`、`MochyToolNameCatalog`。**严禁**导入 `android.*`、`androidx.*`、`okhttp3.*`、`SharedPreferences`、`KeyStore`。 |
| **L1 Transport & Persistence** | `com.mochy.android.transport.**` | `[domain]` | **全工程唯一**允许触碰 `okhttp3.*`（HTTP/SSE/WebSocket）、`androidx.browser.*`（`AuthTabIntent` / Custom Tabs）、`java.security.KeyStore` / `javax.crypto.*`（`KeystoreCredentialStore`）与 `android.content.SharedPreferences` 的适配层。`CredentialStore` 同时具备 `KeystoreCredentialStore` 与 `InMemoryCredentialStore` 双实现并由契约测试守护。 |
| **L2 Domain Stores** | `com.mochy.android.stores.**` | `[domain, transport]` | 基于 `StateFlow` 的单向状态持有者；所有 `*Client` 字段必须为 `private`（严禁暴露 `store.client`）；**严禁 Store 到 Store 的横向导入或引用**（跨 Store 协调一律在 `L4 AppContainer` 组装）；切换 `(serverId, userSub)` 时原子取消旧会话 `CoroutineScope` 并重建干净状态。 |
| **L2.1 DesignSystem** | `com.mochy.android.designsystem.**` | `[domain]` | **全工程唯一**允许出现原始 `Color(0x...)` 与 `.sp` 字号定义的包：承载 Ottosson OKLCH 调色板引擎、`PlusJakartaSans` 字体排印、四档弹簧 `MochyMotion`、三束窗光与磨砂玻璃切边修饰符、基础无样式交互原语、114 枚 `HugeiconsCatalog`、18 枚 AI 厂商 `BrandMark`、`AgentSymbol`、`CompactSymbol`、`ThinkingSparks`。严禁导入 `transport`、`stores`、`features`。 |
| **L2.5 Shared** | `com.mochy.android.shared.**` | `[domain, designsystem]` | 跨特性共享的高阶纯 UI 与系统交互桥接：`FloatingGlassDock`、`MochyPageHeader`、`PredictiveBackModifiers`、`ImeInsetsModifiers`、`TactileEngine`、`AmbientSoundEngine`、媒体/文档/相机选择器、`ImageLightboxOverlay`、Markdown 与 Diff 渲染、`FilePreviewPane`（含 `PdfPageViewer`）、`ToolSourcePane`、`PairingSheet`、`ServerConnectCard`。严禁导入 `transport`、`stores`、`features`。 |
| **L3 Isolated Features** | `com.mochy.android.features.<name>.**` | `[domain, stores, designsystem, shared]` | 6 个完全隔离的业务特性包：`onboarding`、`sidebar`、`chat`（含子包 `header`/`composer`/`tools`/`panel`/`map`/`share`）、`cloudspace`、`environments`、`settings`。`allowedFeatureEdges = emptySet()`，**任何 `features.A -> features.B` 导入直接判编译门禁失败**。 |
| **L4 Composition Root** | `com.mochy.android.app.**` | `[domain, transport, stores, designsystem, shared, features.*]` | `MochyApplication`、`AppContainer`、`AppNavigationState`、`MainActivity`、`MochyRootShell`、`AuthCallbackActivity`、`LiveRunNotificationCoordinator`、`MochyPushMessagingService`。只做依赖组装、跨 Store 事件桥接、深链路由分发与系统通知协调，**零业务规则与零默认值逻辑**。 |

### 1.3 三档自适应视口契约（与 iOS 统一，替代旧 `768dp` 写法）

一切外壳切换、主列显隐、对话阅读列居中宽度与右侧停靠检查器均仅由 L0 `AdaptiveLayoutCalculator`（纯窗口尺寸 + 物理 `FoldingFeature` 坐标）驱动，严禁按设备型号或写死 `768dp` 分支：

| 档位 | 触发条件（单位 `dp`） | 典型形态 | 导航铬层与栏宽 | 检查器与姿态约束 |
| --- | --- | --- | --- | --- |
| **`COMPACT`** | `width < 600 \|\| height < 480` | 极窄外屏（`<360`）、手机竖屏、短屏横屏（强制留 Compact）、窄分屏 | 底部 `56.dp` 悬浮玻璃四标签坞 + 全屏推入与 `PredictiveBackHandler` 返回 | 不开竖向导航轨；`FilePreview`/`ToolSource` 走 Layer-3 全屏覆盖层；支持水平 `HALF_OPENED` 聊天半开桌面上下分屏与折痕避让 |
| **`REGULAR_MEDIUM`** | `600 ≤ width < 1024 && height ≥ 480` | 近方形大折叠内屏、平板竖屏、半屏分屏 | Regular 外壳位于 `statusBars`/`captionBar` 之下与 `navigationBars` 之上并施加 `8.dp` 外边距，采用 **Scheme A Regular Liquid Glass 导航胶囊**（移除桌面式左侧竖向导航轨；主列展开/覆层态顶部与详情顶栏 `y = 8.dp` 齐平放置 `44.dp` 分段胶囊 + `PanelLeft` 折叠钮并去重主列页面大标题；主列折叠或 `<700dp` 覆层收起时，详情顶栏左上内联呈现 `~84×44.dp` 紧凑导航胶囊）+ **全部 4 个 Regular 目的地（消息 / 文件空间 / 环境 / 设置）均支持按标签页独立折叠的主列**（`<760` 宽 `256.dp`、`760..1099` 宽 `284.dp`、`≥1100` 宽 `308.dp`；`<700` 倾向覆层，支持 `Ctrl/Meta+Shift+S` 与胶囊开关切换）+ 四个目的地统一采用 `20.dp`（`MochyRadius.Xxl`）圆角详情主板 + **统一阅读列测量顺序**：先扣除/施加外侧水平边距（outer horizontal gutters，含铰链避让留白），再将可用内容宽度上限钳位在 `784.dp` 并居中（与 iOS `784pt` 测量顺序完全一致），结构化设置详情表单（渠道、模型、Agent、功能/显示/网页搜索等详情页）在详情板内统一居中限宽 `672.dp`（与 iOS `672pt` 对齐） | 垂直 `FoldingFeature` 分割缝吸附物理铰链并避让遮挡区；`FilePreview`/`ToolSource` 走 Layer-3 覆盖层 |
| **`REGULAR_EXPANDED`** | `width ≥ 1024 && height ≥ 480` | 平板横屏、三折叠展开态、DeX 自由窗口 | 同上（`≥1100` 主列宽 `308.dp`，全部 4 目的地按标签页独立折叠主列）+ 统一 `20.dp`（`MochyRadius.Xxl`）圆角详情主板 + 外侧水平留白之内居中限宽 `784.dp` 的对话阅读列（结构化设置详情表单统一居中限宽 `672.dp`） | 满足 **`tier == REGULAR_EXPANDED` 且避让铰链后的实测详情板宽 `≥ 760.dp`** 时，**消息（`Messages`）、文件空间（`CloudSpace`）与环境（`Environments`）三个目的地均将 `FilePreview`（以及消息页的 `ToolSource`）以 `.inspector-sheet--inset` 二层同心抬起卡片停靠在同一块避让铰链后的 `20.dp` 详情玻璃主板右侧**（卡片净宽 `360–440.dp` / 详情板 `42%`，外槽位含 `+12.dp` 水平留白，`12.dp` 圆角 = `20 - 8`，边距 `top/end/bottom = 8.dp, start = 4.dp`，表面 `tokens.inspectorSheet`，阴影 `Elev0`，零竖向直分割线），低于 `760.dp` 时退回全屏/抽屉覆层；适配 `captionBar`/`displayCutout` insets、硬件快捷键与鼠标悬停/右键菜单 |

---

## §2 Android 原生特化决策台账（Decision Ledger）

本台账穷举 Android 客户端中**全部**获批的原生特化项（`ANDROID-NATIVE-R1-01..05` 与 `ANDROID-NATIVE-R2-01..11`）。未登记在下表中的任何组件或行为，一律严格执行 `WEB-PIXEL-PARITY`。

### 2.1 `ANDROID-NATIVE-R1`：Android 15/16+ 全屏沉浸磨砂玻璃铬层、三档自适应壳与预测式返回

| ID | 目标组件与 `.kt` 路径 | Web 基线 | Android 原生升级方案 | 立项理由 | 禁止退化红线 |
| --- | --- | --- | --- | --- | --- |
| `ANDROID-NATIVE-R1-01` | **全屏沉浸悬浮磨砂四标签底栏坞**<br>`shared/navigation/FloatingGlassDock.kt`<br>`app/MochyRootShell.kt` | `SidebarNavBar.vue` 移动端底部 `56px` 悬浮磨砂胶囊（`.workspace-popover`，`rounded-full`，`p-1`），承载能力门控后的 2–4 个标签（`消息`/`文件空间`/`环境`/`设置`）。 | `MainActivity` 开启 `enableEdgeToEdge()` 透明状态栏与手势条；底部渲染高 `56.dp`（内含 `48.dp` 同心胶囊标签）、浮于 `WindowInsets.navigationBars` 上方 `8.dp` 的实时磨砂玻璃胶囊（`GraphicsLayer` `20.dp` 模糊 + `1.25x/1.15x` 饱和度 + `tokens.popoverGlass` + 135° `1.dp` 切边 + `MochyElevation.Elev2`）；进入 `ChatScreen` 或 Layer-3 全屏覆盖层时自动隐藏底栏坞以最大化对话视野。 | 契合 Android 15/16 强制 Edge-to-Edge 手势导航规范，消除传统通栏 `NavigationBar` 对底部空间与窗光通透感的割裂。 | **禁止**使用 Material `NavigationBar` 通栏底带；**禁止**删减或改名 4 个目的地；**禁止**用 `accentFill1` 涂选中胶囊底（必须用中性 `selectedSurface = fill2`，`accentInk` 仅涂选中实心图标与文字）；**禁止**在 `ChatScreen` 内残留底栏。 |
| `ANDROID-NATIVE-R1-02` | **聊天页顶部 `44.dp` 悬浮玻璃岛与提示胶囊**<br>`features/chat/header/ChatHeaderIslands.kt`<br>`features/chat/header/ChatHeaderNotice.kt` | `ChatCard.vue` 顶部 `44px` `.workspace-island` 独立悬浮玻璃模块（顶距 `8px`、左右 `12px`，`--island` `0.42/0.48` + `blur(10px) saturate(1.7/1.55)`）及下方 `ChatHeaderNotice`。 | 左右独立 `44.dp` 高胶囊/圆钮置于 `statusBars + 8.dp`、左右 `12.dp`，通过 `MochyGlassModifiers.islandGlass` 实时模糊背后滚过的消息气泡并绘制 135° `1.dp` 连续高光边；标题尾部采用 `88%→100%` `BlendMode.DstIn` 线性渐隐遮罩；`ChatHeaderNotice` 采用 `noticeGlass` + 语义 `*Soft` + 左上定向 `noticeRim` + `MochyElevation.Notice`。 | 在 Android 15/16 状态栏下方提供无通栏遮挡的通透悬浮岛，滚过顶部的气泡色彩柔和折射，视觉呼吸感与 Web 完全一致。 | **禁止**使用 Material `TopAppBar` 通栏顶条；**禁止**用省略号（`TextOverflow.Ellipsis`）替代标题尾部渐隐遮罩；**禁止**对玻璃宿主设 `< 1f` alpha（禁用态仅调淡内部图标/文字至 `0.45f`）；降透明模式下必须回退至不透明 `raisedSolid`。 |
| `ANDROID-NATIVE-R1-03` | **回底 `45°` 悬浮磨砂水滴钮**<br>`features/chat/transcript/BackToBottomButton.kt` | `BackToBottomButton.vue`：`32×32px` 旋转 `45°` 玻璃圆钮，未读/完成/待回应时 `border-radius: 50% 50% 4px 50%` 上抬 `7px`，配翻牌计数。 | `34×34.dp` 本体（外扩 `44×48.dp` 无障碍触控盒）采用 `RoundedCornerShape(17.dp, 17.dp, if (isPin) 4.dp else 17.dp, 17.dp)` 旋转 `45°` + 实时磨砂玻璃 + `0.5.dp tokens.edge` + `MochyElevation.Elev1`，严格保持 `waiting`（主题色）> `completed`（`okInk`/`okSoft`）> `count`（`runInk`/`runSoft`）> `idle`（`ink2`）四态优先级与 `7.dp` 弹簧上抬。 | 适配高密度 Android OLED 屏幕触控精度与玻璃切边清晰度，保留标志性水滴指示语言。 | **禁止**改成普通圆形 FAB 而丢失 `45°` 水滴尖与 `7.dp` 抬升；**禁止**打乱四态优先级；未读数 `> 99` 必须显示 `99+` 且启用 `tnum` 等宽数字。 |
| `ANDROID-NATIVE-R1-04` | **悬浮弹层、`8.dp` 内缩底部抽屉与 Android 15/16 预测式返回（Predictive Back）**<br>`shared/navigation/PredictiveBackModifiers.kt`<br>`designsystem/components/MochySheetScaffold.kt` | Web 对应 `.workspace-popover`（`--popover-glass` `0.74/0.80` + `blur(20px)`）、移动端 `BaseDialog` `8px` 内缩底部抽屉与 `useNativeTraversal` / `useHistoryLayer` 返回栈。 | 1. 底部抽屉将 `4.dp` 轻模糊/半透明遮罩放在面板**同级兄弟层**，面板内缩 `8.dp`、`20.dp` 圆角、采样 `popoverGlass` `20.dp` 磨砂玻璃，支持顶部拖拽跟手回弹或速度投射滑出。<br>2. 全栈接入 `PredictiveBackHandler`（`OnBackInvokedCallback`，Manifest 开启 `android:enableOnBackInvokedCallback="true"`）：按 `弹出菜单/对话框 → LIFO 全屏工作区栈 → 会话地图（详情→总览→关闭） → 会话面板抽屉 → ChatScreen/设置子页 → 系统桌面` 优先级实时响应手指侧滑进度 `progress`（面板跟手微缩 `1.0f → 0.92f` + 边缘位移），松手完成返回时对侧栏置 `skipEnterAnimation = true`（对齐 Web `instantBack`）。 | 原生支持 Android 15/16 系统级边缘左/右侧滑预测预览与中途松手取消，消除覆盖层误退整个页面或返回后列表二次闪烁。 | **禁止**在抽屉内使用默认灰白不透明表单底；**禁止**在 `ComposerBar` 上加模糊；**禁止**预测式返回落地侧栏后重播会话行错峰入场动效；**禁止**在全屏工作区或会话地图开启时侧滑直接退回会话列表。 |
| `ANDROID-NATIVE-R1-05` | **Scheme A Liquid Glass 导航胶囊与三档自适应多栏工作区外壳**<br>`domain/layout/AdaptiveLayoutCalculator.kt`<br>`designsystem/tokens/MochyAdaptiveLocals.kt`<br>`shared/navigation/RegularGlassNavBars.kt`<br>`shared/navigation/RegularCollapsedGlassNavCapsule.kt`<br>`app/MochyRootShell.kt` | Web 桌面端左侧竖向导航栏 + 主列 + 工作区详情板；手机窄屏切换底部悬浮导航坞。 | 严格按窗口尺寸分三档（严禁按设备型号或写死 `768dp` 切换，与 iOS 三档统一）：<br>• **`COMPACT`**（`width < 600dp \|\| height < 480dp`，含 `<360dp` 极窄外屏与短屏横屏）：维持底部 `56.dp` 悬浮玻璃四标签坞 + 全屏推入与预测式返回。<br>• **`REGULAR_MEDIUM`**（`600dp ≤ width < 1024dp && height ≥ 480dp`）：隐藏底部坞，Regular 外壳位于 `statusBars`/`captionBar` 之下与 `navigationBars` 之上并统一施加 `8.dp` 外边距，采用 **Scheme A Regular Liquid Glass 导航胶囊**（移除桌面式左侧竖向导航轨；主列展开/覆层态顶部与详情顶栏 `y = 8.dp` 齐平放置 `44.dp` 分段胶囊 `消息`/`空间`/`环境`/`设置` + `PanelLeft` 折叠钮，宽度 `≤ 240.dp` 窄主列时收起文字仅留图标防截断；主列折叠或 `<700dp` 覆层收起时，详情顶栏左上内联呈现 `~84×44.dp` 紧凑导航胶囊）+ **全部 4 个 Regular 目的地均支持按标签页独立折叠的主列**（`<760dp` 宽 `256dp`、`760..1099dp` 宽 `284dp`、`≥1100dp` 宽 `308dp`；`<700dp` 倾向覆层主列，支持 `Ctrl/Meta+Shift+S` 与胶囊开关切换）+ 四个目的地统一 `20.dp`（`MochyRadius.Xxl`）圆角详情主板 + 外侧水平留白之内居中限宽 `784.dp` 的对话阅读列（结构化设置详情表单统一居中限宽 `672.dp`）。<br>• **`REGULAR_EXPANDED`**（`width ≥ 1024dp && height ≥ 480dp`）：沿用 Scheme A 导航胶囊 + 按标签页独立折叠的主列（`≥1100dp` 宽 `308dp`）+ 统一 `20.dp` 圆角详情主板，并在 **`tier == REGULAR_EXPANDED` 且避让铰链后的实测详情板宽 `≥ 760dp`** 时，于 **`Messages`、`CloudSpace` 与 `Environments` 三个目的地统一在同一块避让铰链后的 `20.dp` 详情玻璃主板右侧以 `.inspector-sheet--inset` 二层同心抬起卡片停靠检查器**（`12.dp` 圆角、`start = 4.dp, top/end/bottom = 8.dp`、外槽位含 `+12.dp` 水平留白、`Elev0` 零竖向分割线）。`REGULAR` 档返回键先逐级关浮层/工作区栈/切回 `Messages`，不将当前会话弹出成空白面板。 | 对齐 Android 16/17 与 Google Play 折叠屏/大屏合规时间线（当前 `minSdk = 35` / `targetSdk = 36`，`targetSdk = 36` 在 `≥600dp` 移除竖屏与信箱锁定；**2027 年 4 月**起强制生效面向**折叠屏**的 **Tier 3 自适应质量标准与额外 3 张折叠屏截图**；**2027 年 8 月**起新应用与更新强制升级 **`targetSdk = 37`**），并与 iOS 1:1 统一三档几何与 Liquid Glass 导航。 | **禁止**写死 `768dp` 或按设备型号判断布局；**禁止**在短屏横屏（`height < 480dp`）误开多栏壳；**禁止**在 `REGULAR` 档同时渲染底部坞与 Scheme A 导航胶囊；**禁止**主列选中底使用强调色大块填充（须保持中性 `fill2`）。 |

### 2.2 `ANDROID-NATIVE-R2`：Web 无法实现的硬件与 Android OS 原生能力特化

| ID | 目标组件与 `.kt` 路径 | Web 基线 | Android 原生升级方案 | 立项理由 | 禁止退化红线 |
| --- | --- | --- | --- | --- | --- |
| `ANDROID-NATIVE-R2-01` | **克制的 `VibrationEffect` 触感反馈引擎**<br>`shared/feedback/TactileEngine.kt` | Web 在移动端浏览器普遍缺失精细触感或不支持 Vibration API。 | 基于 `VibratorManager` / `Vibrator` 封装 `TactileEngine`，优先采用 Android 15/16 高清触觉原语（`VibrationEffect.EFFECT_TICK`、`EFFECT_CLICK`、`EFFECT_HEAVY_CLICK` 及 `VibrationEffect.startComposition()` 的 `PRIMITIVE_TICK` / `PRIMITIVE_QUICK_RISE` / `PRIMITIVE_LOW_TICK`，带 `USAGE_TOUCH` 属性），**严格限定在 8 个语义边界触发**：`sendLanding`、`thinkingDetent`、`modeToggle`、`swipeThresholdSnap`、`branchSwitchTick`、`contextMenuLift`、`questionNudge`、`runEnded`。提供设置开关（默认开）。 | 在棘轮换档、左滑越界吸附、长按浮起与待答提醒时给予精密物理刻度感。 | **绝对禁止**在流式 token 输出、打字按键或常规列表滚动时触发任何震动；关闭「触感反馈」开关或系统触感总开关关闭时必须 100% 静默。 |
| `ANDROID-NATIVE-R2-02` | **零音频焦点抢占的环境微音效引擎**<br>`shared/feedback/AmbientSoundEngine.kt`<br>`shared/feedback/PcmWaveSynthesizer.kt` | Web 无交互微音效。 | 内存实时合成 16-bit 单声道 `44100 Hz` PCM 波形（仓库内零二进制音频文件入库），通过配置了 `AudioAttributes.Builder().setUsage(AudioAttributes.USAGE_ASSISTANCE_SONIFICATION).setContentType(AudioAttributes.CONTENT_TYPE_SONIFICATION).build()` 的 `SoundPool` / 静态 `AudioTrack` 播放：`playSendPop()`（`42ms`，`480→760Hz` 上扬轻啵声，增益 `0.22f`）与 `playCompletionChime()`（`220ms`，`880Hz` + 错开 `55ms` 的 `1318.5Hz` 纯五度双音，增益 `0.26f`）。提供设置开关（默认开）。 | 提供轻柔的发送确认与长任务完成听觉闭环，同时**绝不抢占或压低（duck）Spotify、播客或视频的音频焦点**。 | **绝对禁止**调用 `AudioManager.requestAudioFocus` 或使用 `USAGE_MEDIA`；**必须**检查 `AudioManager.ringerMode == RINGER_MODE_NORMAL` 以自动尊重系统静音/震动模式；**禁止**提交 `.wav`/`.mp3`/`.ogg` 二进制文件。 |
| `ANDROID-NATIVE-R2-03` | **Android 16 实时进度通知（Live Updates）与统一推送接缝**<br>`app/LiveRunNotificationCoordinator.kt`<br>`app/MochyPushMessagingService.kt`<br>`transport/api/PushClient.kt` | Web 退后台或锁屏后 SSE 易被冻结，无法在状态栏胶囊与锁屏持续展示 Agent 进度。 | 1. 推送登记：当 `/api/capabilities` 返回 `push == true` 时，通过 `PUT /api/push/devices/{id}` 上报 `{"platform": "android", "environment": "production"\|"sandbox", "device_token": "<token>"}`（退出登录或关开关调用 `DELETE /api/push/devices/{id}`）。<br>2. **Android 16 (API 36) Live Updates**：使用 `Notification.ProgressStyle` + `Notification.Builder.setRequestPromotedOngoing(true)`（校验 `NotificationManager.canPostPromotedNotifications()`，API 35 自动回退至高可读常驻前台进度通知），在状态栏状态芯片与锁屏实时展示会话标题、阶段（思考中/执行工具/回复中/等待回答/已完成/失败）、`setUsesChronometer(true)` 计时与 `mochy://branch/{branchId}` 深链 `PendingIntent`。<br>3. **前台同分支静默抑制**：当用户正处于前台且打开同一 `branchId` 时，抑制弹出横幅/响铃（对齐 `web/docs/behavior/runs.md` §9）。 | 让用户在切出应用或锁屏期间一眼掌握 Agent 耗时、工具进度与待答提问，点击即刻深链回到对应分支现场。 | **禁止**在用户正浏览同一 `branchId` 时弹出重复通知横幅；手动取消（`cancelled`）或重启接管中（`interrupted`）不弹终态提醒；无推送凭据或自编译无 FCM 环境时必须平滑降级至前台活跃期间的本地 Live Update，绝不崩溃或阻断对话。 |
| `ANDROID-NATIVE-R2-04` | **`AuthTabIntent` / Custom Tabs OAuth2 PKCE + Keystore 硬件加密 + 多服务器切换**<br>`transport/auth/CustomTabsAuthLauncher.kt`<br>`transport/auth/KeystoreCredentialStore.kt`<br>`app/AuthCallbackActivity.kt`<br>`stores/AppSessionStore.kt` | Web 与单一部署同源，靠浏览器 Cookie 跳转 `/api/auth/login`。 | 1. 支持构建期可选注入 `BuildConfig.MOCHY_DEFAULT_SERVER_URL`（开源默认空串不显示任何写死域名；注入非空时显示「连接官方服务」一键入口）+ 任意自部署地址 `GET /api/capabilities` 探测（`identity == "local"` 时展示友好桌面回环阻断卡片）。<br>2. 采用 `androidx.browser.auth.AuthTabIntent`（不支持时自动回退 `CustomTabsIntent`）拉起 `GET /api/auth/authorize`（`response_type=code`、`code_challenge_method=S256`、`redirect_uri=mochy://auth/callback`，统一兼容 `builtin` 单密码与复用 `/api/auth/callback` 的 `oidc` 登录），由 `AuthCallbackActivity`（`launchMode="singleTask"`）接收授权码并调用 `POST /api/auth/token` 换取 Bearer 令牌，再调 `GET /api/auth/userinfo`。<br>3. 令牌使用 Android Keystore 硬件背书的 `AES/GCM/NoPadding`（`256-bit` 密钥，每次加密随机生成 `12-byte` IV，`128-bit` 认证标签）经 `KeystoreCredentialStore` 密文存储。<br>4. 支持多服务器档案保存与切换：**侧栏顶栏服务器切换药丸仅在 `servers.size > 1` 时渲染**；切换 `(serverId, userSub)` 时原子取消在途协程并重置所有业务 Store。 | 原生多自托管实例支持、共享系统浏览器 Passkey/MFA/密码填充上下文，并以硬件级 Keystore 保护会话令牌。 | **禁止**自绘原生密码框直连 OIDC IdP；**禁止**把 Bearer 令牌明文写入 `SharedPreferences` 或日志；**禁止**在 `servers.size <= 1` 时在侧栏顶栏显示服务器药丸；**仅 HTTP 401 才判定掉登录**，离线/超时有缓存时必须放行。 |
| `ANDROID-NATIVE-R2-05` | **原生 Photo Picker、相机、SAF 文档选择器、`PdfRenderer` 与系统分享/存图**<br>`shared/media/AttachmentPickers.kt`<br>`shared/workspace/PdfPageViewer.kt`<br>`shared/media/MediaShareSaver.kt` | Web 使用 `<input type="file">`、PDF.js 与浏览器下载。 | 1. 选图走系统 `PickMultipleVisualMedia`（零存储权限申请，按剩余槽位动态限额）；拍照走 `TakePicture` + 应用私有 `FileProvider` 临时 URI（自动修正 EXIF 旋转并将非通用格式转为标准 JPEG/PNG）；选文件走 SAF `OpenMultipleDocuments`。<br>2. PDF 预览直接使用 Android 原生 `android.graphics.pdf.PdfRenderer` 离屏按需渲染高清位图页（支持双指缩放、页码指示与跳页，零 WebView/第三方重库）。<br>3. 图片灯箱与对话分享长图对接 `Intent.ACTION_SEND` 系统分享面板、`ClipboardManager`（`ClipData.newUri`）图片复制与 `MediaStore.Images.Media`（`Pictures/Mochy`）无权限写入。 | 提供零权限摩擦、60/120fps 顺滑的原生媒体选传、PDF 阅读与系统级分享闭环。 | 附件数量上限、单文件大小/MIME 校验与错误提示文案必须与 Web 完全一致；`PdfRenderer` 的 `ParcelFileDescriptor` 与 `Page` 必须在 `DisposableEffect` / `finally` 中严格关闭防句柄泄漏。 |
| `ANDROID-NATIVE-R2-06` | **`WindowInsetsAnimationCompat` 跟手收键盘、发送保活焦点与空屏海报防跳**<br>`shared/navigation/ImeInsetsModifiers.kt`<br>`features/chat/composer/ComposerBar.kt`<br>`features/chat/transcript/EmptyChatPoster.kt` | Web 依赖 `VisualViewport` 监听与滚动补丁应对移动端软键盘弹跳。 | 1. `MainActivity` 配置 `android:windowSoftInputMode="adjustResize"` + `WindowCompat.setDecorFitsSystemWindows(window, false)`；对话流与会话列表挂载基于 `WindowInsetsAnimationControllerCompat` + `NestedScrollConnection` 的交互式跟手收键盘修饰符，手指在列表向下拖拽即可逐帧平滑推下软键盘。<br>2. **点击发送按钮（`onSend`）时严禁清除 `FocusRequester` 或隐藏 `SoftwareKeyboardController`**，输入框保持聚焦与键盘常开，支持连续多条快发。<br>3. `EmptyChatPoster` 布局测量排除 `WindowInsets.ime`，键盘开合时问候大标题与 `-12°` 水印纹丝不动，仅底部 `ComposerBar` 跟手升降。 | 达成媲美顶级原生 IM 的键盘跟手物理阻尼与连续快发手感，彻底根治空会话弹键盘时海报跳顶问题。 | **禁止**在发送回调中调用 `focusManager.clearFocus()` 或 `keyboardController?.hide()`；**禁止**给 `EmptyChatPoster` 传入 `imePadding()` 导致问候语随键盘上下弹跳。 |
| `ANDROID-NATIVE-R2-07` | **120Hz 原生 `Canvas` 2D 会话树地图与分块安全离屏长图导出**<br>`features/chat/map/ConversationMapCanvas.kt`<br>`features/chat/share/ChatShareLongImageRenderer.kt` | Web 使用 SVG mask + DOM transform 渲染地图，用 `modern-screenshot` 导出长图。 | 1. 会话地图由 L0 `ConversationMapLayoutEngine` 纯函数计算坐标，L3 Compose `Canvas` 原生绘制 `20×20.dp` 点阵（用 `PathOp.Difference` 精确挖空节点与堆叠外轮廓防透点）及三态三次贝塞尔曲线，配合 `awaitEachGesture` 双指几何中心缩放（`0.6f..1.7f`）与 `withFrameNanos` `0.998/ms` 惯性滑行。<br>2. 分享长图导出在指定明/暗 `MochyTokens` 作用域下按条带分块离屏光栅化并拼接至软件 `Bitmap.Config.ARGB_8888`（JPEG `quality = 95`），彻底规避长对话超出 GPU `GL_MAX_TEXTURE_SIZE`（通常 `8192/16384px`）导致的崩溃或黑图。 | 发挥原生 GPU/Canvas 在百节点大树与超长多选截图下的帧率稳定性与内存安全性。 | 地图泳道间距、卡片圆角/尾角、堆叠偏移（`2.5.dp × 3`）、书写指针与 `3000ms` 终态保留铁律必须 100% 对齐 Web；长图视觉样式必须复用同一套 `MessageBubble` 规则而非另写简陋模板。 |
| `ANDROID-NATIVE-R2-08` | **原生 WebSocket `terminal.v1` ANSI 终端与移动端快捷按键条**<br>`transport/api/TerminalSessionClient.kt`<br>`domain/workspace/AnsiVtBuffer.kt`<br>`features/environments/AnsiTerminalCanvas.kt`<br>`features/environments/TerminalAccessoryBar.kt` | Web 使用 xterm.js 连接容器与配对电脑的 WebSocket 终端。 | L1 `TerminalSessionClient` 通过 OkHttp WebSocket 对接后端 `terminal.v1` 子协议（窗口行列 `resize`、二进制/UTF-8 stdin/stdout 帧）；纯 Kotlin `AnsiVtBuffer`（配 `AnsiVtGridScreen` / `AnsiVtSgrParser`）解析 VT100/xterm 控制序列与 16/256/24-bit TrueColor 属性格，由 `AnsiTerminalCanvas` 在固定深色屏幕 `tokens.terminal`（`oklch(0.129 0.042 264.695)`）上以系统等宽字体高速绘制，并在软键盘上方固定挂载触感快捷按键条（`ESC`、`TAB`、`CTRL`、`ALT`、`↑`、`↓`、`←`、`→`、`/`、`-`、`粘贴`）。 | 手机软键盘缺少 `ESC`/`CTRL`/方向键，纯原生 Canvas 终端配合辅助键条让移动运维与打断命令零WebView开销且即时响应。 | **禁止**为终端引入 WebView + xterm.js 套壳；终端底色在浅色与深色主题下都必须保持固定深色 `tokens.terminal`。 |
| `ANDROID-NATIVE-R2-09` | **设置「显示」分区显式省略两项桌面专属无效开关**<br>`features/settings/AppearanceDisplayPage.kt`<br>`domain/session/PreferenceModels.kt` | Web `SettingsPanel.vue` 显示分区含「右侧悬停会话（`conversationPeek`）」与「文件预览样式（`fileInspectorStyle`: 单板内嵌/同底渐隐）」。 | 在 Android `AppearanceDisplayPage.kt` 中**显式不渲染** `conversationPeek`（Android 已由 `ANDROID-NATIVE-R1-04` 系统级 120Hz `PredictiveBackHandler` 跟手侧滑预览取代）与 `fileInspectorStyle`（由 `ANDROID-NATIVE-R2-11` 三档自适应外壳自动调度：满足 `tier == REGULAR_EXPANDED` 且避让铰链后的实测详情板宽 `≥ 760dp` 时，在 `Messages`、`CloudSpace` 与 `Environments` 统一以 `.inspector-sheet--inset` 二层同心抬起卡片停靠在同一块避让铰链后的 `20dp` 详情玻璃主板右侧，低于 `760dp` 时退回全屏/抽屉 `FilePreviewPane`）。L0 `PreferenceModels.kt` 完整保留这两个 JSON 字段原样读写透传，保证跨端同步不覆盖桌面设置。 | 坚守“零死开关”原则：不在原生设置页向用户展示拨动后毫无界面变化的空控件。 | **禁止**在设置页渲染不绑定真实 UI 行为的假开关；其余所有可见显示与功能开关（`lightStyle`、`showShadow`、`immersiveChat`、`conversationListCompact`、`hideSubagentConversations`、`conversationRunningHalo`、`sessionPanelLayout`、`secondaryLongContentAutoCollapse`、`reasoningShowHeader`、`hideTimestamp`、`toolCallCompact`、`mergeToolCalls`、`autoExpandStreamingTools`、触感与微音效）必须 100% 实时生效。 |
| `ANDROID-NATIVE-R2-10` | **Jetpack WindowManager `FoldingFeature` 姿态检测、铰链吸附/折痕避让与无损开合连续性**<br>`shared/navigation/WindowAdaptiveObserver.kt`（`ObserveMochyAdaptiveLayout`）<br>`app/AppNavigationState.kt`<br>`app/AppNavigationPersistence.kt`<br>`AndroidManifest.xml` | Web 无法读取物理铰链坐标、折叠角度与半开桌面姿态，窗口变化易中断长连接或丢草稿。 | 1. 仅引入轻量 `androidx.window:window`（零 Material 依赖），由 `ObserveMochyAdaptiveLayout` 通过 `WindowInfoTracker.windowLayoutInfo(activity)` 配合 `collectAsStateWithLifecycle` 将物理 `FoldingFeature` 像素矩形按根容器 `positionInWindow()` 换算为本地 `dp` 坐标，喂入纯 L0 `AdaptiveLayoutCalculator`。<br>2. **垂直折痕/铰链吸附**：大折叠屏展开存在垂直分隔/遮挡折痕时，主从分割缝自动吸附铰链边界并留出遮挡净空。<br>3. **Flip 半开桌面姿态（`HALF_OPENED` 水平折痕，`bounds.top ∈ [120dp, height-120dp]`）**：输出 `tabletopSplitTopDp` / `tabletopSplitBottomDp`；**聊天半开桌面上下分屏已全面落地并与 iOS 达成完整对等**——单一稳定 `Column` 将消息流置于折痕上半屏（净可用高 `≥ 140dp`）、中间保留物理折痕净空（零厚折痕上下各补 `6dp`）、输入框落于扣除底部安全区与实时 IME 后的下半屏（净可用高 `≥ 148dp`），当空间收紧不满足双屏阈值时统一平滑回退为单列且不卸载重挂滚动位置、草稿或输入状态；同时空会话海报、弹窗、底部抽屉、长按菜单、登录引导页与会话地图详情均已避让水平折痕弯折区（终端画布/辅助键条的上下分屏桌面态列为后续规划）。<br>4. **无损开合与 Multi-Resume**：`MainActivity` 声明 `android:resizeableActivity="true"` 及无损 `configChanges`（`orientation\|screenSize\|smallestScreenSize\|screenLayout\|keyboard\|keyboardHidden\|navigation`），折叠/展开、分屏拖拽与并排多窗口期间不重建 Activity，WebSocket/SSE 流式输出、草稿、分支、侧栏折叠态与滚动位置无缝延续。 | 覆写 Android 碎片化厂商的 6 类边缘形态（极窄外屏 `<360dp`、短屏横屏、近方形大折叠、Flip 半开桌面、平板/三折叠/DeX、多窗口并排流式），确保真实折叠设备体验连贯。 | **禁止**引入 `androidx.compose.material3` 窗口类库；**禁止**在 `configChanges` 中吞掉导致暗色主题失效的未处理配置；**禁止**折/展切换时丢失正在输入的草稿或断开活动会话流；**禁止**把折痕计算或 `android.*` 类写入 `L0 domain/`。 |
| `ANDROID-NATIVE-R2-11` | **平板/自由窗口停靠检查器、硬件快捷键（CJK 组合态保护）与指针悬停/右键菜单**<br>`shared/workspace/WorkspaceOverlayEntry.kt`<br>`app/RootKeyboardDispatch.kt`（`handleRootKeyEvent`）<br>`app/MochyRootShell.kt` | Web 桌面端支持右侧分栏文件预览、快捷键操作、鼠标悬停高亮与右键上下文菜单。 | 1. **统一单板停靠检查器（Docked Inspector）**：满足 **`tier == REGULAR_EXPANDED` 且避让铰链后的实测详情板宽 `≥ 760dp`** 时，**`Messages`、`CloudSpace` 与 `Environments` 三个目的地均将 `FilePreview`（以及 `Messages` 的 `ToolSource`）以 `.inspector-sheet--inset` 二层同心抬起卡片停靠在同一块避让铰链后的 `20dp` 详情玻璃主板右侧**（卡片净宽 `360–440dp` / 详情板 `42%`，外槽位含 `+12dp` 水平留白，`12dp` 圆角 = `20 - 8`，边距 `top/end/bottom = 8dp, start = 4dp`，表面 `tokens.inspectorSheet`，阴影 `Elev0`，零竖向直分割线）；拖拽收窄窗口至 `< 760dp` 或落入非 `REGULAR_EXPANDED` 档时无缝退回 Layer-3 全屏/抽屉覆盖层。<br>2. **自由窗口安全区**：正确适配桌面/DeX 窗口的 `captionBar`（顶部标题栏）与 `displayCutout` insets。<br>3. **统一硬件快捷键（`Ctrl` 或 `Meta`）**：`Ctrl/Meta+N` 新建对话、`Ctrl/Meta+1..4` 切主目的地、`Ctrl/Meta+,` 打开设置、`Ctrl/Meta+Shift+S` 在**全部 4 个 Regular 目的地**按标签页独立展开/收起主列（并与导航轨/顶栏开关同步）、`Ctrl/Meta+F` 聚焦搜索、`Ctrl/Meta+Enter` 发送消息、`Ctrl/Meta+.` 停止运行、文件空间 `Ctrl/Meta+Shift+.` 切换隐藏文件、`Esc` 逐级关闭弹层/覆盖层/检查器。所有输入快捷键均检查 CJK 输入法 `TextFieldValue.composition == null`，避免误发或打断拼音候选。<br>4. **指针交互**：侧栏行、消息气泡、文件/环境行接入 `hover` 淡底反馈（无 Material 水波纹）与鼠标右键弹出同一套 Mochy 磨砂上下文菜单。 | 让平板外接键盘/触控板、三折叠展开态与 Samsung DeX / Android 桌面模式获得与 Web 桌面端一致的效率与质感。 | **禁止**在输入法未确认组合态（`composition != null`）时触发 `Enter`/`Ctrl+Enter` 发送；**禁止**因鼠标悬停或右键改用系统灰白 `PopupMenu` 或 Material 水波纹；**禁止**在非 `REGULAR_EXPANDED` 档或避让铰链后的实测详情板宽 `< 760dp` 时强行挤压停靠检查器，也禁止为检查器另套第二块独立外板。 |

---

## §3 全量可审计资产与功能核查清单（170 项原子核销门禁）

> **执行与验收口径**：以下每一条 `- [ ]` 均为独立可机读统计的交付原子项，标注了精确的数学参数与目标 `.kt` / 资源路径。实现落地并通过自动化单测与 UI 测试后，逐项勾选为 `[x]`。

### 3.1 字体资产、合字抑制、15 档字号阶梯与四档中性 Ink（22 项）

- [x] `android/app/src/main/res/font/plus_jakarta_sans_variable.ttf`：打入 Web `scripts/gen-jakarta.py` 裁剪全部合字（`ff/fi/fl/ffi/ffl`）后的正体可变字体（字重轴 `200..800`）。
- [x] `android/app/src/main/res/font/plus_jakarta_sans_italic_variable.ttf`：打入同源去合字斜体可变字体（真斜体字形，禁止伪斜体拉伸）。
- [x] `android/app/src/main/res/font/OFL.txt`（或 `assets/fonts/OFL.txt`）：随包附带 SIL Open Font License 1.1 许可证文本。
- [x] `designsystem/tokens/MochyTypography.kt` 合字双重抑制与回退栈：西文主字体绑定 `PlusJakartaSans` Variable FontFamily，所有 `TextStyle` 统一声明 `fontFeatureSettings = "liga 0, clig 0, calt 0"`（等宽数字场景声明 `"liga 0, clig 0, calt 0, tnum 1"`）；中文自动回退至 Android 系统内置 `Noto Sans CJK SC`（完整支持 `400`/`500`/`600` 字重）；等宽代码栈统一绑定 `FontFamily.Monospace`（零网络字体请求）。
- [x] `MochyTypography.displayPoster(...)`（Web `text-display`）：空首屏海报独占，容器宽 `<= 390.dp` 时 `32.sp/40.sp`、`>= 690.dp` 时 `44.sp/52.sp`、中间按 `32f + 12f * ((widthDp - 390f) / 300f).coerceIn(0f, 1f)` 线性插值，行高恒为 `fontSize + 8.sp`，`FontWeight.Medium (500)`。
- [x] `MochyTypography.display2XL`（Web `text-2xl`）：`24.sp` / 行高 `32.sp` / `FontWeight.SemiBold (600)`，用于展示大数字与 Markdown `H1`。
- [x] `MochyTypography.displayXL`（Web `text-xl`）：`20.sp` / 行高 `28.sp` / `FontWeight.SemiBold (600)`，用于侧栏顶栏「消息」主标题（配 `letterSpacing = (-0.5).sp`）与 Markdown `H2`。
- [x] `MochyTypography.pageTitle`（Web `text-lg`）：`18.sp` / 行高 `26.sp` / `FontWeight.Medium (500)`，用于 `52.dp` 高 `MochyPageHeader`（设置、文件空间、环境页唯一页标题）。
- [x] `MochyTypography.heading`（Web `text-base`）：`16.sp` / 行高 `24.sp` / `FontWeight.Medium (500)`，用于浮层、弹窗、底部抽屉、会话面板与区块标题（Markdown `H3` 用 `SemiBold 600`）。
- [x] `MochyTypography.body`（Web `text-sm` 400）：`14.sp` / 行高 `22.sp` / `FontWeight.Normal (400)`，用于聊天气泡正文、输入框、设置列表行名、紧凑密度会话标题。
- [x] `MochyTypography.bodyMedium`（Web `text-sm` 500）：`14.sp` / 行高 `22.sp` / `FontWeight.Medium (500)`，用于按钮文字、默认密度会话标题、聊天顶栏胶囊标题、基准 12 块标题（严禁使用 `450` 中间字重）。
- [x] `MochyTypography.code`（Web `text-code`）：`13.sp` / 行高 `20.sp` / `FontWeight.Normal (400)` / `FontFamily.Monospace`，专用于紧挨 `14.sp` 正文的行内等宽标识符（光学等大）。
- [x] `MochyTypography.codeSmall`（Web 代码井/终端）：`12.sp` / 行高 `18.sp` / `FontWeight.Normal (400)` / `FontFamily.Monospace`，用于 `.tool-code-well`、Diff 行与代码块。
- [x] `MochyTypography.caption`（Web `text-xs` 400）：`12.sp` / 行高 `16.sp` / `FontWeight.Normal (400)`，用于基准 14 块副标题/会话摘要、基准 12 块（工具卡/思考过程/弹窗说明）正文。
- [x] `MochyTypography.captionMedium`（Web `text-xs` 500）：`12.sp` / 行高 `16.sp` / `FontWeight.Medium (500)`，用于顶栏岛文字、分段切换 `MochyPillToggle`、文字链接 `.ms-link`、回复发送者与回答者署名。
- [x] `MochyTypography.meta`（Web `text-meta` 400）：`11.sp` / 行高 `16.sp` / `FontWeight.Normal (400)`，用于基准 12 辅助说明与底栏坞未选中标签（底栏标签行高显式收至 `12.sp`）。
- [x] `MochyTypography.metaMedium`（Web `text-meta` 500）：`11.sp` / 行高 `16.sp` / `FontWeight.Medium (500)`，用于底栏坞选中标签与紧凑状态药丸。
- [x] `MochyTypography.metaMono`（Web `.tool-header-time`）：`11.sp` / 行高 `16.sp` / `FontWeight.Normal (400)` / `FontFamily.Monospace` / `letterSpacing = 0.22.sp` (`0.02em`) / `tnum 1`，用于工具耗时、计时器与用量微数字。
- [x] `MochyTypography.labelSm`（Web `text-label-sm`）：`10.sp` / 行高 `16.sp` / `FontWeight.Medium (500)`，用于图标旁短徽标、`LineToggleChip`（`N枝`）及浮层行 `12.sp` 名称下的状态提示行。
- [x] 四档中性 Ink 精确 OKLCH 亮度与微彩度（`designsystem/tokens/MochyPalette.kt`）：
  - `ink`：浅 `L = 0.265, C = 0.0045 * k * 0.7` / 深 `L = 0.938, C = 0.0045 * k * 0.4`（正文与标题）；
  - `inkSoft`：浅 `L = 0.395, C = 0.0045 * k * 0.95` / 深 `L = 0.845, C = 0.0045 * k * 0.7`（发送者名、选中回答者、工具路径/命令参数）；
  - `ink2`：浅 `L = 0.450, C = 0.0045 * k * 1.0` / 深 `L = 0.780, C = 0.0045 * k * 0.95`（需阅读的次级描述、会话摘要、弹窗正文）；
  - `ink3`：浅 `L = 0.530, C = 0.0045 * k * 0.95` / 深 `L = 0.700, C = 0.0045 * k * 0.95`（扫视信息：模型 ID、时间、计数、行号、占位符；全底面对比度 `>= 4.5:1`，相邻档 `ΔL >= 0.08`、`inkSoft` 两侧 `ΔL >= 0.05`）。
- [x] `MochyTokens.withPromotedQuietInk()`（`designsystem/tokens/MochyTheme.kt`）：在消息气泡（含气泡内工具卡与代码井）、导航选中行（`.nav-selected`）、侧栏置顶底板（`PinnedConversationsPlate`）与用量小计行作用域内，将 `LocalMochyTokens` 的 `ink3` 自动提档指向 `ink2`（对比度 `>= 5.5:1`）。
- [x] 空首屏唯一半透明墨色 `tokens.watermark`：`OKLCH(L = ink.L, C = ink.C, H = ink.H, alpha = 0.06f)`，严禁用于任何可读文本。

### 3.2 OKLCH 色彩引擎、9 套 Web 预设 + 自定义色相、窗光、玻璃材质与阴影（27 项）

- [x] `designsystem/tokens/OKLCHMath.kt` Ottosson 纯函数色彩引擎：精确实现 `oklchToLinearSrgb(L, C, H)`、sRGB gamma `encode`/`decode`、28 轮二分 `maxChroma(L, H)`、WCAG 相对亮度 `luminance` 与 `contrast(a, b)`、gamma 空间 alpha 合成 `over(top, back)`、`rgbToOklch`、逆向半透明求层 `layer(target, back, alpha)` 及 40 轮二分保色相染色 `tintFromAccent(accentRgb, k, targetL)`，并支持线性 sRGB → `ColorSpaces.DisplayP3` 广色域转换。
- [x] `AccentPreset.Violet`（默认，「紫」，`H = 286f`）：`designsystem/tokens/MochyAccentPresets.kt` 预设令牌与色板派生。
- [x] `AccentPreset.Indigo`（「靛蓝」，`H = 264f`）：预设令牌与色板派生。
- [x] `AccentPreset.Steel`（「钢蓝」，`H = 240f`）：预设令牌与色板派生。
- [x] `AccentPreset.Pine`（「松绿」，`H = 168f`）：预设令牌与色板派生。
- [x] `AccentPreset.Champagne`（「香槟金」，`H = 66f, fixedL = 0.76f, fixedC = 0.07f`）：固定高明度与浅色淡底阶梯 `0.14f / 0.22f`。
- [x] `AccentPreset.Rose`（「绯红」，`H = 10f`）：预设令牌与色板派生。
- [x] `AccentPreset.Berry`（「莓红」，`H = 345f`）：预设令牌与色板派生。
- [x] `AccentPreset.Iris`（「鸢尾」，`H = 318f`）：预设令牌与色板派生。
- [x] `AccentPreset.Graphite`（「石墨」，`H = 0f, neutral = true`）：零彩度中性玻璃、无色窗光与中性气泡派生。
- [x] `AccentSelection.Custom(hue, customL, customC)`（「自定义主题色」）：支持 0°–360° OKLCH 色相环与 Hex 取色器提取色相走同一套 `derivePalette` 管线，保证对比度与微染灰阶恒合规。
- [x] 强调色色域共享率与对比度自动拟合（`MochyPalette.kt`）：`ACCENT_SHARE = 0.80f`，`ACCENT_CHROMA_CAP` 浅 `0.142f` / 深 `0.100f`；浅色起始 `L = 0.52f`（深色 `0.75f`）按 `-0.005f` 步降直至对 `onLight (L=0.995)` 对比度 `>= 4.8:1`；`accentInk` 在全部 6 种底面（含窗光最劣角 `worstPaneRgb`）步进拟合至 `>= 4.65:1`；焦点环色 `mark` 拟合至 `>= 3.15:1`；`accentFill1/2` 阶梯严格遵循 `hue (浅 0.08/0.145, 深 0.14/0.22)`、`pale (0.14/0.22)`、`neutral (浅 L=0.32 @ 0.095/0.155, 深 0.105/0.165)`。
- [x] 浅色窗光风格 `LightStyle.Clear`（清透，默认）与 `LightStyle.Classic`（经典）：按 `warmth = cos((H - 80°) * π / 180)` 计算 `strength = if (classic) 1f else 0.4f + 0.6f * ((1f - warmth) / 2f)^2`，同步缩放浅色画布、玻璃底板与冷暖轴（`80° / 260°`）右上环境光彩度。
- [x] 明暗主题三态（`ThemeMode.System` / `Light` / `Dark`，默认 `System`）：由 `PreferencesStore` 持久化并实时驱动 `MochyTheme` 与 `WindowInsetsControllerCompat.isAppearanceLightStatusBars / NavigationBars`。
- [x] 三束椭圆径向窗光画布（`designsystem/materials/MochyWindowCanvas.kt`）：精确绘制 `lightKey`（浅 `oklch(1 0 0 / 0.88)` / 深 `L=0.44, C<=0.022, a=0.12`）、`lightAmbient`（浅 `L=0.90, a=0.50` / 深 `L=0.25, C<=0.045, a=0.30`）、`lightShade`（浅 `oklch(0.62 0 0 / 0.15)` / 深 `oklch(0 0 0 / 0.22)`）及其同色零 alpha 终点。
- [x] 核心表面与深色无描边明度阶梯（`MochyPalette.kt`）：`canvas`（浅 `0.948` / 深 `0.158`）、`plate`（浅 `0.99@0.60` / 深 `0.215@0.72`）、`plateSolid`、`tray` / `traySolid`、`surface`（浅 `1.0` / 深 `0.246`）、`surfaceSubtle`（浅 `0.98` / 深 `0.222`）、`surfaceTool`（`Color.Transparent`）、`surfaceCode`（浅 `m(0.32, 0.045, 0.45)` / 深 `oklch(0 0 0 / 0.26)`）、`inspectorSheet`、`raised`（浅 `0.996@0.94` / 深 `0.294@0.94`）、`raisedSolid`、`field`（浅 `1.0@0.56` / 深 `0.30@0.50`）、`fill1`、`fill2`、`selectedSurface`（`= fill2`）、`line`、`lineStrong`、`edge`、`muted`、以及固定深色终端底 `terminal`（`oklch(0.129 0.042 264.695)`）。
- [x] 四档磨砂玻璃材质修饰符（`designsystem/materials/MochyGlassModifiers.kt`）：统一封装无框羽化档（`textGlass`，`10.dp` 模糊）、灵动胶囊档（`islandGlass`，`island` 浅 `0.42f` / 深 `0.48f`，激活 `0.62f / 0.66f`，`10.dp` 模糊 + `1.70x / 1.55x` 饱和度）、浮层面板档（`popoverGlass`，浅 `0.74f` / 深 `0.80f`，`20.dp` 模糊 + `1.25x / 1.15x` 饱和度）、工作区底板档（`plateGlass`，浅 `0.60f` / 深 `0.72f`，`20.dp` 模糊 + `1.08x / 1.04x` 饱和度）及凹槽滑块档（`glassThumb`：`track` `L=0.943/0.173 @ 0.82f` + `thumb` `raisedRgb @ 0.45f` / `0.72f`）；业务层严禁散写自定义 `blur(...)`。
- [x] 135° 连续 `1.dp` 定向高光切边（`designsystem/materials/MochySpecularRim.kt`）：在组件外轮廓内侧以 `drawWithCache` 绘制 `1.dp` 渐变环（绝不使用外扩 `border` 以免挤出双轮廓）：
  - `Standard`（`plate/raised/popover/island`）：`135°` 线性渐变 `0% white@specStart(浅 0.86 / 深 0.14) → 45% white@specMid(浅 0.32 / 深 0.05) → 100% white@rimFar(浅 0.55 / 深 0.075)` 整圈不断开；
  - `Thumb`（`.glass-thumb`）：`135°` 左上 `specStart` 向右下渐隐；
  - `Notice`（`ChatHeaderNotice`）：左上至右下 `0% white@(0.68/0.24) → 22% white@(0.26/0.08) → 48% white@0f`，阴影侧与底边完全零白边。
- [x] 聊天气泡底色方程（`MochyPalette.kt`）：`bubbleAssistant`（浅 `m(0.32, 0.052, 0.45)` / 深 `m(0.92, 0.042, 0.35)`）；`bubbleUser` 采用 `tintFromAccent` 在浅色按 `share = 0.22 * sqrt(0.142 / accent.C)`、目标明度 `L = 0.927`（深色 `share = 0.30, L = 0.275`）反推叠在 `paneRgb` 上 `TINT_ALPHA = 0.30f` 的半透明色层（`graphite` 保持零彩度）。
- [x] 无色阴影阶梯与 `showShadow` 全局开关（`designsystem/materials/MochyElevation.kt`）：完整实现零色相阴影 `Elev0`、`Card`、`Elev1`、`Elev2`、`Bubble`、`Notice`、`Peek`、`Contact`、`Thumb` 与内凹滑槽阴影 `Well`（左上内暗 `0.16/0.62` + 右下内亮 `0.88/0.10` + `0.5.dp` 内边）；当 `PreferencesStore.showShadow == false` 时，清空 `Elev0/Card/Elev1/Elev2/Bubble/Notice/Peek` 外投影（聊天分享导出作用域同步清空），保留焦点环、`Well`、`Contact`、`Thumb` 与运行灯呼吸光。
- [x] 发光状态灯（Display-P3）与四族状态涂色（`designsystem/tokens/MochySemanticTokens.kt`）：
  - 灯色（明暗同值，广色域屏幕推至 P3）：`lampOk = oklch(0.70 0.269 150)`（sRGB `C=0.193`）、`lampRun = oklch(0.64 0.215 256)`（sRGB `C=0.175`）+ 全站唯一发光 `lampRunGlow`（浅 `a=0.35` / 深 `a=0.60`）、`lampWarn = oklch(0.78 0.194 70)`、`lampErr = oklch(0.62 0.285 27)`；
  - 涂色（按明暗分调，全部 `-ink` 跨所有底面与自身 `-soft` 对比度 `>= 4.5:1`）：`ok`、`run`、`warn`、`danger` 及其 `Ink`、`Soft`、`Hover`、`On*`（含 `onWarn = oklch(0.23 0 0)`）。
- [x] 代码语法高亮与 Diff 双色带令牌（`MochySemanticTokens.kt`）：完整移植 `codeKeyword`、`codeEntity`、`codeConstant`、`codeString`、`codeBuiltin`、`codeComment`、`codeTag`、`codeBullet`、`codeAdditionBg`、`codeDeletionBg` 明暗双套色值。
- [x] 思考档位滑块独立色板（`MochySemanticTokens.kt`）：全站唯一不随主题色预设变化的固定色组——普通档天蓝 `thinking (0.595, 0.2031, 261.3)` / `thinkingInk`，最高档深蓝至紫渐变 `thinkingUltraFrom (0.417, 0.1874, 268.5)` → `thinkingUltraMid (0.60/0.665, 0.21/0.1945, 294)` → `thinkingUltraTo (0.56/0.584, 0.19/0.1867, 287)` / `thinkingUltraInk`。
- [x] `designsystem/components/StatusLamp.kt` 与 `ToolStatusTick.kt`：
  - `StatusLamp` 默认直径 `6.dp`（支持 `Large = 8.dp`），外布局盒恒为 `size × size`（运行光在修饰符层向外绘 `6.dp` 柔光不撑大布局）：`Ok`、`Run`（灯核不动，柔光 `0.25f ↔ 1.0f` 按 `1800ms` 呼吸，降动效固定 `0.60f`）、`Warn`、`Err`、`Off`（`1.5.dp tokens.ink3` 空心圆环）；
  - `ToolStatusTick`：`2×8.dp`、`2.dp` 圆角竖刻度条，覆盖 `Running`（`lampRun` + `1.8s` 呼吸光）、`Done`（`ok`）、`Error`（`lampErr`）、`Aborted`（`ink3 @ 0.60f`）、`Waiting`（`accent`）。
- [x] `designsystem/components/MochyButton.kt`（对齐 `.ms-btn`）：覆盖 `Primary`、`Quiet`、`Ghost`、`GhostDanger`、`Danger`（淡红破坏性操作入口）、`DangerSolid`（不可撤销终局确认实心红）6 种色调，触屏尺寸默认 `40.dp`、`Large = 44.dp`、`Small = 32.dp`（外扩 `44.dp` 触控区），圆角 `8.dp`。
- [x] `designsystem/components/MochySwitch.kt`（对齐 `.ui-switch`）：`Regular` 独立开关 `36×20.dp`（圆球 `16.dp`，热区外扩 `44×44.dp`）与 `Small` 行内只读状态标记 `28×16.dp`（圆球 `12.dp`，无独立热区，由整行 `Role.Switch` 承载）；开启态轨道 `tokens.accent`，浅色开启圆钮恒为纯白 `switchThumbOn`（在香槟金轨道上保持清晰），深色为 `tokens.onAccent`。
- [x] `designsystem/components/MochyPillToggle.kt`、`MochySurfaceInput.kt`、`MochyBadge.kt`、`MochyConfirmDialog.kt`：
  - `MochyPillToggle`：外轨道圆角 `8.dp`（`fill1`），内滑块圆角 `6.dp`（`= 8 - 2` 同心嵌套，`raisedSolid` + `Elev0`），滑块位置与宽度跟随选中项走 `MochyMotion.layout` 弹簧；
  - `MochySurfaceInput`：静止 `fill1` 无边框，聚焦升至 `field` + `1.dp mark` 内边 + `3.dp fill1` 外环，校验出错 `1.dp danger` 内边；
  - `MochyBadge` / `MochyChip`：品牌状态徽章（`accentFill1` + `accentInk`）与中性事实标签（`fill1` + `ink2`），圆角 `4.dp`；
  - `MochyConfirmDialog`：破坏性确认双按钮在手机竖屏纵向叠放（实心红 `DangerSolid` 确认在上，`Quiet` 取消在下）。

### 3.3 阻尼弹簧动效、无障碍退化、触感引擎与微音效引擎（16 项）

- [x] `designsystem/tokens/MochyMotion.kt` 四档唯一阻尼弹簧源（严禁在业务组件硬编码 `tween(300)` 或野生 `CubicBezierEasing`）：
  - `stream`：`response = 92ms, dampingRatio = 1.0f`（沉降 `136ms`），用于流式气泡壳宽度追随、等待三点交接、长按满 `400ms` 瞬间的按压下沉；
  - `pop`：`response = 300ms, dampingRatio = 0.78f`（沉降 `397ms`，单次约 `2%` 过冲），用于气泡从尾角 `scale(0.4f → 1f)` 长出、消息菜单 `scale(0.6f → 1f)` 弹出、开关与滑块落位；
  - `layout`：`response = 260ms, dampingRatio = 1.0f`（沉降 `383ms`，临界阻尼零过冲），用于折叠开合、列表行重排、底部抽屉升降、长按抬手回弹、回底水滴形变；
  - `fade`：`response = 160ms, dampingRatio = 1.0f`（沉降 `236ms`），用于透明度、状态色切换与伴随小位移。
- [x] `MochyMotion.layoutForDistance(distanceDp, viewportHeightDp)` 大位移周期自适应：当折叠/展开位移 `> 80.dp`（`LAYOUT_REACH`）时，响应周期按 `260ms * sqrt(min(distanceDp, viewportHeightDp) / 80f)` 放大，使长块收放拉动消息列表的峰值加速度恒不超标；所有进行中改目标的动画必须依托 Compose `Animatable` 保留当前位置与瞬时速度连续转向。
- [x] `LocalReducedMotion` 全局降动效契约：读取系统 `Settings.Global.ANIMATOR_DURATION_SCALE == 0f` / 无障碍移除动画开关；开启时气泡/菜单直接终态呈现、流式光标常亮不闪不呼吸、运行灯柔光固定 `0.60f`、`AgentSymbol` 与 `CompactSymbol` 保持静止帧。
- [x] `LocalReducedTransparency` 全局降透明契约：开启时 `MochyWindowCanvas` 关闭三束径向光、工作区底板回退 `plateSolid`、浮层/悬浮岛/滑块统一回退 `raisedSolid`（激活岛回退 `islandActiveSolid`），彻底关闭 `RenderEffect` 模糊。
- [x] `TactileEngine.sendLanding()`（`shared/feedback/TactileEngine.kt`）：轻快清脆单拍（`PRIMITIVE_CLICK` `scale = 0.75f` / `EFFECT_CLICK`），用于发送消息、队列立即发送、编辑分叉发送、提交提问卡、继续运行。
- [x] `TactileEngine.thinkingDetent()`：紧致棘轮刻度感（`PRIMITIVE_TICK` `scale = 0.60f` / `EFFECT_TICK`），用于拖动思考档位滑块越过档位点与切换 `Auto`。
- [x] `TactileEngine.modeToggle()`：模式切换拍点（`PRIMITIVE_CLICK` `scale = 0.60f`），用于 Chat/Agent 模式切换、新建对话、停止生成、重试、切换锁定环境、取消后台任务/Monitor。
- [x] `TactileEngine.swipeThresholdSnap()`：吸附确认拍点（`PRIMITIVE_QUICK_RISE` `scale = 0.65f`），用于侧栏会话行左滑越过 `1/3` 展开阈值与点击滑动动作按钮。
- [x] `TactileEngine.branchSwitchTick()`：极轻选择微嗒（`EFFECT_TICK`），用于切换底栏 Tab、切分支分页 `< 1/2 >`、复制成功、回底点击、切换模型/预设/主题色/服务器、会话面板磁贴下钻。
- [x] `TactileEngine.contextMenuLift()`：按压浮起反馈（`PRIMITIVE_CLICK` `scale = 0.50f`），在手指按住气泡满 `LONG_PRESS_MS = 400ms` 触发 `4%` 下沉并弹出 `MessageMenu` 的同一帧触发。
- [x] `TactileEngine.questionNudge()`：双脉冲轻推（`PRIMITIVE_TICK 0.60f` + `115ms` 间隔 + `PRIMITIVE_CLICK 0.85f`），用于前台收到 `AskUserQuestion` 或电脑挂载 `GateApprovalCard` 待审批。
- [x] `TactileEngine.runEnded(succeeded: Boolean)`：观看中运行自然完成（`PRIMITIVE_QUICK_RISE` + `PRIMITIVE_TICK`）或报错/登录探测阻断（`EFFECT_HEAVY_CLICK` / 双低频脉冲）；手动点停止不触发。
- [x] `TactileEngine` 零噪音守卫与开关持久化：单测断言 `AGUIStreamReducer` 逐 token 流式更新路径零触感调用；偏好键 `mochy.feedback.haptics.enabled` 默认 `true`。
- [x] `AmbientSoundEngine.playSendPop()`（`shared/feedback/AmbientSoundEngine.kt` & `PcmWaveSynthesizer.kt`）：内存生成 `42ms` 16-bit PCM（`480Hz → 760Hz` 扫频，`4ms` 线性起音，`exp(-t * 68)` 衰减，叠加 `15%` 二次谐波，音量 `0.22f`）。
- [x] `AmbientSoundEngine.playCompletionChime()`：内存生成 `220ms` 温暖纯五度双音（`880Hz` + 延迟 `55ms` 的 `1318.5Hz`，`6ms` 起音，指数衰减，音量 `0.26f`），仅在当前观看的运行自然成功结束时播放。
- [x] `AmbientSoundEngine` 音频属性与静音合规：固定 `USAGE_ASSISTANCE_SONIFICATION` + `CONTENT_TYPE_SONIFICATION`，零 `requestAudioFocus` 调用，非 `RINGER_MODE_NORMAL` 时自动跳过播放，偏好键 `mochy.feedback.sound.enabled` 默认 `true`。

### 3.4 全部 18 枚 AI 厂商与渠道品牌 SVG + 19 条 `ModelIconResolver` 规则 + `ModelAvatar`（41 项）

- [x] `ModelVendor.Mochy`（`logo_mochy.svg`）：`tile="0.78 0.78 98.43 98.43"` | `avatar="-2.20 -2.20 104.40 104.40"` | 浅底 `oklch(0.1785 0.0041 285.98)` → 深底 `--brand-paper (oklch(0.31 0 0))` | 前景白 `oklch(1 0 0)`。
- [x] `ModelVendor.Gpt`（`logo_GPT.svg`）：`tile="-0.65 -0.65 49.31 49.31"` | `avatar="-2.11 -2.11 52.22 52.22"` | 底 `--brand-paper` | 前景 `--brand-mono-fg`（浅 `0.196 0.002 286.2` → 深 `0.968 0.0027 286.4`）。
- [x] `ModelVendor.Claude`（`logo_claude2.svg`）：`tile="-0.68 -0.68 49.37 49.37"` | `avatar="-2.14 -2.14 52.29 52.29"` | 底 `--brand-paper` | 前景浅 `oklch(0.6724 0.1308 38.76)` → 深 `oklch(0.73 0.126 38.76)`。
- [x] `ModelVendor.Gemini`（`logo_gemini.svg`）：`tile="1.37 1.37 45.26 45.26"` | `avatar="0.27 0.27 47.46 47.46"` | 底 `--brand-paper` | 四色原彩渐变（`#3186FF / #08B962 / #F94543 / #FABC12`）。
- [x] `ModelVendor.Meta`（`logo_meta.svg` + 深色提亮变体）：`tile="-31.63 -79.91 350.82 350.82"` | `avatar="-42.05 -90.33 371.67 371.67"` | 底 `--brand-paper` | 浅 `#0064E1/#0073EE/#0082FB` → 深 `#469DFF/#62B1FF/#82C4FF`。
- [x] `ModelVendor.Grok`（`logo_grok.svg`）：`tile="0.21 0.24 47.57 47.57"` | `avatar="-5.00 -4.97 57.99 57.99"` | 底 `--brand-paper` | 前景 `--brand-mono-fg`。
- [x] `ModelVendor.DeepSeek`（`logo_deepseek.svg`）：`tile="-1.34 -1.64 50.68 50.68"` | `avatar="-4.47 -4.77 56.93 56.93"` | 底 `--brand-paper` | 前景浅 `oklch(0.5915 0.2202 269.6)` → 深 `oklch(0.72 0.143 269.6)`。
- [x] `ModelVendor.Doubao`（`logo_doubao.svg` + 深色提亮变体）：`tile="0.44 0.21 47.58 47.58"` | `avatar="-0.98 -1.21 50.42 50.42"` | 底 `--brand-paper` | 浅 `#1E37FC`（配 `#37E1BE/#A569FF`）→ 深主蓝提亮 `#6482FF`。
- [x] `ModelVendor.Kimi`（`logo_kimi.svg`）：`tile="-0.44 -3.83 27.68 27.68"` | `avatar="-3.32 -6.71 33.43 33.43"` | 浅底纯黑 `oklch(0 0 0)` → 深底 `--brand-paper` | 前景固定白。
- [x] `ModelVendor.Xiaomi`（`logo_xiaomi.svg`）：`tile="2.01 2.05 11.91 11.91"` | `avatar="1.37 1.41 13.18 13.18"` | 明暗同底固定橙 `oklch(0.6996 0.202 44.44)` | 前景固定白。
- [x] `ModelVendor.MiniMax`（`logo_minimax.svg` + 深色提亮变体）：`tile="2.04 2.04 43.92 43.92"` | `avatar="0.74 0.74 46.53 46.53"` | 底 `--brand-paper` | 浅 `#E2167E → #FE603C` → 深 `#FA6EA8 → #FF946E`。
- [x] `ModelVendor.Qwen`（`logo_qwen.svg`）：`tile="-3.72 -3.52 31.05 31.05"` | `avatar="-4.64 -4.44 32.88 32.88"` | 底 `--brand-paper` | 前景浅 `oklch(0.4794 0.2946 264.64)` → 深 `oklch(0.72 0.142 264.64)`。
- [x] `ModelVendor.Zhipu`（`logo_zhipuai.svg`）：`tile="-2.59 -2.49 52.98 52.98"` | `avatar="-4.15 -4.05 56.10 56.10"` | 底 `--brand-paper` | 前景浅 `oklch(0.5518 0.2465 267.93)` → 深 `oklch(0.72 0.143 267.93)`。
- [x] `ModelVendor.OpenRouter`（`logo_channel_openrouter.svg`）：`tile="-125.06 -272.26 1274.13 1274.13"` | `avatar="-201.37 -348.57 1426.74 1426.74"` | 浅底 `oklch(0.128 0.0125 218.21)` → 深底 `--brand-paper` | 前景固定青绿 `oklch(0.9281 0.2299 123.98)`。
- [x] `ModelVendor.AiHubMix`（`logo_channel_aihubmix.svg`）：`tile="2.99 3.30 26.78 26.78"` | `avatar="2.20 2.51 28.36 28.36"` | 明暗同底固定蓝 `oklch(0.5775 0.2255 259.16)` | 前景固定白。
- [x] `ModelVendor.Bailian`（`logo_channel_bailian.svg` + 深色提亮变体）：`tile="-4.55 -4.22 32.44 32.44"` | `avatar="-5.24 -4.91 33.82 33.82"` | 底 `--brand-paper` | 浅 `#1C54E3/#7347FF/#0423DA` → 深 `#648EFF/#9E7FFF/#547CFF`。
- [x] `ModelVendor.SiliconFlow`（`logo_channel_siliconflow.svg`）：`tile="-5.07 -18.90 63.14 63.14"` | `avatar="-6.90 -20.73 66.80 66.80"` | 底 `--brand-paper` | 前景浅 `oklch(0.5194 0.2684 288.18)` → 深 `oklch(0.72 0.153 288.18)`。
- [x] `ModelVendor.Xai`（`logo_channel_xai.svg`）：`tile="-2.28 -2.28 28.56 28.56"` | `avatar="-5.33 -5.33 34.65 34.65"` | 底 `--brand-paper` | 前景 `--brand-mono-fg`。
- [x] `BrandMark.kt` 双视口与底纸边线规则：`isTile = true`（渠道方砖 `24/6`、`32/8`、`48/12.dp`）使用 `tile` 视口并在浅色白纸底上绘制 `0.5.dp tokens.line` 内描边（深色与自带彩底品牌不画边）；`isTile = false`（圆形模型头像）使用 `avatar` 视口且永不画边。
- [x] `ModelIconResolver` Case 01（`Gpt`）：词边界匹配 `gpt / openai / chatgpt / davinci / o\d+`（命中 `gpt-4o`、`o3-pro`、`o4-mini`、`emotion-o1`、`gpt-oss:120b`）。
- [x] `ModelIconResolver` Case 02（`Claude`）：匹配 `claude / anthropic / opus / sonnet / haiku`（命中 `us.anthropic.claude-sonnet-4-5-v1:0`）。
- [x] `ModelIconResolver` Case 03（`Gemini`）：匹配 `gemini / bard / palm`（负向断言：`gemma3:27b`、`google/gemma-3`、`google/imagen-4` 必须返回 `null`）。
- [x] `ModelIconResolver` Case 04（`Meta`）：匹配 `llama / meta / facebook / codellama / muse`（负向断言：`ollama`、`musepose` 返回 `null`）。
- [x] `ModelIconResolver` Case 05（`Grok`）：匹配 `grok / xai`（`x.ai/grok-beta` 命中，单独 `x.ai` 模型名返回 `null`）。
- [x] `ModelIconResolver` Case 06（`DeepSeek`）：整词匹配 `deepseek`（`deep-seek-v3` 不命中）。
- [x] `ModelIconResolver` Case 07（`Doubao`）：匹配 `doubao / bytedance / skylark` 及中文子串 `豆包 / 字节 / 云雀`。
- [x] `ModelIconResolver` Case 08（`Kimi`）：匹配 `kimi / moonshot / mooncake` 及中文子串 `月之暗面`。
- [x] `ModelIconResolver` Case 09（`Xiaomi`）：匹配 `mimo / xiaomi` 及中文子串 `小米`。
- [x] `ModelIconResolver` Case 10（`MiniMax`）：整词匹配 `minimax / abab`（`mini-max-m1` 不命中）。
- [x] `ModelIconResolver` Case 11（`Qwen`）：匹配 `qwen / alibaba / tongyi` 及中文子串 `千问 / 通义 / 阿里`。
- [x] `ModelIconResolver` Case 12（`Zhipu`）：匹配 `zhipu / glm / chatglm / cogview / codegeex` 及中文子串 `智谱`。
- [x] `ChannelIconResolver` Case 13（`Mochy` 官方渠道预设）映射。
- [x] `ChannelIconResolver` Case 14（`openrouter` 渠道预设）映射。
- [x] `ChannelIconResolver` Case 15（`aihubmix` 渠道预设）映射。
- [x] `ChannelIconResolver` Case 16（`siliconflow` / `siliconflow-cn` 渠道预设）映射。
- [x] `ChannelIconResolver` Case 17（`alibaba-cn` 百炼渠道预设 → `Bailian`，独立于模型 `Qwen`）映射。
- [x] `ChannelIconResolver` Case 18（`xai` 渠道预设 → `Xai`，独立于模型 `Grok`）映射。
- [x] `ModelIconResolver` Case 19（`null` 确定性 OKLCH 首字母兜底头像）：未知模型提取最后 `/` 段首个字母或数字大写，绘制在 `--brand-paper` / `muted` 底上（字号 `diameter * 0.50f` Bold，`tokens.ink2`，方砖浅色保留 `0.5.dp line`）。
- [x] `designsystem/brands/ModelAvatar.kt` 五档尺寸与 2×2 风车群聊几何：支持 `List(32.dp)`、`Title(28.dp)`、`Compact(24.dp)`、`Message(20.dp)`、`Hero(48.dp)`；多应答者采用 2×2 风车拼格（单格直径 `box * 5/8`，外盒圆角 `cell / 2` 即 `10 / 8.75 / 7.5 / 6.25.dp`，向心偏移 `box * 3/16`，顺时针叠放序 `1, 2, 4, 3`；`Compact` 格内仅画模型图标不画右下 Agent 角标）。
- [x] `ModelAvatar.kt` `0.85s` 锥形蓝光运行外圈：`withInfiniteAnimationFrameMillis` 驱动 `0.85s` 匀速旋转 `Brush.sweepGradient`（`lampRun` 多段渐隐 + `lampRunGlow` `3.dp` 柔光，环宽 `2.0.dp` / 紧凑 `1.5.dp`，内头像按 `26/32` 或 `19/24` 同心微缩）。
- [x] `MochyRunningSpinnerArc`（关闭运行光圈回退弧）：`12×12.dp`、`1.6.dp` 描边、`0.9s` 旋转圆弧，深色使用 `tokens.lampRun`，浅色自动切换 `tokens.runInk` 以确保在浅色行底上对比度 `>= 3:1`。

### 3.5 定制 Compose `Canvas` 矢量符号与全部 114 枚 `HugeiconsCatalog` 图标（21 项）

- [x] `designsystem/symbols/AgentSymbol.kt` 24×24 手绘药丸机器人精确路径（严禁换成通用机器人图标）：完整移植 `outline`（圆角头部轮廓，`pathLength = 1`）、`lids` 双药丸眼（`x = 8.1 / 13.7, y = 8.75, w = 2.2, h = 5.5, rx = 1.1`）、`joy` (`^^`)、`sad` (`v v`)、`wince` (`><`)、`question`（右上开口问号，旋转轴 `(20.49, 6.56)`）、`wrench`（扳手，螺母旋转轴 `(20.6, 15.4)`）、`dots` 三圆点、`check`、`cross`（`tokens.danger`）及 `size <= 12.dp` 线宽补偿。
- [x] `AgentSymbolMotion.kt` & `AgentSymbolKeyframes.kt` 五态循环与三段式切换编排：
  - `rest`（静止扳手+药丸眼）；
  - `working`（`11200ms` 周期：2 组快拧 `fastPair` + 4 次带粘滑阻尼棘轮慢拉 `slowStroke` + 慢拉期间 `0.8f` 眯眼 + 5 次眨眼 `70ms 闭 / 30ms 停 / 90ms 开` + 5 次眼先动头后跟 `HEAD_FOLLOW = 0.4f` 凝视）；
  - `waiting`（轮廓裁切至 `ASK_OPENING = 0.798f` 露出右上开口问号，`4800ms` 周期：三点依次轻跳 + 歪头 `3°` 仰视问号弹摆）；
  - `done`（`7600ms` 周期：`^^` 笑眼轻晃与双轻跳）；
  - `failed`（`7200ms` 周期：`v v` 垂眼叹气慢眨；从 `working/waiting` 亲眼进入失败时先播 `760ms` `><` `wince` 摇头一拍再眨眼落入 `v v`）；
  - 状态切换顺序：`260ms` `MOTION_SETTLE_MS` 缓回 → `140ms` 旧槽位图形逆拧 `-30° scale(0.4f)` 缩入螺母 → `220ms` 新图形弹出/描边绘入，所有换眼一律藏在一次眨眼内完成，`paused` 或页面不可见时零帧耗挂起。
- [x] `designsystem/symbols/CompactSymbol.kt` & `CompactSymbolMotion.kt`：移植 24×24 上下文压缩符号（左右圆括号框 + `top/middle/bottom` 三横线，末行初始 `dashoffset = 0.3f` 截短至 `70%` + 底部上推箭头 `arrow`）及 `2600ms` Fritsch-Carlson 单调三次样条速度连续施压循环（间距按 `visibleAt(gap) = ((gap - 1.2) / 0.9).coerceIn(0, 1)` 渐隐防笔画粘连，`1440ms` 合并换轨，`1940ms` 滚落复位；结束时按 `fade` 缓回静止态）。
- [x] `designsystem/symbols/ThinkingSparks.kt` & `MochyThinkingBulbIcon`：`Normal`（充电灯泡）、`Auto`（灯泡右下负空间手绘 `A`：`M17.75 22L20 16.5L22.25 22M18.5682 20H21.4318`，`1.5.dp` 圆角描边）、`Off`（斜杠灭灯）三态图标 + 24 颗径向柔光火花粒子尾迹 `Canvas`。
- [x] `designsystem/symbols/MochyEmptyWatermark.kt`：空屏右下角 `-12°` 旋转 `AgentSymbol` 装饰水印，描边按 `0.65f` 精细缩放，高对比度模式下自动隐藏。
- [x] `designsystem/icons/MochyCustomIcons.kt` 唯二非 Hugeicons 既有例外与定制动效图标：
  - `MochySendIcon`：Phosphor `paper-plane-tilt` Regular（全仓唯一 Phosphor 图形）；
  - `MochyConversationIcon`：MingCute `chat-1-line` 本地 24×24 坐标与 `1.5.dp` 描边/实心双态；
  - `MochyPinIcon`：扶正 `-45°` 直立大头针 + 以针尖 `(50%, 94%)` 为原点的 `360ms` `pin-insert` 落钉形变动画；
  - `MochyCheckSquareIcon`（右上缺口圆角复选框）与 `MochyAnimatedCheckIcon`（`320ms` 描边绘出 + `pop` 回弹勾选）。
- [x] `designsystem/icons/DeviceOsTag.kt`：Apple（Simple Icons CC0）、Windows（四方格）、Linux（企鹅剪影 + 双脚椭圆）三枚 `13.dp` `currentColor` 填充剪影，配 `fill1` `4.dp` 圆角 `.ms-chip` 标签。
- [x] `designsystem/icons/HugeiconsCatalog.kt`（及路径分片 `HugeiconsPathsA.kt`、`HugeiconsPathsB.kt`、`HugeiconsPathsC.kt`）：统一提供 `@Composable fun MochyHugeicon(name: MochyIconName, size: Dp = 18.dp, tint: Color = LocalContentColor.current, filled: Boolean = false, strokeWidth: Float = 1.5f)`，100% 覆盖 `web/src/shared/icons/index.ts` 全部 **114 枚** `MochyIconName` 枚举项（逐组核销如下）：
- [x] 图标组 01 — 主导航双态图标（4 枚，均支持 `filled = false/true`）：`MessageSquare`、`Cloud`、`Server`、`Settings`。
- [x] 图标组 02 — 方向与箭头（10 枚）：`ArrowDownToLine`、`ArrowLeft`、`ArrowRight`、`ArrowUp`、`ArrowUpRight`、`ChevronDown`、`ChevronLeft`、`ChevronRight`、`ChevronUp`、`Spline`。
- [x] 图标组 03 — 会话侧栏与列表操作（10 枚）：`Plus`、`Search`、`X`、`XCircle`、`Pin`、`PinOff`、`SquareUnread`、`Pencil`、`PencilLine`、`Trash2`。
- [x] 图标组 04 — 布局、面板与窗口控制（9 枚）：`PanelLeft`、`PanelRight`、`PanelBottom`、`Menu`、`MoreVertical`、`LayoutList`、`ListEnd`、`ListChecks`、`GripVertical`。
- [x] 图标组 05 — 对话气泡、菜单、回底与分享（10 枚）：`Send`、`Play`、`Square`、`Copy`、`Check`、`CheckSquare`、`Quote`、`TextSelect`、`TextWrap`、`Share2`。
- [x] 图标组 06 — 会话树、分支与地图控制（7 枚）：`MapPinned`、`GitBranch`、`GitCommitHorizontal`、`GitFork`、`Minus`、`Scan`、`Workflow`。
- [x] 图标组 07 — 思考、计划 HUD 与时间运行态（10 枚）：`Lightbulb`、`LightbulbAuto`、`LightbulbOff`、`Activity`、`Loader2`、`RefreshCw`、`RotateCcw`、`RotateCw`、`Timer`、`Footprints`。
- [x] 图标组 08 — 提问、权限门禁与安全警示（8 枚）：`MessageQuestion`、`AlertCircle`、`Info`、`Lock`、`ShieldCheck`、`ShieldQuestion`、`ShieldX`、`WifiOff`。
- [x] 图标组 09 — 文件空间与文档树（14 枚）：`File`、`FilePlus2`、`FileQuestion`、`FileText`、`Folder`、`FolderOpen`、`FolderPlus`、`FolderSearch`、`FolderTree`、`FolderUp`、`CloudDownload`、`CloudUpload`、`Download`、`Upload`。
- [x] 图标组 10 — 媒体、画图与视觉外观（8 枚）：`Image`、`ImagePlus`、`Camera`、`Sun`、`Moon`、`Palette`、`SlidersHorizontal`、`Sparkles` / `Zap`（对应 `Zap`、`Eye`、`EyeOff`：本组核对 `Image`、`ImagePlus`、`Camera`、`Sun`、`Moon`、`Palette`、`SlidersHorizontal`、`Zap` 共 8 枚）。
- [x] 图标组 11 — 环境、电脑、终端与代码（9 枚）：`Laptop`、`Monitor`、`Terminal`、`TerminalSquare`、`SquareTerminal`、`Code2`、`Keyboard`、`Boxes`、`Database`。
- [x] 图标组 12 — 账户、Agent、检索与用量设置（15 枚，凑齐全部 114 枚）：`User`、`LogOut`、`Bookmark`、`BookOpenText`、`Layers`、`Globe`、`Globe2`、`Link`、`Unlink`、`BarChart3`、`Settings2`、`Coffee`、`Home`、`Eye`、`EyeOff`。（`4+10+10+9+10+7+10+8+14+8+9+15 = 114` 枚精确对齐！）
- [x] `HugeiconsCatalogTest.kt` 自动化完备性单测：遍历 `MochyIconName.entries` 断言总数 `== 114`，且每一枚在 `filled = false`（及 4 枚主导航 `filled = true`）下解析出的矢量路径非空、包围盒处于合理 `24×24` 视口范围内。

### 3.6 全工程业务模块与目标 `.kt` 文件落地核查清单（43 项）

#### L0 Domain、L1 Transport 与 L2 Stores 基础底座（9 项）

- [x] `domain/auth/{PKCE,ServerModels}.kt`：RFC 7636 S256 挑战码生成、服务器档案与能力模型。
- [x] `domain/chat/{ChatModels,BranchModels,AGUIEvent,AGUIStreamReducer,InboxModels}.kt`：AG-UI 1.0 `?profile=3&remnant=1` 流式事件折叠器与收件箱排队模型。
- [x] `domain/chat/{ConversationTreeModels,ConversationMapLayoutEngine,ConversationLabelRules,MochyToolNameCatalog}.kt`：2D 地图纯函数布局引擎、5 分钟时间/署名连续性规则与 26+ 工具友好中文目录。
- [x] `domain/session/{AgentModels,ModelCatalogModels,ChannelModels,MonitorModels,MonitorSchedule,UsageModels,PreferenceModels}.kt`：预设、模型渠道、Monitor 节拍推演、路径用量与跨端兼容偏好模型。
- [x] `domain/workspace/{CloudSpaceModels,CloudSpacePathRules,EnvironmentModels,TerminalModels,PushModels}.kt`：云空间路径规则、沙箱/配对电脑、终端帧与推送状态模型。
- [x] `transport/http/{HTTPClient,SSEClient,MediaDataClient,ApiError}.kt` 与 `transport/local/{LocalPreferencesPersistence,LastConversationCache,DraftPersistence}.kt`。
- [x] `transport/auth/{AuthSessionClient,CustomTabsAuthLauncher,CredentialStore,KeystoreCredentialStore,InMemoryCredentialStore,ServerRegistryPersistence}.kt`（附 `CredentialStoreContractTest` 双实现契约测试）。
- [x] `transport/api/{CapabilitiesClient,ActivityStreamClient,ChatBranchClient,ConversationTreeClient,AgentCatalogClient,SessionResourcesClient,CloudSpaceClient,EnvironmentsClient,TerminalSessionClient,SettingsAdminClient,PushClient}.kt`。
- [x] `stores/{AppSessionStore,CapabilitiesStore,PreferencesStore,ConversationListStore,DraftStore,ChatSessionStore,ConversationMapStore,SessionPanelStore,AgentCatalogStore,CloudSpaceStore,EnvironmentsStore,TerminalSessionStore,SettingsStore,PushRegistrationStore}.kt`（零 Store 间引用，`(serverId, userSub)` 切换原子取消重建）。

#### 首次连接、四标签导航坞与「消息」侧栏（7 项，对应分册 01）

- [x] `features/onboarding/{OnboardingScreen,OnboardingLayoutHelpers}.kt`：窗光首屏、`-12°` 水印、Hero 品牌区与折痕自适应布局辅助（添加服务器抽屉经 `shared/serverconnect/` 复用）。
- [x] `shared/serverconnect/{ServerConnectCard,SavedServersSection}.kt`：官方可选快捷入口、`/api/capabilities` 探测、`identity == "local"` 友好阻断、`AuthTabIntent` PKCE 登录与已存服务器切换列表。
- [x] `app/{MochyApplication,AppContainer,AppNavigationState,MainActivity,MochyRootShell,AuthCallbackActivity}.kt`：应用组合根、`(serverId, userSub)` 作用域管理与每 Tab 独立路由记忆。
- [x] `shared/navigation/{AppDockTab,FloatingGlassDock,MochyPageHeader,PredictiveBackModifiers,ImeInsetsModifiers}.kt`：能力门控 4 标签悬浮磨砂底栏坞、`52.dp` 页头、6 级 `PredictiveBackHandler` 与跟手收键盘修饰符。
- [x] `features/sidebar/{SidebarScreen,SidebarTopBar,SidebarSearchBar}.kt`：单服隐藏服务器药丸、`1s` 延迟 `收取中` / 立即 `未连接`、`44×44.dp` `+` 圆钮、下拉刷新与 `200ms` 防抖搜索。
- [x] `features/sidebar/{PinnedConversationsPlate,ConversationRow,ConversationRowParts}.kt`：置顶 `fill1` 同心底板、日期标尺、有字草稿行、`56/44/32.dp` 三密度行、运行光圈/旋转弧与 `"N枝"` 分支折叠。
- [x] `features/sidebar/{SwipeConversationRow,ConversationContextMenu,SidebarListParts}.kt`：`99ms` 速度投射左滑操作条、长按玻璃菜单、重命名弹窗与游标无限分页。

#### 聊天悬浮顶栏、会话面板、会话地图与长图分享（7 项，对应分册 02）

- [x] `features/chat/header/{ChatHeaderIslands,HeaderActionIslands,SubagentParentLink,SessionCapsule,ChatHeaderNotice}.kt`：`44.dp` 左右悬浮磨砂岛、尾部渐隐标题、父会话跳转、`SessionCapsule` 四态与 `ChatHeaderNotice` 三级优先级通知胶囊。
- [x] `features/chat/panel/{SessionPanelSheet,SessionPanelChrome,SessionPanelTilesContent,SessionPanelModels}.kt`：`tiles` 控制中心浮层与 `drawer` 全屏抽屉双形态及五态磁贴。
- [x] `features/chat/panel/{SessionEnvironmentSection,SessionCapabilitiesSection,SessionPanelSections,SessionPanelTaskFileSections,SessionPanelMonitorSection,UsageDetailsSection,SaveAgentDialog}.kt`：环境挂载/锁定、能力与画图模型下钻、Skills、后台任务/子 Agent 停止、会话文件、Monitor `30s` 推演、用量压缩与 `SaveAgentDialog`。
- [x] `features/chat/share/{ChatShareSelectionBar,ChatShareExportSheet,ChatShareImageLayout,ChatShareLongImageRenderer}.kt` + `features/chat/ChatScreenOverlays.kt` + `shared/media/MediaShareSaver.kt`：多选勾选预览、白天/夜间独立导出主题、`2048px` 条带分块长图渲染与剪贴板/相册/系统分享桥接。
- [x] `features/chat/map/{ConversationMapOverlay,ConversationMapCanvas,ConversationMapGeometry,ConversationMapNodeDrawing,ConversationMapDetailSheet}.kt`：挖空防透点阵、三态贝塞尔边、`244.dp` 总览工作卡、`180.dp` 详情节点与 3 层工具堆叠轮廓。
- [x] `features/chat/map/{ConversationMapNodeDrawing,ConversationMapCanvas,ConversationMinimap,ConversationMapCameraState}.kt`：流式书写指针、严格 `3000ms` 亲眼终态保留、缩略图、`0.6x–1.7x` 双指中心缩放、`0.998/ms` 惯性滑行与 `EntryView` 路径隔离。
- [x] `shared/workspace/WorkspaceOverlayEntry.kt`：Layer-3 LIFO 工作区覆盖栈（承载 `FilePreview` 与 `ToolSource` 逐层返回与停靠检查器；多标签全屏终端入栈列为后续规划）。

#### 对话正文流、26+ 友好工具卡、提问门禁与输入框（8 项，对应分册 03）

- [x] `features/chat/ChatScreen.kt` + `features/chat/transcript/{EmptyChatPoster,ChatTranscriptList,TranscriptScrollBehavior,BackToBottomButton}.kt`：`24.dp` 底部溶出滚动区、`48.dp` 黏底吸附、`45°` 回底水滴钮与防键盘弹跳空屏海报。
- [x] `features/chat/transcript/{MessageBubbleRow,MessageBubbleChrome,RunTroubleRow}.kt` + `shared/markdown/{MochyMarkdownText,MochyCodeBlockWell,UnifiedDiffHighlighter}.kt`：IM 左右气泡、独立横向滚动表格、`< 1/2 >` 分支切换与重试报错行。
- [x] `features/chat/transcript/{TodoChapterRow,TranscriptAuxRows,ThinkingBlock}.kt`：计划章节计时脚印 HUD、`CompactSymbol` 压缩分割线与思考火花折叠卡。
- [x] `features/chat/tools/{FriendlyToolCard,FriendlyToolDetails,ToolCallFileGroupCard,ToolCardPrimitives,ToolFileGroupHelpers}.kt` + `shared/workspace/ToolSourcePane.kt`：26+ 友好中文工具卡、连续文件编辑合并 `+/-` 翻牌计数 Diff 卡与 `ToolSourcePane`。
- [x] `features/chat/tools/{AskUserCard,GateApprovalCard}.kt`：单选/多选/自由输入待答提问卡（含在场心跳）与设备挂载权限审批倒计时卡。
- [x] `features/chat/media/{ChatImagesGroup,ChatImageTile,ChatImageGeometry}.kt` + `features/chat/transcript/MessageMenuOverlay.kt` + `shared/media/ImageLightboxOverlay.kt`：`240.dp/80%` 图片框、`>3` 张斜叠图摞展开动效、全屏捏合缩放灯箱及 `400ms` `scale(0.96f)` 长按玻璃消息菜单。
- [x] `features/chat/composer/{ComposerBar,ComposerAttachmentStrip,QueuedTurnsStrip,ComposerDockStatusRow}.kt` + `shared/media/AttachmentPickers.kt`：`.workspace-raised` 自增高输入框、相册/相机/SAF/云空间附件、收件箱排队条及**发送强制保留软键盘焦点**。
- [x] `features/chat/composer/{ComposerResponderMenu,ThinkingControlPopup,ImageParamsSheet,ComposerEnvironmentControl}.kt`：18 厂商标识应答者选择抽屉、思考档位火花滑块、生图参数与环境菜单。

#### 文件空间、环境与终端、9 大设置分区与 Android 16 Live Updates（12 项，对应分册 04）

- [x] `features/cloudspace/{CloudSpaceScreen,CloudSpaceBreadcrumbsBar,CloudSpaceEntryRow,CloudSpaceBatchBar,CloudSpaceUploadSheet}.kt`：能力门控满屏毛玻璃目录树、会话 `Uploads/` 双行 UUID 中间省略、SAF 批量上传、多选移动删除与 `@space` 引用入对话。
- [x] `shared/workspace/{FilePreviewPane,PdfPageViewer}.kt`：支持 Markdown、带行号代码、CSV/JSON、图片及 Android 原生 `PdfRenderer` 高清多页缩放预览。
- [x] `features/environments/{EnvironmentsScreen,EnvironmentDetailPane,EnvironmentFilesTab,EnvironmentPortsTab}.kt` + `shared/pairing/PairingSheet.kt`：云端沙箱与已配对电脑主从页、配对向导 `PairingSheet`、远程文件浏览与端口预览列表。
- [x] `features/environments/{EnvironmentDetailHeader,AnsiTerminalCanvas,AnsiTerminalRenderer,TerminalAccessoryBar}.kt` + `domain/workspace/{AnsiVtBuffer,AnsiVtGridScreen,AnsiVtSgrParser}.kt`：`EnvironmentTerminalTabBody` 原生 WebSocket `terminal.v1` VT100 真彩 `Canvas` 终端与 `ESC/TAB/CTRL/ALT/方向键/粘贴` 快捷按键条。
- [x] `features/settings/{SettingsScreen,SettingsDetailPane,AccountServersPage}.kt`：设置分区主列表、用户资料头像上传/退出登录与多服务器档案管理。
- [x] `features/settings/{AppearanceDisplayPage,GeneralFeaturesPage}.kt`：明暗主题、`clear/classic`、9 预设 + 自定义色、实时移动开关（显式省略两项桌面死开关）、触感/微音效与功能路由设置。
- [x] `features/settings/{ModelsSettingsPage,ModelEditorSheet}.kt`：模型目录启停、思考阶梯、上下文窗口与自动压缩配置。
- [x] `features/settings/{ChannelsBindingsPage,ChannelEditorSheet,BindingSheet}.kt`：提供商渠道 CRUD、连通性测试与模型多渠道优先级故障转移绑定。
- [x] `features/settings/{AgentSettingsPage,AgentEditorSheet}.kt`：Agent 预设列表、系统提示词、能力与稀疏参数覆盖编辑。
- [x] `features/settings/{WebSearchSettingsPage,DevicesSettingsPage,UsageStatsPage}.kt`：网页搜索后端配置、已配对电脑与推送移动设备吊销改名、以及按日/按模型 Token 用量统计图表。
- [x] `app/LiveRunNotificationCoordinator.kt`：Android 16 API 36 `Notification.ProgressStyle` 晋升实时进度通知（含 API 35 常驻进度通知回退）、深链点击直达 `branchId` 与前台同分支静默抑制。
- [x] `app/MochyPushMessagingService.kt` + `transport/api/PushClient.kt`：`PUT / DELETE /api/push/devices/{id}`（`platform = "android"`）设备推送令牌登记、生命周期同步与无推送环境优雅降级。

---

## §4 分册执行规范索引与验收门禁

本总纲将所有屏幕的像素尺寸、状态机转换、网络契约与手势物理拆分至 `docs/android-ui-spec/` 下的 4 本分册：

| 分册 | 文档路径 | 负责域与核心交付 | 关联原生特化台账 |
| --- | --- | --- | --- |
| **分册 01** | [01-navigation-and-sidebar.md](android-ui-spec/01-navigation-and-sidebar.md) | 首次连接与 `ServerConnectCard`（官方快捷入口、`/api/capabilities` 探测、`local` 阻断、`AuthTabIntent` PKCE + Keystore）、能力门控 4 标签悬浮玻璃底栏坞与宽屏 `48.dp` 竖向导航轨、每 Tab 路由记忆与折/展无损延续、冷启动同步恢复上次会话、Android 15/16 `PredictiveBackHandler` 编排、硬件快捷键与指针右键菜单、以及完整 Web 对齐「消息」侧栏。 | `ANDROID-NATIVE-R1-01`、`R1-04`、`R1-05`、`R2-01`、`R2-04`、`R2-06`、`R2-10`、`R2-11` |
| **分册 02** | [02-chat-header-panel-and-map.md](android-ui-spec/02-chat-header-panel-and-map.md) | 聊天顶部 `44.dp` 悬浮玻璃岛与 `SubagentParentLink`、`ChatHeaderNotice` 三级优先级状态机、`SessionCapsule` 四态、`SessionPanel` 双形态（`tiles` 磁贴浮层 & `drawer` 抽屉）全部 9 大子区与 `SaveAgentDialog`、多选 `ChatShareExport` 分块离屏长图渲染与原生分享/存图、2D `ConversationMap` 交互式分支树与缩略图、以及 Layer-3 工作区栈与宽屏停靠检查器契约。 | `ANDROID-NATIVE-R1-02`、`R1-04`、`R1-05`、`R2-01`、`R2-05`、`R2-07`、`R2-10`、`R2-11` |
| **分册 03** | [03-chat-transcript-and-composer.md](android-ui-spec/03-chat-transcript-and-composer.md) | IM 消息滚动区、`784.dp` 居中阅读列与 `24.dp` 底部溶出遮罩、黏底状态机与 `BackToBottomButton` 水滴钮、防键盘弹跳 `EmptyChatPoster`、左右气泡与分支切换器、计划 HUD `TodoChapterRow`、压缩分割线、思考火花块、26+ 友好工具卡与连续文件合并 Diff 卡、`AskUserCard` 与 `GateApprovalCard`、多图斜叠摞与 `ImageLightbox`、`400ms` 长按下沉 `MessageMenu`、以及 `.workspace-raised` `ComposerBar`（跟手收键盘 + 发送保活焦点 + 半开桌面姿态与 CJK 组合态快捷键保护）。 | `ANDROID-NATIVE-R1-03`、`R1-04`、`R2-01`、`R2-02`、`R2-05`、`R2-06`、`R2-10`、`R2-11` |
| **分册 04** | [04-files-environments-settings-and-live.md](android-ui-spec/04-files-environments-settings-and-live.md) | `文件空间`（三档主从目录树、面包屑、上传/多选批处理、`@space` 引用、含 `PdfRenderer` 与停靠检查器形态的 `FilePreviewPane`）、`环境`（云端沙箱与已配对电脑、`PairingSheet`、远程文件、WebSocket `terminal.v1` 原生 ANSI 终端 + 快捷按键条与半开桌面避让、端口预览）、`设置`（全部 9 大分区，显式省略两项桌面死开关）以及 Android 16 API 36 `Notification.ProgressStyle` Live Updates 与多窗口前台抑制。 | `ANDROID-NATIVE-R1-05`、`R2-03`、`R2-04`、`R2-05`、`R2-08`、`R2-09`、`R2-10`、`R2-11` |

### 跨分册交付与门禁规则

1. **零猜测实现**：实现者不得修改任何既定 dp/sp 尺寸、OKLCH 参数、弹簧周期或 API 路径；若发现后端返回缺字段，遵循文档写明的向后兼容降级分支处理。
2. **机械门禁全绿**：任何代码合入前必须同时通过 `bash android/scripts/guard/shape.sh`（零 `> 400` 行生产文件、零 `> 25` 文件目录）、`bash android/scripts/guard/ratchet.sh`（5 项棘轮全 `0`）、`./gradlew testDebugUnitTest lint assembleDebug`（含 `ArchitectureGuardTest` 与 `HugeiconsCatalogTest`）以及根目录 `bash scripts/guard/hygiene.sh`。
3. **资产清单同步核销**：每个特性切片完成并通过自动化测试后，在本文档 §3 与对应分册中将已落地的 `- [ ]` 更新为 `- [x]`。
