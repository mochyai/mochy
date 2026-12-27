# Mochy iOS 26+ 原生应用 UI 视觉与交互总规范（Master Spec）

本文档是 Mochy 原生 iOS 26+ 客户端（`ios/`）的**总纲索引、四层页面层级架构、iOS 原生特化决策台账与全量资产核查基线**。所有面向开发与审查的分册规范均继承本文档的治理原则与资产口径。

> **跨端总纲**：三端（iOS / Android / Web PWA）的共同品牌规范、最新色彩口径、原生第一性原理准则与平台差异台账以 [docs/mobile-design-system.md](mobile-design-system.md) 为最高共同契约；冲突时以该总纲的跨端规则与最新 `web/` 主线令牌为准。

> **实现基线**：以 `feat/ios-app-v1` 分支中已落地的 `ios/` 代码与 `web/` 线上基线逐文件核对为准。第 §3 节每一项资产均为独立可审计的 `- [x]` 核对项，反映当前已合入且验证通过的真实代码状态。

---

## 0. 最高产品治理原则（MANDATORY）

### 0.1 默认基线：`WEB-PIXEL-PARITY`（与线上 Web 像素级对齐）

除第 §2 节明确列示的白名单特化项外，iOS 客户端的**每一块表面、布局几何、OKLCH 色彩、字号/字重/行高阶梯、图标、无边框/切边规则、控件尺寸、中文文案、功能路径与交互状态**，必须与线上 Mochy Web（`web/`）保持像素级一致。

**强制禁用清单（违反即不可合并）：**
1. **禁止**使用系统默认的 SwiftUI `Form`、`.listStyle(.insetGrouped)`、`UITableView.Style.insetGrouped` 或任何 Apple 灰底分组卡片列表。所有设置与列表页必须复用扁平透明行 + 顶层 `MochyWindowCanvas` 窗光画布（对应 `web/src/components/settings/ui/settings.css` 的 `.ms-group` / `.ms-row`）。
2. **禁止**使用系统默认 `Toggle`（`UISwitch` `51×31pt` 过大且色板不可控）。独立开关必须使用 `MochySwitchView`（`36×20pt`，球 `16pt`，触控区扩至 `44×44pt`）；整行可点开关内的只读状态标记必须使用 `28×16pt`（球 `12pt`）紧凑尺寸（对应 `web/src/assets/styles/utilities/switch.css` 的 `.ui-switch` / `.ui-switch--sm`）。
3. **禁止**在中性文字（`ink` / `inkSoft` / `ink2` / `ink3`）上叠加任意透明度或 `.opacity(...)` 来调淡（`--watermark` 的 `6%` 装饰水印、禁用态与未选态除外）。
4. **禁止**用主题色（`tokens.accent`）大面积填充主按钮或导航选中行底色：主按钮必须走前景实底 `primaryButtonBg` / `primaryButtonFg`（`MochyButtonStyle(.primary)`）；列表选中行与导航当前项底色必须走中性 `fill2`（`--selected-surface`），主题色只留在图标与文字（`accentInk`）上。
5. **禁止**对静止消息气泡画可见描边（静止态边框透明，仅靠底色 + `mochyElevation(.bubble)` 与窗格拉开层级），以及对 `.workspace-raised` 输入层添加模糊滤镜（防止成为其上方浮层的 backdrop root）。
6. **禁止**未登记在第 §2 节台账里的任何“iOS 自由发挥”改版。

### 0.2 唯二允许的 iOS 原生特化类别

| 类别代码 | 名称 | 边界定义 |
| --- | --- | --- |
| `IOS-NATIVE-R1` | **iOS 26/27 HIG Liquid Glass 铬层与自适应工作区外壳** | 仅允许在底部导航坞、宽屏 Scheme A Liquid Glass 导航胶囊与多栏工作区主板壳、聊天页顶栏悬浮胶囊、回底悬浮水滴钮、以及悬浮弹出菜单/半屏抽屉的玻璃材质壳上采用 iOS 原生 `.glassEffect(...)` + `GlassEffectContainer` 与 `MochyWorkspacePlate`，**但必须 100% 保留 Web 的标签数量、能力门控、尺寸、语义色与交互状态**。 |
| `IOS-NATIVE-R2` | **Web 无法实现的硬件与 OS 原生能力** | 仅允许覆盖屏幕边缘交互式侧滑返回、克制的触感与环境微音效、灵动岛与锁屏实时活动、APNs 后台推送、原生 OAuth2 PKCE + Keychain + 多服务器切换、原生媒体/文档/PDF/分享桥接、键盘交互式下拉收起与发送保活、桌面专属开关省略、系统入站 Share Extension 与 iPhone 操作按钮 / App Intents 快捷指令、iOS 27.1 `UIHingeInteraction` / `UIViewReservedRegion` 折叠屏连续性、以及 iPadOS 窗口化 / 停靠检查器 / 外接键盘快捷键 / 指针悬停 / popover 安全分享面板。 |

---

## §1 总体页面层级架构

### 1.1 精确四层 Z 轴栈（4-Layer Z-Stack）

所有核心页面（聊天、会话列表、文件空间、环境、设置）严格共享同一套 4 层 Z 轴叠放模型，保证窗光透射、玻璃模糊采样与浮层层级在明暗模式下完全一致：

```mermaid
flowchart TB
    L3["Layer 3: Overlays / Sheets / Popovers / ConversationMap / Full-Screen Workspace Panes / ImageLightbox"]
    L2["Layer 2: Floating Liquid Glass Chrome & Docks (MainTabView / ChatHeaderIslands / ChatHeaderNotice / BackToBottomButton / ComposerBar)"]
    L1["Layer 1: Scroll Content (Transcript + Top Clearance + 24pt Bottom Dissolve Fade / EmptyChatPoster + -12deg Watermark)"]
    L0["Layer 0: Lit Window Canvas (MochyWindowCanvas: canvas + 3 Elliptical Radial Beams)"]
    L3 --> L2 --> L1 --> L0
```

| 层级 | 名称与职责 | Web 基线出处 | iOS 目标实现与精确几何约束 |
| --- | --- | --- | --- |
| **Layer 0** | **窗光画布（Lit Window Canvas）** | `web/src/assets/styles/base/base.css` (`body`) | `MochyWindowCanvas().ignoresSafeArea()`，唯一场景底光，所有页面共用同一片三束椭圆径向光：左上主光 `(22%, 12%)` 椭圆 `90%×105%` 淡至 `72%`；右上环境光 `(72%, 18%)` 椭圆 `76%×82%` 淡至 `72%`；右下暗部 `(108%, 108%)` 椭圆 `85%×110%` 淡至 `74%`。每束光渐隐到同 RGB 零透明色（`*Zero`），避免经黑色发灰。`accessibilityReduceTransparency == true` 时退回纯色 `tokens.canvas`。 |
| **Layer 1** | **滚动内容与空屏海报（Scroll Content）** | `web/src/components/chat/ChatCard.vue`、`EmptyGreeting.vue`、`EmptyWatermark.vue` | 1. **消息滚动区（`ChatTranscriptScrollView`）**：顶留白 `58pt`（对齐 Web `fullBleed` 下 `safe-area-top + 3.25rem(52pt)` 的净空，使首条消息不被 `44pt` 顶栏岛遮挡），底留白 `26pt`，横向内边距 `16pt`，消息行间距 `10pt`；底部叠加 `24pt` 线性溶出遮罩（`bottomScrollFadeMask`：`.black → .clear`，`height: 24`），令滚过输入框上沿的消息平滑溶出。<br>2. **列表页滚动区（消息/文件空间/环境/设置）**：底部保留底栏净空（对齐 Web `--mobile-nav-clearance: 5.5rem (88pt)`，贴底页脚 `--mobile-nav-footer-clearance: 4.5rem (72pt)`，在原生 `TabView` 下配合安全区让位，禁止末行被悬浮底栏遮挡）。<br>3. **空会话海报与水印（`EmptyChatPosterView`）**：位于滚动溶出遮罩之外（不被底部 `24pt` mask 裁切）；标题位于视口上三分之一（`max(headerClear + 36, height * 0.28)`），左对齐 `padding(.horizontal, 24)`；`-12°` 巨型水印（`MochyEmptyWatermarkView`）锚定右下角输入框玻璃后方；键盘弹出时海报与水印保持静止，仅底部 Dock 跟随键盘上移。 |
| **Layer 2** | **悬浮 Liquid Glass 铬层与基座（Floating Chrome & Docks）** | `SidebarNavBar.vue`、`ChatCard.vue`、`ChatHeaderNotice.vue`、`BackToBottomButton.vue`、`ChatInput.vue` | 1. **一级底部导航坞（`MainTabView`）**：iOS 26 原生 Liquid Glass `TabView`，进二级 `ChatView` 时 `.toolbar(.hidden, for: .tabBar)` 隐藏。<br>2. **聊天顶栏悬浮岛（`ChatHeaderIslandsView`）**：顶距安全区下沿 `8pt`，左右距屏边 `12pt`，置于 `GlassEffectContainer(spacing: 8)` 中。左侧为 `44pt` 高标题胶囊（返回钮 `44×44pt` + `28pt` 头像 + 尾部 `88%→100%` 渐隐标题；草稿态收为独立 `44×44pt` 圆形返回岛）；右侧为 `44pt` 高动作/状态岛（运行态为状态胶囊、静止态为会话面板/地图/新对话岛）。<br>3. **顶部语义提示胶囊（`ChatHeaderNotice`）**：紧贴顶栏岛下方 `8pt`，高度 `32pt` 级别，采用 `--notice-glass` + `--*-soft` 叠底 + `--notice-rim`（左上 `0%–48%` 定向高光）+ `--elev-notice`。<br>4. **回底悬浮水滴钮（`BackToBottomButtonView`）**：位于滚动区右下角（右距 `8pt`、底距输入框 `6pt`，热区 `44×48pt`），本体 `34×34pt` 旋转 `45°` 的 Liquid Glass 胶囊，有未读/完成/待回应时左下角（旋转前右下角）形变为 `4pt` 圆角水滴尖并抬升 `7pt`。<br>5. **底部悬浮输入框基座（`ComposerBarView`）**：通过 `.safeAreaInset(edge: .bottom, spacing: 0)` 承载 `InboxQueueStripView` + `DockStatusRowView`（`32pt` 高，含上下文脚注与运行状态）+ `.workspace-raised` 集成卡片（圆角 `16pt`，底色 `tokens.raised` `0.94` **无模糊**，`mochyElevation(.elev1)`，失焦走 `MochyRimStyle.raised` 135° 切边，聚焦变 `1pt tokens.mark` + `3pt tokens.fill1` 环）。 |
| **Layer 3** | **浮层、抽屉、会话地图与全屏工作区（Overlays & Workspace Stack）** | `MessageMenu.vue`、`BaseDialog.vue`、`ConversationMap.vue`、`useWorkspaceSlot.ts`、`ImageLightbox` | 1. **锚定浮层与半屏抽屉**：`MessageMenu`、`SessionPanel`、`ComposerResponderMenu`（`ResponderSheetView`）、`ThinkingControl`、`ImageParamsControl`、`BaseDialog` 确认弹窗；半屏抽屉采用 `--popover-glass`（浅 `0.74` / 深 `0.80`）或 iOS 26 原生 Liquid Glass sheet，遮罩层与面板同级（不嵌套 backdrop root）。<br>2. **全屏覆盖工作区栈（Mobile Workspace Stack）**：`FilePreviewPaneView`（代码/Markdown/PDF/图片）、`ToolSourcePaneView`（工具原始 JSON/输入输出）、`EnvironmentTerminalTabView`（多标签终端）按打开顺序组成 LIFO 栈，全屏让出安全区，关闭或侧滑返回时依次弹出栈顶。<br>3. **会话树地图（`ConversationMapView`）与图片灯箱（`ImageLightboxView`）**：全屏独立覆层，灯箱使用暗底媒体作用域（`media-theme-dark` + `--color-media-scrim: rgb(0 0 0 / 70%)`）。 |

### 1.2 导航模型与能力门控四标签架构

#### 1.2.1 能力门控四标签定义（对齐 `SidebarNavBar.vue` & `useSidebarCapabilities.ts`）

移动端一级导航必须严格镜像 Web 的 4 个目的地，且严格按后端 `GET /api/capabilities`（`DeploymentCapabilities`）动态显隐，**绝不闪现服务端未开启的标签**：

| 顺序 | 目的地中文名 | Web 路由 / `SidebarView` | 图标（未选 / 选中） | 能力门控条件（`DeploymentCapabilities`） | `ios/` 当前实现状态 |
| --- | --- | --- | --- | --- | --- |
| 1 | **消息** | `/chat` (`conversations`) | `MessageSquare`（MingCute `chat-1-line` 描边 / 填充） | **常驻**（始终显示） | 已落地 `AppDockTab.chat`，由 `DockTabIconCache` 渲染 `MochyConversationIcon` 模板图标 |
| 2 | **文件空间** | `/chat/files` (`cloud-space`) | `Cloud`（Hugeicons `CloudIcon` +4% 下移 `0.275` 描边 / 填充） | `capabilitiesStore.showCloudSpace` | 已落地 `AppDockTab.cloudSpace`（`FileSpaceRootView`），按 `CapabilitiesStore` 门控并渲染 `MochyHugeicon(.cloud)` |
| 3 | **环境** | `/chat/environments` (`containers`) | `Server`（Hugeicons `ServerStack01Icon` +4% 描边 / eoFill 填充） | `capabilitiesStore.showEnvironments` | 已落地 `AppDockTab.environments`（`EnvironmentsRootView`，含电脑、容器工作区、文件/终端/预览入口），按 `CapabilitiesStore` 门控并渲染 `MochyHugeicon(.server)` |
| 4 | **设置** | `/chat/settings` (`settings`) | `Settings`（Hugeicons `Settings01Icon` 描边 / eoFill 填充） | **常驻**（始终显示） | 已落地 `AppDockTab.settings`（`SettingsView`），渲染 `MochyHugeicon(.settings)` |

**门控降级规则：**
- 首次连接前未拿到 `DeploymentCapabilities` 缓存时，`文件空间` 与 `环境` 默认隐藏（避免首帧闪烁后消失）；拿到后按 `server.id` 持久化缓存。
- 若当前所在标签因切换服务器或服务端配置变更而不再满足门控条件，必须自动回落到 `消息`（`conversations`）。

### 1.3 三档统一自适应视口契约（Size Class + 容器宽高驱动）

现有应用当前即可运行在 iPhone Duo 上（无立即禁架限制）；**2027 年 4 月**起 App Store 最低提交基线为 **iOS/iPadOS 27 SDK**，且自 **2027 年 4 月**起使用 **iOS 27.1+ SDK** 构建的提交需提供 iPhone Duo 截图（Mochy 主动使用 **Xcode 27.1 / iOS 27.1 SDK** 构建以接入 `UIHingeInteraction` 与 `UIViewReservedRegion`，保留 `deploymentTarget: "26.0"` 与 `TARGETED_DEVICE_FAMILY: "1,2"`，并附 13 英寸 iPad 截图；方向配置为 iPhone 支持 3 方向 `portrait`/`landscapeLeft`/`landscapeRight`、iPad 支持全部 4 方向，不设 `UIRequiresFullScreen`，苹果在无 Home 键 iPhone / Duo 上忽略倒置竖屏）。所有布局切换**严格只由水平 Size Class 与当前容器宽高驱动，严禁出现 `userInterfaceIdiom == .pad` 或写死 `768pt` 的布局分支**：

| 档位 | 判定条件 | 典型设备 / 窗口态 | 外壳与列结构 |
| --- | --- | --- | --- |
| **Compact** | `!regular \|\| width < 560pt \|\| height < 480pt` | iPhone、iPhone Duo 外屏（`466×678pt` / `678×466pt`）、短屏横屏（`height < 480pt` 强留 Compact）、iPad Slide Over / 1/3 Split View | 底部 Liquid Glass 4 标签 `TabView` + 全屏 `NavigationStack` 推入与边缘侧滑返回；`shellEdge = 12pt`，近底滚动阈值 `400pt`。 |
| **Regular Medium** | `regular && 560pt <= width < 1024pt && height >= 480pt` | iPhone Duo 7.6" 展开内屏（`669×951pt` / `951×669pt`）、iPad mini（`744×1133pt`）、iPad 11" 竖屏、iPad 1/2 与 2/3 Split View | **Scheme A Regular Liquid Glass 导航胶囊**（移除桌面式左侧竖向导航轨；主列展开/覆层态顶部与详情顶栏 `y = 8pt` 齐平放置 `44pt` 分段胶囊 + `PanelLeft` 折叠钮并去重主列页面大标题；主列折叠或 `<700pt` 覆层收起时，详情顶栏左上内联呈现 `~84×44pt` 紧凑导航胶囊）+ **全部 4 个 Regular 目的地（消息 / 文件空间 / 环境 / 设置）均支持按标签页独立折叠的主列**（`width < 760pt` 为 `256pt`、`width < 1100pt` 为 `284pt`、`width >= 1100pt` 为 `308pt`；`width < 700pt` 时倾向以覆层方式展开主列，均可通过 `⌘⇧S` 与胶囊开关折叠或展开）+ 刻意采用显式 `RoundedRectangle(cornerRadius: 20, style: .continuous)` 与对称 `8pt` 外壳边距的 `MochyWorkspacePlate` 详情主板（经 `mochyRegularBottomSafeInset` 从容器底部安全区扣除该 `8pt` 外边距并在内部滚动内容与页脚预留剩余安全区，保持 `20pt`/`20dp` 跨端设计令牌一致并在 iPadOS 26/27 约 `28pt` 窗口圆角与缩放弧内实现 `28 - 8 = 20pt` 同心贴合）+ **统一阅读列测量顺序**：先扣除/施加外侧水平边距（outer horizontal gutters，含铰链避让留白），再将可用内容宽度上限钳位在 `784pt` 并居中（与 Android `784dp` 测量顺序完全一致），结构化设置详情表单（渠道、模型、Agent、功能/显示/网页搜索等详情页）在详情板内统一居中限宽 `672pt`（与 Android `672dp` 对齐）；`shellEdge = 8pt`，`shellSeam = 12pt`，近底滚动阈值 `220pt`。 |
| **Regular Expanded** | `regular && width >= 1024pt && height >= 480pt` | iPad 11" 横屏、iPad 13" 竖/横屏 | 继承 Regular Medium 结构，并在 **`tier == Expanded` 且避让铰链后的实测详情板宽度 `>= 760pt`** 时，**消息（`Messages`）、文件空间（`CloudSpace`）与环境（`Environments`）三个目的地均将 `FilePreview`（以及消息页的 `ToolSource`）以 `.inspector-sheet--inset` 二层同心抬起卡片停靠在同一块避让铰链后的 `20pt` 详情玻璃主板右侧**（卡片净宽 `360–440pt`，取详情板宽度 `42%` 夹紧，外槽位含 `+12pt` 水平留白，`12pt` 连续圆角 = `20 - 8`，边距 `top/trailing/bottom = 8pt, leading = 4pt`，表面 `tokens.inspectorSheet`，阴影 `elev0`，零竖向直分割线）；窗口收窄或主列展开导致避让铰链后的实测详情宽度 `< 760pt` 时无缝退回全屏/抽屉覆层。 |

折叠与窗口尺寸变化期间，通过 `AppNavigationRouter.syncLayoutMode(...)` 无损保留当前分支/草稿、设置分区与子路由、选中环境 ID 与主列折叠态。

#### 1.2.2 路由记忆、入栈返回与冷启动契约（对齐 `web/docs/behavior/navigation.md`）

1. **各主标签独立记忆上次位置**：切换主标签时，`消息` 保持当前会话或草稿，`文件空间` 保持上次目录与预览，`环境` 保持上次选中的设备/容器及子选项卡，`设置` 保持上次分区与下钻页；仅记录成功到达的页面，显式深链（如 `mochy://branch/<id>` 或通知点击）优先覆盖。
2. **对话页入栈与返回语义**：点击会话行或「新建对话」通过 `NavigationStack` 推入 `ChatView`（隐藏底栏与系统导航栏，由 `ChatHeaderIslandsView` 接管顶栏）。点击返回岛或边缘侧滑始终返回对话列表；推入/返回不重播列表错峰入场，边缘侧滑返回走 UIKit 原生交互式转场（对应 Web `instantBack`），避免双层转场重播。
3. **冷启动直接恢复上次会话 + 缓存先绘再对账**：
   - 本地存在 `lastOpenedBranchId` 时，冷启动直达该会话（列表垫在导航栈底），不等待网络请求。
   - 按 `server.id + user.sub` 隔离缓存最后打开分支的本地消息（超过 `1,000,000` 字符不写缓存）；首帧先绘制缓存历史，后台强制拉取最新历史并原地合并（无变化不重播入场动效），离线或失败时保留缓存画面。
   - **仅当读取条目自身分支返回 `404`**（`branchId == conversationId`）时从列表移除并回退到列表页；历史节点分支 `404` 不删条目；`403` 显示「无权访问该会话」。
4. **缓存优先鉴权初始化**：本地有上次 `UserInfo` 缓存时首帧直接放行进入主界面，后台校验 `/api/auth/userinfo`；**仅 HTTP `401` 判定掉登录**并切回登录态（保留 `accountOwner` 归属以便同号重登恢复草稿）；网络失败/超时标记 `isProvisional = true` 放行，不把离线误判为登出。

---

## §2 iOS 原生特化决策台账

本台账穷举整个 iOS 应用中**所有**被批准的原生特化项。未列入下表的任何 UI 组件或交互，一律执行 `WEB-PIXEL-PARITY`。

### 2.1 `IOS-NATIVE-R1`：iOS 26 HIG Liquid Glass 铬层特化

| ID | 目标组件 | Web 基线 | iOS 原生升级方案 | 立项理由 | 禁止偏离红线 |
| --- | --- | --- | --- | --- | --- |
| `IOS-NATIVE-R1-01` | **底部主导航坞**<br>`MainTabView` | `SidebarNavBar.vue` 移动端底部 `56px` 悬浮磨砂胶囊（`.workspace-popover`，`rounded-full`，`p-1`），承载能力门控后的 2–4 个标签（`消息`/`文件空间`/`环境`/`设置`）。 | 采用 iOS 26 原生 Liquid Glass `TabView` 悬浮底栏，`.tint(tokens.accentInk)`，自动享受系统光学折射、滚底收拢与安全区适配；标签严格保留 Web 的 4 项及能力门控逻辑。 | 遵循 iOS 26 HIG 顶层悬浮导航玻璃质感与原生手势反馈，避免自绘底部栏与 Home Indicator 抢占触控。 | **禁止**写死 3 个标签或将「环境」改名/降级为纯「设备」；**禁止**在 `capabilitiesStore.showCloudSpace == true` 时隐藏「文件空间」；**禁止**进入 `ChatView` 时残留底栏。 |
| `IOS-NATIVE-R1-02` | **聊天页顶部悬浮岛与提示胶囊**<br>`ChatHeaderIslandsView` | `ChatCard.vue` 顶部 `44px` 高 `.workspace-island` 独立悬浮玻璃块（顶距 `8px`、左右 `12px`，`--island` `0.42/0.48` + `blur(10px) saturate(1.7/1.55)` + 135° 切边）及下方 `ChatHeaderNotice`（`--notice-glass` + `--*-soft` + `--notice-rim`）。 | 将左右 `44pt` 独立模块包在 `GlassEffectContainer(spacing: 8)` 中，应用 `.glassEffect(.regular.interactive(), in: .capsule / .circle)` 并叠加 `.mochyCapsuleSpecularRim(style: .island)`；标题尾部保持 `88%→100%` 渐隐遮罩；离线/语义提示胶囊走 `tokens.noticeGlass` + `tokens.*Soft` + `.glassEffect(.regular, in: .capsule)` + `.mochyCapsuleSpecularRim(style: .notice)` + `.mochyElevation(.notice)`。 | 利用 iOS 26 Liquid Glass 实时镜面折射与邻近胶囊融合动效，使背后滚动气泡的色彩柔和透出。 | **禁止**退回系统 `UINavigationBar` 通栏底带；**禁止**改变 `44pt` 高度、`8pt` 顶距、`12pt` 边距与草稿态左侧收圆规则；**禁止**用省略号替代标题尾部渐隐 mask；`accessibilityReduceTransparency` 下必须退回实底 `raisedSolid`。 |
| `IOS-NATIVE-R1-03` | **回底悬浮水滴钮**<br>`BackToBottomButtonView` | `BackToBottomButton.vue`：`32×32px` 旋转 `45°` 玻璃圆钮，有未读/完成/待回应时 `border-radius: 50% 50% 4px 50%` 向上抬升 `7px`，`color-mix` 染蓝/绿/主题色，配 `ToolCallFlipCount` 翻牌计数。 | `34×34pt` `UnevenRoundedRectangle(17, 17, isPin ? 4 : 17, 17)` + `.glassEffect(.regular.interactive(), in: buttonShape)` + `0.5pt tokens.edge` + `.mochyElevation(.elev1)`，旋转 `45°`，热区 `44×48pt`，`waiting`（主题色）> `completed`（`okInk`/`okSoft`）> `count`（`runInk`/`runSoft`）> `idle`（`ink2`）四态优先级完全一致。 | 略增 `2pt`（`32→34pt`）配合 iOS 26 Liquid Glass 折射厚边，保持圆形与水滴尖形变清晰可读。 | **禁止**改为普通圆钮而丢失 `45°` 水滴形变与 `7pt` 抬升；**禁止**打乱 `waiting > completed > count > idle` 优先级；计数超过 99 必须显示 `99+`，数字必须等宽（`.monospacedDigit()`）；`completed` 勾选应保留描边绘出动效。 |
| `IOS-NATIVE-R1-04` | **悬浮弹出层与半屏抽屉玻璃壳**<br>`MessageMenu`、`SessionPanel`、`ComposerResponderMenu`、`ThinkingControl`、`ImageParamsControl`、侧栏 `+` 按钮 | Web 对应 `.workspace-popover`（`--popover-glass` `0.74/0.80` + `blur(20px) saturate(1.25/1.15)` + `--elev-2` + 135° 切边）及移动端底部 `BaseDialog` 悬浮抽屉。 | 1. 弹出菜单与工具参数浮层使用 iOS 26 原生 Liquid Glass `.popover` / `.glassEffect(.regular, in: .rect(cornerRadius: 12))` 或带 `.presentationDetents` 的半屏 sheet（底板覆 `MochyWindowCanvas` 或 Liquid Glass 材质）。<br>2. 侧栏顶栏新建对话 `+` 按钮采用 `38×38pt` 圆形 `.glassEffect(.regular.interactive(), in: .circle)`（热区 `44×44pt`，`tokens.accentInk`）。 | 让高频浮层与底部半屏抽屉符合 iOS 26 手势下拉阻力、弹簧惯性与玻璃采光。 | **禁止**在 sheet 内退回 Apple 默认白/灰不透明表单底；**禁止**将 `ComposerBarView` 本体（`.workspace-raised`）加上模糊滤镜；`ThinkingControl` 内部滑块必须保留独立天蓝→深蓝紫渐变色板与 24 颗火花粒子，不得换成系统 `UISlider`。 |
| `IOS-NATIVE-R1-05` | **Scheme A Liquid Glass 导航胶囊与多栏自适应工作区外壳**<br>Regular 档位根外壳 + `RegularGlassNavBarsView` + `MochyWorkspacePlate` | Web 桌面端左侧窄图标轨 + 可折叠会话/目录主列 + 右侧圆角工作区主板。 | 在 `Regular Medium` / `Regular Expanded` 档位（`regular && width >= 560pt && height >= 480pt`）下，采用 **Scheme A Regular Liquid Glass 导航胶囊**（移除桌面式左侧竖向导航轨；主列展开/覆层态顶部与详情顶栏 `y = 8pt` 齐平放置 `44pt` 分段胶囊 `消息`/`空间`/`环境`/`设置` + `PanelLeft` 折叠钮并去重主列页面大标题；主列折叠或 `<700pt` 覆层收起时，在详情顶栏左上内联呈现 `~84×44pt` 紧凑导航胶囊）替代底部 `TabView`，配合**全部 4 个 Regular 目的地均支持按标签页独立折叠的主列**（`256/284/308pt`，`<700pt` 倾向覆层，支持 `⌘⇧S` 与胶囊开关切换）、刻意采用显式 `RoundedRectangle(cornerRadius: 20, style: .continuous)` 与对称 `8pt` 外壳边距的 `MochyWorkspacePlate` 详情主板（经 `mochyRegularBottomSafeInset` 从容器底部安全区扣除该 `8pt` 外边距并在内部滚动内容/页脚预留剩余安全区，保持 `20pt`/`20dp` 跨端设计令牌一致并在 iPadOS 26/27 约 `28pt` 窗口圆角与缩放弧内实现 `28 - 8 = 20pt` 同心贴合）以及外侧水平留白之内居中限宽 `784pt` 的对话阅读列（结构化设置详情表单统一居中限宽 `672pt`）；`Compact` 档位（含 `height < 480pt` 短屏横屏）保持底部 Liquid Glass 4 标签 `TabView`。 | 在折叠内屏与 iPad 窗口上充分利用横向空间，同时保持 Apple Liquid Glass 原生质感、双端一致视觉层次与能力门控。 | **禁止**按 `userInterfaceIdiom == .pad` 或写死 `768pt` 切换；**禁止**在短屏横屏（`height < 480pt`）误开多栏外壳；**禁止**在未授权能力时显示 `文件空间`/`环境` 图标；**禁止**在 Compact 档位渲染 Regular 导航胶囊。 |

### 2.2 `IOS-NATIVE-R2`：Web 无法实现的硬件与 OS 原生能力特化

| ID | 目标组件 | Web 基线 | iOS 原生升级方案 | 立项理由 | 禁止偏离红线 |
| --- | --- | --- | --- | --- | --- |
| `IOS-NATIVE-R2-01` | **屏幕边缘交互式侧滑返回**<br>`InteractivePopGestureEnabler` | Web 通过 `useNativeTraversal.ts` 区分 `backInApp` 与浏览器边缘侧滑 `popstate`，设 `instantBack` 标志抑制双转场重播。 | 在隐藏系统导航栏的二级页（`ChatView`、设置子页等）挂载 `InteractivePopGestureEnabler`（恢复 `navigationController.interactivePopGestureRecognizer.isEnabled = true` 与 `delegate = nil`），实现全屏顺滑跟手侧滑返回且不触发列表入场重播。 | iOS 原生 UIKit 转场可由 GPU 120Hz 实时驱动并可中途取消，彻底消除 WebKit PWA 3 秒白屏快照陷阱。 | **禁止**在隐藏 `.navigationBar` 后遗漏启用边缘侧滑手势；**禁止**返回列表后重播会话行错峰入场动画；**禁止**在开启全屏工作区覆盖层（Layer 3）时侧滑穿透到底层退回会话列表。 |
| `IOS-NATIVE-R2-02` | **克制的触感反馈引擎**<br>`TactileEngine` | Web 无硬件震动或受限于 Safari 不支持 Vibration API。 | 封装 `TactileEngine`（`UIImpactFeedbackGenerator` / `UISelectionFeedbackGenerator` / `UINotificationFeedbackGenerator`），仅在 8 个语义边界触发：发送落地、思考档位棘轮、模式切换、左滑阈值吸附、分支/选项轻嗒、长按菜单抬起、待回应双脉冲轻推、运行结束成功/告警。提供独立设置开关（默认开）。 | 强化关键物理边界（棘轮档位、滑动吸附、后台提问提醒），形成精致但不吵闹的手感。 | **绝对禁止**在流式 token 输出、列表常规滚动或打字过程中触发任何触感；关闭设置项「触感反馈」后必须 100% 静默。 |
| `IOS-NATIVE-R2-03` | **环境微音效引擎**<br>`AmbientSoundEngine` | Web 无交互微音效。 | 内存实时合成 16-bit 单声道 PCM WAV（仓库内零二进制音频文件）：发送轻啵声（`42ms`，`480→760Hz`，音量 `0.22`）与运行完成双音五度提示（`220ms`，双音错开 `55ms`，音量 `0.26`）。音频会话固定 `.ambient` + `.mixWithOthers`。提供独立设置开关（默认开）。 | 给予发送确认与长任务完成轻柔听觉闭环，同时对用户后台播放内容零侵入。 | **绝对禁止**使用 `.playback` 或打断/压低（duck）用户音乐与播客；**必须**自动遵循硬件静音拨片；**禁止**向仓库提交 `.mp3`/`.wav`/`.caf` 二进制音频资源。 |
| `IOS-NATIVE-R2-04` | **灵动岛与锁屏实时活动**<br>`MochyRunLiveActivity` + `LiveActivityCoordinator` | Web 离开前台或锁屏后 SSE 挂起，无法持续展示 Agent 进度。 | 基于 `ActivityKit` / `WidgetKit` 构建 `MochyRunActivityAttributes` 与 `MochyRunLiveActivity`：支持 `thinking` / `runningTool` / `responding` / `waitingQuestion` / `succeeded` / `failed` / `cancelled` 7 阶段；紧凑态展示 `AgentSymbolView(paused: true)` + `8h` 有界 `LiveTimerText` 或状态胶囊；展开态与锁屏横幅展示标题、工具名胶囊、135° 深色微光与 `mochy://branch/<id>` 深链回跳。 | Agent 运行常持续数十秒至数分钟，用户切出应用或锁屏时可直接掌握当前工具与耗时，一触回到对应分支。 | **必须**复用 Mochy 深色 `MochyTokens` 与 `AgentSymbolView`，禁止使用 Apple 默认蓝/灰卡片样式；计时器必须绑定有界窗口（`8h`）避免 WidgetKit 宽度溢出；`AgentSymbolView` 在 Widget 内必须 `paused: true` 静态渲染。 |
| `IOS-NATIVE-R2-05` | **APNs 后台推送通知**<br>`MochyAppDelegate` + `/api/push/devices/{id}` | Web 在 iOS Safari 后台易断连且 Web Push 权限路径繁琐。 | 通过 `UIApplicationDelegate` 获取 APNs device token 并上报 `/api/push/devices/{id}`；`UNUserNotificationCenterDelegate` 监听点击通知的 `mochy.branch_id` 跳转对应会话；当用户正停留在同一 `branchId` 前台页面时，`willPresent` 返回 `[]` 静默抑制重复横幅（对齐 `web/docs/behavior/runs.md` §9）。 | 保障后台长任务完成与 `AskUserQuestion` 挂载审批可即时唤醒用户。 | **禁止**在未登录或用户正浏览同一分支时弹出冗余前台横幅；未签名模拟器/开发构建获取 token 失败时必须静默降级，不得阻断主流程。 |
| `IOS-NATIVE-R2-06` | **原生 OAuth2 PKCE + Keychain + 多服务器切换**<br>`ServerConnectView` + `KeychainCredentialStore` + `SettingsServersSection` | Web 与单一部署同源，靠浏览器 Cookie 跳转 `/api/auth/login`。 | 1. 使用 `ASWebAuthenticationSession` 完成 OAuth2 Authorization Code + PKCE S256，回调 `mochy://auth/callback`，令牌与会话凭据存入系统 `KeychainCredentialStore`。<br>2. 支持连接多个自部署 Mochy 服务端并在「设置 → 服务器」中管理、切换与移除。<br>3. **侧栏顶栏多服务器切换胶囊仅在 `servers.count > 1` 时显示**；单服务器用户界面保持与 Web 一致的纯净顶栏，仅在设置页管理服务器。 | 原生 App 无同源概念，必须支持输入自部署地址、原生系统级认证与安全凭据存储；单服务器隐去侧栏切换胶囊以保视觉洁净。 | **禁止**将令牌明文存入 `UserDefaults`；**禁止**在 `servers.count <= 1` 时在侧栏顶栏常驻显示服务器切换胶囊。 |
| `IOS-NATIVE-R2-07` | **原生媒体、文档、PDF 与系统分享桥接**<br>`PhotosPicker` / Camera / `UIDocumentPickerViewController` / `PDFKit` / `UIActivityViewController` | Web 使用 `<input type="file">`、剪贴板粘贴、Canvas 分享图下载与 PDF.js。 | 1. 输入框加图对接原生 `PhotosPicker`（已接入多选与剩余槽位限制）并补齐原生相机拍照与文件选择器（`UIDocumentPickerViewController`）。<br>2. 文件空间与聊天附件的 PDF 预览采用原生 `PDFKit`（`PDFView`），图片灯箱与分享长图保存/导出对接 `UIActivityViewController` 与相册写入。 | 避免 WebView 级卡顿与剪贴板/相册权限断裂，直接提供系统级选图、拍照、文档上传与原生分享体验。 | 上传上限（单条最大附件数、单图体积/格式校验、压缩策略）与报错提示文案必须与 Web 保持一致；分享导出图的视觉样式仍走 Mochy `chat-share-theme-*` 规则。 |
| `IOS-NATIVE-R2-08` | **交互式键盘收起与发送保活**<br>`ChatTranscriptScrollView` + `ComposerBarView` | Web 依赖 VisualViewport 补丁与滚动事件监听处理 iOS Safari 键盘弹动。 | 1. 消息列表与会话列表挂载 `.scrollDismissesKeyboard(.interactively)`，用户向下轻扫内容区即可跟手拖拽收起键盘。<br>2. **发送消息（`sendCurrentDraft()`）时严禁主动取消输入框 `@FocusState`**，保持键盘常开以支持连续多轮快发（对齐 IM 手感）。 | 发挥 iOS 原生滚动-键盘联动顺滑度，同时杜绝每发一句就键盘闪退重弹的割裂感。 | **禁止**在发送按钮回调中把 `isFieldFocused = false`；**禁止**键盘弹出时带动 `EmptyChatPosterView` 问候语与水印上下跳动。 |
| `IOS-NATIVE-R2-09` | **桌面/PWA 专属显示开关在 iOS 显式省略**<br>`SettingsDisplayPage` | Web `SettingsDisplayView` 暴露「右侧悬停会话（`conversationPeek`）」与「文件预览样式（`fileInspectorStyle`: 单板内嵌/同底渐隐）」两项设置。 | 在 iOS `SettingsDisplayPage` 中**显式移除**这两项无实际效果的桌面/PWA 开关：`conversationPeek` 在 iOS 由原生 UIKit 交互式边缘侧滑返回（`IOS-NATIVE-R2-01`）取代；`fileInspectorStyle` 由三档自适应外壳自动调度（满足 `tier == Regular Expanded` 且避让铰链后的实测详情板宽 `>= 760pt` 时，在 `Messages`、`CloudSpace` 与 `Environments` 统一以 `.inspector-sheet--inset` 二层同心抬起卡片停靠在同一块 `20pt` 详情玻璃主板右侧，其余宽度统一退回全屏/抽屉 `FilePreviewPaneView`）。`PreferencesStore` 保留持久化字段以维持跨端存储兼容。 | 避免在原生设置页呈现点击后对 iOS 视图无任何效果的空开关（零死开关原则）。 | **禁止**在 iOS 设置页暴露不驱动任何实际 UI 行为的占位开关；所有保留的显示与功能开关（含 `mergeToolCalls`、`openLinksInNewTab`、`showShadow` 等）必须实时驱动界面渲染。 |
| `IOS-NATIVE-R2-10` | **系统入站 Share Extension 与 iPhone 操作按钮 / App Intents 快捷指令**<br>`MochyShareExtension` + `App/Intents/` + `InboundShareStore` + `AppContainer+Inbound` | Web 无系统级跨应用分享目标，也无法注册 iPhone 操作按钮与系统快捷指令。 | 1. 通过 App Group 共享队列（`InboundShareStore`）同步 Top 20 最近会话快照，在退出登录或切账号时即时清空。<br>2. `MochyShareExtension` 在系统分享面板内采用 Mochy OKLCH 令牌与 `DesignSystem/{Core,Artwork}` 渲染目标会话选择与暂存，经 `mochy://share/consume` 唤醒主应用。<br>3. `App/Intents/` 注册 `AskMochyIntent`、`NewMochyChatIntent`、`OpenMochyConversationIntent` 与 `MochyShortcutsProvider`，支持直接绑定 iPhone Action Button、Shortcuts 与 Siri；主应用在 `sessionStore.state == .ready` 后原子消费队列、上传附件并路由至目标会话或触发发送。 | 让用户从任意系统/第三方应用一键把文本、链接、图片、文件送入 Mochy，并通过物理操作按钮零跳转向 Agent 提问。 | **禁止**在 `ShareExtension` 或 `App/Intents` 中直接引用 `AppContainer`、L1 `Transport`/`Persistence` 或 `App/Features`；**禁止**在未登录完成（非 `.ready`）前丢弃待消费的入站队列项；**必须**在消费完成后清理暂存附件文件。 |
| `IOS-NATIVE-R2-11` | **iOS 27.1 折叠屏连续性（`UIHingeInteraction` & `UIViewReservedRegion`）**<br>Adaptive Bridge + `AppNavigationRouter` | Web 无物理铰链角度与系统保留遮挡区域接口。 | 1. 在保持 `deploymentTarget: "26.0"` 的前提下，经 Xcode 27.1 SDK 接入 `UIHingeInteraction`（感知 `unavailable` / `closed` / `partiallyOpen(angleRadians)` / `fullyOpen`）与 `UIViewReservedRegion`（避让 `division` 折痕分割带与 `occlusion` 遮挡区）。<br>2. 折叠/展开跨 Compact ↔ Regular 时无损保留当前会话/草稿、待发上传、设置分区与子路由、环境选择与主列折叠态。<br>3. 半开桌面姿态（`isTabletopLandscapePose`）与折痕避让已全面落地：聊天页由 `ChatViewHelpers.resolveTabletopLayout` 按水平折痕拆分上下屏（双端阈值与降级规则完全统一）——上半屏消息流净可用高 `>= 140pt`、下半屏输入框扣除底部安全区与实时键盘后净可用高 `>= 148pt` 且跨过 `creaseGap`（零厚折痕上下各补 `6pt` 留白）；当软键盘弹出等原因导致空间收紧不满足双屏阈值时，统一平滑回退为常规单列布局且不卸载重挂滚动位置、草稿或输入状态；同时空会话海报、长按消息菜单、会话地图（水平/垂直折痕避让）与服务器连接引导页（`ServerConnectView`）均已适配折痕避让。 | 为 iPhone Duo 折叠屏提供无缝连续性与原生折痕避让体验，避免关键按钮或气泡被铰链切割。 | **禁止**在折叠/展开瞬间丢弃草稿、附件、当前分支或导航栈；**禁止**把不可用区域（`division`/`occlusion`）写死为固定设备像素；必须通过运行时 API 动态获取并在 iOS 26 上安全降级。 |
| `IOS-NATIVE-R2-12` | **iPadOS 窗口化、停靠检查器、硬件键盘快捷键、指针悬停与安全分享面板**<br>Regular Shell + `FilePreviewPane` + `ToolSourcePane` + `MochyActivityShareSheet` | Web 桌面端支持多栏预览板、键盘快捷键与鼠标 hover，但移动端浏览器受限。 | 1. 启用自由窗口化（不设 `UIRequiresFullScreen`，iPhone 支持 3 方向 `portrait`/`landscapeLeft`/`landscapeRight`，iPad 支持全部 4 方向，支持 Slide Over 与 Split View）；满足 **`tier == Regular Expanded` 且避让铰链后的实测详情板宽 `>= 760pt`** 时，**`Messages`、`CloudSpace` 与 `Environments` 三个目的地均将 `FilePreview`（以及 `Messages` 的 `ToolSource`）以 `.inspector-sheet--inset` 二层同心抬起卡片停靠在同一块避让铰链后的 `20pt` 详情玻璃主板右侧**（卡片净宽 `360–440pt` / 详情板 `42%`，外槽位含 `+12pt` 水平留白，`12pt` 连续圆角 = `20 - 8`，边距 `top/trailing/bottom = 8pt, leading = 4pt`，表面 `tokens.inspectorSheet`，阴影 `elev0`，零竖向直分割线），变窄至 `< 760pt` 时无缝退回全屏/抽屉覆层。<br>2. 接入外接键盘快捷键：`⌘N`（新建对话）、`⌘1..4`（切换能力门控主目的地）、`⌘,`（打开设置）、`⌘⇧S`（在**全部 4 个 Regular 目的地**按标签页独立折叠/展开主列，并与导航轨/顶栏开关同步）、`⌘F`（聚焦搜索）、`⌘Return`（发送）、`⌘.`（停止当前运行）、`⌘⇧.`（文件空间切换隐藏文件）、`Esc`（收起当前浮层/退回地图总览/关闭检查器）。<br>3. 补齐指针悬停（`.hoverEffect` / `.onHover`）与右键上下文菜单；统一封装 `MochyActivityShareSheet` 为 `UIActivityViewController` 配置安全 `popoverPresentationController` 锚点。 | 让 iPad 与连接键鼠的折叠屏获得原生生产力效率，并彻底消除 iPad 上未锚定 `UIActivityViewController` 崩溃风险。 | **禁止**在 `UIActivityViewController` 弹出时遗漏 `sourceView`/`sourceRect` 锚点；**禁止**写死仅 `iPad` 生效的快捷键或检查器（凡满足 Regular 宽度与硬件键盘连接即可用）；**禁止**在 `Regular Expanded` 下隐藏关闭入口或在避让铰链后的实测详情宽度 `< 760pt` 时强行停靠，也禁止为检查器另套第二块独立外板。 |

---

## §3 全量资产盘点与现状核查

> **核查口径**：本节每一条资产均为独立可机读统计的 `- [x]` 核对项，对应当前 `ios/` 代码的真实落地实现。

### 3.1 字体资产、字号阶梯与四档中性 Ink

#### 字体资源与注册

- [x] `PlusJakartaSans-Variable.ttf`（60 KB）：已放入 `ios/App/Resources/Fonts/` 并在 `ios/project.yml` 的 `UIAppFonts` 中注册。
- [x] `PlusJakartaSans-Italic-Variable.ttf`（62 KB）：已放入 `ios/App/Resources/Fonts/` 并在 `ios/project.yml` 的 `UIAppFonts` 中注册。
- [x] `OFL.txt` 字体开源许可：已随字体入仓至 `ios/App/Resources/Fonts/OFL.txt`。
- [x] CJK 级联与等宽字体栈：西文走自托管 `Plus Jakarta Sans`，CoreText 自动级联中文至系统 `PingFang SC`；等宽走 `.system(..., design: .monospaced)`（`SF Mono`，对齐 Web `--font-mono`），不加载网络字体。
- [x] `Plus Jakarta Sans` 合字裁剪核验：Web 由 `web/scripts/gen-jakarta.py` 去掉全部连字（`ff/fi/fl/ffi/ffl`）防止 `file`/`config` 丢 `i` 点且不影响回退字体；已在 `ios/Packages/MochyCore/Tests/MochyCoreTests/FontLigatureTests.swift` 补齐 `CoreText` 自动化测试，加载 `PlusJakartaSans-Variable.ttf` 与 `PlusJakartaSans-Italic-Variable.ttf` 断言 `"fi fl ff ffi ffl"` 等样本 1:1 零连字替换。
- [x] `MochyLiveActivity` 扩展字体注册：已在 `ios/project.yml` 为 `MochyLiveActivity` 同步打包 `PlusJakartaSans-Variable.ttf` / `PlusJakartaSans-Italic-Variable.ttf` 并声明 `UIAppFonts`，验证 `.appex` 内字体与 `Info.plist` 完整落地。

#### `MochyFont` 全部 15 档字号阶梯（对照 `web/src/assets/styles/tokens/design-tokens.css`）

- [x] `MochyFont.displayPoster`（Web `text-display`：`clamp(32px, 16.4px + 4cqi, 44px)`，行高 `字号+8`，字重 `500`，390→690px 线性插值，空首屏海报独占）：已在 `MochyTypography.swift` 补齐 `displayPoster(forWidth:)`、`displayPosterSize(forWidth:)`、`displayPosterLineHeight(forWidth:)`（同时保留 `displayPoster` 静态兼容入口）。
- [x] `MochyFont.display2XL`（Web `text-2xl`：`24pt / 行高 32pt / 字重 600`）：`custom(size: 24, weight: .semibold)`，用于大展示数字与 Markdown H1。
- [x] `MochyFont.displayXL`（Web `text-xl`：`20pt / 行高 28pt / 字重 600`）：`custom(size: 20, weight: .semibold)`，用于侧栏「消息」大标题（配合 `.tracking(-0.5)`）与 Markdown H2。
- [x] `MochyFont.pageTitle`（Web `text-lg`：`18pt / 行高 26pt / 字重 500`）：`custom(size: 18, weight: .medium)`，用于 `52pt` 高设置/设备/文件空间唯一页头。
- [x] `MochyFont.heading`（Web `text-base`：`16pt / 行高 24pt / 字重 500`）：`custom(size: 16, weight: .medium)`，用于浮层/弹窗/抽屉/面板/区块标题（Markdown H3 用 600）。
- [x] `MochyFont.body`（Web `text-sm` 400：`14pt / 行高 22pt / 字重 400`）：`custom(size: 14, weight: .regular)`，用于正文、设置行名、紧凑密度会话标题。
- [x] `MochyFont.bodyMedium`（Web `text-sm` 500：`14pt / 行高 22pt / 字重 500`）：`custom(size: 14, weight: .medium)`，用于按钮文字、默认密度会话标题、对话顶栏标题、基准 12 块标题。
- [x] `MochyFont.code`（Web `text-code`：`13pt / 行高 20pt / 字重 400` mono）：`.system(size: 13, weight: .regular, design: .monospaced)`，用于紧邻 14pt 正文的等宽标识符。
- [x] `MochyFont.codeSmall`（Web 代码块/工具代码井：`12pt / 行高 18pt / 字重 400` mono）：`.system(size: 12, weight: .regular, design: .monospaced)`。
- [x] `MochyFont.caption`（Web `text-xs` 400：`12pt / 行高 16pt / 字重 400`）：`custom(size: 12, weight: .regular)`，用于基准 14 辅助文字、基准 12 内容（工具卡/思考/弹窗正文）。
- [x] `MochyFont.captionMedium`（Web `text-xs` 500：`12pt / 行高 16pt / 字重 500`）：`custom(size: 12, weight: .medium)`，用于顶栏岛按钮、分段切换、链接 `.ms-link`、发送者/回答者名。
- [x] `MochyFont.meta`（Web `text-meta` 400：`11pt / 行高 16pt / 字重 400`）：`custom(size: 11, weight: .regular)`，用于基准 12 辅助文字与底栏未选标签（底栏行高收至 `12pt`）。
- [x] `MochyFont.metaMedium`（Web `text-meta` 500：`11pt / 行高 16pt / 字重 500`）：`custom(size: 11, weight: .medium)`，用于底栏选中标签与紧凑状态药丸。
- [x] `MochyFont.metaMono`（Web `.tool-header-time`：`11pt / 行高 16pt / 字重 400` mono，`letter-spacing: 0.02em (0.22pt)`，`tabular-nums`）：已在 `MochyTypography.swift` 默认绑定 `.monospacedDigit()`，并由 `MochyTextStyle.metaMono` 绑定 `0.22pt` 字距。
- [x] `MochyFont.labelSm`（Web `text-label-sm`：`10pt / 行高 16pt / 字重 500`）：`custom(size: 10, weight: .medium)`，用于图标旁短标签与浮层行 12pt 名称下的状态提示。
- [x] 显式行高与 `tabular-nums` 排版修饰符：已在 `MochyTypography.swift` 补齐覆盖全 15 档的 `MochyTextStyle` 与 `.mochyTextStyle(_:tabularDigits:)`，绑定精确行高（`22/24/26/28/32/16/20pt`）、字距与等宽数字。

#### 四档中性 Ink 与装饰水印

- [x] 四档中性 Ink 亮度阶梯（`ios/App/DesignSystem/Core/MochyPalette.swift`）：`ink` 浅 `0.265(cScale 0.7)` / 深 `0.938(0.4)`；`inkSoft` 浅 `0.395(0.95)` / 深 `0.845(0.7)`；`ink2` 浅 `0.450(1.0)` / 深 `0.780(0.95)`；`ink3` 浅 `0.530(0.95)` / 深 `0.700(0.95)`；彩度 `0.0045 * k * cScale`（`graphite` 下 `k = 0`）。
- [x] 气泡/选中行/置顶底板/用量表 `ink-3 → ink-2` 自动提档作用域：已在 `MochyPalette.swift` 与 `MochyThemeEnvironment.swift` 补齐 `MochyTokens.withPromotedQuietInk()` 与 `.mochyPromotedQuietInk()` 修饰符。
- [x] 空屏装饰水印色 `--watermark`：`OKLCHColor(l: ink.l, c: ink.c, h: ink.h, alpha: 0.06)`，唯一带透明度的中性墨色。

---

### 3.2 OKLCH 色彩、窗光与表面材质数学

#### OKLCH 数学引擎与全部 9 个 `ACCENT_PRESETS`

- [x] `OKLCHMath.swift` Ottosson 转换库：完整实现 `linearSRGB`、`encode`/`decode`、28 轮二分 `maxChroma`、WCAG `luminance`/`rgbLuminance`/`contrast`、`toGammaSRGB`、`over`、`rgbToOklch`、`layer`、40 轮二分 `tintFromAccent`。
- [x] Display-P3 广色域矩阵转换：`OKLCHColor.displayP3Color`（`MochyTypography.swift`）使用 CSS Color 4 D65 线性 sRGB → Display-P3 矩阵。
- [x] `MochyAccentPresetID.violet`（默认，「紫」，`H = 286`）：已在 `MochyCore` `PreferenceModels.swift`、`MochyPalette.swift` 与设置页 9 色调色盘落地。
- [x] `MochyAccentPresetID.indigo`（「靛蓝」，`H = 264`）：已落地。
- [x] `MochyAccentPresetID.steel`（「钢蓝」，`H = 240`）：已落地。
- [x] `MochyAccentPresetID.pine`（「松绿」，`H = 168`）：已落地。
- [x] `MochyAccentPresetID.champagne`（「香槟金」，`H = 66, L = 0.76, C = 0.07`）：固定亮度与彩度、浅色淡底 `0.14/0.22` 已落地。
- [x] `MochyAccentPresetID.rose`（「绯红」，`H = 10`）：已落地。
- [x] `MochyAccentPresetID.berry`（「莓红」，`H = 345`）：已落地。
- [x] `MochyAccentPresetID.iris`（「鸢尾」，`H = 318`）：已落地。
- [x] `MochyAccentPresetID.graphite`（「石墨」，`H = 0, neutral = true`）：零彩度中性玻璃、窗光与气泡已落地。
- [x] 强调色色域上限与对比度拟合：`ACCENT_SHARE = 0.8`、`ACCENT_CHROMA_CAP` 浅 `0.142` / 深 `0.100`；浅色步降 `L`（`-0.005`）清 `4.8:1`；`accentInk` 跨 6 底面拟合 `≥ 4.65:1`；`mark` 拟合 `≥ 3.15:1`；`accentFill1/2` 阶梯逐值一致。
- [x] 浅色窗光风格 `clear`（清透）vs `classic`（经典）：`MochyLightStyle`、`MochyTokens.derive(..., lightStyle:)`、`PreferencesStore.lightStyle` 与 `SettingsDisplayPage` 切换控件均已落地并即时生效。
- [x] 明暗外观模式（`system` / `light` / `dark`）：`MochyThemeMode` 默认 `.system`，由唯一真相源 `PreferencesStore.theme` 持久化并经 `MochyApp` 注入。

#### 窗光画布、材质令牌、135° 高光切边与全部阴影

- [x] 三束窗光 + `*Zero` 零透明同色停靠点（`MochyWindowCanvas` in `MochyMaterials.swift` & `MochyPalette.swift`）：
  - 主光 `lightKey` / `lightKeyZero`：`(22%, 12%)` 椭圆 `90%×105%` 淡至 `72%`（浅 `oklch(1 0 0 / 0.88)` / 深 `L=0.44 C<=0.022 a=0.12`）。
  - 环境光 `lightAmbient` / `lightAmbientZero`：`(72%, 18%)` 椭圆 `76%×82%` 淡至 `72%`（浅按 80°/260° 冷暖投影 `a=0.50` / 深 `L=0.25 C<=0.045 a=0.30`）。
  - 暗部 `lightShade` / `lightShadeZero`：`(108%, 108%)` 椭圆 `85%×110%` 淡至 `74%`（浅 `oklch(0.62 0 0 / 0.15)` / 深 `oklch(0 0 0 / 0.22)`）。
- [x] 核心表面与明度阶梯：`canvas`（浅 `0.948` / 深 `0.158`）、`plate`（浅 `0.99@0.60` / 深 `0.215@0.72`）、`plateSolid`、`surface`（浅 `1.0` / 深 `0.246`）、`surfaceSubtle`（浅 `0.98` / 深 `0.222`）、`surfaceCode`（浅 `m(0.32, 0.045)` / 深 `oklch(0 0 0 / 0.26)`）、`raised`（浅 `0.996@0.94` / 深 `0.294@0.94` 无模糊）、`raisedSolid`、`field`（浅 `1.0@0.56` / 深 `0.30@0.50`）、`fill1`、`fill2`、`line`、`lineStrong`、`edge`、`muted`。
- [x] 玻璃与滑槽令牌：`island`（`raisedRgb` 浅 `0.42` / 深 `0.48`）、`islandHover`（`0.62/0.66`）、`islandActive`（`0.62/0.66`）、`islandActiveSolid`、`popoverGlass`（`raisedRgb` 浅 `0.74` / 深 `0.80`）、`noticeGlass`（`paneRgb` 浅 `0.22` / 深 `0.20`）、`track`（无色 `L=0.943/0.173 @ 0.82`）、`thumb`（`raisedRgb @ 0.45`）、`thumbHover`（`raisedRgb @ 0.72`）。
- [x] 聊天气泡底色令牌：`bubbleUser`（`tintFromAccent` 浅 `k=0.22*sqrt(0.142/C), L=0.927` / 深 `k=0.30, L=0.275`，反推 `TINT_ALPHA=0.30`）与 `bubbleAssistant`（浅 `m(0.32, 0.052, 0.45)` / 深 `m(0.92, 0.042, 0.35)`），静止态无描边。
- [x] 语义与代码高亮令牌：已在 `MochyPalette.swift` / `MochyTypography.swift` 补齐 `selectedSurface`（`fill2`）、`tray` / `traySolid`、`inspectorSheet`、`surfaceTool`（`.clear`）、`terminal`（固定深色 `oklch(0.129 0.042 264.695)`）、`onWarn`（`oklch(0.23 0 0)`）、`switchThumbOn`/`switchThumbOff` 及全部 10 个代码高亮/Diff 令牌（`codeKeyword/Entity/Constant/String/Builtin/Comment/Tag/Bullet/AdditionBg/DeletionBg`）。
- [x] 135° 定向高光切边 `MochyRimStyle`（`MochyMaterials.swift`）：`.plate/.raised/.popover/.island`（`0% specStart(0.86/0.14) → 45% specMid(0.32/0.05) → 100% rimFar(0.55/0.075)`）、`.thumb`（浅 `0.86/0.24/black 0.03/black 0.07`；深 `0.14/0.045/white 0`）、`.notice`（浅 `0.68/0.26/0@48%`；深 `0.24/0.08/0@48%`）。
- [x] 无色阴影阶梯（`MochyElevation` in `MochyMaterials.swift`）：已落地 `elev0`、`card`、`elev1`、`elev2`、`bubble`、`notice`、`contact`、`thumb` 及内凹滑槽影 `MochySunkTrackModifier`（对应 `--elev-well`：左上内暗 `0.16/0.62` + 右下内亮 `0.88/0.10` + `0.5pt` 内边）。
- [x] `--elev-peek` 与 `showShadow`（`noShadow`）外投影抑制：已在 `MochyMaterials.swift` 定义 `elevPeek`（`-12pt x / 18pt radius`），并由 `PreferencesStore.showShadow` -> `MochyTokens.showShadow` 统一驱动所有视图及截图分享导出（仅清空 `elev0/card/1/2/bubble/notice/elevPeek`，保留 `well/contact/thumb` 与运行光）。

#### 状态灯、涂色、思考滑块色板与基础控件

- [x] Display-P3 发光状态灯色（`MochyTypography.swift`）：`lampOk (0.70, 0.269, 150)`、`lampRun (0.64, 0.215, 256)`、`lampRunGlow (a=0.35/0.60)`、`lampWarn (0.78, 0.194, 70)`、`lampErr (0.62, 0.285, 27)`。
- [x] 四组状态涂色（`ok` / `run` / `warn` / `danger` 及其 `-ink`/`-soft`/`on-*`/`-hover`）：已逐值移植明暗两套（含 `onWarn`）。
- [x] `StatusLampView` 尺寸与离线空心环对齐（`ios/App/DesignSystem/Components/StatusLampView.swift`）：默认尺寸已对齐 `6pt`（支持 `size: 8` 对应 `.ms-lamp-lg`），布局外盒精确等于 `size × size`（运行光置于 `.background` 不撑大排版），`.idle` 已改为 `1.5pt` `tokens.ink3` 空心环。
- [x] 工具卡状态刻度 `ToolStatusTickView`（`StatusLampView.swift`）：精确 `2×8pt`、`cornerRadius: 2`，5 态色值（`running`=`lampRun` + 1.8s 呼吸光 / `done`=`ok` / `error`=`lampErr` / `aborted`=`ink3@0.6` / `waiting`=`accent`），Reduce Motion 运行光定格 `0.6`。
- [x] 思考滑块独立色板（`MochyTypography.swift`）：`thinking`、`thinkingInk`、`thinkingUltraFrom`、`thinkingUltraMid`、`thinkingUltraTo`、`thinkingUltraInk`（明暗两套固定天蓝→深蓝紫，不随 9 色预设变化）。
- [x] 基础按钮、徽章与分段切换（`MochyControls.swift`）：`MochyButtonStyle` 完整覆盖 6 变体（`primary/quiet/ghost/ghostDanger/danger/dangerSolid`）与触屏高度（`40pt/44pt`）；`MochyBadgeView`（`18pt` 高、`4pt` 圆角、`5` 色）与 `PillToggleView`（`matchedGeometryEffect`）已落地。
- [x] `MochySwitchView` `.regular` (`36×20pt`) 与 `.small` (`28×16pt`) 双尺寸：已在 `MochyControls.swift` 补齐 `MochySwitchView.Size`（默认 `.regular`，`.small` 对应 `28×16pt` 球 `12pt` 且无独立热区）及只读 `MochySwitchIndicatorView`，滑块使用 `tokens.switchThumbOn/Off`。

---

### 3.3 动效弹簧、无障碍退化与触感/微音效反馈

#### 四档弹簧曲线与无障碍退化

- [x] `MochyMotion.stream`：`Animation.spring(response: 0.092, dampingFraction: 1.0)`（沉降 `136ms`），用于流式气泡壳、等待三点交接、长按按压下沉。
- [x] `MochyMotion.pop`：`Animation.spring(response: 0.30, dampingFraction: 0.78)`（沉降 `397ms`，~2% 过冲），用于气泡从尾角长出、菜单弹出、开关、思考滑块吸附。
- [x] `MochyMotion.layout`：`Animation.spring(response: 0.26, dampingFraction: 1.0)`（沉降 `383ms`，临界阻尼），用于行开合、回底水滴形变、尺寸跟随。
- [x] `MochyMotion.fade`：`Animation.spring(response: 0.16, dampingFraction: 1.0)`（沉降 `236ms`），用于透明度、颜色过渡、小位移。
- [x] `MochyMotion.layout(distance:)` 大位移周期缩放：已在 `MochyThemeEnvironment.swift` 落地 `MochyMotion.layoutReach = 80` 与 `MochyMotion.layout(distance:viewportHeight:)`（按 `0.26 * sqrt(max(1, clamped / 80))` 放大周期）。
- [x] `accessibilityReduceMotion` 退化覆盖：已覆盖状态灯、工具刻度、运行光圈、AgentSymbol、CompactSymbol、火花粒子、开关、分段切换、聊天顶栏岛、回底水滴钮、输入框聚焦环与侧栏加载弧。
- [x] `accessibilityReduceTransparency` 全玻璃层退化覆盖：DesignSystem 已落地 `.mochyGlassSurface(_:in:)` 统一退化原语，`ChatHeaderIslandsView`、`BackToBottomButtonView`、`SidebarHeaderView` 与 `MochyRunLiveActivity` 均已全面接入降透明实底回退。

#### `TactileEngine` 全部 8 个触感触发器（`ios/App/Shared/Feedback/TactileEngine.swift`）

- [x] `sendLanding()`：`UIImpactFeedbackGenerator(.light)` `intensity: 0.78`（发送、队列快发、编辑分叉发送、提交提问、继续运行）。
- [x] `thinkingDetent()`：`UIImpactFeedbackGenerator(.rigid)` `intensity: 0.55`（思考档位切换与 `auto` 切换棘轮感）。
- [x] `modeToggle()`：`UIImpactFeedbackGenerator(.light)` `intensity: 0.65`（Chat/Agent 切换、新对话、停止、重试、切渠道、开思考面板、服务器/设备/登出操作）。
- [x] `swipeThresholdSnap()`：`UIImpactFeedbackGenerator(.medium)` `intensity: 0.65`（会话行左滑越过展开阈值）。
- [x] `branchSwitchTick()`：`UISelectionFeedbackGenerator.selectionChanged()`（切分支、复制、回底、撤回队列、切模型/预设/外观/主题色/服务器）。
- [x] `contextMenuLift()`：`UIImpactFeedbackGenerator(.medium)` `intensity: 0.50`（消息长按菜单/编辑分叉抬起）。
- [x] `questionNudge()`：双脉冲 `light(0.60)` + `115ms` + `light(0.85)`（`AskUserQuestion` / 挂载审批到达轻推）。
- [x] `runEnded(succeeded:)`：`UINotificationFeedbackGenerator(.success / .warning)`（观看中运行自然结束/失败，手动停止不触发；连接登录结果）。
- [x] 防噪红线与开关持久化：零处流式 token 触感调用；设置开关持久化至 `UserDefaults("mochy.feedback.haptics.enabled")`。

#### `AmbientSoundEngine` 全部微音效触发器（`ios/App/Shared/Feedback/AmbientSoundEngine.swift`）

- [x] `playSendPop()`：内存合成 `42ms` 16-bit 单声道 PCM WAV（`480Hz → 760Hz`，`4ms` 起音，`exp(-t*68)` 衰减，15% 二次谐波，`volume: 0.22`），用于发送与编辑分叉发送。
- [x] `playCompletionChime()`：内存合成 `220ms` 温暖纯五度双音（`880Hz` + 错开 `55ms` 的 `1318.5Hz`，`6ms` 起音，指数衰减，`volume: 0.26`），仅在观看中运行**成功完成**时触发。
- [x] 音频会话合规与零二进制入仓：固定 `AVAudioSession.Category.ambient` + `.mixWithOthers`，自动遵循硬件静音键且不打断/压低音乐与播客；开关持久化至 `UserDefaults("mochy.feedback.sound.enabled")`。

---

### 3.4 定制矢量图形、品牌标识与图标全量映射

#### 应用图标与定制矢量符号

- [x] `AppIcon` 主图标：`ios/App/Assets.xcassets/AppIcon.appiconset/AppIcon.png`（`1024×1024`，`universal` / `ios`）已入仓。
- [x] `AppIcon` 深色与着色（Dark / Tinted）变体：已生成 `1024×1024` `AppIcon-Dark.png`（`#121216` 纯深色底）与 `AppIcon-Tinted.png`（纯黑底单色灰度亮度图），并在 `AppIcon.appiconset/Contents.json` 注册 `luminosity: dark` 与 `luminosity: tinted` 变体。
- [x] `AgentSymbolView` 24×24 精确矢量路径（`ios/App/DesignSystem/Artwork/AgentSymbolView.swift`）：已精确移植轮廓、`lids` 药丸眼、`joy` (`^^`)、`sad` (`v v`)、`wince` (`><`)、`question`、`wrench`、三点、`check`、`cross`（`tokens.danger`）及 `size <= 12` 线宽补偿。
- [x] `AgentSymbolView` 姿态映射与完整循环/切换编排（`AgentSymbolView.swift` / `AgentSymbolMotion.swift` / `AgentSymbolKeyframes.swift`）：已完整对齐 `agentSymbolMotion.ts`——`.failed` 静止态使用 `sad` (`v v`) 眼（`wince` `><` 仅在 `760ms` 观看失败一拍闪现）；`working` 完整 `11200ms` 周期（2 快拧 + 4 棘轮 + 5 眨眼 + 5 凝视 + 眯眼 `0.8`）；补齐 `done`（`7600ms`）与 `failed`（`7200ms`）循环及 3 阶段切换编排（`260ms` 缓回 → `140ms` 拧出 → `220ms` 描边绘入 + 眨眼换眼）；`waiting` 开口裁剪比修正为精确 `ASK_OPENING = 0.798`。
- [x] `CompactSymbolView` 上下文压缩动画图标：已在 `ios/App/DesignSystem/Artwork/CompactSymbolView.swift` 完整移植 `CompactSymbol.vue` + `compactSymbolMotion.ts`（24×24 括号框 + 4 条轨道 + 初始 `0.7` 截断 + `2600ms` Fritsch-Carlson 单调三次样条循环与停止缓回）。
- [x] `MochySendIcon`（`ios/App/DesignSystem/Artwork/MochyIcons.swift`）：Phosphor `paper-plane-tilt` Regular，24×24，`1.5pt` 圆角描边。
- [x] `MochyConversationIcon`（`MochyIcons.swift`）：MingCute `chat-1-line`，24×24，`translateY(-0.5)`，`1.5pt` 描边，支持 `filled: false / true`（`eoFill`）。
- [x] `MochyPinIcon`（`MochyIcons.swift`）：24×24 直立大头针，`1.8pt` 描边（对齐 Web `-45°` 扶正形态）。
- [x] 侧栏置顶 `pin-insert`（`360ms`）落钉动效：已在 `MochyPinIcon(animateInsert: true)` 与 `SidebarListView` / `SwipeConversationRowView` 落地以针尖 `(50%, 94%)` 为轴的 `360ms` 落钉形变动画。
- [x] `MochyThinkingBulbIcon` + `ThinkingSparksView`（`MochyIcons.swift` & `ThinkingSparksView.swift`）：`normal` / `auto`（右下手绘 `A` 坐标 `17.75,22 → 20,16.5 → 22.25,22`） / `off`（斜杠）三态灯泡 + 24 颗径向柔光粒子尾迹画布。
- [x] `DeviceOsTagView`（`MochyIcons.swift`）：13pt 填充剪影，精确移植 Apple（Simple Icons CC0）、Windows（四方格）、Linux（企鹅 `eoFill` + 双脚椭圆）三枚品牌剪影与 `fill1` `4pt` 圆角 chip。

#### 品牌与渠道 `BrandMark` 全部 18 枚 SVG 清单（18 枚全部入仓）

- [x] `brand_mochy`（`logo_mochy.svg`）：`tile viewBox="0.78 0.78 98.43 98.43"` | `avatar="-2.20 -2.20 104.40 104.40"` | 底 `oklch(0.1785 0.0041 285.98)` → 深 `--brand-paper` | 前景固定白 `oklch(1 0 0)` | template 已入仓。
- [x] `brand_gpt`（`logo_GPT.svg`）：`tile="-0.65 -0.65 49.31 49.31"` | `avatar="-2.11 -2.11 52.22 52.22"` | 底 `--brand-paper`（白 → `L=0.31` 炭纸）| 前景 `--brand-mono-fg`（浅 `0.196` → 深 `0.968`）| template 已入仓。
- [x] `brand_claude`（`logo_claude2.svg`）：`tile="-0.68 -0.68 49.37 49.37"` | `avatar="-2.14 -2.14 52.29 52.29"` | 底 `--brand-paper` | 前景 `--brand-claude-fg`（浅 `0.6724 0.1308 38.76` → 深 `0.73 0.126 38.76`）| template 已入仓。
- [x] `brand_gemini`（`logo_gemini.svg`）：`tile="1.37 1.37 45.26 45.26"` | `avatar="0.27 0.27 47.46 47.46"` | 底 `--brand-paper` | 原彩（`#3186FF / #08B962 / #F94543 / #FABC12`）| original 已入仓。
- [x] `brand_meta`（`logo_meta.svg`）：`tile="-31.63 -79.91 350.82 350.82"` | `avatar="-42.05 -90.33 371.67 371.67"` | 底 `--brand-paper` | 浅 `#0064E1/#0073EE/#0082FB` → 深 `--icon-meta-0/1/2: #469dff/#62b1ff/#82c4ff` | original 含 `brand_meta_dark.svg` 已入仓。
- [x] `brand_grok`（`logo_grok.svg`）：`tile="0.21 0.24 47.57 47.57"` | `avatar="-5.00 -4.97 57.99 57.99"` | 底 `--brand-paper` | 前景 `--brand-mono-fg` | template 已入仓。
- [x] `brand_deepseek`（`logo_deepseek.svg`）：`tile="-1.34 -1.64 50.68 50.68"` | `avatar="-4.47 -4.77 56.93 56.93"` | 底 `--brand-paper` | 前景 `--brand-deepseek-fg`（浅 `0.5915 0.2202 269.6` → 深 `0.72 0.143 269.6`）| template 已入仓。
- [x] `brand_doubao`（`logo_doubao.svg`）：`tile="0.44 0.21 47.58 47.58"` | `avatar="-0.98 -1.21 50.42 50.42"` | 底 `--brand-paper` | 浅 `#1E37FC`（配 `#37E1BE/#A569FF`）→ 深 `--icon-doubao-blue: #6482ff` | original 含 `brand_doubao_dark.svg` 已入仓。
- [x] `brand_kimi`（`logo_kimi.svg`）：`tile="-0.44 -3.83 27.68 27.68"` | `avatar="-3.32 -6.71 33.43 33.43"` | 底 `oklch(0 0 0)` → 深 `--brand-paper` | 前景固定白 `oklch(1 0 0)` | template 已入仓。
- [x] `brand_xiaomi`（`logo_xiaomi.svg`）：`tile="2.01 2.05 11.91 11.91"` | `avatar="1.37 1.41 13.18 13.18"` | 底固定橙 `oklch(0.6996 0.202 44.44)`（深色保留）| 前景固定白 `oklch(1 0 0)` | template 已入仓。
- [x] `brand_minimax`（`logo_minimax.svg`）：`tile="2.04 2.04 43.92 43.92"` | `avatar="0.74 0.74 46.53 46.53"` | 底 `--brand-paper` | 浅 `#E2167E → #FE603C` → 深 `--icon-minimax-0/1: #fa6ea8 → #ff946e` | original 含 `brand_minimax_dark.svg` 已入仓。
- [x] `brand_qwen`（`logo_qwen.svg`）：`tile="-3.72 -3.52 31.05 31.05"` | `avatar="-4.64 -4.44 32.88 32.88"` | 底 `--brand-paper` | 前景 `--brand-qwen-fg`（浅 `0.4794 0.2946 264.64` → 深 `0.72 0.142 264.64`）| template 已入仓。
- [x] `brand_zhipu`（`logo_zhipuai.svg`）：`tile="-2.59 -2.49 52.98 52.98"` | `avatar="-4.15 -4.05 56.10 56.10"` | 底 `--brand-paper` | 前景 `--brand-zhipu-fg`（浅 `0.5518 0.2465 267.93` → 深 `0.72 0.143 267.93`）| template 已入仓。
- [x] `brand_openrouter`（`logo_channel_openrouter.svg`）：`tile="-125.06 -272.26 1274.13 1274.13"` | `avatar="-201.37 -348.57 1426.74 1426.74"` | 底 `oklch(0.128 0.0125 218.21)` → 深 `--brand-paper` | 前景固定 `oklch(0.9281 0.2299 123.98)` | template 已入仓。
- [x] `brand_aihubmix`（`logo_channel_aihubmix.svg`）：`tile="2.99 3.30 26.78 26.78"` / `avatar="2.20 2.51 28.36 28.36"`，底固定蓝 `oklch(0.5775 0.2255 259.16)`（深色保留），前景固定白 `oklch(1 0 0)` | template 已入仓。
- [x] `brand_bailian`（`logo_channel_bailian.svg`）：`tile="-4.55 -4.22 32.44 32.44"` / `avatar="-5.24 -4.91 33.82 33.82"`，底 `--brand-paper`，浅 `#1C54E3/#7347FF/#0423DA` → 深提亮 `brand_bailian_dark.svg`（`#648eff/#9e7fff/#547cff`）| original 含暗色变体已入仓。
- [x] `brand_siliconflow`（`logo_channel_siliconflow.svg`）：`tile="-5.07 -18.90 63.14 63.14"` / `avatar="-6.90 -20.73 66.80 66.80"`，底 `--brand-paper`，前景 `--brand-siliconflow-fg`（浅 `0.5194 0.2684 288.18` → 深 `0.72 0.153 288.18`）| template 已入仓。
- [x] `brand_xai`（`logo_channel_xai.svg`）：`tile="-2.28 -2.28 28.56 28.56"` / `avatar="-5.33 -5.33 34.65 34.65"`，底 `--brand-paper`，前景 `--brand-mono-fg` | template 已入仓。
- [x] `BrandMarkView` 渠道方砖视口区分（`tile viewBox` vs `avatar data-avatar-viewbox`）：已在 `ModelVendor.tileScale` 与 `BrandMarkView` 接入 18 枚同心精确缩放比（`isTile: true` 紧裁切 `tile` 视口 + 浅色 `0.5pt tokens.line` 边，`isTile: false` 保留 `avatar` 圆框留白）。

#### `ModelIconResolver` 与渠道标识 19 项解析用例

- [x] 解析器 Case 01（`gpt`）：家族词 `gpt/openai/chatgpt/davinci/o`（命中 `gpt-4o`, `o3-pro`, `o4-mini`, `emotion-o1`, `gpt-oss:120b`）。
- [x] 解析器 Case 02（`claude`）：家族词 `claude/anthropic/opus/sonnet/haiku`（命中 `us.anthropic.claude-sonnet-4-5-v1:0`）。
- [x] 解析器 Case 03（`gemini`）：家族词 `gemini/bard/palm`（负向校验：`gemma3:27b`、`google/gemma-3`、`google/imagen-4` 必须返回 `nil`）。
- [x] 解析器 Case 04（`meta`）：家族词 `llama/meta/facebook/codellama/muse`（负向校验：`ollama`、`musepose` 整词不匹配返回 `nil`）。
- [x] 解析器 Case 05（`grok`）：家族词 `grok/xai`（`x.ai/grok-beta` 命中，单独 `x.ai` 返回 `nil`）。
- [x] 解析器 Case 06（`deepseek`）：家族词 `deepseek`（`deep-seek-v3` 不命中）。
- [x] 解析器 Case 07（`doubao`）：家族词 `doubao/bytedance/skylark` + 中文子串 `豆包/字节/云雀`。
- [x] 解析器 Case 08（`kimi`）：家族词 `kimi/moonshot/mooncake` + 中文子串 `月之暗面`。
- [x] 解析器 Case 09（`xiaomi`）：家族词 `mimo/xiaomi` + 中文子串 `小米`。
- [x] 解析器 Case 10（`minimax`）：家族词 `minimax/abab`（`mini-max-m1` 不命中）。
- [x] 解析器 Case 11（`qwen`）：家族词 `qwen/alibaba/tongyi` + 中文子串 `千问/通义/阿里`。
- [x] 解析器 Case 12（`zhipu`）：家族词 `zhipu/glm/chatglm/cogview/codegeex` + 中文子串 `智谱`。
- [x] 解析器 Case 13（`mochy` 官方渠道）：`ModelVendor.mochy` 与 `ChannelIconResolver` 已落地。
- [x] 解析器 Case 14（`openrouter` 渠道预设）：`ModelVendor.openrouter` 与 `ChannelIconResolver` 已落地。
- [x] 解析器 Case 15（`aihubmix` 渠道预设）：`ModelVendor.aihubmix` 与 `ChannelIconResolver` 映射已落地。
- [x] 解析器 Case 16（`siliconflow-cn` 渠道预设）：`ModelVendor.siliconflow` 与 `ChannelIconResolver` 映射已落地。
- [x] 解析器 Case 17（`alibaba-cn` 百炼渠道预设）：`ModelVendor.bailian` 与 `ChannelIconResolver` 映射已落地（独立于模型 `qwen`）。
- [x] 解析器 Case 18（`xai` 平台渠道预设）：`ModelVendor.xai` 与 `ChannelIconResolver` 映射已落地（独立于模型 `grok`）。
- [x] 解析器 Case 19（`nil` 未知模型首字母兜底）：未命中返回 `nil`，由 `ModelAvatarView.initialCircle` 取最后路径段首个字母/数字大写绘于中性圆底（字号为直径 `50%` 粗体、`tokens.ink2`）。

#### `ModelAvatarView` 与 `MochyEmptyWatermarkView`

- [x] `ModelAvatarView` 五档尺寸与空态兜底（`ios/App/DesignSystem/Artwork/ModelAvatarView.swift`）：`list(32)` / `title(28)` / `compact(24)` / `message(20)` / `hero(48)`，空数组用 `MochyConversationIcon`、无模型 Agent 用 `AgentSymbolView`。
- [x] `ModelAvatarView` 2×2 风车群聊几何：格边长 `box * 5/8`，容器圆角 `cell/2`（`10/8.75/7.5/6.25pt`），向心位移 `box * 3/16`（2 人 `dy=0`），顺时针 `zIndex = 1, 2, 4, 3`，`list/hero` Agent 格保留右下角标。
- [x] `ModelAvatarView` `0.85s` 锥形蓝光运行外圈：`TimelineView` `0.85s` 线性旋转 `AngularGradient`（`lampRun` 8 段不透明度 + `lampRunGlow` 3pt 阴影），外环线宽 `2.0pt`（`compact` `1.5pt`），头像按 `26/32`（`19/24`）缩进、Agent 角标反向缩放 `1/scale`，Reduce Motion 静止。
- [x] 侧栏关闭运行光圈时的 `12×12pt` 小转圈弧回退：已由 `PreferencesStore.conversationRunningHalo` 与 `MochyRunningSpinnerArcView`（浅 `--run-ink` / 深 `--lamp-run`）接入侧栏会话行。
- [x] 空屏 `-12°` 水印精确 `0.65` 描边与动态尺寸：已在 `EmptyChatPosterView.swift` 落地按容器尺寸动态计算的 `0.65` 描边水印与高对比度隐藏。

#### Hugeicons `1.5pt` 圆角描边全量图标映射核查

> **规则**（`web/docs/design-system.md` §6）：除 `Send`（Phosphor）与 `MessageSquare`（MingCute）两处既有例外外，其余界面图标均统一对齐 Hugeicons Free Stroke Rounded（24×24、`1.5pt` 圆角描边）。全部 114 枚矢量图标已落地于 `HugeiconsCatalog.swift`（`MochyHugeicon` / `MochyAnimatedCheckIcon` / `MochyCheckSquareIcon`），所有生产视图及 Live Activity 均已完成接入（仅 `MainTabView` 保留 `ImageRenderer` 渲染失败时的兜底符号）：

- [x] **主导航 · 消息 Tab**：`MainTabView` 经 `DockTabIconCache` 渲染 `MochyConversationIcon`（描边/填充）。
- [x] **主导航 · 文件空间 Tab**：`MainTabView` 经 `DockTabIconCache` 渲染 `MochyHugeicon(.cloud)`（描边/填充）。
- [x] **主导航 · 环境 Tab**：`MainTabView` 经 `DockTabIconCache` 渲染 `MochyHugeicon(.server)`（描边/填充）。
- [x] **主导航 · 设置 Tab**：`MainTabView` 经 `DockTabIconCache` 渲染 `MochyHugeicon(.settings)`（描边/填充）。
- [x] **侧栏 · 新建对话**：`SidebarHeaderView` 已接入 `MochyHugeicon(.plus)`。
- [x] **侧栏 · 搜索与清除**：`SidebarHeaderView` 与 `SidebarSections` 已接入 `MochyHugeicon(.search)` / `MochyHugeicon(.xCircle)`。
- [x] **侧栏 · 置顶与取消置顶**：行内与左滑条（`SidebarSwipeChrome`）均已接入 `MochyPinIcon` / `MochyHugeicon(.pinOff)`。
- [x] **侧栏 · 未读与已读**：`SidebarSwipeChrome` 已接入 `MochyHugeicon(.squareUnread)` / `MochyHugeicon(.check)`。
- [x] **侧栏 · 重命名与删除**：`SidebarSwipeChrome` 已接入 `MochyHugeicon(.pencil)` / `MochyHugeicon(.trash2)`。
- [x] **聊天顶栏 · 返回列表**：`ChatHeaderIslandsView` 已接入 `MochyHugeicon(.chevronLeft)`。
- [x] **聊天顶栏 · 会话面板 / 会话地图 / 分享**：`ChatHeaderIslandsView` 与 `SessionCapsuleView` 已接入 `MochyHugeicon(.mapPinned)` / `MochyHugeicon(.share2)` / `SessionCapsuleView` 入口。
- [x] **聊天顶栏 · 离线提示**：`ChatHeaderNoticeView` 已接入 `MochyHugeicon(.wifiOff)`。
- [x] **输入框 · 发送按钮**：`ComposerActionButtonView` 已接入 `MochySendIcon`。
- [x] **输入框 · 停止与继续**：`ComposerActionButtonView` 已接入圆角停止块与 `MochyHugeicon(.play)`。
- [x] **输入框 · 思考三态灯泡与重置**：`ThinkingControlButton` 已接入 `MochyThinkingBulbIcon` 三态与 `MochyHugeicon(.rotateCcw)`。
- [x] **输入框 · 加图 / 拍照 / 生图参数**：`ComposerAttachmentMenuButton` 与 `ImageParamsControlView` 已接入 `MochyHugeicon(.imagePlus)` / `.camera` / `.slidersHorizontal`。
- [x] **输入框 · 队列快发与撤回**：`InboxQueueStripView` 已接入 `MochyHugeicon(.zap)` / `MochyHugeicon(.arrowDownToLine)`。
- [x] **消息区 · 复制与已复制**：`MessageMenuOverlayView` 与代码井已接入 `MochyHugeicon(.copy)` / `MochyAnimatedCheckIcon`。
- [x] **消息区 · 编辑分叉 / 重试 / 分支**：`MessageMenuOverlayView` 与 `AssistantBranchPagerView` 已接入 `MochyHugeicon(.pencil)` / `.rotateCw` / `.gitFork`。
- [x] **消息区 · 回底箭头 / 待回应 / 完成勾**：`BackToBottomButtonView` 已接入 `MochyHugeicon(.chevronDown)` / `.messageQuestion` / `MochyAnimatedCheckIcon`。
- [x] **消息区 · 计划 HUD 计时与脚印**：`TodoChapterRowView` 已接入 `MochyHugeicon(.timer)` / `.footprints`。
- [x] **工具与思考 · 折叠 / 原文 / 报错**：`ToolCallCardView`、`ThinkingCardView` 与 `MochyRunLiveActivity` 已接入 `MochyHugeicon(.chevronRight)` / `.code2` / `.alertCircle` / `.settings2`。
- [x] **文件与环境 · 目录 / 上传 / 终端**：`FileSpace`、`Environments` 与 `DeviceOsTagView` 均已全面接入 `MochyHugeicon(.folder/.folderPlus/.folderUp/.upload/.terminal)` 与 3 枚 OS 剪影。
- [x] **设置页 · 明暗 / 配色 / 安全 / 登出**：`SettingsView`、`ServerConnectView` 与 `ServerConnectCard` 均已全面接入 `MochyHugeicon`。

---

## §4 分册执行清单索引

本总纲将具体页面的像素规格、交互状态机、接口契约与验收清单拆分至以下 4 本并行分册（位于 `docs/ios-ui-spec/` 目录下）。所有分册必须无条件遵守本文档 §0 治理原则、§1 四层架构、§2 原生特化台账与 §3 资产基线。

| 分册 | 文档路径 | 负责域与核心交付 | 与本总纲的衔接重点 |
| --- | --- | --- | --- |
| **分册 01** | [01-navigation-and-sidebar.md](ios-ui-spec/01-navigation-and-sidebar.md) | 能力门控四标签 `MainTabView`、冷启动恢复与缓存优先鉴权、侧栏顶栏（含单服务器隐藏切换胶囊）、搜索框与曾用名命中、置顶底板与 `pin-insert`、日期分桶、分支折叠行、`SwipeConversationRow` 左滑惯性投射（`99ms`）与长按菜单。 | 落地 `IOS-NATIVE-R1-01`、`R2-01`、`R2-06`；修复单服务器切换胶囊与缺失的 `文件空间`/`环境` 标签。 |
| **分册 02** | [02-chat-header-panel-and-map.md](ios-ui-spec/02-chat-header-panel-and-map.md) | 聊天页顶部 `44pt` 悬浮玻璃岛、语义提示胶囊 `ChatHeaderNotice`、会话面板（`SessionPanel`：模型/预设/环境/记忆/上下文压缩 `CompactSymbolView`）、全屏会话树地图（`ConversationMap` + 写字指针 + 小地图）、分支切换与全屏移动端工作区栈（`FilePreviewPane` / `ToolSourcePane` / `ContainerTerminalPane`）。 | 落地 `IOS-NATIVE-R1-02`、`R1-04`、`R2-01`；补齐 `CompactSymbolView` 与 Layer 3 工作区栈 LIFO 返回。 |
| **分册 03** | [03-chat-transcript-and-composer.md](ios-ui-spec/03-chat-transcript-and-composer.md) | 消息滚动区（`24pt` 底部溶出遮罩、时间分隔与署名合并、尾角 `pop` 入场、黏底 `48pt` 吸附、`BackToBottomButton` 水滴形变）、用户/AI 气泡与 Markdown/表格/代码井、图片 `240pt/80%` 方框与 3+ 叠摞展开动效、长按 `400ms` 按压下沉与 `MessageMenu`、工具卡（`2×8pt` 刻度、翻牌计数、内层折叠、`AskUserQuestion`、计划 HUD）、`RunTrouble`、以及底部 `.workspace-raised` 输入框（`ResponderPill`、`ThinkingControl` + 火花、`ImageParamsControl`、排队条、发送保活键盘）。 | 落地 `IOS-NATIVE-R1-03`、`R1-04`、`R2-02`、`R2-03`、`R2-07`、`R2-08`；补齐气泡 `ink-3 -> ink-2` 作用域与空屏水印 `0.65` 描边。 |
| **分册 04** | [04-files-environments-settings-and-live.md](ios-ui-spec/04-files-environments-settings-and-live.md) | `文件空间`（满屏玻璃目录树、会话目录双行 UUID 中间省略、文件上传/新建/原生预览与 `PDFKit`）、`环境`（容器工作区 + 本机/已配对电脑、`DeviceOsTag`、配对流程、设备文件与远程终端）、`设置`（账户头、多服务器管理、外观明暗 + `clear`/`classic` + 9 色预设 + 阴影开关、触感与微音效、推送、渠道/模型/预设/记忆/用量/管理员设置页）及 `MochyRunLiveActivity` + APNs 后台推送。 | 落地 `IOS-NATIVE-R2-04`、`R2-05`、`R2-06`、`R2-07`；补齐 `clear/classic`、`MochySwitchView(.small)`、4 枚渠道品牌 SVG 与 `MochyLiveActivity` 字体注册。 |

### 跨分册验收门禁约定

1. 任何涉及共享资产（字体、OKLCH 令牌、材质、弹簧、触感/音效、矢量符号、品牌 SVG、Hugeicons）的新增或修改，必须先更新本总纲 §3 并将对应 `[ ]` 勾选为 `[x]`，再同步合入对应分册与代码。
2. 任何拟新增的 iOS 原生特化（超出 `IOS-NATIVE-R1-01..05` 与 `IOS-NATIVE-R2-01..12`）必须先经评审写入本总纲 §2 台账，禁止在代码或分册中擅自偏离 `WEB-PIXEL-PARITY`。
