## 上下文 machine

> 2026-12-30 对照：`machine/data/sealbox` 已移除并直接使用 `kernel/sealbox`；连接表、持有循环、流等待器、脱离取消清理上下文与四点调用方存活守卫（入队、派发前、收帧、静默期周期巡检）及日志聚批写入已统一复用 L1 `relay/app` 原语，流读取收口为单快照；未变更任何 SQL 迁移。详见 `docs/decisions.md`。

> 2026-12-10 对照：本节是重构期的冻结快照。之后守护进程协议升到 1.3，正文没有写进去：1.1 加子树遍历（执行环境的 `FS.Walk`，`Glob` 与云同步一次往返），1.2 加无状态批量写入 `fs.put`（非持久调用派发后清空载荷），1.3 加无状态批量读取 `fs.get`（执行环境的可选能力 `BatchReader`）。低于 1.1 的客户端做遍历直接报能力缺失；批量写入和读取在旧客户端上退回逐文件调用。以 `docs/decisions.md` 里对应的三条为准。

> M59 第 3 步（arch-round2 3.2，11-06 定，代码由 r3-handle 落地，r3-move 只落了一部分，未落的见 D-r3-16）对本节的统一改写，正文里旧写法以这里为准：本上下文的 `Atomic` 删掉，独立命令在用例里持有 `store.DB` 直接 `InTx`；data 层导出 `Bind(tx)` 和 `ReadBind(snapshot)`，经 `store/query` 跑 SQL，app 只持有和往下传不透明句柄（D-r3-2、D-r3-3）；追加不带围栏参数，围栏在开事务时用 `Fenced` 声明（D-r3-4）；对下层的读写直接 import 下层的 app 和 domain，用下层的类型，原来“由使用方声明、host 适配”的端口和翻译删掉，只留真有多个实现的和登记点（D-r3-1、D-r3-8）；worker 包导出完整的工作项登记，host 只收集（D-r3-10）；调参常数放在本上下文的 domain（D-r3-12）。 本上下文特有：离线重试 30 秒进 machine/domain（D-r3-12）；收包时从 Call 行读出的调用方钥匙用 `Leases.Check` 并进事务的围栏集合，不拆成两个事务（D-r3-4）。

machine 管的是“用户的电脑”这件事：配对、认证、保持连接，再把服务端的操作请求送到电脑上执行。

具体有三块：

- 配对并认证用户电脑。
- 连接由电脑主动发起，连到服务端（出站连接）。服务端只有一个进程持有这条连接，这个进程叫持有者（holder）。
- 服务端要在电脑上做的事，拆成几类基本操作（原语）：exec（跑命令）、文件、进程、HTTP 中继。每次调用都路由到当前的持有者，由它转给电脑。

desktop 自己这台电脑也登记成一台 machine。区别只在传输方式：它不走网络，而是在同一个进程里直接调用（进程内传输，inproc）。

三种部署形态（desktop、single、cloud）走的是同一条路径：同样的持有、同样的围栏、同样的调用流程。desktop 只是其中最简单的特例。围栏指写数据时附上“我是第几代持有者”，代号过时的写入会被拒绝。

本节以 tactical 数据为准。tactical 里有几处前后矛盾，这里按较晚的修订合并：

- 配对（Pairing）多了一个 Confirmed（已确认）状态（D-machine-app-16）。
- `CheckLease` 返回的 `ErrLeaseLost` 是 soft 错误（D-int-74）。soft 错误的意思是：报错了，但事务还能接着用。它取代了 D-machine-app-24 里“先回滚、再另开一个 Tx”的做法。
- execenv 的 `Destroy` 以入口一节的描述为准，会发 `Op{world.destroy}`。它取代了 D-machine-app-21 里“不做任何操作”的说法。

### 领域

#### 聚合、日志与视图

这里有三种数据形态：

- 聚合：一组必须一起保持一致的数据，整体读写。
- 日志：只追加、不修改的记录。
- 视图：从别的数据算出来、只用来读的数据。

下面逐个说明每个对象的规则（不变式，即任何时候都必须成立的规则）和状态变化。

##### Pairing（配对）

形态：聚合。

规则：

- 密钥对由电脑上的守护进程生成，私钥永远不离开守护进程。
- Pairing 只存公钥 `PublicKey`，以及由公钥算出来的指纹 `Fingerprint`。两者都不可变。
- 配对短码（Code）和配对链接（LinkToken）都只能用一次。
- 只有已认证的用户身份（Principal）才能批准。批准时提交的指纹，必须和由公钥算出来的一致。
- 电脑归谁（Owner），在批准时才绑定。
- 批准之后，还要守护进程在电脑本地再确认一次。确认时才产出 `MachinePaired`。
- 到了 `now >= ExpiresAt`，只能转为 Expired（已过期）。

状态机：Pending → Approved → Confirmed；Pending/Approved → Cancelled \| Expired；终态不可逆。

##### Machine（机器）

形态：聚合。

规则：

- 每台机器只属于一个 Owner，Owner 不可变。
- `Origin=paired`（配对上来的机器）必须带公钥和指纹。
- `Origin=local`（desktop 本机）不带密钥，只接受 inproc 传输，也不能被吊销。
- 能力（Capabilities）和协议版本（ProtocolVersion），只能由一次通过验证的握手（Hello）来更新。
- 读写带 version CAS：写入时比对版本号，版本对不上就写失败。
- 还记着最后一次结束的持有：哪一代（ended_epoch）、什么时候（ended_at）。只由 `Tx.EndHolding` 写，只往前走，不带版本号，所以不和保存 Machine 冲突；保存 Machine 也不会改它（D-a37-1）。

状态机：Active → Revoked（终态）；local 机器始终是 Active。

##### 连接状态（由钥匙推出，不另存）

形态：视图。谁持有这台电脑的连接，只记在持有钥匙 `store.Lease("machine/<id>")` 上：钥匙是数据库里“这件事现在归我管”的一行，gen 是每次被拿到时递增的代号，就是 Epoch（持有代数），永不复用。钥匙的持有者是 store 的进程身份，它活着与否看它的存活行（D-a37-1）。

规则（`domain.View`）：

- 机器已吊销：Revoked。
- 钥匙没被拿过：Offline。
- 钥匙在、持有进程的存活行没过期：Connected。
- 钥匙已放开，或持有进程死了：Grace，截止 = 这一代持有结束的时刻（Machine 上记的）加宽限；还没记下就按现在算，下一次 sweep 记下。过了截止是 Offline。Grace 是断线后的宽限期，在这段时间里等电脑重连。
- “吊销后不能再持有”由 Machine 一行守住：Connect 按校验握手时读到的版本保存 Machine，Revoke 也改这一行，两者至多一个提交（D-machine-12，D-a37-1）。

断线（Disconnect）放开这一代的钥匙并记下时刻；持有进程死了没人放，由 sweep 看到时记下。

##### Call（调用）

形态：聚合。一次 Call 就是服务端让电脑做的一件事。

规则：

- Call 是有界原语：一定带截止时间（Deadline），不会无限挂着。
- 创建时记下目标机器 MachineID 和路由方式 RouteKind。
- 只接受来自同一台机器（同一 MachineID）、并且 `epoch >= DispatchEpoch` 的帧。DispatchEpoch 是派发这次调用时的持有代数。
- 调用方（Caller）不可变，可以为零值；非零时 Key、Gen 都得有。
- BaseOffset 在 Remote 路由时恒为 0。Local 路由的调用，只在首块落盘的同一个 Tx 里设定一次。
- 加密后的请求头（SealedHeaders）只能读一次。
- 终态不可逆。
- Call 行总是落库。body 只在收帧的进程里没有等待者时落库：Local 路由的读者就在发它的进程里，不论哪种 Op（D-a37-4）。

状态机：Queued -Dispatch→ Dispatched -Report→ Completed \| Failed；Queued -Cancel→ Cancelled(Requested)；Dispatched -Cancel→ CancelRequested -Report→ 终态；非终态 -AbortCallerLost→ Cancelled(CallerLost)；非终态 -Settle→ TimedOut \| Failed(offline\|revoked) \| Lost

状态名：Queued 排队中，Dispatched 已派发，Completed 完成，Failed 失败，Cancelled 已取消，CancelRequested 已请求取消，TimedOut 超时，Lost 结果丢失。Settle 是给还没结束的调用定结局。

##### CallBody（调用返回的数据块）

形态：日志。

规则：

- 以 (CallID, Seq) 唯一。日志 seq 一律从 1 起连续，没有例外。
- 追加时，在同一个事务里校验两件事：expectedSeq 对不对，以及租约 `Lease(Call.LeaseKey())` 还在不在。
- 最后一块必须是 End。
- 每块大小和总字节数都有上限。超了就以 `End(truncated)` 收尾。

状态机：Open → Ended。

##### MachineStatus（机器状态）

形态：视图。

规则：

- 由 Machine，加上 `View` 算出的 HolderView，投影得到。
- 只有 Connected 算 Online（在线）。
- Grace 显示为 Reconnecting（重连中），包括持有进程刚死、结束时刻还没记下的情况。

状态机：无。

#### 命令

下面是改变上述对象状态的全部方法。

```go
func NewPairing(pub PublicKey, meta Metadata, code PairingCode, ttl time.Duration, now time.Time) (*Pairing, PairingRequested, error)
func (p *Pairing) Approve(by kernel.Principal, shown Fingerprint, name string, now time.Time) error
func (p *Pairing) Confirm(now time.Time) (MachinePaired, error)
func (p *Pairing) Cancel(now time.Time) error // Pending 和 Approved 都可以取消
func (p *Pairing) Expire(now time.Time) error

func NewPairedMachine(ev MachinePaired) *Machine
func NewLocalMachine(owner kernel.OwnerID, install InstallID, meta Metadata) *Machine
func (m *Machine) Rename(name string) (MachineRenamed, error)
func (m *Machine) ApplyHello(h VerifiedHello) (MachineCapabilitiesChanged, bool)
func (m *Machine) Revoke(by kernel.Principal, now time.Time) (MachineRevoked, error) // 必须与钥匙的 FenceLease 在同一事务内执行
func (m *Machine) EndHolding(h Holding, now time.Time) (HoldingEnd, bool)      // 钥匙不再连着、这一代的结束还没记时，给出要记的结束

func NewCall(id CallID, m *Machine, route RouteKind, op Op, caller kernel.LeaseRef, sealed SealedHeaders, deadline time.Time) (*Call, CallQueued, error)
func (c *Call) Dispatch(hv HolderView, now time.Time) (Op, SealedHeaders, CallDispatched, error)
func (c *Call) Report(from kernel.MachineID, epoch Epoch, r Outcome, now time.Time) (CallEnded, error)
func (c *Call) Cancel(now time.Time) (CallCancelRequested, bool)
func (c *Call) AbortCallerLost(now time.Time) (CallEnded, bool)
func (c *Call) Rebase(base, head kernel.Seq) error
func (c *Call) Settle(hv HolderView, now time.Time) (CallEnded, bool)
func (c *Call) Caller() (kernel.LeaseRef, bool)
func (c *Call) LeaseKey() string // "machine/<Call.MachineID>"，不使用连接自报的机器

func AppendChunks(c *Call, expectedSeq kernel.Seq, chunks []BodyChunk) error
func Fold(chunks []BodyChunk) (Outcome, bool)
func Status(m *Machine, hv HolderView) StatusView
```

#### 值对象

值对象是只表示一个值、本身没有身份的小类型。

标识：

- `MachineID`、`CallID`、`InstallID`：分别标识一台机器、一次调用、一次 desktop 安装。
- `PairingID` 是高熵值（很难猜），只有守护进程知道。

密钥与配对码：

- `PublicKey`：ed25519 公钥。
- `Fingerprint`：公钥 SHA-256 摘要，按分组显示，给用户肉眼比对。
- `PairingCode`：一次性短码，至少 40 bit 熵。`LinkToken` 是它的链接形式。

连接与持有：

- `Origin`：paired 或 local。
- `Transport`：inproc 或 ws。由入口给出，不由对端自报。
- `Epoch`：持有代数，等于 store.Lease 的 gen。
- `Holding`：钥匙的事实：Epoch（gen）、Held（有持有者）、Live（持有进程活着）。
- `HoldingEnd`：一代持有结束的 Epoch 和时刻。
- `HolderState`：Connected、Grace、Offline 或 Revoked。
- `HolderView`：`View` 算出的结果，包含状态、Epoch 和 GraceUntil。
- `RouteKind`：Local 或 Remote。Local 是本进程的连接表持有钥匙的这一代，Remote 是别处持有、在 Grace 里，或本进程刚拿到还没进表。
- `Route`：Local(Epoch)、Remote(Epoch) 或 Wait(GraceUntil)。

调用相关：

- `Caller`：`kernel.LeaseRef` 类型。`BaseOffset`：`kernel.Seq` 类型。
- `Op`：Kind 加一段不透明的负载。Kind 包括 world.ensure 和 world.destroy。
- `SealedHeaders`：密文，领域层不看里面是什么。
- `BodyChunk`：日志 seq、字节，以及可选的 End。
- `Frame`：包含 From、Epoch、CallID、守护进程 seq 和块内容。
- `Verdict`：一帧的处置结论，取值 Deliver、Append(base)、DupAck、Drop、IgnoreAck 或 Gap。
- `CancelReason`：Requested 或 CallerLost。
- `Outcome`：Completed、Failed(FailureKind)、Cancelled(CancelReason)、TimedOut 或 Lost。

握手：

- `Nonce`：一次性挑战值，带过期时刻。
- `VerifiedHello`：已通过验证的握手。
- `ProtocolVersion` 和 `Supported`：协议的主次版本号，以及服务端支持的 [Min, Max] 区间。
- `Capabilities`：守护进程支持的原语集合 {exec, fs, process, httprelay}，再加上 OS/arch。
- `Metadata`：显示名、hostname、OS 和守护进程版本。

#### 事件

“Hint”是一个只用来唤醒的信号，不带数据。下表里“同事务发 Hint”指和这次写入在同一个事务里发出。

| 事件 | 时机 | 载荷 |
|---|---|---|
| PairingRequested | 守护进程发起配对 | PairingID、Fingerprint、ExpiresAt |
| MachinePaired | 守护进程确认配对 | Owner、MachineID、PublicKey、Fingerprint、Name |
| MachineRenamed | 改名 | MachineID、Name |
| MachineCapabilitiesChanged | Hello 改变了能力 | MachineID、Capabilities、ProtocolVersion |
| MachineRevoked | 吊销 | Owner、MachineID、At；同事务发 Hint，由 environment 和 egress 消费 |
| CallQueued | 跨进程调用入队 | CallID、MachineID；同事务发 `machine/<id>` 的 Hint，谁持有就谁派发 |
| CallDispatched / CallCancelRequested | 派发；已派发的调用被取消 | CallID（派发时另带 Epoch） |
| CallEnded | 进入终态 | CallID、Outcome、WasDispatched；同事务发 Hint 唤醒调用方 |

#### 领域服务

领域服务是不属于某一个对象、但仍是纯业务规则的函数。

```go
func VerifyHello(m *Machine, t Transport, n Nonce, sig []byte, hello HelloFrame, now time.Time) (VerifiedHello, error)
func Negotiate(client ProtocolVersion, supported Supported) (ProtocolVersion, error)
func View(m *Machine, h Holding, grace time.Duration, now time.Time) HolderView
func RouteCall(m *Machine, hv HolderView, heldHere bool) (Route, error)
func Classify(c *Call, head kernel.Seq, waiter bool, f Frame) Verdict
func CheckPairable(fp Fingerprint, existing *Machine) error
func DaemonSeq(base, logSeq kernel.Seq) kernel.Seq
func LogSeq(base, daemonSeq kernel.Seq) (kernel.Seq, bool)
```

其中三个的规则：

- `VerifyHello`（验证握手）：
  - local 机器只接受 inproc 传输，并且只有在 inproc 下才免签名，因为进程内传输不存在冒名的对端。
  - paired 机器只接受 ws 传输，必须带有效的 nonce 和 ed25519 签名。
- `View`（从钥匙推出连接状态，规则见上“连接状态”）：Status、RouteCall、Settle 和 Sweep 都只认它的结果（D-machine-13）。
- `Classify`（判定一帧怎么处理）：规则全部写在这一处。
  - Remote 路由的首块必须是日志 seq 1，否则判为 Gap（缺块）。
  - Local 路由中途改走日志时，以守护进程最后一次 Ack 的 seq 作为 base。

这里有两套序号：日志 seq 是服务端日志里的块号；守护进程 seq 是守护进程给每个 Call 的块编的号。两者之间的换算靠偏移量 base（Call 上记的 BaseOffset），由 `DaemonSeq` 和 `LogSeq` 完成。

#### 错误

全部错误：ErrPairingExpired、ErrPairingClosed、ErrFingerprintMismatch、ErrAlreadyPaired、ErrKeyRevoked、ErrMachineRevoked、ErrLocalMachineImmutable、ErrNotOwner、ErrTransportMismatch、ErrBadSignature、ErrProtocolUnsupported、ErrStaleEpoch、ErrWrongMachine、ErrMachineOffline、ErrCapabilityMissing、ErrCallerInvalid、ErrCallClosed（只在领域内部用于判定幂等）、ErrHeadersConsumed、ErrBaseFixed、ErrBodyGap、ErrBodyEnded、ErrBodyTooLarge。

ErrWrongMachine 和 ErrNotOwner 要分开：

- ErrWrongMachine 是协议违例：帧来自另一台机器。
- ErrNotOwner 是越权：这个用户（Principal）不拥有这台机器。

两个混用的话，调用方就分不清是哪种情况（D-machine-15）。

### 用例

用例是对外提供的完整操作。类型的含义：command 改状态，query 只读，stream 边执行边返回数据，job 是后台任务，reaction 是收到信号后的反应。“端口”列是这个用例用到的外部依赖，定义见下一节。

| 名称 | 类型 | 输入 | 输出 | 端口 |
|---|---|---|---|---|
| RequestPairing | command | PublicKey、Metadata（未认证） | PairingID、Code、LinkToken、ExpiresAt | Atomic、Reader、Clock |
| PollPairing | query（长轮询） | PairingID | 配对状态；Approved 时附批准账户的登录标识，Confirmed 时附 MachineID | Reader、Wakeups、Clock |
| LookupPairing | query | Principal、Code 或 LinkToken | Fingerprint、Metadata、ExpiresAt | Reader、Clock |
| ApprovePairing | command | Principal、Code、Fingerprint、Name | Approved（不创建 Machine） | Atomic、Clock |
| ConfirmPairing | command | PairingID、accept 或 reject | accept 时返回 MachineID | Atomic、Reader、Clock |
| CancelPairing | command | PairingID，或 Principal 加 Code | 无（重复执行幂等） | Atomic、Clock |
| RegisterLocalMachine | command | owner、installID | MachineID（幂等 upsert） | Atomic |
| ListMachines | query | Principal | []StatusView | Reader、Clock |
| GetStatus | query | Owner、MachineID | StatusView | Reader、Clock |
| RenameMachine | command | Principal、MachineID、Name | 无 | Atomic |
| RevokeMachine | command | Principal、MachineID | 无 | Atomic、Clock |
| Connect | command | Conn、Nonce、HelloFrame、签名 | Epoch，或带关闭码的错误 | Atomic、Reader、Conn、Clock |
| KeepHolding | job | MachineID、Epoch | 无；持有期间订阅 `machine/<id>`，每次 Hint 和每 30 秒跑 OnMachineHint | Atomic、Conn、Wakeups |
| Disconnect | command | MachineID、Epoch | 无 | Atomic、Clock |
| Invoke | stream | Owner、MachineID、CallID、Op、明文请求头、Caller、Deadline | `iter.Seq2[BodyChunk, error]` | Atomic、Reader、Wakeups、Conn、Sealer、Clock |
| CancelCall | command | CallID | 无 | Atomic、Conn、Clock |
| OnMachineHint | reaction | `machine/<id>` 的 Hint | 无（不再持有就关连接；否则派发 Queued 调用、发出所有待发的取消） | Reader、Atomic、Conn、Sealer、Clock |
| ReceiveFrame | command | BodyChunk 或 End 帧 | 给守护进程的 Ack 或 Drop | Atomic、Conn、Clock |
| Sweep | job（machine.sweep） | 周期触发 | 无 | Atomic、Reader、Clock |
| Drain | reaction | SIGTERM | 无 | Atomic、Conn |

几个关键用例的原子边界（哪些步骤放在同一个事务里一起成功或一起失败）：

- **RevokeMachine（吊销机器）**：全部在一个 `Atomic.Do` 里，依次：
  1. Machine.Revoke，按读到的版本保存。
  2. `FenceLease(machine/<id>)`。
  3. 对每个还没结束的 Call 执行 Settle。
  4. 最后 Emit `machine/<id>`（持有者据此关连接）和 `machine.revoked/<owner>`。
- **Connect（电脑连上来）**：
  - 事务前先订阅 `machine/<id>`，所以入口第一次扫队列之后的 Hint 都到得了这条连接。
  - 在一个 `Atomic.Do` 里执行：ApplyHello，按读到的版本 SaveMachine（有没有变化都存），`AcquireLease`，Emit `machine/<id>`（之前的持有者据此关掉旧连接）。
  - 提交后，把连接放进进程内的 Connections 表，入口再执行 Reconcile、DispatchQueued，并启动 KeepHolding。
- **Disconnect（连接断了）**：一个事务里按这一代放开钥匙、`EndHolding(epoch, now)`；这一代已被顶替或吊销时什么都不改。
- **Invoke（发起一次调用）**：
  - Local 路由：在同一个事务里执行 `CheckLease(machine/<id>, epoch)`、NewCall、Dispatch 和 CreateCall，再调用 `SendCall(timeout = Deadline - now)`。
  - Remote 路由：只写入一个 Queued 状态的 Call，并 Emit `machine/<id>`，然后按游标读日志。
  - CallID 已存在时，挂接到原来那次调用：先 Subscribe，再 ReadBody。
  - 消费方在 End 之前离开（ctx 结束或不再读）时，不论哪种 Op 都执行 CancelCall，放到后台做，限时 5s，Invoke 立刻把 ctx.Err() 交给消费方（旧 main #160）。exec 的部分输出不归 machine 管，由 tools 停进程后自己读。
- **ReceiveFrame（收到电脑发回的帧）**：
  - Local 路由的调用，如果本进程内存里有人在等，直接交给等待者。
  - 其他情况交给批量写者。每批开一个 `Atomic.Do`，依次：
    1. `CheckLease(Caller)`。如果返回 soft 的 ErrLeaseLost，就在同一个 Tx 里执行 AbortCallerLost，不写任何块；提交后执行 SendCancel。
    2. 按需执行 Rebase。
    3. Classify。
    4. `AppendChunks`，同时校验 holder 租约。
    5. 有 End 时执行 Report。
  - 所有写入落盘之后才 Ack。
  - holder 租约失效时，整批回滚、不 Ack，由守护进程向新的持有者重发。

### 端口

端口是 app 层声明“我需要外部提供什么”的接口，由数据适配器和入口去实现：

- `Atomic`：一次原子提交。
- `Tx`：事务内的读写。
- `Reader`：只读。
- `Wakeups`：订阅唤醒信号。
- `Conn`：通往一个守护进程的连接。
- `Sealer`：加解密中继请求头。

```go
// 单次原子提交：失败时整体回滚，Emit 只在提交后投递
type Atomic interface {
	Do(ctx context.Context, fn func(tx Tx) error) error
}

type Tx interface {
	Reader
	CreatePairing(p *domain.Pairing) error
	SavePairing(p *domain.Pairing, version int64) error
	CreateMachine(m *domain.Machine) error // 指纹唯一约束冲突时返回 ErrConflict
	SaveMachine(m *domain.Machine, version int64) error // 不写 HoldingEnded
	EndHolding(id kernel.MachineID, end domain.HoldingEnd) error // 只往前走，不带版本号
	CreateCall(c *domain.Call) error // CallID 唯一，冲突时返回 ErrConflict
	SaveCall(c *domain.Call, version int64) error
	// 同时校验 expectedSeq 和 holder Lease；chunks 已换算为日志 seq；围栏失败时 Tx 失效
	AppendChunks(id domain.CallID, expectedSeq kernel.Seq, lease kernel.LeaseRef, chunks []domain.BodyChunk) error
	AcquireLease(key string) (kernel.LeaseRef, error) // Acquire 带 Steal()；调用前连接已 Hold 这个键，不续租（D-r2-1）
	CheckLease(ref kernel.LeaseRef) error // 返回 soft 的 ErrLeaseLost，Tx 仍可用
	ReleaseLease(ref kernel.LeaseRef) error // gen 已变或已放开时返回 soft 的 ErrLeaseLost
	FenceLease(key string) error
	Emit(topic string)
}

// 只读已提交的数据，可以在 Tx 内外调用
type Reader interface {
	GetPairing(ctx context.Context, id domain.PairingID) (*domain.Pairing, int64, error)
	GetPairingByCode(ctx context.Context, c domain.PairingCode) (*domain.Pairing, int64, error)
	GetMachine(ctx context.Context, id kernel.MachineID) (*domain.Machine, int64, error)
	GetMachineByFingerprint(ctx context.Context, fp domain.Fingerprint) (*domain.Machine, error)
	GetLocalMachine(ctx context.Context, o kernel.OwnerID, i domain.InstallID) (*domain.Machine, error)
	ListMachines(ctx context.Context, o kernel.OwnerID) ([]*domain.Machine, error)
	Holding(ctx context.Context, id kernel.MachineID) (domain.Holding, error) // Live = 钥匙在、持有进程的存活行没过期；没拿过是零值
	GetCall(ctx context.Context, id domain.CallID) (*domain.Call, int64, error)
	ListCalls(ctx context.Context, f CallFilter) ([]*domain.Call, error)
	// 按日志 seq 升序返回，游标从 0 起，凭游标续读时不丢不重
	ReadBody(ctx context.Context, id domain.CallID, after kernel.Seq, limit int) ([]domain.BodyChunk, error)
	ListDue(ctx context.Context, now time.Time) (DueSet, error)
}

// 只是唤醒信号，不携带事实；信号可能合并，也可能多余；调用方必须先订阅、再读状态
type Wakeups interface {
	Subscribe(ctx context.Context, topic string) (<-chan struct{}, func())
}

// 指向单个守护进程连接；帧按发送顺序到达，seq 都是守护进程 seq（每个 Call 从 1 起）
// 守护进程在本地强制执行 timeout，按 CallID 去重，保留未 Ack 的块并在回连后重发
type Conn interface {
	SendCall(ctx context.Context, id domain.CallID, op domain.Op, headers http.Header, epoch domain.Epoch, timeout time.Duration) error
	SendCancel(ctx context.Context, id domain.CallID) error
	Ack(ctx context.Context, id domain.CallID, seq kernel.Seq, drop bool) error
	Close(r CloseReason) error // 之后的调用返回 ErrConnClosed
}

// AEAD 加密，以 CallID 作附加数据；密钥是 machine-relay 子密钥；无法解密时返回错误，不做降级
type Sealer interface {
	Seal(id domain.CallID, h http.Header) (domain.SealedHeaders, error)
	Open(id domain.CallID, s domain.SealedHeaders) (http.Header, error)
}
```

`kernel.Clock` 只用于应用层的到期计算：配对 TTL、Grace、Deadline 和剩余 timeout。租约什么时候到期，一律按 DB 时钟算。

### 入口

入口是外面的请求进到 machine 的地方。

- **machine/httpapi**（HTTP 接口）：分守护进程侧和用户侧。
  - 守护进程侧：不需要认证，按进程限流。提供 `POST/GET/DELETE /machine/pairings` 和 `POST /machine/pairings/<id>/confirm`。
  - 用户侧：提供按短码（by-code）查询、approve（批准）、reject（拒绝）、列表、改名、吊销和状态查询。Principal 由 host 中间件提供。Lookup 和 Approve 按 Principal 限制尝试次数。
- **machine/ws**：守护进程连上来的 WS 端点。
  - 为每条连接在内存里签发 Nonce。
  - 用 proto 解码帧，依次调用 Connect、ReceiveFrame 和 Disconnect。
  - 实现 Conn 端口。
- **machine/worker**（后台任务）：
  - 注册 work kind `machine.sweep`。
  - 收到 SIGTERM 时调用 Drain。
- **machine/execenv**：execenv（执行环境）里“用户电脑”这一种提供方。它逐字实现 `execenv.Provisioner`（`var _ execenv.Provisioner = (*Provider)(nil)`），并通过 execenvtest。
  - `Ensure`：先用 `spec.Owner` 调 GetStatus，确认电脑归这个用户；再经 Invoke 发 `Op{world.ensure}`。CallID 由 MachineID 和 WorldKey 派生。返回的 `Ref.Handle` 编码为 `owner/machineID/worldKey/化身`。
  - `Inspect`、`Open`、`Destroy`、`AttachTerminal`：每次都从 Handle 解出 Owner，再和 Machine.Owner 对一遍。
  - `Destroy` 发 `Op{world.destroy}`。`List` 返回 ErrUnsupported。
  - 错误映射：已吊销、owner 不符、化身不符，都映射为 ErrNotFound；离线超过 Grace，映射为 ErrUnavailable。
- **machine/relay**（HTTP 中继）：满足 egress 声明的 HttpRelay 端口。egress 是发出模型 HTTP 请求的那一层。
  - Owner 取自渠道的 Owner。
  - Caller 是 egress 持有的请求租约，machine 不解读它的键名。
  - CallID 随机生成。
  - 首块带上响应状态和响应头。
- **machine/transport/inproc**：desktop 本机的 Conn，直接调用 machine/hostexec。`Runtime.Start` 先调 RegisterLocalMachine，再经 inproc 调 Connect，之后和其他机器走同一条持有路径。

### 数据适配器

- **machine/data/sql**：实现 Atomic、Reader 和 Wakeups。
  - 建在这些 store 能力之上：`store.Tx`、`Logs.Append`（CallBody 的 seq 从 1 起，追加时校验 holder Lease）、`store.Leases`（Acquire 带 Steal()、Check、Get）、`store.Process`（Hold）、`store.Hints` 和 `store.Pick`。
  - SQL 只写一份，引擎差异全部留在 store 层。
  - Call 表有 `caller_key`、`caller_gen` 和 `base_offset` 三列。
  - 迁移脚本按引擎分目录。仓储测试在 PG 和 SQLite 上都跑一遍。
- **machine/data/sealbox**：实现 Sealer。
  - 只用标准库的 AES-GCM，不依赖任何 seam（可替换实现的接缝）。
  - 密钥是 machine-relay 子密钥：host 用 HKDF-SHA256 从根密钥派生出来。

### 包与允许的 import

每个包只能 import 下表右列里的包。

| 包 | 允许 import |
|---|---|
| machine/domain | 标准库（含 crypto/ed25519、crypto/sha256）、kernel |
| machine/app | machine/domain、kernel、标准库；进程内的 Connections 表也放在这里 |
| machine/proto | 标准库；带版本的帧协议，与 cmd/mochy 共用 |
| machine/hostexec | machine/proto、标准库；cmd/mochy 和 inproc 共用 |
| machine/data/sql | machine/app、machine/domain、kernel、store |
| machine/data/sealbox | machine/app、machine/domain、标准库 |
| machine/httpapi | machine/app、machine/domain、kernel |
| machine/ws | machine/app、machine/domain、machine/proto、kernel |
| machine/worker | machine/app、kernel |
| machine/execenv | machine/app、machine/domain、execenv（定义包）、kernel |
| machine/relay | machine/app、machine/domain、kernel；方法集合按 egress 声明的端口形状编写，不 import egress |
| machine/transport/inproc | machine/app、machine/domain、machine/hostexec |

### 层次图

箭头表示“依赖”。

```mermaid
flowchart TB
  subgraph Entries["入口"]
    HTTP["machine/httpapi"]
    WS["machine/ws"]
    WK["machine/worker"]
    EX["machine/execenv<br/>Provisioner 提供方"]
    RL["machine/relay<br/>HttpRelay"]
    IP["machine/transport/inproc"]
  end
  APP["machine/app<br/>用例与端口"]
  DOM["machine/domain<br/>聚合 日志 服务"]
  subgraph Data["数据适配器"]
    SQL["machine/data/sql"]
    SB["machine/data/sealbox"]
  end
  PROTO["machine/proto"]
  HE["machine/hostexec"]
  STORE["store"]
  HTTP --> APP
  WS --> APP
  WS --> PROTO
  WK --> APP
  EX --> APP
  RL --> APP
  IP --> APP
  IP --> HE
  HE --> PROTO
  APP --> DOM
  SQL --> APP
  SQL --> STORE
  SB --> APP
```

### 决策点

每条列出：要回答的问题、考虑过的选项、最后的决定和理由。

**D-machine-1：配对由谁发起，密钥在哪里生成**

- 选项：服务端发码并下发密钥；守护进程生成密钥并发起配对。
- 决定：守护进程发起，批准时才绑定 Owner。
- 理由：私钥只要离开过守护进程，就没法证明它从没泄露过。Owner 只能由已认证的 Principal 给出。

**D-machine-2：Epoch 自己计数，还是复用 store.Lease**

- 选项：自建一个 epoch 列；复用 Lease 的 gen。
- 决定：复用 Lease 的 gen。
- 理由：Lease 是唯一的围栏原语。维护两套计数器，就会有两边对不上的时间窗口。

**D-machine-3：守护进程重连后，旧 Epoch 派发的调用结果还收不收**

- 选项：只接受 DispatchEpoch 上的回报；接受同一台 Machine 上 `epoch >= DispatchEpoch` 的回报。
- 决定：后者，同时校验来源机器。
- 理由：Grace 本来就是为了等电脑重连后交付结果。不校验来源机器的话，任何拿到 CallID 的机器都能往里注入结果。

**D-machine-4 / app-2：本进程就是持有者时，是否也走 Call 状态机；Call 行和 body 是否落库**

- 选项：两条路径各写一套；共用状态机。
- 决定：共用状态机。Call 行总是落库，只有 Local 路由的 httprelay body 留在内存。
- 理由：本进程被抢占后，新持有者需要 Call 行才能接收结果。按 token 频率写的数据只在 body 上，所以省掉的仍是开销最大的那部分事务。
- 被 D-a37-4 修订：不按 Op 判，Local 路由的 body 一律先交给本进程的等待者，等待者跟不上或离开才落盘。

**D-machine-5 / app-8：中继请求头放哪，是否总是加密**

- 选项：单独建表；作为 Call 的字段。
- 决定：作为 Call 的字段，总是经 Sealer 加密，Dispatch 时交出并清空。
- 理由：请求头的生命周期正好是“入队到派发”。Call 行反正总会落库，只走一条加密路径最简单。

**D-machine-6：desktop 本机凭什么免签名**

- 选项：和普通机器一样配对；按 Origin 免签；按传输类型免签。
- 决定：Origin=local，并且只在 inproc 下免签，经 ws 连上来的一律拒绝。
- 理由：只按 Origin 免签的话，loopback 上的本地进程，或者利用 DNS rebinding（让网页访问本机服务的攻击）的网页，都能冒充本机。

**D-machine-7：Hello 验证放在哪一层**

- 选项：app 层调加密库；domain 层用纯函数校验。
- 决定：放在 domain 服务 VerifyHello。
- 理由：验证不读存储，属于领域规则。Transport 由入口给出，不由对端自报。

**D-machine-8：长命令由一个 Call 挂着等，还是拆成原语**

- 选项：Call 挂到命令结束；有界原语加持久句柄。
- 决定：有界原语。
- 理由：连接会断，持有进程也会换。挂着的 Call 除了 Grace 之外，扛不住任何其他事件。

**D-machine-9：持有者离线或被吊销后，调用怎么收场**

- 选项：一律记 Failed；区分 Failed 和 Lost。
- 决定：还没派发的记 Failed，已派发的记 Lost。
- 理由：已派发意味着命令可能已经执行了。调用方要据此决定是重跑，还是记为 interrupted。

**D-machine-10 / app-6：在线怎么定义，从哪里读**

- 选项：Grace 也算在线，或只有 Connected 算在线；读进程本地连接表，或读 DB 行。
- 决定：只有 Connected 算在线；读 DB 行，再经 Effective 判定。
- 理由：每个进程都必须得出一致的 Ready 结论，而连接表只有持有进程自己看得到。
- 被 D-a37-1 修订：DB 里读的是持有钥匙和它的存活行，加 Machine 上记的结束时刻，经 `View` 判定；没有 Holder 行了。

**D-machine-11：被吊销的公钥能不能重新配对**

- 选项：允许；拒绝。
- 决定：拒绝（ErrKeyRevoked）。
- 理由：吊销通常意味着怀疑密钥泄露了。允许重新配对，就等于借一次批准就能恢复访问。

**D-machine-12：“吊销后不能再持有”由哪个聚合守住**

- 选项：跨聚合共同守住；Connect 事务断言 Machine 版本；Holder 增加终态 Revoked。
- 决定：Holder 增加终态 Revoked。
- 理由：一条不变式必须落在一个聚合的 CAS 里，并发的 Revoke 和 Connect 才能最多只有一个成功。
- 被 D-a37-1 修订：Holder 删了，这个 CAS 落在 Machine 上，Connect 按校验握手时的版本保存 Machine。

**D-machine-13：租约过期的 Connected 由谁判成 Grace**

- 选项：各用例自己判；统一由 Effective 判。
- 决定：Effective。
- 理由：规则只写一份，所有进程按同一组 DB 事实得出同样的结论。
- 被 D-a37-1 修订：这个函数现在叫 `View`，输入是钥匙的事实和 Machine，不是 Holder 行。

**D-machine-14 / 18：帧的接收判定放哪，seq 偏移怎么处理**

- 选项：留在 ReceiveFrame 用例里；放宽 store 日志的连续性；Call 记 BaseOffset，换算放在纯函数里。
- 决定：用 Classify 加 BaseOffset，日志一律从 1 起。
- 理由：store 日志的连续性是所有日志共用的不变式，不为一个使用方开例外。

**D-machine-15：来源机器对不上时用哪个错误**

- 选项：复用 ErrNotOwner；新增 ErrWrongMachine。
- 决定：新增 ErrWrongMachine。
- 理由：越权和协议违例必须分得开。

**D-machine-16：追加 body 时，租约的 key 从哪来**

- 选项：取连接所属的机器；取 Call.LeaseKey。
- 决定：Call.LeaseKey。
- 理由：派发时服务端自己记下的事实，比对端自报的可信。

**D-machine-17 / app-23：Caller 怎么实现孤儿中止，哪些 Op 必须带**

孤儿中止：调用方已经不在了，就把它留下的请求停掉。

- 选项：只校验 holder epoch；Call 存一个不可变的 Caller，每批都校验；所有 Op 都必须带 Caller。
- 决定：只有 httprelay 带 Caller，每批 body 在同一个 Tx 里校验。
- 理由：
  - attempt 被接管后，旧请求继续跑会重复计费。
  - execenv 的 seam 规定不带围栏。强制所有 Op 都带 Caller，会违背它逐字规定的签名。

**D-machine-app-1：跨表的原子写怎么暴露给 app**

- 选项：每个仓储一个端口，事务藏在 ctx 里；显式传 Tx 参数。
- 决定：显式传 Tx 参数。
- 理由：把事务藏在 ctx 里，属于依赖副作用的反模式。显式参数让原子边界在函数签名上一眼可见。

**D-machine-app-3：Local 调用中途改走日志后，seq 怎么接上**

- 选项：断线时把已交付的块补写进去；以守护进程的 Ack 作为 base。
- 决定：以 Ack 作为 base。
- 理由：补写要求把整个 body 缓冲在内存里。而守护进程的最后一次 Ack，本身就是“已交付”的事实。

**D-machine-app-4 / 15：各种到期怎么计时**

- 选项：每个对象一个 deadline 项；一个周期性的 Sweep。
- 决定：周期性 Sweep；配对过期在读取时判定。
- 理由：Holder 在 Grace 里会频繁重连，逐项改期太频繁。秒级精度对 Grace 够用。

**D-machine-app-5：Nonce 要不要落库**

- 选项：落库；放在连接的内存里。
- 决定：放在连接的内存里。
- 理由：Nonce 只活一条连接那么久，持久化没有要保护的东西。

**D-machine-app-7：守护进程回报怎样做到不丢不重**

- 选项：服务端收到就确认；落盘后 Ack，按 seq 去重。
- 决定：落盘或交付后才 Ack，按 seq 去重。
- 理由：只有守护进程在收到 Ack 前一直留着数据，断线和抢占时才不会丢。

**D-machine-app-9：调用入口怎么校验 Owner**

- 选项：信任传进来的句柄；入口强制带 Owner。
- 决定：Owner 是 execenv 定义包里的显式参数，由 environment 按分支所属的 Owner 填入。
- 理由：Owner 只从 handle 里取，就等于自己证明自己。这一条需要同步修改 execenv 的定义。

**D-machine-app-10：desktop 本机怎么接入**

- 选项：单独写一套专用路径；inproc Conn 调共享的 hostexec。
- 决定：inproc 加共享的 hostexec。
- 理由：持有、围栏、调用状态机、超时和去重，都只写一份。

**D-machine-app-11：app 层要不要懂帧协议（连接上传输的格式）**

- 选项：app 直接编解码帧；app 只认 Conn 端口。
- 决定：app 与协议无关。
- 理由：帧协议可以独立演进，inproc 也不需要编码。

**D-machine-app-12：排空（停机前让出连接）时，已持有的连接怎么办**

- 选项：等所有调用结束；立即让出。
- 决定：立即进入 Grace，并以 reconnect 码关闭连接。
- 理由：调用是有界原语，而且已经落库。守护进程连到新进程后，结果照样能交付；等着只会拖长发布时间。

**D-machine-app-13：终端怎么经过 machine**

- 选项：单独建一条长连接；复用 process 原语。
- 决定：复用 process 原语。
- 理由：交互流目前没有第二种实现。等延迟成了问题，再作为 seam 拆出来。

**D-machine-app-14：每种数据库引擎一个 data 包，还是只写一份**

- 选项：data/pg 加 data/sqlite；data/sql。
- 决定：data/sql。
- 理由：本上下文用到的引擎差异全部在 store 层。

**D-machine-app-16：怎样防止攻击者凭短码，把别人的电脑绑到自己账户上**

- 选项：只靠用户比对指纹；守护进程在本地确认。
- 决定：守护进程在本地确认，并展示批准账户的登录标识。
- 理由：拿到短码的人也能查到指纹，所以比对指纹只能挡住冒名的守护进程。显示名可以伪造，不单独依赖它。

**D-machine-app-17：短码被暴力猜怎么防**

- 选项：只限制守护进程侧；最低熵加按 Principal 限流。
- 决定：至少 40 bit 熵，加上按 Principal 的进程本地限流。
- 理由：40 bit 熵在 10 分钟 TTL 内穷举不完。就算猜中了，也会被守护进程那边的用户拒绝。

**D-machine-app-18：派发时怎样按 Epoch 加围栏**

- 选项：只对 Call 做 version CAS；在派发事务里 CheckLease。
- 决定：在派发事务里 CheckLease。
- 理由：只做 CAS 的话，已经被抢占的旧进程仍然能把 Call 记成 Dispatched。

**D-machine-app-19：已超时的调用，怎样在用户电脑上停下来**

- 选项：Sweep 补发取消帧；SendCall 带相对 timeout。
- 决定：守护进程在本地强制执行。
- 理由：补发取消帧在离线或抢占时会丢。传相对时长可以避开两端时钟不一致的问题。

**D-machine-app-20：重试同一次操作，怎样避免重复执行**

- 选项：machine 内部生成 CallID；调用方提供 CallID。
- 决定：调用方提供 CallID，服务端和守护进程两边都去重。
- 理由：防住这种情况：守护进程已经执行了，服务端还没落库，这时重试会留下孤儿进程。

**D-machine-app-21：Destroy 对 machine 意味着什么**

- 选项：解除挂载；不做任何操作；删除世界目录。
- 决定：发 world.destroy，删除世界目录并终止里面的进程，不碰挂载。
- 理由：本节按较晚的入口描述合并，取代原决策里的“不做任何操作”。挂载归 environment 管。

**D-machine-app-22：List 返回什么**

- 选项：在服务端登记世界行；返回 ErrUnsupported。
- 决定：返回 ErrUnsupported。
- 理由：服务端没有需要按 label 回收的资源，为它建表属于 YAGNI（用不上的东西先别做）。

**D-machine-app-24：CheckLease(Caller) 失败后，在哪个事务里转为 CallerLost**

- 选项：同一个 Tx；回滚后另开一个 Tx。
- 决定：同一个 Tx。
- 理由：本节按较晚的修订合并。D-int-74 已经把 ErrLeaseLost 定为 soft 错误，Tx 仍可用，所以在同一个 Tx 里转移，并且不写任何块。

**D-machine-app-25：Local 内存路径上的 httprelay，要不要逐批校验 Caller**

- 选项：每批开 Tx 校验；不校验。
- 决定：不校验。
- 理由：调用方在同一个进程里，它的租约丢了会取消 ctx。改走日志之后（被抢占或跨进程），每批都会校验 Caller，接管的情况照样覆盖到。
