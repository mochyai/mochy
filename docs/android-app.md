# Mochy 原生 Android 客户端设计与服务端接缝

这篇文档说明 Mochy 原生 Android 客户端的产品定位、三种部署形态下的行为、统一原生登录握手、推送与实时进度通知接缝，以及纯 Kotlin 五层单向工程架构与演进路线。

业务规则以仓库现有行为文档和代码为准，具体流式与对话细节见 [web/docs/behavior/README.md](../web/docs/behavior/README.md) 和 [web/docs/behavior/runs.md](../web/docs/behavior/runs.md)，服务端形态与轴约束见 [principles.md](principles.md) 和 [decisions.md](decisions.md)。

## 1. 目标与定位

Mochy 的核心主线之一是“离开电脑也能掌控 Agent”：在手机上发起任务、追踪工具执行与文件改动、审批电脑挂载、回答模型提问、浏览云空间文件、直连执行环境终端，并在 Agent 完成或受阻时第一时间回到现场。网页 PWA 在 Android 系统后台唤醒、状态栏与锁屏实时运行进度、边到边预测式返回手势（Predictive Back）、输入法跟手收起以及触感音效协同上存在平台限制，原生 Android 客户端补齐这一等移动体验。

- **技术基线**：纯原生 **Kotlin 2.1+ 与 Jetpack Compose**，当前基线 `minSdk = 35`、`compileSdk = 36`、`targetSdk = 36`（覆盖 Android 15 / 16 / 17，API 35 / 36+；`targetSdk = 36` 在 `≥ 600dp` 屏自动移除竖屏与信箱锁定；面向 Google Play 合规时间线——**2027 年 4 月**起强制生效面向**折叠屏**的 **Tier 3 自适应质量标准与额外 3 张折叠屏截图**，**2027 年 8 月**起新应用与更新强制升级 **`targetSdk = 37`**）。不走 Flutter / React Native 等跨端框架，不做 WebView 套壳，不引入重型第三方框架。
- **Web 视觉一比一对齐与原生交互增强**：
  - 严格对齐 Web 设计系统（[web/docs/design-system.md](../web/docs/design-system.md)）：禁用 Material 3 默认紫色调色板、Tonal 卡片顶栏底栏、Material `Icons.*` 与 Roboto 排版，统一使用同一套 OKLCH 算法衍生色板、`Plus Jakarta Sans` 字体（显式关闭连字 `liga 0, clig 0, calt 0`）、4 档中性文字墨色与浮岛毛玻璃层级。
  - **三档统一自适应外壳**（仅由窗口尺寸与 `FoldingFeature` 驱动，不按设备型号或写死 `768dp` 切换，与 iOS 三档对齐）：
    - **COMPACT**（`width < 600dp || height < 480dp`，含 `< 360dp` 极窄外屏、常规手机竖屏、短屏横屏强留 Compact 与窄分屏）：边到边（`enableEdgeToEdge`）悬浮毛玻璃底部导航胶囊（按服务端能力动态显隐消息、文件空间、环境、设置四处目的地，进入具体对话详情后自动收起，把纵向空间留给消息流与输入框），全链路接入 Android 15/16 预测式返回手势（`PredictiveBackHandler`）。
    - **REGULAR_MEDIUM**（`600dp ≤ width < 1024dp && height ≥ 480dp`，含近方形大折叠屏内屏、平板竖屏、半屏分屏）：Regular 外壳位于 `statusBars`/`captionBar` 之下与 `navigationBars` 之上并施加 `8dp` 外边距，采用 **Scheme A Regular Liquid Glass 导航胶囊**（移除桌面式左侧竖向导航轨；主列展开/覆层态顶部与详情顶栏 `y = 8dp` 齐平放置 `44dp` 分段胶囊 `消息`/`空间`/`环境`/`设置` + `PanelLeft` 折叠钮并去重主列页面大标题；主列折叠或 `<700dp` 覆层收起时，详情顶栏左上内联呈现 `~84×44dp` 紧凑导航胶囊）+ **全部 4 个 Regular 目的地均支持按标签页独立折叠的主列**（`<760dp` 宽 `256dp`、`760..1099dp` 宽 `284dp`、`≥1100dp` 宽 `308dp`；`<700dp` 倾向覆层，支持 `Ctrl/Meta+Shift+S` 与胶囊开关切换，遇垂直 `FoldingFeature` 时接缝吸附物理铰链）+ 四个目的地统一采用 `20dp`（`MochyRadius.Xxl`）圆角详情主板 + 外侧水平留白之内居中限宽 `784dp` 的对话阅读列（结构化设置详情表单统一居中限宽 `672dp`）。
    - **REGULAR_EXPANDED**（`width ≥ 1024dp && height ≥ 480dp`，含平板横屏、三折叠、DeX 自由窗口）：在上述多栏基础上，当 **`tier == REGULAR_EXPANDED` 且避让铰链后的实测详情板宽 ≥ `760dp`** 时，**消息（`Messages`）、文件空间（`CloudSpace`）与环境（`Environments`）三个目的地均将 `FilePreview`（以及消息页的 `ToolSource`）以 `.inspector-sheet--inset` 二层同心抬起卡片停靠在同一块避让铰链后的 `20dp` 详情玻璃主板右侧**（卡片净宽 `360–440dp` / 详情板 `42%`，外槽位含 `+12dp` 水平留白，`12dp` 连续圆角 = `20 - 8`，边距 `top/end/bottom = 8dp, start = 4dp`，表面 `tokens.inspectorSheet`，阴影 `Elev0`，零竖向直分割线），低于 `760dp` 时无缝退回全屏/抽屉覆层。
  - **折叠连续性与桌面级外设**：引入轻量 `androidx.window:window`（不引任何 Material 3 依赖）经 `ObserveMochyAdaptiveLayout` 观测 `FoldingFeature`，`MainActivity` 声明 `resizeableActivity="true"` 与无损 `configChanges`，保证折/展、分屏缩放与 Multi-Resume 并排期间会话、草稿、SSE/WebSocket 流与滚动位置不断流；**Flip 水平折痕半开桌面聊天上下分屏已全面落地并与 iOS 达成完整对等**（单一稳定 `Column` 将消息流置于折痕上半屏净可用高 `≥ 140dp`、中间保留物理折痕净空（零厚折痕上下各补 `6dp`）、输入框置于扣除底部安全区与实时 IME 后的下半屏净可用高 `≥ 148dp`，空间收紧不满足双屏阈值时统一平滑回退为单列且不卸载重挂滚动、草稿或输入状态），同时空会话海报、弹窗、底部抽屉、长按菜单、登录引导与会话地图详情均已避让折痕（仅终端上下分屏桌面态列为后续规划）；完整支持 `captionBar` / `displayCutout` insets、硬件快捷键（`Ctrl/Meta+N`、`Ctrl/Meta+1..4`、`Ctrl/Meta+,`、`Ctrl/Meta+Shift+S`、`Ctrl/Meta+F`、`Ctrl/Meta+Enter`、`Ctrl/Meta+.`、文件空间 `Ctrl/Meta+Shift+.` 切换隐藏文件、`Esc`，输入快捷键带 CJK 组合态保护）以及指针悬停与右键上下文菜单。生产构建默认维持严格 HTTPS 传输安全策略（不开启生产环境明文 HTTP 放行）。
  - 输入法通过 `WindowInsetsAnimationCompat` 实现下滑跟手收起；点击发送按钮时强制保持输入框焦点（`FocusRequester`），连续追问不反复弹缩键盘。
  - 接入原生相册选图（`PickMultipleVisualMedia`）、拍照、SAF 文档选择器与系统 `PdfRenderer` 原生 PDF 预览。
  - 在发送、长按浮起、状态切换等关键节点提供克制的 `VibrationEffect` 机械刻度触感，并使用 `USAGE_ASSISTANCE_SONIFICATION` 音频属性播放微音效，绝不抢占用户正在播放的音乐或播客焦点。
  - 接入 **Android 16 Live Updates**（`Notification.ProgressStyle` 提升态持续进度通知，低版本平滑回退为标准持续运行进度通知），离开应用后仍可在状态栏胶囊与锁屏一眼查看 Agent 运行阶段与耗时。
- **业务状态机单一出处**：对话树与 2D 会话地图、AG-UI 1.0 流式折叠与断线续读、停止与继续、运行中入队（收件箱）、待答提问卡、电脑挂载审批、云空间、环境配对与终端、用量统计及通知触发口径，全部严格对齐 `web/docs/behavior/*.md`，不在移动端维护第二套业务规则。

## 2. 三种服务端部署形态与四条轴行为

服务端坚持“一份代码、三种形态”（见 `internal/host/domain/plan.go` 的 `forms` 表），形态差异只落在按轴划分的适配层与启动配置里，业务代码不按形态分叉。Android 客户端在连接任意 Mochy 实例前，先请求公开的 `GET /api/capabilities`，按返回的能力字段决定导航入口与登录行为。

| 形态 | 身份轴 | 存储与文件轴 | 执行环境与拓扑 | Android 客户端表现 |
| --- | --- | --- | --- | --- |
| `desktop` | `local`（仅 loopback） | SQLite + localfs | 本机执行器，单进程 | 探查 `identity == "local"` 后明确提示“未开启远程登录”，阻断无效认证跳转 |
| `single` | `builtin`（单密码）或 `oidc` | SQLite 或 PG；localfs 或 S3 | Docker / 沙箱 / 配对电脑，单进程 | 完整支持登录、流式对话、提问与挂载审批、云空间、环境终端、实时进度通知与推送登记 |
| `cloud` | `oidc`（多用户） | PG + S3 | Docker / 沙箱 / 配对电脑，N 个无状态进程（PG NOTIFY / Redis 唤醒） | 完整支持全部能力；授权码、会话与推送设备登记均落主库，多实例任意路由并发安全 |

各形态的关键约束：

- **`desktop`（`identity: "local"`）**：桌面形态只监听本机回环地址，凭据依赖进程启动令牌与一次性页面票据，不开放远程网络访问。手机端填了地址并探查 `GET /api/capabilities` 时，看到 `"identity": "local"` 即友好说明该实例仅面向本机桌面、未启用远程登录，避免落入空白页或鉴权报错。
- **`single`（`identity: "builtin"` 或 `"oidc"`）**：单机服务器开启 `builtin` 单密码或 `oidc` 登录后即可绑定非回环地址供手机接入。无论底层选 SQLite 还是 PG、localfs 还是 S3，Android 端获得完全一致的交互能力；云空间与执行环境标签页按 `capabilities` 返回的布尔能力字段自动显隐。
- **`cloud`（`identity: "oidc"`，多进程）**：任何移动端登录握手状态与设备推送登记都不驻留进程内存。60 秒一次性授权码与设备推送令牌全部持久化在主库（PG）：授权码兑换通过原子 `Take`（单条核销）保证并发下至多消费一次；推送投递在业务写事务内入队到主库 `work` 作业系统，由任意存活实例认领执行，不要求反向代理开启粘性会话。

### 代价核算

- **未启用服务端推送时**：不挂载推送钩子，每轮模型调用与运行生命周期的额外 SQL 语句数、事务数、网络往返数均为 **`+0`**，运行主路径不触碰任何推送表。
- **已启用服务端推送时**：仅当顶层非子代理运行落入可推送终态（`succeeded` / `failed`），或有新的待答提问/电脑挂载审批打开时，才在既有业务写事务内执行 1 次目标存在性检查（`EXISTS`）；仅当该用户存在已登记目标时，才在同一写事务内顺手入队 **1 条 `push.deliver` 工作项**（`+0` 额外事务，`+0` 阻塞运行主路径的网络往返）。当同一账号下同时登记了 iOS 与 Android 设备时，投递消息携带目标设备的 `Platform`，APNs 投递器遇到 `android` 目标直接无操作返回（`+0` 外部网络往返），不会误发给苹果网关或误删 Android 令牌。

## 3. 填服务器地址与统一原生登录握手（OAuth2 Authorization Code + PKCE S256）

### 填服务器地址：开源默认留空，构建期可注入快捷入口

遵循 [principles.md](principles.md#13-开源版和官方部署分开)，开源仓库不写死任何官方部署域名。Android 构建配置预留可选的默认服务地址配置项（开源默认值为空，发行构建可通过 Gradle 配置或 CI 注入）：

- **默认留空（开源自构建）**：引导页直接展示简洁的自部署服务器地址输入框，不出现指向任何固定域名的快捷入口。
- **构建期注入有效 URL（发行构建）**：在保留自定义自部署服务器输入框的同时，额外呈现「连接默认服务」快捷入口。客户端支持同时登录并管理多个服务器档案；仅当已保存服务器数量大于 1 时才在侧栏展示服务器切换胶囊，切换 `(serverId, userSub)` 时确定性取消旧会话协程作用域并原子重置内存状态，彻底杜绝跨账号或跨服串流。

### 为什么通过 Custom Tabs 走系统浏览器上下文

1. **协议不存在统一账密直传接口**：OIDC / OAuth 2.1 不提供标准化的客户端直交密码接口，主流企业与开源 IdP 普遍禁用密码直传模式。
2. **现代认证能力依赖系统浏览器上下文**：Passkey / WebAuthn、MFA 二次验证、硬件安全密钥、企业联合登录跳转以及系统凭据管理器自动填充，均依赖系统浏览器上下文。
3. **防钓鱼与凭据隔离**：Android 客户端通过系统 **Custom Tabs（`CustomTabsIntent`，缺失时自动回退至系统浏览器 `ACTION_VIEW`）** 拉起认证页，由系统浏览器展示真实服务器域名并隔离上游 Cookie，客户端永不触碰上游 IdP 密码。

### 统一握手协议与 Android Keystore 存储

Android 客户端与 iOS 客户端共用服务端 `/api/auth/` 下的同一套 OAuth2 Authorization Code + PKCE（`S256`）原生登录端点（见 `internal/identity/pkce.go`）：

- `GET /api/auth/authorize`：接收 `response_type=code`、`client_id`、`redirect_uri`（固定白名单 `mochy://auth/callback`）、`state`、`code_challenge` 与 `code_challenge_method=S256`。
- `POST /api/auth/token`：接收 `application/x-www-form-urlencoded` 或 JSON 请求体（含 `grant_type=authorization_code`、`code`、`code_verifier`、`redirect_uri`、`client_id`），返回 `{"access_token", "token_type": "Bearer", "expires_in"}`。

```mermaid
sequenceDiagram
    participant App as Android App (Custom Tabs / AuthTab)
    participant Server as Mochy Server
    participant IdP as 外部 OIDC IdP

    App->>Server: GET /api/capabilities
    Server-->>App: identity ("builtin" 或 "oidc"), push, cloud_space, machines
    App->>Server: GET /api/auth/authorize (state, code_challenge, redirect_uri=mochy://auth/callback)
    alt identity == "oidc"
        Server->>IdP: 重定向认证 (复用 Web OIDC 回调 /api/auth/callback)
        IdP-->>Server: 回调 /api/auth/callback 并签发身份
    else identity == "builtin"
        Server-->>App: 返回自包含轻量密码页
        App->>Server: POST 提交密码 (HMAC 常量时间比对 + 令牌桶限流)
    end
    Server-->>App: 302 mochy://auth/callback?code=<一次性码>&state=<state>
    App->>Server: POST /api/auth/token (code, code_verifier)
    Server-->>App: 200 Bearer Session Token (经 Android Keystore AES-GCM 加密落盘)
```

关键设计点：

- **`oidc` 提供方零额外回调配置**：`GET /api/auth/authorize` 将客户端的 `pkce_req` 状态存入主库 `LoginStates` 后，复用服务端既有的 Web OIDC 回调路径（`GET /api/auth/callback`）与上游 IdP 交互。自建部署方无需在 IdP 后台额外登记 `mochy://` 回调地址。
- **`builtin` 提供方自包含密码页**：`GET /api/auth/authorize` 直接返回无外部静态资源依赖的轻量 HTML 表单，共享 `internal/identity/builtin` 的常量时间密码校验与全局失败限流。
- **60 秒一次性授权码 + 硬件级加密存储**：认证通过后，服务端签发有效期 **60 秒** 的 `pkce_code` 记录并重定向至 `mochy://auth/callback?code=...&state=...` 唤起 Android 客户端。客户端校验 `state` 一致后调用 `POST /api/auth/token` 原子核销授权码并验证 `BASE64URL(SHA256(code_verifier)) == code_challenge`，取得 Mochy 会话 Bearer 令牌。客户端通过 Android Keystore 生成的硬件绑定对称密钥（`AES/GCM/NoPadding`）加密 Bearer 令牌后落盘，明文凭据不写入磁盘。

## 4. 设备推送与 Android 16 实时进度通知接缝

### 服务端统一推送上下文（L8 `internal/push`）

推送子系统位于服务端 **L8**（`internal/push`），只向下依赖 `work`、`run`、`inbox`、`identity`、`store` 的导出用例与契约。Android 设备与 iOS 设备共享同一套设备令牌登记路由与数据表（`push_devices`）：

| 端点 | 认证与响应 | 用途与载荷 |
| --- | --- | --- |
| `GET /api/capabilities` | 公开，200 JSON | 包含 `"push": bool`，表明服务端是否已启用推送能力 |
| `PUT /api/push/devices/{id}` | Bearer / Session，204 | 登记或更新设备令牌（`{id}` 为 `1..128` 位 ASCII `[A-Za-z0-9._-]`），Android 请求体 `{"platform": "android", "environment": "production"\|"sandbox", "device_token": "<token>"}` |
| `DELETE /api/push/devices/{id}` | Bearer / Session，204 | 无请求体，幂等注销当前设备的推送令牌（关闭通知开关或退出登录时调用） |

针对跨平台令牌差异，服务端在领域层按平台执行严格校验与投递隔离：

- **按平台校验并保留 Android 令牌大小写**（`domain.ParseDeviceTokenForPlatform`）：
  - `platform == "ios"`：委托 `ParseDeviceToken`，校验 `32..256` 位十六进制字符并归一化为小写。
  - `platform == "android"`：校验去除首尾空白后的令牌为 `32..512` 位安全 ASCII 字符 `[A-Za-z0-9._:-]`，**完整保留原始大小写**（FCM 设备令牌由区分大小写的 URL-safe Base64 片段、冒号、连字符、下划线与点号组成），拒绝任何内部空白或其他非法字符并返回 `400 Bad Request`。
- **触发口径统一**：与网页端系统通知（[web/docs/behavior/runs.md](../web/docs/behavior/runs.md#9-系统通知)）严格一致——仅顶层非子代理运行以 `succeeded` / `failed` 结束，或运行产生新的待答提问/电脑挂载审批（按 `questionID` 去重）时触发；用户主动停止（`cancelled`）、重启中断等待接管（`interrupted`）以及子代理自身运行均不推送。
- **跨平台投递隔离与扩展接缝**：`domain.AlertMessage` 携带目标登记的 `Platform` 字段。当前内置的直连 APNs 投递器（`internal/push/apns`）在 `SendAlert` 中遇到非 `ios` 平台目标时直接返回 `nil`（无操作），绝不会把 Android 令牌发往 `api.push.apple.com` 导致 `400 BadDeviceToken` 误删登记；会话吊销或登出时同样通过 `identity.RevokedHint` 按 `SessionID` 自动清理。后续无需改动数据表或客户端登记协议，即可沿 `internal/push/app.Sender` 接缝挂载 FCM 或开源自建无状态唤醒中转提供方。

### Android 16 Live Updates 与前台运行进度协调

在客户端侧，由组合根中的实时运行通知协调器（`LiveRunNotificationCoordinator`）结合前台活跃会话流与设备推送接缝驱动系统级进度展示：

- **Android 16 Live Updates（`Notification.ProgressStyle`）**：在 Android 16（API 36）上构建系统提升态持续进度通知（低版本 API 35 自动回退为高优先级持续进度通知），实时呈现当前活跃运行的会话标题、阶段（运行中 `running`、等待回答提问或审批 `waitingQuestion`、已完成 `succeeded`、运行失败 `failed`）、已运行耗时与最新状态摘要。
- **深链直达与前台防打扰**：点击通知或状态栏胶囊通过 `PendingIntent` 直接打开并定位到对应会话分支（`branchId`）；当应用处于前台且用户当前正停留在同一 `branchId` 的聊天页面时，自动抑制弹窗横幅与提示音，避免重复打扰。

## 5. Android 五层单向工程架构与演进路线

### 五层单向工程架构

Android 客户端代码位于仓库 `android/` 目录，遵循“依赖方向等于调用方向”与零棘轮机械门禁（`ArchitectureGuardTest` 静态依赖与接口实现数检查、`shape.sh` 生产单文件 `<= 400` 行 / 测试 `<= 800` 行 / 单目录 `<= 25` 文件硬上限、`ratchet.sh` 静默异常吞没 / 界面层直触 IO / 裸写颜色字号与 Material 组件 / 测试 `Thread.sleep` / 过程编号全项 `0` 基线）：

| 层级与包路径 | 职责 | 依赖规则与边界 |
| --- | --- | --- |
| `L0 Domain`<br>`com.mochy.android.domain.**` | 纯 Kotlin 领域模型与确定性算法：`PKCE`、`AdaptiveLayoutCalculator`（三档窗口与折痕计算）、`AGUIStreamReducer`、`ConversationMapLayoutEngine`、`MonitorSchedule`、`CloudSpacePathRules`、`MochyToolNameCatalog` | 零外部层依赖；严禁引用 `android.*`、`androidx.*`、`okhttp3.*`、`SharedPreferences` 或 `KeyStore` |
| `L1 Transport & Persistence`<br>`com.mochy.android.transport.**` | 唯一允许触碰网络与系统持久化的适配层：`HTTPClient`、`SSEClient`、`TerminalSessionClient`（`terminal.v1` WebSocket）、`MediaDataClient`、各领域 Client、`CredentialStore`（Keystore AES-GCM 实现与内存实现 + 双实现契约测试）、本地偏好存储与 Custom Tabs 封装 | 仅依赖 `L0 Domain` |
| `L2 Domain Stores`<br>`com.mochy.android.stores.**` | 基于 `StateFlow` 的领域状态容器：管理会话列表、对话树与流式运行态、收件箱与提问审批、云空间、环境、模型与偏好状态 | 仅依赖 `L0`、`L1`；Client 字段一律 `private`（严禁暴露 `store.client`）；严禁 Store 之间横向引用；切换 `(serverId, userSub)` 时确定性取消协程作用域 |
| `L2.1 DesignSystem` & `L2.5 Shared`<br>`com.mochy.android.designsystem.**`<br>`com.mochy.android.shared.**` | 设计系统与跨特性共享组件：OKLCH 色彩数学与主题色板、`Plus Jakarta Sans` 排版、`LocalMochyAdaptiveMetrics`、厂商 SVG 标识、矢量图标目录、Compose `Canvas` 动效符号（`AgentSymbol`、`CompactSymbol`、`ThinkingSparks`、`StatusLamp`），以及 `ObserveMochyAdaptiveLayout`（位于 `shared/navigation/WindowAdaptiveObserver.kt`，Jetpack WindowManager `FoldingFeature` 观测）、导航浮岛、反馈、媒体灯箱、Markdown、文件预览（含 `PdfRenderer`）、设备配对与服务器连接面板 | `designsystem` 仅依赖 `L0`；`shared` 仅依赖 `L0` 与 `designsystem`；严禁触碰 `L1 transport`、`L2 stores` 或 `L3 features` |
| `L3 Isolated Features`<br>`com.mochy.android.features.<name>.**` | 六个彼此隔离的业务特性包：`sidebar`、`chat`、`cloudspace`、`environments`、`settings`、`onboarding` | 仅依赖 `L0`、`L2 stores`、`designsystem`、`shared`；`allowedFeatureEdges = []`（零跨特性相互 import） |
| `L4 Composition Root`<br>`com.mochy.android.app.**` | 组合根：`MochyApplication`、`AppContainer`、`MainActivity`、`MochyRootShell`、`RegularWorkspaceShell`、`RootKeyboardDispatch`（`app/RootKeyboardDispatch.kt`，含工作区快捷键与 IME 组合态调度）与 `LiveRunNotificationCoordinator` | 仅做依赖组装、跨 Store 事件接线与顶层导航调度，不写业务规则；全工程禁止仅为礼仪分层声明单一实现 `interface` |

### 演进路线

1. **一期（全量核心对齐）**
   - 引导页与服务器连接面板（开源默认地址留空、支持构建期注入默认服务快捷入口、`GET /api/capabilities` 探查与 `local` 识别提示、Custom Tabs PKCE `S256` 登录握手、Keystore AES-GCM 加密凭据与多服务器切换）。
   - 会话列表实时流、搜索、分组置顶、未读与运行态符号；对话详情顶栏毛玻璃浮岛、双模式会话面板（分支、子代理、后台任务、工作区文件）、2D 交互式会话树地图与主题化长图分享导出。
   - 基于 AG-UI 1.0（`?profile=3&remnant=1`）的流式对话与断线游标续读、停止/继续/编辑分叉/重新生成、运行中发送入队（收件箱）、思考折叠块、计划进度条、上下文压缩分割线、友好工具卡片与连续文件修改合并 Diff 卡片、待答提问卡与电脑挂载审批卡、多图堆叠与全屏缩放灯箱。
   - 云空间完整目录浏览、批量上传/移动/删除、`@space` 引用与多格式文件预览（含原生 `PdfRenderer` PDF 预览）。
   - 执行环境列表、电脑配对向导、远程环境文件浏览、WebSocket `terminal.v1` 原生 ANSI 终端（含移动端辅助按键栏）与端口预览。
   - 全套 9 节设置页（账号与服务器、外观主题、通用与功能、模型目录、渠道与优先级绑定、Agent 预设、网页搜索、已配对与推送设备管理、用量统计）。
   - 服务端 `internal/push` Android 设备令牌登记与投递隔离，以及客户端 Android 16 Live Updates（`Notification.ProgressStyle`）实时运行进度通知。
2. **二期**
   - 基于 `internal/push/app.Sender` 接缝落地 FCM 投递提供方与开源自建无状态唤醒中转服务，补齐应用进程彻底离线时的远程后台推送唤醒。
   - Android 系统级“分享到 Mochy”（`Intent.ACTION_SEND` / Direct Share 目标）与桌面微件 / 快捷方式（App Shortcuts）一键发起提问。
