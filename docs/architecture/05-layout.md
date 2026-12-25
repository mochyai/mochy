# 目录、依赖规则与部署矩阵

> **归档说明（历史快照）**：本文是重构期留下的历史设计文档，已冻结、不再随代码同步更新（例如目录树、部分包名、`host/compat` 与部署形态现状均已演进）。
>
> 当前的唯一权威出处（Single Source of Truth）：
> - 分层编号表：[`internal/testkit/layers/layers.go`](../../internal/testkit/layers/layers.go)
> - 依赖与架构规则：[`internal/archtest/`](../../internal/archtest/)（规则摘要见 [`docs/verification.md`](../verification.md) 第 2.4 节）
> - 设计原则与产品取舍：[`docs/principles.md`](../principles.md)、[`docs/decisions.md`](../decisions.md)
> - 形态与提供方组合表：[`internal/host/domain/plan.go`](../../internal/host/domain/plan.go)

这一篇讲三件事：

- 前面划好的各块业务，在一个 Go module 里怎么摆目录。
- "谁可以 import 谁"的规则：五条，由架构测试检查（第 2 节）。
- 每种部署形态在每条接缝上用哪个实现。

先解释几个词：

- 上下文（原文叫限界上下文）：一块独立的业务，有自己的数据和规则。代码里一个上下文就是一个顶层目录。
- 接缝（seam）：可以换实现的边界，比如存储用 SQLite 还是 PG。
- 提供方：接缝的某一个具体实现，比如 `store/sqlite`。
- 部署形态：同一份代码的几种部署方式，比如桌面客户端、单台服务器、多实例云端。

分层编号、纯语言包和 eino 绑定包的划分，都沿用前文的决策 D-int-10、D-int-64、D-int-71，这里不再论证。分层编号是 L0 到 L9，以层号表 `testkit/layers` 为准，D-int-10 记的是同一张表：M47 删掉 lab 之后，host 从 L10 移到了 L9；M59 第 4 步把 agentloop 并进 run 之后，L6 空了一阵（D-r4-17）；问题的生命周期归 inbox 之后，inbox 挪到 L3，environment、tools、agent 依次上移一层，agent 用上 L6（D-qin-2）。

## 1. 目录树

module 是 `github.com/mochyai/mochy`，在仓库根目录。

除 `cmd/` 外，下面每个包都在 `internal/` 下（open-items 5.2，11-07 定）：模块要公开，只有二进制是它的对外部分。本文和其他设计文档写包路径时一律省掉 `internal/`（`run/app` 指 `internal/run/app`），archtest 的规则表也这样写。每个上下文默认一个 `data` 包；只有要在链接时选实现，或者几个外部系统各占几个文件时才拆子包，SQL 的子包一律叫 `sql`。

每个上下文都用同一套子目录：

- `domain`：纯业务规则。
- `app`：用例，也就是"发送一条消息"这种完整操作。
- `data/*`：存储实现。
- 若干入口包：`httpapi`、`sse`、`ws`、`worker`、`job`、`hook`、`tool`。入口包负责接外部请求或后台任务。没有 `tail`：尾随随 M59 删掉了（D-r1-1）。

上下文用不到的子目录就不建，不为了对齐留空包。

```text
mochy/
├── go.mod                         # eino 与各家 SDK（openai-go、anthropic-sdk-go、genai）写死精确版本
├── cmd/
│   ├── server/                    # --form=single（新系统只接受这一个值），DSN scheme 选存储
│   ├── desktop/                   # desktop 形态，不链接 pgx、s3、oidc、execenv/docker
│   └── mochy/                     # 用户电脑守护进程，和 machine/hostexec 共用执行库
│
├── kernel/                        # L0 共享内核：ID、Pos、Seq、Cursor、LeaseRef、Secret、Principal、Clock、ThinkingLevel
│   └── clocktest/
├── agui/                          # L0 独立的协议实现：AG-UI 1.0 的类型、编解码和 SSE 分帧，只用标准库
│   └── aguitest/
├── runevent/                      # L0 纯语言包：run 流里存储的事件与 FailureKind
├── tool/                          # L0 纯语言包，归 tools 所有：Pos、Selection、Traits 等值类型
├── resourceuri/                   # L0 纯语言包：应用资源 URI（space:/、attachment:/）的语法，前后端共用夹具
├── httpkit/                       # L0 路由共用的线上形状：唯一的 JSON 错误体 {error, message} 和唯一的 SSE 写出器
├── msg/                           # L0 eino 绑定包，归 conversation 所有：schema 别名、Node、ToWire/FromWire
│   └── wire/                      # L0 纯语言包：版本化 Entry、读模型、事件载荷、哨兵错误
├── inject/                        # L0 eino 绑定包，归 run 所有：Contributor
├── toolrt/                        # L0 eino 绑定包，归 tools 所有：工具运行时契约
│   └── toolrttest/
│
├── store/                         # L0 能力包（定义包）：DB、Tx、Lease、Log、Hint、Pick、Migrations
│   ├── domain/  app/  data/sql/
│   ├── pg/                        # 提供方，只有这里 import pgx
│   ├── sqlite/                    # 提供方，只有这里 import SQLite 驱动
│   └── storetest/  storetest/matrix/
├── blob/                          # L0 能力包（定义包）
│   ├── localfs/  s3/  blobtest/
├── identity/                      # L0 能力包（定义包）+ L3 identity 上下文
│   ├── domain/  app/  data/sql/  data/argon2id/
│   ├── local/  builtin/  oidc/    # 三个提供方，互为兄弟包
│   ├── httpmw/  httpapi/  identitytest/
├── execenv/                       # L0 能力包（定义包）
│   ├── docker/  scratch/  shim/  execenvtest/
├── hostui/                        # L0 能力包（定义包）：服务端自己那台电脑的屏幕（打开链接、保存下载、通知、显示文件）及其规则 Screen
│   ├── httpapi/                   # 原生 HTTP 入口（/api/host-ui*）
│   └── wails/                     # 桌面窗口的提供方，只有 cmd/desktop 挑
├── egress/                        # L0 能力包（定义包）+ L3 egress 上下文
│   ├── domain/  app/
│   ├── direct/  browser/  machine/          # 三个 Sender 提供方
│   ├── data/sql/  data/httpdirect/  data/sealbox/
│   ├── ws/  httpapi/  worker/  egresstest/
│
├── work/                          # L1 持久工作调度
│   ├── domain/  app/  data/storesql/  worker/  httpapi/
├── activity/                      # L1，写者在自己事务里直接更新（D-r1-4）
│   ├── domain/  app/  data/store/  httpapi/  sse/
│
├── conversation/                  # L2
│   ├── domain/  app/  data/sqlstore/  httpapi/
├── execution/                     # L2
│   ├── domain/  app/  data/sql/  httpapi/  sse/  job/  hook/  worker/
├── files/                         # L2
│   ├── domain/  app/  data/sql/  httpapi/  job/
├── usage/                         # L2
│   ├── domain/  app/  data/sql/  httpapi/  worker/
├── machine/                       # L2，也是所有形态共用的 execenv 提供方
│   ├── domain/  app/  proto/
│   ├── data/sql/  data/sealbox/
│   ├── httpapi/  ws/  worker/  execenv/  relay/
│   ├── transport/inproc/          # desktop 用的进程内传输
│   └── hostexec/                  # 本机执行库，cmd/mochy 与 inproc 共用
│
├── inbox/                         # L3，问题的整个生命周期（D-qin-1）
│   ├── domain/  app/  data/sql/  httpapi/  tool/  worker/
│
├── environment/                   # L4
│   ├── domain/  app/  data/sql/  httpapi/  wsterm/
│
├── model/                         # L4
│   ├── domain/  app/  app/credtest/
│   ├── data/protocol/  data/sqlrepo/
│   ├── data/credsealed/  data/credenv/
│   └── httpapi/
├── tools/                         # L5
│   ├── domain/  app/  worker/  httpapi/
│   └── web/                       # tools 自持端口包
│       ├── httpfetch/  <backend>/  webtest/
│
├── agent/                         # L6
│   ├── domain/  app/  data/sql/  data/skilldir/  httpapi/  skilltool/  contracttest/
├── run/                           # L7，原 agentloop 并进来（D-r4-17）
│   ├── domain/  domain/loop/  app/  app/loop/  httpapi/  worker/  delegatetool/
├── memory/                        # L8
│   ├── domain/  app/
│   ├── data/sql/  data/docfile/  data/history/  data/llmrun/
│   ├── httpapi/  worker/  tool/  inject/
├── capture/                       # L8
│   ├── domain/  app/  worker/  data/
├── monitor/                       # L8，定时源与检查命令（docs/monitor.md）
│   ├── domain/  app/  data/  worker/  tool/  httpapi/
│
├── host/                          # L9 交付与组合根
│   ├── domain/  app/
│   ├── wire/                      # 组合根：选提供方、构造、收集登记
│   ├── netguard/  httpapi/  frontend/  signal/  data/statedir/
│   ├── compat/                    # 旧前端契约的临时翻译层，不持有规则副本（D-r4b-2）
│
└── archtest/                      # 架构测试：第 2 节的五条规则和 host/wire 检查
```

目录上有四条约定。

1. 定义包放在能力名的根目录，提供方是它的兄弟子包。这样的根目录有 `store/`、`blob/`、`identity/`、`execenv/`、`egress/`。定义包不 import 任何提供方，提供方之间也互不 import。
2. 语言包放在顶层，不放进拥有它的上下文目录。语言包是别的上下文也要 import 的公共类型包，包括 `kernel`、`runevent`、`tool`、`resourceuri`、`msg`、`msg/wire`、`inject`、`toolrt`。录制元数据和丢失标记 `rec` 只有 capture 用，放在 `capture/domain/rec`。
   - 放顶层是因为：别的上下文 import 它时，路径里不该带"它属于谁"。
   - 比如放成 `conversation/msg`，就会给"其他上下文不得 import `conversation/*`"这条规则开个例外。
   - 谁拥有它，写在包文档里，由拥有方负责演进。
3. 契约套件统一叫 `<seam>test`，放在定义包下面，只在测试中链接。契约套件是同一条接缝的所有提供方都必须通过的同一套测试。
4. 跨上下文、要放进同一个事务的写入，由参与方里层号最高的那个上下文的 app 组合：它开事务，往下调各方的写入函数（M59 第 3 步，D-r3-1）。只有本上下文和 host 能看到一个上下文的 `data` 层。

## 2. 依赖规则（架构测试的输入）

规则以 `archtest` 的代码为准（D-r3-13），这里只说每条在问什么、在哪里查，不再抄名单和层号。名单抄在文档里会和代码各走各的：原来这里抄的 eino 名单列着代码里没有的 `run/delegatetool`、`memory/tool`，又漏了模块根，没人发现。

| 规则 | 问的是什么 | 代码 |
|---|---|---|
| 一 | 上下文之间只能向下 import，而且只能 import 对方的 `app` 和 `domain`；同层互不 import；上下文图无环；只有 data 层能用 `store/query` 跑 SQL | `archtest/rules_test.go` 的 `rule1`、`closure_test.go` 的 `unitCycles`；层号表是 `testkit/layers` 的 `table` |
| 二 | `*/domain` 和纯语言包的传递依赖里没有 eino，也没有任何第三方模块 | `rule2`、`pureLanguage` |
| 三 | eino 只出现在点名的几个包里，其他第三方包也只在点名的地方出现 | `rule3`，名单是 `einoPkgs` 和 `thirdParty` |
| 四 | 按形态选择的提供方只由 `cmd/*` import，`cmd/desktop` 不链接服务端驱动 | `rule4`，名单是 `formProviders` 和 `desktopBanned` |
| 五 | 只在测试里用的包不进生产代码 | `rule5`、`paths_test.go` 的 `testOnly` |
| host/wire | 组合根里没有实现上下文端口的导出类型（D-r3-11） | `wire_test.go` 的 `TestWireHoldsNoAdapters`；还留着的列在 `wireAdapters`，只许缩小，r4-loop 删掉最后一个 AttemptDriver 后为空（D-r4-17） |
| 停止和结束 | 执行行的 stopping 只在 `execution/` 下写；`(*domain.Execution).End` 只在 `execution/app/endtree.go` 里被调用（D-r4-2、D-r4-3） | r4-stop、r4-end 新增的 archtest 检查 |

读这些代码前要知道的几条约定：

- “上下文”指一个顶层目录。一个上下文的包分 `domain`、`app`、`data/*` 和入口四种（`paths_test.go` 的 `role`），按路径第二段判，所以 run 的 loop 放在 `run/domain/loop` 和 `run/app/loop`，`run/loop` 会被当成入口包（D-r4-17）。eino 名单 `einoPkgs` 里原来的 `agentloop/app` 改成 `run/app/loop`。
- 登记点和向下注册不另算边：接口和登记类型声明在低层，登记方 import 低层，本来就是一条向下的边（D-r3-10）。
- host 可以 import 所有上下文的所有包（构造 data、收集入口和 worker 的登记），但不 import 按形态选择的提供方。
- 测试文件也在检查范围内：可以用 eino 和本包用的驱动，不能用断言库和 mock 库（`cases_test.go` 的 `TestTestImports`）。

原来的“app 只能 import 白名单”“端口由更低层满足”“`kinds.go` 按种类的策略”和十几条逐包例外都删掉了：它们没管住真正的问题（上下文之间的依赖藏在 host 的适配器里），而且一直在漂移（D-r3-13）。还成立的几条逐包约束（例如 `machine/proto` 只 import stdlib，因为 `cmd/mochy` 也链接它）写在各自上下文的“包与允许的 import”一节，由那个上下文的测试守住。

## 3. 部署形态 × 接缝提供方矩阵

三种形态共用一套代码，区别只在每条接缝上选哪个提供方。

选择发生在 `cmd/*` 的 ProviderCatalog 里，也就是每个二进制选用哪些提供方的清单。选哪个只看两样：启动参数 `--form`，以及 DSN scheme（数据库连接串开头的 `sqlite:` 或 `postgres:`）。不另设配置开关。

表里几个词：

- Hint：只用来"叫醒"别的进程或协程的轻量通知，不承载数据，只由数据的拥有方显式发。HintBus 是进程内的这种通知总线。
- loopback：只接受本机发来的连接。
- launch token：启动时生成、用来登录的令牌。

| 接缝 | desktop（`cmd/desktop`） | single / selfhost（`cmd/server --form=single`） | cloud（目标形态，新系统不接受） |
|---|---|---|---|
| store | `store/sqlite` + 状态目录排他锁 | DSN 为 `sqlite:` 时用 `store/sqlite` + 状态目录排他锁；为 `postgres:` 时用 `store/pg` | `store/pg`；配 SQLite 启动即报错 |
| Hint 投递 | 进程内 HintBus | sqlite 时用进程内 HintBus，pg 时用 PG NOTIFY | PG NOTIFY |
| blob | `blob/localfs` | `blob/localfs` | `blob/s3` |
| identity | `identity/local`（launch token） | 新系统：`identity/local`（launch token）；目标：`identity/builtin` | `identity/oidc` |
| 监听地址 | 只监听 loopback | 新系统只监听 loopback（因为新系统用 local identity） | 任意地址 |
| execenv | `machine`（见表下） | 新系统：无提供方；目标：`execenv/docker` + 远程 `machine`（见表下） | `execenv/docker` + 远程 `machine`（见表下） |
| egress.Sender | `egress/direct`（另有 browser、machine 两个提供方，三种形态都链接） | 同左 | 同左 |
| model.CredentialSource | `model/data/credsealed` | `model/data/credsealed` + `model/data/credenv` | `model/data/credsealed` + `model/data/credenv` |
| tools.Web | `tools/web/httpfetch` + `host/netguard` | `tools/web/httpfetch` + `host/netguard`，另可配搜索后端 | 同左 |
| kernel.Clock | wall | wall | wall |
| 进程拓扑 | 单进程；再次启动时唤起已运行的实例 | 单进程 | N 个完全相同的进程，任意进程都可以认领 work 项 |
| 前端 | `host/frontend` 内嵌 | `host/frontend` 内嵌 | 同左或由外部托管 |
| 不链接的包 | `pgx`、`store/pg`、`blob/s3`、`identity/oidc`、`execenv/docker` | `blob/s3`、`identity/oidc`（新系统） | `store/sqlite`（可以链接，启动时拒绝） |

execenv（能读写文件、能跑命令的执行环境）一行的细节：

- desktop：本机经 `machine/app.RegisterLocal` 登记为一台 `machine`，用 `machine/transport/inproc` + `machine/hostexec`。
- single / selfhost：新系统没有提供方，只能在用户电脑接入的 `machine` 上执行。目标是 `execenv/docker` + 远程 `machine`。
- cloud：`execenv/docker`（共享 DOCKER_HOST，mTLS）+ 远程 `machine`。

服务端不再回放（M47），logical Clock 只留给测试。

关于这张矩阵，有三点说明。

**新系统的 single 和目标里的 selfhost 不一样。**

- 按本轮实现计划，`cmd/server` 在新系统只接受 `--form=single`。identity 用 `identity/local`，没有 execenv 提供方。
- 目标设计里，selfhost 用 `identity/builtin` 和 `execenv/docker`。
- 矩阵把两种都写上，是为了说明：从新系统走到目标形态，只需要在 catalog 里加提供方，不用改任何上下文的代码。
- 这也是本节要验证的结论：某个形态缺某个提供方时，对应能力只是不可用，而不是在上下文里写 `if form == ...` 分支。例如没有 execenv 时，工具的 `Needs.World`（需要执行环境）就满足不了。

**一个部署只用一个存储引擎。**

- 存储引擎由 DSN scheme 唯一决定，store 提供方在 `Open` 时就固定了。
- 没有任何代码路径能同时持有两个 `store.DB`。
- `Isolate` 开出来的隔离实例用的也是同一个引擎，不是第二个引擎。

**多实例下正确是默认要求。**

- 这几套机制在单进程形态里照样运行：
  - 租约围栏：写数据时带上"我是第几代租约持有者"，过时的旧进程写不进去；
  - 连带变化在写者事务里做完，多实例和单进程都靠同一次原子提交；
  - Hint 只负责叫醒，不承载数据。
- 单进程里唯一的区别是 Hint 换成进程内总线。
- desktop 和 single 就是 cloud 在 N=1 时的退化情况，不另写一套单机逻辑。
- `storetest/matrix`（含原 `agentloop/porttest` 改写成的 `run/app/loop` 测试，D-r4-17）在 PG 和 SQLite 上各跑一遍，就是为了保证这种退化不改变语义。

## 4. 依赖方向图

图里的箭头表示"依赖"，包括 import 和登记点，一律指向更低层。

为了好读，图做了三处简化：

- 同一上下文的 domain、app、data 合成一个节点；
- L0 的包按种类合成几组；
- 向下注册不画。

```mermaid
flowchart TB
  subgraph L9["L9 交付"]
    cmd["cmd/server<br/>cmd/desktop"]
    wire["host/wire"]
  end
  subgraph L8["L8"]
    capture["capture"]
    monitor["monitor"]
  end
  subgraph L7["L7"]
    run["run"]
    memory["memory"]
  end
  subgraph L6["L6"]
    agent["agent"]
  end
  subgraph L5["L5"]
    tools["tools"]
  end
  subgraph L4["L4"]
    model["model"]
    environment["environment"]
  end
  subgraph L3["L3"]
    identityctx["identity 上下文"]
    egressctx["egress 上下文"]
    inbox["inbox"]
  end
  subgraph L2["L2"]
    conversation["conversation"]
    execution["execution"]
    files["files"]
    usage["usage"]
    machine["machine"]
  end
  subgraph L1["L1"]
    work["work"]
    activity["activity"]
  end
  subgraph L0["L0"]
    caps["能力定义包<br/>store blob identity execenv egress"]
    einolang["eino 绑定语言包<br/>msg inject toolrt"]
    purelang["纯语言包<br/>msg/wire runevent tool"]
    kernel["kernel"]
  end
  providers["形态提供方<br/>store/pg store/sqlite blob/s3 blob/localfs<br/>identity/local builtin oidc execenv/docker"]

  cmd --> wire
  cmd --> providers
  providers --> caps
  wire --> capture
  wire --> monitor
  monitor --> run
  monitor --> environment
  wire --> activity
  wire --> memory
  capture --> caps
  run --> agent
  run --> environment
  conversation --> activity
  inbox --> activity
  activity --> caps
  memory --> caps
  agent --> model
  agent --> tools
  model --> egressctx
  model --> usage
  tools --> environment
  tools --> execution
  tools --> inbox
  tools --> files
  environment --> inbox
  environment --> machine
  inbox --> execution
  egressctx --> machine
  identityctx --> files
  conversation --> work
  execution --> work
  inbox --> work
  usage --> work
  files --> caps
  machine --> caps
  work --> caps
  caps --> purelang
  einolang --> purelang
  purelang --> kernel
```

图里省略了大量同样向下的边。比如几乎每个上下文都依赖 `store` 定义包，`run` 也向下调 `activity`。完整的边以第 2 节的规则为准，由 archtest 按 `testkit/layers` 的层号表检查。

这张图只用来确认两件事：

- 形态提供方只被 `cmd/*` 引用。组合根 `host/wire` 和任何上下文都不认识具体的提供方。
- eino 只从两处进入：L0 的绑定语言包，以及 archtest `einoPkgs` 点名的少数 app 或入口包。domain 层和纯语言包都在 eino 之外。
