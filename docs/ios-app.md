# Mochy 原生 iOS 客户端设计与服务端接缝

这篇文档说明 Mochy 原生 iOS 客户端的产品定位、三种部署形态下的行为、统一登录握手、推送与实时活动服务端接缝，以及 iOS 工程分层与三期路线图。

业务规则以仓库现有行为文档和代码为准，具体流式与对话细节见 [web/docs/behavior/README.md](../web/docs/behavior/README.md) 和 [web/docs/behavior/runs.md](../web/docs/behavior/runs.md)，服务端形态与轴约束见 [principles.md](principles.md) 和 [decisions.md](decisions.md)。

## 1. 目标与定位

Mochy 的核心主线之一是“离开电脑也能掌控 Agent”：在手机上发起任务、追踪工具执行、审批电脑挂载、回答模型提问、在 Agent 完成或受阻时第一时间回到现场。网页 PWA 在系统级后台唤醒、锁屏实时进度、输入法跟手与触感细节上存在平台硬限制，原生 iOS 客户端补齐这部分一等移动体验。

- **技术基线**：纯原生 **Swift 6 + SwiftUI / UIKit**，最低运行支持 **iOS 26.0**。现有应用当前即可运行在 iPhone Duo 上（无立即禁架限制）；**2027 年 4 月**起 App Store 最低提交基线为 **iOS/iPadOS 27 SDK**，且自 **2027 年 4 月**起使用 **iOS 27.1+ SDK** 构建的提交需提供 iPhone Duo 截图（Mochy 主动使用 **Xcode 27.1 / iOS 27.1 SDK** 构建以接入 `UIHingeInteraction` 与 `UIViewReservedRegion`，且因 `TARGETED_DEVICE_FAMILY: "1,2"` 需附 13 英寸 iPad 截图）。方向配置为 iPhone 3 方向（`portrait`、`landscapeLeft`、`landscapeRight`，无 Home 键 iPhone / Duo 上苹果忽略倒置竖屏）、iPad 全部 4 方向，不启用 `UIRequiresFullScreen`。不走跨端自绘框架，不做 WebView 套壳，也不对系统组件做违背直觉的魔改。
- **遵循 Apple HIG 的原生体验**：
  - **三档统一自适应外壳**（仅由 Size Class 与容器宽高驱动，严禁用 `userInterfaceIdiom == .pad` 或写死 `768pt` 切换）：
    - **Compact**（`!regular || width < 560pt || height < 480pt`，含 iPhone、iPhone Duo 外屏 `466×678pt`/`678×466pt`、短屏横屏 `height < 480pt` 强留 Compact、iPad Slide Over / 1/3 Split View）：底部 Liquid Glass 4 标签 `TabView` + 全屏 `NavigationStack` 推入与边缘侧滑返回，进入具体聊天会话时自动隐藏底栏。
    - **Regular Medium**（`regular && 560pt <= width < 1024pt && height >= 480pt`，含 iPhone Duo 7.6" 展开内屏 `669×951pt`/`951×669pt`、iPad mini `744×1133pt`、iPad 11" 竖屏、iPad 1/2 与 2/3 Split View）：采用 **Scheme A Regular Liquid Glass 导航胶囊**（移除桌面式左侧竖向导航轨；主列展开/覆层态顶部与详情顶栏 `y = 8pt` 齐平放置 `44pt` 分段胶囊 `消息`/`空间`/`环境`/`设置` + `PanelLeft` 折叠钮并去重主列页面大标题；主列折叠或 `<700pt` 覆层收起时，详情顶栏左上内联呈现 `~84×44pt` 紧凑导航胶囊）+ **全部 4 个 Regular 目的地均支持按标签页独立折叠的主列**（`<760pt` 宽 `256pt`、`<1100pt` 宽 `284pt`、`>=1100pt` 宽 `308pt`；`<700pt` 倾向覆层主列，支持 `⌘⇧S` 与胶囊开关切换）+ 刻意采用显式 `RoundedRectangle(cornerRadius: 20, style: .continuous)` 与对称 `8pt` 外壳边距的 `MochyWorkspacePlate` 详情主板（经 `mochyRegularBottomSafeInset` 从容器底部安全区扣除该 `8pt` 外边距并在内部滚动内容与页脚预留剩余安全区，保持 `20pt`/`20dp` 跨端设计令牌一致并在 iPadOS 26/27 约 `28pt` 窗口圆角与缩放弧内实现 `28 - 8 = 20pt` 同心贴合）+ 外侧水平留白之内居中限宽 `784pt` 的对话阅读列（结构化设置详情表单统一居中限宽 `672pt`）。
    - **Regular Expanded**（`regular && width >= 1024pt && height >= 480pt`，含 iPad 11" 横屏、iPad 13" 竖/横屏）：在上述多栏基础上，当 **`tier == Regular Expanded` 且避让铰链后的实测详情板宽 >= `760pt`** 时，**消息（`Messages`）、文件空间（`CloudSpace`）与环境（`Environments`）三个目的地均将 `FilePreview`（以及消息页的 `ToolSource`）以 `.inspector-sheet--inset` 二层同心抬起卡片停靠在同一块避让铰链后的 `20pt` 详情玻璃主板右侧**（卡片净宽 `360–440pt` / 详情板 `42%`，外槽位含 `+12pt` 水平留白，`12pt` 连续圆角 = `20 - 8`，边距 `top/trailing/bottom = 8pt, leading = 4pt`，表面 `tokens.inspectorSheet`，阴影 `elev0`，零竖向直分割线），低于 `760pt` 时无缝退回全屏/抽屉覆层。
  - **折叠连续性与 iPadOS 桌面级能力**：接入 iOS 27.1 `UIHingeInteraction` 与 `UIViewReservedRegion`（开合无损保留路由与草稿状态，已落地聊天半开桌面水平折痕上下分屏（双端阈值与降级规则完全统一：上半屏消息流净可用高 `>= 140pt`、下半屏输入框扣除底部安全区与实时键盘后净可用高 `>= 148pt` 且中间保留物理折痕净空（零厚折痕上下各补 `6pt`），空间收紧不满足双屏阈值时统一平滑回退为单列布局且不卸载重挂滚动、草稿或输入状态）以及空会话海报、长按菜单、会话地图与服务器连接页的折痕避让）；补齐外接键盘快捷键（`⌘N`、`⌘1..4`、`⌘,`、`⌘⇧S`、`⌘F`、`⌘Return`、`⌘.`、文件空间 `⌘⇧.`、`Esc`）、指针悬停与右键菜单、以及 iPad 安全的 popover 锚定分享面板。
  - 消息列表使用 `.scrollDismissesKeyboard(.interactively)`，向下滑动对话时键盘平滑跟手收起。
  - 次级面板与快捷操作使用原生分级半屏抽屉和系统背景虚化长按菜单，保留系统原生选区和链接操作。
  - 使用原生相册选图（`PhotosPicker`），上传前自动将 HEIC 等苹果专有格式转码为通用格式，保证下游模型和跨端预览一致可读。
  - 在发送、状态切换、长按和刻度调节等关键节点提供克制的机械刻度触感反馈，配合 `.ambient` 音频会话微音效，不打断用户正在播放的音乐或播客。
  - 接入灵动岛（Dynamic Island）与锁屏实时活动（Live Activities），离开应用后仍能一眼看到 Agent 是否在工作、耗时与是否等待回复。
- **业务状态机单一出处**：对话树、流式上屏与断线续读、停止与继续、运行中入队（收件箱）、待答提问卡、用量统计与通知触发口径，全部严格对齐 `web/docs/behavior/*.md`，不在移动端另起第二套业务规则。

## 2. 三种服务端部署形态与四条轴行为

服务端坚持“一份代码、三种形态”（见 `internal/host/domain/plan.go` 的 `forms` 表），形态差异只落在按轴划分的适配层与启动配置里，业务代码不按形态分叉。iOS 端在连接任意 Mochy 实例前，先请求公开的 `GET /api/capabilities`，按返回的能力字段决定界面行为。

| 形态 | 身份轴 | 存储与文件轴 | 执行环境与拓扑 | iOS 客户端表现 |
| --- | --- | --- | --- | --- |
| `desktop` | `local`（仅 loopback） | SQLite + localfs | 本机执行器，单进程 | 探查 `identity == "local"` 后明确提示“未开启远程登录”，阻止无效登录流程 |
| `single` | `builtin`（单密码）或 `oidc` | SQLite 或 PG；localfs 或 S3 | Docker / E2B / 配对电脑，单进程 | 完整支持登录、流式对话、提问与挂载审批、灵动岛与直连 APNs 推送 |
| `cloud` | `oidc`（多用户） | PG + S3 | Docker / E2B / 配对电脑，N 个无状态进程（PG NOTIFY / Redis 唤醒） | 完整支持全部能力；所有授权码、会话与推送登记落主库，多实例任意路由并发安全 |

各形态的关键约束：

- **`desktop`（`identity: "local"`）**：桌面形态只监听本机回环地址，凭据依赖进程启动令牌和一次性页面票据，不开放网络访问。手机端填了地址并探查 `GET /api/capabilities` 时，只要看到 `"identity": "local"`，就直接说明该部署仅面向本机桌面、未启用远程登录，而不是让用户卡在空白页或鉴权报错里。
- **`single`（`identity: "builtin"` 或 `"oidc"`）**：单机服务器开启 `builtin` 单密码或 `oidc` 登录以后，即可绑定非回环地址供手机接入。无论底层选 SQLite 还是 PG、localfs 还是 S3，手机端获得完全一致的交互能力：流式对话、运行中发消息入队、提问与电脑挂载审批、灵动岛实时更新与 APNs 后台推送。
- **`cloud`（`identity: "oidc"`，多进程）**：任何移动端握手状态和推送状态都不驻留进程内存。一次性登录授权码与设备推送登记全部持久化在主库（PG）：授权码兑换靠单条原子 `DELETE ... RETURNING`（或等价 CAS）保证并发下至多核销一次；推送投递入队到主库 `work` 作业系统，由任意存活实例认领执行。请求落在集群哪台机器上都等价，不要求反向代理开启粘性会话。

### 代价核算

- **未配置 APNs 时**：不注册推送钩子，每轮模型调用与运行生命周期的额外 SQL 语句数、事务数、网络往返数均为 **`+0`**，运行主路径不触碰任何推送表。
- **已配置 APNs 时**：仅当顶层非子代理运行落入可推送终态（`succeeded` / `failed`），或有新的待答提问/挂载审批打开时，才在既有业务写事务内执行 1 次合并目标存在性检查（`EXISTS` 查设备与实时活动表）；仅当该用户存在已登记目标时，才在同一写事务内顺手入队 **1 条 `push.deliver` 工作项**（`+0` 额外事务，`+0` 阻塞运行主路径的网络往返）。实际对 APNs 的 HTTP/2 请求由 `work` 后台执行器异步完成。

## 3. 填服务器地址与统一原生登录握手（OAuth2 Authorization Code + PKCE S256）

### 填服务器地址：开源默认留空，构建期可注入官方快捷入口

遵循 [principles.md](principles.md#13-开源版和官方部署分开)，开源仓库里不写死任何官方部署域名。iOS 工程在 `Info.plist` 中预留可选配置键 `MochyDefaultServerURL`（开源默认值为空，官方发版可通过 `xcconfig` 或 CI 注入）：

- **默认留空（开源自构建）**：登录首屏直接展示简洁的自部署服务器地址输入框，不出现指向任何固定域名的入口。
- **构建期注入有效 URL（官方发版）**：在保留自定义自部署服务器输入框的同时，额外呈现一枚醒目的原生「连接官方服务」快捷按钮，一键进入统一登录握手，并支持随时切换或管理多个服务器档案。

### 为什么不在 iOS 画原生账密框直连 IdP

1. **协议不存在统一密码接口**：OIDC / OAuth 2.1 不提供标准化的客户端直交账密流程，主流企业与开源 IdP 普遍禁用密码直传模式。
2. **现代认证能力依赖浏览器上下文**：MFA 二次验证、Passkey / WebAuthn、硬件安全密钥、企业联合登录（SAML / 社交登录跳转）以及系统密码管理器自动填充，原生账密表单都无法完整承载。
3. **防钓鱼与域隔离**：通过系统原生 `ASWebAuthenticationSession` 打开服务端认证页，由操作系统展示真实域名并隔离凭证上下文，避免客户端触碰或误存上游 IdP 密码。

### 统一握手协议

服务端在 `/api/auth/` 下统一暴露两个原生登录端点，两种交互式身份提供方共享同一条回调与兑换契约：

- `GET /api/auth/authorize`：接收 `client_id`、`redirect_uri`（固定白名单 `mochy://auth/callback`）、`state`、`code_challenge` 与 `code_challenge_method=S256`。
- `POST /api/auth/token`：接受 `application/x-www-form-urlencoded` 或 JSON 请求体（含 `grant_type=authorization_code`、`code`、`code_verifier`、`redirect_uri`、`client_id`），返回 `{"access_token", "token_type": "Bearer", "expires_in"}`。

```mermaid
sequenceDiagram
    participant App as iOS App (ASWebAuthenticationSession)
    participant Server as Mochy Server
    participant IdP as 外部 OIDC IdP

    App->>Server: GET /api/capabilities
    Server-->>App: identity ("builtin" 或 "oidc"), push
    App->>Server: GET /api/auth/authorize (state, code_challenge, redirect_uri=mochy://auth/callback)
    alt identity == "oidc"
        Server->>IdP: 重定向认证 (复用 Web OIDC 回调 /api/auth/callback)
        IdP-->>Server: 回调 /api/auth/callback 并签发身份
    else identity == "builtin"
        Server-->>App: 返回自包含轻量密码页
        App->>Server: POST 提交密码 (常量时间比对 + 令牌桶限流)
    end
    Server-->>App: 302 mochy://auth/callback?code=<一次性码>&state=<state>
    App->>Server: POST /api/auth/token (code, code_verifier)
    Server-->>App: 200 Bearer Session Token (写入系统钥匙串)
```

关键设计点：

- **`oidc` 提供方零额外回调配置**：`GET /api/auth/authorize` 记录客户端的 `code_challenge` 与 `state` 后，复用服务端既有的 Web OIDC 回调路径（`GET /api/auth/callback`）与外部 IdP 交互（见 `internal/identity/oidc/routes.go`）。自建 OIDC 的部署方不需要在 IdP 后台新增 `mochy://` 回调地址或第二套 Client 配置。
- **`builtin` 提供方自包含密码页**：`GET /api/auth/authorize` 直接输出轻量、无外部资源依赖的 HTML 密码表单，不依赖前端 SPA 静态包即可完成认证，兼容裸跑 `cmd/server` 和各类反向代理路径部署。表单提交与 `internal/identity/builtin` 的 Web 登录共享同一套 HMAC 常量时间比对和全局失败限流器（`failureLimiter`）。
- **60 秒一次性授权码 + 原子兑换**：验证通过后，服务端在主库写入一条有效期 **60 秒**、绑定 `code_challenge` 与已认证 `identity.External` 的授权码记录（仅存哈希值，不存明文），随后重定向至 `mochy://auth/callback?code=...&state=...`。App 核对 `state` 后发起 `POST /api/auth/token`，服务端用原子 `DELETE ... RETURNING`（或等价 CAS）核销授权码并验证 `SHA256(code_verifier) == code_challenge`，通过后调用 `identity.Sessions.Start` 签发标准 Mochy 会话 Bearer 令牌，由 App 写入 iOS Keychain。
- **扩展边界**：不针对各家私有鉴权协议做特判；需要接入 LDAP、企业目录或第三方登录系统的部署方，统一通过挂接标准 OIDC 提供方解决。

## 4. 设备推送与灵动岛 / 实时活动接缝（L8 `internal/push`）

推送子系统作为独立上下文放在 **L8**（`internal/push`，与 `capture`、`memory`、`monitor`、`titles` 同层，见 `internal/testkit/layers/layers.go`）。它只向下调用 `work`、`run`、`inbox`、`identity`、`store` 的导出用例与契约，通过挂接运行和提问登记点感知事件，不反向侵入对话执行引擎。

### 路由与能力声明

| 端点 | 认证与响应 | 用途与载荷 |
| --- | --- | --- |
| `GET /api/capabilities` | 公开，200 JSON | 新增 `"push": bool`，表明服务端是否已启用推送投递能力 |
| `PUT /api/push/devices/{id}` | Bearer / Session，204 | 登记或更新设备令牌（`{id}` 为 1..128 位 ASCII `[A-Za-z0-9._-]`），请求体 `{"platform": "ios", "environment": "sandbox"\|"production", "device_token": "<hex>"}` |
| `DELETE /api/push/devices/{id}` | Bearer / Session，204 | 无请求体，幂等注销当前设备的推送令牌（用户关开关或退出登录时调用） |
| `PUT /api/push/branches/{id}/live-activity` | Bearer / Session，204 | 为指定会话分支登记或更新 ActivityKit Push-to-Update 令牌，请求体 `{"device_id": "<id>", "environment": "sandbox"\|"production", "activity_token": "<hex>"}` |

上述设备与实时活动推送路由仅在 `/api/capabilities` 报告 `"push": true` 时生效；十六进制令牌长度限定为 32..256 位，由服务端统一归一化为小写存储。

### 触发规则与推送载荷

触发口径与网页端系统通知（[web/docs/behavior/runs.md](../web/docs/behavior/runs.md#9-系统通知)）保持一致，避免跨端行为漂移：

- **发送推送**：
  1. 顶层非子代理运行（非隐藏、非压缩、非子代理）以 `succeeded`（完成）或 `failed`（失败）结束。子代理自身的运行不单独推送，由发起它的顶层运行统一汇报。
  2. 运行产生新的待答提问（模型向用户提问）或电脑挂载审批提示，进入等待用户回应状态。同一提问按 `questionID` 去重，只推一次。
- **不发送推送**：
  - 用户主动停止（`cancelled`）不推。
  - 因服务端重启或发版导致的中断（`interrupted`）不推，待进程接管并跑出最终结果后再推。
- **普通提醒载荷（`apns-push-type: alert`）**：标题取会话名（无标题时回退为 `Mochy`）；正文对齐中文文案口径（成功为“已完成”或回复摘要，失败为“运行失败”及原因，提问与审批为问题文案或“正在等待你的回复”）。载荷附带 `mochy: {"branch_id", "run_id", "kind"}`，用户点击通知（含冷启动）后由 App 直接深链定位到对应会话分支。
- **实时活动载荷（`apns-push-type: liveactivity`）**：投递至 `<bundle_id>.push-type.liveactivity`。待答提问发 `event: "update"`，顶层运行结束发 `event: "end"` 并在投递成功后自动清理该实时活动令牌。`aps.content-state` 字段与 `MochyCore.MochyRunActivityState` 严格一致（`branchId`、`title`、`phase` 取 `"waitingQuestion"` / `"succeeded"` / `"failed"`、`statusText`、Unix 秒级时间戳 `startedAt` / `updatedAt`、`hasPendingQuestion`），由跨端共享夹具 `internal/push/apns/testdata/live-activity-state.json` 双向校验。

### 投递实现与失效清理

- **纯 Go 标准库直连 APNs（零新增第三方依赖）**：基于标准库 `net/http` 的 HTTP/2 客户端与 `crypto/ecdsa`、`crypto/x509` 签发 P-256 `ES256` 鉴权 JWT（每 45 分钟刷新缓存，遇 `ExpiredProviderToken` 立即失效重签），直接对接苹果 APNs 网关（`api.push.apple.com` / `api.sandbox.push.apple.com`）。
- **失效令牌自动清理与重试**：
  - APNs 返回 `410 Unregistered`、`BadDeviceToken` 或 `DeviceTokenNotForTopic` 时，投递器按条件立即删除库中失效的设备或 Live Activity 令牌，不再重试；遇 `429`、`5xx` 或临时网络错误则由 `work` 作业队列退避重试。
  - 会话登出或被管理员吊销时，后台订阅 `identity.RevokedHint`，按 `SessionID` 同步清理绑定在该会话上的设备与实时活动登记，确保退出登录后不再泄露后续通知。
- **投递接缝与无状态唤醒中转（`internal/push/relay`）**：`internal/push/app` 定义最小投递接口 `Sender`（`SendAlert` / `SendLiveActivity`），支持两种互斥的投递模式，代码库内不硬编码任何官方中转域名或凭据：
  1. **直连 APNs（`internal/push/apns`）**：持有 Apple 开发者 `.p8` 私钥的部署方配置 `MOCHY_APNS_*`，直接推送包含会话标题与摘要的完整文案；还可按需开启 `MOCHY_PUSH_RELAY_SERVE=true`（及可选 `MOCHY_PUSH_RELAY_BEARER_TOKEN`），在同进程公开挂载 `POST /api/push/relay` 为其它自部署实例提供无状态中转。
  2. **自建无状态唤醒中转（`internal/push/relay`）**：未持有 Apple 开发者推送私钥的自部署实例配置 `MOCHY_PUSH_RELAY_URL`（仅允许 `https://`，或本地测试/隧道用回环 `http://127.0.0.1` / `localhost` / `[::1]`）及可选 `MOCHY_PUSH_RELAY_TOKEN`，即可开启 `"push": true` 并通过中转唤醒设备。

### 无状态零内容唤醒中转契约与隐私不变量

中转端（`POST /api/push/relay`）完全无状态、不读写数据库、日志绝不打印设备令牌，并在协议与实现两层硬性保证**对话内容不越界**：

- **线路契约（严格 JSON，最大 4 KiB，`DisallowUnknownFields`，拒绝尾随数据）**：请求体仅允许以下字段，**线路上不存在 `title`、`body`、`summary`、`status_text` 字段**；任何夹带未知字段的请求直接返回 `400 Bad Request`：
  - `type`：`"alert"` 或 `"live_activity"`
  - `environment`：`"sandbox"` 或 `"production"`
  - `token`：32..256 位十六进制 APNs 设备或 Live Activity 令牌
  - `branch_id`（必填，1..128 位可打印非空白 ASCII）与 `run_id`（可选，0..128 位）
  - 当 `type == "alert"`：`kind` 取 `"run_succeeded"` / `"run_failed"` / `"question_pending"`
  - 当 `type == "live_activity"`：`phase` 取 `"waitingQuestion"` / `"succeeded"` / `"failed"`，`event` 取 `"update"` / `"end"`，`started_at` / `updated_at`（Unix 秒）
- **固定无内容唤醒文案合成**：客户端在发出中转请求前即丢弃会话标题、消息正文与状态摘要；中转端按固定枚举合成通用中文提示（普通提醒标题固定 `"Mochy"`，正文分别为 `"任务已完成"` / `"运行失败，点击查看详情"` / `"正在等待你的回复"`；实时活动标题固定 `"Mochy"`，`statusText` 分别为 `"已完成"` / `"运行失败"` / `"正在等待你的回复"`），再经本机 APNs 凭证转发给苹果网关。用户点击通知回到 App 后，再由 App 直连自己的服务器拉取真实对话内容。
- **鉴权、限流与错误透传**：配置 `MOCHY_PUSH_RELAY_BEARER_TOKEN` 时使用常量时间比对校验 `Authorization: Bearer <token>`（不匹配返回 `401`）；内置基于 `kernel.Clock` 的有界按 IP 令牌桶限流（默认 120 req/min、突发 30，超限返回 `429`）；APNs 投递成功返回 `204`，`410` 透传 `410 Gone` 触发自部署端自动清理失效令牌，其它上游错误返回 `502 Bad Gateway` 由自部署端 `work` 队列退避重试。

### 服务端推送环境变量速查

| 模式 | 环境变量 | 说明与约束 |
| --- | --- | --- |
| 直连 APNs | `MOCHY_APNS_KEY_ID`、`MOCHY_APNS_TEAM_ID`、`MOCHY_APNS_BUNDLE_ID`、`MOCHY_APNS_PRIVATE_KEY`（或 `MOCHY_APNS_KEY_FILE`） | 直连苹果 APNs 网关，推送完整会话标题与摘要 |
| 兼任无状态中转服务 | 在直连 APNs 基础上加 `MOCHY_PUSH_RELAY_SERVE=true`（可选 `MOCHY_PUSH_RELAY_BEARER_TOKEN`） | 挂载无会话鉴权的 `POST /api/push/relay`；未配置 `MOCHY_APNS_*` 时拒绝启动 |
| 自部署中转客户端 | `MOCHY_PUSH_RELAY_URL`（可选 `MOCHY_PUSH_RELAY_TOKEN`） | 仅向中转发送零内容唤醒信号；URL 须为 `https://`（或回环 `http://`）；与 `MOCHY_APNS_*` 互斥 |

## 5. iOS 工程分层与三期路线图

### 工程分层

iOS 客户端代码位于仓库 `ios/` 目录，通过 `ios/project.yml`（XcodeGen）生成本地 Xcode 工程，工程文件本身不入库（见 [ios/.gitignore](../ios/.gitignore)）：

| 模块路径 | 职责 | 边界与验证 |
| --- | --- | --- |
| `ios/Packages/MochyCore` | 纯 Swift 6 核心包，内部分为 `Domain/`（纯领域模型、归约器与 App Group 入站共享模型）、`Transport/`（具体 `APISession` 与各领域 HTTP/SSE/WebSocket 客户端、AG-UI 1.0 `?profile=3&remnant=1` 解码）、`Persistence/`（`CredentialStore`、本地缓存与 `SharedInboundQueueStore`）与 `Stores/`（`@MainActor @Observable` 领域 Store，含 `InboundShareStore` 与 `TerminalSessionController`） | 不依赖 UIKit / SwiftUI；消费后端与跨端共享测试夹具（含覆盖参数、图片类型与 APNs Live Activity `content-state` 夹具），由 `ArchitectureGuardTests` 与单测守住层边界与协议解码一致性 |
| `ios/App` | 原生 iOS 26 界面层，分为 `DesignSystem/{Core,Artwork,Components}`、`Shared/{Navigation,Device,Feedback,Media,Markdown,Workspace,Pairing,ServerConnect}`、`Features/{Sidebar,Chat,CloudSpace,Environments,Settings,Onboarding}`、`Intents/`（iPhone 操作按钮与系统快捷指令 `AskMochyIntent` / `NewMochyChatIntent` / `OpenMochyConversationIntent`）与 L4 组合根（`MochyApp`、`AppDelegate`、`AppContainer` / `+Stores` / `+Inbound`、`MainTabView`、`LiveActivity` 协调器） | 视觉 token 与交互语义对齐 `web/docs/design-system.md` 和 `web/docs/behavior/*.md`；L3 Feature 间零互引，通过 SwiftUI `@Environment` 消费聚焦的 L2 Store 与 L2.5 Service；`App/Intents` 仅通过 L2 `InboundShareStore` 入队，由主应用安全消费 |
| `ios/LiveActivity` | WidgetKit + ActivityKit 扩展：灵动岛（紧凑、极简、展开态）与锁屏实时活动视图，展示 Agent 状态符号、运行耗时、工具或等待回复摘要，点击直达对应分支 | 共享 `MochyRunActivityState` 与 `App/DesignSystem/{Core,Artwork}`（零 UIKit），支持 APNs 推送与前台双通道更新 |
| `ios/ShareExtension` | 系统级“分享到 Mochy”扩展（`MochyShareExtension`）：在任意系统或第三方应用的分享面板中接收文本、链接、图片与文件，选择新建对话或最近会话并写入 App Group 共享队列后经 `mochy://share/consume` 唤醒主应用 | 共享 `App/DesignSystem/{Core,Artwork}`（零 UIKit）与 `MochyCore` L0/L2 `InboundShareStore`，零 `AppContainer` / L1 / `App/Shared` / `App/Features` 引用 |
| `ios/project.yml` + `*.entitlements` | XcodeGen 工程描述与权限清单（`App/Mochy.entitlements`、`LiveActivity/MochyLiveActivity.entitlements`、`ShareExtension/MochyShareExtension.entitlements`），统一管理 App、LiveActivity 与 ShareExtension 扩展的 Target、能力声明（Push Notifications `aps-environment`、App Groups `group.$(MOCHY_BUNDLE_ID_PREFIX).ios`、URL Scheme `mochy`、默认留空的 `MochyDefaultServerURL`）与编译基线（主动采用 Xcode 27.1 / iOS 27.1 SDK 以启用折叠 API，高于 2027 年 4 月 iOS/iPadOS 27 SDK 最低提交基线；运行最低 `26.0`，Swift 6，`TARGETED_DEVICE_FAMILY: "1,2"`，iPhone 3 方向 + iPad 4 方向且无 `UIRequiresFullScreen`，自 2027 年 4 月起使用 iOS 27.1+ SDK 提交需附 iPhone Duo 截图，且同步附 13 英寸 iPad 截图） | 避免 `.xcodeproj` 合并冲突，所有生成产物由 `ios/.gitignore` 排除 |

其中视觉色彩体系与 Web 端保持同一套 OKLCH 算法衍生：完整内置 9 套主题色预设（`violet` 紫、`indigo` 靛蓝、`steel` 钢蓝、`pine` 松绿、`champagne` 香槟金、`rose` 绯红、`berry` 莓红、`iris` 鸢尾、`graphite` 石墨）以及 4 档中性文字墨色（`ink`、`ink-soft`、`ink-2`、`ink-3`），在原生明暗模式与高对比度下保持一致的层级关系。

### 三期路线图

1. **一期（已落地）**
   - 填服务器地址与统一原生登录握手（开源默认地址留空，支持构建期注入 `MochyDefaultServerURL` 开启「连接官方服务」快捷入口；`GET /api/auth/authorize` + `POST /api/auth/token`，覆盖 `builtin` / `oidc` 与 `local` 识别提示）与 Keychain 多服务器会话管理。
   - 会话列表实时流、搜索与曾用名命中、未读计数、置顶分组与左滑快捷动作。
   - 基于 AG-UI 1.0（`?profile=3&remnant=1`）的流式对话、断线游标续读、停止与继续、运行中发送入队（收件箱）、待答提问卡（含逐题在场心跳、提交失败提示与超时展示）与电脑挂载审批。
   - 完整对话树与分享能力：消息编辑、重新生成、任意节点分叉与分支分页切换、原生全屏会话树地图、对话长图分享导出。
   - 全套 9 分区原生设置页：账号/通用/显示与主题、服务器管理、反馈与推送、渠道配置、模型目录、Agent 预设、记忆、网页搜索、用量统计及管理员/配对设备管理。
   - 云空间与环境工作区：云空间文件浏览、上传、下载与原生预览（含 `PDFKit`）；容器与已配对电脑环境管理、设备文件浏览及原生交互终端（配 `Esc`、`Tab`、`Ctrl`、方向键等移动端快捷按键条）。
   - 原生相册选图、拍照、文档选传与自动 HEIC 转码；9 主题色、清透/经典浅色窗光与 4 档墨色原生视觉；机械刻度触感与 `.ambient` 微音效。
   - 服务端 L8 `internal/push`（纯标准库 HTTP/2 + `ES256` 直连 APNs，覆盖顶层运行终态与待答提问/挂载审批推送）、Apple Push / App Groups Entitlements 与灵动岛 / 锁屏实时活动。
2. **二期（服务端无状态中转已落地）**
   - **开源自建无状态唤醒中转提供方（已落地）**：基于 `internal/push/app.Sender` 接缝落地 `internal/push/relay` 客户端与 `POST /api/push/relay` 无状态零内容中转处理器，以及 `MOCHY_PUSH_RELAY_*` 启动配置，让未持有 Apple 开发者推送私钥的自部署实例也能安全启用后台推送与灵动岛更新。
3. **三期（已落地）**
   - **系统入站 Share Extension 与 App Intents / Shortcuts（已落地）**：
     - App Group 入站共享队列与最近会话快照（`MochyCore` `SharedInboundModels` / `SharedInboundQueueStore` / `InboundShareStore`），主应用登录同步后导出 Top 20 最近会话、登出或切换账号时清空，并在冷启动完成鉴权后安全消费待处理队列（未就绪前不丢弃磁盘队列项）。
     - 系统级“分享到 Mochy”扩展（`MochyShareExtension`），支持从任意应用将链接、文本、图片或文件暂存至 App Group 并通过 `mochy://share/consume` 送入新建或指定会话。
     - iPhone 操作按钮（Action Button）与系统快捷指令（`App/Intents/`：`AskMochyIntent`、`NewMochyChatIntent`、`OpenMochyConversationIntent` 与 `MochyShortcutsProvider`）一键直达提问、新建对话或打开指定会话。
