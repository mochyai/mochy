## 上下文 model

> M59 第 3 步（arch-round2 3.2，11-06 定，代码由 r3-handle 落地，r3-move 只落了一部分，未落的见 D-r3-16）对本节的统一改写，正文里旧写法以这里为准：本上下文的 `Atomic` 删掉，独立命令在用例里持有 `store.DB` 直接 `InTx`；data 层导出 `Bind(tx)` 和 `ReadBind(snapshot)`，经 `store/query` 跑 SQL，app 只持有和往下传不透明句柄（D-r3-2、D-r3-3）；追加不带围栏参数，围栏在开事务时用 `Fenced` 声明（D-r3-4）；对下层的读写直接 import 下层的 app 和 domain，用下层的类型，原来“由使用方声明、host 适配”的端口和翻译删掉，只留真有多个实现的和登记点（D-r3-1、D-r3-8）；worker 包导出完整的工作项登记，host 只收集（D-r3-10）；调参常数放在本上下文的 domain（D-r3-12）。 本上下文特有：消费方直接调 model/app 的用例，不写转换适配器（D-model-app-1 被修订）。原来由 run/app 在 run 结束的事务里调的 `ReleaseRunPinsIn` 已随 RunPin 一起删除（见下一条）。

> I（11-08，backlog MP-26、MP-27，决策 D-i-1 到 D-i-9）对本节失败处理的统一改写。RunPin、FailoverPolicy、Switchable、AdvancePin、`ReleaseRunPinsIn`、`/admin/failover-policy` 都已删除，正文已按下面各条改写；决策点表里它们的旧选择只作为被取代的历史留着：
>
> - 一次调用失败后只问一个纯函数 `domain.Decide(Failure, Chain)`，答案是结束、同渠道重试、换渠道、停下四选一。重试和换渠道都经 eino 的 `GetFailoverModel`（同一候选是重试，另一候选是换渠道），不用 ModelRetryConfig。每个渠道在热缓存或兜底时最多重试 10 次，退避 `domain.Backoff`；存在健康替代的冷启动自动渠道与上游拒绝类失败（鉴权、欠费、400、内容过滤）统一收口为 `FastRetries=2` 次静默快速重试，只有取消、超长和发不出的本地请求结束调用，只有 key 解不开、客户端建不起来等设置故障直接放弃渠道（D-i-1、D-i-2 及其修订）。
> - 渠道链按 (owner, branch) 记在 `model_routes`，起点由 `domain.StartChain` 算：自动模式的新 run 总从候选列表顶开始（恢复成旧行为）；接管、重建和继续从记录的渠道开始，带着失败名单；手动模式留在记录的渠道。链内用尽的渠道不再试，一次成功清空名单（D-i-4）。渠道因自身故障用尽重试或在报错未恢复时被用户切走，记进 `model_channel_failures`，观察期内按健康备选和点名情况决定是否探活（D-i-5）。
> - `Router.SwitchNow` 打断调用的重试等待和挂起的请求：调用在本进程就直接打断，在别的进程就经 store Hint `model.switch` 送过去，每个进程的 `Router.WatchSwitches` 收下（D-i-6、D-ifu-1）；`Router.ContinueIn` 在继续准入事务内取得分支运行名额后记下“换渠道继续”的意图，按 admit key 认领（D-i-7）。
> - 调用经 `CallSpec.Notices` 告诉调用方每次重试（`Retry`）和每次换渠道（`Fallback`）；停在渠道上的失败在 `CallError.Stop` 里带上停的方式和渠道（D-i-8）。
> - 路径故障（经电脑、浏览器）等 MP-44/45 有发送方时再加（D-i-9）。

model 负责“调模型时走哪条线路”。它管四样东西：

- 渠道（Channel）：调模型的一条线路，即某个服务商的地址加一把 key。
- 目录模型（CatalogModel）：用户在界面上选的那个“模型”。
- 两者之间的绑定：一个目录模型可以由几条渠道按优先级提供。
- 运维配的 fallback 配置：失败时要不要换渠道、最多试几条。

每次调用模型时，model 做四件事：

1. 算出这次可用的候选渠道及顺序（路由）。
2. 判断出错后能不能换下一条渠道（故障切换）。
3. 把一个 run 用的渠道固定下来，多个进程看到的都一样（固定）。
4. 交出一个能直接调用的模型。

交出的东西有两部分：

- 一个 eino 的 ChatModel，由 `model/data/protocol` 按格式选的一行实现。它的 transport（实际发 HTTP 的那一层）是 `egress.RoundTripper`。
- 一份 `adk.ModelFailoverConfig`，告诉 agent 出错时怎么换。

请求和响应的格式编解码在 model 自己的 data 层（`model/data/protocol`）。有两件事不归 model 管：上下文压缩归 run 的 loop（原 agentloop），用量汇总归 usage。

### 层次总览

```mermaid
flowchart TB
  subgraph EN["entries 入口"]
    HTTP["model/httpapi<br/>用户 REST 与管理员 REST"]
    INP["进程内入口<br/>host 把 Bind 注入为 ModelBinder"]
    SW["换渠道入口<br/>Router.SwitchNow、Continue、WatchSwitches"]
    BOOT["host.Assemble 启动组装<br/>CheckKeyring 与 RegisterExtras"]
  end
  subgraph APP["model/app"]
    UC["用例<br/>Bind、RoutePreview、渠道与目录增删改查"]
    PORTS["ports.go<br/>对外依赖的接口与传输结构"]
  end
  DOM["model/domain<br/>聚合、值对象、事件、纯函数服务"]
  subgraph DATA["model/data"]
    SQL["sqlrepo"]
    EC["protocol"]
    CS["credsealed"]
    CE["credenv"]
    CZ["credzero"]
  end
  EXT["其他上下文与接缝<br/>egress、usage、files、store"]
  HTTP --> UC
  INP --> UC
  SW --> UC
  BOOT --> UC
  UC --> DOM
  UC --> PORTS
  SQL --> PORTS
  EC --> PORTS
  CS --> PORTS
  CE --> PORTS
  CZ --> PORTS
  SQL --> DOM
  EC --> DOM
  PORTS --> EXT
```

依赖只能单向：entries → app → domain。

- domain 是纯业务规则，app 是一个个完整操作（用例），data 是存储和外部适配。
- app 用接口（端口）写明“我需要什么”，data 里的适配器去实现这些接口。
- 所以 data 依赖 app 和 domain，app 不依赖 data。

### 领域（model/domain）

domain 只认最基础的东西：只 import 标准库、kernel 和纯语言包（D-int-64）。它不认识 egress、eino 和 store。所以凡是来自外部的输入，都由 app 先拆成字符串、数字、布尔这类基本值，再交给 domain。

#### 聚合与视图

“聚合”是一组数据加上它必须守住的规则，整体读、整体写。“视图”只是查询结果，不单独存。

**Channel（聚合）**

渠道必须始终满足这些规则（不变式）：

- BaseURL 必须是带 host 的绝对 http(s) 地址。
- Format 是上游接口的类型。openairesponses 自 2026-11-28 起可以调用（D-int-76 已修订）；不认识的值返回 `ErrInvalidFormat`。
- Location 说明请求从哪里发出：server（服务器）、browser（用户浏览器）或 machine（用户的电脑）。server 和 browser 不能带 MachineID。`Location.Kind=machine` 不带 MachineID 是“未选电脑”（`Unbound`，导入时配对没导过来的电脑渠道，D-imp-2）：路由解析时跳过，原因 machine_unavailable，选了电脑才能发。
- `Scope=System`（运营方配的系统渠道）只能用 `Location=server`。否则运营方的 key 会被发到用户的浏览器或电脑上。
- CredentialRef 说明 key 存在哪里。Env 类（key 放在环境变量里）只能用于 System 渠道。
- 对外读到的只有 KeyHint（key 末 4 位），密文不出现在任何对外的数据里。
- Sealed 类是 key 加密后存库。加密时把 `CredBinding()` 作为 AEAD 附加数据一起封进去。
  - AEAD 附加数据的意思是：解密时必须提供同样的值，否则解不开。
  - domain 不解读这个值。绑定是否一致，由 Resolve 在解密时检查（D-int-47）。
- Get 和 Save 按 version 做 CAS：写之前比对版本号，对不上就失败。每次修改 version 加一。

可以对渠道做的操作（命令）：

- `NewChannel(id, scope, name, url, f, loc, cred, params)`：新建渠道。id 由 app 先生成好。检查全部规则，产出 ChannelCreated。
- `SetEndpoint(url, f, params)`：改地址、格式和参数，产出 ChannelUpdated。
- `SetLocation(loc)`：改发送位置，产出 ChannelUpdated。
- `RotateKey(cred)`：换 key，同时刷新 KeyHint，产出 ChannelKeyRotated。
- `CredBinding() Binding`：返回 `{ChannelID, Owner}`。System 渠道的 Owner 是零值。所有加密和解密都从这里取 Binding。
- `Enable()` / `Disable()`：启用或停用。重复调用没关系（幂等），也不产出事件。状态真的变了才产出 ChannelStateChanged。
- `Delete()`：删除后不能再回来（终态），产出 ChannelDeleted。引用这条渠道的绑定和固定不跟着删，解析路由时直接跳过。

状态变化：

```mermaid
stateDiagram-v2
  [*] --> Enabled
  Enabled --> Disabled
  Disabled --> Enabled
  Enabled --> Deleted
  Disabled --> Deleted
  Deleted --> [*]
```

**CatalogModel（聚合）**

目录模型必须始终满足这些规则：

- Bindings 是一个有序列表 `[]ModelBinding`，排在前面的渠道优先级高。同一个 ChannelID 在列表里最多出现一次。
- 只能绑同一作用域的渠道：System 模型只绑 System 渠道，`Owner(o)` 模型只绑 `Owner(o)` 的渠道（D-model-12）。部署配置的渠道不经绑定，见下面的“部署渠道”。
- `Thinking.Levels` 为空时跟随模型家族的级别表，这时不带 Default；不为空时是用户自己的级别表（`CheckLadder`：从少到多、互不相同的级别词，off 只能在第一个，不含 auto），必须包含 `Thinking.Default`（M60）。
- `Modalities.In`（能接收的输入类型）必须包含 text。ContextWindow 大于 0，MaxOutput 不超过 ContextWindow。
- Bindings 可以为空，这时模型不可用。修改按 version 做 CAS。

命令有 `NewCatalogModel`、`Bind(b, chScope, chFormats...)`、`Unbind(ch)`、`Reorder(order)`、`SetCapabilities(m, t, limits)`，每个都产出 CatalogModelChanged。

- `SetCapabilities` 不会改掉已准入的 run 冻结下来的思考级别。如果冻结的级别后来不在级别表上，下一次 Bind 时由 `ResolveThinking` 换成最近的级别，没有相近的就不发（M60）。
- 目录模型没有状态机。删除不涉及任何规则，所以直接由仓储按 version 删。

**RouteState（分支的渠道链）**

RouteState 记下一个分支上某个目录模型的调用走到了哪条渠道、之后用尽了哪些渠道。它取代了原来按 run 固定渠道的 RunPin：键是 `(owner, branch)`，存在 `model_routes` 一行里，不随 run 结束而删除，所以手动继续、接管重建的新 run 都能接着上次的位置。

内容：

- Model：目录模型。
- Run、Admit：写这一行的 run 和它的准入键。Admit 非空表示用户发起了一次继续，带这个准入键的 run 才把它当作自己的。
- Channel：上一次调用所在的渠道（`ChannelRef`：渠道、上游模型名、旧前端认的 client key 和名字）。
- Failed：用尽的渠道，按 HealthKey（渠道加上游模型名）排序。
- Chosen：用户选的渠道，它给满重试次数。
- Switch、Target：继续时要换渠道。Switch 表示从 Channel 和 Failed 之后开始；Target 是用户指名的 client key。
- ServedAt：非首选渠道（含高优先级机器节点离线时的临时递补，以及 `PrimaryUntil` 落在 `StickyTTL` 内即将让出首选位时的临时首选）最近一次在该分支成功服务时的尝试开始时间；稳态首选渠道服务或失败停止时清零。聚合渠道的内部来源 `InnerRoute` 复用同一套单层状态（`Channel`、`Failed`、`ServedAt`、`WarmAt`、`Calls`），跨运行粘性与缓存冷热与外层一致（仅公开的 `RoutePreview` 不暴露内部来源，且手动切换模式只作用于外层）。
- WarmAt：当前渠道（不论首选或非首选）最近一次在该分支成功服务时的尝试开始时间，仅用于判断跨运行缓存热度，不参与 `StartChain` 粘性与 `RoutePreview`；首选渠道仅在首次认领或距上次持久化满 `StickyTTL/2` 时刷新，失败停止时清零。

起点由纯函数 `StartChain(candidates, state, caller)` 算，必须满足这些规则：

- 自动模式的新 run 在上次成功服务的非首选渠道仍处于其有效缓存粘性窗口（StickyTTL）内且未记录失败名单时，继续留在那条渠道上（Sticky=true，并给出剩余窗口 StickyRemaining）；到期、关闭粘性、渠道已不可用或上次运行因失败停止时，静默回到候选列表顶开始，不报 `channel_unavailable`。
- 自己的 run（接管、重建）或这次继续对应的记录，从记录的渠道开始，带着失败名单；手动模式的 run 留在记录的渠道上。
- 为别的继续记下的换渠道意图，不算这次调用的。
- 换渠道从用尽的渠道之后开始，或落在 Target 指名的那条渠道上。指名的是用户的选择，用尽了也去，并把它从用尽名单里去掉。Target 不能提供该模型返回 `ErrUnknownChannel`，没有别的渠道可换返回 `ErrNoOtherChannel`。
- 记录的渠道已经不能服务（删除、停用、解绑）时，调用从头开始并报 `channel_unavailable`；没有别的候选就返回 `*ChannelGoneError`。
- 手动切走的渠道加入本次用尽名单，不自动切回。候选用尽时运行停止，点「继续」清空用尽名单，从头再选，保留渠道健康记录。
- 一次调用成功就清空失败名单。名单变了、这一行还不是这个 run 的、非首选渠道需要刷新 ServedAt，或回到健康首选渠道需要清零旧 ServedAt 时，把链写回这一行；换渠道和停下时也写。

渠道健康按 `(scope, 渠道 id|上游模型名)` 记在 `model_channel_failures`（个人渠道记在 `Owner(owner)` 名下互不干扰；系统部署渠道及聚合内部来源记在 `System` 作用域 `owner=''` 下跨用户与多实例共享）。用户切走时，本次调用有过一次尚未恢复的渠道故障才记；系统作用域渠道仅因渠道/上游自身故障（不含调用方个人余额耗尽、请求内容拒绝 400/内容过滤；调用方路由策略的 `FirstFrameTimeout` 红线超时记在调用方 `Owner(owner)` 作用域下）记入共享健康。聚合入口记住来源的失败，切换来源后不把上一个来源的失败算在新来源上。30 分钟内它在还有别的既没用尽也没被标记的渠道、且不是用户选的时，进入固定静默探活（`SuspectRetries`=1 次快速重试、共 2 个请求，内外层统一，期间不发普通 `run_retry`）。服务一次成功就按观测到的作用域清零 `failed_at` 并推进 `cleared_at` 水位。晚到的写不会让观察期倒退也不会复活已恢复记录：记失败要求严格晚于 `failed_at` 与 `cleared_at`，记成功只清除不晚于成功时刻的记录。

命令：

- `Switched(admit, target)`：换渠道继续要记下的链。当前渠道加入用尽名单，target 是 client key，空表示下一个。
- 链由 attempt 在自己的租约围栏下写；围栏被新 attempt 夺走时写入被拒，只记日志。继续在准入前记意图时还没有 attempt，不带围栏。

状态变化：

```mermaid
stateDiagram-v2
  [*] --> OnChannel: "StartChain：列表顶，或记录的渠道"
  OnChannel --> OnChannel: "同渠道重试，最多 10 次，带退避"
  OnChannel --> OnChannel: "调用成功，名单清空"
  OnChannel --> OnChannel: "重试用尽、渠道用不了或用户跳过：换下一条，名单加一条"
  OnChannel --> Stopped: "手动模式的渠道失败，或没有渠道可换"
  Stopped --> OnChannel: "用户换渠道继续"
```

**ModelListing（视图）**

ModelListing 是给模型列表用的查询，直接查 catalog 行和 channel 行，不单独存表。

- 只返回调用者自己（Owner 作用域）和 System 作用域的条目，不含 key。
- Available 只看静态条件：有没有已启用的绑定渠道。
- 发送位置此刻能不能用，由 RoutePreview 在查询时现算。

model 没有日志类聚合（D-model-10）。故障切换体现在 execution 的流里，用量归 usage。

#### 值对象

值对象是只看内容、不看身份的小类型，比如一个地址、一种格式。

| 值对象 | 内容与约束 |
|---|---|
| ChannelID / ModelID | 不透明的 ID。ModelID 在 app 边界上和 `kernel.ModelID` 直接互转。它们的字符串形式就是 UsageBegin 和 `egress.Attempt` 里的 ChannelID、CatalogModelID |
| Scope | `Owner(kernel.OwnerID)` 或 `System` |
| BaseURL | 规范化后的上游根地址，不含查询串 |
| Format | 固定的枚举，每个值对应 `model/data/protocol` 格式表里的一行。用 `ParseFormat` 解析 |
| FormatTraits | `{ImageURL bool}`，查纯表 `TraitsOf(f)` 得到。加一种格式只要加一行 |
| DialectParams | 渠道特有的键值对，各协议行按顶层键原样写进请求体 |
| Location | `{Kind server/browser/machine, MachineID}`，app 把它转成 `egress.Target.Location` |
| CredentialRef | `{Kind Sealed/Env, Ciphertext, Name}`，domain 不解读 |
| Binding | `{ChannelID, Owner}`，加密 key 时的 AEAD 附加数据。只能由 `Channel.CredBinding()` 得出 |
| KeyHint | key 的末 4 位 |
| ModelBinding | `{Channel, Upstream}`：某条渠道为某个目录模型服务，Upstream 是上游的模型名（D-model-23 改名而来） |
| Modality / Modalities | text、image、file；以及 `{In, Out}` |
| ThinkingSupport | `{Levels []kernel.ThinkingLevel, Default}` |
| Limits | `{ContextWindow, MaxOutput}` |
| FailureClass | 失败类别：Auth、RateLimited、Quota、Unavailable、BadRequest、ContextOverflow、ContentFiltered、Canceled、Interrupted |
| ChannelRef | 链上的一条渠道：`{ID, Upstream, Key, Name}`，Key 和 Name 是旧前端认的 client key 和名字。HealthKey 是 `ID\|Upstream`，用尽名单和渠道健康都按它记 |
| Failure / Chain / Decision | `Decide` 的输入和输出。Failure 是一次失败自己说的：类别、`Setup`（不会因重试变好的设置故障）、`Local`、`LinkRefused`、`Skipped`（用户跳过）、`Infra`（本部署自己的存储故障）、`Path`（发送位置的故障）。Chain 是调用在渠道上的位置：已连续失败次数、重试预算、是否手动模式、有没有可去的下一条。Decision 是结论，见 `Decide` |
| FallbackReason / StopKind | 离开渠道的原因（`retries_exhausted`、`skipped`、`decrypt_failed`、`model_create_failed`、`channel_unavailable`、`credits_exhausted`、`private_network`、`machine_unavailable`）和 run 停在渠道上的方式（`channel_failed`、`all_channels_failed`），旧前端的 `provider_fallback`、`run_stopped` 按这些名字显示 |
| Readiness | `{Ready, Reason, Skip}`：发送位置是否就绪，不就绪时 Skip 是跳过原因（空按 not_ready）。由 app 收集后按值传入 |
| Candidate | 一个候选渠道：`{Channel, Upstream, Key, Name, BaseURL, Endpoint, Format, Params, Location, Cred, Binding, Thinking, Family, InlineImages}`。Key、Name 是旧前端认的 client key 和名字，只用来告诉前端换了哪条渠道（D-i-8）；usage 和 capture 仍只用 ID，因为名字能改（D-model-17） |
| Skipped / Hop | 被跳过的渠道：`{Channel, Reason}`，Reason 是 disabled、deleted、scope、not_ready、missing、no_key、unsupported_format、machine_unavailable、client_executor_unavailable 之一。Hop 是尝试顺序里的一个绑定，不论能不能用，RoutePreview 按它列出全部 |

#### 事件

- `ChannelCreated`、`ChannelUpdated`、`ChannelKeyRotated`、`ChannelStateChanged`、`ChannelDeleted`：内容是 ChannelID、Scope、version，不含 key。
- `CatalogModelChanged`：内容是 ModelID、Scope、version。
- `BindingFormatsChecked`：内容是 ChannelID 和绑定显式选的格式子集；保存目录模型时，渠道还要列着这些格式。

这些都只是领域内部的事件。目前没人需要读，所以不对外发布成事实（供别的上下文读的记录）（D-model-app-9）。

调用内的重试和换渠道不是领域事件：调用经 `CallSpec.Notices` 告诉调用方每次重试（`Retried`）和每次换渠道（`Switched`）（D-i-8）。同一轮里上一次尝试已经显示过内容、又开始新尝试时，loop 发原生事件 `round_reset`，旧兼容层翻成 `round_discard`（D-i-3）。

#### 领域服务（纯函数）

这些函数只算结果，不读库、不发请求。

- **`ResolveThinking(want, t)`**：算出实际发给模型的思考级别，不报错（M60，取代 D-int-35 的 CheckThinking；同旧系统 `Level.Within`）。want 为空取 Default；在级别表上就是它自己；否则取最近的标准级别（平局取较强的，会思考的级别不落到 off）；没有级别表或附近没有可取的级别时为空，即不发；want 是 auto 时原样保留，由各协议的编码决定：有自动模式的家族发对应参数，其余不发。每次解析只算一次。
- **`ResolveOrdered(m, chans, order, system, ready, owner, want)`**：算出候选渠道、尝试顺序和跳过的渠道（`ResolveCandidates` 是不带渠道顺序和系统绑定的简写）。
  - 先调 ResolveThinking。
  - 绑定按 owner 的全局渠道顺序排，部署渠道的系统绑定按放置位置插进去。列表顶是用户的第一选择，每条链都从这里开始（`StartChain`）；没有“固定的渠道排第一”，也不按个数截断。
  - 已停用、已删除、缺失、作用域不符、没有 key、格式还调不了、发送位置未就绪的渠道跳过，原因记在 Skipped 里；每个绑定不论能不能用都记进 Hops。
  - 一个绑定都没有时返回 `ErrNoCandidate`；有绑定但全被跳过时返回 `*NoReadyError`（`errors.Is` 认作 `ErrNoReadyCandidate`，带 Skipped 和 Hops）。
  - RoutePreview 和 Bind 用的是同一个函数（D-model-4）。
- **`ClassifyHTTP(status, retryAfter, body, notSent)`**：把一次 HTTP 失败归类。
  - notSent 为真（请求根本没发出去）或 status=0 时，归 Interrupted。
  - 否则先看 body 里的错误码与明确短语，再看状态码：401/403 归 Auth，402 归 Quota，408、5xx 和 529 归 Unavailable，429 归 RateLimited，其余 4xx 归 BadRequest（D-model-26）。
- **`Decide(Failure, Chain)`**：一次模型调用失败之后唯一的判断（D-i-1、D-i-2 及其修订），结论四选一：
  - End：结束调用。用户停止（Canceled）、请求在任何往返之前就失败（`Local`）、上下文超长（ContextOverflow，由 run 压缩上下文来答，不重试、不计次、不记渠道失败，D-c28-2）。
  - Retry：同渠道再来。瞬态失败（RateLimited、Unavailable、Interrupted）在热缓存或无健康替代时享完整预算，在冷启动（`Cold=true`）或探活（`Probing=true`）下静默快速重试；上游拒绝类（Auth、Quota、BadRequest、ContentFiltered，排除 `Path`/`Infra`）一律按总连续次数收口至 `FastRetries=2` 次静默重试（`Decision.Quiet=true`），既保留中转站单上游透传与偶发 400 的恢复能力，又避免确定性拒绝长时间阻塞。上游拉不到图片链接（`LinkRefused`）的重试照常改发内联图片。
  - Switch：放弃这条渠道，换下一条。重试用尽、设置故障（key 解不开、客户端建不起来、余额用完、地址被拒）、自动慢首字切走或用户跳过时发生；只有渠道自身故障才进观察期（`Blame`）。单纯慢首字、用户取消、发送位置和部署存储故障都不算。发送位置的故障（`Path`，例如用户的电脑发不出）在未指定目标时放弃同一位置发送的所有渠道（`SentFrom`），谁都不怪。
  - Stop：放弃这条渠道，run 停在它上面。放弃了却没有下一条可去（`all_channels_failed`），或手动切换的用户没发话、渠道就失败了（`channel_failed`）。
  - 本部署自己的存储故障（`Infra`）只重试，不放弃也不怪渠道；重试用完就结束调用。
- **`StartChain(candidates, state, caller)`**：一次调用从哪条渠道开始、带着哪些用尽的渠道，规则见 RouteState。
- **`RetryPolicy.Budget(probing, cold)` 与 `Backoff(n)`**：每条渠道最多重试 `MaxRetries`=10 次（共 11 个请求）；观察期内被标记的渠道，在还有既没用尽也没被标记的渠道、且不是用户选的时进入固定静默探活（`Probing=true`），只给 `min(SuspectRetries=1, MaxRetries)` 次快速重试（不可调）；未进入探活、无活跃缓存热度、非手动且非用户选、同时存在健康替代的渠道进入冷启动（`Cold=true`），只给 `min(FastRetries=2, MaxRetries)` 次静默快速重试（不可调）。退避从 500ms 起翻倍到 32s 封顶，再加最多四分之一的抖动，十次大约两分半。
- **`NextFrom(candidates, at, spent)`**：从列表顶找第一条不是 at 也没用尽的渠道，没有返回 -1。
- **`MayReleaseKey(c, sendFrom)`**：只有实际发送位置等于渠道配置的 Location 时，才放出 key。
- **`InlineImage(publicURL, formatImageURL)`**：两个参数任一为 false 就返回 true，表示图片要内联进请求（D-model-16、D-model-27）。
- **`CanBind(model, channel)`**：两边的 Scope 完全相同时为真。

#### 错误

| 错误 | 含义 |
|---|---|
| `ErrInvalidBaseURL` | BaseURL 不是绝对 http(s) 地址 |
| `ErrInvalidFormat` | Format 为空或不认识 |
| `ErrUnsupportedFormat` | 用了协议层没有登记的格式 |
| `ErrMachineRequired` | server 或 browser 带了 MachineID（machine 不带是未选电脑，D-imp-2） |
| `ErrSystemLocation` | System 渠道的 Location 不是 server |
| `ErrEnvKeyScope` | Env key 用在了非 System 渠道上 |
| `ErrChannelDeleted` | 修改已删除的渠道 |
| `ErrScopeMismatch` | 跨作用域绑定 |
| `ErrDuplicateBinding` / `ErrBindingNotFound` / `ErrBadOrder` | 绑定列表的操作违反规则 |
| `ErrInvalidCapabilities` | 输入输出类型、思考级别或窗口不合法 |
| `ErrNoCandidate` / `ErrNoReadyCandidate` | 没有绑定，或候选全被跳过（后者是 `*NoReadyError`，带 Skipped 和 Hops） |
| `ErrUnknownChannel` / `ErrNoOtherChannel` | 换渠道指名的服务商不能提供这个模型 / 没有别的渠道可换 |
| `*ChannelGoneError` | 分支记录的渠道已经不能服务，又没有别的候选 |

聚合部署渠道以一个公开 ID 参与用户路由。选到它后，`model/app` 在部署来源中再执行一层排序、重试和切换。用户排序、手动开关和余额归公开入口，每个实际请求沿用已有凭据、出网和用量路径。配置示例见 [聚合渠道实现方案](../aggregate-channel-plan.md#9-部署配置示例)。

### 用例（model/app）

每个用例是一个类型，它依赖的东西都从构造函数传进来。下表“类型”一栏里，command 会改数据，query 只读。

| 名称 | 类型 | 输入 | 输出 | 端口 |
|---|---|---|---|---|
| CreateChannel | command | Scope、Name、BaseURL、Format、Params、Location、Key{Plain 或 EnvName} | ChannelView（不含密文） | CredentialSealer, ChannelRepo |
| UpdateChannel | command | Scope、ID、Version、可选 Endpoint、可选 Location | ChannelView | ChannelRepo |
| RotateChannelKey | command | Scope、ID、Version、Key | ChannelView（新的 KeyHint） | CredentialSealer, ChannelRepo |
| SetChannelEnabled | command | Scope、ID、Version、Enabled | ChannelView | ChannelRepo |
| DeleteChannel | command | Scope、ID、Version | 无（幂等） | ChannelRepo |
| ListChannels | query | Scope | []ChannelView | ChannelRepo |
| CheckKeyring | query | ctx | KeyringReport{Checked, Unreadable} | ChannelRepo, CredentialSource |
| Probe | query | Owner、ProbeTarget（已保存渠道 Scope+ID，可带覆盖用的 key；或草稿 BaseURL、Formats、Endpoints、Location、Key） | ProbeResult{Auth, Error, Models, ModelsError, Balance} | ChannelRepo, CredentialSource, ChannelReader（model/data/probe，经 egress.Sender） |
| Balance | query | Owner、ProbeTarget | ChannelBalance 或 ErrNoBalance / *ProbeError | 同 Probe |
| CreateCatalogModel | command | Scope、Name、Modalities、Thinking、Limits | ModelView | CatalogRepo |
| UpdateCatalogCapabilities | command | Scope、ID、Version、Modalities、Thinking、Limits | ModelView | CatalogRepo |
| BindChannel | command | Scope、ModelID、Version、Channel、Upstream | ModelView | CatalogRepo, ChannelRepo |
| UnbindChannel | command | Scope、ModelID、Version、Channel | ModelView | CatalogRepo |
| ReorderBindings | command | Scope、ModelID、Version、Order | ModelView | CatalogRepo |
| DeleteCatalogModel | command | Scope、ID、Version | 无（幂等） | CatalogRepo |
| ListModels | query | Owner | []ModelEntry | ListingQuery |
| GetCapabilities | query | owner、`kernel.ModelID` | Capabilities | CatalogRepo |
| RoutePreview | query | Owner、ModelID、Thinking | Preview{Candidates, Skipped, Hops, Thinking}，列表从顶开始，也就是一次调用的起点 | RouteSource, egress.Sender |
| Bind | stream | CallSpec | Bound{Model, Failover, Release}，或 `*CallError` | RouteSource, RouteRepo, egress.Sender, ChatModels, CredentialSource, Images, UsageLog |
| SwitchNow | command | Owner、Branch、Model、from、to（client key，可空） | 无 | RouteSource, RouteRepo |
| Continue | command | Owner、Branch、admit key、是否换渠道、target | 无 | RouteRepo |
| WatchSwitches | stream | ctx | 无（订阅别的进程发来的 SwitchNow，直到 ctx 结束） | RouteRepo |

下面几个用例需要分步说明。

**CreateChannel（新建渠道）**：整个创建只保存一次，不会出现“渠道建了但还没 key”的中间状态（D-model-24）。步骤：

1. app 先生成 ChannelID，拼出 Binding。
2. 用 Seal 加密 key，得到 CredentialRef。
3. 调 `NewChannel`。
4. 以 version=0 插入。

**CheckKeyring（检查密钥能否解开）**：分批 Resolve 所有 Sealed 行，只看能不能解开。解出的明文立刻丢掉，不改写任何行。Unreadable 不为空时返回 `ErrKeyringMismatch`；host.Assemble 只把报告记进日志，照常启动，解不开的渠道在调用时单独失败（D-r4b-8，修订 D-int-47）。

**Probe（读一个渠道的模型列表、Key 和余额，旧 main #161）**：这条路径不经过 eino，也不记用量（D-model-app-29）。

- 已保存的渠道和草稿走同一条路，只是 key 的来源不同：已保存的用请求里给的 key，没给就 `Resolve` 库里的；草稿用表单里的 key，不落库、不经过 Resolve（D-model-app-11、D-cred-12）。草稿按新建渠道的规则校验地址、格式、端点和电脑归属。停用的渠道照样能读，只有删除的算不存在。
- 断言 `MayReleaseKey` 后交给 ChannelReader。它按知名渠道（`domain.MatchPreset`，按 base URL 的 host 匹配）或第一个格式选读法，列表、check、余额三个请求并行，每个都经 `egress.Sender.Send` 从渠道的发送位置发出，key 只放 `egress.Auth`，Caller 为 nil。总超时 15s，响应体上限 16MiB。
- 失败只回传固定的类别（`ClassifyProbe`：auth、network、region、quota、http）和状态码，不回传上游原文；Key 是否可用由 `JudgeProbe` 从带 key 的请求里判断。没有 key 也读列表（公开列表、本地服务）。
- 渠道公共头（`channelHeader`）由 model/app 加在它组装的每个上游请求上：Probe 的非公开读取和 Bind 的每次尝试。它先设 `User-Agent: Mochy`（覆盖各行 SDK 自己的 UA），再加知名渠道专用的请求头（`Preset.RequestHeaders(siteURL)`，例如 OpenRouter 的 HTTP-Referer 和 X-OpenRouter-Title）。egress 不认识渠道，不动。siteURL 由 `WithSiteURL` 传入，来自 cmd/server 的 `--site-url` / `MOCHY_SITE_URL`（没设时沿用旧名 `OIDC_FRONTEND_URL`、部署文件的 `auth.frontend_url`）；桌面版不设，不发 Referer。
- 新系统的 `/channels/{id}/remote-models` 用 Probe 的模型列表，列表读失败时回 502 `upstream_<kind>`。

**Bind（交出可调用的模型）**：分三段。

1. **Bind 本身**：
   - Load 路由输入（目录模型、owner 的渠道顺序、渠道、分支的链、手动切换开关、渠道健康），做 ResolveThinking。
   - 每个不同的 Location 调一次 Ready，再做 ResolveOrdered。
   - 用 `StartChain` 定起点和带着的用尽名单；分支记录的渠道已经不能服务时，从头开始并告诉调用方 `channel_unavailable`。
   - 组出 Bound：Model 是当前候选的包装器，Failover 是交给 agent 的 `ModelFailoverConfig`，它们和 Release 共用同一条链；Release 让 SwitchNow 不再找到这次调用。
   - Bind 的错误是 `*CallError`：`no_model_channel`（没有绑定或候选全被跳过）、`unknown_channel` 或 `no_other_channel`（继续时的换渠道起不来）、`unavailable`（分支的渠道没了、又没有别的可调）；存储错误照原样返回。思考级别不再报错（M60）。
2. **每个 round**（一次模型调用）：第一个 round 沿用 Bind 算出的结果，之后每个 round 重新算，把上一轮的链带进去。这样刚被管理员停用的渠道马上生效（D-model-app-28）。每试一个候选，依次做：
   - 生成 RequestID。
   - Resolve 出 key，并断言 MayReleaseKey。
   - 用 Slot 得到 key 放的位置（凭据槽）和附加请求头。
   - 调 usage 的 `Begin` 先开一条用量记录，部署渠道在这里按余额准入。Begin 失败都不发送，按三类判定（D-mp47-5，修订 D-model-app-24）：租约失效、冲突以错误结束；余额用完（`ErrCreditsExhausted`）放弃这条渠道，原因 credits_exhausted；其他存储错误按可重试失败交给 `Decide`，不放弃渠道、不记健康。
   - 按 InlineImage 的结果，把图片换成内联数据或签名 URL。
   - 组装 `egress.RoundTripper`，调 `ChatModels.New`，然后调用模型。
   - 正常结束时调 Finish，并让链记下这次成功：清空用尽名单，忘掉观察期，链变了或这一行还不是这个 run 的就写回。
   - 失败时先分类，再调 Finish，再交给 `Decide`；Stop 的结论带着 `CallStop{Kind, Channel, At}` 放进 `CallError.Stop`。
3. **ShouldFailover 与 GetFailoverModel**（交给 agent 的两个回调：要不要换、换成谁）：两个都只跟着 `Decide` 的结论，不再各自判断（D-i-1）。
   - Retry 和 Switch 时 ShouldFailover 为真；End 和 Stop 时调用以错误结束。
   - GetFailoverModel：Retry 返回同一个候选，退避在候选自己的下一步里等；Switch 返回目的地的候选，告诉调用方换了渠道，并把链写回。
   - 不设 eino 的 ModelRetryConfig，failover 的次数上限放到 `1<<16`：用户能换回已经用尽的渠道，渠道个数界不住一条链，链由 `Decide` 结束。
   - 用户在退避等待中或请求挂着时点“立即切换”，按用户跳过处理，立刻放弃这条渠道。

**部署渠道（官方渠道，D-mp47-1、D-mp47-2）**：部署方用自己的 key 提供的渠道，只有一份，`SystemChannels` 启动时从配置读、只放内存。

- 渠道 id 和 client key 都是 `managed:` 加配置 id。用户的渠道不能占用这个 key。
- 它按目录模型的 client key 服务配置里列出的模型，同一个模型可以列两次（两个上游 id，各自的单价）。路由时 `resolve` 把它们作为系统绑定交给 `ResolveWithGroups`，`CatalogModel.TryOrder` 先按全局渠道顺序排好用户渠道和部署渠道（未放置的部署渠道排在最后），模型启用了自定义优先级时再按优先级列表把列出的渠道（含用户渠道与部署渠道）提前，其余按全局顺序接在后面。
- 每个用户关于它只存放置位置（`model_channel_order`，渠道 id 就是 key）和余额（usage 的 `usage_balances`）。重排没列出它就变成未放置，重置渠道清掉它的位置。
- 每次尝试的 `UsageBegin` 带上它的单价，有余额时带 `Metered{Grant}`；渠道配了 `user_id_field` 时，请求体第一个字段写入用户的稳定哈希（D-mp47-6）。
- `Settings.OfficialChannels` 列出它们：label、模型、放置位置、发放额。余额是 usage 的，兼容层的列表对有余额的渠道调 usage 的 `Balance`（读时发放，读失败整个列表报错）。
- 默认 provider 和默认目录仍按用户物化，用户能改它们。

**SwitchNow 与 Continue（换渠道的两个入口，D-i-6、D-i-7、D-ifu-1）**：

- `SwitchNow(owner, branch, model, from, to)`：打断这个分支上调用的重试等待和挂着的请求，立刻放弃当前渠道，去 client key 为 to 的渠道，to 为空就去下一条。from 是用户看到调用所在的渠道的 client key；调用已经不在它上面就丢弃请求，from 为空对任何渠道都算。调用在本进程就直接打断；在别的进程就经 store 的 Hint `model.switch` 送过去，每个进程的 `WatchSwitches` 收下，Hint 只带渠道 id。Hint 丢了只是少了催促，重试照常进行。to 不能提供该模型返回 `ErrUnknownChannel`。
- `ContinueIn(tx, owner, branch, admit, switchChannel, target)`：在取得分支运行名额的准入事务中，把意图记进分支的链。手动模式的普通继续把链标成用户选的；换渠道继续把当前渠道加入用尽名单，记下目标。意图按准入键认领：只有用这个键准入的 run 会采用它，同一个键再来一次什么都不改。自动模式且不换渠道的继续什么也不记，从列表顶开始。此时还没有 attempt，写入不带围栏。

run 结束时 model 没有要清理的东西：链留在 `model_routes` 里，给下一个 run 或手动继续接着用。分支过了保留期、物理清除时，同一事务按分支批量删除对应的 model_routes。

### 端口与契约

端口是 app 用接口写下的“我需要什么”，或者对外交出的类型。下面代码里的注释就是每个接口的约定（契约），实现方必须遵守。

代码分五组：model 自己的数据、凭据接缝、线上协议、其他上下文、对外发布。

```go
package app

// ---- 自有数据端口（model/data/sql 实现） ----

// Get 只返回作用域严格等于 scope 的行，其他情况返回 ErrNotFound，不泄露其他 owner 的数据。
// GetVisible 返回 Owner(owner) 或 System 作用域的行。
// Save：version=0 时插入，否则按 version CAS，失败返回 ErrConflict。Deleted 状态的渠道按 version 删行。
// SealedKeys 只给 CheckKeyring 用，每批一个短 Read。
type ChannelRepo interface {
	Get(ctx context.Context, scope domain.Scope, id domain.ChannelID) (*domain.Channel, error)
	GetVisible(ctx context.Context, owner kernel.OwnerID, id domain.ChannelID) (*domain.Channel, error)
	List(ctx context.Context, scope domain.Scope) ([]domain.Channel, error)
	SealedKeys(ctx context.Context) iter.Seq2[SealedKey, error]
	Save(ctx context.Context, c *domain.Channel) error
}

type SealedKey struct {
	Binding domain.Binding
	Ref     domain.CredentialRef
}

// 作用域语义同 ChannelRepo。绑定列表按下标顺序整体保存。
// Delete：行不存在时返回成功，version 不符时返回 ErrConflict。
type CatalogRepo interface {
	Get(ctx context.Context, scope domain.Scope, id domain.ModelID) (*domain.CatalogModel, error)
	GetVisible(ctx context.Context, owner kernel.OwnerID, id domain.ModelID) (*domain.CatalogModel, error)
	Save(ctx context.Context, m *domain.CatalogModel) error
	Delete(ctx context.Context, scope domain.Scope, id domain.ModelID, version int) error
}

// 在一次 store.DB.Read 里读出一致的快照。缺失的渠道不放进 map，由 domain 记为跳过。
// branch 为零，或这个分支没有记录时 Route 为 nil。Failures 是 owner 用尽的渠道，按 HealthKey 记失败时间，
// 不做过滤。owner 看不到的模型返回 ErrNotFound。Bind 每个 round 调用一次。
type RouteSource interface {
	Load(ctx context.Context, owner kernel.OwnerID, model domain.ModelID, branch kernel.BranchID) (RouteInputs, error)
}

// Order 是 owner 的全局渠道顺序，Manual 是 owner 的手动切换开关。
type RouteInputs struct {
	Model    *domain.CatalogModel
	Order    []domain.ChannelID
	Channels map[domain.ChannelID]*domain.Channel
	Route    *domain.RouteState
	Manual   bool
	Failures map[string]time.Time
}

// 分支的渠道链和渠道健康。Route 读分支的链（没有为 nil）和 owner 的手动切换开关。
// SaveRoute 整行覆盖。attempt 带自己的租约围栏写：新 attempt 已夺走分支的写者钥匙时返回
// store.ErrLeaseLost 且不改任何东西；lease 为 nil 表示不带围栏，给还没有 attempt 的继续记意图用。
// MarkFailed 按作用域把渠道在 at 时用尽记一次（个人渠道按 Owner，系统部署渠道与聚合来源按 System 跨用户共享），
// 已有记录时留较晚的时间；MarkServed 删掉该作用域内不晚于 at 的失败记录。
// 所以晚到的写不会让观察期倒退或被清掉。渠道健康按渠道作用域记，不按分支，所以不带围栏。
// PublishSwitch 把立即切换作为提交的 Hint 送给 store 的每个进程（包括本进程），可能丢、重复或晚到；
// Switches 收这些 Hint 直到 ctx 结束，返回前已经订阅。
type RouteRepo interface {
	Route(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID) (*domain.RouteState, bool, error)
	SaveRoute(ctx context.Context, owner kernel.OwnerID, branch kernel.BranchID, s domain.RouteState,
		lease *kernel.LeaseRef) error
	MarkFailed(ctx context.Context, scope domain.Scope, key string, at time.Time) error
	MarkServed(ctx context.Context, scope domain.Scope, key string, at time.Time) error
	PublishSwitch(ctx context.Context, s SwitchHint) error
	Switches(ctx context.Context) <-chan SwitchHint
}

// From 是用户看到调用所在渠道（空表示任何），To 是要去的渠道（空表示下一条）。
// 只带渠道 id，不带 client key，Hint 因此有界。
type SwitchHint struct {
	Branch   kernel.BranchID
	From, To domain.ChannelID
}

// 一次查询，只含 Owner(owner) 和 System 的条目，不含 key。读已提交，不缓存。
type ListingQuery interface {
	Models(ctx context.Context, owner kernel.OwnerID) ([]ModelEntry, error)
}

// ---- 凭据 seam（签名逐字照 seams 节，host 写编译期断言） ----

// Binding 作为 AEAD 附加数据，不符时解密失败。每次调用都重新解析，不缓存。
// 明文只经 egress.Auth.Value 发出。ref.Kind 未知时返回 ErrUnsupportedRef。
type CredentialSource interface {
	Resolve(ctx context.Context, b domain.Binding, ref domain.CredentialRef) (kernel.Secret, error)
}

// 返回带 KeyID 的 Sealed 类 ref，加密密钥是 HKDF-SHA256 派生的 channel-cred 子密钥。
type CredentialSealer interface {
	Seal(ctx context.Context, b domain.Binding, plaintext kernel.Secret) (domain.CredentialRef, error)
}

// ---- 线上协议（model/data/protocol 实现） ----

// New 每次调用都新建客户端：SDK 重试为 0，key 为 egress.PlaceholderKey，Transport 为 rt。
// 调用前剥掉 origin 不等于 cfg.Origin 的 Extra 条目，并在输出上登记 origin。
// Slot 是纯表：五种格式都只给 Header 槽。
// 模型列表不在这里读，由 Probe 经 ChannelReader 读（旧 main #161）。
// 所有方法无状态，可以并发调用。
type ChatModels interface {
	New(ctx context.Context, f domain.Format, cfg ModelConfig, rt http.RoundTripper) (einomodel.ToolCallingChatModel, error)
	Slot(f domain.Format, loc egress.Location) (egress.AuthSlot, http.Header)
}

// ---- 渠道读取（model/data/probe 实现，旧 main #161） ----

// Probe 读模型列表、check 和余额；Balance 只读余额，渠道不报余额时返回
// domain.ErrNoBalance，读失败返回 *domain.ProbeError。请求都经 egress.Sender
// 从 c.Target 发出，key 只放 egress.Auth，每个请求都带 c.Header。
type ChannelReader interface {
	Probe(ctx context.Context, c ProbeChannel) domain.ProbeResult
	Balance(ctx context.Context, c ProbeChannel) (*domain.ChannelBalance, error)
}

type ModelConfig struct {
	BaseURL, Upstream string
	Params            domain.DialectParams
	Thinking          kernel.ThinkingLevel
	Origin            string
}

// ---- 其他上下文（host 写薄适配） ----

// usage：Begin 在同一 Tx 内校验 Lease 后写 open 行。租约失效或为零时返回 ErrLeaseLost。
// Begin 按 RequestID 幂等，必须在 RoundTrip 之前提交。
// Finish 不带租约，按 RequestID 幂等。f 为 nil 表示成功。
type UsageRecorder interface {
	Begin(ctx context.Context, b UsageBegin) error
	Finish(ctx context.Context, id kernel.RequestID, u Usage, f *Failure) error
}

type UsageBegin struct {
	RequestID               kernel.RequestID
	Lease                   kernel.LeaseRef
	Owner                   kernel.OwnerID
	Tree                    kernel.TreeID
	Branch                  kernel.BranchID
	Run, Root, Parent       kernel.RunID
	CatalogModelID, ChannelID string
	Purpose, Upstream       string
}

type Usage struct{ Input, Output, CacheRead, CacheWrite, Reasoning int }

type Failure struct {
	Class   domain.FailureClass
	Status  int
	Message string
}

// files：按 owner 校验，key 不属于 owner 时返回 ErrNotFound。签名 URL 的 TTL 必须覆盖一次请求。
type Images interface {
	Read(ctx context.Context, owner kernel.OwnerID, key string) (data []byte, mime string, err error)
	SignedURL(ctx context.Context, owner kernel.OwnerID, key string, ttl time.Duration) (string, error)
}

// egress.Sender 直接使用 seam 类型，不在这里重新声明。
// 它保证至多一次发送、MaybeSent 可靠、Auth 是唯一的明文载体、Attempt 不出本端。
// machine 和 browser 位置的 owner 校验由 egress 负责（D-model-app-13）。

// ---- 对外发布 ----

// Lease 必须非零，零值由 usage Begin 的 fence 校验拒绝（D-model-app-25）。
type CallSpec struct {
	Owner             kernel.OwnerID
	Tree              kernel.TreeID
	Branch            kernel.BranchID
	Run, Root, Parent kernel.RunID
	RunExec           kernel.ExecID
	Lease             kernel.LeaseRef
	Purpose           string
	Model             kernel.ModelID
	Thinking          kernel.ThinkingLevel
}

// 只供一个 attempt 的 ChatModelAgent 顺序使用。
type Bound struct {
	Model    einomodel.ToolCallingChatModel
	Failover *adk.ModelFailoverConfig[*schema.Message]
}

type Capabilities struct {
	In, Out                  []domain.Modality
	ContextWindow, MaxOutput int
	Thinking                 struct {
		Levels  []kernel.ThinkingLevel
		Default kernel.ThinkingLevel
	}
}
```

### 入口

**model/httpapi（HTTP 接口）**

- 用户接口：`/channels`、`/catalog`（含 bind、unbind、reorder）、`/models`、`/models/{id}/route-preview`、`/models/{id}/capabilities`、`/channels/{id}/remote-models`（Probe 的模型列表）。Scope 固定为 `Owner(principal)`，也就是当前登录的用户。
- 管理员接口：`/admin/channels`、`/admin/catalog`、`/admin/keyring-check`。这组路由要过 `identity.RequireAdmin`，Scope 为 System。
- 错误映射：domain 的错误映射成 400、404、409。`ErrUnsupportedFormat` 映射成 400。认证走 identity/httpmw。

**进程内入口**：run 的 loop（`run/app/loop`）直接调 `app.Bind`（D-r3-8），每个 attempt 调一次，把结果放进 `ChatModelAgent{Model, ModelFailoverConfig}`（D-int-65）。`GetCapabilities` 只由 host 转给 agent 的 `ModelCatalog.Caps`。

**换渠道入口**：立即切换调 `Router.SwitchNow`，继续时由 run 在准入事务内调 `Router.ContinueIn`，准入失败不改渠道；host/wire 的 loops 起 `Router.WatchSwitches`，收别的进程发来的立即切换。run 结束时 model 不再有事务里的清理（原来的 RunEndTx 随 RunPin 一起删除）。

**启动**：host.Assemble 组装 `NewCredentials`，调 `protocol.RegisterExtras`，再调一次 `CheckKeyring`。

**回放**：用例入口不变。

- `Stack.Seed` 按录制里的 ID 复制渠道、目录和绑定行，key 列置空。
- `AssembleReplay` 注入 credzero，Sender 用录制的数据作答。

### 数据适配器

- **model/data/sql**：实现全部仓储和查询端口，包括分支的渠道链和渠道健康（`model_routes`、`model_channel_failures`）以及立即切换的 Hint。
  - 只用 `store.InTx/Read`、`ExpectOne`（做 version CAS）和 `store.Pick`。迁移脚本按数据库引擎分目录。
  - 改写一个用户整组行的写入（重置默认、重排渠道和模型、新模型取位置）先在 PG 上 upsert 该用户的 `model_settings` 行，把它当行锁，同一用户的这些写入排队；SQLite 单写者本来就排队（D-r4b-5）。
  - 一份代码同时支持 PG 和 SQLite。测试用 `storetest/matrix.Run` 在两个引擎上各跑一遍，没配 PG 的 DSN 时跳过（D-model-app-18、D-store-1）。
- **model/data/protocol**：按 Format 选一行客户端（Chat Completions 系、OpenRouter 建在官方 openai-go 的 chat completions 服务上，Responses 建在它的 responses 服务上，Anthropic 建在官方 anthropic-sdk-go 的 message 服务上，Gemini 只用 genai 的类型、自己收发），外面套一层 origin 包装。Slot、列表请求和列表解析都是静态表。还导出 `RegisterExtras`。
  - golden 测试保证：同样的输入产出逐字节相同的请求；对话历史追加内容时，只有请求末尾的字节变化。
  - 升级 eino 版本必须先通过这组测试（D-int-60）。
- **model/data/credsealed**：用 AES-GCM 加密 key，Binding 编码成附加数据。负责 Seal，以及 Sealed 类 ref 的 Resolve。
- **model/data/credenv**：每次调用都 `os.LookupEnv`，不缓存。变量缺失时，返回的错误里不带变量值。
- **model/data/credzero**：不管输入什么都返回零值 Secret，只用于回放。

`app.NewCredentials(sealed, env, sealer)` 按 ref.Kind 把请求转给对应的提供方。凭据是每条渠道各自的设置，Env 和 Sealed 可以在同一个部署里同时存在，所以它不算“按部署二选一”的部署轴（D-model-app-6）。

### 包与允许的 import

| 包 | 允许 import |
|---|---|
| model/domain | stdlib、kernel、纯语言包 |
| model/app | model/domain、kernel、egress、store（只用 Tx）、msg、eino 的 components/model、schema、adk、stdlib；不 import llm |
| model/data/sql | model/domain、model/app、kernel、store |
| model/data/protocol | model/domain、model/app、kernel、egress、msg/wire、eino 的 components/model 和 schema、genai（只用类型）、openai-go（根包）、anthropic-sdk-go |
| model/data/credsealed | model/domain、model/app、kernel、stdlib crypto |
| model/data/credenv | model/domain、model/app、kernel、stdlib os |
| model/data/credzero | model/domain、model/app、kernel |
| model/httpapi | model/app、model/domain（只用于错误映射）、kernel、identity、stdlib net/http |

### 决策点

每行是一个设计决定：问题是什么、考虑过哪些做法、最后选了哪个、为什么。

| ID | 问题 | 选项 | 选择与原因 |
|---|---|---|---|
| D-model-1 | 绑定做成独立聚合，还是目录模型里的列表 | 独立聚合 / 目录内有序列表 | 有序列表。“按优先级排序”和“渠道不重复”是同一条规则，只能由一个聚合守住 |
| D-model-3 | 什么时候允许在一次调用里换渠道 | 任何失败都换 / 吐出内容前才换 / 吐出后也换并让读输出的一方重置 | **被 D-i-3 取代**，吐出内容后也重试和换渠道，上一次尝试显示过内容就先发 `round_reset`。原选择：只在吐出内容前换。吐出后再换，读输出的一方会看到重复或拼接的内容 |
| D-model-4 | 过滤未就绪的渠道放在哪 | app 先过滤 / 作为值交给 domain | 作为值交给 domain。这样 RoutePreview 和真实调用的结果一致 |
| D-model-5（被 M60 修订） | 思考级别不受支持时怎么办 | 报错 / 降到最近的级别 | 取最近的级别，没有相近的就不发（M60，同旧系统；D-int-35 的报错被取代） |
| D-model-6 | “固定”是什么意思 | 每次从第一优先级开始 / 固定到 run 结束 / 超时（TTL）后回退 | **被 D-i-4 取代**，RunPin 已删，渠道链按 `(owner, branch)` 记在 `model_routes`，自动模式的新 run 总从列表顶开始。原选择：以 `(Run, Model)` 为键固定到 run 结束，Switch 用 from 加 CAS。这样 prompt 缓存能命中，接管的新进程也读到同一个固定 |
| D-model-7 | System 渠道的发送位置和 env key 要不要限制 | 不限 / 限制 | 限制：System 只能用 server，Env key 只能用于 System。运营方的 key 不能落到用户手里 |
| D-model-8 | fallback 配置包含什么 | 含跨模型降级链 / 只含 SwitchOn 和 MaxCandidates | 只含这两项。换模型会改变上下文窗口和思考的含义（YAGNI：现在用不到就不做） |
| D-model-9 | 哪些失败类别永远不换渠道 | 完全由策略配置 / domain 写死排除 | **被 D-i-2 取代**，`Decide` 对除取消、超长、本地失败以外的失败都重试，用尽再换，没有策略可配。原选择：domain 写死排除 ContextOverflow、BadRequest、ContentFiltered、Canceled。换渠道对这四类没用 |
| D-model-10 | 要不要日志或单独的视图 | 记日志 / 不需要 | 不需要。列表视图就是对聚合的查询 |
| D-model-11 | 删除渠道时要不要连带删 | 同一事务里连带删 / 解析时跳过 | 解析时跳过，避免一次写多个聚合 |
| D-model-12（部分被 D-mp47-2 修订） | Owner 模型能不能绑 System 渠道 | 允许 / 只允许同作用域 / 白名单 | 存储的绑定只允许同作用域，否则用户能拿运营方的 key 调任意上游模型。部署渠道按配置列出的模型服务，不经绑定 |
| D-model-13、D-model-22 | Switchable 返回 false 时要不要推进固定 | 不推进 / 调用内换 / 只推进固定 | **被 D-i-3 取代**，Switchable、AdvancePin 和固定都已删。原选择：只推进固定，目标统一由 AdvancePin 给出。不推进的话，round 重试会一直回到出故障的渠道 |
| D-model-14、D-model-app-21 | 第一块输出到达时，由谁决定固定 | app 和上一次尝试比 / domain 以当前固定为准 | **随 D-i-4 失效**，固定和 OnAttemptSucceeded 已删，成功时只清空链的用尽名单。原选择：domain 的 OnAttemptSucceeded。这条规则只依赖聚合和值 |
| D-model-15、D-model-app-23 | 租约怎样传到 usage | 放进 Lineage / 单独字段 / model 去 work 查 | CallSpec.Lease 单独一个字段，经 UsageBegin 原样传过去。LeaseRef 是接管时会变的并发令牌，不能混进谱系信息（谁调用了谁），domain 也不需要知道它 |
| D-model-app-24（被 D-mp47-5 修订） | Begin 失败时怎么办 | 照常发送 / 换候选 / 以错误结束 | 都不发送，否则会出现被扣了钱却没记账的情况。租约失效、冲突以错误结束；余额用完放弃渠道；其他存储错误按可重试失败交给 Decide |
| D-model-app-25 | Lease 为零时怎么办 | model 在入口检查 / 交给 fence 拒绝 | 交给 usage 的 fence 拒绝，model 不再重复防一遍 |
| D-model-app-1（被取代） | 对外接口用什么类型 | model 自己的类型 / RPC / 只用 kernel 和 llm 的类型 | “进程内直接调用例”这一结论保留。llm 定义包已删除，接口现在用 kernel 和 eino 的类型（CallSpec、Bound） |
| D-model-app-2 | 路由需要的数据怎么读 | 分四次读 / 一次读出 | 一次读出：数据是同一时刻的快照，往返次数最少 |
| D-model-app-3 | 就绪状态怎么查 | 每个候选查一次 / 按 Location 去重 | 按 Location 去重。是否就绪和具体渠道无关 |
| D-model-app-4 | RunPin 什么时候写 | 调用结束时 / 第一块输出到达时 / 强制覆盖 | **被 D-i-4 取代**，链在换渠道、停下和成功清空名单时写，带 attempt 的租约围栏。原选择：第一块输出到达时写，冲突不重试 |
| D-model-app-5 | 用量的 Begin 放在哪 | 成功后记一次 / 每次尝试发送前 Begin | 每次尝试发送前 Begin。服务商在收到请求时就可能扣费 |
| D-model-app-6、D-model-19 | 凭据端口怎么组织 | 一个 Keyring 类型 / 按接缝拆成三个提供方 | 端口照接缝的签名逐字声明，提供方拆成 credsealed、credenv、credzero，由 NewCredentials 分派 |
| D-model-app-7 | key 怎样交给发送位置 | 缓存在 Candidate 里 / 每次尝试前解析 | 每次尝试前 Resolve，并断言 MayReleaseKey。换了 key 马上生效 |
| D-model-app-8 | 作用域检查放在哪 | 用例自己判断 / 仓储过滤加入口把关 | 仓储过滤，入口把关。看不到和不存在都返回同一个 ErrNotFound |
| D-model-app-9 | 渠道和目录的事件要不要发布成事实 | 发布 / 发提示（Hint） / 不发布 | 不发布，目前没人读 |
| D-model-app-10（被取代） | run 结束后怎么清理固定 | 超时（TTL） / 尾随 RunEnded | **被 D-i-4 取代**：没有固定，也就没有清理；渠道链留在分支上。原以 D-int-71 为准：在 RunEndTx 同一个事务里调 ReleaseRunPinsIn |
| D-model-app-11（修订，旧 main #161） | 拉上游模型列表能不能用还没保存的草稿 | 支持 / 只支持已保存的渠道 | 支持草稿（旧行为：旧前端新建渠道时要先读模型、验 Key）。原来的理由“支持草稿就得另开一条带明文 key 的发送路径”不成立：已保存渠道解出的 key 本来就是明文放进 egress.Auth 交给 Send，草稿只是 key 来自请求体，走同一个 Send。和 D-cred-12 一致 |
| D-model-app-12 | 删除目录模型要不要 domain 命令 | 要 / 仓储按 version 删 | 仓储按 version 删，删除不涉及任何规则 |
| D-model-app-13 | machine 的 owner 由谁检查 | model 创建时 / egress 发送时 | egress。真正的安全关口在发送那一刻 |
| D-model-app-14 | PublicURLReachable 怎么拿到 | 通过 Images 端口查 / 作为构造参数 | 构造参数，这个值在一个部署里是固定的 |
| D-model-app-16 | Run 为零时固定怎么处理 | 生成临时 RunID / 不读不写 | **随 D-i-4 失效**。现在 Branch 或 Run 为零的调用只在内存里记链，不写库。原选择：不读也不写。临时 RunID 会留下没人清理的行 |
| D-model-app-17 | 已经吐出内容后上游失败怎么办 | model 内部重试或换渠道 / 以错误结束 | **被 D-i-3 取代**，照常重试或换渠道，loop 撤回那一轮已显示的内容。原选择：以错误结束，只推进固定 |
| D-model-app-18 | PG 和 SQLite 的差异怎么处理 | 各写一套 / 一个 sqlrepo | 一个 sqlrepo，加上两个引擎都跑的矩阵测试 |
| D-model-app-20 | 回放时，空的隔离 store 怎样走到 egress | 整个替换 Caller / model 声明录制端口 / 按录制的 Attempt 元数据预先写入数据 | 按录制里的 ID 预先写入渠道和目录行，生产代码完整复用 |
| D-model-16、D-model-27 | 图片什么时候内联 | 只看可达性和格式枚举 / 两个布尔值 | `InlineImage(publicURL, TraitsOf(f).ImageURL)`，任一为 false 就内联 |
| D-model-17 | Candidate 要不要带 ChannelName | 保留 / 删除 | 删除。渠道名能改，不稳定。usage 和 capture 只用 ID |
| D-model-18 | 调用内重试的事件块叫什么；egress 失败时何时可换 | 保留 ChannelSwitched 块 / 改为 llm.AttemptRestart 并新增 Interrupted | 块名用 `llm.AttemptRestart`，FailureClass 新增 Interrupted。请求已经发出时换渠道重发，会被扣两次钱 |
| D-model-20（被取代） | CheckKeyring 失败时怎么办 | 拒绝启动 / 只报告 / 不检查 | 只报告：D-r4b-8 恢复了这条，修订 D-int-47 的拒绝启动 |
| D-model-21 | Switchable 和 ShouldSwitch 怎么统一 | 两个函数并存 / 只留 Switchable | **被 D-i-1 取代**，只留一个判断 `Decide`，重试和换渠道都由它给出。原选择：只留 Switchable。同一条规则写两份，迟早会不一致 |
| D-model-23 | 凭据的 Binding 和目录的绑定重名 | 凭据绑定改名 / 目录绑定改名 | 目录绑定改名为 ModelBinding。接缝的签名不能改，目录绑定只在 model 内部用 |
| D-model-24 | 加密 key 需要的 ChannelID 从哪来 | 先建渠道再 Seal，再存第二次 / app 先生成 ID | app 先生成 ID，创建只需 Save 一次 |
| D-model-25 | Format 用什么类型 | 开放字符串查注册表 / domain 里的固定枚举 | domain 里的固定枚举，openairesponses 单独给一个错误 |
| D-model-26 | 失败分类放在哪 | app 解析各家 SDK 的错误 / domain 纯函数读基本值 | domain 的 `ClassifyHTTP`，参数只用基本类型 |
| D-model-app-27 | 候选包装器放在哪 | 全放 protocol / app 编排、protocol 只建客户端 | 每次尝试的编排放在 app/bind.go，protocol 只建客户端和做 origin 过滤。这和 CHANGES 里“protocol 提供候选包装器”的说法不同，原因是 data 适配器不应该调别的端口 |
| D-model-app-28 | 候选列表每个 round 要不要重算 | Bind 时算一次 / 每个 round 重算 | 每个 round 重算，让渠道停用马上生效 |
| D-model-app-29（修订，旧 main #161） | 拉上游模型列表怎么发 | 经 eino / 直接 Send，key 只放 Header 槽 | 直接 Send，key 只放 egress.Auth 的 Header 槽。eino-ext 没有列表接口。请求由 model/data/probe 按各家的列表、余额接口组装（取代原来的 ChatModels.ListRequest/ParseList 和 FetchRemoteModels，只留一条路） |

几条早期决定已被后来的集成决定取代，表里标了“被取代”，本节以取代后的结论为准：

- D-model-5 由 D-int-35 取代。
- D-model-app-10 由 D-int-71 取代。
- D-model-20 由 D-int-47 取代。
- D-model-app-1 和 D-model-app-22 的签名形式已改为 kernel、eino 类型和 `UsageBegin` 结构体。

原始资料里 D-model-16、D-model-17、D-model-18 各重复出现了三次，内容相同，这里只列一次。
