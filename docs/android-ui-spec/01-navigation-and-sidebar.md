# 01 — 导航架构、首次连接与「消息」侧栏 UI/UX 执行规范

> 继承总纲：[docs/android-ui-spec.md](../android-ui-spec.md)（`WEB-PIXEL-PARITY` 默认基线、禁用 Material 3 组件/图标/Roboto/水波纹、四层 Z 轴栈与五层单向代码架构 `com.mochy.android.*`）。  
> 本分册面向零猜测直接落地编写：每一项均给出目标 `.kt` 文件路径、Compose 容器层级、精确几何尺寸（`dp`/`sp`）、圆角、材质与阴影令牌、字号与墨色阶梯、图标、中文文案、HTTP/SSE 接口载荷、Store 状态机、手势物理及触觉反馈。

## 分类口径与通用 5 项环境/无障碍基线

- **`WEB-PIXEL-PARITY`**：默认准则。布局、几何、OKLCH 色彩、无边框与 135° 高光切边规则、控件尺寸、交互状态机与中文文案必须与 `web/` 逐像素一致。
- **`ANDROID-NATIVE-R1`**：仅限 Android 15/16 全屏沉浸（`enableEdgeToEdge`）实时磨砂玻璃外框（底部四标签悬浮导航坞、侧栏 `+` 玻璃圆钮、底部悬浮抽屉）与系统级 `PredictiveBackHandler` 跟手预测式返回编排。
- **`ANDROID-NATIVE-R2`**：仅限 Web 无法实现的原生能力（每项均对应总纲 §2.2 台账）：`AuthTabIntent` / Custom Tabs OAuth2 PKCE + Android Keystore `AES/GCM/NoPadding`、多服务器切换、`WindowInsetsAnimationCompat` 跟手收键盘、原生下拉刷新与 `TactileEngine` 克制触感。

除非单项另有覆写，本册所有界面必须同时满足以下 **5 项环境与无障碍态**：
1. **`light-clear`（默认浅色清透）**：`canvas L=0.948` 带微主题色相，三束窗光全开（Key `0.88` / Ambient `0.50` / Shade `0.15`），底板 `plate alpha=0.60f`，墨色 `ink 0.265 / ink2 0.450 / ink3 0.530`。
2. **`light-classic`（浅色经典）**：`strength = 1.0f` 经典窗光系数，表面对比清晰，全部四档墨色跨画布与玻璃最劣角满足 `>= 4.5:1`。
3. **`dark`（深色无描边）**：`canvas L=0.158`，`plate L=0.215 alpha=0.72f`，`fill1 alpha=0.06f / fill2 alpha=0.09f`，层级仅靠明度差（每层 `ΔL >= 0.04`）区分，墨色 `ink 0.938 / ink2 0.780 / ink3 0.700`。
4. **`LocalReducedMotion == true`**：所有 `MochyMotion` 弹簧、列表行重排滑行、旋转弧帧动画与 `pin-insert` 落钉关键帧全部降级为瞬时状态切换（静止旋转弧停在 `45°`）。
5. **`LocalReducedTransparency == true`**：`MochyWindowCanvas` 关闭三束径向光仅绘 `tokens.canvas`；所有磨砂玻璃层（`plate` / `popover` / `island`）关闭 `RenderEffect` 模糊并退回不透明 `tokens.plateSolid` 或 `tokens.raisedSolid`。

---

## §1 首次连接、多服务器与 OAuth2 PKCE 登录（Onboarding & Sign-In）

### `NAV-01` 连接页画布、`-12°` 水印与 Hero 标题区

- [x] **`NAV-01` 连接页画布、`-12°` 水印与 Hero 标题区**
- **Web 参考**：`web/src/layout/LoginLayout.vue`、`web/docs/behavior/navigation.md` §4
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/features/onboarding/OnboardingScreen.kt`
  - `android/app/src/main/java/com/mochy/android/features/onboarding/OnboardingLayoutHelpers.kt`
- **分类**：`ANDROID-NATIVE-R2`（`ANDROID-NATIVE-R2-04`：原生多自托管服务器接入首屏，替代浏览器同源 Cookie 登录页，保留 Mochy 品牌窗光与水印视觉）
- **精确布局与几何规范**：
  - 根容器：`Box(Modifier.fillMaxSize())` 底层铺 `MochyWindowCanvas()`；右下角锚定装饰水印 `AgentSymbol(size = 220.dp, state = AgentSymbolState.Rest, strokeScale = 0.45f)`，旋转 `-12f` 度，着色 `tokens.watermark`，偏移 `offset(x = 36.dp, y = 28.dp)`，声明 `clearAndSetSemantics {}` 且不参与点击命中。
  - 内容滚动列：居中单列 `Column`（`widthIn(max = 480.dp)`，`padding(horizontal = 20.dp)`，全屏态顶距 `WindowInsets.statusBars + 44.dp` / Sheet 态顶距 `16.dp`，底距 `WindowInsets.navigationBars + 40.dp`），挂载 `Modifier.interactiveImeDismiss()` 支持手指下滑跟手收起软键盘。
  - Sheet 模式顶栏（`OnboardingScreen.kt` 的 `isSheetMode = true`）：置于 `MochySheetScaffold` 内，顶部渲染 `MochyPageHeader(title = "添加服务器")`，右侧放置 `MochyButton(text = "取消", variant = Ghost, size = Small)`。
  - Hero 品牌区（水平居中，`verticalArrangement = Arrangement.spacedBy(10.dp)`）：
    - `56×56.dp` `BrandMark(vendor = ModelVendor.Mochy, isTile = true)`，圆角 `14.dp`，投影 `MochyElevation.Card`。
    - 主标题：首屏态 `"连接 Mochy"` / Sheet 态 `"添加服务器"`（`MochyTypography.displayXL` `20.sp/28.sp SemiBold`，`tokens.ink`）。
    - 副标题：`"离开电脑，也能掌控 Agent"`（`MochyTypography.body` `14.sp/22.sp Normal`，`tokens.ink2`）。
- **Store 状态绑定**：订阅 `AppSessionStore.state`（`SessionState.Unconfigured` / `SessionState.SignedOut(profile, reason)`）；进入 `SignedOut` 时自动预填 `profile.origin`、`profile.name` 及掉线原因 `reason`。
- **全状态矩阵**：
  - `empty`：`servers.isEmpty()` 时隐藏下方「已保存的服务器」分组。
  - `default`：展示 Hero 区 + `ServerConnectCard` + 条件性 `SavedServersSection`。
  - `error`：`SignedOut.reason` 非空时透传至 `ServerConnectCard` 内联错误条。

---

### `NAV-02` `ServerConnectCard` 能力探测、OAuth2 PKCE S256 握手与 Keystore 加密存储

- [x] **`NAV-02` `ServerConnectCard` 能力探测、OAuth2 PKCE S256 握手与 Keystore 加密存储**
- **Web & 后端参考**：`internal/identity/pkce.go`、`internal/identity/oidc/routes.go`、`internal/identity/builtin/routes.go`、`web/src/assets/styles/utilities/custom-utilities.css`（`.surface-input`）
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/domain/auth/PKCE.kt`
  - `android/app/src/main/java/com/mochy/android/transport/auth/CustomTabsAuthLauncher.kt`
  - `android/app/src/main/java/com/mochy/android/transport/auth/CredentialStore.kt`
  - `android/app/src/main/java/com/mochy/android/transport/auth/KeystoreCredentialStore.kt`
  - `android/app/src/main/java/com/mochy/android/transport/auth/InMemoryCredentialStore.kt`
  - `android/app/src/main/java/com/mochy/android/app/AuthCallbackActivity.kt`
  - `android/app/src/main/java/com/mochy/android/shared/serverconnect/ServerConnectCard.kt`
- **分类**：`ANDROID-NATIVE-R2`（`ANDROID-NATIVE-R2-04`：`AuthTabIntent` / Custom Tabs 完成系统浏览器隔离认证，令牌经 Android Keystore `AES/GCM/NoPadding` 加密落盘）
- **精确视觉与组件规格**：
  - 外框：`MochyGlassModifiers.plateGlass(cornerRadius = 20.dp)` + 135° `MochySpecularRim.Standard` + `MochyElevation.Elev1`，内边距 `20.dp`，子项垂直间距 `16.dp`。
  - **官方快捷入口（仅当 `BuildConfig.MOCHY_DEFAULT_SERVER_URL.isNotBlank()` 时渲染；开源默认构建为空串，绝不渲染任何硬编码域名）**：
    - 全宽主按钮 `MochyButton(text = "连接官方服务", icon = MochyIconName.ShieldCheck, variant = Primary, size = Large, fillMaxWidth = true)`。
    - 分隔行：左右 `0.5.dp tokens.line` 横线夹居中文字 `"或连接自部署服务器"`（`MochyTypography.caption`，`tokens.ink3`）。
  - **自部署服务器输入区**：
    - 地址框：标签 `"服务器地址"`（`MochyTypography.captionMedium`，`tokens.inkSoft`）+ `MochySurfaceInput`（`placeholder = "https://mochy.example.com"`，`KeyboardOptions(keyboardType = KeyboardType.Uri, imeAction = ImeAction.Go)`，回车直接触发探测，`testTag = "serverConnect.urlField"`）。URL 归一化规则：去首尾空白、去末尾 `/` 与 `/api`；无 scheme 时若为本机回环（`localhost`、`*.localhost`、`127.x.x.x`、`[::1]`）或内网局域网地址（`.local`/`.lan`/`.home.arpa`、RFC 1918 私网段、`100.64.0.0/10`、链路本地与 IPv6 ULA）默认补 `http://`，其余无 scheme 主机默认补 `https://`；用户显式输入的 `http://` 或 `https://` 原样保留（不做仅 HTTPS 硬拒绝）。
    - 备注框：标签 `"备注名称（可选）"` + `MochySurfaceInput`（`placeholder = "例如：家庭实验室"`，`ImeAction.Done`，`testTag = "serverConnect.nameField"`）。
    - 探测按钮：`MochyButton(variant = Quiet, size = Large, fillMaxWidth = true)`，空闲态图标 `MochyIconName.Globe` + `"探测服务器"`；探测中显示 `14.dp` 旋转弧 + `"正在探测服务…"`。
  - **探测成功能力卡片**（当 `probedCapabilities != null && probedCapabilities.identity != "local"` 时展开，`MochyMotion.layout`）：
    - 容器：圆角 `12.dp`，背景 `tokens.fill1`，内边距 `12.dp`，垂直间距 `6.dp`。
    - 首行：`StatusLamp(state = StatusLampState.Ok, size = StatusLampSize.Large)` + 归一化域名（`MochyTypography.bodyMedium`，`tokens.ink`）+ 右侧可选 `MochyBadge(text = "推送", variant = MochyBadgeVariant.Ok)`（当 `capabilities.push == true`）。
    - 次行：`"形态：${formLabel} · 鉴权：${identityLabel}"`（`MochyTypography.caption`，`tokens.ink2`；`form` 映射 `single -> "单机服务"`、`cloud -> "云端多实例"`、`desktop -> "桌面端"`；`identity` 映射 `builtin -> "单密码"`、`oidc -> "OIDC"`、`local -> "本地"`）。
    - 登录主按钮：`MochyButton(text = "使用浏览器安全登录", icon = MochyIconName.Lock, variant = Primary, size = Large, fillMaxWidth = true)`。
- **精确协议握手与安全存储契约**：
  1. **能力探测**：`GET {origin}/api/capabilities` → 解析 `DeploymentCapabilities(form, identity, sandboxes, webSearch, blobPublicUrl, cloudSpace, memory, push, machinesEnabled)`。
  2. **PKCE S256 参数生成（`PKCE.kt`，纯 L0 Kotlin）**：使用 `java.security.SecureRandom` 生成 32 字节随机熵，经 `Base64.getUrlEncoder().withoutPadding()` 编码为 43 字符 `codeVerifier` 与独立 43 字符 `state`；计算 `codeChallenge = base64UrlNoPad(SHA-256(ASCII(codeVerifier)))`（满足 `internal/identity/pkce.go` 43..128 位校验）。
  3. **拉起系统认证页（`CustomTabsAuthLauncher.kt`）**：
     - 构造授权地址：`{origin}/api/auth/authorize?response_type=code&client_id=mochy-android&redirect_uri=mochy%3A%2F%2Fauth%2Fcallback&code_challenge={codeChallenge}&code_challenge_method=S256&state={state}`（当服务端为 `builtin` 时返回自包含密码表单；当服务端为 `oidc` 时由服务端跳转上游 OIDC IdP / `/api/oidc/login` 并复用 `/api/auth/callback` 签发一次性授权码，自部署方无需在 IdP 额外注册 `mochy://` 回调）。
     - 优先通过 `AuthTabIntent.launch(launcher, authorizeUri, "mochy")` 启动；若宿主默认浏览器未实现 Auth Tab，则平滑回退至 `CustomTabsIntent.Builder().setShareState(SHARE_STATE_OFF).build()`，并由 `AndroidManifest.xml` 注册了 `<data android:scheme="mochy" android:host="auth" android:path="/callback" />` 的 `AuthCallbackActivity`（`launchMode="singleTask"`，`exported="true"`）捕获回调 Intent 转交 `AppSessionStore`。
     - 用户主动关闭浏览器标签页（`RESULT_CANCELED`）时静默复位按钮为可点击态，**不弹错误红条**。
  4. **60 秒一次性授权码换票**：校验回调 `queryParameter("state") == pending.state`（常量时间比对，不匹配立即拒绝），调用 `POST {origin}/api/auth/token`，`Content-Type: application/json`，请求体：
     ```json
     {
       "grant_type": "authorization_code",
       "code": "<callback_code>",
       "code_verifier": "<pkce_code_verifier>",
       "redirect_uri": "mochy://auth/callback",
       "client_id": "mochy-android"
     }
     ```
     解析 `200 OK` `{ "access_token": "...", "token_type": "Bearer", "expires_in": 2592000 }`。
  5. **拉取用户身份**：带 `Authorization: Bearer <access_token>` 请求 `GET {origin}/api/auth/userinfo` → `UserInfo(sub, email, emailVerified, name, isAdmin)`。
  6. **硬件背书 Keystore 密文落盘（`KeystoreCredentialStore.kt`）**：
     - 在 `AndroidKeyStore` 下维护别名为 `"mochy.credential.aes256.v1"` 的 `AES/GCM/NoPadding` `SecretKey`（`PURPOSE_ENCRYPT or PURPOSE_DECRYPT`，`KEY_SIZE = 256`，`BLOCK_MODE_GCM`，`ENCRYPTION_PADDING_NONE`）。
     - 每次 `saveToken(serverId, token)` 由 `Cipher.init(ENCRYPT_MODE, secretKey)` 生成随机 `12-byte` IV，存储格式为 `Base64(iv[12] || ciphertext_with_128bit_tag)` 写入专用私有文件；**严禁**将明文 token 写入 `SharedPreferences` 或任何日志；同时提供 `InMemoryCredentialStore` 并用同一套 `CredentialStoreContractTest` 覆盖读写、覆盖、删除与损坏密文失败语义。
- **触觉反馈**：探测成功触发 `TactileEngine.modeToggle()`；登录成功触发 `TactileEngine.runEnded(succeeded = true)`；网络或鉴权报错触发 `TactileEngine.runEnded(succeeded = false)`。

---

### `NAV-03` 本地桌面模式（`identity == "local"`）友好阻断卡片

- [x] **`NAV-03` 本地桌面模式（`identity == "local"`）友好阻断卡片**
- **Web & 后端参考**：`docs/ios-app.md` §2、`internal/host/domain/plan.go`
- **目标 `.kt` 文件**：`android/app/src/main/java/com/mochy/android/shared/serverconnect/ServerConnectCard.kt`
- **分类**：`ANDROID-NATIVE-R2`（`ANDROID-NATIVE-R2-04`：精准识别桌面本机回环实例，阻止无效浏览器跳转）
- **精确视觉与文案**：
  - 触发条件：`GET /api/capabilities` 返回 `identity == "local"`。
  - 容器：圆角 `12.dp`，背景 `tokens.warnSoft`，内边距 `14.dp`，垂直间距 `6.dp`，`testTag = "serverConnect.localModeNotice"`（展示此卡片时抑制常规 `dangerSoft` 错误条）。
  - 标题行：`Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically)`：`MochyHugeicon(MochyIconName.Monitor, size = 15.dp, tint = tokens.warnInk)` + `"该服务运行在本地桌面模式（local）"`（`MochyTypography.bodyMedium`，`tokens.warnInk`）。
  - 说明正文：`"桌面版仅监听本机回环地址，未开启远程鉴权。请在单机或云端服务器启用内置密码（builtin）或 OIDC 登录后再从 Android 设备连接。"`（`MochyTypography.caption`，`tokens.ink2`）。
- **触觉反馈**：触发阻断时调用 `TactileEngine.runEnded(succeeded = false)`。

---

### `NAV-04` 多服务器档案列表、缓存优先鉴权初始化与 `(serverId, userSub)` 原子重置

- [x] **`NAV-04` 多服务器档案列表、缓存优先鉴权初始化与 `(serverId, userSub)` 原子重置**
- **Web 参考**：`web/docs/behavior/navigation.md` §4（「普通导航有缓存身份就不等网络，只有 401 才算没登录」）
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/shared/serverconnect/SavedServersSection.kt`
  - `android/app/src/main/java/com/mochy/android/transport/auth/ServerRegistryPersistence.kt`
  - `android/app/src/main/java/com/mochy/android/stores/AppSessionStore.kt`
  - `android/app/src/main/java/com/mochy/android/app/AppContainer.kt`
- **分类**：`ANDROID-NATIVE-R2`（`ANDROID-NATIVE-R2-04`）
- **精确行为与状态机规范**：
  1. **已保存服务器列表（`SavedServersSection.kt`）**：当 `servers.isNotEmpty()` 时展示组标题 `"已保存的服务器"`（`MochyTypography.caption`，`tokens.ink3`），每行高 `52.dp`、圆角 `12.dp`、背景 `tokens.fill1`（当前激活服为 `tokens.selectedSurface` + 右侧 `MochyHugeicon(MochyIconName.Check, 16.dp, tokens.accentInk)`），展示备注名/域名、最后登录账号邮箱/名称与右滑/尾端移除按钮。
  2. **缓存优先首帧放行（零白屏等待）**：
     - 冷启动若 `activeServerId` 在 `KeystoreCredentialStore` 中有非空令牌且本地存有上次 `UserInfo` 缓存，**首帧同步进入 `SessionState.Ready(server, cachedUser, isProvisional = false)`**，直接渲染主界面，绝不阻塞在 `/api/auth/userinfo` 网络请求上。
     - 后台并发发起 `GET /api/auth/userinfo`（仅对网络 IO 异常与超时重试 **2 次**，间隔 **`400ms`**）与 `GET /api/capabilities`：
       - 返回 `200 OK`：静默更新 `UserInfo`；若返回的 `sub` 与缓存 `sub` 不同（服务端同 token 极少见换绑，或同服重新登录了另一账号），触发下述原子状态重置。
       - 返回 **`401 Unauthorized`**：唯一判定掉登录的条件！清除该服 Keystore 令牌，保留 `lastAccountOwner = cachedUser.sub`（供同号重登恢复草稿），状态切至 `SessionState.SignedOut(server, reason = "登录已失效，请重新登录")`。
       - 网络断开 / DNS 失败 / `5xx` / 超时：保留缓存身份并标记 `isProvisional = true` 继续正常使用缓存会话与列表，**绝不把离线误判为掉登录**。
  3. **`(serverId, userSub)` 原子状态隔离与协程取消（`AppContainer.kt`）**：
     - `AppContainer` 为每一个激活的 `(serverId, userSub)` 二元组创建专属子 `CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)`。
     - 当切换服务器、退出登录（最佳努力调用 `POST /api/auth/logout` 及 `DELETE /api/push/devices/{deviceId}`）或切换账号时：**第一步立即 `cancel()` 旧二元组 `CoroutineScope`**（瞬时掐断所有在途 SSE 活动流、对话流、搜索防抖与延迟写盘任务，杜绝旧账号数据串写入新账号缓存）；**第二步原子重建** `ConversationListStore`、`DraftStore`、`ChatSessionStore`、`ConversationMapStore`、`SessionPanelStore`、`AgentCatalogStore`、`CloudSpaceStore`、`EnvironmentsStore`、`SettingsStore` 并清空 `AppNavigationState` 全部 4 个 Tab 的返回栈。
- **触觉反馈**：切换已保存服务器触发 `TactileEngine.branchSwitchTick()`。

---

## §2 悬浮玻璃四标签底栏坞、路由记忆、冷启动与预测式返回

### `NAV-05` 能力门控四标签悬浮磨砂底栏坞（`消息` / `文件空间` / `环境` / `设置`）

- [x] **`NAV-05` 能力门控四标签悬浮磨砂底栏坞（`消息` / `文件空间` / `环境` / `设置`）**
- **Web 参考**：`web/src/components/chat/SidebarNavBar.vue`、`web/src/layout/useSidebarCapabilities.ts`、`web/docs/design-system.md` §4–5
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/shared/navigation/AppDockTab.kt`
  - `android/app/src/main/java/com/mochy/android/shared/navigation/FloatingGlassDock.kt`
  - `android/app/src/main/java/com/mochy/android/shared/navigation/MochyRegularSplitLayout.kt`
  - `android/app/src/main/java/com/mochy/android/shared/navigation/RegularGlassNavBars.kt`
  - `android/app/src/main/java/com/mochy/android/shared/navigation/RegularCollapsedGlassNavCapsule.kt`
  - `android/app/src/main/java/com/mochy/android/app/RegularWorkspaceShell.kt`
  - `android/app/src/main/java/com/mochy/android/app/RootKeyboardDispatch.kt`
  - `android/app/src/main/java/com/mochy/android/stores/CapabilitiesStore.kt`
- **分类**：`ANDROID-NATIVE-R1`（`ANDROID-NATIVE-R1-01`：Edge-to-Edge 悬浮磨砂胶囊底栏坞，内部标签、顺序、色彩与能力门控严格 `WEB-PIXEL-PARITY`）
- **精确几何与材质规格（1:1 对应 `SidebarNavBar.vue`）**：
  - 外胶囊容器：高度固定 **`56.dp`**，外圆角 `RoundedCornerShape(percent = 50)`（全胶囊），四周内边距 `4.dp`，内部子项水平间距 `4.dp`（`gap-1`）；定位在屏幕底部居中，距 `WindowInsets.navigationBars` 上沿 `8.dp`，左右最小屏距 `16.dp`，最大总宽 `420.dp`。
  - 外框材质：`MochyGlassModifiers.popoverGlass`（`tokens.popoverGlass` 浅 `0.74f` / 深 `0.80f` + `20.dp` 背景模糊 + 饱和度 `1.25x / 1.15x`）+ 135° `MochySpecularRim.Standard` + `MochyElevation.Elev2`（降透明模式退回 `tokens.raisedSolid`）。
  - 单个标签胶囊按钮（`weight(1f)`，高 **`48.dp`**，圆角 `RoundedCornerShape(percent = 50)`，与外胶囊 `28 - 4 = 24.dp` 精确同心，垂直居中排布，图标与文字间距 `4.dp`）：
    - 图标：`20×20.dp` `MochyHugeicon(tab.icon, size = 20.dp, filled = isSelected)`。
    - 文字：字号 `11.sp`，**行高显式收紧至 `12.sp`**（对齐 Web `text-meta leading-3`，消除字形下方多余空带将图标顶向胶囊上缘的问题），选中态 `FontWeight.Medium (500)`，未选态 `FontWeight.Normal (400)`。
    - 颜色与底板：**当前选中项底板为中性 `tokens.selectedSurface`（`= tokens.fill2`）**，图标与文字为 `tokens.accentInk`；未选中项底透明（按压态 `tokens.fill1`），图标与文字为 `tokens.ink2`（严禁用 `accentFill1` 涂底板，严禁叠加 Material 水波纹）。
- **四标签定义与能力门控状态机**：
  1. `AppDockTab.MESSAGES`：文案 `"消息"`，图标 `MochyIconName.MessageSquare`（MingCute `chat-1-line` 描边/实心），**常驻显示**。
  2. `AppDockTab.CLOUD_SPACE`：文案 `"文件空间"`，图标 `MochyIconName.Cloud`（描边/实心），仅当 `capabilities.cloudSpace == true` 时显示。
  3. `AppDockTab.ENVIRONMENTS`：文案 `"环境"`，图标 `MochyIconName.Server`（描边/实心），仅当 `capabilities.sandboxes.isNotEmpty() || capabilities.machinesEnabled` 时显示。
  4. `AppDockTab.SETTINGS`：文案 `"设置"`，图标 `MochyIconName.Settings`（描边/实心），**常驻显示**，恒排最右。
  - **防闪烁缓存与降级回落**：`CapabilitiesStore` 按 `serverId` 持久化 `lastKnownCapabilities`；首次连接未知服务器且缓存未命中时，`文件空间` 与 `环境` 默认隐藏（拿到响应后再平滑展开，防止首帧闪出又消失）；若服务端能力变更导致当前 `selectedTab` 被门控隐藏，自动回落至 `AppDockTab.MESSAGES`。
  - **自动隐藏规则与三档宽屏切换**：
    - `COMPACT`（`width < 600dp || height < 480dp`）：渲染底部悬浮玻璃坞；当 `AppNavigationSnapshot.isInChatDetail == true` 处于具体会话/新会话草稿详情页（`ChatScreen`），或 Layer-3 全屏覆盖层（`WorkspaceOverlayEntry`、`ConversationMapOverlay`、`ImageLightboxOverlay`）打开时，底栏坞完全隐藏，将全部纵向空间留给对话与键盘。
    - `REGULAR_MEDIUM`（`600dp ≤ width < 1024dp && height ≥ 480dp`）与 `REGULAR_EXPANDED`（`width ≥ 1024dp && height ≥ 480dp`）：隐藏底部悬浮坞，Regular 外壳（`RegularWorkspaceShell.kt`）位于 `statusBars`/`captionBar` 之下与 `navigationBars` 之上并统一施加 `8.dp` 外边距（`displayCutout` 水平避让），与 iOS 1:1 统一采用 **Scheme A Regular Liquid Glass 导航胶囊**（彻底移除外层桌面式左侧竖向导航轨；`RootKeyboardDispatch.kt` 负责 `MochyImeComposingTracker` 与 `handleRootKeyEvent` 快捷键调度）：
      - **主列可见态（并排停靠或 `<700dp` `popoverGlass` 覆层抽屉卡片内）**：`MochyRegularSplitLayout.kt` 在主列顶部统一渲染 `44.dp` 高 Liquid Glass 分段导航条（`padding(start = 12.dp, end = 12.dp, top = 8.dp, bottom = 6.dp)`，与右侧详情顶栏 `y = 8.dp` 齐平）：左侧 `Modifier.weight(1f)` 为 `44.dp` `popoverGlass` 分段胶囊（`4.dp` 内边距，`Elev1` + 135° 高光边），选中项为 `36.dp` 同心胶囊（`tokens.selectedSurface` + `Elev0`）配 `17.dp` 实心图标与两字短标签（`消息`/`空间`/`环境`/`设置`，`tokens.accentInk`），未选项为 `18.dp` 线框图标（`tokens.ink2`，`MESSAGES` 有未读时叠 `6.dp` `tokens.accent` 圆点）；右侧为 `38.dp` 视觉圆（`44.dp` 热区）`PanelLeft` 折叠按钮。全部 4 个目的地在 `isRegularShell == true` 下均省略主列内冗余页面大标题。
      - **主列折叠态（或 `<700dp` 覆层收起态）**：全部 4 个目的地详情顶栏左上内联渲染紧凑 `~84×44.dp` `islandGlass` 折叠导航胶囊（左 `42×44.dp` `PanelLeft` 展开钮 + 中 `1×18.dp` `tokens.line` 竖线 + 右 `42×44.dp` 当前目的地实心图标 + `popoverGlass` 下拉菜单切换全部能力门控目的地，经 `onSelectTab` 完整保留脏设置放弃确认守卫）；聊天详情页主列停靠可见时省略标题胶囊内重复 `PanelLeft` 钮，折叠态将该胶囊内联排在标题胶囊左侧同一 `Row` 内绝不重叠。
      - **全部 4 个 Regular 目的地（消息 / 文件空间 / 环境 / 设置）均支持按标签页独立折叠的主列**（`<760dp` 宽 `256dp`、`760..1099dp` 宽 `284dp`、`≥1100dp` 宽 `308dp`；`<700dp` 倾向覆层，支持 `Ctrl/Meta+Shift+S` 与胶囊按钮切换，遇垂直 `FoldingFeature` 时接缝吸附物理铰链）与四个目的地统一的 **`20.dp`（`MochyRadius.Xxl`）圆角详情主板**；当 `tier == REGULAR_EXPANDED` 且避让铰链后的实测详情板宽 `≥ 760.dp` 时，`Messages`、`CloudSpace` 与 `Environments` 均在 `20.dp` 外层详情玻璃主板内部右侧以 **`.inspector-sheet--inset` 二层同心抬起卡片**停靠 `FilePreview`（及 `Messages` 上的 `ToolSource`）（`12.dp` 圆角 `MochyRadius.Lg` = `20 - 8`，边距 `start = 4.dp, top = 8.dp, end = 8.dp, bottom = 8.dp`，表面 `tokens.inspectorSheet`、降透明 `tokens.raisedSolid`，阴影 `Elev0`，零描边零竖向分割线；托管预览/工具原文采用透明背板、不放左侧 `←` 返回箭头而改为右上 `✕` 关闭按钮），低于 `760.dp` 时退回全屏/抽屉覆层。
    - **硬件快捷键与指针交互**：外接键盘支持 `Ctrl/Meta+1..4` 切主目的地、`Ctrl/Meta+,` 打开设置、`Ctrl/Meta+N` 新建对话、`Ctrl/Meta+Shift+S` 在全部 4 个 Regular 目的地按标签页独立展开/收起主列、`Ctrl/Meta+F` 聚焦侧栏搜索；导航项与列表行支持指针悬停淡底（`tokens.fill1`）与鼠标右键弹出同一套 Mochy 磨砂上下文菜单。
- **触觉与手势**：切换标签触发 `TactileEngine.branchSwitchTick()`；在根列表页再次点击当前已选中的标签，平滑将对应列表滚回顶部。

---

### `NAV-06` 每 Tab 独立路由栈与位置记忆（Per-Tab Navigation Memory）

- [x] **`NAV-06` 每 Tab 独立路由栈与位置记忆（Per-Tab Navigation Memory）**
- **Web 参考**：`web/docs/behavior/navigation.md` §1（「主导航记住各自上次打开的位置」）
- **目标 `.kt` 文件**：`android/app/src/main/java/com/mochy/android/app/AppNavigationState.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **精确状态契约**：
  - `AppNavigationState`（状态快照 `AppNavigationSnapshot`，定义于 `app/AppNavigationPersistence.kt`）与各目的地 Store 为 4 个主目的地维护互不干扰的位置记忆：
    - 聊天目的地：由 `AppNavigationSnapshot` 持久字段 `activeBranchId`、`isComposingNewDraft`、`isInChatDetail`、`rememberedChatBranchId` 与 `workspaceOverlaysByTab[AppDockTab.MESSAGES]` 表示（覆盖侧栏列表、已打开分支、新会话草稿及聊天内独立工作区覆层栈）；
    - 文件空间目的地：由 `CloudSpaceStore` 记住当前目录路径 `currentPath`，并由 `workspaceOverlaysByTab[AppDockTab.CLOUD_SPACE]` 记住上次打开的 `WorkspaceOverlayEntry.FilePreview`（切回「文件空间」时重新校验并加载最新预览，关闭预览后以新位置为准）；
    - 环境目的地：由 `EnvironmentsStore` 记住上次选中的设备或沙箱 ID（`selectedEnvironmentId`）及按环境记忆的激活子页签（`selectedWorkTabByEnvId`：`FILES` / `TERMINAL` / `PORTS`），并由 `workspaceOverlaysByTab[AppDockTab.ENVIRONMENTS]` 保留打开的远程文件预览；
    - 设置目的地：由 `SettingsStore` 与 `SettingsScreen` / `SettingsEditorRoutes` 记住上次所在的 `SettingsSection` 与多级下钻编辑路由（如 `渠道 → 某渠道 → 模型绑定`）。
  - **折/展与缩放无损延续（`configChanges`）**：`AppNavigationState` 维护 `isRegularShellActive` 与 `isMasterSidebarCollapsed`，通过 `syncLayoutMode(isRegularShell, hasDraftContent)` 在 `COMPACT ↔ REGULAR` 之间无缝切换——当前选中会话、未发送草稿、分支状态、SSE/WebSocket 活动流与列表滚动位置完整保留不重建；`REGULAR` 模式下主列折叠态跨目的地持久化。
  - **记忆边界**：只记录成功落地的页面；一次性瞬态弹窗（如设备配对向导 `PairingSheet`、删除确认框）切走或重进时绝不重放；外部深链（如通知点击 `mochy://branch/{branchId}`）或应用内显式跨 Tab 跳转（如文件空间点「引用到对话」、会话面板点「管理 Agent / 管理模型」）直接覆盖目标 Tab 状态。

---

### `NAV-07` 冷启动同步直达上次会话与本地历史缓存原地对账

- [x] **`NAV-07` 冷启动同步直达上次会话与本地历史缓存原地对账**
- **Web 参考**：`web/docs/behavior/navigation.md` §3
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/transport/local/LastConversationCache.kt`
  - `android/app/src/main/java/com/mochy/android/stores/ChatSessionStore.kt`
  - `android/app/src/main/java/com/mochy/android/app/MochyRootShell.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **精确冷启动与对账状态机**：
  1. **首帧直达无转场等待**：进程冷启动且非外部深链启动时，若当前 `(serverId, userSub)` 持久化了非空 `lastOpenedBranchId`，在首帧组合前同步设置栈底为 `SidebarList`、栈顶为 `OpenBranch(lastOpenedBranchId)` 且 `isColdStartRestore = true`（禁用首帧推入滑动动画）；打开空草稿或主动返回侧栏列表时立即清除 `lastOpenedBranchId`。
  2. **本地单分支缓存先绘后对账（`LastConversationCache.kt`）**：
     - 按 `(serverId, userSub)` 隔离仅缓存最后打开那一条真实分支的消息 JSON，总字符数超过 **`1,000,000`（`MAX_CHARS`）** 时跳过写盘以防内存与 I/O 膨胀。
     - 打开该会话时首帧立即渲染缓存消息（无全屏加载遮罩），同时后台强制请求 `GET /api/branches/{branchId}/messages`；响应到达后按稳定消息行 ID **原地差分更新**（内容未变的行不触发重组与气泡 `pop` 入场重播）；网络失败时保留缓存画面在屏。
  3. **`404` 与 `403` 精确语义区分**：
     - 读取历史返回 **`404`** 且请求的是该列表条目自身的分支（`requestedBranchId == activeConversationId`）：判定该会话已在别处被删除，立即从 `ConversationListStore` 移除并退回侧栏列表。
     - 读取地图历史节点对应的旧分支返回 `404`：**不删除**当前会话条目。
     - 返回 **`403`**：会话区内联展示无权访问空态 `"无权访问该会话"`。
  4. **草稿采纳路由替换（`Draft Adoption`）**：新会话草稿发出第一条消息收到服务端 `202` 返回真实 `branchId` 时，若用户仍停留在 `OpenDraft(draftKey)`，原地**替换（replace，非 push）**为 `OpenBranch(branchId)`，使预测式返回手势直接退回侧栏列表，绝不退回一份已作废的空草稿；若用户在 `202` 到达前已返回列表或切去别的会话，则不动当前路由。

---

### `NAV-08` Android 15/16 预测式返回（`PredictiveBackHandler`）全栈编排与 `instantBack`

- [x] **`NAV-08` Android 15/16 预测式返回（`PredictiveBackHandler`）全栈编排与 `instantBack`**
- **Web 参考**：`web/docs/behavior/navigation.md` §2（`backInApp`、`useNativeTraversal`、`instantBack`、`useHistoryLayer`）
- **目标 `.kt` 文件**：`android/app/src/main/java/com/mochy/android/shared/navigation/PredictiveBackModifiers.kt`
- **分类**：`ANDROID-NATIVE-R1`（`ANDROID-NATIVE-R1-04`）
- **6 级严格返回拦截优先级（自顶向下，仅最高活跃层启用 `PredictiveBackHandler(enabled = true)`）**：
  1. **优先级 1 — 瞬态菜单与模态弹窗**：`MessageMenuOverlay`、选择器浮层、`SaveAgentDialog`、`MochyConfirmDialog`、`PairingSheet`、`OnboardingScreen(isSheetMode = true)`（添加服务器抽屉）。
  2. **优先级 2 — Layer-3 LIFO 工作区覆盖栈（`workspaceOverlays`）**：若栈非空（当前承载 `FilePreviewPane` 与 `ToolSourcePane`），侧滑返回仅弹出栈顶这一个面板露出下一层，栈空才交还底层页面。
  3. **优先级 3 — 2D 会话地图（`ConversationMapOverlay`）**：若处于单轮「工作详情（`scopeId != null`）」态，第一次返回先退回「会话总览」并恢复总览镜头；已处于总览态则关闭会话地图回到对话页。
  4. **优先级 4 — 聊天多选分享预览或 `SessionPanel`**：分享预览开启时退出分享预览；`SessionPanel` 若处于二级/一级下钻页（`imageModel -> tools -> root`）逐级退回，顶层关闭面板。
  5. **优先级 5 — 二级详情页回根列表**：`ChatScreen` 退回 `SidebarScreen`；设置子页按 `depth` 逐级退回至设置根页（若有未保存表单变更则弹出放弃确认守卫）；文件空间子目录逐级退回上级目录；环境详情页退回环境主列表。
  6. **优先级 6 — 根列表交还系统**：四个主 Tab 处于各自根视图时禁用内部拦截，交由 Android 15/16 系统展示返回主屏幕预测动画。
  - **`REGULAR` 宽屏返回差异**：当 `isRegularShellActive == true` 时，`handleBackStep()` 依次弹出灯箱 → 配对抽屉 → 工作区覆盖栈；若当前不在 `MESSAGES` 标签则切回 `MESSAGES`；已处于 `MESSAGES` 根态时返回 `false`，**绝不把活跃会话详情弹出成空白右侧面板**。
- **跟手形变与 `instantBack` 零二次动画铁律**：
  - 手指从屏幕左/右边缘向内滑动期间，`PredictiveBackHandler` 收集 `Flow<BackEventCompat>`：顶层卡片按 `scale = 1f - 0.08f * progress`（最小 `0.92f`）、水平跟手位移 `translationX = (if (swipeEdge == EDGE_LEFT) 1f else -1f) * 28.dp.toPx() * progress`、圆角渐增至 `24.dp` 实时露出垫在底下的侧栏列表；中途反向松手（`CancellationException`）按 `MochyMotion.layout` 弹簧平滑回弹至全屏。
  - 手势提交完成退回侧栏列表时，标记本帧 `skipEnterAnimation = true`：侧栏会话行直接静止落位，**严禁重播列表首次挂载的错峰上移入场动画**；点击左上角返回按钮则走 `MochyMotion.layout` 标准应用内退场滑动（对齐 Web `backInApp`）。

---

### `NAV-09` 全局主题、浅色风格、界面阴影与侧栏偏好实时联动

- [x] **`NAV-09` 全局主题、浅色风格、界面阴影与侧栏偏好实时联动**
- **Web 参考**：`web/src/shared/stores/preferenceStore.ts`、`web/src/components/chat/SettingsPanel.vue`
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/stores/PreferencesStore.kt`
  - `android/app/src/main/java/com/mochy/android/designsystem/tokens/MochyTheme.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **绑定契约**：
  - 本地视觉偏好由 `LocalPreferencesPersistence` 即时读写并在 `MochyTheme` 顶层派生 `MochyTokens` 注入 `CompositionLocalProvider(LocalMochyTokens provides tokens)`，切换 `themeMode`（`System/Light/Dark`）、`accentSelection`（9 套预设 + 自定义色）、`lightStyle`（`Clear/Classic`）、`showShadow`、`conversationListCompact`、`hideSubagentConversations`、`conversationRunningHalo`、`sessionPanelLayout` 时全应用单帧无闪烁重绘。
  - 服务端同步偏好通过 `GET / PUT /api/v1/preferences`（或 `/api/preferences`）同步，且当侧栏活动流收到 `pref-changed` SSE 事件时自动后台拉取最新服务端偏好合并。

---

## §3 「消息」侧栏顶栏、活动流状态与服务端防抖搜索（Sidebar Header, Feed & Search）

### `SB-01` 侧栏顶栏容器与标题排版几何

- [x] **`SB-01` 侧栏顶栏容器与标题排版几何**
- **Web 参考**：`web/src/components/chat/ChatSidebar.vue`（`.sidebar-header`）
- **目标 `.kt` 文件**：`android/app/src/main/java/com/mochy/android/features/sidebar/SidebarTopBar.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **精确布局结构**（`COMPACT` 保留 `20.sp` `"消息"` 标题行 + 下方 `40.dp` 搜索栏；`REGULAR` 档位下由于主列顶部已由 Scheme A `44.dp` 分段导航胶囊展示 `"消息"`，`SidebarTopBar` 省略冗余的 `"消息"` 大标题行，紧接导航胶囊下方以紧凑单行排布 `SidebarSearchBar(weight(1f))` + `44×44.dp` `+` 磨砂圆钮，同步状态与 `servers.size > 1` 多服切换药丸按需紧邻呈现）：
  ```text
  COMPACT 档位：
  Column(
    modifier = Modifier
      .fillMaxWidth()
      .statusBarsPadding()
      .padding(start = 16.dp, end = 16.dp, top = 8.dp, bottom = 12.dp),
    verticalArrangement = Arrangement.spacedBy(12.dp)
  ) {
    Row(height = 44.dp, verticalAlignment = Alignment.CenterVertically) {
      Row(alignByBaseline, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        Text("消息", style = MochyTypography.displayXL, letterSpacing = (-0.5).sp, color = tokens.ink)
        FeedStatusBadge(...)          // SB-02
        if (servers.size > 1 && activeServer != null) {
          MultiServerSwitcherPill(...) // SB-03（单服务器时严禁渲染）
        }
      }
      Spacer(Modifier.weight(1f))
      MochyIconButton(..., isIsland = true) // SB-04（44x44.dp 热区 / 38x38.dp 磨砂圆钮）
    }
    SidebarSearchBar(height = 40.dp) // SB-05
  }

  REGULAR 档位（紧接顶部 44.dp Scheme A 分段导航胶囊下方）：
  Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
    // 可选状态/多服辅助行：仅 syncing/offline 或 servers.size > 1 时显示
    Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
      SidebarSearchBar(Modifier.weight(1f), height = 40.dp) // SB-05
      MochyIconButton(..., isIsland = true)                 // SB-04
    }
  }
  ```

---

### `SB-02` 活动流增量协议、`20s` 静默断线检测与 `1s` 延迟 `收取中` / 立即 `未连接`

- [x] **`SB-02` 活动流增量协议、`20s` 静默断线检测与 `1s` 延迟 `收取中` / 立即 `未连接`**
- **Web 参考**：`web/docs/behavior/sessions.md` §1–3、`web/src/features/chat/composables/useConversationActivity.ts`、`ChatSidebar.vue`
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/transport/api/ActivityStreamClient.kt`
  - `android/app/src/main/java/com/mochy/android/stores/ConversationListStore.kt`
  - `android/app/src/main/java/com/mochy/android/features/sidebar/SidebarTopBar.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **活动流协议与状态收敛契约**：
  1. **SSE 增量连接**：发起 `POST /api/activity/stream`（兼容回退 `GET /api/v1/sessions/activity/events`），请求体 `{ "limit": 50, "known": { "<tree_id>": <version> } }`：
     - `snapshot` 事件：权威全量树集合；本地持有但不在快照内且连接期间未收到增量更新的树视为已在别处删除，移出列表（**正在当前屏幕打开或正在本端流式生成的条目保留至用户离开，并强制显示为非运行态**）。
     - `trees` 增量事件：仅当 `incomingTree.version > localVersion` 时整组替换该树的 `branches`（`version <= localVersion` 直接丢弃防乱序旧包覆盖）；`deleted == true` 移除该树。
     - **单一运行态真相源**：列表与会话页共用 `ConversationListStore.activities`；本端对话流刚收到 `RUN_FINISHED` 的 `runId` 记入 `recentlyEndedRunIds`，即使活动流晚 `20ms` 仍报 `active_run == runId` 也立即视为已结束空闲；本端正在流式输出的会话保留本端实时 `lastMessage` 不被服务端未落库旧摘要覆盖。
  2. **`20s` 静默看门狗与指数重连**：
     - 服务端每 `2s` 发送一条 SSE 保活注释；应用处于前台（`Lifecycle.State.STARTED`）期间，每收到任意字节重置计时器，连续 **`20,000ms`（`ACTIVITY_SILENCE_MS`）** 无字节到达立即判定假活断线并重连；退至后台时暂停静默判死，回到前台或 `ConnectivityManager.NetworkCallback` 报告网络恢复时若距上次收包已超窗口立即重连。
     - 重连退避间隔：`1000ms → 2000ms → 4000ms`（封顶 **`4000ms`**），收到权威 `snapshot` 后立即重置为 `1000ms`。
  3. **标题旁内联状态徽标（`FeedStatusBadge`）**：
     - `manualSyncing == true`（用户主动下拉刷新中）或 `feedState == Live`：**完全隐藏**。
     - `feedState == Syncing`（自动重连中）：启动 **`1000ms` 延迟计时器**，若 1 秒内连上则零闪烁不出现；满 `1000ms` 仍未连上时按 `MochyMotion.fade`（`160ms`）淡入 `Row(spacedBy = 3.dp)`：`12×12.dp` 旋转弧（`1.6.dp` 线宽，`0.9s` 周期）+ `"收取中"`（`MochyTypography.captionMedium`，`lineHeight = 12.sp`，`tokens.ink2`）。
     - `feedState == Offline`（连接报错或 `20s` 超时断开）：**零延迟立即显示** `"未连接"`（无转圈图标，`MochyTypography.captionMedium`，`tokens.dangerInk`），点击可立即触发一次手动重连。

---

### `SB-03` 条件性多服务器切换药丸（单服务器强制隐藏规则）

- [x] **`SB-03` 条件性多服务器切换药丸（单服务器强制隐藏规则）**
- **目标 `.kt` 文件**：`android/app/src/main/java/com/mochy/android/features/sidebar/SidebarTopBar.kt`
- **分类**：`ANDROID-NATIVE-R2`（`ANDROID-NATIVE-R2-04`）
- **精确显隐与视觉规格**：
  - **硬性显隐铁律**：**仅当 `servers.size > 1` 时渲染！** 当 `servers.size <= 1` 时彻底不挂载，保持与 Web 完全一致的纯净「消息」标题栏。
  - 胶囊尺寸与内容：高 `26.dp`，`RoundedCornerShape(percent = 50)`，背景 `tokens.fill1`（展开态 `tokens.fill2`），内边距 `start = 6.dp, end = 8.dp`，内部 `Row(spacedBy = 4.dp, verticalAlignment = CenterVertically)`：
    - `StatusLamp(state = when (feedState) { Live -> StatusLampState.Ok; Syncing -> StatusLampState.Run; Offline -> StatusLampState.Danger }, size = StatusLampSize.Regular)`
    - 当前服务器显示名（`MochyTypography.captionMedium`，`tokens.ink2`，`maxLines = 1`，最大宽 `120.dp`）
    - `MochyHugeicon(MochyIconName.ChevronDown, size = 12.dp, tint = tokens.ink3)`
  - 点击弹出 `MochyGlassModifiers.popoverGlass` 下拉菜单（圆角 `12.dp`，`Elev2`）：列出全部已保存服务器（当前服右侧显示 `Check` `tokens.accentInk`）+ `1.dp tokens.line` 分隔线 + `"添加服务器…"`（`MochyIconName.Plus`，点击打开 `OnboardingScreen(isSheetMode = true)`）。

---

### `SB-04` 右上 `44×44.dp` 磨砂玻璃新建对话 `+` 圆钮

- [x] **`SB-04` 右上 `44×44.dp` 磨砂玻璃新建对话 `+` 圆钮**
- **Web 参考**：`web/src/components/chat/ChatSidebar.vue`（`.sidebar-create`）
- **目标 `.kt` 文件**：`android/app/src/main/java/com/mochy/android/features/sidebar/SidebarTopBar.kt`
- **分类**：`ANDROID-NATIVE-R1`
- **精确规格**：
  - 外触控热区 `44×44.dp`（居中承载 `38×38.dp` `CircleShape` 磨砂玻璃岛：`MochyGlassModifiers.islandGlass` + 135° `MochySpecularRim.Standard` + `Elev0`，按压态 `tokens.islandHover`）。
  - 图标：`MochyHugeicon(MochyIconName.Plus, size = 18.dp, tint = tokens.accentInk, strokeWidth = 1.8f)`；无障碍 `contentDescription = "新建对话"`，`testTag = "conversationList.newChatButton"`。
  - 点击动作：收起任何已左滑展开的行（`openRowId = null`）、清除搜索框焦点、调用 `DraftStore.ensureEmptyDraft()` 并导航进入该新草稿页，触发 `TactileEngine.modeToggle()`。

---

### `SB-05` `MochySurfaceInput` 搜索框与 `200ms` 服务端防抖搜索

- [x] **`SB-05` `MochySurfaceInput` 搜索框与 `200ms` 服务端防抖搜索**
- **Web 参考**：`web/src/features/chat/composables/useSidebarSearch.ts`、`ChatSidebar.vue`
- **目标 `.kt` 文件**：`android/app/src/main/java/com/mochy/android/features/sidebar/SidebarSearchBar.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **精确几何与交互状态机**：
  - 尺寸：高 **`40.dp`**，全宽，圆角 `8.dp`（`rounded-md`），左侧 `12.dp` 处放置 `16×16.dp` `MochyHugeicon(MochyIconName.Search)`（失焦 `tokens.ink3`，聚焦 `tokens.ink2`），文本左内距 `36.dp`，右侧非空时显示 `32×32.dp` 清除热区（`MochyHugeicon(MochyIconName.XCircle, 15.dp, tokens.ink3)`；在途请求时叠显 `13.dp` 旋转弧）。
  - 表面过渡：静止态 `tokens.fill1` 零边框，placeholder `"搜索对话"`（`MochyTypography.body`，`tokens.ink3`）；聚焦态 `160ms fade` 升至 `tokens.field` + `1.dp tokens.mark` 内描边 + `3.dp tokens.fill1` 外柔光环。
  - 防抖与请求：`query.trim()` 非空时经 **`200ms` 协程 `debounce`** 发起 `GET /api/activity/search?q=<encoded>&limit=100`（输入变化或清空立即 `cancel()` 上一次在途请求）；进入搜索时列表自动滚回顶部并收起左滑行。
  - 曾用名命中展示：若服务端搜索结果命中分支历史标题 `previous_titles`（且与当前 `title` 不同），行副标题（紧凑模式为标题尾）优先显示 `"曾用名：$matchedTitle"`。
  - 空态与错误态（`SidebarListParts.kt`）：
    - 搜索加载中且尚无结果：居中 `12.dp` 旋转弧 + `"正在搜索"`（`MochyTypography.caption`，`tokens.ink3`）；
    - 离线时搜索：居中 `"当前未连接，无法搜索历史对话"`；
    - 请求失败：居中 `"搜索失败，请稍后重试"`；
    - 零匹配结果：`"没有找到对话"`。

---

### `SB-06` 手机顶部下拉刷新（`64.dp` 阈值重连同步）

- [x] **`SB-06` 手机顶部下拉刷新（`64.dp` 阈值重连同步）**
- **Web 参考**：`web/docs/behavior/sessions.md` §3、`web/src/shared/composables/usePullToRefresh.ts`
- **目标 `.kt` 文件**：`android/app/src/main/java/com/mochy/android/features/sidebar/SidebarScreen.kt`
- **分类**：`ANDROID-NATIVE-R2`
- **精确规格**：
  - 在会话列表顶部处于 `firstVisibleItemIndex == 0 && firstVisibleItemScrollOffset == 0` 时，纵向向下拉动超过 **`64.dp`（`PULL_THRESHOLD`）** 松手触发手动刷新槽位（高度平滑撑开 `36.dp`，居中渲染 `16.dp` `tokens.accentInk` 旋转弧，无障碍播报 `"正在刷新"`）；若起手第一段位移偏向横向（`abs(dx) > abs(dy)`），立即判定为行左滑手势而非下拉刷新。
  - 触发时：收起 `openRowId = null`，置 `manualSyncing = true`（互斥隐藏 `SB-02` 标题旁的 `"收取中"`），调用 `ConversationListStore.syncFeed()` 重建活动流连接并在收到权威 `snapshot` 或报错后置 `manualSyncing = false`。

---

## §4 会话列表置顶底板、日期标尺、草稿行与三密度行渲染

### `SB-07` 置顶统一底板（Pinned Backing Plate）与墨色自动提档

- [x] **`SB-07` 置顶统一底板（Pinned Backing Plate）与墨色自动提档**
- **Web 参考**：`web/src/components/chat/ChatSidebar.vue`（`.pinned-conversations`、`computePinnedGroups`）
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/features/sidebar/PinnedConversationsPlate.kt`
  - `android/app/src/main/java/com/mochy/android/features/sidebar/SidebarScreen.kt`
  - `android/app/src/main/java/com/mochy/android/domain/chat/ConversationLabelRules.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **精确规格**：
  - 所有连续 `place.underPin == true` 的行（含置顶主线及其下方展开的子分支行）包裹在同一块连续底板内：背景 `tokens.fill1`（零描边零外阴影），外圆角 **`10.dp`**，内部四周 `2.dp` 留白使内部 `8.dp` 圆角行精确同心（`10 - 2 = 8`），行间距 `2.dp`，底板下外边距 `4.dp`。
  - **墨色自动提档**：整块置顶底板包裹在 `CompositionLocalProvider(LocalMochyTokens provides tokens.withPromotedQuietInk())` 内，使底板上所有原本读 `tokens.ink3` 的时间戳与微计数自动升为 `tokens.ink2`（确保对比度 `>= 5.5:1`）。
  - 动效：置顶或取消置顶引起底板高度与行位置变化时，通过 `LazyItemScope.animateItem` / `MochyMotion.layout` 临界阻尼弹簧平滑过渡；行落定后再触发新置顶行的 `360ms` `pin-insert` 落钉动画。

---

### `SB-08` 日期分组标尺（Day Rules + Hairline + End-Tick）

- [x] **`SB-08` 日期分组标尺（Day Rules + Hairline + End-Tick）**
- **Web 参考**：`ChatSidebar.vue`（`.sidebar-day-rule-line`）、`conversationListDisplay.ts`（`conversationDayGroup`）
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/features/sidebar/SidebarListParts.kt`
  - `android/app/src/main/java/com/mochy/android/domain/chat/ConversationLabelRules.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **精确分桶与绘制规格**：
  - 分桶规则（仅对非置顶区生效，按整条 `ConversationLine` 最新更新时间 `place.time` 与用户当前自然日比较）：**今天与昨天的条目不插标尺头**；更早条目依次归入 `"本周"`、`"本月"`、`"更早"` 三个桶（每个标签全局最多渲染一次，空桶不渲染）。
  - 几何尺寸：总高固定 **`32.dp`**（顶内距 `12.dp`、标签行高 `16.dp`、底内距 `4.dp`），左右内距 `8.dp`，标签与标尺线间距 `8.dp`。
  - 视觉绘制：左侧标签 `MochyTypography.caption`（`12.sp/16.sp`，`tokens.ink3`）；右侧 `Canvas(Modifier.weight(1f).height(7.dp))` 用 `tokens.lineStrong` 绘制一条垂直居中的 `1.dp` 水平细线（在距右端 `4.dp` 处断开），并在最右端 `x = width - 1.dp` 处画一条高 `7.dp`、宽 `1.dp` 的竖直封口刻度线（End-Tick）。

---

### `SB-09` 有字才入表的临时草稿行（Ephemeral Draft Rows）

- [x] **`SB-09` 有字才入表的临时草稿行（Ephemeral Draft Rows）**
- **Web 参考**：`web/docs/behavior/sessions.md` §1（「有字的草稿才进列表，样子和"新对话"行一样」）、`draftStore.ts`
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/stores/DraftStore.kt`
  - `android/app/src/main/java/com/mochy/android/transport/local/DraftPersistence.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **精确规则**：
  - 入表条件：新会话草稿**仅当输入框 `text.trim().isNotEmpty()`，或存在一轮尚未拿到 `202` 的发送交换（发送中/被拒失败/已停止）时**才生成一行混排入非置顶时间列表；只添加了图片附件但没打字的草稿**不进列表**（仍作为点 `+` 回归的那份空草稿保留内存图片）。
  - 稳定时间戳：`listedAt` 锁定为该草稿**第一次有字的那一刻**（而非草稿对象创建时间），有字期间继续打字绝不刷新 `listedAt`，因此打字时草稿行在侧栏中位置恒定不跳顶；删空全部文字后清除 `listedAt` 并移出列表。
  - 展示与交互禁令：标题固定 `"新对话"`，摘要为输入框当前文字（输入框空时取未受理轮次文字）；当前打开时高亮 `selectedSurface`；**严禁左滑手势、严禁长按上下文菜单**。
  - `202` 无缝交接：草稿首条消息收到服务端 `202` 返回真实 `branchId` 时，草稿行**立即零动画移除**（不播 `180ms` 删除左滑退场），原地由新分支条目顶上；注意编辑、重试、地图历史节点分叉在 `202` 之前属于原会话上的 `EntryView`，**不是草稿，永不进侧栏列表**。

---

### `SB-10` 标准 `56.dp` 双行会话行与 `2×2` 元信息网格

- [x] **`SB-10` 标准 `56.dp` 双行会话行与 `2×2` 元信息网格**
- **Web 参考**：`web/src/components/chat/ConversationSidebarItem.vue`
- **目标 `.kt` 文件**：`android/app/src/main/java/com/mochy/android/features/sidebar/ConversationRow.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **精确像素布局（默认标准密度，行高固定 `56.dp`，行间 `2.dp`）**：
  - 外框：`height = 56.dp`，`RoundedCornerShape(8.dp)`，水平内边距 `8.dp`，子块间距 `12.dp`；当前选中行（`branchId == activeId`）底色 `tokens.selectedSurface`（`fill2`）+ `MochyElevation.Elev0` + `tokens.withPromotedQuietInk()`；普通按压态底色 `tokens.fill1`（置顶底板上按压为 `tokens.fill2`）。
  - 左侧头像槽：`32×32.dp` `ModelAvatar(size = AvatarSize.List)`（详见 `SB-13`）。
  - 中间双行文本列（`Modifier.weight(1f)`，垂直间距 `4.dp`）：
    - 第 1 行（高 `20.dp`，水平间距 `6.dp`）：若 `conversation.origin != null` 先渲染 `"子任务"` 标签（`MochyTypography.meta` `11.sp`，`tokens.ink2`，背景 `tokens.fill2`，圆角 `4.dp`，内距 `horizontal = 4.dp, vertical = 2.dp`）+ 会话标题（`MochyTypography.bodyMedium` `14.sp/20.sp Medium 500`，`tokens.ink`，`maxLines = 1`）。
    - 第 2 行（高 `16.dp`）：搜索曾用名 `"曾用名：..."` 或 `lastMessage`（空则 `"还没有消息"`），`MochyTypography.caption` `12.sp/16.sp Normal 400`，`tokens.ink2`，`maxLines = 1`。
  - 右侧 `2×2` 元信息网格（两行高分别为 `20.dp` 与 `16.dp`，行距 `2.dp`，列距 `4.dp`，数字启用 `tnum`）：
    - `(row 1, col 1)`：仅 `pinned == true` 时渲染 `12×12.dp` `MochyPinIcon`（`tokens.accent`；刚置顶落定时播放 `360ms` `pin-insert` 针尖落钉动效）。
    - `(row 1, col 2)`：右对齐格式化时间（当天 `"HH:mm"`、昨天 `"昨天"`、年内 `"M月d日"`、跨年 `"yyyy/M/d"`，`MochyTypography.meta`，`tokens.ink3`；置顶行时间列宽统一锁定为当前全部置顶时间文本的最大实测像素宽 `pinnedTimeWidth`，使所有置顶大头针严格垂直成列）。
    - `(row 2, col 1 & 2)`：若该主线存在折叠分支（`line != null`），`(row 2, col 2)` 预留给独立覆盖层 `LineToggleChip`（`SB-14`），状态槽移至 `(row 2, col 1)`；若无分支，状态槽居于 `(row 2, col 2)` 右对齐。状态槽为 `12×12.dp` 居中盒：关闭光圈且运行中时渲染 `12.dp` `MochyRunningSpinnerArc`；否则若有未读（`hasUnread == true`）渲染 `6×6.dp` `tokens.mark` 实心未读圆点。

---

### `SB-11` 紧凑 `44.dp` 单行模式（`conversationListCompact`）

- [x] **`SB-11` 紧凑 `44.dp` 单行模式（`conversationListCompact`）**
- **Web 参考**：`ConversationSidebarItem.vue`、`ModelAvatar.vue`、`web/docs/behavior/sessions.md` §5
- **目标 `.kt` 文件**：`android/app/src/main/java/com/mochy/android/features/sidebar/ConversationRow.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **精确差异规范（当 `PreferencesStore.conversationListCompact == true` 时）**：
  - 行高收紧至 **`44.dp`**，头像缩小至 **`24×24.dp`（`AvatarSize.Compact`）**；在 2×2 多应答者风车拼格内，每个 `15.dp` 子格**仅绘制模型图标（无模型时画小号 `AgentSymbol`），严禁绘制右下角 Agent 角标**以免裁成残片。
  - 隐藏第二行摘要；单行标题字重从 `500 Medium` **降为 `400 Normal`（`MochyTypography.body`）**（因下方无摘要需要靠字重拉开距离）；搜索命中曾用名时在标题同行末尾以 `12.sp tokens.ink3` 追加 `"曾用名：..."`。
  - 右侧元信息改为单行水平居中 `Row(spacedBy = 6.dp)`：`[StatusSlot] [MochyPinIcon?] [TimeText] [LineToggleChip?]`。

---

### `SB-12` 子任务会话过滤策略（`hideSubagentConversations`）与自动补页

- [x] **`SB-12` 子任务会话过滤策略（`hideSubagentConversations`）与自动补页**
- **Web 参考**：`ChatSidebar.vue`、`conversationListDisplay.ts`（`subagentStarter`）
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/domain/chat/ConversationLabelRules.kt`
  - `android/app/src/main/java/com/mochy/android/stores/ConversationListHelpers.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **精确规则**：
  - 当 `hideSubagentConversations == true` 时，过滤掉 `origin != null` 的子任务分支，**但当前正在打开的会话（`id == activeId`）必须豁免保留在列表中**。
  - 无障碍描述：子任务行自动解析父会话标题或发起者名称 `starter`，朗读 `"子任务（来自 $starter）：$title"`。
  - 开启隐藏导致可见行数不足填满视口且服务端仍有 `nextCursor` 时，自动触发 `SB-17` 下一页拉取，防止屏幕半空却无法滚动触发触底分页。

---

### `SB-13` 运行态锥形蓝光环 vs 旋转弧切换与未读终态头像姿态

- [x] **`SB-13` 运行态锥形蓝光环 vs 旋转弧切换与未读终态头像姿态**
- **Web 参考**：`web/docs/behavior/sessions.md` §4、`conversationListDisplay.ts`（`conversationAgentState`）
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/designsystem/brands/ModelAvatar.kt`
  - `android/app/src/main/java/com/mochy/android/features/sidebar/ConversationRow.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **精确状态映射**：
  1. **运行中（`activity.isRunning == true` 且未在本地 `recentlyEndedRunIds` 中）**：
     - `AgentSymbol` 进入 `.Working` 姿态；
     - 若 `PreferencesStore.conversationRunningHalo == true`（默认光圈）：头像外圈绘制 `0.85s` 旋转锥形 `lampRun` 渐变光环（配 `lampRunGlow` 柔光），内部头像同心微缩 `26/32`（紧凑 `19/24`），右侧状态槽不重复画小转圈；
     - 若 `conversationRunningHalo == false`（普通转圈）：头像不画外光环不微缩，改为在右侧状态槽绘制 `12×12.dp` `MochyRunningSpinnerArc`（浅色 `tokens.runInk` / 深色 `tokens.lampRun`）。
  2. **未运行时的头像姿态（`conversationAgentState`）**：
     - **当前正打开的会话（`id == activeId`）**：侧栏头像一律保持静止 `.Rest`（运行结局在聊天页自身的底栏状态行表达）；
     - **非当前打开会话且有未读最新运行（`hasUnread && latestRun != null`）**：`latestRun.status == Succeeded` 显示 `.Done`（笑眼+勾），`Failed` 显示 `.Failed`（垂眼+红叉）；已读后立即回到静止 `.Rest`。
  3. **已读回执发送时机**：打开会话渲染就绪、不在流式生成中且滚动条贴底满 **`250ms`** 后，单次调用 `POST /api/activity/branches/{id}/read`（或兼容 `/api/v1/sessions/{id}/read`）上报已读，失败 `3s` 后重试一次；手动标过未读的会话在打开加载完历史后自动清除手动未读标记。

---

### `SB-14` 同线分支折叠胶囊（`LineToggleChip` `"N枝"`）与 `32.dp` 行内子分支

- [x] **`SB-14` 同线分支折叠胶囊（`LineToggleChip` `"N枝"`）与 `32.dp` 行内子分支**
- **Web 参考**：`web/src/components/chat/LineToggleChip.vue`、`conversationListDisplay.ts`（`conversationLines`、`branchStaysVisible`）
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/features/sidebar/ConversationRowParts.kt`
  - `android/app/src/main/java/com/mochy/android/domain/chat/ConversationLabelRules.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **精确分组与渲染契约**：
  - **后端分组零重算**：无 `group` 字段或 `pinned && !isPrimary` 的分支自成独立行；其余按 `"$treeId:$group"` 聚合为一条 `ConversationLine`，线头 `head` 取 `isPrimary == true` 的分支（缺省取最新一条），其余按 `updatedAt` 降序作为折叠子分支 `branches`，整线排序时间取全线最大 `updatedAt`。
  - **独立热区折叠胶囊 `LineToggleChip`（仅 `branches.isNotEmpty()` 时渲染）**：
    - 置于主线行外层 `Box` 右侧独立点击按钮（`32×28.dp` 触控热区拦截点击，绝不误触发打开主线会话），视觉胶囊高 **`16.dp`**，`RoundedCornerShape(percent = 50)`，内距 `start = 6.dp, end = 4.dp`，`1.dp tokens.line` 描边（展开态填充 `tokens.fill1`）。
    - 内容：`Row(spacedBy = 2.dp)`：`"${branches.size + 1}枝"`（`MochyTypography.labelSm` `10.sp`，`lineHeight = 10.sp`，`tnum 1`，`tokens.ink2`）+ `10×10.dp` `ChevronDown`（展开时 `180°` 旋转）。
    - 无障碍标签：折叠 `"展开 ${branches.size + 1} 条分支"` / 展开 `"收起分支"`。
  - **行内子分支行（`nested == true`）**：
    - 露出条件：`expandedLines.contains(line.key)` **或** 该子分支正处于**当前打开 / 运行中 / 有未读**（`branchStaysVisible`，即使主线折叠也自动露出一行防漏看）。
    - 精确几何：行高固定 **`32.dp`**，左侧缩进 **`40.dp`**（使 `24.dp` 子分支头像左缘精准对齐上方主线 `32.dp` 头像右缘，左侧配 `1.dp tokens.line` 树枝导引线），单行显示该分支摘要（`MochyTypography.caption` `12.sp/16.sp`，`tokens.ink2`）与右侧状态点/时间；若主线已置顶，子分支继承 `underPin = true` 留在同一块置顶底板上。
- **触觉与动效**：点击 `LineToggleChip` 触发 `TactileEngine.branchSwitchTick()` 并以 `MochyMotion.layout` 展开/收起子分支。

---

## §5 列表手势操作、上下文菜单、无限分页与空态

### `SB-15` `99ms` 速度投射左滑操作行（`SwipeConversationRow`）

- [x] **`SB-15` `99ms` 速度投射左滑操作行（`SwipeConversationRow`）**
- **Web 参考**：`web/src/components/chat/SwipeConversationRow.vue`、`web/docs/motion.md` §4
- **目标 `.kt` 文件**：`android/app/src/main/java/com/mochy/android/features/sidebar/SwipeConversationRow.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **精确手势物理与动作色板**：
  - **轴向锁定与互斥**：手指移动满 `8.dp` 判轴，仅当 `abs(dx) > abs(dy) * 1.35f` 时锁定水平拖拽并请求父列表不拦截；全表同一时刻仅允许一行展开（`openRowId`），开始滑新行或滚动列表时已开行自动按 `MochyMotion.layout` 收拢；**临时草稿行（`isDraft == true`）与操作在途（`isBusy == true`）时禁用滑动**。
  - **`99ms` 速度投射公式**：松手瞬间读取 `VelocityTracker` 水平速度 `vx`（单位 `px/ms`），计算投射位移 `projected = currentOffsetPx + vx * 99f`；若 `projected <= -revealWidthPx / 3f` 则以初速度 `vx` 沿 `MochyMotion.layout`（临界阻尼不越界）吸附至 `-revealWidthPx`，否则回弹至 `0f`。拖拽越过 `1/3` 阈值瞬间触发一次 `TactileEngine.swipeThresholdSnap()`。
  - **4 枚动作胶囊按钮**（圆角 `8.dp`，间距 `6.dp`，适配 `56.dp` 标准双行图标+字 / `44.dp` 与 `32.dp` 紧凑横排）：
    1. `置顶` / `取消置顶`：底 `tokens.accent`，前景 `tokens.onAccent`，图标 `MochyPinIcon` / `MochyIconName.PinOff` → `PATCH /api/branches/{id}` `{ "pinned": true|false }`。
    2. `标为已读` / `标为未读`：底 `tokens.warn`，前景 `tokens.onWarn`（`oklch(0.23 0 0)`），图标 `MochyIconName.Check` / `MochyIconName.SquareUnread` → `POST /api/activity/branches/{id}/read` 或 `/unread`。
    3. `重命名`：底 `tokens.fill2`，前景 `tokens.ink`，图标 `MochyIconName.Pencil` → 打开 `SB-16` 重命名弹窗。
    4. `删除`：底 `tokens.danger`，前景 `tokens.onDanger`，图标 `MochyIconName.Trash2` → `DELETE /api/branches/{id}`。
  - **删除退场与乐观回滚**：确认删除后该行保持原槽位播 **`180ms`** 向左滑出淡去（`translateX: 0 → -(rowWidth + 16.dp)`, `alpha: 1f → 0f`），下方行同步按 `MochyMotion.layout` 上移；置顶/已读/重命名采用乐观更新，若请求失败立即回滚原状态并在顶部弹出错误提示胶囊 `"操作失败，请重试"`。

---

### `SB-16` 长按磨砂玻璃上下文菜单与重命名弹窗

- [x] **`SB-16` 长按磨砂玻璃上下文菜单与重命名弹窗**
- **Web 参考**：`SwipeConversationRow.vue`
- **目标 `.kt` 文件**：`android/app/src/main/java/com/mochy/android/features/sidebar/ConversationContextMenu.kt`
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R1`
- **精确规格**：
  - 长按非草稿会话行满 `400ms` 触发 `TactileEngine.contextMenuLift()`，在按压行附近弹出 Mochy `popoverGlass` 圆角 `12.dp` 悬浮菜单（`Elev2` + 135° 高光边，**严禁使用系统灰白原生 PopupMenu**）：
    - 菜单顺序：`置顶 / 取消置顶` → `标为已读 / 标为未读` → `重命名` → `1.dp tokens.line` 分隔线 → `删除`（文字与图标使用 `tokens.dangerInk`）。
    - 无障碍冗余：在 `Modifier.semantics` 中同步注册上述 4 项 `CustomAccessibilityAction`，保障 TalkBack 用户无需滑动即可触发全部动作。
  - **重命名弹窗**：采用 Mochy 模态框（圆角 `16.dp`，背景 `tokens.raised`），标题 `"重命名对话"`（`MochyTypography.heading`），内含预填当前标题并自动全选聚焦的 `MochySurfaceInput`（placeholder `"对话标题"`），底部右侧 `"取消"`（`Quiet`）与 `"保存"`（`Primary`，空白输入时禁用），提交调用 `PATCH /api/branches/{id}` `{ "title": "<trimmed>" }`。

---

### `SB-17` 底部游标无限分页与全场景空态视图

- [x] **`SB-17` 底部游标无限分页与全场景空态视图**
- **Web 参考**：`web/src/features/chat/composables/useSidebarLoadMore.ts`、`ChatSidebar.vue`
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/features/sidebar/SidebarListParts.kt`
  - `android/app/src/main/java/com/mochy/android/features/sidebar/SidebarScreen.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **精确规格**：
  - 触底分页：当非搜索态、`hasMoreActivities == true`、`!isLoadingMore` 且 `LazyListState` 距列表底部 `<= 6` 行（或可见内容总高不足视口高）时，单飞请求 `GET /api/activity/list?limit=50&after=<nextCursor>`，底部显示 `padding(vertical = 12.dp)` 居中 `12.dp` 旋转弧（无障碍 `"正在加载更多对话"`）。
  - 冷启动缓存与空态：启动首帧先同步读取本地列表快照缓存（跳过演示条目，草稿另存）立即渲染，待活动流 `snapshot` 到达后原地对账清理已删项；列表彻底为空时居中渲染 `"没有找到对话"`（`MochyTypography.caption`，`tokens.ink3`）。

---

## §6 本册可审计交付汇总表（26 项）

| 编号 | 模块与职责 | 分类 | 目标文件（`com.mochy.android.*`） | 核销状态 |
| --- | --- | --- | --- | --- |
| `NAV-01` | 连接页窗光画布、`-12°` 水印与 Hero 标题区 | `ANDROID-NATIVE-R2` | `features/onboarding/{OnboardingScreen,OnboardingLayoutHelpers}.kt` | `[ ]` |
| `NAV-02` | `ServerConnectCard` 探测、`AuthTabIntent` PKCE S256 与 Keystore 加密 | `ANDROID-NATIVE-R2` | `shared/serverconnect/ServerConnectCard.kt`、`transport/auth/{CustomTabsAuthLauncher,KeystoreCredentialStore}.kt`、`app/AuthCallbackActivity.kt` | `[ ]` |
| `NAV-03` | 本地桌面模式（`identity == "local"`）友好阻断提示 | `ANDROID-NATIVE-R2` | `shared/serverconnect/ServerConnectCard.kt` | `[ ]` |
| `NAV-04` | 已保存服务器列表、缓存优先鉴权与 `(serverId, userSub)` 原子重置 | `ANDROID-NATIVE-R2` | `shared/serverconnect/SavedServersSection.kt`、`stores/AppSessionStore.kt`、`app/AppContainer.kt` | `[ ]` |
| `NAV-05` | 能力门控 4 标签导航（Compact 悬浮底栏坞 / Regular Scheme A 导航胶囊） | `ANDROID-NATIVE-R1` | `shared/navigation/{AppDockTab,FloatingGlassDock,MochyRegularSplitLayout,RegularGlassNavBars,RegularCollapsedGlassNavCapsule}.kt`、`app/{RegularWorkspaceShell,RootKeyboardDispatch}.kt`、`stores/CapabilitiesStore.kt` | `[x]` |
| `NAV-06` | 每 Tab 独立返回栈与预览位置记忆 | `WEB-PIXEL-PARITY` | `app/AppNavigationState.kt` | `[ ]` |
| `NAV-07` | 冷启动同步直达上次会话与 `1,000,000` 字缓存对账 | `WEB-PIXEL-PARITY` | `transport/local/LastConversationCache.kt`、`stores/ChatSessionStore.kt` | `[ ]` |
| `NAV-08` | Android 15/16 `PredictiveBackHandler` 6 级优先级编排与 `instantBack` | `ANDROID-NATIVE-R1` | `shared/navigation/PredictiveBackModifiers.kt` | `[ ]` |
| `NAV-09` | 全局主题、`Clear/Classic`、阴影开关与侧栏偏好实时绑定 | `WEB-PIXEL-PARITY` | `stores/PreferencesStore.kt`、`designsystem/tokens/MochyTheme.kt` | `[ ]` |
| `SB-01` | 侧栏顶栏容器与 `20.sp` `-0.5.sp` 字距标题排版 | `WEB-PIXEL-PARITY` | `features/sidebar/SidebarTopBar.kt` | `[ ]` |
| `SB-02` | `POST /api/activity/stream`、`20s` 静默重连与 `1s` 延迟 `收取中` | `WEB-PIXEL-PARITY` | `transport/api/ActivityStreamClient.kt`、`stores/ConversationListStore.kt` | `[ ]` |
| `SB-03` | 条件性多服务器切换药丸（`servers.size <= 1` 强制隐藏） | `ANDROID-NATIVE-R2` | `features/sidebar/SidebarTopBar.kt` | `[ ]` |
| `SB-04` | 右上 `44×44.dp` 热区 / `38×38.dp` 磨砂玻璃新建对话 `+` 圆钮 | `ANDROID-NATIVE-R1` | `features/sidebar/SidebarTopBar.kt` | `[ ]` |
| `SB-05` | `MochySurfaceInput` `200ms` 防抖服务端搜索与曾用名命中 | `WEB-PIXEL-PARITY` | `features/sidebar/SidebarSearchBar.kt` | `[ ]` |
| `SB-06` | `64.dp` 阈值下拉刷新重连与 `收取中` 互斥抑制 | `ANDROID-NATIVE-R2` | `features/sidebar/SidebarScreen.kt` | `[ ]` |
| `SB-07` | 置顶连续 `10.dp` 同心 `fill1` 底板与 `ink3 -> ink2` 提档 | `WEB-PIXEL-PARITY` | `features/sidebar/{PinnedConversationsPlate,SidebarScreen}.kt` | `[ ]` |
| `SB-08` | 日期分组标尺（今昨无头 / `本周` / `本月` / `更早` + 右端封口刻度） | `WEB-PIXEL-PARITY` | `features/sidebar/SidebarListParts.kt`、`domain/chat/ConversationLabelRules.kt` | `[ ]` |
| `SB-09` | 有字才入表的临时草稿行与 `202` 零动画交接 | `WEB-PIXEL-PARITY` | `stores/DraftStore.kt`、`transport/local/DraftPersistence.kt` | `[ ]` |
| `SB-10` | 标准 `56.dp` 双行会话行、`2×2` 元信息网格与 `360ms` 落钉动效 | `WEB-PIXEL-PARITY` | `features/sidebar/ConversationRow.kt` | `[ ]` |
| `SB-11` | 紧凑 `44.dp` 单行模式（`24.dp` 无角标拼格头像 + `400` 字重） | `WEB-PIXEL-PARITY` | `features/sidebar/ConversationRow.kt` | `[ ]` |
| `SB-12` | 子任务会话显示/隐藏策略与短列表自动补页 | `WEB-PIXEL-PARITY` | `domain/chat/ConversationLabelRules.kt`、`stores/ConversationListHelpers.kt` | `[ ]` |
| `SB-13` | `0.85s` 锥形蓝光环 vs `12.dp` 旋转弧与未读终态头像姿态 | `WEB-PIXEL-PARITY` | `designsystem/brands/ModelAvatar.kt`、`features/sidebar/ConversationRow.kt` | `[ ]` |
| `SB-14` | 同线分支折叠胶囊（`"N枝"`）与 `32.dp` `40.dp`-缩进子分支行 | `WEB-PIXEL-PARITY` | `features/sidebar/ConversationRowParts.kt`、`domain/chat/ConversationLabelRules.kt` | `[ ]` |
| `SB-15` | `99ms` 速度投射左滑操作条、`180ms` 删除退场与失败回滚 | `WEB-PIXEL-PARITY` | `features/sidebar/SwipeConversationRow.kt` | `[ ]` |
| `SB-16` | `400ms` 长按磨砂玻璃菜单、TalkBack 动作与重命名弹窗 | `WEB-PIXEL-PARITY` | `features/sidebar/ConversationContextMenu.kt` | `[ ]` |
| `SB-17` | `next_cursor` 触底无限分页与搜索/列表空态 | `WEB-PIXEL-PARITY` | `features/sidebar/{SidebarListParts,SidebarScreen}.kt` | `[ ]` |
