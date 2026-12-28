## 上下文 work

> M59 第 4 步（arch-round2 3.3，11-07 定，代码由 r4-stop 落地，D-r4-24）对本节的改写，正文已按它改过，要点是：work 不存业务取消，只存调度状态（待领、在跑、停靠、完成），一次运行的业务状态在执行行上（D-r4-1、D-r4-2）。work 只提供两件事：叫醒持有者（`WakeTx`），和没启动过的条目直接作废（`VoidTx`）。删 `cancel_requested`、`cancel_reason` 两列、`Item.CancelRequested`、`Classify` 的第 3、4 条、`drain.go` 的取消扫描、`ErrCancelRequested`、`CancelRequestedTx`、`CancelCommittedTx`、`Claim.CancelRequested` 和取消 Hint。`CancelTx` 改名 `VoidTx`：只对没启动过的 Scheduled 项（`No()==0`）就地结束，在钥匙下跑 Terminal 钩子（今天的直接路径原样留），先 Acquire 钥匙再锁工作项，和认领同序（D-r4-7）；其余状态返回“不能作废”，调用方改为 `WakeTx`。持有者读到执行行的 stopping 就以 stopped 结束，不返回停靠；在跑的由 execution 的 `StopWatch` 取消 ctx（D-r4-16）。停靠只认 Parked 加 WaitGen，Wait 可以带 Next（前台截止，D-r4-4、D-r4-19）。迁移：work `0005` 删两列，删前把这些项 `WakeTx` 一次（D-r4-23）。

> 事务内用例（11-08，D-itx-1）对本节的改写，正文里旧写法以这里为准：其他上下文只经 `work/app.Queue` 调 work，`EnqueueTx`、`WakeTx`、`RescheduleTx`、`VoidTx`、`EndTx` 都在调用方的事务里跑，不再直接调 work/data。零时间按“现在”、引用校验这两条规则在 `Queue` 里，只写一次；`Items` 端口的命令方法收调用方的 tx 和算好的时间，由 work/data 实现。加载、改、写回、键冲突时重插、`VoidTx` 先拿钥匙再锁行（D-r4-7）这些存储编排仍在 work/data。KeepKey 下“同键另一份载荷是冲突、已结束的原样返回”是 `domain.Item.Keeps`。不在事务里的 `Enqueue`、`Wake`、`Reschedule`、`Void`、`InspectItem` 没有生产调用方，删掉。

> 实现状态（11-06）：M59 第 2 步已在 `64eb25d` 落地。第 3 步（arch-round2 3.2）对 work 的改动写在“工作项登记”和第 4 节：各上下文的 worker 包导出完整的 kind 登记，host 只收集；其他上下文直接调 work/app，不经 host 适配（D-r3-1、D-r3-10）。实现状态（11-07）：kind 登记仍在 host/wire/kinds.go，属于 A 组，在 R3b 搬进各 worker 包，见 D-r3-16。

**工作项登记（D-r3-10）**：一个 kind 的规格和处理函数一起变化，所以由 kind 的主人在自己的 worker 包里导出一份完整的登记：kind 名、`FenceKey` 函数、`KindSpec`（并发、超时、保留期、退避、最大次数、哪些错误不重试）、处理函数，以及这个 kind 要的 AttemptEndHook。host 只把各上下文导出的登记收集起来交给 work；原来 host/wire/kinds.go 里的按种类策略表删掉，里面的数字原样搬到各自的 worker。同一个 kind 挂几个钩子时（今天是 execution 先收尾、usage 再标中断），按 host 收集的列表顺序调，这是唯一一处由 host 定的顺序。

work 管的是“存在数据库里的待办任务”，属于持久化基础设施。这些待办任务叫工作项。任意多个进程都可以来执行它们。某个进程崩溃时，任务停在原处，由别的进程接过去继续。

work 具体负责这些事：

- 认领：进程领走一个到期的工作项。认领时用的是 kind（任务种类）声明的围栏键。
- 接管：持有者进程死了（存活行过期或作废），把它手上的运行中条目接过来。work 没有续租：钥匙不带到期，进程活着由 store 的存活行管（M59 第 2 步，D-r2-1）。
- 叫醒持有者和作废没启动过的条目（M59 第 4 步之后，取代原来的取消通知，D-r4-2）。
- 超时、退避重试、改期。
- 保留期清理：结束的工作项过了保留期就删掉。
- 排空：进程停机前让出手上的工作。
- work 自己结束一次执行时（接管旧执行、超时或排空时主动结束、进入 Dead），调用结束钩子告诉 kind 的主人。

work 没有尾随（tail）。原来按水位读事实、做反应的尾随整套都删掉了（M59，D-r1-1）。

work 只依赖 store。以下这些不归 work 管：交付模式、谱系、业务取消和结束子树（D-r4-2、D-r4-3）、业务终态映射、租约键的业务含义、清理哪些业务数据。

为什么这样划边界：调度机制和业务无关，它只会因为可靠性而改动。围栏键由 kind 的拥有方声明。所以同一把 `store.Lease` 有两个用处：既是 work 的认领凭证，又是业务流写数据时的写者围栏。不需要两套令牌。

> 几个基础词：
> - 钥匙（lease）：数据库里一行“这件事归谁、第几代”，没有到期时间。持有者是进程身份；进程活着由 store 的存活行管，一个进程一行，每 TTL/3 续一次。
> - gen：钥匙的代号，同一个键上只增不减。后拿到钥匙的，代号更大。
> - 围栏（fence）：写数据时带上“我持有的是第几代钥匙”，数据库发现代号过时就拒绝写入。围栏键就是这把钥匙的键。
> - attempt（尝试）：工作项的一次执行。

> 命名统一：DATA 里 domain 那半写 `AttemptNo`，端口那半写 `AttemptSeq`/`seq`，两者是同一个概念。本文统一叫 `AttemptNo`（domain 类型）。数据库列名仍叫 `seq`。

### 1. Domain（业务规则层）

#### 1.1 聚合 Item（工作项）

Item 是一个持久的工作单元，到了时间就可以被认领。它是本上下文唯一会被写的聚合。

不变式（任何时候都必须成立的规则）：

1. **FenceKey 创建后固定。** `NewItem` 调 `FenceKeyFor(spec, id, payload)` 算出 FenceKey，之后不再变。默认值是 `"work:"+ItemID`。`run.attempt` 用的是 `kernel.WriterKey(branch)`，也就是分支的写者键。
2. **ItemID 不带业务身份。** ItemID 一律随机生成。业务身份只放在 DedupeKey（去重键）里（D-int-28）。
3. **AttemptNo 和 gen 互不相干。** AttemptNo 只数“这是第几次执行”，同时充当 AttemptLog 的 seq。每次 Claim 或 TakeOver 加一，和租约的 gen 无关。当前这次执行的围栏是 `Attempt.Lease`，即认领时从 store 拿到的 `kernel.LeaseRef{FenceKey, gen}`。
4. **同一时刻只有一次执行。** 同一个 Item 任一时刻最多一个活跃 attempt。多个 Item 可以共用一个 FenceKey，比如同一分支先后的几个 run，但同一时刻只能有一个在跑。这一点靠 store.Lease 对一个键只允许一个持有者来保证。domain 只校验 key 和 gen。
5. **围栏校验。**
   - End 只接受和 `Attempt.Lease` 完全相同的 LeaseRef，key 和 gen 都要一样。
   - Claim 和 TakeOver 要求 `lease.Key==FenceKey`，并且 `lease.Gen` 大于上一次 attempt 的 gen。
   - gen 按键单调递增，同一分支的多个 run 共用这个序号。所以上一个 run 的“僵尸”（已经失去租约、却还以为自己在执行的旧进程）写入会被拒绝。
6. **进了终态就出不来。** Succeeded、Dead、Cancelled 三种终态进入后不再离开，之后只能 Purge（清除）。对终态项调 Wake、Reschedule、Claim 或 End，都返回 `ErrTerminal`。
7. **work 不存业务取消。** 条目上没有取消标记，停止请求写在 execution 的执行行上（stopping，D-r4-2）。只有 `AttemptNo==0`（从没启动过）的 Scheduled 条目，能由 Void 直接进入 Cancelled；其余条目 Void 返回 `ErrNotVoidable`、状态不变，调用方改为 Wake 叫醒持有者。启动过的条目只能由某次 attempt 在自己的 fence 下以 Cancelled 或 Succeeded 结束；预算耗尽时进入 Dead。
8. **停靠只认 Parked 加 WaitGen。** attempt 以 Parked（停靠，等外部唤醒）结束时，只有 WaitGen 没变、也没有 Next 才真的停靠，否则回到 Scheduled（见第 10 条）；停靠可以带 Next，到点重跑（前台截止，D-r4-4、D-r4-19）。持有者读到执行行是 stopping，就以 stopped 结束，不返回停靠（D-r4-16）。
9. **重试预算。** ConsecutiveFailures（连续失败数）只在 Failed、TimedOut、Abandoned 时累加；Succeeded、Yielded、Parked、Cancelled 把它清零；还在跑的 attempt 也可以经 `ProgressTx` 把它清零。达到 `KindSpec.MaxAttempts` 时进入 Dead。
10. **防止唤醒丢失。** WaitGen（唤醒代数）只增不减，只有 Wake 和 Reschedule 会让它加一，其中 Reschedule 只在 Running 时加一。attempt 结束时，如果 WaitGen 已经不等于认领时记下的值，说明执行期间有人调过 Wake 或 Reschedule。这时下一个状态不能是 Parked，也不能是没有后续的 Succeeded，必须回到 Scheduled@RerunAt（D-int-69）。
11. **Wake 和 Reschedule 的区别。**
    - Wake 只会把 Due（到期时间）和 RerunAt（重跑时间）往前提（取 min）。
    - Reschedule 精确设定时间：对 Scheduled/Parked 设 Due；对 Running 设 RerunAt，后写的覆盖先写的。
    - attempt 结束时，取 Next 和 RerunAt（WaitGen 已变时）中较早的那个。
12. **去重范围。** `(Kind, DedupeKey)` 只在活跃条目（非终态）里唯一。这条由数据层的部分唯一索引强制，domain 只定义这个键。

状态机：

```mermaid
stateDiagram-v2
    [*] --> Scheduled: "NewItem (No=0)"
    Scheduled --> Running: "Claim(lease) No+1"
    Scheduled --> Cancelled: "Void 且 No=0"
    Scheduled --> Scheduled: "Wake min / Reschedule 精确"
    Parked --> Scheduled: "Wake / Reschedule"
    Running --> Running: "TakeOver(gen 更大) No+1<br/>Wake / Reschedule WaitGen+1"
    Running --> Scheduled: "Failed或TimedOut 预算未尽 @Backoff<br/>Yielded<br/>Succeeded 带 Next 或 WaitGen 已变<br/>Parked 时带 Next 或 WaitGen 已变"
    Running --> Parked: "End(Parked) WaitGen 未变 无 Next"
    Running --> Succeeded: "End(Succeeded) 无后续"
    Running --> Dead: "预算耗尽 / 不可重试"
    Running --> Cancelled: "End(Cancelled)"
    Succeeded --> [*]: "Purge"
    Dead --> [*]: "Purge"
    Cancelled --> [*]: "Purge"
```

命令：都是纯函数，不自己读时钟，时间由参数传进来。

| 命令 | 一句话 | 事件 |
|---|---|---|
| `NewItem(id, kind, key, payload, due, spec)` | 新建条目 | ItemEnqueued |
| `Claim(lease, holder, now, spec)` | 认领一个排着的条目 | AttemptStarted |
| `TakeOver(lease, holder, now, spec)` | 接管持有者已死的运行中条目 | AttemptEnded{Abandoned，携带旧 Lease}，然后是 AttemptStarted 或 ItemTerminated |
| `End(lease, out, now, spec)` | 结束当前 attempt | AttemptEnded，可能还有 ItemTerminated |
| `Wake(at)` | 唤醒，只把时间往前提 | ItemWoken |
| `Reschedule(at)` | 改期，精确设时间 | ItemRescheduled |
| `Void(now)` | 没启动过的条目就地作废 | ItemTerminated |
| `Purgeable(now, spec)` | 判断能不能清除 | 无 |

各命令的前置条件和效果：

- **NewItem**：id 非空、payload 非空。固定 FenceKey，生成一个 `AttemptNo=0` 的 Scheduled 条目。
- **Claim**：要求状态是 Scheduled、`Due<=now`、`lease.Key==FenceKey`、gen 大于上一次的 gen。No 加一，记下 `Attempt{No, Lease, Holder, StartedAt, WaitGenAtClaim, Deadline=now+Timeout}`，转入 Running。
- **TakeOver**：要求状态是 Running、key 相等、`lease.Gen > Attempt.Lease.Gen`。调用方的 Acquire 已经成功，也就是钥匙没有活着的持有者。先给旧的 No 记一条 Abandoned（被放弃），再按 Classify 的结果开始 No+1，或者进入 Dead。
- **End**：要求状态是 Running、`lease==Attempt.Lease`。先 ValidateOutcome，再 Classify。
- **Wake**：三种状态下 WaitGen 都加一。
  - Scheduled：`Due=min`。
  - Parked：转入 Scheduled@at。
  - Running：`RerunAt=min`。
  - 终态返回 ErrTerminal。
- **Reschedule**：
  - Scheduled：`Due=at`。
  - Parked：转入 Scheduled@at。
  - Running：`RerunAt=at`，WaitGen 加一。
  - 终态返回 ErrTerminal。
- **Void**：
  - No=0 且是 Scheduled：直接进入 Cancelled，产出 ItemTerminated。
  - 其余没进终态的条目（启动过的 Scheduled、Parked、Running）：返回 `ErrNotVoidable`，状态不变，调用方改为 `WakeTx`。
  - 终态返回 `ErrTerminal`。
- **Purgeable**：已经是终态，并且 `now >= EndedAt+Retention`（过了保留期）。

#### 1.2 日志 AttemptLog（执行记录）

AttemptLog 给每次 attempt 留一条结束记录。

- 按 ItemID 分开存，`seq==AttemptNo`。每个 AttemptNo 正好一条结束记录：要么来自 End，要么来自 TakeOver 替旧 attempt 记的 Abandoned。
- 每条记录还存下当时所持租约的 gen。gen 加上 `Item.FenceKey`，就能还原那次 attempt 的 LeaseRef，用于诊断和关联 usage（用量记录）。
- 只能在 `expectedSeq==AttemptNo-1` 的位置追加，并且必须和 Item 的状态变化在同一个事务里。这条记录流本身不带 FenceKey，靠 Item 的 version CAS（按版本号比较后写入）保护。
- 随 Item 一起清除。
- 命令：`AppendEnded(itemID, rec)` 校验 No 是连续的；`Fold(itemID) []AttemptRecord` 只给诊断读。

#### 1.3（已删除）

原来的 TailCursor（尾随游标）随尾随一起删掉（D-r1-1）。节号保留，方便对照。

#### 1.4 视图 ClaimableView（可认领视图）

ClaimableView 只用来挑候选，是 Item 表里内嵌的一份投影（专门给读用的数据）。真正认领时，仍要过 Item 的 version CAS 和 `Leases.Acquire`。

- Scheduled 条目按 `(Kind, Due)` 建索引。
- Running 条目带一列 `holder`，在 `(state, holder)` 上建索引。holder 只在认领事务里写，和 Acquire 钥匙同一个事务，所以它就是这次 attempt 拿钥匙的进程身份（D-r2-7）。
- 接管候选是一条有索引的查询：Running、而且 holder 不在 `Process.Live` 返回的活着的持有者里。Live 只读存活表，一个进程一行，很小。
- 另一类候选是 holder 等于本进程、却不在本进程正在跑或正在认领的条目（孤儿任务）：结束事务的重做用尽后，钥匙由 store 在下一次续期时对账放掉并发送 Resync；收到 Resync 时按当前有空槽的待恢复 kind 一次读出该身份持有的全部 Running 条目（按 `(started_at, id)` 排序、不设 256 上限），在内存用本机 `slots ∪ claiming` 过滤后接管。满槽或遇共享 FenceKey 暂被占用的 kind 保留待恢复标记，待槽位释放或收到下一次唤醒（含共享钥匙释放的 `work.ready`）后再扫。
- 整个过程不扫 lease 表，也不按前缀扫。所以无关的钥匙挤不掉候选，比如没有对应工作项的陈旧 exec 钥匙。
- 列出来之后，如果候选已被别人接管，或持有者又活过来了，Acquire 返回 `ErrLeaseHeld`，直接跳过这个候选。
- 没有到期时间的镜像列。原来的 `lease_due` 列及其索引、心跳里的第二次写、认领时的二次确认都删掉。

#### 1.5 值对象

| 名称 | 定义 |
|---|---|
| `ItemID` | 随机生成的身份，不从业务身份推出来 |
| `ItemRef` | 指向一个条目：`{ID}` 或 `{Kind, DedupeKey}`，必须且只能填一种 |
| `KindName` | kind 的注册名，进程内唯一 |
| `DedupeKey` | 生产方给的幂等键，承载业务身份；为空表示不去重 |
| `FenceKey` | 非空，创建后不变 |
| `AttemptNo` | 从 1 递增，0 表示从没启动 |
| `HolderID` | 进程身份，即 `store.Process().Holder()`；每次启动和每次自停后换新。cancel Hint 按它寻址 |
| `WaitGen` | 唤醒代数 |
| `KindSpec{MaxAttempts, Backoff, Timeout, Retention, FenceKey func(ItemID, []byte) string}` | kind 的策略参数 |
| `BackoffPolicy{Base, Cap}` | 指数退避的基数和上限 |
| `Outcome{Kind, Retryable, Class, Next *time.Time}` | 一次执行的结果 |
| `Attempt{No, Lease, Holder, StartedAt, WaitGenAtClaim, Deadline}` | 当前持有的快照 |
| `AttemptRecord{No, LeaseGen, Holder, StartedAt, EndedAt, Outcome}` | AttemptLog 的一条记录 |
| `ItemState` | Scheduled、Running、Parked、Succeeded、Dead、Cancelled |

补充：

- `ItemRef` 用 `{Kind, DedupeKey}` 时，解析为这个键下的活跃项；没有就返回 ErrNotFound。
- `KindSpec` 里的 FenceKey 为 nil 时用默认值。不再有 FencePrefix。
- `Outcome` 的 Kind 取 Succeeded/Failed/Yielded/Parked/Cancelled/Abandoned/TimedOut。Next 只能和 Succeeded、Parked 一起用：带截止的停靠到点重跑（D-r4-19）。

#### 1.6 事件

| 事件 | 载荷 | 去向 |
|---|---|---|
| ItemEnqueued | ItemID, Kind, DedupeKey, FenceKey, Due | 内部 |
| AttemptStarted | ItemID, AttemptNo, Lease, Holder, Deadline | 内部，app 据此填 AttemptInput |
| AttemptEnded | ItemID, Kind, AttemptNo, Lease, Outcome, EndedAt, NextState | 内部，work 自己结束 attempt 时在同一事务内驱动 AttemptEnd 钩子；不再写成事实 |
| ItemWoken / ItemRescheduled | ItemID, 生效后的 Due 或 RerunAt, WaitGen | 内部 |
| ItemTerminated | ItemID, Kind, FenceKey, 终态 | 内部，开始保留期计时、调 Terminal 钩子 |

补充：

- AttemptEnded 里的 Lease，是被结束那次 attempt 所持的旧 LeaseRef。usage 用 `(Lease.Key, Lease.Gen)` 作 attempt id（D-int-14、D-work-32）。
- work 没有取消事件，也不发取消 Hint：叫醒持有者只靠 Wake 的 ready Hint。Hint 是事务提交后发出的“快去看看”的提醒，可能丢。

#### 1.7 领域服务

- `FenceKeyFor(spec, id, payload) (string, error)`：算 FenceKey。spec.FenceKey 为 nil 时返回 `"work:"+id`。结果为空时，返回 `ErrInvalidFenceKey`（D-work-35，`tail:` 前缀的限制随尾随删掉）。
- `Classify(out, it, now) (state, due)`：决定一次 attempt 结束后条目去哪。按下面的顺序判定，先命中的算数：
  1. Cancelled → 进入 Cancelled。
  2. 失败：Failed 不可重试直接进入 Dead；Abandoned、TimedOut 和可重试的 Failed 花一次重试，预算（`KindSpec.MaxAttempts`）没用完进入 Scheduled@now+Backoff，用完了进入 Dead。
  3. 其余情况：取 Next 和 RerunAt（WaitGen 已变时）中较早的时间，有的话进入 Scheduled@该时间。两个都没有时，Succeeded 保持 Succeeded，Parked 保持 Parked，Yielded 进入 Scheduled@now。
- `ValidateOutcome(out)`：Next 只能和 Succeeded、Parked 一起用；Abandoned 只能由 TakeOver 产生。
- `Backoff(p, failures, id)`：算 `min(Cap, Base*2^(failures-1))`，再加一点抖动。抖动由 ItemID 的哈希决定，是确定的。
- `OverDeadline(a, now)`：判断持有者该不该在本地以 TimedOut 结束当前 attempt。
- `ValidateSpec(spec)`：数值参数都大于 0，并且 `Base<=Cap`。

#### 1.8 错误

| 错误 | 含义 |
|---|---|
| `ErrUnknownKind` | 入队或认领时 kind 没注册 |
| `ErrInvalidSpec` / `ErrInvalidFenceKey` / `ErrInvalidOutcome` | 参数非法 |
| `ErrNotDue` | Claim 时 Due 晚于 now，还没到期 |
| `ErrNotClaimable` | Claim 时状态不是 Scheduled，或 TakeOver 时状态不是 Running |
| `ErrFenceMismatch` | lease.Key 不等于 FenceKey |
| `ErrStaleAttempt` | 来自僵尸持有者，或重复接管 |
| `ErrTerminal` | 对终态条目操作。拥有方想再用，就按同一 DedupeKey 重新 Enqueue（重新武装） |
| `ErrNotFound` | ItemRef 解析不到条目（定义在 app） |

### 2. 用例

类别说明：command 是外部调用的命令；job 是后台循环任务；reaction 是收到通知后的反应；query 是只读查询。

| 名称 | 类别 | 输入 | 输出 | 端口 |
|---|---|---|---|---|
| RegisterKind | command | `KindReg{Name, Spec, Handler, MaxConcurrent}` | error（ErrInvalidSpec 或重名） | Handler |
| Queue.EnqueueTx | command（调用方的事务里） | `tx, EnqueueReq{Kind, Key, Payload, Due}`，零 Due 是现在 | `(ItemID, created bool, error)` | Items, kernel.Clock |
| Queue.WakeTx | command（调用方的事务里） | `tx, ItemRef, at`，零 at 是现在 | error（ErrInvalidRef、ErrTerminal、ErrNotFound） | Items, kernel.Clock |
| Queue.RescheduleTx | command（调用方的事务里） | `tx, ItemRef, at`，零 at 是现在 | error（ErrInvalidRef、ErrTerminal、ErrNotFound） | Items, kernel.Clock |
| Queue.VoidTx | command（调用方的事务里） | `tx, ItemRef` | error（ErrInvalidRef、ErrNotVoidable、ErrTerminal、ErrNotFound） | Items, kernel.Clock |
| Queue.EndTx | command（调用方的事务里） | `tx, lease, Outcome` | error；lease 下没有在跑的条目时什么都不做 | Items, kernel.Clock |
| Queue.ProgressTx | command（调用方的事务里） | `tx, lease` | error；把 lease 正在跑的条目的连续失败数清零，已是零或 lease 下没有在跑的条目时什么都不写。长期运行的持有者有了进展时调，接管之间的成功才不会被累计到 Dead | Items |
| Drain | command | `grace`，来自 SIGTERM 入口 | grace 内没能自己让出的 attempt 数 | Items |
| ClaimLoop | job | 本地 kinds、每个 kind 的空闲槽位 | 无 | Items, Process, Hints, kernel.Clock |
| ClaimLocal.In | command（准入方、loop 的后台写在自己的事务里调，D-r4b-1、D-ci-2） | Tx、`LocalClaim{Kind, ItemID, FenceKey}` | `ErrNoLocalSlot`（没认领，什么也没写）或 Acquire 的错误 | Items, Process, kernel.Clock |
| RunAttempt | job | AttemptInput、held ctx | 无 | Handler, Items, kernel.Clock |
| Purge | job | 内置 kind `work.purge` 的 attempt | `Succeeded{Next: now+间隔}` | Items, kernel.Clock |

补充：

- RegisterKind 在启动时由 host 调用。
- Enqueue 命中同键的活跃项时，created=false，并返回已有的 ID。
- VoidTx 在终态上返回 ErrTerminal，对启动过的条目返回 ErrNotVoidable；用 `{Kind,Key}` 找不到活跃项时返回 ErrNotFound。

要点：

- **RegisterKind**：先 ValidateSpec，再写进进程内的 Registry，不持久化。Terminal 钩子不放在 KindReg 上，因为它要带 store.Tx。它由 host 注册到 data 层的 `Options.Terminal`（D-work-24）。
- **Enqueue**：app 随机生成 ItemID、算出 fenceKey，然后在一个事务里做：
  - 没有同键活跃项：插入新条目。
  - 有活跃项：对它执行 `Wake(req.Due)`，保留原来的 Payload 和 FenceKey（D-work-25）。
  - 同一事务里发 ready Hint，载荷是生效的 Due。Due 在以后也发，派活循环据此把计时器拨到这个时刻（D-r1-6）。
- **哪些提交发 ready Hint**：凡是让一个条目进入 Scheduled 的提交都发，载荷都是它的 Due。包括入队、Wake、Reschedule、attempt 结束后重排（Yielded、`Succeeded{Next}`、WaitGen 变了之后的重跑）和失败后的退避重试。原来只有“已经到期”的才发，以后才到期的要等兜底轮询（`work.ready` 台账条目）。
- **Wake、Reschedule、Void**：遇到 version 冲突时，在事务里重读、重做纯 domain 命令，次数有上限（D-work-26）。原因是唤醒方处在别人的事务里，不能因为一次瞬时冲突就失败。
- **停止怎么送到**：work 不送取消，也没有 `work.cancel` Hint（D-r4-2）。停止请求写在执行行的 stopping 上：没启动过的条目用 `VoidTx` 就地作废；启动过的用 `WakeTx` 叫醒，叫醒只发 ready Hint。正在跑的 attempt 由 execution 的 `StopWatch` 用停止的原因取消它自己的 ctx，不经 work（D-r4-16）；还没开始跑的，下一个持有者读到 stopping 就以 stopped 结束。Hint 丢了，持有者收到 Resync，做一轮认领（含 Orphans），execution 的 StopWatch 一条查询重读它监视的执行行（D-r2-8）。
- **ClaimLoop（认领循环）**：
  - 进入 Drain 后停止认领。
  - 否则调 `Items.Candidates` 拿这一轮的候选（接管候选、到期条目、下一个以后的 Due，一次读，D-h2-1），随机打散后逐个认领：先在 Process 的锁下检查并记入认领标记（ItemID 已在 `claiming` 或 `slots` 里就跳过，见 ClaimLocal），再 `Process.Hold(FenceKey)`，再 Acquire；认领失败就调 done。遇到 ErrNotClaimable、ErrStaleAttempt、ErrLeaseHeld 就跳过。登记在认领事务之前，所以续期对账不会放掉刚认领的钥匙，扫描也不会抢本进程刚认领的项。
  - 等待时用这一轮读到的 NextDue 拨 `Clock.NewTimer(min(NextDue-Now, 1 分钟))`，或等 Hint，醒来后用 `Now()` 重新判断（D-work-33、D-monitor-1）。等待本身不再读库：NextDue 原来在等待前单独读一次，现在随这一轮的候选一起读（D-h2-1）。只看有空槽的 kind：没有空槽的 kind 等槽位空出来，不等时间。ready Hint 带的 Due 比当前计时器早，就把计时器改到这个 Due；已经到期就立即认领。没有兜底轮询（D-r2-8）。唯一没有 Hint 会送来的醒来，是一轮读（Candidates、Orphans）或 Acquire 失败：认领循环为它排一个 Clock 计时器，在失败后 `kernel.ReadRetryDelay` 触发，连续失败时退避，第一轮成功就不再重试。这是 02-seam-01-store.md 说的第五种情形。
  - 持有者死了不靠 work 的计时器发现：store 的计时器对准最早的存活行到期，看到过期就在本进程发 Resync，认领循环收到 Resync 立即做一轮认领。所以派活的等待点等于“下一个待领时间”和“最早到期的存活行”两者里较早的那个，接管不用等兜底轮询（14 号审计：原来晚 30～35 秒）。
  - handler 真正返回后才归还槽位。
- **ClaimLocal.In（本地认领，D-r4b-1，D-ci-2）**：准入方在准入事务里调它，让新运行的第一个 attempt 跑在接请求的进程里（恢复成旧行为）；认领随事务提交，别的实例的 ClaimLoop 不会先拿到。loop 转后台的 `tools.await_local` 也走它（D-mp34b-1）。
  - 和 ClaimLoop 共用同一份槽位计数：计数从 ClaimLoop 的局部变量挪到 Process，两边扣同一个数，handler 返回后归还。
  - 进入 Drain、没有在跑的 ClaimLoop、该 kind 没有空槽：返回 `ErrNoLocalSlot`，什么也没写，由调用方决定让事务失败还是把条目留给 ClaimLoop。
  - 进程内认领标记：提交后到 RunAttempt 登记进 slots 之前，条目已是本身份持有的 Running，本地 ClaimLoop 的孤儿一轮会把它当成没人在跑的条目。所以 ClaimLocal 在 Hold 之前，在 Process 的同一把锁下（和槽位、draining 一起）把 ItemID 记进 `claiming` 集合；ClaimLoop 每个候选也在这把锁下检查并记入，ItemID 已在 `claiming` 或 `slots` 里就跳过，不 Hold、不 Acquire。先记上的一方去认领，Acquire 返回后（成功则登记进 slots）移出 `claiming`。Store 的 Hold 允许同一把钥匙多次登记，不能替代这个标记。
  - 否则和 ClaimLoop 一样先 `Process.Hold(FenceKey)`，再在调用方的事务里 `Items.AcquireTx`；失败就调 done、归还槽位，把错误交回。
  - 事务提交后，在进程的运行 ctx（不是请求的 ctx）上起 RunAttempt，登记进 ClaimLoop 等待的同一组 attempt，Drain 照样等它；事务没提交就归还槽位和 Hold。事务重做时再调一次。
  - 语句数：Acquire 并进准入事务；本进程和别的实例的 ClaimLoop 照样被 Hint 唤醒读一次 Candidates，条目已是 Running，不再是候选。实测见 D-ci-2。
- **RunAttempt（执行一次）**：在 Hold 返回的 held ctx 上用 `context.WithCancelCause` 包一层。没有心跳，也没有每个 attempt 的续租事务（D-r2-1）。ctx 会因为下面几种原因被取消：
  - 本进程自停：held ctx 以 `store.ErrProcessStopped` 取消。不再写，不调 End，像崩溃一样留给接管者（可能就是本进程的新身份）。起的工具进程随 ctx 一起被杀。
  - 超过 Deadline：本地计时器到 Deadline，以 ErrTimedOut 取消。到 Deadline+grace 还没返回，就主动 `End(TimedOut)`（D-work-17）。
  - 排空：Drain 的 grace 用完后，以 ErrDraining 取消，同样不调 End，见下面的 Drain。
  - attempt 返回（不管结局）、结束事务提交之后，调 done 注销登记。

  另外，handler panic 记为 `Failed{Retryable, Class:panic}`。
- **Drain（停机排空）**：
  1. 打开进程内的 draining 开关，关闭 Yield 通道，不再认领；handler 在已提交的边界上返回 Yielded。
  2. grace 到期后，对还没让出的 attempt 以 ErrDraining 取消，**不调 End**：超出预算按崩溃算，钥匙不主动放，由接管者接手，下一次认领记一次重试（D-r2-9）。Drain 等 handler 返回，返回值是 grace 内没能自己让出的 attempt 数。
  3. Drain 返回后，host 才 Retire 本进程的存活行（D-r2-9）。所以正在提交的最后一轮不会被代号挡住、重来一轮。
- **Purge（清理）**：删除终态条目和它们的 AttemptLog。只对 `work:ItemID` 这种键调 `Leases.Forget`；WriterKey、ExecFenceKey 由各自的拥有方回收（D-int-30）。启动时用固定的 DedupeKey 入队。

### 3. 端口与契约

端口是 work/app 声明的接口，说明 app 需要哪些能力。实现由 data 层或其他上下文提供，host 负责接上。

```go
package app

// Items 由 work/data 实现。*Tx 方法在调用方的事务里跑，由 Queue 调用，
// 收到时引用已校验、时间已算好；其余每个方法是一个事务。
// version CAS 冲突时在事务内有限次重读并重做 domain 命令。
// 终止错误：ErrStaleAttempt、ErrNotClaimable、ErrLeaseHeld、ErrLeaseLost、ErrProcessStopped、ErrTerminal、ErrNotFound。
type Items interface {
	EnqueueTx(ctx context.Context, tx store.Tx, req EnqueueReq, id domain.ItemID, now time.Time) (domain.ItemID, bool, error)
	WakeTx(ctx context.Context, tx store.Tx, ref ItemRef, at, now time.Time) error
	RescheduleTx(ctx context.Context, tx store.Tx, ref ItemRef, at, now time.Time) error
	VoidTx(ctx context.Context, tx store.Tx, ref ItemRef, now time.Time) error // 只对没启动过的 Scheduled 条目，其余 ErrNotVoidable
	LiveTx(ctx context.Context, tx store.Tx, kind domain.KindName, prefix string) ([]LiveItem, error) // 读某个 kind 里去重键以 prefix 开头的活跃条目，不加锁
	EndTx(ctx context.Context, tx store.Tx, lease kernel.LeaseRef, out domain.Outcome, now time.Time) error
	ProgressTx(ctx context.Context, tx store.Tx, lease kernel.LeaseRef) error // 清零在跑条目的连续失败数，不结束 attempt
	Candidates(ctx context.Context, kinds []domain.KindName, now time.Time, limit int) (Round, error) // 一轮认领的一次读，D-h2-1
	Orphans(ctx context.Context, kinds []domain.KindName) ([]domain.ClaimableView, error) // holder 是本进程的 Running 条目，收到 Resync 时用
	Acquire(ctx context.Context, id domain.ItemID, now time.Time, spec domain.KindSpec) (AttemptInput, error)
	AcquireTx(ctx context.Context, tx store.Tx, id domain.ItemID, now time.Time) (AttemptInput, error) // 在调用方的事务里认领刚建出来的条目（ClaimLocal.In）
	End(ctx context.Context, no domain.AttemptNo, lease kernel.LeaseRef, out domain.Outcome, now time.Time, spec domain.KindSpec) (domain.ItemState, error)
	Get(ctx context.Context, ref ItemRef) (domain.Item, []domain.AttemptRecord, error)
	Purge(ctx context.Context, now time.Time, specs map[domain.KindName]domain.KindSpec, limit int) (int, error)
}
```

Items 契约：

- **Candidates**（D-h2-1）：一轮认领的一次读，返回 `Round{Takeovers, Due, NextDue, HasNext}`。契约分两半写，由实现决定怎么满足：
  - Takeovers 精确：holder 不在 `Process.Live` 里的 Running 条目（D-r2-7），从真源读，和存活表在同一个快照里。这一半依赖同库快照，契约保证不了能换成别的存储，所以写成前提：第二种实现只换另一半。
  - Due 是 `due <= now` 的 Scheduled 条目，最多 `limit-len(Takeovers)` 条；NextDue 是 `now` 之后最早的 Due。这两样可以来自一个索引：可以过时、重复、缺几条，NextDue 可以晚到。缺的由条目自己的 ready Hint 或下一次 Resync 补上：之后的一次调用要读到它。
  - Due 可以不含 FenceKey 被活着的持有者的 Running 条目占着的条目，storesql 有意这样做：它们这一刻领不到，留在里面，最老的几条会填满 limit，把后面领得到的条目挡在 limit 之外。占着钥匙的那次提交释放钥匙时发 ready Hint，持有者死了则收到 Resync，条目随后回到 Due。
  - 所以索引要能从 ready Hint 找到条目。Hint 载荷照旧只有 Due：PG bus 按 `(Topic, Payload)` 去重，载荷带上条目 id 以后同一刷新间隔里的 Hint 就合并不了。改载荷和去重方式留到真写第二种索引的那一轮。
  - 索引自己丢了数据（重启、被淘汰）时要发一次 Resync 或从真源重建；收到 Resync 时按真源重建。
  - 不管索引怎样，NextDue 一定晚于 now：等待的循环拿它拨计时器，等于或早于 now 会空转。
  - storesql 在一个只读快照里满足整个契约：接管候选、到期条目、`MIN(due)` 三条查询加一次存活读。原来是 Claimable 和 NextDue 两个读事务，现在每轮一个。
- **Acquire**：调用前 FenceKey 已经 Hold。对 FenceKey 只调 `Leases.Acquire`（不带 Steal），首次认领和接管走同一条路（D-int-3）。同一个 Tx 里写 `holder = Process.Holder()`，这是 holder 列唯一的写入点。如果是接管，同一事务里给旧 No 追加 Abandoned，并用**旧**的 LeaseRef 执行 AttemptEnd 钩子（D-work-32）。这是 work 自己结束 attempt 的路径之一。
- **End**：事务声明 `store.Fenced(lease)`，提交结果未知时由 InTx 按重做规则重跑，确定没提交时整个重跑（D-r2-6）。这修掉了“一次瞬时错误让一次已经跑完的运行失败”：旧系统也是只重试提交、不重跑工作。先校验 no 等于当前 AttemptNo、lease 等于当前 gen。然后在同一个事务里依次执行 domain End、追加 AttemptLog、Release 钥匙。重跑时读到这个 attempt 已经结束，说明上次已写入，按成功返回。
  - work 自己结束 attempt 时（超时或排空时主动 End、预算用尽进入 Dead），在 Release 之前执行 AttemptEnd 钩子。
  - run 结束自己的 attempt 时，在同一个事务里直接调 execution 和 usage 的收尾，不再经钩子链转一手（D-r1-5）。落法：host 给 run.attempt 登记 `Options.Own`，处理函数返回的结束只调它；接管（Abandoned）、超时（TimedOut）和进 Dead 由 `AttemptEnded.ByWork` 认出，照旧走 `Hooks`。
  - 不再发布 `work.attempt_ended` 事实，它没有读者。
- **任何进入 Dead 或 Cancelled 的路径**：都在同一事务里调 Terminal 钩子，并传入本事务内有效的 LeaseRef。进入 Succeeded 不调。

**钩子能做什么（D-int-40，保留为登记点回调的规则）**：AttemptEnd 钩子、Terminal 钩子和其他上下文声明的登记点回调守同一条限制。

- 只能用传进来的 tx：经本上下文的 `data.Bind(tx)` 写自己的表，或调 `work/app.Queue` 的 `EnqueueTx` 入队一个带去重键的工作项。
- 禁止 InTx 和外部 I/O（Atomic 和跨上下文 Tx 端口已随 M59 第 3 步删掉）。需要这些效果时，入队一个持久 job，由 job 在事务外去做。
- 出错时整次写入失败并告警，不跳过、不重试。

```go
// Hints 是 store.Hints 的逐字子集，由 store.DB.Hints() 直接满足；只为本包测试的手写假实现而声明（D-r3-8），host 不写断言。
type Hints interface {
	Subscribe(ctx context.Context, topics ...string) <-chan store.Hint
}
```

Hints 契约：Hint 只用来唤醒。

- 只订阅 `work.ready`，载荷是条目的 Due。
- Hint 可能丢、可能合并、可能重复。收到 Resync 时：立即做一轮认领（包括 Orphans）。读者不轮询（D-r2-8）。
- Hint 只在 data 层的事务里发出，事务提交后才投递。

```go
// Handler 由 kind 的主人在自己的 worker 包里提供，结果映射成 domain.Outcome 也在那里做（D-r3-10）。
type Handler interface {
	Handle(ctx context.Context, in AttemptInput) domain.Outcome
}

type AttemptInput struct {
	ItemID          domain.ItemID
	Kind            domain.KindName
	Key             domain.DedupeKey
	Payload         []byte
	No              domain.AttemptNo
	Lease           kernel.LeaseRef // Key 就是该条目的 FenceKey
	Deadline        time.Time
	Yield           <-chan struct{}
}

// 取消原因哨兵，handler 用 context.Cause 区分。
var ErrTimedOut, ErrDraining error // 自停的原因是 store.ErrProcessStopped
```

Handler 契约（Handler 是真正干活的业务代码）：

- 业务写入一律用 `in.Lease` 做围栏。run.attempt 的 Lease 就是分支写者租约，可以直接拿来往分支 Append。
- ctx 因 ErrTimedOut 或 ErrDraining 被取消时，允许用一个独立的短 ctx 带着 `in.Lease` 再写最后一次。因 `store.ErrProcessStopped` 被取消、或写入返回 ErrLeaseLost 时，禁止再写（D-work-27）。
- Yield 关闭后，handler 应在已提交的边界上返回 Yielded。
- 接管后，同一个 Payload 可能被再执行一遍。幂等由拥有方负责。

时钟：`kernel.Clock`（`Now()`、`NewTimer(d)`）就是 kernel 自己的时钟接口。它用来算 Due、Backoff、Deadline、Next；回放时换成逻辑时钟。存活行的续期节奏属于 store，用 DB 时钟判断，不经过它（D-work-5）。work 没有心跳和兜底轮询。

### 4. 入口

- **`work/worker`**：`Start(ctx)` 启动 ClaimLoop。`Drain(grace)` 由 host 的 SIGTERM 入口调用。
- **`work/httpapi`**：一个管理员只读接口，经 `identity.RequireAdmin` 守卫：`GET /admin/work/items/{ref}`。还没写，`InspectItem` 随着没有调用方删掉（D-itx-1）。
- **没有独立入口的部分**：入队、叫醒、改期、作废、在调用方事务里结束，只有一种调用方式：其他上下文（都在 work 上面）在自己开的事务里调 `work/app.Queue` 的 `EnqueueTx`、`WakeTx`、`RescheduleTx`、`VoidTx`、`EndTx`，不经 host 适配（D-r3-1、D-r3-8、D-itx-1）。使用方为本包测试的假实现写的窄接口由 `*Queue` 直接满足。

### 5. 数据适配器 work/data

```go
package storesql

type Options struct {
	Kinds    app.KindLookup // 含 FenceKey
	Hooks    []AttemptEndHook                    // work 自己结束 attempt 时调，没有 Own 的 kind 每次结束都调
	Own      map[domain.KindName]AttemptEndHook  // kind 自己的 attempt 结束：处理函数返回的结束只调它，不调 Hooks
	Terminal map[domain.KindName]TerminalHook
}

type AttemptEndHook func(ctx context.Context, tx store.Tx, ev domain.AttemptEnded, lease kernel.LeaseRef) error
type TerminalHook func(ctx context.Context, tx store.Tx, it domain.Item, ev domain.ItemTerminated, lease kernel.LeaseRef) error

// Store 实现 app.Items；其他上下文不直接调它的方法，经 app.Queue（D-itx-1）。
```

- **表结构**（`items` 表）：
  - 不可变的 `fence_key` 列，建索引；
  - `holder` 列只在认领事务里写，在 `(state, holder)` 上建索引；原来的 `lease_due` 列和 `(state, lease_due)` 索引由一条新迁移删掉；
  - attempt 相关的列是 `seq` 和 `lease_gen`；
  - `(kind, dedupe_key)` 上建只覆盖活跃状态的部分唯一索引。
- **Terminal 钩子拿到的 lease 从哪来**：
  - End 路径：持有者当前的租约；
  - 接管路径：本事务里 Acquire 得到的新租约；
  - `seq==0` 的条目被 Void：先 Hold 这个 FenceKey，在本事务里 Acquire、提交时 Release，提交后 done。持有者是进程身份，不再是 `"work.cancel"`。
- **Purge**：`Forget` 返回 ErrLeaseHeld 时保留这个条目，下一轮再处理。
- **用到的 store 原语**：
  - InTx/Read、Tx.OnCommit；
  - Leases 的 Acquire（不带 Steal）、Release、Check、Get、Forget；Process 的 Holder、Hold、Live；
  - `InTx(…, store.Fenced(lease))`；
  - Logs、Hints.Publish、Pick。
- **迁移**：分 `migrations/pg` 和 `migrations/sqlite` 两套，由 store 提供方的 Open 执行。PG 和 SQLite 用同一套代码，一次部署只用一种引擎。
- **契约套件 `work/worktest`（D-h2-2）**：Items 的契约用例写一份，每个实现都跑。storesql 在两种引擎上跑；app 层的内存假实现 `fakeItems` 经 `export_test.go` 导出成 `app.NewFakeSubject`，在外部包 `app_test` 里跑（worktest 要 import work/app，app 自己的内部测试不能反过来 import 它）。套件覆盖认领规则（并发认领、接管、活着的持有者不被围栏、进程死后整批成为候选、共用 FenceKey 时 gen 单调、预算用尽进 Dead、Orphans）、命令规则（Wake 和停靠赛跑、Running 时 Reschedule、终态和 ItemRef、去重、并发入队、Void、Purge）、键和快照规则（载荷上限、KeepKey、策略快照、保留期 0），以及 Candidates 自己的契约：接管候选和存活一致、到期和 NextDue 两半、takeover 先占 limit、单快照实现两半精确。每次 Candidates 调用都检查对任何实现都成立的几条：不超过 limit、Takeovers 是 Running、Due 是已到期的 Scheduled、kind 在所问之内、NextDue 晚于 now。允许不精确的实现（`Wakes` 非 nil）答错了，要在一个唤醒之后的某次调用里答对。
- **只有 store 能跑的部分，在 storesql 旁边单独跑**，两种引擎都跑一遍，覆盖：
  - 接管时钩子收到旧 LeaseRef；kind 自己的结束（Own）和钩子的分工；
  - 结束事务注入一次 `ErrCommitUnknown`：已写入时按成功返回，工作不重跑；EndTx 在拥有方的事务里结束 attempt；
  - 大量 exec 钥匙不挤占接管候选；
  - 终态钩子带围栏；Void 时钥匙被别的条目占着就拒绝；接管用尽预算进 Dead 时放掉钥匙；
  - Purge 后 Forget 生效，钥匙被占的条目保留；
  - 入队、合并唤醒、重排、退避重试的提交各发一条带 Due 的 ready Hint，Due 在以后的也发；
  - Candidates 只用一个读事务；
  - 劣化的 bus 和劣化的 Candidates 下 ClaimLoop 收敛（D-h1-4、D-h2-3）。

### 6. 包与允许的 import

| 包 | 内容 | 允许 import |
|---|---|---|
| `work/domain` | 聚合、日志、视图、值对象、事件、Classify/Backoff 等规则 | stdlib, kernel |
| `work/app` | 用例（含事务内的 `Queue`）、ItemRef、Registry、ErrNotFound、端口 Items/Hints/Handler | work/domain, kernel, store, stdlib |
| `work/data` | 端口实现、钩子类型、迁移 | work/domain, work/app, store, kernel, stdlib |
| `work/worker` | 进程内循环入口 | work/app, kernel, stdlib |
| `work/httpapi` | 管理员只读接口 | work/app, identity, kernel, stdlib |

`work/app` 对 store 只取定义包里的 Hint 类型，不 import 提供方。

```mermaid
flowchart TB
    subgraph entries["入口"]
        W["work/worker"]
        H["work/httpapi"]
    end
    subgraph appl["work/app 用例与端口"]
        UC["用例<br/>Queue（事务内入队 叫醒 改期 作废 结束）<br/>ClaimLoop ClaimLocal RunAttempt Drain Purge"]
        P["端口<br/>Items Hints Handler"]
    end
    D["work/domain<br/>Item AttemptLog ClaimableView"]
    DA["work/data<br/>Items 实现"]
    ST["store 接缝<br/>Lease Logs Hints"]
    K["kernel<br/>Clock LeaseRef"]
    OC["其他上下文的 worker<br/>导出完整登记 host 收集"]
    W --> UC
    H --> UC
    UC --> P
    UC --> D
    DA -. "实现" .-> P
    DA --> D
    DA --> ST
    OC -. "实现 Handler" .-> P
    D --> K
```

### 7. 本节决策点摘要

每条按“问题 → 可选项 → 选了什么、为什么”写。

**D-work-1 围栏状态存在哪里**
- 可选：Item 自带 LeaseUntil；只镜像 LeaseRef。
- 选择：**只镜像 LeaseRef。** Lease 是唯一的围栏原语。domain 只需校验 key 相等、gen 更大，不存第二份到期时间。

**D-r4b-1 新运行的第一个 attempt 由谁认领**（M67，恢复成旧行为）
- 可选：任意实例的 ClaimLoop；别的实例延迟认领；接请求的进程本地认领。
- 选择：**本地认领（ClaimLocal.In，在准入事务里，D-ci-2），没有本地槽位退回 ClaimLoop。** attempt 跑在别的实例上时，接请求实例上的流晚于 feed 的结束帧，旧前端在 multi 模式下切换分支偶发失败。本地认领和 ClaimLoop 共用槽位、Hold、Acquire 和 Drain，不是第二套认领机制。

**D-work-18/28 run attempt 的租约过不了分支流的 FenceKey 校验**
- 可选：同时持两把租约；分支流改用 ItemID 作键；KindSpec 声明 FenceKey，AttemptNo 与 gen 解耦。
- 选择：**第三种。** 一个分支同时只有一个写者，所以围栏身份就是分支。gen 按键跨 run 单调，能拒绝前一个 run 的僵尸写入。

**D-work-23 续作 attempt 要不要改键**
- 可选：work 提供改键；续作 kind 自己声明键。
- 选择：**不提供改键。** 续作 kind 返回同一个键就行，接手时 gen 加一。

**D-work-2 唤醒和一个正要停靠的 attempt 赛跑**
- 可选：唤醒方等待后重试；用 WaitGen 比对。
- 选择：**WaitGen。** 唤醒方处在别人的事务里，不能等。比对代数，把竞态变成确定的状态转移。

**D-work-3 重试预算怎么计**
- 可选：计全部 attempt；只计连续失败。
- 选择：**只计连续失败。** Yielded 不消耗预算。进程反复崩溃时，表现为连续的 Abandoned，仍然受上限保护。

**D-work-4 接管时，旧 attempt 的结束由谁记**
- 可选：旧持有者回来后补记；接管方代记。
- 选择：**接管方在同一事务里代记 Abandoned。** 旧持有者可能永远不回来，而 usage 依赖每个 attempt 正好结束一次。

**D-work-5 判断到期用哪个时钟**
- 可选：一律 DB 时钟；Due 用应用时钟、租约用 DB 时钟。
- 选择：**后者。** 回放时，截止项要按逻辑时间触发。正确性由 gen 保证，时钟偏差只影响触发时机。

**D-work-6 Drain 要不要持久化**
- 可选：持久标记；进程内开关。
- 选择：**进程内开关加 Yielded。** 排空是进程的属性，不是工作项的属性。

**D-work-8 要不要提供按 lane 的并发上限**
- 可选：work 提供；拥有方自己管。
- 选择：**不提供。** 只有 memory 一个使用者（YAGNI，用不上的先不做）。

**D-work-9 尾随消费者用长期 Item，还是独立游标**（已被 M59 取代）
- 可选：长期 Item；独立 TailCursor。
- 选择：原选独立 TailCursor。尾随整套已删，见 D-r1-1。

**D-work-10 Cancel 怎么送到运行中的 attempt**（已被 D-r4-2 取代）
- 可选：持有者轮询；标记加同事务 Hint。
- 选择：原选持久标记加同事务 Hint。现在 work 不存取消标记，也不发取消 Hint：停止写在执行行上，正在跑的 attempt 由 execution 的 StopWatch 取消，见“停止怎么送到”。

**D-work-19 已启动或已停靠的条目被 Cancel，谁收尾**
- 可选：直接进入 Cancelled；转入 Scheduled，由新 attempt 收尾。
- 选择：**只有 No=0 的直接进入 Cancelled（现在叫 Void）。** 其余条目 Void 返回 ErrNotVoidable，由调用方 Wake，只有持有者能在围栏下写业务结局。

**D-work-21 周期性 kind 怎么排下一次**
- 可选：handler 里 Reschedule；`Succeeded{Next}`。
- 选择：**`Succeeded{Next}`。** 借用防丢唤醒机制属于依赖副作用，下一个状态应该由一条规则决定。

**D-work-24 进入终态后，业务怎么收尾**
- 可选：KindReg 上加钩子；data 层 Options.Terminal；拥有方自己扫描。
- 选择：**data 层 Options.Terminal。** 钩子需要 Items 自己开的 tx。预算耗尽进入 Dead 时，handler 事先没法知道，所以每条路径都要调用。

**D-work-25 去重范围**
- 可选：整个保留期；只在活跃条目中。
- 选择：**只在活跃条目中，命中时按 Wake 合并。** 按保留期去重会吞掉第二次唤醒，也会挡住重新武装。

**D-work-26 CAS 冲突怎么办**
- 可选：返回给调用方；事务内重做。
- 选择：**事务内有限次重做。** domain 命令是纯函数，重做的结果是确定的。

**D-work-27 handler 怎么区分取消原因**
- 可选：只看 ctx.Done；类型化 Cause。
- 选择：**类型化 Cause。** 各种原因的写入权限不同。

**D-work-30 app 要不要持有 DB 和 Leases 端口**
- 可选：保留逐字子集端口；全部收进 data 层。
- 选择：**收进 data 层，只留 Hints 逐字端口。** 同一把租约只由一层管。

**D-work-31 接管候选从哪来**
- 可选：Expired("")；按前缀扫描；自表 lease_due 预筛加按键判定。
- 选择：**自表预筛加按键判定，删除 FencePrefix。** 按前缀扫描会被无关的陈旧租约占满 limit，造成饥饿（真正该接管的条目一直轮不到）。

**D-work-32 接管时钩子拿哪把租约**
- 可选：新租约；旧租约。
- 选择：**旧 LeaseRef，usage 用 `(Key, Gen)` 作 attempt id。** usage 的 Begin 是在旧租约下写的，只有旧的 `(Key, Gen)` 能找到这些行。

**D-work-33 等 NextDue 用什么**
- 可选：真实 sleep；Clock.NewTimer。
- 选择：**Clock.NewTimer，单次等待设上限。** 回放时，真实 sleep 会让截止项提前触发或永不触发。

**D-work-35 怎么防止 FenceKey 和 tail 键撞在一起**（`tail:` 部分已被 M59 取代）
- 可选：保留 FencePrefix 做校验；FenceKeyFor 拒绝。
- 选择：**FenceKeyFor 拒绝空键。** 原来还拒绝 `tail:` 开头的键，尾随删掉后这条不再需要。

**D-work-36 Apply 返回 ErrNestedTx 怎么办**（已被 M59 取代）
- 选择：原选立即 dead-letter 并告警。尾随删掉后没有 Apply；钩子和登记点回调返回任何错误都让整次写入失败（D-int-40）。

**D-r1-6 以后才到期的条目怎么叫醒派活循环**
- 可选：等兜底轮询；提交时发一条带到期时间的 ready Hint。
- 选择：**带到期时间的 ready Hint。** 读者不靠轮询托底之后，以后才到期的提交不发 Hint，派活循环就只能等到下一个兜底周期。

**D-r2-7 接管候选从哪里来、holder 列谁写**（取代 D-work-22、D-work-31 和 D-int-29 的 `lease_due` 落法）
- 可选：保留 `lease_due` 镜像加 `Expired(keys)`；按持有者一条语句批量续期、每把钥匙仍带到期；运行中、持有者不在活着的持有者里。
- 选择：**最后一种。** holder 列只在认领事务里写，`(state, holder)` 建索引；不存到期镜像。D-work-33 的“单次等待设上限”随兜底轮询一起去掉：持有者死了由 store 发 Resync 叫醒，不靠等待上限。

**D-monitor-1 单次等待重新设上限**（部分推翻 D-r2-7 去掉“单次等待设上限”的那半句）
- 可选：不设上限，靠 `work.purge` 每 45 秒续一拍碰巧兜住；单次等待最多 1 分钟。
- 选择：**最多 1 分钟。** D-r2-7 去掉上限的理由是持有者死了由 Resync 叫醒，这一点不变；这里的理由不同：due_at 是持久化的墙钟时刻，墙钟的计时器只算醒着的时间（`kernel.Clock` 的契约），机器睡过 due 时，计时器会晚整个睡眠时长。`work.purge` 的排期只是碰巧兜住，它进入 Dead 或启动时登记失败就没有了。代价：正常运行时没有额外查询（`work.purge` 的 45 秒先到）；没有更近的 due 时，每个空闲进程每分钟多一次认领读。没有任何 due 时不设计时器，照旧不读。

**D-r2-8 唤醒丢了谁来补**（work 这一半）
- 可选：认领循环 5 秒兜底轮询，attempt 心跳取回取消标记；Resync。
- 选择：**Resync。** 收到 Resync 时做一轮认领；原来还要重读运行中 attempt 的取消标记，现在这一半归 execution 的 StopWatch。代价：发送方在发唤醒前死掉时，停止最晚一个存活行 TTL 才送到，原来是 TTL/3。

**D-work-37 改期命令的命名，以及 Running 时的语义**
- 可选：保留 SetDue 加 PendingDue；统一为 Reschedule。
- 选择：**统一为 Reschedule。** Running 时精确设 RerunAt 并让 WaitGen 加一，复用现有的比对规则，删掉 PendingDue。

**本文：AttemptNo 和 AttemptSeq 两种叫法**
- 可选：保留两个名字；统一为一个。
- 选择：**统一为 AttemptNo，数据库列保留 seq。** 两个名字指同一个概念，分开叫会让调用方和实现对不上。

**DATA 里要清理的旧口径。** 源 JSON 里有几条和最终决策不一致，以上面的最终结论为准：

- **D-work-7 已被推翻。** 它主张按保留期去重，后来被 D-work-25 推翻。
- **决策编号有重复。** D-work-18、D-work-19、D-work-20、D-work-22 各有两份文本，D-work-24 至 D-work-37 里也有多个编号重复出现，按 D-work-34 规整。
- **旧方案还有残留：**
  - D-work-20 里的 `PendingDue` 和 SetDue，已被 D-work-37 删除；
  - D-work-22 里的 `FencePrefix`/前缀扫描，以及 D-work-28 里的 `Steal`，已被 D-work-31 和 D-int-3 取代。
