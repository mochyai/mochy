## 上下文 egress（出网）

> 2026-12-30 对照：浏览器执行器实现在独立上下文 `internal/clientexec` 中，经 `clientexec/egress.NewBrowserSender` 接入 `egress.ByLocation`；跨副本会话租约、调用围栏、响应体日志聚批、调用方存活守卫与排空让出统一建在 L1 `relay/app` 上（增量迁移 `0002_clientexec_relay.sql`），浏览器禁设请求头校验收口在 `egress/domain.Guard{BrowserForbidden: true}`。详见 `docs/decisions.md`。

> M59 第 3 步（arch-round2 3.2，11-06 定，代码由 r3-handle 落地，r3-move 只落了一部分，未落的见 D-r3-16）对本节的统一改写，正文里旧写法以这里为准：本上下文的 `Atomic` 删掉，独立命令在用例里持有 `store.DB` 直接 `InTx`；data 层导出 `Bind(tx)` 和 `ReadBind(snapshot)`，经 `store/query` 跑 SQL，app 只持有和往下传不透明句柄（D-r3-2、D-r3-3）；追加不带围栏参数，围栏在开事务时用 `Fenced` 声明（D-r3-4）；对下层的读写直接 import 下层的 app 和 domain，用下层的类型，原来“由使用方声明、host 适配”的端口和翻译删掉，只留真有多个实现的和登记点（D-r3-1、D-r3-8）；worker 包导出完整的工作项登记，host 只收集（D-r3-10）；调参常数放在本上下文的 domain（D-r3-12）。

egress 只管一件事：一个模型 HTTP 请求从哪里发出去，现在能不能发。

发出的位置有三种：

- 服务端直连（server）；
- 用户的浏览器标签页（browser）；
- 配对上来的用户电脑（machine）。

很多事不归 egress 管：选哪条渠道、失败了切到哪条、线格式、失败怎么分类、录制回放。egress 只负责把一次尝试原样发出去。然后如实回答一个问题：这个请求有没有可能已经到了上游（`MaybeSent`）。

egress 以 `http.RoundTripper`（Go 里负责“发一个 HTTP 请求”的接口）的形式注入模型客户端（model/data/protocol 的各行）。

凭据的处理方式：模型客户端手里只有一个占位凭据 `PlaceholderKey`。真的凭据在请求出网前的最后一刻，才由 `egress.Auth` 换进去。

egress 自己存在数据库里的状态只有两类：

- 浏览器执行器的租约，以及记录“哪个标签页持有”的 holder 伴随行；
- 浏览器调用的瞬时行，和响应体的 body 日志。

machine 是否在线、经 machine 中继的调用行，都归 machine 上下文。egress 只通过端口读这些数据。

### 1. 层次图

入口在最上面。多数入口调用例，`egress/httpapi` 只用定义包。用例再用领域规则。数据适配器和 machine 上下文从旁边接上用例需要的端口。

```mermaid
flowchart TB
  subgraph Entry["入口"]
    EDirect["egress/direct<br/>Sender(server)"]
    EBrowser["egress/browser<br/>Sender(browser)"]
    EMachine["egress/machine<br/>Sender(machine)"]
    EWS["egress/ws<br/>标签页执行器 WS"]
    EHTTP["egress/httpapi<br/>GET /egress/readiness"]
    EWorker["egress/worker<br/>egress.sweep"]
  end
  subgraph Pub["定义包 egress"]
    PubTypes["Sender、ByLocation、RoundTripper<br/>NotSent、Observation"]
  end
  subgraph App["egress/app"]
    UC["用例 + 端口"]
  end
  subgraph Dom["egress/domain"]
    D["BrowserExecutor、BrowserCall<br/>BrowserCallBody、ReadinessView<br/>值类型与领域服务"]
  end
  subgraph Data["数据适配器"]
    DSQL["egress/data/sql<br/>store.Leases、Logs、Hints"]
    DHTTP["egress/data"]
    DSeal["egress/data/sealbox"]
  end
  MachineCtx["machine 上下文<br/>HttpRelay（host 薄适配）"]
  EDirect --> UC
  EBrowser --> UC
  EMachine --> UC
  EWS --> UC
  EWorker --> UC
  EHTTP --> PubTypes
  UC --> D
  PubTypes --> D
  DSQL -.实现端口.-> UC
  DHTTP -.实现端口.-> UC
  DSeal -.实现端口.-> UC
  MachineCtx -.MachineRelay.-> UC
```
### 2. 领域层：纯业务规则（egress/domain）

各条接缝（可以换实现的边界）上传递的值类型，全部只在 `egress/domain` 里定义一次。

- 这个包只 import 标准库（`net/http`、`net/netip`、`iter`、`time`）和 `kernel`。
- 定义包 `egress` 用类型别名把这些类型重新导出，比如 `type Location = domain.Location`。
- app 和 data 直接用这些类型，不做转换。

#### 2.1 BrowserExecutor：哪个标签页在替用户发请求（聚合）

浏览器执行器记录的是一个持久事实：某个用户（Owner）现在由哪个标签页负责替他发请求。“聚合”指一组必须一起保持一致的数据，只能通过它自己的命令修改。

这件事用租约实现。租约是数据库里的一行“这件事归我管，到某时刻为止”，要定期续，不续就过期。gen 是租约的代号，每次取得或抢回租约都加一。

不变量（任何时候都必须成立的规则）：

- **每个用户同一时刻最多一个有效持有者。**
  - 租约键是 `ExecutorKey(owner) = "egress:exec:"+Owner`。
  - Gen 存在 `store.Lease` 上。钥匙没有到期，持有者是 WS 连接所在的进程（M59 第 2 步，D-r2-1）。
  - 持有者活没活着只在 SQL 里按数据库时钟、按存活行判定（`Leases.Acquire/Get`）。domain 不接收当前时间 now。
- **Gen 只增不减。**
  - 执行器空闲或持有者已死时，先 Hold 再用 `Leases.Acquire` 取得，gen 加一。
  - 同一个标签页（Tab）重连时，用带 `Steal()` 的 `Leases.Acquire` 抢回，gen 也加一。这就是 holder epoch（持有者的代次）。
  - 追加 BrowserCallBody 时校验的 `LeaseRef.Gen` 就是这个值。
- **持有者有效时，别的标签页拿不走执行器。** 所以正在传的响应流不会被打断。`Acquire` 返回 `ErrLeaseHeld` 时，对外映射成 `ErrExecutorHeld`。
- **没有续租。** 连接活着就是持有进程活着，由 store 的存活行管；连接断开在事务里 Release。写入时 gen 不符映射成 `ErrExecutorLeaseLost`。
- **伴随行记下 `Tab`、`Proc` 和标签页自报的 `PageSecure`。**
  - 它和 Acquire 或 Steal 在同一个事务（Tx）里写入。
  - `PageSecure` 表示页面是不是 https。它只用于混合内容预检，不参与任何授权判断。

命令：

- `Admit(tab, s ExecutorState) (AdmitMode, error)`：决定新连上来的标签页怎么拿执行器。
  - Vacant（空闲）或 Expired（持有进程已死）时，返回 `AdmitAcquire`。
  - Held（有人持有）且 `s.Tab==tab` 时，返回 `AdmitSteal`。
  - 被其他标签页持有时，返回 `ErrExecutorHeld`。
- `Release(ref, s) error`：只有 Held 且 `s.Ref==ref` 时允许释放，否则返回 `ErrExecutorLeaseLost`。
- `ExecutorStateOf(found, ref, h, live) ExecutorState`：app 用 `Leases.Get` 读出的结果构造状态。
  - 找不到，或 holder 为空时，是 Vacant。
  - `Live=false` 时，是 Expired。
  - 其余情况是 Held。

```mermaid
stateDiagram-v2
  [*] --> Vacant
  Vacant --> Held: "Acquire gen+1"
  Held --> Held: "同 Tab Acquire+Steal gen+1"
  Held --> Vacant: "Release（Gen 保留）"
  Held --> Expired: "持有进程的存活行过期（读取时 Get 判定）"
  Expired --> Held: "Acquire gen+1"
```
#### 2.2 BrowserCall：经浏览器发出的一次调用（聚合）

BrowserCall 是经浏览器发送的一次尝试的瞬时调用行，以 `kernel.RequestID` 为键。

不变量：

- **一次调用只对应一次尝试。** 结束后不重试、不复用。
  - 同一个 RequestID 只能创建一次，中继靠这一点按 RequestID 去重。
  - 调用行是瞬时数据，不进历史。
- **创建时绑定两个租约。**
  - 一个是执行器的 `LeaseRef(ExecutorKey(owner), gen)`。
  - 另一个是调用方的租约（`Target.Caller`）。它为 nil 时用 `PrivateCallerKey(id)`。
  - 持有者只能凭这个 gen 推进调用状态。gen 一变，这个调用就推进不了了。
- **发送分两步。** 标签页先申请发出（dispatch）。服务端把 `MarkDispatched` 提交到数据库后，才回 ack。标签页拿到 ack 才真正执行 fetch。
- **`MaybeSent` 的意思是“已经允许发出”。**
  - `MarkDispatched` 一提交，它就置为 true，不管 ack 有没有送到标签页。
  - 所以还在 Requested 状态的调用，一定没到过上游。`MaybeSent=false` 总是有据可证的。
- **`MaybeSent` 只能从 false 变成 true。** 进入终态时保留原值。`egress.NotSent` 靠它判断能不能安全切换。
- **凭据只存密封后的版本。**
  - `SealedAuth` 只保存加密后的 `Auth.Value`，`MarkDispatched` 时清空。已经发出的调用不再持有凭据。
  - Header、URL 和 Attempt 里都不含凭据。
- **只有一个终态。** 进入终态后不接受任何命令。

命令：

- `NewBrowserCall(id, owner, exec, caller, pageSecure, r Request, sealed SealedAuth, dispatchBy) (*BrowserCall, error)`
  - 先过 `ValidateRequest` 和 `ValidateForBrowser`，再发 `CallRequested`。
  - 聚合保留 r 里除 `Auth.Value` 以外的部分。
- `MarkDispatched(gen) error`
  - 校验 gen，且状态是 Requested 后：置 `MaybeSent=true`，清空 SealedAuth，发 `CallDispatched`。
  - 提交成功后才允许回 ack。
  - 已经是 Dispatched 或 Responding 时，返回 `ErrAlreadyDispatched`；已是终态时，返回 `ErrCallTerminal`。这两种情况都不回 ack。
- `MarkResponding(gen, head ResponseHead) error`：校验 gen，且状态是 Dispatched。
- `Complete(gen) error`、`Fail(gen, f Failure) error`：进入终态，发 `CallEnded`。Fail 的 MaybeSent 一律取聚合当前的值，不信标签页上报的值。
- `Cancel() error`：调用方在任何非终态都能取消。发 `CallCancelled`，MaybeSent 不变。
- `Judge(exec ExecutorState, callerLive bool, now time.Time) (Failure, bool)`：判断调用是不是该结束了。now 只用来和截止时间 dispatchBy 比较。
  - Requested 状态下，超时、gen 失效或调用方租约失效，都结束为 Abandoned（MaybeSent=false）。
  - Dispatched 或 Responding 状态下，gen 失效结束为 `Lost(ExecutorLost)`，调用方租约失效结束为 `Lost(CallerLost)`。两者都是 MaybeSent=true。

```mermaid
stateDiagram-v2
  [*] --> Requested
  Requested --> Dispatched: "MarkDispatched（提交后回 ack）"
  Dispatched --> Responding: "MarkResponding"
  Responding --> Completed: "Complete"
  Dispatched --> Failed: "Fail"
  Responding --> Failed: "Fail"
  Requested --> Abandoned: "超时、gen 失效、caller 失效<br/>MaybeSent=false"
  Dispatched --> Lost: "gen 或 caller 失效<br/>MaybeSent=true"
  Responding --> Lost: "gen 或 caller 失效<br/>MaybeSent=true"
  Requested --> Cancelled: "Cancel"
  Dispatched --> Cancelled: "Cancel"
  Responding --> Cancelled: "Cancel"
```
#### 2.3 BrowserCallBody：响应体日志（日志）

响应体按顺序存成一条日志。只有当前代的持有进程能写，读者按游标接着读。

- **谁能写。**
  - 流的键是 RequestID。`Logs.Create` 时绑定 `FenceKey=ExecutorKey(owner)`。fence（围栏）指写入时附上“我是第几代持有者”，代号过时就被拒绝。
  - 唯一的写者是持有这个 gen 的进程。
  - 追加时，store 在同一个事务里校验四样：expectedSeq、key、当前 gen、按数据库时钟是否到期。
- **怎么读。** seq 从 1 开始连续编号。读者按游标（读到哪了的记号）接着读，不丢不重。
- **什么时候能写。** 只有 BrowserCall 处于 Responding 时才能追加，进入终态后不再追加。
- 方法：`AppendChunks(expectedSeq, lease, chunks) error`，`ReadFrom(cursor) iter.Seq2[BodyChunk, error]`。

#### 2.4 ReadinessView：现在能不能发（视图）

就绪判断只看已经提交到数据库的状态。所以在同一个提交状态下，任何进程算出来的结果都一样。

- 只由两样东西决定：
  - 已持久化的执行器租约，即 `Leases.Get` 加 `Check` 得到的 ExecutorState；
  - machine 的 Online/Capabilities 快照。
- 不读本进程里的 WS 连接状态，也不接收应用时钟。
- 每种位置用自己的函数判定：`DirectReadiness`、`BrowserReadiness`、`MachineReadiness`。Location 没有注册时，由 `ByLocation` 返回 NotReady。

#### 2.5 值类型

| 类型 | 说明 |
|---|---|
| `Location` | 发出位置：server、browser、machine，零值无效 |
| `Target{Location; Owner; Machine kernel.MachineID; Caller *kernel.LeaseRef}` | 发送目标 |
| `Request{ID; Method, URL; Header; Body; Auth; Attempt}` | 请求。领域规则只读 Method、URL、Header、Auth.Header |
| `Auth{Header, Prefix string; Value kernel.Secret}` | 唯一装明文凭据的类型，零值表示没有凭据 |
| `AuthSlot{Header, Prefix, Query}` | 凭据在请求里的位置，RoundTripper 按它替换占位 |
| `Attempt{Run, Parent, Root; RunExec; CatalogModelID, ChannelID, Format}` | 这次尝试的来历，不发往上游（说明见表下） |
| `SealedAuth` | 密封后的 Auth.Value（说明见表下） |
| `ResponseHead` | 上游状态码和响应头，原样透传 |
| `BodyChunk{Seq, Data}` | 响应体的一块 |
| `Readiness{OK; Reason; Detail}` | 带类型的就绪判断 |
| `Kind` | 错误大类：NotReady、Blocked、Unreachable、Interrupted、Redirected |
| `Reason` | 具体原因（取值见表下） |
| `Error{Kind; MaybeSent; Reason; Err}` | 对外的错误，实现 Unwrap |
| `Failure{Kind; Reason; MaybeSent}` | 领域判定结果，`AsError(cause)` 原样转成 Error |
| `SendPhase` | 发送进行到哪一步，有先后顺序（取值见表下） |
| `NetPolicy{BlockPrivateNetworks}` | 网络策略，由 host 按部署形态构造，只作用于 direct |
| `TabID`、`ProcessID` | 不透明 ID |
| `Holder{Tab; Proc; PageSecure}` | 执行器伴随行 |
| `ExecutorState` | Vacant、`Held{Ref; Holder}`、Expired，不带 ExpiresAt |
| `AdmitMode` | AdmitAcquire、AdmitSteal |
| `MachineStatus{Online, Revoked, HasHttpRelay}` | machine 快照，egress 不拥有这份状态 |

补充说明：

- `Attempt`：RunExec 是录制用的 lane 身份，只有 capture 读。
- `SealedAuth`：用 egress-relay 子密钥加密，以 RequestID 为 AAD（附加认证数据，换了 RequestID 就解不开）。
- `Reason` 的取值：Ready、NoBrowserExecutor、BrowserExecutorExpired、MachineOffline、MachineRevoked、MachineNoRelay、LocationInvalid、ForbiddenHeader、PrivateNetwork、MixedContent、InvalidRequest、DispatchTimeout、ExecutorLost、CallerLost、StreamBroken。
- `Error`：`egress.NotSent` 用 errors.As 取出它，读其中的 MaybeSent。
- `SendPhase` 的顺序：NotStarted < Resolving < Connecting < ConnAcquired < RequestWritten < HeadReceived < Streaming。
#### 2.6 事件

事件只是唤醒信号（Hint），不承载事实。它和状态变化在同一个事务里发布。

| 事件 | 携带 | 作用 |
|---|---|---|
| `ExecutorAcquired` | owner、gen、tab、proc、mode | 提示就绪状态变了 |
| `ExecutorReleased` | owner、gen | 提示就绪状态变了 |
| `CallRequested` | requestID、owner、gen | 唤醒持有进程，给标签页推 call 帧 |
| `CallDispatched` | requestID | 回 ack 的前提 |
| `CallCancelled` | requestID | 让持有方中止 fetch |
| `BodyAppended` | requestID、lastSeq | 唤醒在别的进程里停靠等待的读者 |
| `CallEnded` | requestID、终态、Failure | 调用结束 |

“停靠”指读者读到末尾、登记一下然后睡着，等有新数据时被叫醒。

#### 2.7 领域服务

**就绪判断：**

- `DirectReadiness()`：永远是 OK。
- `BrowserReadiness(s)`：Held 为 OK，Vacant 为 NoBrowserExecutor，Expired 为 BrowserExecutorExpired。
- `MachineReadiness(m)`：依次检查 Revoked、Online、HasHttpRelay。

**直连失败的判定：**

`ClassifyDirectFailure(reached SendPhase, r Reason) Failure` 是 direct 判定 MaybeSent 的唯一规则。

- 到了 ConnAcquired（已拿到连接）及之后的阶段才失败：记为 Interrupted，MaybeSent=true。
- 在这之前失败：记为 Unreachable，MaybeSent=false。
- 适配器只上报观测到的最远阶段，自己不做判定。

**拨号地址检查：**

`CheckDialAddr(p, ip)` 防止请求打到内网。

- 先把 IPv4-mapped 地址还原成 IPv4。
- 再拒绝这些地址：loopback、私网、链路本地（含 169.254.169.254）、ULA、CGNAT、unspecified、multicast。
- 每个实际拨号的 IP 都要检查，以防 DNS rebinding（域名先解析到公网地址，真正连接时又换成内网地址）。

**请求校验：**

- `ValidateTarget(t)`：Location 不能是零值；machine 位置必须带 Machine。
- `ValidateRequest(r)`：scheme 只允许 http 或 https。Header 里出现和 `Auth.Header` 同名的头时拒绝。
- `ValidateForBrowser(r, pageSecure)`：
  - 拒绝浏览器禁止设置的头。
  - https 页面上，用 http 访问非安全来源时拒绝。安全来源指 localhost、*.localhost、127.0.0.0/8、::1。
  - http 页面不做混合内容预检。

**租约键：**

- `ExecutorKey(owner) = "egress:exec:"+Owner`：会被复用，永不 Forget。
- `PrivateCallerKey(id) = "egress:req:"+RequestID`：调用结束后回收。

#### 2.8 错误

| 错误 | 什么时候出现 | Kind / MaybeSent |
|---|---|---|
| `ErrExecutorHeld` | 别的标签页持有有效租约 | 内部错误 |
| `ErrExecutorLeaseLost` | 释放、推进或追加时，gen 不符 | 内部错误 |
| `ErrNoExecutor` | 执行器是 Vacant 或 Expired | NotReady / false |
| `ErrMachineUnavailable` | machine 不可用，带 Reason | NotReady / false |
| `ErrPrivateNetworkBlocked` | CheckDialAddr 拒绝 | Blocked / false |
| `ErrMixedContent` | https 页面用 http 访问非安全来源 | Blocked / false |
| `ErrForbiddenHeader` | 和 Auth.Header 同名，或是浏览器禁止的头 | Blocked / false |
| `ErrInvalidRequest` | ValidateRequest 或 ValidateTarget 失败 | Blocked / false |
| `ErrDispatchTimeout` | 过了 dispatchBy 还是 Requested | NotReady / false |
| `ErrExecutorLost` | 发出后执行器 gen 失效 | Interrupted / true |
| `ErrCallerLost` | 调用方租约失效 | Interrupted / 取当前值 |
| `ErrCallExists` | 同一 RequestID 已有调用行 | 内部错误 |
| `ErrAlreadyDispatched` | 重复申请 dispatch，不回 ack | Interrupted / true |
| `ErrCallTerminal` | 对已结束的调用执行命令 | 内部错误 |
| `ErrInvalidTransition` | 命令不符合当前状态 | 内部错误 |
### 3. 用例（egress/app）

“类型”一列：stream 是流式发送，query 是只读查询，command 是改状态的命令，reaction 是对事件的反应，job 是后台任务。

| 用例 | 类型 | 输入 | 输出 | 端口 |
|---|---|---|---|---|
| DirectSend | stream | ctx, Target(server), Request | `*egress.Response` 或 `*Error` | DirectTransport |
| DirectReady | query | ctx, Target | Readiness | 无 |
| BrowserSend | stream | ctx, Target(browser, Caller 可 nil), Request | `*egress.Response` 或 `*Error` | ExecutorRepo, CallStore, CallSignals, CallerLeases, Sealer, kernel.Clock |
| BrowserReady | query | ctx, Target | Readiness | ExecutorRepo |
| MachineSend | stream | ctx, Target(machine), Request | `*egress.Response` 或 `*Error` | MachineRelay, CallerLeases, kernel.Clock |
| MachineReady | query | ctx, Target | Readiness | MachineRelay |
| AcquireExecutor | command | owner, tab, proc, pageSecure | LeaseRef 或 ErrExecutorHeld | ExecutorRepo |
| ReleaseExecutor | command | ref | error | ExecutorRepo |
| DeliverPendingCalls | reaction | owner, gen | 无 | CallStore, Sealer, TabPusher |
| CancelOrphanedCalls | reaction | owner, gen 或全局 | 取消数 | CallStore, CallerLeases |
| RecordDispatched | command | callID, exec | error | CallStore |
| RecordResponseHead | command | callID, exec, status, header | error | CallStore |
| AppendResponseBody | command | callID, exec, expectedSeq, chunks | newSeq, error | CallStore |
| FinishCall | command | callID, exec, `*Failure` | error | CallStore |
| SweepCalls | job | 无（work kind egress.sweep） | 清理数 | CallStore, ExecutorRepo, CallerLeases, kernel.Clock |

关键流程：

**DirectSend（服务端直连）**

1. 先 `ValidateRequest`，再调 `DirectTransport.Do(r, NetPolicy)`。
2. 失败时，按上报的 SendPhase 调 `ClassifyDirectFailure`。
3. 3xx 原样返回，不重试。

**BrowserSend（经浏览器发送）**

1. 校验请求后读 `ExecutorRepo.View`。执行器不是 Live 时，返回 NotReady、MaybeSent=false。
2. 做 `ValidateForBrowser` 预检。
3. Caller 为 nil 时，先 Hold 再取一个私有钥匙，读 body 期间不续租，结束后放手、done。
4. 用 `Sealer.Seal` 密封 Auth.Value，然后 `CallStore.Create`，同一个事务里发 CallRequested。
5. 读循环按游标 `ReadBody`，一块一块 yield 出去。
   - 读到末尾时，先等一个聚批窗口再读；还是空的才 `ParkReader`（停靠等唤醒）。
   - 每次醒来都跑一遍 `Judge`。
6. ctx 取消，或调用方 break 时，执行 Cancel。

浏览器专用的请求头由 model 放进 `RequestTemplate.Header`，egress 不自己构建。

**MachineSend（经用户电脑发送）**

1. 用 `MachineRelay.Status` 和 `MachineReadiness` 判断 machine 能不能用。
2. Caller 为 nil 时，取私有钥匙填进 `t.Caller`。
3. 调 `Relay`，结果原样透传。

**执行器生命周期**

- WS 连上时 Hold，再 Acquire。连接的 ctx 用 Hold 返回的那个，本进程自停时连接随之关闭。
- 遇到 `ErrExecutorHeld`，而且持有者是同一个 tab 时，改用带 `Steal()` 的 Acquire。成功后补扫一次 DeliverPendingCalls。
- WS 心跳只管连接本身；收到心跳和 Resync 时跑 CancelOrphanedCalls、DeliverPendingCalls。

**AppendResponseBody（追加响应体）**

`CallStore.AppendBody` 在一个事务里做完三件事：

- 调用行的 version CAS（比较版本号，没变才写）；
- 带 exec fence 的 `Logs.Append`；
- `Leases.Check(caller)`。

caller 失效时，在同一个事务里 Cancel，并返回 `ErrCallerLost`。

**FinishCall（结束调用）**

- Dispatched 之后 fetch 被拒绝（包括重定向和 CORS），一律记为 Fail、MaybeSent=true。
- 对已经是终态的调用，幂等返回（重复调用不报错，也不改状态）。

**SweepCalls（定期清扫），依次五步：**

1. 全局 CancelOrphanedCalls。
2. 对超时或执行器失效的调用跑 Judge。
3. 取消存活超过 maxCallLifetime 的调用。
4. 清理过期的终态行。
5. `CallerLeases.ForgetEnded`，只回收 `egress:req:` 键。
### 4. 端口与契约

端口是用例自己写的接口，说明“我需要别人帮我做什么”，由数据适配器或 host 来实现。下面先用白话说明每个端口的约定，代码里的注释是原始写法。

- **ExecutorRepo：存取执行器租约。**
  - 每个用户一把 `store.Lease`，键是 `"egress:exec:"+owner`，gen 就是租约的 gen。伴随行在同一个事务里写入。
  - View 在一个短事务里做 Get+Check，没有租约时返回 ErrNotFound。
  - Acquire 只在空闲或持有者已死时成功，否则返回 ErrExecutorHeld。带 Steal 的无条件 gen+1。
  - Release 时 gen 不符，返回 ErrExecutorLeaseLost。
  - 每次状态迁移都在同一个事务里发 Hint。
- **CallStore：存取调用行和响应体日志。**
  - Create 按 RequestID 幂等，同时用 Logs.Create 建 body 流（FenceKey 是执行器键）。caller 存在旁边的列里，不算进 version。
  - AppendBody 在一个事务里做完：version CAS、`Logs.Append(expectedSeq, fence=exec)`、`Leases.Check(caller)`。
  - 出错时：exec 失效返回 ErrLeaseLost；caller 失效就 Cancel 并返回 ErrCallerLost；version 变了返回 ErrConflict。
  - 只有存在停靠行时，才发 BodyAppended 并清除停靠行。ParkReader 写入后，如果 body 已经越过 atSeq，返回 advanced=true（不用睡，直接接着读）。
  - 落到盘上的凭据只有 Sealer 加密后的密文。
- **CallerLeases：调用方的私有租约。**
  - 只在 Target.Caller 为 nil 时用，browser 和 machine 共用。
  - Hold 取私有键 `"egress:req:"+RequestID`，并在同一个事务里写登记行。
  - Lost 在一个短事务里逐个 Check。
  - ForgetEnded 只 Forget 登记行里的 `egress:req:` 键，返回 ErrLeaseHeld 的保留。可以重复执行。
- **CallSignals：唤醒信号。**
  - 提交后才投递，可能丢、可能合并、可能重复。
  - 使用方必须配 tick 兜底，醒来后重新读状态。
- **DirectTransport：服务端直连发送。**
  - 只尝试一次，`CheckRedirect=ErrUseLastResponse`，3xx 原样返回。
  - Auth 在发出前一刻写入，不进日志。
  - 拨号器的 Control 对每个实际拨号的 IP 调 CheckDialAddr。BlockPrivateNetworks 开启时不走代理。
  - 失败时只报到达了哪个 SendPhase。
- **MachineRelay：经用户电脑中继。**
  - 两个方法都先校验 machine 是否属于 t.Owner，不属于就按 MachineRevoked 处理。Status 只读持久状态。
  - Relay 要求 t.Caller 不为 nil。machine 把它写进不可变的 Call.Caller，并在写每批 body 的事务里 Check。
  - 只尝试一次，不跟随重定向。
  - 电脑上的守护进程确认开始发送之前失败，一律 MaybeSent=false；之后失败为 true。
- **Sealer：凭据加密。**
  - AEAD（带认证的加密），AAD 是 RequestID。egress-relay 子密钥由 host 用 HKDF-SHA256 从根密钥派生，密文带 KeyID。
  - 换了 RequestID，或拿别的用途的密文来 Open，一定失败。
  - 无状态，可以并发用。
- **TabPusher：给标签页推帧。**
  - 只推给本进程里持有该 gen 的 WS 连接。
  - 本进程不持有时返回 ErrNotHolder，调用方忽略即可，持有方心跳补扫时会补发。
- **kernel.Clock：** 只用于业务截止时间（dispatchBy、maxCallLifetime、retention）、聚批窗口和 tick。租约到期不经过它。
```go
package app

// ExecutorView{Ref kernel.LeaseRef; Tab domain.TabID; PageSecure bool; Live bool}
// 每个 owner 一把 store.Lease，key="egress:exec:"+owner，gen 即 lease gen，伴随行同 Tx 写入。
// View 在短 Tx 内 Get（含 Live），无钥匙返回 ErrNotFound。Acquire 仅空闲或持有者已死时成功，否则 ErrExecutorHeld。
// Steal 无条件 gen+1。Release gen 不符返回 ErrExecutorLeaseLost。调用前连接已 Hold。迁移同 Tx 发 Hint。
type ExecutorRepo interface {
	View(ctx context.Context, owner kernel.Owner) (domain.ExecutorView, error)
	Acquire(ctx context.Context, c domain.ExecutorClaim) (kernel.LeaseRef, error)
	Steal(ctx context.Context, c domain.ExecutorClaim) (kernel.LeaseRef, error) // Acquire 带 Steal()
	Release(ctx context.Context, ref kernel.LeaseRef) error
}

// Create 按 RequestID 幂等，同时 Logs.Create body 流（FenceKey=执行器键）。caller 存旁列，不进 version。
// AppendBody 单事务：version CAS + Logs.Append(expectedSeq, fence=exec) + Leases.Check(caller)。
// exec 失效 ErrLeaseLost；caller 失效则 Cancel 并返回 ErrCallerLost；version 变化 ErrConflict。
// 仅存在停靠行时发 BodyAppended 并清除停靠行。ParkReader 写入后若 body 已越过 atSeq，返回 advanced=true。
// 落盘的凭据只有 Sealer 密文。
type CallStore interface {
	Create(ctx context.Context, c *domain.BrowserCall, caller kernel.LeaseRef) error
	Get(ctx context.Context, id kernel.RequestID) (*domain.BrowserCall, uint64, error)
	Save(ctx context.Context, c *domain.BrowserCall, expectedVersion uint64) error
	AppendBody(ctx context.Context, id kernel.RequestID, callVersion uint64, expectedSeq kernel.Seq, exec kernel.LeaseRef, chunks [][]byte) (kernel.Seq, error)
	ReadBody(ctx context.Context, id kernel.RequestID, fromSeq kernel.Seq, limit int) ([]domain.BodyChunk, error)
	ParkReader(ctx context.Context, id kernel.RequestID, atSeq kernel.Seq) (advanced bool, err error)
	ListRequested(ctx context.Context, owner kernel.Owner, gen uint64) ([]*domain.BrowserCall, error)
	ListOpenWithCaller(ctx context.Context, owner kernel.Owner, limit int) ([]OpenCall, error)
	ListOpenBefore(ctx context.Context, before time.Time, limit int) ([]*domain.BrowserCall, error)
	PurgeEnded(ctx context.Context, endedBefore time.Time, limit int) (int, error)
}

// Hold 取私有键 "egress:req:"+RequestID 并同 Tx 写登记行；仅 Target.Caller 为 nil 时用，browser 与 machine 共用。
// Lost 短 Tx 内一次 Get：gen 变了或持有进程已死即为 lost。ForgetEnded 只 Forget 登记行里的 egress:req: 键，ErrLeaseHeld 的保留，可重复执行。
type CallerLeases interface {
	Hold(ctx context.Context, id kernel.RequestID) (kernel.LeaseRef, error) // 内部先 store.Process().Hold，不续租
	Release(ctx context.Context, ref kernel.LeaseRef) error
	Lost(ctx context.Context, refs []kernel.LeaseRef) ([]bool, error)
	ForgetEnded(ctx context.Context, before time.Time, limit int) (int, error)
}

// 只是唤醒信号：提交后投递，可能丢失、合并、重复。使用方必须配 tick 兜底，醒来后重读状态。
type CallSignals interface {
	Watch(ctx context.Context, id kernel.RequestID) (<-chan struct{}, func())
	WatchOwner(ctx context.Context, owner kernel.Owner) (<-chan struct{}, func())
}

// 只尝试一次，CheckRedirect=ErrUseLastResponse，3xx 原样返回。Auth 在发出前一刻写入，不进日志。
// 拨号器 Control 对每个实际拨号的 IP 调 CheckDialAddr；BlockPrivateNetworks 开启时不走代理。失败只报到达的 SendPhase。
type DirectTransport interface {
	Do(ctx context.Context, r domain.Request, p domain.NetPolicy) (*egress.Response, domain.SendPhase, error)
}

// 两个方法都先校验 machine 归属 t.Owner，不归属按 MachineRevoked 处理。Status 只读持久状态。
// Relay 要求 t.Caller 非 nil，machine 把它写进不可变的 Call.Caller，并在每批 body 的 Tx 内 Check。
// 只尝试一次，不跟随重定向。守护进程确认开始发送之前的失败一律 MaybeSent=false，之后为 true。
type MachineRelay interface {
	Status(ctx context.Context, owner kernel.Owner, m kernel.MachineID) (domain.MachineStatus, error)
	Relay(ctx context.Context, t domain.Target, r domain.Request) (*egress.Response, error)
}

// AEAD，AAD=RequestID，egress-relay 子密钥由 host 用 HKDF-SHA256 从根密钥派生，密文带 KeyID。
// 换 RequestID 或拿其他用途的密文 Open 必失败。无状态，可并发。
type Sealer interface {
	Seal(id kernel.RequestID, plain []byte) ([]byte, error)
	Open(id kernel.RequestID, sealed []byte) ([]byte, error)
}

// 只推给本进程内持有该 gen 的 WS 连接；不持有时返回 ErrNotHolder，调用方忽略，持有方心跳补扫时补发。
type TabPusher interface {
	Push(ctx context.Context, owner kernel.Owner, gen uint64, f TabFrame) error
}

// kernel.Clock 只用于业务截止（dispatchBy、maxCallLifetime、retention）、聚批窗口和 tick。租约到期不经过它。
```
对外公开的类型和函数（定义包 `egress`）：

- `Sender`：发送和查询就绪的统一接口。
- `ByLocation`：把三个提供方按 Location 组合成一个 Sender。
- `NotSent`：判断一个错误能不能证明请求没发出去。
- `RoundTripper`：把 Sender 包成 `http.RoundTripper`。每个绑定只允许一次往返。
  - 过程：校验占位、删掉占位、按 AuthSlot 换上真凭据。
  - 3xx 原样返回，ErrBody 镜像进 obs。

```go
package egress

type Sender interface {
	Send(ctx context.Context, t Target, r Request) (*Response, error)
	Ready(ctx context.Context, t Target) Readiness
}

func ByLocation(m map[Location]Sender) Sender
func NotSent(err error) bool

// 每个绑定只允许一次往返：校验占位、删除占位、按 AuthSlot 替换凭据、3xx 原样返回、ErrBody 镜像进 obs。
func RoundTripper(s Sender, t Target, tpl RequestTemplate, obs *Observation) http.RoundTripper

type RequestTemplate struct{ /* Auth、AuthSlot、Header、Attempt */ }
type Observation struct{ /* Sent, Status, RetryAfter, ErrBody, Err */ }

const PlaceholderKey = "..."
```

### 5. 入口

**三个 Sender**

- `egress/direct`：`New(app.DirectSend, app.DirectReady) egress.Sender`，服务 server 位置，声明能力 `Caps{PreciseFailure, RawRedirect}`。
- `egress/browser`：`New(app.BrowserSend, app.BrowserReady) egress.Sender`，服务 browser 位置。
- `egress/machine`：`New(app.MachineSend, app.MachineReady) egress.Sender`，服务 machine 位置。

它们是这样接到模型调用上的：

1. host 用 `egress.ByLocation` 把三者组合成一个 Sender，注入 model。
2. model 每次调用时，用 `egress.RoundTripper` 把组合后的 Sender 包成模型客户端的 `HTTPClient.Transport`。
3. capture（录制）装饰器包在组合结果外面。

**`egress/ws`：浏览器执行器的 WS 入口**

- 认证：用请求头里的凭据或 ticket。
- 钥匙：连上时 Hold 再 Acquire，不续租，正常关闭时在事务里 Release、再 done。
- 帧和用例的对应：dispatched 帧对应 RecordDispatched，head 帧对应 RecordResponseHead，chunks 帧对应 AppendResponseBody，end 帧对应 FinishCall。
- chunks 先攒批，满 50ms 或 32KB 再写。
- 遇到 `ErrCallTerminal` 或 `ErrCallerLost` 时，给标签页下发 abort。
- 入口订阅 owner 信号来触发 DeliverPendingCalls，并实现 TabPusher。
- call 帧要求标签页的 fetch 使用 `redirect:'error'`。

**其他入口**

- `egress/httpapi`：`GET /egress/readiness?location=&machine=`，调用组合 Sender 的 Ready。Owner 取自 Principal（当前登录身份）。
- `egress/worker`：暴露 `SweepHandler(ctx) error`，由 host 注册为 work kind `egress.sweep`（一种后台工作项）。
### 6. 数据适配器

**`egress/data/sql`：实现 ExecutorRepo、CallStore、CallerLeases、CallSignals。**

- 执行器 gen、私有 caller 租约和存活判定，都建在 `store.Leases`（Acquire 含 Steal 参数、Release、Get、Check、Forget）和 `store.Process`（Hold）上。
- body 流用 `Logs.Create/Append`，带执行器 fence。
- `store.Hints` 只在状态迁移和读者停靠时，在事务里发布。
- 调用行的 version 用 ExpectOne CAS。停靠标记单独放一行，所以读者写停靠标记不会让调用 version 对不上。
- SQL 只写一份，方言差异用 `store.Pick` 处理，迁移脚本按引擎分目录。
- 仓储测试用 `storetest/matrix.Run`，在 PostgreSQL 和 SQLite 上各跑一遍。

**`egress/data`：实现 DirectTransport。**

- 基于 `net/http`，不重试，`CheckRedirect` 返回 `ErrUseLastResponse`。
- `net.Dialer.Control` 调 `CheckDialAddr`。
- BlockPrivateNetworks 开启时，把 Proxy 设为 nil。
- 用 httptrace 上报 SendPhase。

**`egress/data/sealbox`：实现 Sealer。**

`New(key []byte, keyID string)`，用 AES-256-GCM 加随机 nonce，AAD 是 RequestID，密文以 KeyID 为前缀。

**MachineRelay 不由 egress 自己的适配器实现。** host 用一个薄适配器把它接到 machine 的 HttpRelay，并把结果映射成 `domain.MachineStatus` 和 `*domain.Error`。

**部署形态的差异只落在两处：**

- host 构造的 `NetPolicy`：多实例云开启 BlockPrivateNetworks，单机和桌面关闭；
- store 引擎。

egress 自己的代码路径在三种形态下完全相同。调用方和持有者在同一个进程里时，也一律走调用行、body 日志和 Hint，没有内存捷径。

### 7. 包与允许的 import

| 包 | 职责 | 允许 import |
|---|---|---|
| `egress` | 定义包：Sender、Response、NotSent、ByLocation、RoundTripper、RequestTemplate、PlaceholderKey、Observation，并用别名重新导出 domain 值类型 | stdlib（net/http、io、bytes、sync/atomic、iter）、kernel、egress/domain |
| `egress/egresstest` | Sender 契约测试套件，按 Caps 选用例，每个 SendPhase 各一个用例 | stdlib、testing、kernel、egress |
| `egress/domain` | 值类型的唯一定义、聚合、领域服务 | stdlib、kernel |
| `egress/app` | 用例与端口 | stdlib、kernel、egress（仅 Response）、egress/domain |
| `egress/direct`、`egress/browser`、`egress/machine` | 三个 Sender 薄入口 | stdlib、kernel、egress、egress/app |
| `egress/ws` | 标签页执行器 WS 入口 | stdlib、kernel、identity、egress/app、egress/domain、WS 库 |
| `egress/httpapi` | 就绪查询 | stdlib、kernel、egress |
| `egress/worker` | 清扫任务 | stdlib、egress/app |
| `egress/data/sql` | 持久化适配器 | stdlib、kernel、store、egress/domain、egress/app |
| `egress/data` | 直连传输 | stdlib（net、net/http、httptrace、netip）、egress、egress/domain、egress/app |
| `egress/data/sealbox` | 凭据密封 | stdlib（crypto/aes、crypto/cipher、crypto/rand）、kernel |

外部上下文（model、capture）只能 import 定义包 `egress` 和 `egress/egresstest`。egress 不 import machine，也不 import 其他任何业务上下文。

> 注：本节和几份设计稿的写法有出入，说明如下。
>
> - 战术稿 D-egress-app-1 写的是“一个 Sender 内部按 Location 分派”。entries 和战略稿写的是三个提供方加 `ByLocation` 组合。本节按后者写。
>   - 理由：两种写法对外效果相同，model 只看到一个组合后的 Sender，每个请求按 Location 分派。
>   - 但三个提供方让每种位置的端口依赖互不相干，也让 egresstest 能按 Caps 分别验证。
> - D-egress-app-2 提到的 `IsSafeToFailover`，已被 `egress.NotSent` 取代。
> - D-egress-7 的 SealedHeaders，已收窄为只密封 `Auth.Value` 的 SealedAuth。
