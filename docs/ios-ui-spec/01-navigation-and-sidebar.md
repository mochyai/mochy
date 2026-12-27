# 01 — 导航架构、首次连接与「消息」侧栏 UI/UX 规范与审计清单

> 适用代码基线：iOS 分支 `feat/ios-app-v1`（合并提交 `c719d1ea`）与同仓库 `web/` 线上基线。  
> 本文档面向严格落地执行编写：每一条清单项都给出可直接照着实现的容器层级、精确几何尺寸（`pt`）、圆角、材质与阴影 token、字号与墨色阶梯、图标、中文文案、HTTP/SSE 接口与载荷、Store 绑定、全状态矩阵、手势物理、弹簧与触觉反馈，以及对照当前 `ios/` 代码的逐项核查结果。

## 分类口径与通用 12 态基线

- **`WEB-PIXEL-PARITY`**：默认准则。布局、几何、色彩、无边框/边框规则、控件尺寸、交互逻辑与中文文案必须与 `web/` 逐像素一致。严禁使用 SwiftUI 原生 `Form`、`.insetGrouped` `List` 或大号 `UISwitch`。
- **`IOS-NATIVE-R1`**：仅限 iOS 26 HIG Liquid Glass 悬浮外框（底部导航 Dock、聊天悬浮顶栏、悬浮弹层材质壳），内部排版、色彩、信息架构仍遵守 `WEB-PIXEL-PARITY`。
- **`IOS-NATIVE-R2`**：仅限 Web 无法实现的原生硬件/系统能力（必须附 1 行理由）：`ASWebAuthenticationSession` OAuth2 PKCE + Keychain、多服务器切换、系统边缘侧滑 `InteractivePopGesture`、`TactileEngine` 触觉与 `.ambient` 微音效、`.scrollDismissesKeyboard(.interactively)`。

除非单项另有覆写，所有组件均须遵守以下 **通用 5 项环境外观态**：
- **`light-clear`（默认浅色通透）**：画布 `canvas L=0.948` 随预设微着色，三束窗口光叠加（Key `0.88` / Ambient `0.50` / Shade `0.15`），玻璃底板 `plate` `alpha=0.60`，墨色 `ink 0.265` / `ink2 0.45` / `ink3 0.53`。
- **`light-classic`（浅色经典纯白）**：画布转中性纯白系（零色相着色、减弱三光增益），表面保持高对比清晰边界，墨色全阶满足 `>= 4.5:1`。
- **`dark`（深色）**：画布 `L=0.158`，玻璃底板 `L=0.215 alpha=0.72`，`fill1 alpha=0.06` / `fill2 alpha=0.09`，墨色 `ink 0.938` / `ink2 0.78` / `ink3 0.70`。
- **`reducedMotion`**：所有 `MochyMotion` 弹簧（`pop`/`layout`/`fade`/`stream`）、微移淡入、旋转器帧动画与 `pin-insert` 关键帧全部降级为瞬时状态切换（`animation = nil`）或静止帧（旋转器停在 `45°`）。
- **`reducedTransparency`**：`MochyWindowCanvas` 退化为纯色 `tokens.canvas`；所有玻璃层（`plate`/`popover`/`island`/Liquid Glass）退化为不透明 `tokens.plateSolid` 或 `tokens.raisedSolid`，去掉模糊滤镜并保留 1pt 高光边框或描边。

---

## §1 首次连接、多服务器与 PKCE 登录（Onboarding & Sign-In）

### `NAV-01` 连接页画布、`-12°` 水印与 Hero 标题区

- [x] **`NAV-01` 连接页画布、`-12°` 水印与 Hero 标题区** — 已 100% 对齐当前 `ios/` 基线
- **Web 参考**：`web/src/layout/LoginLayout.vue`、`web/docs/behavior/navigation.md` §4
- **iOS 现状文件**：`ios/App/Features/Onboarding/ServerConnectView.swift`
- **分类**：`IOS-NATIVE-R2`（理由：原生自托管多服务器接入入口，替代浏览器同源 Cookie 登录页，同时保留 Mochy 品牌视觉体系）
- **现状核查**：已 100% 实现。`MochyWindowCanvas` 铺底 + 右下 `AgentSymbolView(size: 220, state: .rest, strokeScale: 0.45)` `-12°` 水印（`tokens.watermark`，`offset(x: 36, y: 28)`）+ Hero 区 `56×56pt` `BrandMarkView(vendor: .mochy, isTile: true)`（`cornerRadius: 14` + `.mochyElevation(.card)`）+ 标题（主入口 `"连接 Mochy"` / Sheet `"添加服务器"`，`MochyFont.displayXL`，`tokens.ink`）+ 副标题 `"离开电脑，也能掌控 Agent"`（`MochyFont.body`，`tokens.ink2`）。内容列最大宽 `480pt`，水平内边距 `20pt`，顶部间距全屏 `44pt` / Sheet `16pt`，底部 `40pt`。Sheet 模式顶栏右侧为 `MochyButtonStyle(.ghost, size: .sm)` 的 `"取消"` 按钮。
- **API / Store 绑定**：绑定 `AppContainer.sessionStore.state`（`.unconfigured` / `.signedOut(profile, reason)`）；`.onAppear` 在 `.signedOut` 时自动回填 `profile.origin.absoluteString`、`profile.name` 与 `reason`。
- **全状态矩阵**：
  - `loading`：不阻断整页渲染，加载态由卡片内部按钮呈现。
  - `empty`：首次安装未配置任何服务器，隐藏「已保存的服务器」分组。
  - `default`：居中单列可滚动表单，`.scrollDismissesKeyboard(.interactively)`。
  - `selected/active`：Sheet 模式下隐藏系统导航栏，使用 `MochyPageHeader`。
  - `streaming/busy`：不适用（认证态见 `NAV-02`）。
  - `error`：`signedOut.reason` 透传到卡片内联错误区。
  - `disabled`：无。
  - 外观/无障碍：遵循通用 5 态（`light-clear`/`light-classic`/`dark`/`reducedMotion`/`reducedTransparency`）。
- **手势 / 动画 / 触觉**：支持 `.scrollDismissesKeyboard(.interactively)` 交互式收起键盘；水印 `allowsHitTesting(false)` 且 `accessibilityHidden(true)`。

---

### `NAV-02` `ServerConnectCard` 能力探测与 OAuth2 PKCE S256 登录流

- [x] **`NAV-02` `ServerConnectCard` 能力探测与 OAuth2 PKCE S256 登录流** — 已 100% 对齐当前 `ios/` 基线
- **Web 参考**：`web/src/layout/LoginLayout.vue`、`web/src/assets/styles/utilities/custom-utilities.css`（`.surface-input`）
- **iOS 现状文件**：`ios/App/Shared/ServerConnect/ServerConnectCard.swift`、`ios/App/Features/Onboarding/ServerConnectView.swift`、`ios/Packages/MochyCore/Sources/MochyCore/Stores/AppSessionStore.swift`、`ios/Packages/MochyCore/Sources/MochyCore/Domain/Auth/PKCE.swift`
- **分类**：`IOS-NATIVE-R2`（理由：调用系统 `ASWebAuthenticationSession` 完成 OAuth2 Authorization Code + PKCE S256 授权并回跳 `mochy://auth/callback`，令牌写入 iOS Keychain）
- **现状核查**：已 100% 实现。
  - 容器：`MochyWorkspacePlate(cornerRadius: 20)`，内边距 `20pt`，垂直项距 `16pt`。
  - 官方一键区（仅当 Info.plist 注入非空 `MochyDefaultServerURL` 时展示）：全宽 `lg` 主按钮 `"连接官方服务"`（`bolt.shield.fill` `14pt`，`MochyButtonStyle(.primary, size: .lg, fullWidth: true)`）+ `0.5pt tokens.line` 分隔线 + `"或连接自部署服务器"`（`MochyFont.caption`，`tokens.ink3`）。
  - 输入区：`MochySurfaceInputWell`（`fill1` 静止 → `field` + `1.5pt mark` 聚焦，错误时 `danger` 描边）：
    - `"服务器地址"`（placeholder `"https://mochy.example.com"`，`.keyboardType(.URL)`，`.submitLabel(.go)` 回车直接探测，`accessibilityIdentifier: "serverConnect.urlField"`）。
    - `"备注名称（可选）"`（`.submitLabel(.done)`，`accessibilityIdentifier: "serverConnect.nameField"`）。
    - 探测按钮：全宽 `lg` 静默按钮（`MochyButtonStyle(.quiet, size: .lg, fullWidth: true)`），空闲 `"探测服务器"`（`antenna.radiowaves.left.and.right`），探测中 `ProgressView(.small)` + `"正在探测服务…"`。
  - 探测成功能力卡片：`cornerRadius: 12`、`fill1`、`padding: 12pt`，左侧 `8pt` `StatusLampView(kind: .ok)` + 域名（`MochyFont.bodyMedium`）+ `"形态：\(单机服务|云端多实例|桌面端) · 鉴权：\(单密码|OIDC|本地)"`（`MochyFont.caption`, `ink2`）+ 条件性 `MochyBadgeView("推送", tone: .accent)`；下方主按钮 `"使用浏览器安全登录"`（`person.badge.key.fill`）。
- **API / Store 绑定**：
  - `GET {origin}/api/capabilities` → 解析 `DeploymentCapabilities { form, identity, sandboxes, web_search, blob_public_url, cloud_space, memory, push, machines_enabled }`。
  - PKCE 授权：`ASWebAuthenticationSession(url: authorizeURL, callbackURLScheme: "mochy")`，`prefersEphemeralWebBrowserSession = false`。
  - 换票：`POST {origin}/api/auth/token`，JSON `{ grant_type: "authorization_code", code, code_verifier, redirect_uri, client_id }` → `{ access_token, token_type, expires_in }`。
  - 校验身份：`GET {origin}/api/auth/userinfo`（`Authorization: Bearer <token>`）→ `UserInfo { sub, email, email_verified, name, is_admin }`。
  - 令牌持久化：`KeychainCredentialStore.saveToken(_:for:)`；服务器配置落盘 `UserDefaults`（`mochy.ios.servers.v1`、`mochy.ios.activeServerID.v1`）。
- **全状态矩阵**：
  - `loading`：`isProbing` 显示 `"正在探测服务…"`；`isAuthenticating` 主按钮显示旋转 `ProgressView`，禁止重复点击。
  - `empty`：`serverInput` 仅空白字符时禁用 `"探测服务器"` 按钮。
  - `default`：仅展示地址/备注输入与探测按钮。
  - `selected/active`：探测成功后展示能力徽章块与 `"使用浏览器安全登录"` 主按钮。
  - `streaming/busy`：登录或探测期间所有提交按钮置 `disabled`。
  - `error`：用户取消 `ASWebAuthenticationSessionError.canceledLogin` 保持静默不弹错；其它错误展示 `dangerSoft` 圆角 `12pt` 内联错误框。
  - `disabled`：遵循 `.ms-btn` 禁用语义（主按钮转 `fill2` + `ink3`，静默按钮降透明度 `0.4`）。
  - 外观/无障碍：遵循通用 5 态。
- **手势 / 动画 / 触觉**：探测成功触发 `tactile.modeToggle()`；登录成功触发 `tactile.runEnded(succeeded: true)`；失败触发 `tactile.runEnded(succeeded: false)`。

---

### `NAV-03` 本地桌面模式（`identity == "local"`）阻断提示与内联错误条

- [x] **`NAV-03` 本地桌面模式（`identity == "local"`）阻断提示与内联错误条** — 已 100% 对齐当前 `ios/` 基线
- **Web 参考**：`web/docs/behavior/navigation.md` §4
- **iOS 现状文件**：`ios/App/Shared/ServerConnect/ServerConnectCard.swift`
- **分类**：`IOS-NATIVE-R2`（理由：引导用户区分桌面本地回环实例与可远程登录的单机/云端实例）
- **现状核查**：已 100% 实现。当 `probeServer` 读到 `caps.identity == "local"` 时抛出 `ServerConnectError.localModeUnsupported`，展示 `cornerRadius: 12`、`tokens.warnSoft`、`padding: 14pt` 告警块：
  - 标题行：`desktopcomputer.trianglebadge.exclamationmark`（`14pt medium`）+ `"该服务运行在本地桌面模式（local）"`（`MochyFont.bodyMedium`，`tokens.warnInk`）。
  - 正文：`"桌面版仅监听本机回环地址，未开启远程鉴权。请在单机或云端服务器启用内置密码（builtin）或 OIDC 登录后再从 iPhone 连接。"`（`MochyFont.caption`，`tokens.ink2`）。
  - `accessibilityIdentifier: "serverConnect.localModeNotice"`；触发时隐藏常规 `inlineErrorNotice`。
- **API / Store 绑定**：`AppSessionStore.probeServer(_:)`。
- **全状态矩阵**：`default`（隐藏）、`error`（`isLocalModeBlocked == true` 显示告警块；其他网络/HTTP 错误显示 `dangerSoft` 错误条）、`light-clear`/`light-classic`/`dark` 保证 `warnInk`/`dangerInk` 在对应 `-soft` 背景上对比度 `>= 4.5:1`、`reducedMotion`/`reducedTransparency` 静态显隐。
- **手势 / 动画 / 触觉**：阻断时触发 `tactile.runEnded(succeeded: false)`。

---

### `NAV-04` 已保存服务器列表、多服务器切换与后台身份校验

- [x] **`NAV-04` 已保存服务器列表、多服务器切换与后台身份校验** — 已对齐完成（`MochyApp.swift` 缓存 `.ready` 态并行启动不阻塞 `/userinfo`；`CapabilitiesStore` 按 origin 持久化 `lastKnownCapabilities`）
- **Web 参考**：`web/docs/behavior/navigation.md` §4（普通导航有缓存身份不等网络，只有 401 才算没登录；网络/超时重试 2 次间隔 `400ms`）
- **iOS 现状文件**：`ios/App/Features/Onboarding/ServerConnectView.swift`、`ios/Packages/MochyCore/Sources/MochyCore/Stores/AppSessionStore.swift`、`ios/App/AppContainer.swift`
- **分类**：`IOS-NATIVE-R2`（理由：多自托管实例管理与原生 Keychain 凭证隔离）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **API / Store 绑定**：`GET /api/auth/userinfo`（2 次网络重试 × `400ms`）、`GET /api/capabilities`、`POST /api/auth/logout`（登出时最佳努力调用）。
- **全状态矩阵**：`loading`（后台静默校验不锁 UI）、`empty`（`servers.isEmpty` 隐藏分组）、`default`（列出所有已保存服务器）、`selected/active`（当前服务器显示选中底色与 `checkmark`）、`error`（仅 `401` 切 `.signedOut` 并携带 `"登录已失效，请重新登录"`；网络错误沿用缓存身份）、`disabled`/`light-clear`/`light-classic`/`dark`/`reducedMotion`/`reducedTransparency` 遵循通用基线。
- **手势 / 动画 / 触觉**：点选服务器触发 `tactile.branchSwitchTick()`，Sheet 模式下切服完成后自动 `dismiss()`。

---

## §2 底部导航栏、能力门控与路由状态（Navigation Dock & App-Wide Shell）

### `NAV-05` 4 个能力门控一级导航（Compact 底部 Liquid Glass TabBar / Regular Scheme A Liquid Glass 导航胶囊）

- [x] **`NAV-05` 4 个能力门控一级导航（`消息` / `文件空间` / `环境` / `设置`）** — 已对齐完成（Compact 为 4 项能力门控 Liquid Glass `TabView`，Regular 为 Scheme A 顶置分段胶囊 + 折叠紧凑胶囊，彻底移除桌面式左侧竖向导航轨 + 前台/断网重连刷新 + 自动降级回落）
- **Web 参考**：`web/src/components/chat/SidebarNavBar.vue`、`web/src/layout/useSidebarCapabilities.ts`、`web/src/shared/stores/capabilitiesStore.ts`、`web/docs/behavior/sessions.md` §5
- **iOS 现状文件**：`ios/App/MainTabView.swift`、`ios/App/AppContainer.swift`、`ios/App/RegularWorkspaceShellView.swift`、`ios/App/RegularGlassNavBarsView.swift`、`ios/App/Shared/Navigation/RegularMasterDetailContainer.swift`
- **分类**：`IOS-NATIVE-R1`（`Compact` 档位用 iOS 26 原生 Liquid Glass `TabView` 底部导航 Dock；`Regular Medium` / `Regular Expanded` 档位采用 Scheme A 顶置 Liquid Glass 导航胶囊替代桌面式左侧竖向导航轨；Tab 数量、顺序、文案与能力门控逻辑严格遵守 `WEB-PIXEL-PARITY`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **目标规范（GPT-3.5 可直接执行）**：
  - `AppDockTab` 枚举必须为 4 项：
    1. `case chat`：标题 `"消息"`（Regular 分段胶囊短标签 `"消息"`），图标 `MessageSquare`（SF Symbol 对齐 `bubble.left.and.bubble.right` / 自定义 1.5pt 圆角线框，选中态实心），**常显**。
    2. `case cloudSpace`：标题 `"文件空间"`（Regular 分段胶囊短标签 `"空间"`），图标 `Cloud`（`cloud` / `cloud.fill`），仅当 `capabilities.cloudSpace == true` 时显示。
    3. `case environments`：标题 `"环境"`（Regular 分段胶囊短标签 `"环境"`），图标 `Server`（`server.rack`），仅当 `!capabilities.sandboxes.isEmpty || capabilities.machinesEnabled` 时显示。
    4. `case settings`：标题 `"设置"`（Regular 分段胶囊短标签 `"设置"`），图标 `Settings`（`gearshape` / `gearshape.fill`），**常显**，永远排在最右侧。
  - 自适应外壳（严禁按 `userInterfaceIdiom == .pad` 或写死 `768pt` 切换）：
    - **Compact**（`!regular || width < 560pt || height < 480pt`，含 iPhone、iPhone Duo 外屏 `466×678pt`/`678×466pt`、短屏横屏 `height < 480pt` 强留 Compact、iPad Slide Over / 1/3 Split View）：采用 iOS 26 原生 `TabView(selection: tabSelection)`（经 `tabSelection` 绑定 `router.activeTab`）Liquid Glass 浮岛 Dock，`.tint(tokens.accentInk)`；参考 Web `SidebarNavBar.vue` 语义：当前 Tab 使用中性选中胶囊底 + `tokens.accentInk` 实心图标与 `11pt medium` 标签；未选中项 `tokens.ink2` 线框图标与 `11pt regular` 标签。
    - **Regular Medium / Expanded**（`regular && width >= 560pt && height >= 480pt`，含 iPhone Duo 7.6" 展开内屏 `669×951pt`/`951×669pt`、iPad mini、iPad 11"/13" 及 1/2、2/3 Split View）：采用 **Scheme A Regular Liquid Glass 导航胶囊**（彻底移除桌面式左侧竖向导航轨）+ **全部 4 个 Regular 目的地（消息 / 文件空间 / 环境 / 设置）均支持按标签页独立折叠的主列**（`<760pt` 宽 `256pt`、`<1100pt` 宽 `284pt`、`>=1100pt` 宽 `308pt`；`<700pt` 倾向覆层抽屉，支持 `⌘⇧S` 与胶囊按钮切换）+ 刻意采用显式 `RoundedRectangle(cornerRadius: 20, style: .continuous)` 与对称 `8pt` 外壳边距的 `MochyWorkspacePlate` 详情主板（经 `mochyRegularBottomSafeInset` 从容器底部安全区扣除该 `8pt` 外边距并在内部滚动内容与页脚中预留剩余底部安全区，保持 `20pt`/`20dp` 跨端设计令牌一致并在 iPadOS 26/27 约 `28pt` 窗口圆角与缩放弧内实现 `28 - 8 = 20pt` 同心贴合）：
      - **主列可见态（停靠或 `<700pt` 覆层抽屉）**：`RegularMasterDetailContainer` 在主列顶部统一渲染 `44pt` 高 Liquid Glass 分段导航条（`padding: top 8, horizontal 12, bottom 6`，与详情顶栏 `y = 8pt` 齐平）：左侧为弹性 `44pt` Liquid Glass 分段胶囊（`4pt` 内边距，`popover` 玻璃 + 镜面高光 + `elev1`），选中项为 `36pt` 同心胶囊（`tokens.selectedSurface` + `elev0`）配 `17pt` 实心图标与两字短标签（`消息`/`空间`/`环境`/`设置`，`tokens.accentInk`），未选项为 `18pt` 线框图标（`tokens.ink2`，`消息` 含未读时加 `6pt` `tokens.accent` 圆点）；右侧配同材质 `38pt` 视觉圆（`44×44pt` 热区）`PanelLeft` 折叠按钮。四个目的地在 `isRegularShell` 下均省略主列内冗余的页面大标题。
      - **主列折叠态（或 `<700pt` 覆层收起态）**：全部 4 个目的地详情顶栏左上内联渲染紧凑 `~84×44pt` Liquid Glass 导航胶囊（`island` 玻璃胶囊：左 `42×44pt` `PanelLeft` 展开按钮 + 中 `1×18pt` `tokens.line` 竖向分隔线 + 右 `42×44pt` 当前目的地实心图标与轻量下拉菜单，支持 1 键切换全部能力门控目的地并走脏设置离开确认守卫）；聊天详情页主列停靠可见时隐藏标题胶囊内冗余 `PanelLeft` 按钮，折叠态则将该紧凑导航胶囊内联排在标题胶囊左侧同一 `GlassEffectContainer` 行内绝不重叠。
      - 外接键盘支持 `⌘1..4` 切目的地、`⌘,` 打开设置、`⌘⇧S` 在全部 4 个 Regular 目的地按标签页独立折叠/展开主列、`⌘N` 新建对话、`⌘F` 聚焦搜索。
  - 能力降级监听：若当前 `router.activeTab` 对应的能力变为不可用（如切到另一台未开 `cloudSpace` 或未开 `sandboxes/machines` 的服务器），自动 `router.activeTab = .chat`。
  - 刷新时机（对齐 `useSidebarCapabilities.ts`）：App 启动、回到前台（`scenePhase == .active`）、网络恢复（`NWPathMonitor` 变为 `.satisfied`）时，若本源站尚未成功加载过能力（`!capabilitiesLoaded`），重新请求 `GET /api/capabilities`；成功后写入按 `origin` 隔离的 `lastKnownCapabilities` 缓存，防止冷启动 Tab 闪现或跳动。
  - 显隐规则：进入聊天详情页或全屏工作区覆盖层（文件预览、工具原文、容器终端、会话地图）时，经 `.toolbar(.hidden, for: .tabBar)` 自动隐藏底部 Dock；返回各 Tab 根列表时显现。
- **API / Store 绑定**：`GET /api/capabilities` → `AppSessionStore.activeCapabilities` + `UserDefaults` `mochy.ios.capabilities.<origin>.v1`。
- **全状态矩阵**：`loading`（使用 `lastKnownCapabilities` 决定初始 Tab；首次未知源站先仅显 `消息` + `设置` 不闪动）、`empty`/`default`/`selected/active`（选中项 `accentInk` + 实心图标）、`error`（能力拉取失败保留已缓存 Tab 不抛错）、`disabled`（不适用）、`light-clear`/`light-classic`/`dark`/`reducedMotion`/`reducedTransparency`（Liquid Glass 自动适配并在降低透明度时退化为不透明 `raisedSolid` 底胶囊）。
- **手势 / 动画 / 触觉**：切换 Tab 触发 `tactile.branchSwitchTick()`；二次点击当前已激活的根 Tab（如消息页在列表中部）可平滑滚回列表顶部。

---

### `NAV-06` 每 Tab 独立导航记忆（Per-Tab Navigation Memory）

- [x] **`NAV-06` 每 Tab 独立导航记忆（Per-Tab Navigation Memory）** — 已对齐完成（`AppNavigationRouter.swift` 维护 4 Tab 独立 `NavigationPath`、目录/预览/环境子标签/设置分区记忆及跨 Tab 深链与引用路由）
- **Web 参考**：`web/docs/behavior/navigation.md` §1（「主导航记住各自上次打开的位置」）、`web/src/layout/ChatLayout.vue`（`fileSelection`、`environmentTab`、`environmentFile`、`useDestinationNav`）
- **iOS 现状文件**：`ios/App/Shared/Navigation/AppNavigationRouter.swift`、`ios/App/AppContainer.swift`、`ios/App/MainTabView.swift`
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **目标规范**：
  - 在 `AppNavigationRouter` 中为 4 个 Tab 各自维护独立路径与选中记忆：
    - `chatPath: [ChatRoute]`（记住原会话或草稿；以及聊天附件预览栈独立保留）
    - `cloudSpacePath: [CloudSpaceRoute]` + `lastCloudDirectory: String` + `fileSpacePreviewFile: PreviewFile?`（切回时重新加载预览内容，关闭预览或返回上级后以新位置为准）
    - `selectedEnvironmentId: String` + `environmentWorkTabByEnvId: [String: String]`（`files` / `terminal` / `previews`）+ `environmentPreviewFile: PreviewFile?`
    - `settingsPath: [SettingsRoute]`（记住上次设置分区与下钻页；Regular 模式下维护 `selectedSettingsSection` 并将子路由保存在 `settingsPath`）
    - 跨档连续性（`syncLayoutMode(isRegularShell:lastOpenedBranchId:)`）：在 Compact ↔ Regular（含 iPhone Duo 折叠/展开与 iPad 窗口缩放）切换时，无损保留当前会话/草稿、待发上传、设置分区与子路由、`selectedEnvironmentId` 与 `collapsedMasterTabs`。
  - 规则：仅记住成功到达的页面；深链（如 `mochy://branch/{id}`）或显式跨 Tab 动作（如从文件预览点「引用到对话」、从会话面板点「管理 Agent/模型」）优先覆盖目标 Tab 路径；一次性操作（如设备配对弹窗 `PairDeviceModal`）永不重放；切换账号或切换服务器时清空所有 4 个 Tab 的路径记忆。
- **API / Store 绑定**：内存态保存在 `AppContainer`（单次进程会话内生效，冷启动按 `NAV-07` 规则恢复）。
- **全状态矩阵**：`default`/`selected/active` 保持各栈独立状态；切回含已记预览的 Tab 时若资源失效显示预览错误态而非崩溃。
- **手势 / 动画 / 触觉**：Tab 间切换瞬时保留栈位置，不重播子页 push 动画。

---

### `NAV-07` 冷启动上次会话恢复与本地历史缓存对账

- [x] **`NAV-07` 冷启动上次会话恢复与本地历史缓存对账** — 已对齐完成（`MainTabView.swift` 首帧无动画同步恢复 `lastOpenedBranchId`，退回列表与开新草稿即清除记录）
- **Web 参考**：`web/docs/behavior/navigation.md` §3（「冷启动直接打开上次开着的会话，列表垫在它下面」「上次会话的历史先从本地缓存画出来，再强制刷新对账」「只有条目自己的分支 404 才从列表删掉」）
- **iOS 现状文件**：`ios/App/AppContainer.swift`（`onAuthStateUpdated`、`openBranch`）、`ios/Packages/MochyCore/Sources/MochyCore/Stores/{ConversationListStore,ChatSessionStore}.swift`、`ios/Packages/MochyCore/Sources/MochyCore/Persistence/LastConversationCache.swift`
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **API / Store 绑定**：
  - 本地缓存：`LastConversationCache`（单账号单分支，超 `1,000,000` 字符不缓存），先渲染缓存再 `GET /api/branches/{id}/messages` 原地对账，网络失败保留缓存画面。
  - `ConversationListStore.lastOpenedBranchId` 存储键 `mochy.ios.lastBranch.<serverID>.<sub>.v1`。
- **全状态矩阵**：`loading`（无缓存时居中 `ProgressView`；有缓存时直接渲染消息、无全屏遮罩）、`empty`（无上次会话停在消息列表）、`error`（网络失败留缓存；404 删条退回列表；403 显示无权访问）、外观与无障碍遵循通用 5 态。
- **手势 / 动画 / 触觉**：冷启动同步写入 `chatPath` 时禁播 push 动画（`Transaction(animation: nil)`），使首帧直接落地会话且边缘侧滑返回直接落到消息列表。

---

### `NAV-08` 系统边缘侧滑返回（`instantBack`）与无重复转场

- [x] **`NAV-08` 系统边缘侧滑返回（`instantBack`）与无重复转场** — 已 100% 对齐当前 `ios/` 基线
- **Web 参考**：`web/docs/behavior/navigation.md` §2（`useNativeTraversal`、`instantBack`）、`web/src/layout/ChatLayout.vue`
- **iOS 现状文件**：`ios/App/Features/Chat/ChatTranscriptScrollView.swift`（`InteractivePopGestureEnabler`）、`ios/App/Features/Chat/ChatView.swift`
- **分类**：`IOS-NATIVE-R2`（理由：原生 `UINavigationController.interactivePopGestureRecognizer` 提供 120Hz 跟手边缘侧滑与取消回弹，无需 WebKit 快照防抖 hack）
- **现状核查**：已 100% 实现。Compact 档位全屏推入 `ChatView` 并隐藏系统导航栏后，通过 `InteractivePopGestureEnabler` 保持 `interactivePopGestureRecognizer` 启用，返回列表时列表项不重播错开入场动画，无闪屏或双转场。Regular 档位中主列与详情主板并排呈现（或 `<700pt` 覆层展开），不触发整页 pop 切换。
- **API / Store 绑定**：离开 `ChatView` 时 `chatPath` 出栈，需联动 `NAV-07` 清空 `lastOpenedBranchId` 并停止非必要的页面级监听（活动流继续在列表层运行）。
- **全状态矩阵**：所有外观态及 `reducedMotion` 由 UIKit 原生导航转场自动处理；当会话地图或全屏覆盖层打开时，优先拦截返回关闭覆盖层而非 pop 整个会话。
- **手势 / 动画 / 触觉**：左边缘右滑跟手进度驱动，过半或高速轻扫完成 pop，中途松手弹性取消。

---

### `NAV-09` 全局主题、浅色风格、阴影开关与列表偏好绑定

- [x] **`NAV-09` 全局主题、浅色风格、阴影开关与列表偏好绑定** — 已对齐完成（`MochyApp.swift` 全局注入 `preferencesStore.theme` / `accentPreset` / `lightStyle` / `showShadow`，侧栏实时绑定列表与光环偏好）
- **Web 参考**：`web/src/shared/stores/preferenceStore.ts`、`web/src/assets/styles/utilities/custom-utilities.css`（`.no-shadow`）、`web/src/shared/theme/palette.ts`
- **iOS 现状文件**：`ios/App/DesignSystem/Core/MochyPalette.swift`、`ios/App/DesignSystem/Components/MochyMaterials.swift`、`ios/App/MochyApp.swift`
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **API / Store 绑定**：本地偏好全部存于 `UserDefaults`（`mochy.pref.*`），由唯一真相源 `@Observable PreferencesStore` 管理并由 `MochyApp` 派生 `MochyTokens` 注入 SwiftUI `Environment`。服务端偏好（`memory`/`capture`/`model`）走 `GET/PATCH /api/preferences`，并通过活动流 `pref-changed` 事件实时重拉。
- **全状态矩阵**：完整覆盖 `light-clear` / `light-classic` / `dark` × `showShadow: true/false` × `reducedMotion` / `reducedTransparency` 组合。
- **手势 / 动画 / 触觉**：切换预设/主题/开关即时重绘全应用 tokens，无闪烁。

---

## §3 「消息」侧栏顶栏、同步状态与搜索（Sidebar Header, Feed & Search）

### `SB-01` 侧栏顶栏容器与标题排版

- [x] **`SB-01` 侧栏顶栏容器与标题排版** — 已对齐完成（`SidebarHeaderView.swift` `52pt` 动作带 + `MochyFont.displayXL` + `12pt` 间距）
- **Web 参考**：`web/src/components/chat/ChatSidebar.vue`（`.sidebar-header`、`.sidebar-header-actions`、`.sidebar-heading`）
- **iOS 现状文件**：`ios/App/Features/Sidebar/SidebarHeaderView.swift`
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **布局与几何**（`Compact` 档位保留完整标题行；`Regular` 档位主列宽按容器宽度动态取 `256pt` (`<760pt`) / `284pt` (`<1100pt`) / `308pt` (`>=1100pt`)，`width < 700pt` 时倾向覆层展开，因上方已有 Scheme A Liquid Glass 分段导航胶囊展示 `"消息"`，`isRegularShell` 下省略冗余的 `20pt` `"消息"` 标题行，将 `SidebarSearchField`（`maxWidth: .infinity`）与 `newChatGlassButton`（以及按需出现的 `feedStatusView` / 多服切换菜单）紧凑排布于导航胶囊下方）：
  ```
  Compact 档位：
  VStack(spacing: 12)
  ├─ HStack(alignment: .center, spacing: 8) [height: 44pt]
  │  ├─ HStack(alignment: .firstTextBaseline, spacing: 8)
  │  │  ├─ Text("消息") [20pt/28pt Semibold, tracking -0.5pt, tokens.ink]
  │  │  ├─ feedStatusView [SB-02]
  │  │  └─ serverSwitcherMenu [SB-03, 仅 servers.count > 1]
  │  ├─ Spacer(minLength: 8)
  │  └─ newChatGlassButton [44×44pt, SB-04]
  └─ SidebarSearchField [height: 40pt, SB-05]
  padding(.horizontal, 16), padding(.top, 8), padding(.bottom, 12)

  Regular 档位（紧接顶部 44pt Scheme A 分段导航胶囊下方）：
  VStack(spacing: 8)
  ├─ [可选状态/多服辅助行：仅 syncing/offline 或 servers.count > 1 时显示]
  └─ HStack(spacing: 8)
     ├─ SidebarSearchField [height: 40pt, maxWidth: .infinity, SB-05]
     └─ newChatGlassButton [44×44pt, SB-04]
  ```
- **API / Store 绑定**：`ConversationListStore.feedStatus`、`AppSessionStore.servers`。
- **全状态矩阵**：覆盖 `default`、`loading/syncing`、`error/offline`、多服/单服、通用 5 态。
- **手势 / 动画 / 触觉**：无独立手势。

---

### `SB-02` 活动流协议与标题旁 `1s` 延迟 `收取中` / 立即 `未连接` 状态

- [x] **`SB-02` 活动流协议与标题旁 `1s` 延迟 `收取中` / 立即 `未连接` 状态** — 已对齐完成（`SidebarActivityController.swift` `POST /api/activity/stream` 增量续传与 `pref-changed`；`SidebarHeaderView.swift` `1s` 延迟淡入 `收取中`、立即 `dangerInk` `未连接` 点击重试与手动下拉抑制）
- **Web 参考**：`web/src/components/chat/ChatSidebar.vue`（`.sidebar-feed-status`、`sidebar-feed-receive` 1s delay）、`web/docs/behavior/sessions.md` §3、`web/src/features/chat/api/activityApi.ts`
- **iOS 现状文件**：`ios/App/Features/Sidebar/SidebarHeaderView.swift`、`ios/Packages/MochyCore/Sources/MochyCore/Stores/ConversationListStore.swift`
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **精确视觉规格**：
  - `syncing`（延迟 `1000ms` 后 `160ms` 淡入）：`HStack(spacing: 3)`：`12×12pt` `SidebarSpinnerView`（`0.9s` 匀速旋转，`strokeWidth: 1.6pt`）+ `"收取中"`（`12pt Medium`，`lineHeight: 12pt`，`tokens.ink2`）。
  - `offline`（立即显示，无图标）：`"未连接"`（`12pt Medium`，`lineHeight: 12pt`，`tokens.dangerInk`）。
  - `live` / `idle` / `manualSyncing`：隐藏（`EmptyView`）。
- **API / Store 绑定**：
  - `POST /api/activity/stream`，Body `{ "limit": 50, "known": { "<tree_id>": <version> } }`；SSE 事件：`snapshot`（权威全量，需清理不在快照中的已删树）、`trees`（增量按 `tree.version` 覆盖，旧版本丢弃；`deleted: true` 删除；`unchanged: true` 保留）、`pref-changed`。
  - 心跳静默上限 `20s`（服务端每 `2s` 保活注释）；断线重连退避 `1s → 2s → 4s`（封顶 `4000ms`），收到 `snapshot` 重置为 `1s`。
- **全状态矩阵**：`loading/syncing`（`<1s` 不可见，`>=1s` 淡入）、`error/offline`（立即红字 `未连接`）、`default/live`（隐藏）、`reducedMotion`（1s 后直接显示无渐隐，旋转器静态 `45°`）、通用 5 态。
- **手势 / 动画 / 触觉**：纯状态展示，无手势和触觉。

---

### `SB-03` 顶栏多服务器切换药丸（单服隐藏规则）

- [x] **`SB-03` 顶栏多服务器切换药丸（单服隐藏规则）** — 已对齐完成（`SidebarHeaderView.swift` 仅在 `servers.count > 1` 时渲染，单服彻底隐藏）
- **Web 参考**：无（iOS 多服扩展）
- **iOS 现状文件**：`ios/App/Features/Sidebar/SidebarHeaderView.swift`（`serverSwitcherMenu`）
- **分类**：`IOS-NATIVE-R2`（理由：原生客户端支持同时连接多个自托管 Mochy 实例并在顶栏快速切换）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **精确视觉规格**（仅 `servers.count > 1`）：
  - 胶囊按钮：高 `26pt`，`padding(.leading, 6)`、`padding(.trailing, 8)`，背景 `tokens.fill1`，形状 `Capsule()`。
  - 内部 `HStack(spacing: 4)`：`6pt` `StatusLampView`（`live -> .ok`, `syncing -> .running`, `offline -> .err`, `idle -> .idle`）+ 服务器名（`MochyFont.captionMedium`，`tokens.ink2`，`lineLimit(1)`）+ `chevron.up.chevron.down`（`9pt Semibold`，`tokens.ink3`）。
  - 原生 `Menu` 内容：逐行列出 `servers`（当前服带 `checkmark`）+ `Divider()` + `"添加服务器…"`（`plus` 图标，打开 `ServerConnectView(isPresentedAsSheet: true)`）。
- **API / Store 绑定**：`AppSessionStore.servers`、`activeServer`、`switchServer(id:)`、`AppContainer.showingAddServerSheet`。
- **全状态矩阵**：`empty/single`（`servers.count <= 1` 完全隐藏）、`default`（`servers.count > 1` 显示）、`selected/active`（菜单内带勾选）、`error`（离线时灯变 `.err`）、通用 5 态。
- **手势 / 动画 / 触觉**：点选切换服务器触发 `tactile.branchSwitchTick()`。

---

### `SB-04` 右上 `44×44pt` Liquid Glass 新建对话 `+` 按钮

- [x] **`SB-04` 右上 `44×44pt` Liquid Glass 新建对话 `+` 按钮** — 已 100% 对齐当前 `ios/` 基线
- **Web 参考**：`web/src/components/chat/ChatSidebar.vue`（`.sidebar-create`）
- **iOS 现状文件**：`ios/App/Features/Sidebar/SidebarHeaderView.swift`（`newChatGlassButton`）
- **分类**：`IOS-NATIVE-R1`（iOS 26 圆形 Liquid Glass 按钮承载 Web `+` 强调色新建入口）
- **现状核查**：已 100% 实现。外触控框 `44×44pt`（`Circle()` 命中区），内玻璃视觉圆 `38×38pt`（`.glassEffect(.regular.interactive(), in: .circle)` 包裹在 `GlassEffectContainer` 中），图标 `plus`（`18pt Semibold`，前景色 `tokens.accentInk`），`accessibilityLabel("新建对话")`，`accessibilityIdentifier("conversationList.newChatButton")`。
- **API / Store 绑定**：点击收起已滑开的行（`openRowId = nil`）、失焦搜索框、调用 `container.openNewDraft()`（等价 Web `openDraft(drafts.ensureEmptyDraft().key)`）。
- **全状态矩阵**：`default`（`accentInk` 加号）、`selected/active`（Liquid Glass 原生按压高亮）、`reducedTransparency`（不透明 `raisedSolid` 圆底 + 1pt 边框）、通用 5 态。
- **手势 / 动画 / 触觉**：点击触发 `tactile.modeToggle()`。

---

### `SB-05` `surface-input` 搜索输入框与服务端防抖搜索

- [x] **`SB-05` `surface-input` 搜索输入框与服务端防抖搜索** — 已对齐完成（`200ms` 防抖、`limit=100`、`previous_titles` 曾用名匹配、离线/失败区分错误态、`3pt fill1` 聚焦外环与树上下文记录）
- **Web 参考**：`web/src/components/chat/ChatSidebar.vue`（`.sidebar-search`）、`web/src/features/chat/composables/useSidebarSearch.ts`、`web/src/assets/styles/utilities/custom-utilities.css`（`.surface-input`）
- **iOS 现状文件**：`ios/App/Features/Sidebar/SidebarHeaderView.swift`（`SidebarSearchField`）、`ios/App/Features/Sidebar/SidebarListView.swift`、`ios/Packages/MochyCore/Sources/MochyCore/Stores/ConversationListStore.swift`
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **API / Store 绑定**：
  - `GET /api/activity/search?q=<trimmed>&limit=100`；输入变更或清空时立即取消上一个在途 `Task`。
  - 搜索结果过滤须尊重 `hideSubagentConversations`（当前打开的会话除外）。
  - 进入搜索或更改 `hideSubagentConversations` 时列表滚回顶部，且收起所有已滑开的行（`openRowId = nil`）。
- **全状态矩阵**：
  - `default`：`fill1` 背景、无描边、`ink3` 放大镜与 placeholder `"搜索对话"`。
  - `selected/active`（聚焦）：`field` 背景、`1pt mark` 内描边 + `3pt fill1` 外环、`ink2` 放大镜、`160ms fade` 过渡。
  - `loading`：输入非空且在途请求时右侧显示 `13×13pt` 旋转器；若结果为空，列表区居中展示 `12pt` 旋转器 + `"正在搜索"`。
  - `empty`（无匹配）：列表区显示 `"没有找到对话"` + 辅助文案 `"换个关键词试试"` + `"清除搜索"` 按钮。
  - `error`：列表区显示 `"当前未连接，无法搜索历史对话"`（离线）或 `"搜索失败，请稍后重试"`（其他错误）。
  - `disabled`：不适用；外观/无障碍遵循通用 5 态。
- **手势 / 动画 / 触觉**：聚焦/失焦 `MochyMotion.fade`；点击清除按钮（`32×32pt` 命中区）立即清空文本与结果。

---

### `SB-06` 手机下拉刷新槽位（Pull-to-Refresh）

- [x] **`SB-06` 手机下拉刷新槽位（Pull-to-Refresh）** — 已对齐完成（`.refreshable` 调用 `activity.syncFeed()` 重建 `POST /api/activity/stream` 并在期间置位 `manualSyncing` 抑制标题 `收取中`）
- **Web 参考**：`web/src/components/chat/ChatSidebar.vue`（`.manual-refresh-slot`）、`web/docs/behavior/sessions.md` §3、`web/src/shared/composables/usePullToRefresh.ts`
- **iOS 现状文件**：`ios/App/Features/Sidebar/SidebarListView.swift`（`.refreshable`）
- **分类**：`IOS-NATIVE-R2`（理由：使用 iOS 原生 `.refreshable` 系统弹簧下拉手势；但数据语义与标题状态互斥须对齐 Web）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **目标规范**：
  - 触发 `.refreshable` 时：先收起 `openRowId = nil`，置 `manualSyncing = true`（隐藏 `SB-02` 标题旁 `"收取中"`），调用 `await listStore.syncFeed()`（取消旧 SSE、发起新 `POST /api/activity/stream`、等待权威 `snapshot` 返回或失败后结束），结束置 `manualSyncing = false`。
- **API / Store 绑定**：`ConversationListStore.syncFeed()`。
- **全状态矩阵**：`default`（隐藏）、`loading`（系统下拉转圈，`tint: tokens.accentInk`）、`error`（重连失败后标题旁立即显示 `"未连接"`）、`reducedMotion`/通用 5 态遵循系统与通用基线。
- **手势 / 动画 / 触觉**：原生 `.refreshable` 触发系统下拉阻尼与触觉轻震。

---

## §4 会话列表分组、置顶底板与行渲染（Sections, Pinned Plate & Rows）

### `SB-07` 置顶统一底板（Pinned Backing Plate）

- [x] **`SB-07` 置顶统一底板（Pinned Backing Plate）** — 已对齐完成（`10pt` 同心圆角 `fill1` 底板包容置顶主线与展开子分支，叠加 `.mochyPromotedQuietInk()` 与 `MochyMotion.layout` 重排）
- **Web 参考**：`web/src/components/chat/ChatSidebar.vue`（`.pinned-conversations`、`computePinnedGroups`、`plateMotion`）、`web/src/components/chat/conversationListDisplay.ts`
- **iOS 现状文件**：`ios/App/Features/Sidebar/SidebarSections.swift`（`SidebarPinnedBackingPlate`）、`ios/App/Features/Sidebar/SidebarListView.swift`
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **精确视觉规格**：
  - 背景填充：`tokens.fill1`（浅色 `oklch(0.32 C H / 0.048)`，深色 `oklch(0.92 C H / 0.06)`），无边框无阴影。
  - 外圆角：`10pt`（配 `2pt` 内部留白，内行 `8pt` 圆角精确同心），行间 `spacing: 2pt`，底板下方外边距 `4pt`。
  - 色彩抬升：底板作用域内覆写次级时间/元信息墨色 `--ink-3 → --ink-2`（保证对比度不跌破 `4.5:1`）。
- **API / Store 绑定**：`ConversationListStore` 中 `place.underPin == true` 的连续区段。
- **全状态矩阵**：`empty`（无置顶时不渲染）、`default`（`fill1` 连续板）、`selected/active`（底板内选中行使用 `--selected-surface` + `elev0`，按压反馈使用 `fill2` 而非 `fill1`）、`reducedMotion`（瞬时高度变化）、通用 5 态。
- **手势 / 动画 / 触觉**：行跨置顶边界移动使用 `MochyMotion.layout` 弹簧。

---

### `SB-08` 日期分组标尺（Day Rules + Hairline + End-Tick）

- [x] **`SB-08` 日期分组标尺（Day Rules + Hairline + End-Tick）** — 已对齐完成（`SidebarDisplayBuilder.conversationDayGroup` 对齐 Web 今昨无标尺 + `本周` / `本月` / `更早` + `32pt` 标尺与右端刻度）
- **Web 参考**：`web/src/components/chat/ChatSidebar.vue`（`.sidebar-day-rule`、`.sidebar-day-rule-line`）、`web/src/components/chat/conversationListDisplay.ts`（`conversationDayGroup`）
- **iOS 现状文件**：`ios/App/Features/Sidebar/SidebarDisplayBuilder.swift`（`SidebarDisplayBuilder.conversationDayGroup`）、`ios/App/Features/Sidebar/SidebarSections.swift`（`SidebarDayRuleView`）
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **API / Store 绑定**：基于主线最新时间 `place.time`（即该线所有分支的最大 `updatedAt`）计算。
- **全状态矩阵**：`empty`（该分组无条目时不渲染）、`default`（`32pt` 标尺，每个标签全局最多出现一次防止删除退场行造成重复 key）、`reducedMotion`（重排时无滑行）、通用 5 态。
- **手势 / 动画 / 触觉**：不可点击，纯装饰线 `accessibilityHidden(true)`。

---

### `SB-09` 临时草稿行（Ephemeral Draft Rows）

- [x] **`SB-09` 临时草稿行（Ephemeral Draft Rows）** — 已对齐完成（`SidebarDraftEntry` 有字即入表、按首次输入时间排序、禁用滑动与长按菜单、采纳后瞬时消失）
- **Web 参考**：`web/docs/behavior/sessions.md` §1（「有字的草稿才进列表，样子和"新对话"行一样」）、`web/src/features/chat/stores/draftStore.ts`、`web/src/components/chat/ChatSidebar.vue`
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **目标规范**：
  - 数据模型 `DraftEntry { key: String, text: String, attachments: [DraftAttachment], exchange: HeldDraftExchange?, listedAt: Date? }`，不混入后端 `conversations`，合成列表时拼接 `[...conversations, ...draftStore.rows]` 并按 `updatedAt` 统一排序。
  - 入表条件：**仅当 `text.trimmingCharacters(.whitespacesAndNewlines)` 非空，或存在未受理发送交换（发送中/失败/已停止）时才列出**；仅选了图片不算（图片仍保留在空草稿里，点 `+` 返回时仍在）。
  - 排序时间戳：`listedAt` 取草稿**第一次有字的时刻**（而非创建时刻），有字期间保持不变，继续打字时行位置不跳动；文字被清空后移除 `listedAt` 并退出列表。
  - 行展示：标题固定 `"新对话"`，预览为输入框文字（无字时为该草稿未受理消息文字），时间显示 `formatTime(listedAt)`，当前打开的草稿行高亮 `--selected-surface`。
  - 交互限制：草稿行**禁止滑动手势、无右键/长按菜单、不可置顶/标未读/重命名/删除**。
  - 采纳交接：草稿发出首条消息收到服务端 `202` 返回真实 `branch_id` 时，草稿行**立即消失（不播 180ms 退场动画）**，原地由真实分支条目无缝接管。
  - 性能优化：仅当已列草稿的预览文本变化或有草稿进出列表时才重建草稿行数组；持久化的草稿键清单只在进出列表时落盘，不在每次按键落盘。
- **API / Store 绑定**：本地 `DraftStore`（按账号隔离持久化文字草稿，不跨重启保存未发图片）。
- **全状态矩阵**：`empty`（无有字草稿不占位）、`default`（混排在非置顶时间流中）、`selected/active`（当前打开草稿带 `nav-selected` 高亮）、`streaming/busy`（未受理发送中显示发送态）、`disabled`（滑动与长按菜单均禁用）、通用 5 态。
- **手势 / 动画 / 触觉**：仅支持点击打开草稿，无滑动手势。

---

### `SB-10` 标准 `56pt` 两行会话行与 `2×2` 元信息网格

- [x] **`SB-10` 标准 `56pt` 两行会话行与 `2×2` 元信息网格** — 已对齐完成（`pinnedTimeWidth` 垂直对齐、`360ms` `pin-insert` 落钉动效、`2×2` 网格协同 `LineToggleChip` 与 `StatusSlot`、选中态 `selectedSurface` + `elev0`）
- **Web 参考**：`web/src/components/chat/ConversationSidebarItem.vue`、`web/src/components/chat/conversationListDisplay.ts`
- **iOS 现状文件**：`ios/App/Features/Sidebar/ConversationRowView.swift`
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **精确布局与几何（`56pt` 标准行）**：
  ```
  HStack(spacing: 12) [height: 56pt, padding(.horizontal, 8), cornerRadius: 8pt]
  ├─ AvatarSlot [32×32pt] (详见 SB-13)
  ├─ VStack(alignment: .leading, spacing: 4) [flex: 1, minWidth: 0]
  │  ├─ HStack(spacing: 6) [height: 20pt]
  │  │  ├─ SubagentTag? ["子任务", 11pt Regular, ink2, fill2, px: 4, py: 2, radius: 4]
  │  │  └─ Title [14pt/20pt Medium, ink, lineLimit: 1]
  │  └─ Preview [12pt/16pt Regular, ink2, lineLimit: 1]
  │     (搜索命中曾用名时显示 "曾用名：<name>"；否则 lastMessage 或 "还没有消息")
  └─ MetaGrid [2×2 Grid, rows: (20pt, 16pt), rowGap: 2pt, colGap: 4pt, font: 11pt tabular-nums]
     ├─ (col 1, row 1): MochyPinIcon? [12×12pt, tokens.accent, 仅 pinned]
     ├─ (col 2, row 1): TimeText [right-aligned, ink3 (底板/选中时 ink2), 置顶行 minWidth = pinnedTimeWidth]
     ├─ (col 1, row 2): StatusSlot (当存在 LineToggleChip 时) / Empty
     └─ (col 2, row 2): LineToggleChip 占位 (若存在分支) / 否则 StatusSlot [12×12pt 容器内居中 6×6pt mark 圆点或 12×12pt 旋转器]
  ```
- **API / Store 绑定**：`ConversationSummary`、`ConversationActivity`、`pinnedTimeWidth`。
- **全状态矩阵**：`default`（透明底）、`selected/active`（`--selected-surface` + `elev0` + `ink2` 时间）、`streaming/busy`（头像光环或 `12pt` 旋转器）、`disabled`（无）、`reducedMotion`（禁用 `pin-insert` 与行位移动画）、通用 5 态。
- **手势 / 动画 / 触觉**：点击进入会话；按压背景 `160ms fade` 过渡至 `fill1`（置顶底板上为 `fill2`）。

---

### `SB-11` 紧凑 `44pt` 单行模式（`conversationListCompact`）

- [x] **`SB-11` 紧凑 `44pt` 单行模式（`conversationListCompact`）** — 已对齐完成（`44pt` 高度、`24pt` 紧凑头像、`Regular 400` 标题、同行曾用名与单行元信息及紧凑横排滑动操作条）
- **Web 参考**：`web/src/components/chat/ConversationSidebarItem.vue`、`web/src/components/chat/conversationListDisplay.ts`（`conversationRowHeightRem(true) = 2.75rem`）、`web/docs/behavior/sessions.md` §5（「紧凑列表里，多 Agent 头像格只画模型图标」）
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **目标规范**：
  - 行高：`44pt`（`2.75rem`），行间距保持 `2pt`。
  - 头像：缩小至 `24×24pt`（`ModelAvatarView` 紧凑档）；多 Agent 2×2 头像拼格内每格仅画模型图标（无模型时画小号 `AgentSymbol`），**不画右下角标**，防止被裁成残片。
  - 文字区：隐藏副标题摘要，仅单行标题（字重降为 **`400 Regular`** 而非 `500 Medium`，因为没有副标题压在下面）；若搜索命中曾用名，在标题同行末尾以 `12pt Regular ink3` 追加 `"曾用名：<name>"`。
  - 元信息区：从 `2×2` 网格切换为单行 `HStack(spacing: 6)` 居中排布：`[StatusSlot] [PinIcon] [TimeText] [LineToggleChip]`。
  - 滑动操作区：同步切换为紧凑单行横排图标+文字胶囊（详见 `SB-15`）。
- **API / Store 绑定**：`preferenceStore.conversationListCompact`。
- **全状态矩阵**：与 `SB-10` 对称，行高固定 `44pt`，通用 5 态完整适配。
- **手势 / 动画 / 触觉**：切换紧凑模式时列表高度立即重测，无错位。

---

### `SB-12` 子任务条目显示策略（`hideSubagentConversations`）

- [x] **`SB-12` 子任务条目显示策略（`hideSubagentConversations`）** — 已对齐完成（保留全部子任务条目、按 `hideSubagentConversations` 与当前打开保底过滤、解析父会话/来源 Agent 无障碍标签）
- **Web 参考**：`web/src/components/chat/ChatSidebar.vue`（`sortedConversations` 过滤条件）、`web/src/components/chat/ConversationSidebarItem.vue`（`subagentLabel`）、`web/src/components/chat/conversationListDisplay.ts`（`subagentStarter`）
- **iOS 现状文件**：`ios/Packages/MochyCore/Sources/MochyCore/Stores/ConversationListStore.swift`（`rebuildList`）、`ios/App/Features/Sidebar/ConversationRowView.swift`
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **API / Store 绑定**：`BranchBrief.origin`、`preferenceStore.hideSubagentConversations`。
- **全状态矩阵**：`default`（默认显示子任务）、`hideSubagentConversations == true`（隐藏非当前打开的子任务；若列表不足一屏自动触发 `SB-17` 补页）、通用 5 态。
- **手势 / 动画 / 触觉**：切换开关时列表滚回顶部并收起已滑开行。

---

### `SB-13` 运行态蓝环光环 vs 旋转器与未读终态头像

- [x] **`SB-13` 运行态蓝环光环 vs 旋转器与未读终态头像** — 已对齐完成（绑定 `conversationRunningHalo` 切换 `0.85s` 锥形蓝环与 `12pt` `MochyRunningSpinnerArcView`、未读终态 `.done`/`.failed` 头像映射与后台暂停动画）
- **Web 参考**：`web/src/components/chat/ConversationSidebarItem.vue`（`.avatar-running-halo`、`.conversation-avatar-icon`）、`web/src/components/chat/conversationListDisplay.ts`（`conversationAgentState`）、`web/docs/behavior/sessions.md` §4
- **iOS 现状文件**：`ios/App/Features/Sidebar/ConversationRowView.swift`、`ios/App/DesignSystem/Artwork/ModelAvatarView.swift`
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **API / Store 绑定**：`ConversationActivity.running`、`unread_runs`、`preferenceStore.conversationRunningHalo`。
- **全状态矩阵**：`streaming/busy`（光环开：蓝环+缩头像；光环关：右侧 12pt 旋转器）、`unread+done`/`unread+failed`（头像显示完成/失败符号 + 6pt `mark` 未读点）、`read`（头像静止 `.rest`，无点）、`reducedMotion`（光环与旋转器均静止无旋转）、通用 5 态。
- **手势 / 动画 / 触觉**：光环出现/消失时头像缩放使用 `MochyMotion.layout`。

---

### `SB-14` 同线分支折叠胶囊（`LineToggleChip`）与行内展开子分支

- [x] **`SB-14` 同线分支折叠胶囊（`LineToggleChip`）与行内展开子分支** — 已对齐完成（`conversationLines` 分组、`LineToggleChipView` `N枝` 独立覆盖热区、`32pt` 缩进 `40pt` 子分支行与树连线、运行/未读/打开自动露出及置顶继承）
- **Web 参考**：`web/src/components/chat/LineToggleChip.vue`、`web/src/components/chat/ChatSidebar.vue`（`.line-toggle-slot`、`expandedLines`）、`web/src/components/chat/conversationListDisplay.ts`（`conversationLines`、`branchStaysVisible`、`buildSidebarRows`）
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **目标规范**：
  - 分组算法（`conversationLines`，严格不重算服务端规则）：
    - 无 `group` 或 `pinned && !primary` 的条目自成一线（key = `branchId`）；其余按 `"\(treeId):\(group)"` 归入同一 `ConversationLine`。
    - 线头 `head` 取 `primary == true` 的条目（无则取该线最新条目）；其余条目按 `updatedAt` 降序作为 `branches`；整线排序时间取 `max(head.updatedAt, branches.map(\.updatedAt))`。
    - 线的整体顺序与独立条目统一按置顶 + `updatedAt` 降序排序。
  - 折叠胶囊 `LineToggleChip`（仅当 `line.branches.count >= 1` 时显示）：
    - 放在主线行外侧独立按钮覆盖层（与行点击热区分离，防止点胶囊误打开主线）。
    - 视觉：`height: 16pt`，`padding: 0 4pt 0 6pt`，圆角 `999pt`（Capsule），`1pt` 描边 `tokens.line`（展开态背景 `tokens.fill1`、文字 `tokens.ink2`），`gap: 2pt`。
    - 文案：`"\(branches.count + 1)枝"`（数字部分 `tabular-nums`，`10pt` / `lineHeight: 10pt`，`tokens.ink2`）+ `10×10pt` `ChevronDown` 图标（展开时旋转 `180°`，`200ms ease`）。
    - 扩大触控热区至至少 `32×28pt`（视觉胶囊仍保持 `16pt` 高），无障碍标签：折叠时 `"展开 \(count) 条分支"`，展开时 `"收起分支"`。
  - 行内展开子分支行（`nested == true`）：
    - 可见条件：`expandedLines.contains(line.key)` **或** `branchStaysVisible`（该子分支是当前打开的、正在运行中、或有未读）。
    - 几何：行高固定 **`32pt`（`2rem`）**，左侧缩进 **`40pt`**（子分支头像左缘精准对齐主线 `32pt` 头像右缘，可附加 `1pt tokens.line` 轻连线语义），头像统一使用 `24pt` 紧凑头像，单行仅展示该分支的 `preview`（`12pt/16pt Regular`，`tokens.ink2`）+ 右侧单行元信息（状态点 + 时间）。
    - 置顶继承：若主线 `head.pinned == true`，其下子分支行 `underPin = true`，留在同一块 `SB-07` 置顶底板上并继承 `--ink-3 → --ink-2`。
    - 子分支行同样支持滑动操作（紧凑模式）与点击打开。
- **API / Store 绑定**：`BranchBrief.group`、`BranchBrief.isPrimary`、`expandedLines: Set<String>`（本地内存态）。
- **全状态矩阵**：`default`（折叠显示 `N枝`）、`selected/active`（展开显示所有子分支，胶囊填充 `fill1`、箭头转 `180°`）、`streaming/busy`（即使折叠，运行中/未读子分支仍自动露出一行）、`reducedMotion`（箭头与列表展开瞬时切换）、通用 5 态。
- **手势 / 动画 / 触觉**：点击 `LineToggleChip` 触发 `tactile.branchSwitchTick()`，触发展开/收起 `MochyMotion.layout` 过渡。

---

## §5 列表交互、分页与空态（Swipe, Context Menu, Rename, Pagination & Empty States）

### `SB-15` `99ms` 速度投影滑动操作行（Swipe Actions）

- [x] **`SB-15` `99ms` 速度投影滑动操作行（Swipe Actions）** — 已对齐完成（适配 `56/44/32pt` 三密度、草稿禁用与 `busy` 锁、`180ms` 删除左滑退场、失败回滚与 `操作失败，请重试` 顶栏提示）
- **Web 参考**：`web/src/components/chat/SwipeConversationRow.vue`、`web/docs/motion.md` §4
- **iOS 现状文件**：`ios/App/Features/Sidebar/SwipeConversationRowView.swift`
- **分类**：`WEB-PIXEL-PARITY`（iOS 保留双向快捷与触觉反馈扩展，但交互阈值、物理参数、退场与禁用边界必须齐平 Web）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **精确视觉与物理规格**：
  - 轴锁定：位移超过 `8–12pt` 判轴，`abs(dx) > abs(dy) * 1.35` 锁定横向，否则完全让给纵向 `ScrollView`。
  - 速度投影：`projected = offset + velocity.width * 0.099`，超过 `revealWidth / 3` 自动展开，否则回弹至 `0`；回弹弹簧 `MochyMotion.layout`（`response: 0.26, damping: 1.0`）。
  - 操作色值：
    - `置顶`/`取消置顶`：背景 `tokens.accent`，前景 `tokens.onAccent`，图标 `pin` / `pin.slash`。
    - `标为已读`/`标为未读`：背景 `tokens.warn`，前景 `OKLCH(0.23, 0, 0)`，图标 `envelope.open` / `envelope.badge`。
    - `重命名`：背景 `tokens.fill2`，前景 `tokens.ink`，图标 `pencil`。
    - `删除`：背景 `tokens.danger`，前景 `tokens.onDanger`，图标 `trash`。
  - 按钮尺寸：圆角 `8pt`，按钮间距 `6pt`，主内容行圆角 `8pt`。
- **API / Store 绑定**：
  - 置顶：`PATCH /api/branches/{id}` `{ "pinned": true|false }`（乐观更新，失败回滚并弹 `"操作失败，请重试"`）。
  - 已读：`POST /api/activity/branches/{id}/read` `{ "up_to": max(pathEnd, readUpTo) }`；标未读：`POST /api/activity/branches/{id}/unread`。
  - 删除：`DELETE /api/branches/{id}`（成功后若为当前打开会话则退回列表）。
- **全状态矩阵**：`default`（闭合）、`selected/active`（左/右展开）、`busy`（按钮禁用 `opacity: 0.5`）、`disabled`（草稿行不可滑动）、`error`（顶部 `ChatViewportNotice` 提示 `"操作失败，请重试"`）、`reducedMotion`（瞬时开关与删除）、通用 5 态。
- **手势 / 动画 / 触觉**：越过 1/3 阈值触发 `tactile.swipeThresholdSnap()`；点击任一操作按钮触发 `tactile.swipeThresholdSnap()`。

---

### `SB-16` 长按原生上下文菜单与重命名对话框

- [x] **`SB-16` 长按原生上下文菜单与重命名对话框** — 已 100% 对齐当前 `ios/` 基线
- **Web 参考**：`web/src/components/chat/SwipeConversationRow.vue`（`@contextmenu.prevent`）
- **iOS 现状文件**：`ios/App/Features/Sidebar/SwipeConversationRowView.swift`、`ios/App/Features/Sidebar/SidebarListView.swift`
- **分类**：`IOS-NATIVE-R2`（理由：提供 iOS 原生 `.contextMenu` 长按交互与无障碍 `accessibilityActions` 冗余通道，同时保留重命名入口）
- **现状核查**：已 100% 实现核心交互（注：补齐 `SB-09` 草稿行时须对草稿行禁用 `.contextMenu`）。
  - 菜单项顺序：`置顶`/`取消置顶` → `标为已读`/`标为未读` → `重命名` → 分隔线 → `删除`（`.destructive`）。
  - 重命名 Alert：标题 `"重命名对话"`，`TextField("对话标题", text: $renameDraft)`，预填当前标题，按钮 `"取消"` / `"保存"`；空白提交忽略。
  - 无障碍：同步挂载 4 项 `.accessibilityActions`。
- **API / Store 绑定**：`PATCH /api/branches/{id}` `{ "title": "<trimmed>" }`（乐观更新，失败回滚旧标题）。
- **全状态矩阵**：`default`、`disabled`（草稿禁用）、`error`（回滚并提示错误）、外观/无障碍遵循系统原生菜单与通用 5 态。
- **手势 / 动画 / 触觉**：iOS 原生 `.contextMenu` 长按提举动画与触觉。

---

### `SB-17` 活动列表底部无限分页加载与空态视图

- [x] **`SB-17` 活动列表底部无限分页加载与空态视图** — 已对齐完成（`next_cursor` 底部触底分页与 `12pt` 尾行旋转器、隐藏子任务短列表自动补页、搜索离线/失败与空态）
- **Web 参考**：`web/src/features/chat/composables/useSidebarLoadMore.ts`、`web/src/components/chat/ChatSidebar.vue`（`sidebar-load-more`、`没有找到对话`）
- **iOS 现状文件**：`ios/App/Features/Sidebar/SidebarSections.swift`（`SidebarEmptyStateView`）、`ios/App/Features/Sidebar/SidebarListView.swift`、`ios/Packages/MochyCore/Sources/MochyCore/Stores/ConversationListStore.swift`
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **API / Store 绑定**：
  - `GET /api/activity/list?limit=50&after=<cursor>` → `{ trees: { ... }, next_cursor?: string }`。
  - `ConversationListStore.hasMoreActivities`、`isLoadingMoreActivities`、`nextCursor`。
- **全状态矩阵**：`loading`（首屏冷启动若有缓存不显示空态；底部加载更多显示尾行旋转器）、`empty`（列表空 / 无搜索结果）、`error`（搜索离线/失败文案）、`default`、通用 5 态。
- **手势 / 动画 / 触觉**：空态按钮点击触发 `tactile.modeToggle()`。

---

## §6 本章现状盘点汇总表

| 编号 | 模块 | 分类 | 状态 | 一句话现状 / 缺口 |
|---|---|---|---|---|
| `NAV-01` | 连接页画布、水印与 Hero | `IOS-NATIVE-R2` | `[x]` | 像素级对齐完成 |
| `NAV-02` | `ServerConnectCard` 探测与 PKCE 登录 | `IOS-NATIVE-R2` | `[x]` | 探测、能力徽章、PKCE 与 Keychain 完整落地 |
| `NAV-03` | 本地桌面模式（`local`）阻断提示 | `IOS-NATIVE-R2` | `[x]` | 告警块文案与样式完整落地 |
| `NAV-04` | 多服务器切换与后台身份校验 | `IOS-NATIVE-R2` | `[x]` | 缓存身份首帧并行启动 + `CapabilitiesStore` 按 origin 持久化缓存 |
| `NAV-05` | 4 个能力门控一级导航（Compact Tab / Regular Scheme A 胶囊） | `IOS-NATIVE-R1` | `[x]` | Compact Liquid Glass `TabView` + Regular 顶置 `44pt` 分段胶囊与 `~84×44pt` 折叠胶囊 |
| `NAV-06` | 每 Tab 独立导航记忆 | `WEB-PIXEL-PARITY` | `[x]` | `AppNavigationRouter` 4 Tab 独立 `NavigationPath` 与深链/引用路由 |
| `NAV-07` | 冷启动首帧恢复上次会话 | `WEB-PIXEL-PARITY` | `[x]` | 首帧无动画同步恢复 `lastOpenedBranchId`，退回列表/开草稿清空 |
| `NAV-08` | 系统边缘侧滑返回（`instantBack`） | `IOS-NATIVE-R2` | `[x]` | `InteractivePopGestureEnabler` 已无双转场落地 |
| `NAV-09` | 全局主题/浅色风格/阴影/列表偏好 | `WEB-PIXEL-PARITY` | `[x]` | 全局绑定 `theme`/`accentPreset`/`lightStyle`/`showShadow` 及侧栏偏好 |
| `SB-01` | 侧栏顶栏容器与标题排版 | `WEB-PIXEL-PARITY` | `[x]` | `52pt` 动作区 + `MochyFont.displayXL` + `12pt` 搜索栏间距 |
| `SB-02` | 活动流协议与 `1s` 延迟内联状态 | `WEB-PIXEL-PARITY` | `[x]` | `POST /api/activity/stream` + `1s` 延迟 `收取中` + 立即 `dangerInk` `未连接` + 手动刷新抑制 |
| `SB-03` | 顶栏服务器切换药丸 | `IOS-NATIVE-R2` | `[x]` | 仅 `servers.count > 1` 显示，单服彻底隐藏 |
| `SB-04` | 右上 `44×44pt` Liquid Glass `+` 按钮 | `IOS-NATIVE-R1` | `[x]` | 几何、材质（含降透明退化）与触觉完整落地 |
| `SB-05` | `surface-input` 搜索与服务端防抖 | `WEB-PIXEL-PARITY` | `[x]` | `200ms` 防抖 `limit=100`、`previous_titles` 曾用名、离线/失败态与 `3pt` 外环 |
| `SB-06` | 手机下拉刷新 | `IOS-NATIVE-R2` | `[x]` | `.refreshable` 触发 `syncFeed()` 重建流并互斥隐藏标题 `收取中` |
| `SB-07` | 置顶统一底板 | `WEB-PIXEL-PARITY` | `[x]` | `10pt` 同心圆角 `fill1` 底板、子分支 `underPin` 继承与 `.mochyPromotedQuietInk()` |
| `SB-08` | 日期分组标尺 | `WEB-PIXEL-PARITY` | `[x]` | 对齐 Web `今昨无头 / 本周 / 本月 / 更早` + `32pt` 端刻度标尺 |
| `SB-09` | 临时草稿行 | `WEB-PIXEL-PARITY` | `[x]` | `SidebarDraftEntry` 有字入表、禁用滑动/菜单、采纳瞬时消失 |
| `SB-10` | 标准 `56pt` 行与 `2×2` 元信息网格 | `WEB-PIXEL-PARITY` | `[x]` | `pinnedTimeWidth` 对齐、`360ms` `pin-insert`、`2×2` 网格与选中态 |
| `SB-11` | 紧凑 `44pt` 单行模式 | `WEB-PIXEL-PARITY` | `[x]` | `44pt` 单行、`24pt` 紧凑头像、`400` 字重与横排滑动胶囊 |
| `SB-12` | 子任务条目显示策略 | `WEB-PIXEL-PARITY` | `[x]` | 保留子任务并按 `hideSubagentConversations` + 当前打开保底过滤 |
| `SB-13` | 运行光环 vs 旋转器与未读终态头像 | `WEB-PIXEL-PARITY` | `[x]` | 光环/12pt 旋转器切换、未读终态 `.done`/`.failed` 与后台暂停 |
| `SB-14` | 分支折叠胶囊（`N枝`）与行内子分支 | `WEB-PIXEL-PARITY` | `[x]` | `LineToggleChipView` + `32pt` 缩进子分支行与树连线 |
| `SB-15` | `99ms` 速度投影滑动操作 | `WEB-PIXEL-PARITY` | `[x]` | 适配 `56/44/32pt`、草稿禁用、`busy` 锁、`180ms` 删除退场与失败 Toast |
| `SB-16` | 长按上下文菜单与重命名弹窗 | `IOS-NATIVE-R2` | `[x]` | 4 项动作与重命名 Alert 完整落地（草稿行已禁用） |
| `SB-17` | 底部无限分页与空态视图 | `WEB-PIXEL-PARITY` | `[x]` | `next_cursor` 无限分页、过滤自动补页与全场景空态/错误态 |

**合计**：共 **26** 项，已完成 **`[x]` = 26** 项，待补齐 **`[ ]` = 0** 项。
