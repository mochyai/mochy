# 怎么证明代码是对的

这一篇回答三个问题：每一层测试查什么、怎么跑、怎样才算过；门禁有哪些已知漏洞；改了代码该把测试补在哪。命令和规则以代码为准，文中写到的文件路径都相对仓库根目录，`internal/` 下的照惯例省掉这一层。

文中“新系统”指本仓库的后端，“旧系统”指它取代的、已经停掉的旧后端。S1、S4 这类场景编号来自 `docs/architecture/04-scenarios.md`；difftest 场景名里的 `s1-`、`s2-` 是另一套编号，两者没有对应关系。

仓库里和验证有关的是三个独立的 Go 模块，各有自己的 `go.mod`：

- 仓库根目录：后端本身，包括单测、契约套件、archtest、e2e。
- `difftest/`：拿旧系统录下的输出和新系统逐帧对照，另带压测。
- `e2e-frontend/`：用旧前端在浏览器里跑新系统后端。

后两个模块不 import 任何后端代码，只通过进程、HTTP 和 SSE 和被测系统打交道。`difftest/self_test.go` 的 `TestIsolation` 检查这一点。所有 go 命令都带 `GOWORK=off`，否则工作区文件会把别的模块混进来。

## 状态标记

每一条门禁都标三种状态之一：

- **已强制**：代码里有断言，违反了这一层就失败。
- **可跳过**：检查已经有了，但缺前置条件时会跳过，或者只写报告、退出码仍是 0。
- **规划中**：方案已定，代码里还没有。

各工作流按事件和改动范围启用，具体见第 8 节。对照录像、历史导入、压测和旧前端浏览器流程仍只在本地跑。

## 0. 测试宪法与选层

本节是全仓测试治理的唯一权威正文，管所有新增、修改、删减与重构测试的决策。

开发中碰到测试时，顺手检查相关用例能否抓住目标故障，有无漏测、重复、偶发失败或不必要的耗时。按下述规则补缺、合并重复、清理失效用例，删减仍须提供变异证据。

### 0.1 六条公理

1. **变异证据与守恒底线**：测试的唯一产出是“目标保证被破坏时变红”。**删除或任何降级**（双引擎改单引擎、真进程改进程内、放宽断言、替换独立 oracle、降低执行频率）**等同删除**——必须给出可复现证据：改坏目标生产代码后，替代测试在同一道门禁下会变红；PR 中附一行对照表（原保护故障 → 替代测试 → 保留条件与门禁）。
2. **4+1 覆盖形状与独立 Oracle**：每条重要用户承诺明确来源（需求 / 旧系统基线 / 红线 / 事故），按风险选覆盖形状：**① 最低满足性需求样例、② 精悍长复合主干（每部署形态一条标杆）、③ 并发与压力、④ 事前针对薄弱点的攻击用例**，横向叠加 **+1**（独立 oracle：旧版录像 / 账本守恒 / 跨引擎对拍 / 上一版二进制 / 计数预算；真实接缝；演化护栏）。严禁把独立 oracle 替换成实现自身输出。
3. **按最小失效环境选层**：在能稳定暴露目标故障的最低成本层验证；同时为真实产品入口、支持的部署形态和关键接线各保留少量外部主干。只允许两类减法：**下沉到最小失效环境**与**合并同函数的逐字重复**。
4. **数据库与并发三档选型**：
   - **① 纯 Go（零 DB）**：给定输入、时钟和依赖结果即可判定的纯规则。
   - **② 单存储 `matrix.One`**（有 `TEST_DATABASE_DSN` 跑 PG，无 DSN 跑 SQLite，设 `MOCHY_REQUIRE_PG=1` 缺 DSN 失败）：需要真实存储读回、但不触及下述引擎差异机制的编排与 HTTP 测试——CI 跑 PG 保住未写 `ORDER BY`、跨连接可见性、时间精度等附带覆盖（E6），SQLite 侧由 `data/` 矩阵、S15 与本地运行兜底。
   - **③ 双引擎 `matrix.Run` 或真 PG 显式交错**：凡触及 **E1–E5、E7** 封闭清单必保留（详见 0.3 节）。并发可见性、锁顺序、重做与围栏须用真实 PG 独立连接池或显式交错。
   - 验证部署形态的全栈测试要覆盖该形态实际使用的引擎。桌面配置（如关闭云空间、本地记忆目录）和跨形态主干（如从聊天到馆员写卡）用 `matrix.Run`，避免 CI 配了 PG 后漏跑 SQLite。
5. **门禁关着失败，文档与门禁同源**：缺条件、漏场景或跳过必跑项直接失败（无静默退化，前端 `web/e2e/live` 禁打桩且 `retries: 0`）；本文反引号引用的现行 `Test\w+`（`TestVerificationDocTestsExist`）与旧测试资产归属（`docs/legacy-tests.tsv`、`TestLegacyTestsHaveOwners`）由机械守卫守住；不设定时巡检任务（8.1 节）。
6. **无契约替身止血与兼容层退役**：
   - **无契约 `data` 端口 fake 止血**：禁止新增 `data` 端口的无契约手写 fake（统一改用 `matrix.One` 真实现）；存量按“改到哪包换哪包”消化（优先含假锁/假回滚的有状态替身），不为存量包批量补契约。
   - **兼容层退役**：`host/compat` 已进入退役轨道，不再新增 compat 覆盖、不做 compat↔httpapi 大对拍，退役时连带清理 `host/wire` 中的兼容旧路由测试。

### 0.2 4+1 形状与最小失效环境选层表

| 失效环境 / 风险形状 | 选层 | 数据库档位 |
|---|---|---|
| 纯领域不变量、协议解析、错误分类、攻击样例（④） | 包内单测 / Fuzz | ① 纯 Go |
| 接缝多实现等价、边界行为（+1 真实接缝） | 契约套件（`*test`） | 按接缝（store 用 ③） |
| 仓储 SQL、条件更新、并发锁序、重做、跨引擎差异（③ / ④） | `data/` 矩阵或 PG 并发用例 | ③ `matrix.Run` / 真 PG |
| 编排逻辑、公开 HTTP/SSE 行为（①） | `app/`、`host/wiretest`（黑盒）、`host/wire`（白盒装配） | ② `matrix.One` |
| 跨进程接管、围栏、排空、三形态接线、长复合主干（②） | `internal/e2e`（只经公开接口观测，禁直查 `store/query`） | 真二进制（SQLite / PG） |
| 新前端 × 新后端真实浏览器主干、旧系统对照、性能预算（② / +1） | `web/e2e/live`、`difftest/`、`e2e-frontend/` | 真进程 + 独立 oracle |

### 0.3 引擎差异保留清单（强制双引擎 E1–E5、E7；CI 单库附带覆盖 E6）

强制保留双引擎（`matrix.Run` / `matrix.Fresh` 或真 PG 并发用例）：

- **E1**：多 goroutine / 多句柄并发写；
- **E2**：事务重做与 `InTx` 闭包重跑；
- **E3**：多进程 / 多连接池；
- **E4**：PG `NOTIFY` vs SQLite 进程内唤醒；
- **E5**：文本排序、`LIKE`/`ILIKE`、NUL 与非 ASCII；
- **E7**：SQLite 单写连接跨 goroutine 自锁。

由 `matrix.One` 在 CI 跑 PG 附带覆盖（不强制双引擎）：

- **E6**：未写 `ORDER BY`、跨连接可见性、时间精度等 SQL 隐式差异。

## 1. 原则

### 1.1 门禁关着失败

没跑就等于没过。具体有三条：

- 缺前置条件（PG、Docker、和当前旧系统对得上的录像）就失败，不跳过。
- 报告类工具（`make table`、压测）发现问题就退出非零。只把问题写进报告、退出码 0 的工具不算门禁。
- SKIP 只能来自仓库里一份带理由的名单。名单外的跳过算失败。

`make verify-test`、`make verify-e2e` 和 `make verify-flake` 经 `scripts/guard/skipcheck` 读取 `go test -json`。每个 SKIP 必须匹配 `scripts/guard/skips.txt` 中的测试名和适用条件；名单外的 SKIP、适用却没出现的条目都失败。每条写理由；契约类条目只接受 `contract.NotApplicable` 的声明。缺 Docker 或 ripgrep 的机器用 `SKIP_ENV=no-docker,no-rg` 说明；CI 装齐了，不用设。PG 条件按 DSN 自动选择（`pg`、`no-pg`），没设 `MOCHY_MACHINE_SOAK=1` 的运行自动带 `no-machine-soak`（8.1 的重复检查），CI 仍强制四个外部依赖。契约套件缺钩子就跳过的问题由 2.3 节的能力声明检查。

### 1.2 存量债务用棘轮

存量问题不做豁免，用棘轮：登记现状，数量只许减少；新增一条就失败，名单里的项已经不存在也失败（不然名单只会越积越长）；减到 0 以后，规则改成硬禁止。

今天已经按棘轮写的有：

- archtest 的 `mechanismTempo`（时钟例外）：多一处没登记的调用会失败，登记了却匹配不到调用也失败。
- difftest 的 `KnownNewDiff`：只放过新系统恰好停在 `KnownNewStop` 那一步；已经一致、跑过了那一步、停在别处，都失败（2.6 节）。
- `scripts/guard/ratchet.sh` 的过程编号、错误丢弃、测试 Sleep、不可达函数、单实现接口和事务闭包外写入（5.3 节）。
- archtest 的 `registrationPoints`（登记点）、`unlayered`（不分层的目录）、`clockDebt`（时钟存量）和 `backgroundRoots`（app 里自建 context 的文件）：多一条没登记的失败，登记了却已经不存在也失败。

契约套件的“不适用”声明（2.3 节）是另一种同样关着失败的名单：提供方缺一项能力就得写明理由，不写失败；写了却其实有这项能力，也失败。

SKIP 名单已经按同样规则检查，e2e-frontend 的预期错误白名单也是（2.7 节）。**规划中**：有意差异登记。

### 1.3 测过不等于接上

覆盖率高的代码不一定在二进制里。替身让测试通过了，也不说明真实现是同样的行为。具体有三种情况：

- 包的单测都过了，二进制却从来不组装它。功能在用户那里等于不存在。要发现这种情况得查可达性：`ratchet.sh` 的 `deadcode` 规则列出没有一个二进制到得了的函数，只许变少（**已强制**，5.3 节）。
- 替身和真实现不一致。例子：`conversation/app/fake_branches_test.go` 里的替身读一个不存在的分支时返回 `ErrBranchDeleted`，`conversation/data` 的真实现返回空结果。所以 app 层测试测到的是真实现根本不会出现的行为。对策是替身跑和真实现同一套契约（2.3 节）。
- 用例层先做的校验挡住了仓储层的并发守卫，守卫分支一次都没执行过。仓储的条件更新没命中时怎么分类错误（比如分清“已删除”和“序号冲突”），要绕过用例、直接调仓储方法，用过期的视图去测。

### 1.4 旧系统的兜底和旧测试是资产

重写最容易丢的是旧系统兜住异常的那些位置：panic 转成失败结果、坏数据块跳过而不是断开连接、空参数补成 `{}`。新代码把这些逻辑挪了位置，新位置却没接上，所有新测试照样全绿，因为没有一条测试知道那里本该有兜底。所以：

- 迁移一块功能，验收用的是旧测试名清单。每一条要么标“已移植（新测试名）”，要么写明“不再保留（理由）”。清单是 `docs/legacy-tests.tsv`，archtest 的 `TestLegacyTestsHaveOwners` 查每个替身测试函数都存在（**已强制**）。没标完的不能合并这一条还没有检查（**规划中**）。
- 在旧系统原本是一整块的地方插了接缝，接缝两边的语义都照旧实现来定。旧实现的边界用例（比如“文件大于一块”“继承用户的登录环境”）写进契约套件，替身和每个提供方都要过（**已强制**，以 `execenv/execenvtest/cases_host.go` 为例）。
- 旧系统新合了提交，对照录像就按新提交重录，不能把新行为登记成“有意差异”了事（第 4 节）。

### 1.5 门禁定义和计数器都放在仓库里

门禁跑哪几步、性能预算是多少、计数器怎么编，都要提交进 git，换一台机器、换一个人跑，结论都一样：

- `Makefile` 的 `verify` 是后端模块的门禁定义，CI 跑的也是它（**已强制**，第 8 节）。
- 每轮语句数、事务数、往返数在 difftest 一侧数：`difftest/pgwire` 是夹在被测服务和 PG 之间的计数代理，不需要服务端带任何计数构建；预算在 `difftest/load/budget.json`，`make -C difftest budget` 检查（**已强制**，第 3 节）。
- staticcheck 钉在 `Makefile` 的 `STATICCHECK_PACKAGE`（v0.8.2，即 2026.2.2），在宿主环境经 `go install` 编到临时目录，再对三个 `GOOS` 顺序复用，不依赖本机装的版本（**已强制**）；CI 会把它的分析缓存目录（`${XDG_CACHE_HOME:-$HOME/.cache}/staticcheck`）随 `static` 任务的 `GOCACHE` 一起缓存。更早的 2025.1.1、2026.1 读不了 go1.27 的导出数据，每个包都报 `export data version 5 is greater than maximum supported version 2`。

## 2. 测试分层

从下往上，每一层回答的问题不同。下面一层过了，上面一层才有意义。

| 层 | 回答的问题 | 位置 |
|---|---|---|
| 单测 | 一个包的规则对不对 | `**/_test.go` |
| 存储矩阵 | 同一段 SQL 在 SQLite 和 PG 上都对吗 | `store/storetest/matrix` |
| 契约套件 | 一个接缝的每个实现是否守同一份约定 | `**/*test` 包 |
| archtest | 包之间的依赖方向对不对 | `archtest` |
| e2e | 真二进制能不能跑通跨进程的保证 | `e2e` |
| difftest | 新系统的接口输出和旧系统是否逐帧一样 | `difftest/` |
| e2e-frontend | 旧前端连新系统能不能走完页面流程 | `e2e-frontend/` |
| 压测 | 同样负载下，代价和旧系统比怎样 | `difftest/load` |

### 2.1 单测

- **查什么**：一个包里的规则。只用标准库，表驱动，替身手写；不用断言库和 mock 库，archtest 规则 3 会拦。
- **命令**：`make verify-test`（依次跑 `verify-guard` 和 `verify-unit`，8.1 节）；`make verify-test P=1` 改并行包数（默认 2），`UNIT_PARALLEL` 改包内并行测试数（默认 2）。
- **怎样算过**：退出码 0（**已强制**）。
- **为什么默认 `P=2`、`UNIT_PARALLEL=2` 以及 CI 3 分片**：纯 Go 的 SQLite 驱动与 PostgreSQL 模板克隆在 `-race` 下过度并发会拖慢执行并挤占 4 核 runner 的单用例预算。各主要数据/集成包内启用 `t.Parallel()` 后，`Makefile` 以 `P × UNIT_PARALLEL = 2 × 2 = 4` 守住 4 路并发总预算（避免 `-p 4` 叠加默认 `-parallel 4` 在 4 核机器上触发 16 路争用），不放宽超时，也不减测试负载。`scripts/ci/unit-packages.sh` 按长任务优先（LPT）提前启动重型包，CI 的 `verify` 任务将其均匀拆成 3 个互不相交的分片并行跑在独立 runner 上，由 `TestUnitShardsPartitionAllPackages` 机械保证零遗漏、零重复。各主要数据/集成包接入 `matrix.Main` / `s3server.Main` 复用预迁移模板与测试容器。
- **已知缺口**：
  - 任何格式的预设地址用例跳过，门禁都会失败（**已强制**）。
  - 带 `e2e` 构建标签的文件，`go vet ./...` 和 `staticcheck ./...` 都看不到。`make verify-static` 另跑一遍带 `-tags "e2e race"` 的 vet 和 staticcheck（**已强制**）。
  - 模型自带搜索（`docs/web-search.md` 第 5 节）的请求和响应，自动化测试只对照文档写的假上游，没有真上游的录像。“回 OK 时还给不给来源”和子请求的 token 构成，google 实测过（同文 5.3：回 OK 时 0 条命中）；anthropic 官方直连和 openrouter 还没有实测（待核实）。provider 按次收的搜索费不在 token 价格里，用量页面不显示它。

### 2.2 存储矩阵

- **查什么**：凡是碰数据库的测试，都经 `matrix` 运行（涉及 E1–E5、E7 的用例在 SQLite 和 PG 上各跑一遍，其余编排/HTTP 用例用 `One`；详见 0.1、0.3 节）。单机版和桌面版用 SQLite，多实例部署用 PG，两种引擎都必须对。
- **四种用法**（`store/storetest/matrix/matrix.go`）：
  - `Run`：每种引擎各开一个迁移好的隔离实例，里面再套一层 `DB.Isolate`。
  - `One`：只开一个迁移好的隔离实例——有 `TEST_DATABASE_DSN` 跑 PG、无 DSN 跑 SQLite，设了 `MOCHY_REQUIRE_PG=1` 而缺 DSN 则失败；供不触及 E1–E5/E7 引擎差异的编排与 HTTP 测试用（0.1 节）。
  - `Fresh`：每调用一次就开一个全新实例。给 id 全局唯一的用例用。
  - `Reopen`：每次都打开同一份存储。测试自己先关再开，模拟进程重启。
- **隔离方式**：SQLite 一侧用临时目录。PG 一侧在测试服务器上新建一个 `mochy_t_<随机>` 库，测完 `DROP DATABASE ... WITH (FORCE)`。测试进程被强杀时清理不会执行，库会留在服务器上。
- **命令**：同单测，另外设 `TEST_DATABASE_DSN`（测试 PG 的管理连接，要有建库权限）。
- **怎样算过**：退出码 0，而且没有一个子测试因为 `TEST_DATABASE_DSN is not set` 被跳过。

**今天的状况**：

- 所有“缺 DSN 就跳过”的判断都经 `matrix.AdminDSN`（`store/storetest/matrix/matrix.go`）：`PGDatabase`、`Run`、`One`、`Fresh`、`Reopen` 经它，e2e 的 S4（`pgEngine`）、S15 也经它。没设 `TEST_DATABASE_DSN` 时：
  - 设了 `MOCHY_REQUIRE_PG=1`：`t.Fatalf("TEST_DATABASE_DSN is not set and MOCHY_REQUIRE_PG=1")`，测试失败（**已强制**）。只认值 `1`。
  - 没设：`t.Skipf("TEST_DATABASE_DSN is not set")`，PG 一侧跳过，`go test` 照样打印 `ok`（**可跳过**）。本地不设变量时行为和以前一样。
- `make verify` 带 `TEST_DATABASE_DSN` 时自动导出 `MOCHY_REQUIRE_PG=1`；不带时保留调用者自己的设置，所以 `MOCHY_REQUIRE_PG=1 make verify` 在没有 DSN 的机器上会失败。CI 的 `backend` 工作流两个变量都设。`matrix.TestAdminDSN` 用子进程验证这三种情况，`TestOne` 另用子进程验证 `One` 在 `MOCHY_REQUIRE_PG=1` 且缺 DSN 时直接失败而不回落 SQLite。
- 另有两处检查“设了变量、PG 却没跑”：`store/storetest/matrix/matrix_test.go` 的 `TestRun`、`TestOne`，和 `work/data/harness_test.go`。
- 不经 `make`、也不设 `MOCHY_REQUIRE_PG` 手跑时，确认办法仍是数 SKIP。跑的时候要加 `-v`，并把输出全部存下来：

  ```sh
  GOWORK=off go test -race -count=1 -p 4 -v ./... 2>&1 | tee pg.log
  grep -c 'TEST_DATABASE_DSN is not set' pg.log   # 必须是 0
  ```

  要在整份输出里 grep 这句跳过原因。原因打印在 `=== RUN` 和 `--- SKIP` 两行之间，只看 `--- SKIP` 附近那一行会漏数。

**PG 测试纪律**：

- 用一个专用的测试 PG 实例：数据放 tmpfs，关 fsync。不要用好几个项目共用、积压着别人旧库的开发实例。那种实例上负载一高，建库删库就超时，看上去像大面积回归，其实是服务器被拖垮了。difftest 和 e2e-frontend 在代码里直接拒绝那个共享实例（`ErrSharedServer`，在 `difftest/oldsys/pg.go` 和 `e2e-frontend/launch/pg.go`）。
- 管理 DSN 从代码里取，别手抄：`export TEST_DATABASE_DSN="$(grep -o 'postgres://[^"]*' difftest/oldsys/pg.go)"`。difftest 自己读的是 `DIFFTEST_PG_ADMIN_DSN`，不设就用同一个默认值。
- e2e-frontend 不带 PG 驱动，建库删库靠 `docker exec` 进容器跑 `psql`。容器名写死在 `e2e-frontend/launch/pg.go` 的 `PGContainer` 里，所以 pg、multi、old 三种模式只能用这个容器。
- 每个测试独占一个库，只能保证数据互不影响，挡不住负载互相干扰。跑之前看一眼测试实例的 `/dev/shm` 用了多少，残留的库太多就清理，或者另起一个实例。
- **镜像与排序规则**：生产环境为 Debian 12 glibc PostgreSQL 17（libc `en_US.utf8`），CI 与 `internal/e2e` 测试 PG 已统一切换为同源的 Debian glibc `postgres:17`（不再使用 alpine/musl）；SQLite 按字节序与 ASCII 大小写折叠，PG 按 glibc 区域规则和 `ILIKE` 折叠。非 ASCII 搜索差异和游标翻页已由 `internal/activity/data` 的 `TestSearchNonASCIICaseFolding` 和 `TestSessionCursorPaginationWithNonASCIITitles` 在双引擎上钉住（**已强制**）；不同引擎对非 ASCII 大小写折叠的行为差异属于三形态间的已知缺口，按现状记录。

### 2.3 契约套件

- **查什么**：一个接缝（可替换实现的接口）的每个实现都跑同一套用例。新加一个提供方，只要调一次套件的 `Run`，就能证明它和已有的实现等价。
- **怎样算过**：随单测一起跑，全过（**已强制**）。

今天的套件和在跑的实现：

| 套件 | 接口 | 在跑的实现 |
|---|---|---|
| `store/storetest` | 存储 `store.DB` | `store/sqlite`（`TestContract`）、PG（`matrix_test.go` 的 `TestPGContract`）；注入故障的 `RunRedo` 在 `store/sqlite`、`store/pg` 各跑一遍 |
| `store/storetest/bustest` | 唤醒传输 `hintbus.Bus` | `store/sqlite`、`store/pg` 的 bus（`TestBusContract`）；Redis bus `store/hintbus/redisbus`（miniredis 上的 `TestBusContract`、`TestDegradedBusContract`，真 Redis 容器上的 `TestRealRedisContract`）；只在测试里的劣化 bus（`TestDegradedBusContract`，两种引擎各一遍） |
| `blob/blobtest` | 文件存储 | `blob/localfs`、`blob/s3`（MinIO 兼容容器上的 `TestContract`；设了 `BLOBTEST_S3_URL` 时另在真实端点上跑 `TestContractOnEndpoint`），以及套件里自带的内存实现 |
| `execenv/execenvtest` | 执行环境 | `execenv/fake`、`machine/execenv` |
| `toolrt/toolrttest` | 工具运行时 | `tools/app` |
| `agent/contracttest` | agent 的存储端口 | `agent/data/sql`（两种引擎） |
| `identity/identitytest` | 身份 | `identity/local` |
| `egress/egresstest` | 出网 | `egress/direct` |
| `model/app/credtest` | 凭据来源 | `model/data/credenv`、`model/data/credsealed`；套件里的内存实现给其他测试当替身用 |
| `tools/web/webtest` | 联网工具 | 抓取：`tools/web/httpfetch`（托管后端的抓取不跑这套，在各自子包里对 httptest 假端点测）；搜索：`tools/web/firecrawl`（httptest 假上游），另有套件自带的参考实现 |
| `kernel/clocktest` | 时钟 | `kernel/wallclock`、`kernel/logicalclock` |

Redis bus 的真 Redis 用例要 docker（D-h3-2）：

- docker 起不了容器时，`TestRealRedisContract` 跳过，原因写在跳过信息里（**可跳过**）；miniredis 上的用例照常跑。
- 经服务端走 Redis 的几条都用进程内的 miniredis，不要 docker，不会跳过（**已强制**，PG 部分要 `TEST_DATABASE_DSN`）：`cmd/server` 的 `TestSmokeRedisPostgres`（配了 `--hint-bus-url` 就订阅本实例的频道）、`TestRunHintBusRefused`（连不上、配在 SQLite 上、别的开头，都启动失败、退出 1，报错不带密码），`host/domain` 的 `TestPlanHints`，e2e 的 `TestStopOnHolderAndOnPeerRedisBus`。
- 设了 `MOCHY_REQUIRE_REDIS=1`：没 docker 时 `t.Fatalf("docker is not available and MOCHY_REQUIRE_REDIS=1 ...")`，测试失败（**已强制**）。只认值 `1`。`redisbus.TestRequireDocker` 用子进程（PATH 里找不到 docker）验证三种情况。
- `make verify` 不自动设它，因为没有哪个输入能推出“这里该有 docker”；要的时候显式传，比如 `make verify MOCHY_REQUIRE_REDIS=1`。CI 的 `backend` 工作流设它。镜像固定为 `redis:8.10.2-alpine`，第一次跑要能拉到。

`blob/s3` 的真存储用例也要 docker（D-mp43-9）：

- 用例：`blob/s3` 的 `TestContract`、`TestPrefixOnMinIO`、`TestPresignEndpointOnMinIO`，`cmd/server` 的 `TestSmokeS3SQLite`、`TestSmokeS3Postgres`（后者另要 PG）。都经 `blob/blobtest/s3server.Start` 起一个 tmpfs 上的容器。
- docker 起不了容器时，这些用例跳过，原因写在跳过信息里（**可跳过**）；`blob/s3` 用假 S3 的用例（前缀、presign 端点、创建结果）照常跑。
- 设了 `MOCHY_REQUIRE_S3=1`：没 docker 时 `t.Fatalf("docker is not available and MOCHY_REQUIRE_S3=1 ...")`，测试失败（**已强制**）。只认值 `1`。`s3server.TestRequireDocker` 用子进程验证三种情况。
- 和 Redis 一样，`make verify` 不自动设它，要的时候显式传：`make verify MOCHY_REQUIRE_S3=1`。CI 的 `backend` 工作流设它。镜像固定为 `pgsty/silo:RELEASE.2026-10-18T00-00-00Z`（minio/minio 已从 Docker Hub 和 quay.io 撤下），第一次跑要能拉到。

Docker 沙箱 `execenv/docker` 的真容器用例也要 docker（D-mp41-2）：

- 用例：`execenv/docker` 的 `TestContract`（整套 `execenvtest`，含 `KillTree`）、`TestProcess*`、`TestRecovery*`。都经 `execenv/docker/dockertest.New` 连本机 daemon（`DOCKER_HOST` 或 docker CLI 当前 context），镜像是默认的 `debian:bookworm-slim`，标签前缀 `mochytest`，用完删容器。
- 连不上 daemon 时，这些用例跳过，原因写在跳过信息里（**可跳过**）；假 client 上的用例（`TestWaitExec*`、`TestReadTarFile_*`、文件浏览路径、`limitedWriter`）照常跑。
- 设了 `MOCHY_REQUIRE_DOCKER=1`：连不上时 `t.Fatalf("docker is not available and MOCHY_REQUIRE_DOCKER=1 ...")`，测试失败（**已强制**）。只认值 `1`。`dockertest.TestRequireDocker` 用子进程（`DOCKER_HOST` 指向不存在的 socket）验证三种情况。
- 和 Redis、S3 一样，`make verify` 不自动设它，要的时候显式传：`make verify MOCHY_REQUIRE_DOCKER=1`。CI 的 `backend` 工作流设它，第一次跑要能拉到镜像。

**“不适用”要写理由**（**已强制**）。以前提供方少填一个钩子，依赖它的用例就悄悄跳过，“注销后旧凭据失效”“跨实例认可”这类保证就没人查了。现在 `identitytest`、`egresstest`、`execenvtest`、`credtest`、`bustest`、`blobtest` 都经 `testkit/contract` 判一项能力在不在：

- 提供方没有这项能力，又没在 `NotApplicable` 里写理由：失败。
- 写了理由，提供方其实有这项能力：失败，提示删掉声明。
- 写了一个套件不认识的能力名：失败。
- 写了理由的：整个用例依赖它就跳过，跳过信息就是理由；只有用例里的一步依赖它，就记一行日志、跳过那一步。`-v` 跑能看到每一处少查了什么。

现在声明为 `open:` 的只有一处：`machine/execenv` 的测试台没有吊销机器的钩子，`RevokeDuringRead` 在真实的机器提供方上没跑（替身上跑）。

写法上的要求：

- store 契约的每个用例写明一条接缝保证，比如事务、唤醒提示、日志、围栏、租约、存活、COMMIT 结果不确定时重做。
- 套件按提供方的能力挑用例跑。提供方缺的每一项能力，都要在 Fixture 的 `NotApplicable` 里写明理由（键是能力名，通常就是钩子的字段名），见下一节。
- 和提供方无关、由用例本身决定的跳过（只在某种引擎上成立的 store 用例、劣化索引按约定不精确的 work 用例），理由写在跳过的那一行。
- 契约套件、替身和 `testkit/` 只许测试 import。archtest 规则 5 查这一条。

已知缺口：

- **替身不跑契约（规划中）**：仓库里带 `fake` 的测试文件约 60 个，大多只有注释在描述契约，1.3 节的分叉就出在这里。每个 app 包的端口要配一个契约包，替身和 `data/` 下的真实现都调它的 `Run`；也可以改用内存 SQLite 上的真实现，把替身删掉。
- **契约只证明实现彼此等价，不证明和旧系统等价**。接缝的语义要从旧实现来（1.4 节）。

### 2.4 archtest

- **查什么**：包之间的 import 关系，也查测试文件和带构建标签的文件。分层和边界规则靠它挡住，不靠评审时记得。它只有 `_test.go` 文件，所以没有别的包能 import 它。
- **命令**：`GOWORK=off go test -count=1 ./internal/archtest`。要跑整个包，单独选 `TestArchitecture` 会漏掉其他规则。规则本身一两秒；整包还跑防腐脚本（第 5 节），deadcode 要多花十几秒。
- **加载方式**：两种。
  - import 规则用 `go/parser` 只解析 import，测试文件和带构建标签的文件都算。跳过 `testdata`、`vendor`、以 `.` 或 `_` 开头的目录，以及有自己 `go.mod` 的嵌套模块（`archtest/load_test.go`）。
  - 类型级规则（第 10、14、15 条）用 `go/types` 对模块的生产代码做类型检查：本模块的包从源码查，其余的包读 go 命令的导出数据（`archtest/typed_test.go`）。导出数据里没有未导出的类型，所以本模块必须从源码查。只看当前平台和默认构建标签下的文件。
- **怎样算过**：整个包全过。规则以代码为准，设计文档不再另抄一份白名单。

今天强制的规则（**已强制**，都按代码核对过）：

1. **分层**（`rules_test.go` 的 `rule1`）：跨上下文的 import 只能指向层号更低的上下文，而且只能 import 它的 `app` 或 `domain`；层号 0 的包对外都开放；它自己出了本目录只能 import 层号 0 的包。同一个上下文里，`app`、`domain` 不能 import 自己的 data 层或入口包，`domain` 也不能 import 自己的 `app`。`store/query` 只给 data 层用；`internal/e2e` 同样禁止 import `store/query`（现有 3 个文件登记在 `e2eQueryAllow` 双向棘轮中：`dbfault_test.go` 集中造数/故障注入夹具以及 `firstattempt_test.go`、`machine_channel_test.go` 两处具名例外；新增即失败，移除导入后未同步删名单也失败）。`host` 和 `cmd` 合起来算组合根，可以 import 任何包。层号表在 `testkit/layers/layers.go`。
2. **上下文之间不成环**（`closure_test.go` 的 `unitCycles`）。Go 本身只禁止包之间成环，这一条把范围扩大到上下文。
3. **domain 纯净**（`rule2`）：`domain` 包，以及 `kernel`、`runevent`、`rec`、`tool`、`msg/wire` 这几个纯 Go 包，不管直接还是间接，都不能碰到 eino 或任何第三方包。
4. **第三方白名单**（`rule3`）：eino 只能出现在 `einoPkgs` 列出的包里（模块根、`msg`、`toolrt`、`model/app`、`model/data/protocol`、`run/app/loop`、`tools/app`、`inbox/tool`、`agent/skilltool`、`memory/tool`、`memory/data/llm`、`run/delegatetool`）。pgx 只在 `store/pg` 和 `store/storetest/matrix`，modernc sqlite 只在 `store/sqlite`，yaml 只在 `cmd/server` 和 `agent/app`（Skill front matter），webp 只在 `tools/app`，go-redis 只在 `store/hintbus/redisbus`，miniredis 只在它、`cmd/server` 和 e2e 的测试里。测试里不许用断言库和 mock 库。
5. **形态提供方只能由 `cmd` 挑**（`rule4`）：`store/pg`、`store/sqlite`、`store/hintbus/redisbus`、`blob/localfs`、`blob/s3`、`identity/local`、`identity/builtin`、`identity/oidc`、`execenv/docker`。`cmd/desktop` 不许链接 `store/pg`、`store/hintbus/redisbus`、`blob/s3`、`identity/oidc`、`execenv/docker`，也不许链接 pgx、go-redis 和 AWS SDK（`aws-sdk-go-v2`，只有 S3 提供方用它）。`cmd/server` 链接 Redis bus 和 go-redis，只在配了 `--hint-bus-url` 时用（D-redis-1）。
6. **测试专用包只给测试用**（`rule5`）：契约套件、替身、`testkit/`、`e2e`、`archtest`。
7. **时钟分层**（`clock_test.go` 的 `TestClockLayering`）：`domain` 和 `app` 层不能直接读墙钟，也不能等真实时长（`time.Now`、`time.Sleep`、`time.NewTimer`、`context.WithDeadline` 等），只能经 `kernel.Clock`。data 层可以用计时器和 `Sleep`。例外只能登记在 `mechanismTempo` 里，按棘轮管：多出一处没登记的调用失败，登记了却匹配不到调用也失败。
8. **`go.mod` 不许打开 `asynctimerchan`**（`TestGoModKeepsSyncTimers`）：时钟契约依赖同步的计时器通道。
9. **只有 execution 写“停止中”状态**（`stopping_test.go` 的 `TestOnlyExecutionWritesStopping`）：给 `StateStopping` 赋值、在复合字面量里写它、或者 SQL 里 `SET state = 'stopping'`，都只许出现在 `execution` 里。读和比较不受限。
10. **组合根不持有适配器**（`wire_test.go` 的 `TestWireHoldsNoAdapters`）：`host/`、`cmd/` 里的任何类型，导出的和未导出的都算，实现了某个上下文（不是 host 自己）声明的接口就失败；实现了 `host/compat` 自己声明的接口、同时字段持有别的上下文 data 包里的类型，也失败。
11. **只有结束函数结束执行**（`endtree_test.go` 的 `TestOnlyEndTreeEndsExecutions`）：聚合的 `End(head, lease, outcome, result, at)` 只许在 `execution/app/endtree.go` 里调用；`execution/domain` 自己的命令除外（D-r4-3）。
12. **只有二进制在 internal/ 外面**（`layoutpath_test.go` 的 `TestOnlyBinariesOutsideInternal`）：除 `cmd/` 外的每个包都在 `internal/` 下。
13. **层号表覆盖所有顶层目录**（`rules_test.go` 的 `ruleLayers`，在 `TestArchitecture` 里）：顶层目录既不在 `testkit/layers` 的层号表里、也不在 `unlayered` 名单（`archtest`、`e2e`、`testkit`，都只有测试代码）里，就失败。名单里的目录已经没有包了也失败。
14. **向上实现只许在登记点**（`points_test.go` 的 `TestUpwardOnlyAtRegistrationPoints`）：一个上下文里的类型实现了层号更低（或同层）的另一个上下文声明的接口，这就是低层调高层的一条边，import 规则看不见。只有接口登记在 `registrationPoints`（每条写理由）时才放行。L0 定义包的接口不算，提供它们本来就是 L0 的用途。今天的登记点只有 `model/app.Notices`。
15. **不许只由别人的 data 实现**（`TestNoDataOnlyPorts`）：一个接口在声明它的上下文以外，所有实现都是别的上下文的 `data` 类型，就失败。这是用结构类型去接别人的 data 层，绕开了规则 1。

16. **时钟和入口规则**（`TestClockLayering`）：worker、httpapi、sse、compat、机器传输等入口也查时钟调用；app 的 `context.WithTimeout` 纳入检查，存量由 `clockDebt` 只减不增。
17. **纯规则不碰进程环境**（`TestHardBans`）：domain/app 不读环境变量，domain 不打日志，app 不在 `backgroundRoots` 之外自建根 context。
18. **模型规则**（`TestModelRules`）：默认 HTTP transport 只克隆、不替换；模型层不叠加 eino 重试；渠道名称仅出现在配置预设和它的读取器里（生产代码里不按渠道名分支；`TestTestNamesNameNoChannel` 对测试函数名同样不许带渠道名，预设表和读取器自己的测试文件除外）。格式名称不算渠道名称。
19. **独立的协议实现只用标准库**（`rules_test.go` 的 `rule6`）：`standalone` 名单里的包（今天只有 `agui`）连同它们的测试，只能 import 标准库和自己目录下的包，`kernel` 也不行。它们实现的是公开规范，给任何程序用，原样搬出本模块就能单独发布。
20. **文档测试名与代码同源**（`docrefs_test.go` 的 `TestVerificationDocTestsExist`）：`docs/verification.md` 正文反引号中引用的完整现行 `Test\w+`（含 `pkg.Test\w+`，排除通配符与代码块命令）必须存在于仓库测试源码中。

14、15 和第 10 条用 `types.Implements` 判，参数和返回值类型都要对上，未导出的类型也算，值和指针的方法集都看；测试专用包不算。这三条是硬禁止，没有例外名单：任何一处违规都失败。

另外有几条元测试，用构造出来的输入检查规则本身判得对不对：`TestRules`（含层号表与 `e2e` 禁查表）、`TestE2EQueryRule`、`TestVerificationDocCheck`、`TestTestImports`、`TestClockRules`、`TestStoppingWriteRule`、`TestLoadSeesTestsAndTaggedFiles`，以及 `TestTypedRules`：在临时目录里建一个小模块，走同一条加载路径，每条类型级规则各有一个必须报出的样本（未导出类型、指针接收者、只有方法名和参数个数相同的不算）。

已知缺口（读代码推出来的，都没有测试覆盖）：

- **测试专用包按名字猜**：路径里任何一段以 `test` 结尾、而且比 4 个字符长，就算测试专用。叫 `latest` 的生产包会整包逃出分层和时钟规则（**规划中**：按 `_test` 包名和 `testkit` 路径精确判定）。
- **函数类型注入和回调不算边**：14 条只看接口。低层声明一个函数类型或带函数字段的结构，由高层填进去，今天没有检查（`work` 的结束钩子、`inbox/app.Listed` 的回调都是这种）。
- **类型级规则只看当前平台**：`go list` 按本机的 GOOS、GOARCH 和默认构建标签挑文件，只在别的平台上编译的文件不查。
- **层号 0 内部不比较层号**：层号 0 的子包对所有上下文开放，彼此之间不做细粒度方向约束。

### 2.5 e2e

- **查什么**：`TestMain` 用一条多目标 `go build` 命令先把 `cmd/server`、`cmd/desktop` 和 `cmd/mochy` 三个二进制真正编出来（共享同一张构建图，公共依赖只编一次），作为子进程启动，只通过 HTTP 和 SSE 驱动。假上游用 `testkit/fakeoai`。它证明的是跨进程的保证：进程被杀后能被接管、暂停的旧持有者写不进去（围栏）、SIGTERM 时排空、断线续读。
- **命令**：`make verify-e2e`（包内并行上限默认 2，常规 CI 传 `E2E_PARALLEL=3`，见 8.1 节）。文件都带 `//go:build e2e`，直接 `go test` 时不加 `-tags e2e` 就什么都不跑。测试二进制带 `-race` 时，编出来的服务和客户端进程也带 `-race`（`e2e/main_test.go` 的 `build`）。独立用例用 `t.Parallel()` 在 `-parallel $(E2E_PARALLEL)` 上限下并发运行。短租约只用于触发接管、按结果验收的用例可并发。涉及 `t.Setenv`、排空或推送延迟等墙钟敏感断言、大负载压测、端口重启或独立回滚门禁的用例保留顶层串行。无人在线后重启的计时用例只在组内并行跑 SQLite 和 PG。
- **用例**：S1 流式回复加续读、S6 并发分支、S12 排空让出后续跑已合并在 `TestS15SameTranscriptOnBothEngines` 中同时验证 SQLite/PG 转录等价（无 PG 时跑 SQLite 主干）；另有 S4 接管与围栏、S10 desktop 本机执行（只在 darwin 和 linux 上跑）、并发准入、提问作答与超时、第二个进程启动不推后离开计时与无人存活时重开、超出宽限退出、排空期间排队、在持有者和非持有者上停止（唤醒走 NOTIFY 和走 Redis 各一遍）、cloud 形态（`TestCloudForm`：PG、S3、OIDC 组装起来，模型请求连不到私网，本机身份或本地 blob 起不来）和回滚兼容（`TestRollbackCompat`，只由 8.3 节的脚本带上一版二进制跑，平时跳过）。
- **写法**：
  - 存活 TTL、续期间隔、宽限期都是正式启动参数，e2e 传短值，秒级就能跑完。不加测试专用钩子，生产和测试走同一条代码路径。
  - S4 要两种杀法。SIGKILL 只能证明能接管；SIGSTOP 等到存活记录过期、再让它恢复，才能证明过期的持有者写不进去。
  - e2e 只读服务端对外给出的东西，不读库。行数与内部审计断言放在对应包的测试里。
  - 等待目标事件时，中间帧不重置超时，完整帧的 JSON 解析失败就报错。问答和换源用例把流式回复与同一轮的历史、运行结果和活动列表对照。停止用例在两个实例上都检查取消终帧，再到另一实例核对半截回复。
- **怎样算过**：带 `TEST_DATABASE_DSN` 全过（**已强制**，前提是跑了）。整轮验证跑一遍；连跑两遍放在手动触发的重复检查里（8.1 节）。
- **已知缺口**：
  - 没设变量时，PG 部分跳过；设了 `MOCHY_REQUIRE_PG=1` 则失败（同 2.2 节）。
  - e2e 已退掉 `-overlay` 改写二进制：持续 503 重试与断流撤回全量矩阵（`TestUpstreamKeeps503`、`TestBadUpstreamStreamsRetryAndDiscard`）以及聚合渠道公开路由/超时/停止/切换矩阵已下沉到 `host/wiretest`（`upstream_retry_test.go`、`aggregate_test.go`）在完整黑盒装配加 `fakeoai` 上全量覆盖，聚合私有审计表双引擎对账（`TestAggregatePublicBillMatchesSourceAudit`）放在白盒 `host/wire`（`aggregate_audit_test.go`）；同一套持续 503 语义也由 `host/wire` 的 `TestErrorTextSameInRetryFallbackAndRunError` 钉住。正式未改写二进制上不跑 10 次真实退避等待（约两分半钟），e2e 仅保留正式二进制上的主干（含 `TestBadUpstreamStreams` 单次断流自动重试撤回与 `TestAggregatePublicBillAndBalance` 计费余额闭环）与外部黑盒观测。

### 2.6 difftest

- **查什么**：同一份脚本先在旧系统上跑，把全部 HTTP 响应、SSE 事件和打到上游的请求录成 `difftest/testdata/golden/*.json`（录像）；再在新系统上跑同一份脚本，逐帧比较。比较前做归一化：id 换成按出现顺序编号的占位符，时间、时长、主机信息、月份（如 `June 2026`：WebSearch 的描述里写着当月）换成固定记号，SSE id 按“关系”比；执行环境信息里 `Meta` 的成员按键排序（旧系统用 sonic 写 Go map，Go 1.26 下每次运行的顺序都不同，结构体字段的顺序是定的，不排）；活动列表里一棵树的分支按创建时间先后读，收件箱条目按 id 读（旧系统按会话 id 排，聊天开的分支的 id 是请求的哈希，不是规则；新系统有意按创建顺序）。Go 1.27 起 sonic 退回 `encoding/json`，顺序是排好的，所以用 1.27 的笔记本上 `make check` 看不到这件事，在 1.26.0（各 `go.mod` 写的版本）下才会红；本机复现要设 `GOTOOLCHAIN=go1.26.0` 并先清掉 `difftest/.cache/bin`（二进制按提交缓存，不按工具链）。打到上游的请求录角色、正文、工具调用，以及请求带的工具定义（`fakeup.Request.Tools`：按发送顺序的名字、描述、参数 JSON schema；系统提示词不录）。和新系统对照时，同一 lane 同一序号的两条请求的工具先配对（`compare.PairTools`）：顺序只比两边都有的工具，记成一个 `tools.order`；定义按名字放在 `tools.defs.<名字>` 下，少了一个工具或改了一处描述各报一处。场景定义在 `difftest/scenario/`，`All()` 列出全部场景，`Long()` 另列 `s19-long-session`（只有 `make long` 跑）。`StartServer.Web` 让两边都配上 firecrawl 搜索后端，地址指向假上游（假上游不应答 firecrawl 的路由，所以没有请求离开本机）；`StartServer.Skills` 把技能写进本次运行目录，作为两边的全局技能目录。
- **命令**（`difftest/Makefile`，超时 60 分钟）：

  | 目标 | 做什么 |
  |---|---|
  | `make record` | 在旧系统上跑全部场景，重录录像 |
  | `make check` | 旧系统再跑一遍和录像比，再验证手改过的录像能被发现 |
  | `make stable` | 旧系统每个场景跑两遍，两遍必须一样 |
  | `make diff` | 新系统对着录像跑（`TestDiff`） |
  | `make long` | 只跑 `Long()` 里的场景：旧系统对录像、旧系统自己跑两遍、新系统对录像（`TestLongOld`、`TestLongStable`、`TestLongDiff`）。其他目标和 CI 都不跑它们；热缓存下约 4 秒，冷编两边的二进制要 2 到 3 分钟 |
  | `make record-long` | 在旧系统上重录 `Long()` 的场景 |
| `make migrate` | 旧系统写历史，新系统导入，两边回答同一批读请求（`difftest/migrate` 的 `TestImport*`）；缺旧检出判失败 |
  | `make unit` | 只跑 difftest 自己的单测（`-short`） |
  | `make static` | gofmt（除 `.cache/`）和 vet |
  | `make budget` | 新系统 HEAD 和参照树并排压，每轮语句、事务、往返数按差值对预算（第 3 节） |
  | `make budget-computer` | 同上，负载的工具轮经 `exec_command` 在配对电脑上跑一条超过 5 秒轮询的命令，对 `load/budget.json` 的 `computer` 行；不在默认门禁里，短式用 `DIFFTEST_BUDGET_RUNS` 减少配对数 |

  环境变量：`DIFFTEST_OLD_SRC` 指旧系统源码的只读检出，`DIFFTEST_NEW_SRC` 指新系统源码，`DIFFTEST_PG_ADMIN_DSN` 是测试 PG，`DIFFTEST_KEEP=1` 保留每次运行的库和目录，`DIFFTEST_REQUIRE_OLD=1` 让缺旧检出或缺 `TEST_DATABASE_DSN` 的 `difftest/migrate` 和 `e2e-frontend/launch` 用例判失败而不是跳过（`make migrate` 带它）。旧系统源码树有未提交改动时，拒绝编译（`ErrDirtySource`）。
- **怎样算过**：`make diff` 和 `make unit` 全过。`TestDiff` 的判法（`difftest/harness_test.go`）：
  - 没写 `KnownNewDiff`、结果不一致，或者新系统在某一步停下（`drive.ErrUnsupported`）：失败（**已强制**）。
  - 写了 `KnownNewDiff` 的场景必须同时写 `KnownNewStop`（一个步骤类型，指场景里第一个这种步骤），`TestEveryScenarioIsDocumented` 查两者同在。它放过的只有一种结果：新系统在这一步以“不支持”停下，只记日志（**已强制**）。
  - 写了 `KnownNewStop`，新系统却跑过了这一步：结果一致就失败，提示删掉；不一致也失败，因为差异已经不是这条说明写的那一种，要改写或删掉。停在别的步骤也失败（**已强制**，判法在 `judgeDiff`，`TestJudgeDiff` 逐条钉住）。
  - 登记在 `compare.Registry` 里的有意差异，先还原再比其余部分，报告里单独列出（**已强制**，第 4 节）。只有新系统才发的一整帧或列表里的一个元素（比如流上的 `context_state`、上游请求里压缩纪元的提示消息）登记成“插入”：旧值写 `<missing>`、路径为空（整帧）或以列表的 `*` 结尾，比较前先从新系统一侧拿掉，后面的帧和元素才对得齐。每个通道或列表只拿掉规则认可的第一个，重复的照样报出；纪元提示还必须紧跟在一条用户消息之后，放到历史开头也报出。太长、不便内联的确切文本（改写过的工具描述、新增工具的定义）放在 `difftest/compare/intended/`，按原值比。
  - 新系统跑完了、只是工具定义和旧系统不同的，登记在 `compare.KnownNew`：每条限定路径和新旧值，写明由哪项工作消除；新系统比旧系统多出来的差异是回归，修新系统，不登记，发布门要求这张表是空的。它在 `compare.Registry` 之后还原，报告里以 “known new-server difference” 单独列出。完整跑一遍 `make diff` 后，哪条一处也没用上就失败，提示删掉（**已强制**）。
- **测试台自己的测试**（**已强制**，都在 `make unit` 里）：
  - `TestEditedGoldenFrameIsReported`：手改录像里的一帧，比较必须恰好报出这一处。
  - `TestEditedGoldensAreReported`、`TestEditedRuleFrameIsReported`：按某条业务规则改坏录像，必须被报出来。
  - `TestGoldensKeepTheirRules`、`TestPhase3GoldensKeepTheirRules`：录像里必须真的有它要证明的那条规则的帧。
  - `TestGoldensKeepTheOffsetInvariants`：旧系统的录像也要满足 SSE id 的约定。
  - `TestGoldensKeepTheirTools`：录像里的工具按旧系统的顺序；`TestEditedGoldensAreReported` 里把工具改成按名字排、改一处参数描述，都必须被报出来。
  - `TestPairTools`、`TestKnownNew`：配对后顺序、缺失、定义改动各报一处；`compare.KnownNew` 的每类登记各有一个“形状对、值或上下文不对”的样本，必须照样报出。
  - `compare/checks_test.go`：插入只拿掉规则认可的第一个帧或元素，重复的、位置不对的照样报出，拿掉后 id 重新编号；内容时间、历史附加字段、指令哈希、纪元提示、技能迁移、会话工具、子 agent 说明各有形状对、值或位置不对的样本，必须照样报出。
  - `TestEveryScenarioIsDocumented`：名字不重复，`Assets`、`Steps` 不为空；写了 `OldKnownBug` 就必须同时写 `Intended`。
  - `TestIsolation`、`TestSharedServerIsRefused`。
- **已知缺口**：
  - **遇到不支持的步骤，整个场景都不比**：`diffReport` 遇到 `drive.ErrUnsupported` 直接返回“stopped”，连这一步之前已经跑完的帧也不比（**可跳过**）。接电脑的 s1、s2 已经不停（D-s12-7），今天没有场景停在中途。**规划中**：把已经录到的前缀和录像里同样长度的前缀照常比较。
  - **`KnownNewStop` 只限定停在哪一步**：停下之前那段已经跑完的帧不比，挂着它的场景前缀里的回归看不见（上一条）。
  - ~~**接了执行环境的工具列表没比过**~~：s1、s2 接电脑跑到模型调用（D-s12-7），有执行环境时的工具列表两边一致。以下是当时的说明：接电脑的三个场景停在 `StartComputer`，其余场景都不接电脑，所以模型在有执行环境时看到的工具（比如按 `Needs` 过滤的 Grep）从没比过。新系统服务端没有一种两边都能给的环境：没有 Docker 提供方（MP-41），也没有配对和电脑连入的路由（MP-44）。desktop 的本机是另一种部署形态（只有 SQLite、不读部署配置、挂载要审批），旧系统里没有对应的东西，拿它比不公平。MP-44 落地后补一个接电脑、走到模型调用的场景。
  - **web 工具和 activate_skill 只比定义**：`s17-web-skills` 不调用它们。调用 web 工具得先把假后端做出来；activate_skill 的结果里有技能目录的绝对路径，两边的目录不同，得先把路径归一化才能比。
  - **`Poll` 只比结果，不比耗时**：超时也只记一笔，不让步骤失败（`scenario/steps.go`）。`Poll.Feeds` 让一次轮询同时等设备：`Follow` 把活动流开成又一台设备，帧像客户端那样折成列表（快照整体替换，增量只在版本更新时替换那棵树，没有条目的树或墓碑不列出），帧本身不录；轮询在字段到位后还要每台设备都显示 GET 返回的那份列表，落后的设备等它自己的下一帧，不靠睡眠，一直落后就在步骤结果里写 `behind` 并点名（s18 用它在每一步后查两台设备和列表读者收敛）。“写完马上看得到”这类时效 difftest 管不住，要靠 e2e-frontend 和压测。
  - ~~**SSE id 不查重复**~~：新系统一侧（`make diff`、`make migrate`）用 `compare.StrictOffsets`，id 要严格递增，同一个 id 出现两次也报（**已强制**，`TestStrictOffsets`）。旧系统的录像仍用 `compare.Offsets`：它一个 chunk 里的事件共用一个 id，只查不变小。
  - ~~**`make long` 红在 `tool_calls[].index`**~~：旧历史把提供方的流给每个调用的位置原样带出（流式回复有，没流式的回复和旧库里补写的调用没有，值也不一定等于调用在回复里的位置）。新系统的存储形态以前不留它，所以 `s19-long-session` 报 30 处；转换时按位置补会让 `make migrate` 变红，因为旧调用本来就没有，补出的 0 是凭空的。现在 `wire.ToolCall.Index` 存提供方给的值（可空，没有就没有），运行里的回复留着它，导入照旧值，历史原样读出，`make long` 和 `make migrate` 都绿，`imported-tool-call-index` 那条已定差异也删了。`make migrate` 的写入阶段补了一个带 `index: 3`、不等于位置的旧调用，钉住导入不改值。向 Chat Completions 上游重放历史时，`model/data/protocol/chat_request.go` 按请求协议刻意省略 `tool_calls[].index`（`TestChatHistoryShapes` 钉住该行为），与 `difftest` 录像中的出站请求形状一致。
  - **覆盖面窄**：新系统只在 PG 上跑；对照时关了登录，“只有本人能操作”从没比过；假上游 `difftest/fakeup` 只说 OpenAI 一种协议，也没有一个场景设 `Reply.Status`，所以模型调用失败的那条路径没有对照过。

### 2.7 e2e-frontend

- **查什么**：把旧前端原样构建出来，在无头 Chromium 里连新系统后端，逐个走页面流程；同样的流程也对旧后端跑一遍，当作基线。流程表在 `driver/flows.cjs`，每个模式跑哪些由它的 `forMode` 定。各模式共有：加载、新对话、发送和流式、停止、继续、提问作答、思考时长、会话列表、删除、切换分支、重新生成、五个设置页流程、从知名渠道添加、Key 被拒、渠道余额，以及后加的：`offline-mid-stream`（网络在回复写到一半时消失，页面不停重试续流，回复在没人读的时候写完，网络回来后页面显示一次，上游 1 次）、`close-mid-stream`（页面在回复写到一半时关掉，之后打开的页面显示一次）、`close-before-start`（服务端受理了请求，页面没读到应答；从页面外原样重发同一个请求，接上同一次运行，模型没被问第二次）、`list-pin-unread`（置顶和取消置顶，手动标未读和已读，刷新后各自保持）、`queue-withdraw`（运行中排的一条消息撤回到输入框，回复不受影响）、`agent-save-preset`（把输入框里的 Agent 存成预设）、`two-tabs-stop`（在第二个标签页停止，两个标签页都停在已停止）、`long-mixed-session`（一个会话里 21 次模型回复：工具卡、提问卡、运行中排队、停止、刷新、重新生成、第二个标签页中途加入、编辑分出分支又回到原分支；上游被问的次数等于脚本的回复数）。`cloud-space`（云空间：建文件夹、传文件夹树、再传一次全部“未变”、看文件、下载链接、删文件夹）只在新系统单实例跑，没有旧系统基线：旧系统要有对象存储才挂云空间路由，multi 里每个实例各有自己的 blob 目录。multi 另外加故障流程（`chaos-kill-holder`、`chaos-kill-peer`、`chaos-term-holder`、`chaos-term-peer`）：回复写到一半时，对持有这次运行的实例（持有者，由聊天响应头 `X-E2E-Instance` 认出）或另一个实例（旁观者）发 SIGKILL 或 SIGTERM。两段回复的文字不同，并且断言上游被调用的次数：杀持有者，存活的实例接管，上游 2 次，页面停在第二段回复；排空持有者，让它把这一轮写完（1 次，第一段回复），或超过宽限由对方接手（2 次，第二段回复）；对旁观者发信号，运行不受影响，1 次，第一段回复。被杀的那次尝试的半截文字可能折叠保留（`interrupted-output.md`），所以只要求另一段回复的全文不出现。
- **命令**（`e2e-frontend/Makefile`）：

  | 目标 | 后端 |
  |---|---|
  | `make run` | 新系统一个实例，SQLite |
  | `make pg` | 新系统一个实例，新建的 PG 库，前面挂代理。不进 `make table`：`multi` 失败时用它分辨是 PG 的问题还是两个实例的问题 |
  | `make multi` | 新系统两个实例共用一个 PG 库，前面挂轮转代理 |
  | `make old` | 旧后端，自己的 PG 库 |
  | `make table` | 不跑测试，只把 old、run、multi 三份报告并排，以 old 为基线 |
  | `make dry` | 起后端但不给前端，`load` 流程必须失败 |
  | `make serve` / `make unit` | 起好上游和后端供手动调试 / 模块自己的单测 |
  | `make static` | gofmt（除 `.cache/`）和 vet |

  依赖：`bun`、`@playwright/test` 1.60.0 的 `node_modules`、前端和旧后端的只读检出（`-ui-src`、`-old-src`、`-node-modules` 指定），pg、multi、old 三种模式还要测试 PG 容器（2.2 节）。每种模式默认把所有流程跑两遍，两遍结果不同记为不稳定。
- **怎样算过**：old、run、multi 三种模式下所有流程都通过，新系统的服务端日志里没有数据竞争报告，`make table` 退出 0。新系统服务端是用 `-race` 编译的，每次运行结束后读各实例的日志，有 `WARNING: DATA RACE` 就让这次运行退出 1，`make table` 也把它列为失败（**已强制**，`TestServerBuildReportsARaceInItsLog`、`TestRaceFindingsNameRunAndInstance`）。流程里的错误要事先声明才不算失败：没声明的 4xx/5xx 或失败的请求（状态 0）、任何被前端丢掉的 SSE 事件（`rejected_events`）、任何页面未捕获错误，都让这条流程在步骤 `no undeclared errors` 失败（**已强制**，`TestRecorderUndeclared`、`TestDriverGateFailsUndeclaredErrors`）。声明写在 `driver/harness.cjs` 的 `BASELINE_ERRORS`（所有流程）和各流程的 `expectedErrors`，每条写明方法、路径、状态码（失败的请求写 0 和错误文字）和理由。清单只许变短：`expected_errors_test.go` 的 `pinnedErrors` 列出全部声明，多一条或少一条都要同时改那里（**已强制**，`TestExpectedErrorsOnlyShrink`）。不在门里的：页面自己中止的请求（重载或跳转时的 `net::ERR_ABORTED`）和控制台错误。只要有流程失败，`run`、`pg`、`multi`、`old` 就退出 1（**已强制**）。`make table`（`report/gate.go`）：有“new-server regression”或“no old baseline”（新系统失败、旧系统没跑这条）退出 1；三份报告不能并排时退出 2，即新系统提交不一致、任何一份在脏树上跑、前端提交不一致或不是原样提供、某份只跑了 `-only` 的部分流程、某份只跑了一次（至少两次才看得出偶发失败）、没有恰好一份 old 报告、同一模式出现两次（**已强制**，`TestUnmatched`、`TestFindings`）。两边都失败的流程只列在表里，不让它失败（**已强制**，`TestTableDoesNotFailAFlowThatFailsOnOldToo`）。
- **失败时留下什么**：流程失败，运行目录（`.cache/<模式>/run-N/`）里有 `diag-<流程>.json`：失败步骤、页面发出的 /api 请求时间线（含状态码和应答的实例）、每个页面的 URL、输入框文字和发送键是否可用、这条流程推过的每条通道上游收到几次请求；还有 `log-<流程>-<名>.log`，是流程运行期间各服务端日志新增的行，代理的访问日志（名为 `proxy`）就是准入日志，能看出 `POST /api/v1/chat` 到没到、到了哪个实例。要看 SSE 帧设 `E2E_CAPTURE=1`（它会改页面的 fetch，所以不默认开）。M171（pg 模式 `sendNew` 在 setup 里 `waitForURL` 超时）的根因就是这样查出来的：失败流程的代理日志里根本没有 `POST /api/v1/chat`，是驱动在发送键还没可用时按了 Enter，前端丢掉这次回车且不会重发（`ChatInput` 的 `canSend`），慢的 agents 读取把窗口拉大；给 `GET /api/v1/agents` 加 1.5 s 延迟可以每次复现。现在 `ui.send` 等发送键可用再按（`TestSendWaitsForEnabledSendButton`）。
- **已知缺口**：
  - **排空持有者时聊天流以 `ERR_INCOMPLETE_CHUNKED_ENCODING` 结束**：回复已经写完、页面从事件流读余下的，已声明为预期；没和旧系统在同一情形（SIGTERM 落在流中途）下比过。
  - **流程覆盖不全**：子 Agent、图片上传、用量、切渠道仍然没有流程（工具卡在 `long-mixed-session` 里只走了一个 TaskStop）。`settings-memory` 只证明开关存得住，证明不了记忆真的接上了。设备页（配对、改名、撤销）也没有：旧系统在这个 harness 里关了机器，新系统的 single 形态没有注册表，两边的 `/api/v1/machines` 都是 404。
  - **断网用页面里的事件流断开模拟**：Chromium 的离线模式只拦新请求，不会断开已经在读的响应（探测过：回复照样到），所以 `offline-mid-stream` 在页面里让事件流的读取报网络错误，再用离线模式让重试真的失败。
  - **云空间没有旧系统基线**：见上。要补，得给两边起一个对象存储容器（镜像 `pgsty/silo` 本地已有）。
  - **页面在会话读取变慢时不更新分支翻页**：前端在一轮结束后重读会话，才拿到这一轮的存储 id 和分支翻页；读取晚到（延迟 300 毫秒起，1500 毫秒时每次都出）时，重试被存成一条普通重发而不是分支，编辑后翻页留在编辑前的样子，`2/2` 不出现。旧系统同样如此（`regenerate`、`switch-branch` 加 1500 毫秒读取延迟，在 old 和新系统上都挂，不加延迟都过）；前端检出是只读的，没有改。后果是主机负载高时 `long-mixed-session` 偶尔挂（一次扫描里约一半出现过，已改成等本轮自己的气泡、等页面标已读、编辑后从存储重载，300 毫秒延迟下 4 次全过，1500 毫秒下仍挂在 `regenerate` 的翻页上）。放行要在不忙的主机上跑。

### 2.8 压测

- **查什么**：同样的负载分别打旧系统和新系统，比延迟、吞吐、列表多久更新、每轮写了多少库（从 `pg_stat_database` 算）、空闲时每秒提交几次、CPU 和内存。负载是并发 1、8、32、64 个会话，每个会话 5 轮，每 4 轮有 1 轮带工具调用。模型时间是固定的。每一档每个系统跑 3 次取中位数，两个系统轮流先跑。
- **命令**：`make -C difftest load`（超时 40 分钟）。`make -C difftest load-stream` 只跑并发 64 一档、一次，回答像真模型那样流式发出（300 块、每块间隔 30 ms，每轮约 9 s 模型时间），默认的 4 块遮住的流本身的代价在这一档才显出来。结果写到 `difftest/.cache/load/<时间戳>.{json,md}`。改档位直接跑：`cd difftest && GOWORK=off go test -count=1 -timeout 40m -run TestLoad -v ./load -load -levels 1,8 -runs 1`。新系统从 HEAD 用 `git archive` 导出后构建，工作区里没提交的改动不进入测量。
- **怎样算过**：每次运行（旧系统和新系统都算）出错的轮数、没发出去的轮数、列表没显示结束的轮数都是 0，上游实际调用次数等于计划次数，否则 `t.Errorf`，并写进报告的 `failures`（**已强制**，`Metrics.Problems`，`TestProblems`）。延迟和吞吐只报告（第 3 节）。
- **比法**：只比同一次压测里旧系统和新系统的比值，不跨次比绝对数，因为机器负载能让同一个系统的吞吐差一倍。压测里出了失败要查原因，不能只看数字。负载下才出现的问题常常是真缺陷。
- **延迟的 A/B 要在同样忙的主机上比**：假上游 `difftest/fakeup` 按计时器发块，主机闲的时候计时器反而睡过头，300 块累积起来是几百 ms。所以一边让 CPU 一直忙、另一边闲，流式那一档的延迟差可能全是假上游的，和服务端无关。规矩：两个版本的延迟只在同样忙的主机上比（比如两边都开同样多的空转进程），或者比服务端自己的分段打点。报告里的 Pacing 表把这一项拆出来：假上游记下每块真实的发送时间（`fakeup.Request.Sent`），**pace over** = 真实模型时间减去计划的模型时间，即计时器睡过头的量；**net lat** = 发送到 `RUN_FINISHED` 减去真实模型时间，即服务端自己加的延迟。比延迟看 net lat；pace over 两边差得多，说明两边主机不一样忙。

#### 多实例压测

- **查什么**：两个新系统实例共用一个 PG 库，同时跑 N 个会话、每个 M 轮，找只有多实例才有的竞态。两个实例各有自己的状态目录，共用启动令牌和根密钥，一个接一个启动（第一个先迁移）。没有负载均衡：会话 c 的第 i 轮发给实例 `(c+i)%2`，所以每一轮的后续都落在上一轮没服务过的那个实例上。每 3 轮（跨会话数）有 1 轮带工具调用；前一半轮次回答 4 块，后一半 300 块、每块间隔 30 ms；每个回复报告自己独有的 token 数（`fakeup.Reply.Usage`），账上才分得出每一笔。一轮算完成，要等两个实例的会话列表都显示该会话已结束：列表不轮询，只靠对端的提示（hint）更新，对端的提示丢了，这一轮就永远显示不了结束。
- **命令**：`make -C difftest load-multi`（超时 40 分钟）；`make -C difftest load` 在新旧对比之后也会跑它。**不在 CI 的 `harnesses-and-rollback` 任务里**：没有 `-multi` 就跳过，默认规模要几分钟。不需要旧系统检出。结果写到 `difftest/.cache/load/multi-<时间戳>.json`。
- **规模**由两个环境变量定，没设就是 64 个会话、10 轮：`DIFFTEST_MULTI_SESSIONS`、`DIFFTEST_MULTI_ROUNDS`。不是正整数直接报错，不会悄悄用默认值。小规模自检：`DIFFTEST_MULTI_SESSIONS=8 DIFFTEST_MULTI_ROUNDS=3 make -C difftest load-multi`。只有一轮时没有后一半。
- **怎样算过**（**已强制**，`MultiProblems`、`CheckLedger`，各有单测）：下面每一项都是精确的 0，不是阈值。
  - 出错的轮数、没发出去的轮数、任一实例的列表没显示结束的轮数都是 0；
  - 上游实际调用数等于计划（每个会话的脚本回复数之和）；
  - 每笔 token 恰好记一次：每个分支账上的 `usage_records`，按 `(input, output)` 的多重集合对上脚本，全部是已完成且有用量，没有多记、少记、记到别的分支或别的回复的数；`usage_tree`、`usage_owner_hourly` 两张汇总表等于它们汇总的行（一笔被加了两次，汇总就和行对不上）；
  - 每轮恰好一个 run，库里没有没结束的 run；
  - lease 世代不倒退：同一个 key 上，后开始的请求用的世代不低于先开始的；`store_leases` 里这个 key 的世代不低于任何一次尝试用过的；另有一个每 50 ms 读一次 `store_leases` 的采样器，看见任何 key 的世代变小就记下。采样器只能看到活得够久的 key，没有用量行的短命 key 靠它碰运气，写在这里是为了不把它当成保证。
- **只报告不判定**：延迟（扣掉模型时间）、服务实例和对端实例上列表更新的 p95、两个实例各自的 CPU 和峰值内存。不对它们设任何墙钟上限。
- **已知局限**：同一个会话的相邻两轮在两个实例之间交替，但一个实例崩溃、租约被接管的路径这里没有压（那是别的测试的事）。在 16 GB 内存的环境中只验过缩小的规模。完整的 64×10 要在资源充足的环境中跑。

## 3. 性能门禁

**门禁只用计数，耗时只报告。** 耗时随机器负载、共享主机、容器的 CPU 限制变化，拿它判失败会天天误报。门禁误报多了，大家就不再看它。计数在同一份代码、同一份负载下是确定的。

要计数的是每类场景下的这几个数：

- **每轮 SQL 语句数**。
- **每轮往返数**：客户端等服务端回话的次数。大约是语句数 + 每个事务 2 次（BEGIN 和 COMMIT），实际在线上直接数（见下）。
- **每轮事务数**。

为什么先数往返：每次往返的延迟基本固定，一个实例每秒能做的往返次数有上限，吞吐上限大约就是“每秒往返上限 ÷ 每轮往返数”。所以看性能先数每轮往返，再看 CPU。

现状：

- **已强制**：`model/data/sql/routes_stmts_test.go`，路由 `Load` 最多 3 条语句。
- **已强制**：`make -C difftest budget`。按 `difftest/load/budget.json` 写的负载（`make load` 的默认负载，16 个会话依次发、每个 5 轮），同时跑两个新系统：HEAD，和 budget.json 里 `reference` 那个提交的树（模块就是仓库根目录），各用一个新库、各经一个计数代理 `difftest/pgwire`。每边从第一轮发出数到库静默 1 秒（15 秒不静默判失败），除以完成的轮数。跑 3 次，取 3 次“HEAD 减参照”的中位数，加到记录值上，作为 HEAD 的读数。三个数各有一个记录值，读数超出容差（1%）就失败；低于记录值超过容差会提示重录。`reference` 必须是 main 上的提交：合并用 squash，只在 PR 分支上的提交合并后就不在历史里了，参照编不出来，main 上的 CI 随之失败（50220beb 是在历史压缩里这样丢的）。所以降低代价的改动先合进 main，再由后面的一个提交把 `reference` 指向 main 上含这项改动的提交，在空闲主机上重测，记录值和 `reference` 在这个提交里一起改。运行本身的问题（出错、漏掉、调用次数不符，2.8 节）同样让它失败，哪一边出都算。
  - 为什么要并排跑参照：同一棵树（ae6960a8）单独跑，PG 在虚拟机中与服务端共享 CPU 核。主机空闲时约 222 条/轮，负载 20～50 时 228～232。多出来的不是新代码做的事，是几处按真实时间窗口合批的机制：hint 总线每 20ms 发一次 pg_notify，活动列表的 feed 攒 20ms 再重读（每次重读是 activity_trees、activity_entries、模型目录三条），流的写入每 50ms 刷一次，跟随读者落后时回去读流头；还有按真实时间走的续期、清理，跑得越久越多。主机一忙，一轮里本来挨着的几件事被拉开，跨过窗口，就分成更多批。参照那一边单独看，同一次运行里随负载在 222.0～231.6 之间走，旧的单边判法多数时候会判它超。这些语句和轮次自己的路径共用同一条 SQL，按语句文本分不开；它们的计时器在被测进程里、按真实时间走（D-clock-11），压测侧的时钟控制不到。两边同时跑，负载对两边一样，差值里就没有它：同一棵树在负载 20～50 下每次差 −1.0～+0.6，读数 221.4、222.5。另一组实验中，PG 原生运行，主机负载从 1 到 47，单边读数都是 220.3～221.6，这种漂移看主机；并排读数空闲 221.9、24 个忙循环（负载 26～37）222.1、忙循环加 mochy 的 race 测试循环（负载 44～47）221.6，结论一样。决策 D-bud-1。
  - 代理怎么数：转发每个字节不改动，读客户端发的 `Query`/`Parse`/`Bind`/`Execute` 和服务端回的 `ReadyForQuery`。**语句数** = 不是事务控制、也不是空查询（ping）的 `Query` 和 `Execute`；**事务数** = `BEGIN`/`START TRANSACTION`；**往返数** = 每个连接启动之后的 `ReadyForQuery` 数，即客户端等服务端的次数。往返数是在线上直接数的，不是用“语句数 + 2 × 事务数”推算的：pgx 第一次执行一条新语句要多一次往返（先 Parse/Describe），ping 也算一次。按语句文本的明细写到每次运行目录下的 `stmts.json`。`TestCountsThroughProxy` 用真 PG 钉住计数。
  - 记录值 223.6 / 47.3 / 320.9，参照 b570873：在 macOS 上，主机负载 5～10 时跑 `make budget`（HEAD 的服务端树和参照相同），取参照一边 3 次的中位数（语句 222.9～223.7、事务 47.2～47.5、往返 320.4～321.7）；检查拿“HEAD 减参照”去比记录值的 1%，记录值从哪一边读只影响容差的大小。`computer` 行同一天在负载 3～5 时用 `DIFFTEST_RECORD=1 make budget-computer` 录成 251.8 / 56.2 / 371.4。上一个参照 50220beb（220.4 / 49.0 / 321.0）在历史压缩时丢了，参照一边编不出来，所以换参照重录；和它的差里多少是代码、多少是主机，没有量过。更早的记录是 9108a7e9 空闲时 23 次（语句 220.4～222.5），换到参照 ae6960a8 时没变。容差 1%（约 2.2 / 0.5 / 3.2）：负载 20～50 下 11 对，每对差值的 sd 约 0.75 条语句、0.2 个事务、1.2 次往返，3 次的中位数约为它的三分之二，1% 在每个数上约 4 个 sd。CI 的 runner（4 核）上三次试跑共 9 对，差值在 −0.4～+0.8 条语句、−0.1～+0.2 个事务、−0.7～+1.0 次往返之间（语句的 sd 约 0.4），三次的中位数 −0.2、+0.3、+0.2 条，比 PG 在虚拟机中运行时更稳。故意每轮多加的语句（当时的记录值是 222）：多 5 条时，PG 在虚拟机中运行（负载 29～48）读 226.9，原生运行（主机空闲）读 226.9。多 3 条时，PG 在虚拟机中运行（负载 23～29）读 224.6，原生运行（主机空闲）读 225.1。以上读数都超过上限 224.2，检查失败。PG 在虚拟机中运行时，多 1 条读 223.3（负载 14～28），通过。多 3 条在边上，按上面的波动约 6% 的检查会漏；要抓多 1 条得多跑很多对。2% 时多 5 条读 226.9 对上限 226.4，约八次漏一次，所以收到 1%。
  - 代价：每次多编一个参照（树已编过就复用），两份服务端同时跑。测完 3 对，PG 原生运行时约需 2.4 分钟，PG 在虚拟机中运行、主机负载 20～50 时约需 3～3.7 分钟，CI 上见 8.2 节。参照提交要在本地历史里找得到，浅克隆编不出参照。
  - 来历：起初并发 64、单边、容差 5%（a8006e5：171–178 / 39.7–41.3 / 257–267），同一份代码多次波动约 4%。M140 找到两个原因（计数窗口在最后一轮结束就停；并发 64 下各轮共享批量工作），改成依次发送、数到静默、3 次中位数，sd 降到约 0.5，容差收到 2%。但它仍是单边读数，随主机负载走，各条线的门禁结论跟着别的线忙不忙变（M156），于是改成上面的并排读法，容差按配对后的波动定为 1%。
  - `make load` 设 `DIFFTEST_STMTS=1` 时，旧系统和新系统都经过代理，报告多一张“On the wire”表，两边并排。代理给每次往返多加一跳本机转发，所以计数运行的延迟不拿来比较。
- 延迟 p50/p95、吞吐、CPU、内存只报告，旧系统和新系统并排给出，以旧系统为及格线。
- **已知缺口**：测试 PG 在 tmpfs 上、关了 fsync，生产级 PG 上没测过。

## 4. 差分测试的规则

difftest 是“以旧系统为准”的主要证据。它可信的前提是录像和差异登记都诚实。下面几条规则都是为了守住这一点。

### 4.1 录像带输入哈希

- 录像必须是在旧系统上跑出来的，不能手写，也不能手改（**已强制**：手改的帧能被 `make check` 和自测发现）。
- 旧系统合了新提交，对照基线就前移，全部录像重录。不能把新行为登记成有意差异来顶替重录。
- 录像的 `meta` 记三样，`readGolden` 每次都重算核对（**已强制**，`difftest/harness_test.go` 的 `checkGoldenSource`）：
  - `old_sha`：录像对应的旧提交，和 `DIFFTEST_OLD_SRC` 当前的 HEAD 比对，不相等就失败。
  - `script_sha256`：场景脚本的哈希（上游回复和步骤，`scenario.Scenario.ScriptHash`）。
  - `deploy_sha256`：部署配置的哈希（两边共用的渠道和目录，加上每个服务的机器、web、技能、排空预算、提问超时，`scenario.Scenario.DeployHash`）。
- 改了场景脚本或部署配置却没有重录，哈希对不上，`make check`、`make diff`、`make unit` 都失败，提示 `make record`。场景改名或只改资产清单不改哈希（`TestHashesBindTheScriptAndTheConfig`）。blob 目录是每次运行现选的路径，不在配置哈希里。

### 4.2 差异怎么分，登记只降不升

| 类 | 是什么 | 处理 |
|---|---|---|
| 行为差异 | 新系统和旧系统不一样，又没有决定说要不一样 | 是新系统的缺陷，修新系统，不登记 |
| 有意差异（`compare.Registry`） | 已经有决定，新系统就是要和旧系统不同 | 登记一条，限定通道、事件类型或路径，以及新旧两边的值，不会顺带放过别的差异 |
| 暂时做不到（`KnownNewDiff` + `KnownNewStop`） | 新系统暂时还做不到某一步，计划以后补上 | 写在场景上，只放过停在那一步；跑过了那一步就必须改写或删掉 |
| 已知的工具差异（`compare.KnownNew`） | 新系统跑完了，给上游的工具定义和旧系统不同，没有决定说要不同 | 每条写明由哪项工作消除，发布门要求表是空的；一处也没用上就失败，删掉 |
| 旧系统的 bug（`OldKnownBug`） | 录像按旧系统的真实行为录，即使那是 bug | 必须同时写 `Intended`，说明正确的行为是什么 |

规划中：

- `Intended.Decision` 必须指向仓库里能查到的决定记录。自由文本不行，“旧系统合了某个提交”也不行。
- `KnownNewDiff` 再细到结构化列表 `{Step, Path, Decision}`：新系统能跑完、只差几处时，只放过列出来的那几处，其余照常比。今天的 `KnownNewStop` 只覆盖“停在某一步”这一种。
- 两张表都按棘轮管：只许变短，新增一条要过评审。
- 有意差异不是“基线落后”的代名词。旧系统新合了行为，新系统要么跟上，要么登记成“暂时做不到”并写明由哪项工作补上。

### 4.3 比值，不只比形状

有意差异的 `Same` 函数决定“这一处算不算一致”。只比形状的 `Same` 会放过值算错的情况。历史版本曾有过只检查形状的 `provider-preset-id` 规则；该规则已经从当前登记表删掉，文档中的旧例不再作为当前门禁依据。

规划中：自测给每条登记各喂一个“形状对、值错”的样本，必须判成不一致。实在只能比形状的（比如值已经被归一化成了占位符），要在登记里写明理由，并且由另一道测试去钉住真实值。

### 4.4 存储差分

- 同一套契约在 SQLite 和 PG 上各跑一遍（2.2、2.3 节；PG 一侧今天**可跳过**）。
- `TestS15SameTranscriptOnBothEngines`：同一个 server 二进制只换 DSN，S1、S6、S12 在两种引擎上的规范化转录必须相同。生成的 id 按第一次出现的顺序换成编号，游标 id 去掉不比（**已强制**，前提是设了 PG 变量）。
- 替身也要跑同一套契约，或者换成内存 SQLite 上的真实现（2.3 节，**规划中**）。
- 已知的引擎差异写成断言，不能只写在注释里。例子：`activity/data/view.go` 的搜索在 PG 上用 `ILIKE`，在 SQLite 上用 `LIKE`，后者只对 ASCII 做大小写折叠；该差异及非 ASCII 标题游标翻页已由 `TestSearchNonASCIICaseFolding` 和 `TestSessionCursorPaginationWithNonASCIITitles` 在 Debian glibc PG 与 SQLite 上按引擎分别断言（**已强制**）。

### 4.5 并发不变量用例

测试大多是顺序执行的，测不出 PG 上“先读后写”的竞态。SQLite 只有一个写者，掩盖了这类问题。规则是：正确性不能靠单写者。先读后写，必须用条件更新（CAS）、`ON CONFLICT` 或者行锁。

并发不变量用例已经有：存储契约里的 `createRace`、`leaseContention`、`fenceRace`，和各上下文只在 PG 上跑的竞态用例（`inbox/data` 的 `TestSameKeyEnqueueRacePG`、`TestClaimWithdrawDeleteRacePG`，`conversation/data` 的 `TestForkDeleteInterleavePG` 等）。做法是在 PG 上起 N 个并发写者，对同一个对象做同一种写，结束后检查不变量，比如每个键只落一行、`position` 不重复、绑定不撞键。新增先读后写的路径要补一条这样的用例。并发守卫的那些分支（条件更新没命中时的错误分类、并发认领时的“跳过”）要直接构造输入去测，不要经过用例层（1.3 节）。

### 4.6 快路径对照参考实现

增量计算或缓存这类快路径，都要配一个慢的、明显正确的参考实现，在随机切点上逐个比较结果。后端今天能对上的只有两处：契约套件（各实现互相对照）和 S15（两种引擎互相对照）。

## 5. 防腐脚本

Go 代码的结构规则放在 archtest 里，其余的检查放在 `scripts/guard/` 下，细节以脚本开头的注释为准。提交前钩子只跑 hygiene、shape 和 grep 类快速棘轮：执行一次 `git config core.hooksPath .githooks` 打开，钩子查完本模块再调用 `web/.githooks/pre-commit`，这项配置在所有 worktree 之间共用。`shape.sh` 和 `ratchet.sh` 只读文件，另外作为 archtest 的 `TestGuard` 跑在 `go test ./...` 里，所以任何跑测试的途径都会经过它们。`hygiene.sh` 在钩子里查暂存区，预检和 CI 查提交范围。CI 的完整 shape/ratchet 在 `static` 任务里随 `make verify-guard` 经 `TestGuard` 跑一次，不再占用 `verify` 数据库任务的关键路径；另在同一任务用 `hygiene.sh --range` 检查本次新增提交；前端在 `web/scripts/guard/` 下另有一份，合并在 `frontend.yml` 的 `lint` 任务里跑。gitleaks 只按规则和值放过明确的测试假密钥。`commitmsg.sh` 和 commit-msg 钩子要求新提交使用 `type(scope): summary`，不改历史。

### 5.1 `scripts/guard/shape.sh`：文件形状

```sh
scripts/guard/shape.sh
```

脚本按 [shape.conf](../scripts/guard/shape.conf) 统计 Git 跟踪的 Go 文件行数和每个目录直属的非测试 Go 文件数，排除 `difftest/`、`e2e-frontend/`。超限按[仓库开发指南第 6 节](../AGENTS.md)审查结构，数值本身不判失败。

### 5.2 `scripts/guard/hygiene.sh`：提交卫生

```sh
scripts/guard/hygiene.sh --staged                 # 查暂存区，给 pre-commit 用
scripts/guard/hygiene.sh --range <base>..<head>   # 查一段提交，给 CI 和推送前用
```

只查这次改动新增的内容，所以历史不会挡住新提交：本机路径、会话路径、tailnet 主机名、密钥形状的字符串、私钥、凭据文件名、编译出来的可执行文件、超过 1 MiB 的文件。未跟踪的 `hygiene-private.txt` 放在脚本同目录时，另加官方部署的域名、主机和内网地址；这份清单本身就暴露部署，不提交。私有地址段本身不查：egress 规则的测试故意用它们。密钥交给 gitleaks（配置 `gitleaks.toml`，默认规则减去测试夹具），没装 gitleaks 算失败。CI 装钉死版本的 gitleaks 8.30.1，按发布页的 SHA256 校验。

豁免写在 `hygiene-allow.txt`，格式 `规则 路径正则 [行内容正则]`，路径相对本模块根目录，每条要能说出理由。今天的豁免：测试里编造的 `/Users/me/` 一类路径，`docs/architecture/06-decisions.md` 的大小。单行豁免可以在行尾写 `hygiene:allow`。

### 5.3 `scripts/guard/ratchet.sh`：只降不升的存量计数

```sh
scripts/guard/ratchet.sh                         # 检查所有规则
scripts/guard/ratchet.sh --baseline process_refs  # 打印某条规则的当前计数
```

规则写在 `ratchet.conf`，每条按文件统计命中数，记录在 `ratchet/<规则>.txt`。没登记的文件必须为 0；登记的文件不许变多；降到 0 必须删掉这一行，否则检查失败。清单为空的规则就是硬禁止。

今天三条，规则命令本身失败（工具下载不了、包加载报错）也算这条规则失败：

- `process_refs`：注释里引用内部过程编号（`M12`、`MP-3`、`D-run-17`、`R3b`、`row 4`、`wave 2`）。读代码的人查不到这些编号，做完这件事之后它们也不再有意义；理由直接写进注释。定基线时有 304 个文件。
- `deadcode`：没有一个二进制到得了的函数。`go run golang.org/x/tools/cmd/deadcode@v0.52.0 ./...`（钉版本、用当前工具链现编，和 staticcheck 一样），根是模块里所有 `main` 包，所以一个没有二进制 import 的包整包都算。测试支撑包（目录名以 `test`、`fake`、`testkit` 结尾）本来就只给测试用，不算。`internal/agui` 也不算：它是独立的协议实现（2.4 节第 19 条），API 就是整份 AG-UI schema，二进制只用到其中一部分，全部由它自己的 fixture 测试覆盖。定基线时（a8006e5）103 个文件 337 个函数；`internal/kernel/logicalclock` 只给测试用、名字不合上面的约定，照算。
- `single_impl`：只有一个具名类型实现的接口。计数器是嵌套模块 `scripts/guard/singleimpl`（它要 `golang.org/x/tools`，本模块不依赖它）：带测试加载全部包，接口要声明在非测试文件里、有方法、不是类型约束；实现者是模块里任何地方（测试文件也算）声明的非接口具名类型，值或指针的方法集含全部方法且签名相同，泛型类型不算。出站端口的测试替身算第二个实现：有替身的端口是在被测试用，不算空转的间接层；`httpapi/` 和 `host/compat/` 的入口接口只数生产实现，不能靠替换整个用例绕过规则。定基线时 22 个文件 36 个接口；2026-11-11 `host/compat/` 纳入同一规则，该范围内已有的接口另行登记，只许减少。`singleimpl` 自己的测试（`TestFixture`）用 `testdata/fixture` 里埋好的各种情况钉住判法，跑在 `make verify-test` 里。

跨上下文的 data 实现不在这里数，由 archtest 的 `TestNoDataOnlyPorts` 按接口逐条登记（2.4 节）。

另外三条只降不升的计数：`bare_discard` 要求被丢弃的错误在同一行说明理由；`test_sleep` 拦截新增的真实等待；`intx_capture` 用类型信息查 InTx 闭包对外层变量的写入，闭包开头每次重置的变量不计。`guardscripts_test.go` 里的用例用临时仓库验证超限、棘轮增长/失效/回落、卫生检查的每条规则、提交格式、linked worktree 的钩子行为，以及 `ratchet.conf` 里真实的三条快速规则（在种下的样本上各报一次、豁免行不报）；嵌套模块测试验证 SKIP 名单和事务闭包检查器。这些用例怎么才算够：把防腐脚本或检查器改坏一行（放宽一条正则、删一个分支、翻一个比较），跑这几组测试，没有一组变红，就是还差一个用例。已知缺口：棘轮读不了含空格的文件路径，仓库里没有这样的路径。

## 6. 修法纪律

### 6.1 怎么修

- 先写一个能复现问题的测试，或者从旧系统移植一个。在修复之前的代码上跑一遍，确认它失败，再动手修。一个测试算不算证据，就看撤掉修复后它会不会失败。
- 性能改动必须保住设计的全部保证（围栏、提交恰好一次、续读不丢不重），现有测试一个都不改。
- 不写桩。不许写返回“未实现”或者占位值的函数。做不了就不做，写进待办。

### 6.2 不算数的修法

下面这些都不算修好：

- 删测试、放宽断言、加大超时。
- 加豁免：往跳过名单、棘轮清单、`mechanismTempo`、`clockDebt` 里加一行来让检查通过。名单只许变短。
- 把行为差异登记成有意差异，或者把 `KnownNewDiff` 的说明加回去，来代替修新系统或者重录录像。
- 改 `go.mod`、`go.sum` 绕开失败，或者顺手升级固定的依赖。升级依赖要单独决定、单独做。
- 没设 PG 变量、没确认 PG 测试真的跑了，就报告“全绿”。
- 只加一层防御或者抽象，不碰根因。

### 6.3 偶发失败不能豁免

负载下才出现的失败，只可能是三种情况之一：产品里有竞态；测试的假设错了；或者是纯粹的延迟，而且有证据证明系统最后确实收敛了。“基线上也挂”“和以前的日志一样”都不能当理由。同样负载下做 A/B 对比，只能说明问题是不是这次改动引入的，不能说明可以不修。

- 产品有竞态就修产品，不能放宽断言掩盖缺陷。测试自身有竞态或依赖错误的时序假设，就修测试，保留对原故障的检出能力。涉及删减或降级，按第 0 节提供变异证据。
- 修完在原条件下连续通过 20 次才算完，记录根因和修复证据。
- 复现的办法：把 CPU 限到和 CI 差不多，在同一个 cgroup 里起几个忙循环进程，再用 `-count` 跑几百遍。
- 涉及时序的测试不要用 `Sleep` 去等，用计数或者事件来等。

### 6.4 报“全绿”之前核对什么

- `TEST_DATABASE_DSN` 设了，PG 测试真的跑了（2.2 节的 grep 结果是 0）。
- 证据来自当前候选分支的 HEAD，不是历史文档，也不是别的检出。
- 跑之前 `git status --short` 是干净的。`go mod tidy` 加 `git diff --exit-code` 比的是工作区，工作区里改过的 `go.sum` 会让这一步看起来像依赖出了问题。

### 6.5 几条通用的教训

- **门禁本身也要被测**。手改录像必须被发现；说明文字和事实一致；名单只许变短。一道门如果从来不会失败，就要怀疑它到底有没有在查。
- **负载下的偶发失败常常是真缺陷**。历史上被叫作“负载 flake”的失败，查到最后大多是丢事件、漏读这类真问题。
- **环境会伪装成回归**。共享 PG 被拖垮、shell 里设了代理变量、服务器上残留几百个测试库，都制造过“大面积失败”的假象。先排除环境，再看代码。
- **有些缺陷只在 PG 上、在负载下、在多实例下才出现**。SQLite 的进程内通知太快，会把异步缺陷掩盖掉。所以 PG 和多实例模式要常驻门禁。
- **没有测试走过的路径，门禁就发现不了**。路径类常量要共用一个定义；修复要带一条“去掉修复必然失败”的回归测试。
- **替身比真实现宽松，测试就拦不住**。例子：替身没有读取上限，真的执行环境每次最多读一块，结果大文件的问题漏了过去。

## 7. 改了代码，测试补在哪

按改动的种类选层。先写复现测试，在改之前的代码上跑出失败，再改（6.1 节）。

| 改了什么 | 补在哪 |
|---|---|
| 一个包里的规则 | 这个包的单测；碰数据库就用 `matrix`（2.2 节） |
| 给接缝加一个提供方 | 在它的测试里调对应契约套件的 `Run`（2.3 节） |
| 接缝的语义 | 在契约套件里加用例，旧实现的边界用例也写进去 |
| app 层的一个替身 | 让它跑和真实现同一套契约，或者改用内存 SQLite 上的真实现 |
| 先读后写的仓储方法 | 直接测仓储层的守卫分支；PG 上的并发不变量用例（4.5 节） |
| 包之间的依赖或者新的顶层目录 | 在 `testkit/layers/layers.go` 里登记层号；改规则就同时改 archtest 的元测试 |
| 跨进程的保证（接管、排空、续读、停止） | `e2e` |
| 和旧系统对齐的接口行为 | difftest 场景 |
| 页面上的一个流程 | e2e-frontend 流程 |
| 每轮的 SQL 成本 | 语句数断言（参照 `routes_stmts_test.go`）；以后进预算文件（第 3 节） |

### 7.1 加一个 difftest 场景

1. 在 `difftest/scenario/` 里写一个返回 `Scenario` 的函数。`Name`、`Steps`、`Assets`（它覆盖了哪些旧规则和旧测试）必填；`Upstream` 按 lane 给出假上游的回复。lane 是对话里的一个标记 `[[lane:NAME]]`，假上游按它把回复分到不同的队列。
2. 步骤从 `scenario/steps.go` 里选：起停进程、发 HTTP、开 SSE、等事件、卡住和放行模型、`Poll`、`Probe` 等。
3. 把它加进 `scenario/body.go` 的 `All()`。跑一次要几十秒、不该进默认门禁的放进 `Long()`，用 `make long` 和 `make record-long`；带 `Plan` 的场景（`s19`）还要保证上游请求数等于脚本、一条分支的令牌不出现在别处、每个工具调用恰好一个结果（`compare.CheckPlan`，录像由 `TestGoldensKeepTheirPlan` 在 `make unit` 里查）。
4. 在旧系统上录像。只录这一个场景：`cd difftest && GOWORK=off go test -count=1 -run 'TestOld/<场景名>' -v . -update`。
5. `make diff` 看新系统的结果。不一致就是新系统的缺陷，修新系统。新系统确实暂时做不到某一步，才写 `KnownNewDiff` 和 `KnownNewStop`；有决定说就是要不一样，才进 `compare.Registry`（4.2 节）。
6. `make unit` 会检查场景的文档字段是否齐全。

### 7.2 加一个 e2e-frontend 流程

流程写在 `e2e-frontend/driver/flows_*.cjs` 里，按主题分文件。只跑某几个流程用 `-only`：`cd e2e-frontend && GOWORK=off go run . -runs 1 -only delete`。加完要 old、run、multi 三种模式都跑一遍，再看 `make table`；multi 失败时再跑 `make pg` 分辨原因。

### 7.3 只跑一部分

- 单个 difftest 场景：`cd difftest && GOWORK=off go test -count=1 -run 'TestDiff/<场景名>' -v .`
- 单条 e2e：`GOWORK=off go test -race -count=1 -tags e2e -run '^TestS15SameTranscriptOnBothEngines$/^S12$' ./internal/e2e/...`
- 单条契约用例：先用 `-v` 跑一遍，看子测试的完整名字，再用 `-run` 按这个路径筛选。每个套件的层级不一样，具体看各自的 `Run`。

## 8. 整轮验证：今天怎么跑

**推送和交付前。** 把同一改动的修复和审查意见收齐，合成一份最终候选再推分支、走 PR。记录最新目标提交、分支头和合并树。按[工作流](../.github/workflows/)入口 `ci.yml` 和 `scripts/ci/scope.py` 的路径规则汇总应跑检查，在干净的合并结果上用本地或受控验证机一次跑齐能等价执行的部分。基线或候选变了，重新核对并验证受影响项。

| 范围 | 预检入口 |
|---|---|
| 纯说明文档 | 在 `scripts/ci/` 跑 `python3 -B -m unittest test_scope`，按 8.1 节的 `static` 检查新增提交的卫生和提交信息 |
| 后端 | 按 [backend.yml](../.github/workflows/backend.yml) 和下文 8.1–8.3 跑主模块、工具模块、计数预算、回滚兼容和提交范围检查。原生 Windows 构建、vet 和测试要在 Windows 跑 |
| 前端及共享样本 | 按 [frontend.yml](../.github/workflows/frontend.yml) 和[前端验证指南第 2 节](../web/docs/verification.md)跑护栏、静态检查、覆盖率和镜像构建 |
| 真浏览器联调 | 按 [live.yml](../.github/workflows/live.yml) 构建并跑 [Playwright live](../web/docs/verification.md)，核验报告 |
| 模型目录 | 按 [model-catalog.yml](../.github/workflows/model-catalog.yml) 跑 `GOWORK=off GOFLAGS=-tags=purego go test -count=1 ./internal/model/domain` |

保留工作流的工具版本、真实依赖、必跑开关和断言。提交钩子、`scripts/guard/ratchet.sh --quick` 和单跑 `make verify` 都只覆盖一部分。缺少原生环境等条件时列明缺项和原因，交给 CI 补齐。预检不推镜像、不发布。

**失败处理。** 一项失败后继续跑其余可独立执行的检查，汇总所有错误，包括取消前的失败和未处理异常。记录被阻塞、取消和漏跑的必需项，逐项补齐。先定位根因再修复验证，保留首轮结果，不靠反复重跑取绿。

**合并和发布。** 预检失败先修再推。合并前确认 PR 实际启用的必需检查都已通过（由 `ci.yml` 的 `gate` 任务汇总为分支保护的必过检查）。`publish.yml` 推广镜像前，main 上对应提交的全部必需检查都要通过，包括真浏览器联调。失败或缺项就停发，保留上一可用版本，通过 PR 修复或回退，再验证新的 main 提交。手动从 `mochy.yml` 或 `web.yml` 补发时，在 main 上重验当前 squash 提交涉及的全部范围及指定端，只推广指定端镜像。其他分支和手动 flake 只验证。

**耗时目标。** 同一事件触发的整组 CI 从最早创建到最后结束，含排队，目标少于 10 分钟。达到 10 分钟记为未达标，仍要收齐结果，不能为赶时间削减覆盖、放宽断言或掩盖偶发失败。

### 8.1 后端：`make verify`

门禁定义在 `Makefile`。`verify` 依次跑 `verify-static`、`verify-test` 和 `verify-e2e`，各目标也能单独跑（**已强制**）；`verify-fuzz` 和 `verify-flake` 不在 `verify` 里，只在手动触发选 `flake` 时跑，也可以在本地单独跑：

| 目标 | 跑什么 |
|---|---|
| `verify-static` | gofmt；本模块、singleimpl、skipcheck 的 tidy/vet；Linux、macOS、Windows 的 vet 和 staticcheck；`e2e race` 标签的 vet/staticcheck |
| `verify-guard` | 跑完整的 `./internal/archtest`（`-race` 并过 SKIP 名单，含 `TestArchitecture`、`TestGuard`、`TestGuardScripts`、类型级规则与所有元测试）；`singleimpl` 和 `skipcheck` 两个嵌套模块的单测（不依赖数据库或容器） |
| `verify-unit` | 经 `scripts/ci/unit-packages.sh` 选出除 `./internal/archtest` 外的全部包（CI 按 `UNIT_SHARD=1..3` 三分片并行），LPT 提前启动重型包，`-race -count=1 -timeout 15m -p $(P) -parallel $(UNIT_PARALLEL)`，输出过 SKIP 名单 |
| `verify-test` | 依次跑 `verify-guard` 和 `verify-unit`（顶层 `.NOTPARALLEL:` 防止 `make -j` 下 `TestGuard` 的 deadcode 与 `-race` 测试重叠） |
| `verify-e2e` | 真二进制 `-race -count=1 -timeout 25m -p $(P) -parallel $(E2E_PARALLEL) -tags e2e`，输出过 SKIP 名单（`E2E_PARALLEL` 默认 2） |
| `verify-fuzz` | 每个 Fuzz 目标跑 `FUZZ_TIME`（默认 20s），任何一个失败就停 |
| `verify-flake` | 先 `verify-fuzz`；再偶发历史包 `-race -count=20`（超时 60m）；再真二进制 e2e `-race -count=2 -timeout 25m -p $(P) -parallel $(E2E_PARALLEL) -tags e2e`；最后全部包 `-race -count=3 -shuffle=on`（超时 60m），并设 `MOCHY_MACHINE_SOAK=1` 和 `MOCHY_IDLE_WINDOW=60s`。后三步输出过 SKIP 名单 |


所有 go 命令都带 `GOWORK=off`。`make verify TEST_DATABASE_DSN=...` 会把 DSN 传给测试并设 `MOCHY_REQUIRE_PG=1`，PG 一侧跳过即失败（2.2 节）。不带 DSN 时 PG 一侧跳过，结果只说明 SQLite 一侧。`go mod tidy -diff` 不改文件，但它看的是工作区，工作区里改过的 `go.sum` 会让这一步失败（6.4 节）。

后端 CI 的自动检查面向 main 的 PR 和 main 推送，其他分支可手动触发。同一 PR 新推送会取消旧运行。

自动检查中，根目录的 `README.md`、`CONTRIBUTING.md`、`SECURITY.md`、`AGENTS.md`、`CLAUDE.md` 和直接放在 `docs/`、`docs/architecture/`、`docs/knowledge/` 下的 Markdown 按说明文档处理。例外是本文，测试名引用由 `TestVerificationDocTestsExist` 核对，仍走后端检查。测试清单、部署配置、嵌入程序的提示词和 `web/` 下的文件也保留原检查。

只改说明文档时，PR 和 main 都检查提交格式、敏感信息、文件大小和编译产物，跳过后端、前端、浏览器和镜像发布。混合提交按其余路径选择检查，同时保留文档的提交检查。发布前判断是否已有更新版本时也忽略说明文档，避免挡住先前的镜像。

Go 缓存经本地 composite action（`.github/actions/setup-go-cache`）拆成两层（关闭 `actions/setup-go` 内置缓存，避免不同模块集或构建参数的任务共用主键导致残缺快照冻结或互相覆盖）：`GOMODCACHE` 按实际消费的模块范围分键（`verify`/`e2e`/`windows` 仅按根 `go.sum`，`static` 另含 `singleimpl/go.sum` 和钉死工具版本，`harnesses-and-rollback` 另含 `difftest/go.sum`）；各任务独立的 `GOCACHE`（`static` 另含 `~/.cache/staticcheck`）在每次运行恢复、仅 `push` 到 `main` 时回写。后端 `image` 任务与验证任务并行执行（PR 仅验证 `Dockerfile` 构建，仅 `main` 推送不可变标签，`:latest` 推广仍由 `ci.yml` 的 `publish` 严格门控）；托管 runner 在未预配置远端 Buildx builder 时启用按 `backend`/`web` 分域的 GHA 层缓存（仅 `main` 回写），保留预配置的远端 builder；前端 `frontend.yml` 与 `live.yml` 缓存 Bun 包缓存与 Playwright 浏览器，并并行化静态检查与前后端构建。

Linux 预检按 `backend.yml` 的任务分开执行，避免前一步失败挡住后续独立检查。

- `static` 跑 `make verify-static`、`make verify-guard`，再用 `scripts/guard/hygiene.sh --range "$BASE..$BRANCH_SHA"` 和 `scripts/guard/commitmsg.sh --range "$BASE..$BRANCH_SHA"` 查新增提交（`BASE` 为目标提交，`BRANCH_SHA` 为待推分支头，不含临时合并提交）。
- `windows` 在 `windows-latest` 上跑 `go build -tags purego ./...`、桌面与客户端的 `go vet`，以及 `cmd/desktop`、`cmd/mochy`、`internal/host/data`、`internal/hostui`、`internal/machine` 的全量单测（过 SKIP 名单，`-env no-pg,no-machine-soak`）。
- `verify` 按 `UNIT_SHARD=1..3` 三个并行矩阵分片跑 `make verify-unit UNIT_SHARD=...`（由 `TestUnitShardsPartitionAllPackages` 保证全覆盖），`e2e` 跑 `make verify-e2e E2E_PARALLEL=3`。用 PostgreSQL 17，配置 `TEST_DATABASE_DSN`，将 `MOCHY_REQUIRE_PG`、`MOCHY_REQUIRE_REDIS`、`MOCHY_REQUIRE_S3`、`MOCHY_REQUIRE_DOCKER` 都设为 1，保留 SQLite 与 PostgreSQL 矩阵、真实容器、race 和跳过名单检查。
- `harnesses-and-rollback` 要有完整历史，见 8.2、8.3 节。

真浏览器联调见 `live.yml`。它编出带 `-race` 的真实 `cmd/server` 与生产构建的 `web/dist`，用 `web/playwright.live.config.ts`（`retries: 0`）在无头 Chromium 中跑 `web/e2e/live/`（只假模型上游、禁止 stub 任何后端 API，由前端 `live_e2e_no_stub` 棘轮机械守住），检查服务端日志零 `WARNING: DATA RACE`，并通过 `web/scripts/verify-live-report.mjs` 对 `playwright-report/live/results.json` 与 `summary.json` 核验脚本列出的全部主干场景、0 skip / 0 unexpected / 0 flaky、零重试及真实 `/api/*` 与假上游流量。

常规验证中 `verify-e2e` 跑一遍：上线前连跑两遍是为了抖出偶发失败；2026-11-14 复核 CI 历史上的偶发失败，每一次普通的单次运行都已经碰到，第二遍只拉长了关键路径。工作流支持手动触发；选 `flake` 执行重复检查（下一小节）。不设定时任务：现在的提交频率和用户量用不上每晚重复跑，平时 push 和 PR 的 `-race` 跑一遍已经够用；要查偶发失败时手动触发，或在本地跑 `make verify-flake`。整轮验证还要：`go build -o /dev/null ./cmd/...`（e2e 已经编过两个二进制，这一步是给不跑 e2e 的时候用的）。

**重复检查。** 手动选 `flake` 时，工作流只跑 `verify` 任务里的 `make verify-flake`；`static`、`e2e`、`harnesses-and-rollback`、`windows` 都跳过。任务超时 180 分钟。`verify-flake` 依次做四件事，前一步失败，后面的就不跑：

1. **`verify-fuzz`**：普通 `go test` 只重放 `f.Add` 的种子和 `testdata/fuzz` 里的输入，这一步才往种子之外搜。go test 一次只能 fuzz 一个包里的一个目标，所以 Makefile 用 `git grep -E '^func Fuzz[A-Za-z0-9_]+\(f \*testing\.F\)' -- '*_test.go'` 从源码实时发现全部 Fuzz 目标并逐个跑 `FUZZ_TIME`（当前数量用同条 `git grep ... | wc -l` 查，不写死数字）；新加的 Fuzz 函数不用登记。历史上在验证机上跑 `FUZZ_TIME=2s` 约两分钟；默认的 20s 没有实测，按每个目标 20 秒加编译开销估计在 10 到 15 分钟。go test 失败时只打印失败输入的文件路径，CI 的检出随任务丢弃，所以 Makefile 在失败后把新生成的输入文件内容打印出来：把它存成 `testdata/fuzz/<目标>/` 下的文件提交，以后普通 go test 就会重放它。
2. **偶发历史包**：`FLAKE_PKGS` 里的包 `-race -count=20`。
3. **e2e 连跑两遍**：用 `-count=2`，包内并行上限沿用 Makefile 默认值 2。工作流的 flake 运行不起 `e2e` 任务，所以它在 `verify` 任务里跑：那里同样起了 PG、拉了沙箱镜像、设了四个 `MOCHY_REQUIRE_*`。CI 上两遍约 18 分钟，超时沿用 25m。
4. **全部包**：`-race -count=3 -shuffle=on`，设两个只在这里打开的开关：
   - `MOCHY_MACHINE_SOAK=1`：`machine/app` 的 `TestMachineCallsSoak` 是约两分钟的 PG 负载，每次随 `-count=3` 跑 3 遍。没设时它 SKIP，Makefile 在没设的运行里给 SKIP 名单加 `no-machine-soak` 条件，`skips.txt` 里的那条登记只在这个条件下生效。设了它的运行没有这个条件：该用例若仍然 SKIP，算名单外的 SKIP，失败。Windows 任务写死 `-env no-pg,no-machine-soak`。
   - `MOCHY_IDLE_WINDOW=60s`（Makefile 变量 `IDLE_WINDOW`）：`cmd/server` 的 `TestIdleQueries` 量一个没发过消息的 server 在窗口内开了几个事务、几次读。默认窗口 3 秒，比一个存活续期间隔（TTL 45 秒的三分之一，即 15 秒）还短，窗口里可能一次定时工作都没有；60 秒覆盖多个续期间隔和计划内的 purge 作业。`-count=3` 让每个引擎各等 3 个 60 秒。设这个变量不改变判据，只拉长窗口。在验证机上用 60 秒单跑，sqlite 和 PG 两边都过（两边共 122 秒）。

没有覆盖的缺口：重复检查不上传 fuzz 的语料目录，失败输入只留在日志里；没有定时任务，偶发失败要靠平时的 CI 或手动触发才会发现。


### 8.3 发版：回滚兼容

CI（`backend.yml` 的 `harnesses-and-rollback` 任务，与工具模块共享测试 PG 和完整历史检出，并以 `if: !cancelled()` 保留独立信号，触发条件同 8.1）跑 `scripts/rollback-check.sh BASE`（**已强制**）：用 BASE（PR 的目标、或这次推送之前的提交）的源码编 `cmd/server`，跑 `TestRollbackCompat`（含三个 salvage 子测试，以及原生上下文、压缩边界、委派分叉三个兼容子测试）：上一版写一段对话并配一台电脑，本版迁移后读出这段历史、接着写、再配一台电脑，上一版再起来读出四条消息、两台电脑都在、续写、新开一棵树。脚本同时在 git 历史里查找删除 `internal/identity/app/ticket.go` 前的最后一个换票版本（当它存在且不同于 BASE 时另编该版本的 server），一并跑 `TestRollbackIdentityCompat` 验证旧换票表与资料列仍可读。脚本用 Python 3 读取 `go test -json`，按完整名称核对父测试、六个子测试和适用的身份测试。必须逐项通过，缺失、跳过或命令失败均判失败。BASE 没有 `cmd/server` 时报跳过。本地跑：`TEST_DATABASE_DSN=... scripts/rollback-check.sh <上一版提交>`。

回滚检查没有覆盖的两块：

- **旧换票版本的身份回滚**：本仓库首次导入时已停用旧换票表，未导入此前的提交。即使完整检出，脚本也找不到删除 `internal/identity/app/ticket.go` 前的版本，因此会报告未运行 `TestRollbackIdentityCompat`。相关列和表的保留仍靠评审（红线 13）。
- **迁移只扩不缩本身**：没有机械检查拦住一条 `DROP`。上一版还在读写的列和表，靠评审（红线 13）。

怎样算过：退出码是 0。失败时先看日志定位漏跑或失败的用例。若迁移收缩了上一版还在读写的表、列或默认值（红线 13），改成先扩展、下一版再收缩。

### 8.2 其余两个模块和压测

门禁定义在 `difftest/Makefile`、`e2e-frontend/Makefile`。CI（`backend.yml` 的 `harnesses-and-rollback` 任务，触发条件同 8.1）带一个测试 PG，顺序跑下面四步后再跑回滚兼容（**已强制**）：

| 步骤 | 跑什么 |
|---|---|
| Static checks | 两个模块各 `make static`：`gofmt -l .`（除 `.cache/`）为空，`go vet ./...` |
| Unit tests | `difftest` 除根包以外的全部包 `-short`；`make -C e2e-frontend unit` |
| Counting proxy against PostgreSQL | `difftest` 的 `go test ./pgwire`：计数代理对真 PG 的用例（`-short` 跳过它） |
| Statement budget | `make -C difftest budget`（第 3 节）：HEAD 和 `budget.json` 的参照树在这个 PG 上并排跑 3 对，按差值对预算，约 3.4 分钟（含编两棵树）。不要旧系统、不读录像；参照靠完整历史（`fetch-depth: 0`）找到 |

CI 设 `DIFFTEST_PG_ADMIN_DSN` 和 `TEST_DATABASE_DSN`（都指这个 PG），`DIFFTEST_NEW_SRC` 指仓库根目录；不设 `DIFFTEST_OLD_SRC`、`DIFFTEST_REQUIRE_OLD`，也没有旧系统的检出。所以 `e2e-frontend/launch` 里要旧检出的单测在 CI 上跳过（**可跳过**），`difftest/migrate` 的导入用例在 `-short` 下本来就跳过。

下面这些只在本地跑：判法不变，跑了照样挡，但 CI 不跑。

- **要旧系统源码的**：`make -C difftest check`、`diff`、`long`、`migrate`，以及 difftest 根包的单测（`make -C difftest unit` 里跑）。`diff`、`check`、`long` 和根包里读录像的单测，读时拿 `meta.old_sha` 对旧检出的 HEAD（4.1 节）；`check`、`long`、`migrate` 要编旧系统。本仓库不带旧系统的源码。
- **压测**：`make -C difftest load`、`load-multi`、`load-stream` 等（2.8 节）。
- **浏览器流程**：见下一段。

`e2e-frontend` 的浏览器兼容流程（`driver/flows.cjs` 及 `flows_chaos.cjs`、`flows_long.cjs`、`flows_resilience.cjs`）用固定提交的旧前端检出（`eino-flow-ui` `41b42c99`）和旧后端并排核对兼容层行为。当前 `web/` 前端已并入本仓库（其浏览器联调由 `live.yml` 在 CI 运行），而本仓库不带已归档的旧前后端源码，因此 `e2e-frontend` 的浏览器流程只在本地跑，需要核对兼容层放行时在最终提交、干净工作区上产出真实报告（提交一变就作废，重做）：

```sh
make -C e2e-frontend old run multi                      # 旧前端跑旧后端，跑新系统的单实例（SQLite）和 multi，三份报告（2.7 节）；不要带 -skip-build
scripts/guard/frontend-report.sh > e2e-frontend/.cache/release-table.txt   # 放行检查：报告是这个提交跑出来的，再跑 make table
cat e2e-frontend/.cache/release-table.txt
make -C difftest load                                   # 与旧系统并排压测，再跑多实例压测 load-multi（2.8 节；不在 CI）
make -C difftest load-stream                            # 流式那一档；延迟只在同样忙的主机上比（2.8 节）
```

放行时附上：`release-table.txt` 和三份报告 `e2e-frontend/.cache/old/report.json`、`.cache/report.json`、`.cache/multi/report.json`。

怎样算过：每条命令退出码都是 0。`frontend-report.sh` 在工作区有未提交改动、某份新系统报告缺失或其 `server.commit` 不是 HEAD 时退出 1，不往下跑 `make table`（**已强制**，`TestGuardScripts` 的 frontend-report 用例）：`make table` 本身不知道 HEAD，只要求几份新系统报告彼此一致，拿旧提交跑出的绿报告也能通过，这一条靠脚本。`make table`（`report/gate.go`）在这些情况退出 2：旧后端报告的提交不是固定的 `OldCommit`（9fe5a2d），前端不是固定的 `FrontendCommit`（41b42c99），前端不是本次从检出构建的（用了 `-skip-build`，或报告没记构建），前端检出一开始就有改动，某份报告只跑了一次，或 2.7 节列的其余不能并排的情形；这两个固定提交写在 `gate.go` 里，换前端或旧后端基线就是改那两行（**已强制**，`TestUnmatched`、`TestTableGatesPinnedGreenReports`）。三个报告类工具发现问题都退出非零：`make table` 有新系统回退或报告不能并排时（2.7 节），`make diff` 有任何没被 `KnownNewStop` 放过的结果时（2.6 节），压测有出错、漏掉或调用次数不符时（2.8 节）。

### 8.4 桌面发布前的手动验收

e2e 的 S10 用 `--headless` 跑；票据换 cookie 的 HTTP 跳转（`internal/host/httpapi/frontend_test.go`）、窗口状态与首窗调度（`cmd/desktop/windows_test.go`）、Windows 与 Linux 原生钩子（`cmd/desktop/native_windows_test.go`、`cmd/desktop/native_linux_test.go`）以及排空期的控制通道交接（`cmd/desktop/instance_test.go`）已有自动化覆盖，但真实的 WebView 渲染、系统外壳、Dock、托盘、窗口隐藏与再显示，以及外壳替页面做的几件事，仍只能在打包好的 app 里看。所以每次出桌面包（推 `v*` tag，`.github/workflows/release.yml`）都按下面走一遍，macOS（Apple 芯片和 Intel 各一台）、Linux（已装 GTK4 与 WebKitGTK 6.0）和 Windows（Windows 11，含已安装 Evergreen WebView2 Runtime）各验一遍；没走完不发。

准备：macOS 与 Linux 用发布出来的 `install-desktop.sh` 安装（`curl -fsSL <Release 地址>/install-desktop.sh | sh`）；Windows 用发布出来的 `install-desktop.ps1` 安装（`irm <Release 地址>/install-desktop.ps1 | iex`），不要从源码目录运行。

1. **安装**：macOS 首次打开不弹 Gatekeeper 拦截，再装一次覆盖升级，“应用程序”里只有一个 Mochy；Linux 安装后 `~/.local/bin/mochy-desktop` 符号链接、应用菜单项 `io.github.mochyai.mochy.desktop` 与图标到位，缺少 `libgtk-4.so.1` 或 `libwebkitgtk-6.0.so.4` 时明确提示安装命令，运行中重装会完成替换并提示退出后重开生效；Windows 安装后 `%LOCALAPPDATA%\Programs\Mochy\Mochy.exe` 不带 `Zone.Identifier` 标记、开始菜单出现 `Mochy` 快捷方式、不弹控制台黑窗，运行中再次执行安装脚本会完成替换并提示退出后重开生效。
2. **登录和窗口**：窗口打开即进入，不要求登录。在没装过 Mochy 的用户下全新安装（页面还没有 service worker），第一个窗口同样直接进入，不出现 forbidden；在从没打开过 Mochy 的浏览器里点 Open in Browser 也一样。macOS 按 Cmd+W、Windows / Linux 点窗口关闭或 Ctrl+W 关掉最后一个窗口只是隐藏；macOS 点 Dock 图标或托盘 Open Mochy、Linux 点应用图标/托盘、Windows 左键点托盘图标或右键 Open Mochy 回来，页面停在原处。Cmd+N / Ctrl+N 开第二个窗口，关掉它。
3. **窗口位置**：移动、缩放窗口，退出后再打开，回到原位（Linux Wayland 下恢复窗口尺寸与最大化状态）；接过外接显示器再拔掉，窗口出现在可见的屏幕上。
4. **第二次启动**：Mochy 运行时再从“应用程序”（macOS）、应用启动器（Linux）或开始菜单（Windows）打开，只是显示已有窗口或再开一个窗口，不起第二个常驻进程。
5. **托盘**：macOS 菜单栏图标是单色的，深色、浅色菜单栏都看得清；Windows 与支持 StatusNotifierItem 的 Linux 桌面托盘图标清晰且悬停显示 “Mochy”，左键点图标可将窗口带到前台。Open in Browser 用默认浏览器打开页面并已登录；在窗口里进到任意一段对话后点 Reload Mochy，窗口回到首页且仍已登录。托盘的 Show Log 和菜单 Help → Show Log 在访达（macOS）、默认文件管理器（Linux）或资源管理器（Windows）里选中 `logs/desktop.log`；跑过一次命令后，文件里有这条命令的执行记录。
6. **链接**：消息里的外部链接、网页搜索和抓取结果、渠道文档，都用默认浏览器打开，窗口不跳走；设置里的“外部链接”开关留在原处、置灰，说明写着这个窗口里的链接都用电脑的默认浏览器打开。
7. **下载**：导出对话图片，文件出现在“下载”文件夹（Windows 按系统配置的“下载”目录解析，Linux 按 `XDG_DOWNLOAD_DIR` 解析，未设时回落到 `~/Downloads`），重名的加“ (1)”。
8. **通知**：macOS 设置里打开系统通知，弹出系统的授权询问；Mochy 的开关先拨到开，开关下方出现一张转着圈的小卡片，请你在系统窗口里点允许。点了允许，卡片里打勾、显示“通知已开启”，一会儿自己关掉，开关保持开；系统拒绝，或者点别处、按 Esc 放弃，卡片收起，开关弹回关，之后系统再允许也不会自己打开；允许后一次运行结束时弹出通知，点它窗口回到前面并打开那段对话；在系统设置里关掉授权后，Mochy 的开关显示被拒。ad-hoc 签名拿不到授权时，记下来，通知这一项按 `docs/desktop-first-release-plan.md` 2.2 等签名。Linux 上有会话 D-Bus 通知服务时运行结束弹出桌面通知、点击唤起窗口；Windows 上运行结束时弹出系统 Toast 通知，点击通知将窗口带到前台；即使 Mochy 已退出，点击旧通知触发 `-Embedding` 启动也能正常打开，不报未知参数错误。
9. **会话面板**：电脑这一格还在原处，值模糊、上面写“仅本机”，点不开；顶栏不显示“已挂载本机”。
10. **设备页**：只有“本机”一行，显示在线；没有“添加设备”和安装命令。
11. **运行中**：一次运行进行时，macOS 的 `pmset -g assertions` 里有 Mochy 的 `PreventUserIdleSystemSleep`（原因 `Mochy is running tasks`），Windows 管理员终端的 `powercfg /requests` 里 `SYSTEM` 段有 `Mochy.exe`（原因 `Mochy is running tasks`），Linux 桌面会话里通过 `gtk_application_inhibit` 持有防休眠抑制；运行结束约 5 秒后释放。窗口隐藏后运行照常推进。
12. **退出**：有运行时，菜单 Quit、Dock 退出或托盘 Quit Mochy 都先问“N task(s) running”，选 Cancel 继续运行；没有运行时直接退出，进程在排空后结束。确认退出后、进程结束前点 Dock 图标、托盘的 Open Mochy 或再次启动应用，窗口不再出现；进程结束后再打开，照常启动。先退出 Mochy，再用 `--drain-grace=2s` 打开（macOS：`open -a Mochy --args --drain-grace=2s`；Linux：`mochy-desktop --drain-grace=2s`；Windows：`Mochy.exe --drain-grace=2s`），发起一个持续超过 2 秒的流式输出或工具调用，在它尚未结束且剩余耗时仍超过 2 秒时确认退出：不弹 “Mochy stopped”，`logs/desktop.log` 里有 `desktop: stopped (deadline)`（若流或工具在 2 秒内正常收尾，日志记 `desktop: stopped (drained)` 属预期行为，不代表命中排空超时路径）。
13. **注销和重启**：Mochy 运行时从系统菜单注销、重启，有运行和没有运行各一次：系统不提示 Mochy 取消了注销或重启，不弹 “Quit Mochy?”，照常完成；再打开 Mochy，`logs/desktop.log` 里有这次退出的 `desktop: stopped` 一行。
14. **启动失败**：先退出 Mochy，再用 `--listen 10.255.255.1:0` 打开（macOS：`open -a Mochy --args --listen 10.255.255.1:0`；Linux：`mochy-desktop --listen 10.255.255.1:0`；Windows：`Mochy.exe --listen 10.255.255.1:0`），弹出 “Mochy could not start” 和原因（含 Show Log 与 Quit 按钮）；Show Log 在访达、默认文件管理器或资源管理器里选中状态目录的 `logs/desktop.log`。
15. **能力显隐与本机技能**：侧栏不显示“云空间”和“容器”入口，Agent 工具组列表不含云端文件（`s3`）。向 `~/.agents/skills/<name>/SKILL.md` 新增或修改技能后无需重启，页面立即可发现并在选中后注入。
16. **本机记忆**：未开启设置里的“Agent 记忆”时不创建 `~/.agents/memories`；开启后完成对话，记忆文件直接落盘到 `~/.agents/memories`（无需云空间），重置记忆可清空该目录。

怎样算过：16 项在 macOS、Linux 和 Windows 上都和描述一致。不一致的记下现象和机器（芯片、系统版本），修好后重新出包，从头再走。

## 子代理跨轮回报

`run/app` 的存储矩阵覆盖：前台首次工具返回、后台首次通知、连续两次独立唤醒、直接续聊、失败后的继续、同树其他父分支续派、父分支删除、失败/超预算/取消、重复结束。`subagent_background_test.go` 验证旧后台命令完成与新一轮结束竞争时的等待提示，以及 TaskStop 只停止指定轮次、保留早先的后台命令。

`TestSubagentCommandWakeReportsToParent` 用真实服务、真实电脑执行端、固定模型响应和真实短命令，分别在 SQLite/PG 上跑前台及后台四条路径：首轮停下后命令存活，命令结束唤醒原子会话，新任务列在原父任务列表，停止后只发一次新报告。前端相关 48 项测试覆盖元数据、历史结果保持、后台任务变化和后续运行提示。

生命周期成本使用相同存储夹具比较改动前后，单次结束事务不变。两引擎的语句和事务由 store Meter 计数；PG 另用协议代理读取 ReadyForQuery 往返数。下表为同一 store 连续五次测量的范围；预编译缓存和异步通知会影响往返数。

| 路径 | SQLite 语句数 | PG 语句数 | PG 往返数 | 事务数 |
|---|---:|---:|---:|---:|
| 首次后台委派结束 | 41 → 45 | 42 → 46 | 44–58 → 48–58 | 1 → 1 |
| 子会话自动唤醒后结束 | 25 → 40 | 25 → 40 | 27 → 43 | 1 → 1 |

后一路增加的是此前缺失的报告、收件箱、父唤醒和活动更新。来源与待处理工作仅在生命周期边界查询，不加入模型请求循环。新建用户会话的准入不查子会话来源，结束时统一查询一次。重新生成另开分支的行为维持原样，不在本次跨轮回报范围内。

查询计划在 SQLite/PG 的生命周期夹具上实测：来源查询使用分支索引定位首次委派，再关联执行主键；SQLite 对首次委派排序使用临时 B-tree，PG 的小样本对 delegated run 使用顺序扫描。任务列表从 owner 索引筛选，并通过来源子查询补齐父树。两引擎均有排序，PG 小样本也选择了部分哈希关联和顺序扫描。本次不新增索引；这些计划记录的是小样本执行策略。

递归查询后台工作时，子分支归属由最早一条委派的 `execution_runs.seq` 决定。`TestRunsMatrix` 的 `SubagentWork` 在双库核对跨父续派、独立唤醒后的后代、正在停止的后台任务及当前结束项的排除。含 400 对父子的样本中，两库都用已有的 `parent` 索引查子项，只对运行检查首次委派。

聚合渠道的双层重试由 model/app 的 `TestGroupIsOnePublicAttempt` 验证。真实服务的 `TestDeploymentChannelSwitchesSourcesPrivately` 覆盖部署配置到流式输出，usage/data 的 `TestRequestPagesGroupAttemptsAcrossLateSettlement` 在 SQLite 和 PostgreSQL 上核对逻辑请求分页及迟到结算。

## 会话工具

`TestPeerSendAndSessionReads` 在 SQLite/PG 上验证消息重放、列表翻页、owner 隔离及只读不消费输入。`TestCrossingSessionMessagesPG` 在两个独立连接池上并发互发并核对消息数。

同批次并发用例让 A 和 B 互发，并各自向第三个会话投递；两个独立 PG 连接池同时提交，检查各分支消息数和死锁重试数。`TestSessionsDiscoverSendReadReply` 通过真实服务和模拟模型，在 SQLite 和 PG 上验证工具发现、发送回执、目标唤醒、读取历史和显式回复。

读取成本用 `TestSessionReadCostIsBoundedByPage` 的同一组数据测量。两引擎读取有一轮消息的活跃会话均用 1 个只读事务、9 条语句，另开 4 个活跃会话后不变。PG wire 代理观测到这两次调用分别为 21 和 11 次往返，包含首次准备 SQL。5 个活跃会话时，原侧栏全量快照为 1 条语句、4 次往返；新 history 查询 1 项为 3 条语句、8 次往返，同时读取运行状态和下一页边界。在 1 万项数据上，两引擎的 recent 空闲补页和 history 查询计划均使用 `activity_session_order` 索引。

`TestSessionSummaryBytesIndependentOfHistory` 在同一分支追加 2048 条历史标记，两引擎返回给 Go 的摘要字符串合计仍为 68 字节。

## 可观测性

L0 基础原语由 `internal/obs`、`internal/obs/otlp` 与 `internal/obs/pprof` 覆盖：`TestParseAndFormatTraceParent`、`TestParseTraceParentZeroAllocs`、`TestTracerAndSpanLifecycle`、`TestTracerNoExportFastPath`、`TestSpanErrorMessageTruncatedUTF8`、`TestSpanConcurrentRace`、`TestCorrelationContextAndLogHandler` 核对 W3C `traceparent` 零分配解析/格式化、未导出/未采样零 span 分配快路径、span 错误文本 UTF-8 截断、生命周期与并发安全以及 `trace_id`/`span_id`/`run_id`/`work_item` 日志自动注入与去重；`TestMetricsNilSafe`、`TestMetricsExpositionAndHistograms`、`TestMetricsConcurrentRace` 核对空接收者安全、Prometheus 0.0.4 文本格式/单调直方图、HTTP 方法标签归一化与并发竞争安全；`TestResolveConfig`、`TestResolveConfigRejectsBadInputsWithoutSecretLeak`、`TestExporterWireFormatAndHeaders`、`TestExporterPartialSuccess`、`TestExporterPeriodicFlushCloseDrainAndDrops`、`TestExporterQueueOverflowAndErrorLoggingRedactsHeaders`、`TestExporterTransportErrorRedactsEndpointQuery` 核对 OTLP 配置解析、纯标准库 OTLP/HTTP JSON 线格式与 `service.instance.id`、`partialSuccess` 部分拒绝核算、定时/退出排空、队列满丢弃计数与凭据脱敏；`TestCheckLoopbackAddrAndPprofServer` 核对 loopback 限制、禁用 `/debug/pprof/cmdline` 及 `/metrics` 热挂接。

各上下文与入口埋点由对应包在假时钟与真实存储上覆盖：

- 存储、作业、机器与运行：`store/app` 的 `TestStoreMetricsInTxAndRead`、`TestStoreMetricsTxRedo`、`TestStoreMetricsLivenessEvents`、`TestStoreTracingUntracedEmitsNoSpans`、`TestStoreTracingTxAndReadSpans`，`store/sqlite` 的 `TestPoolStatsOfAndAttachMetrics`，`work/app` 的 `TestWorkAttemptMetricsAndCorrelation`、`TestWorkAttemptOutcomeMetrics`、`TestWorkAttemptTracing`、`TestWorkStoppedSchedulerLitmus`、`TestWorkSchedulerAndClaimMetrics`、`TestWorkEndCommitOutcomesAndCorrelatedLogs`，`run/app` 的 `TestAttemptPayloadTraceParentRoundTrip`、`TestAttemptTraceParentBadPayload`、`TestAdmitPropagatesTraceParentToAttemptWork`、`TestRunEndMetricsOutcomesAndDuration`、`TestRunEndMetricsAbandonedRun`、`TestRunEndMetricsRollbackAndReplay`，`run/app/loop` 的 `TestDriveAndToolSpansAndNoArgsLeak`、`TestToolSpanRecordsErrorOutcomeAndPanic`、`TestToolAndDriveSpansRecordInfraAndOutcomeFailures`、`TestDeferredBackgroundPropagatesTraceParent`、`TestRunFirstOutputMetricIgnoresNonSubstantiveAndMultiRound`、`TestRunFirstOutputMetricReasoningAndToolCallStart`、`TestRunFirstOutputMetricTakeoverAfterCommittedRound1DoesNotRefire`，`tools/app` 的 `TestAwaitPayloadTraceParentRoundTrip`、`TestAwaitTraceParentBadPayload`，`machine/app` 的 `TestConnectedCountTracksLifecycle`，`run/worker` 的 `TestAttemptHandlerPropagatesRunCorrelation`。
- 模型路由与故障切换：`model/app` 的 `TestMetricsStreamSuccess`、`TestMetricsGenerateSuccess`、`TestMetricsFailoverUpstreamError`、`TestMetricsFailoverSlowTTFT`、`TestMetricsFitOutputInflightBalanced`、`TestMetricsConsumerCloseRecordsCanceled`、`TestMetricsAndTraceEmptyStreamEOFSkipsTTFT`、`TestTraceStreamSuccess`、`TestTraceFailoverAcrossChannels`、`TestTraceStreamConsumerClose`、`TestTraceAggregateSourceAttr`。
- HTTP 入口与形态策略：`host/domain` 的 `TestPlanMetricsAddr`，`host/httpapi` 的 `TestObserveTraceParentAndServerSpans`、`TestObserveBoundedRoutesAndStreamClassification`、`TestObserveHealthUsesInjectedClock`、`TestObservePanicRecoveryAndErrAbortHandlerPassthrough`、`TestObserveFlushHijackAndUnwrap`、`TestObserveFlushErrorPropagatesToControllerAndSSE`、`TestObserveAdaptiveLoggingAndSecretRedaction`、`TestObservePathSecretsNeverLogged`。
- 端到端装配与二进制入口：`host/wire` 的 `TestObservabilityEndToEnd` 与 `TestTraceWaterfallAndOTLPExportEndToEnd` 在真实栈上核对 W3C `traceparent`（不含 `X-Request-Id`）、主端口不暴露 `/metrics`、独立 `--metrics-addr` 的 405 与全量指标族、从 HTTP 入口经异步 `work.attempt`/`run.drive`/`model.attempt` 与 `store.*` 到假 OTLP Collector 的完整追踪瀑布图与 `service.instance.id`、健康探针不导出、上游模型请求不泄露 `traceparent`、优雅退出排空、`mochy_trace_spans_exported_total`、运行交付指标（`mochy_runs_total`、`mochy_run_first_output_seconds`）与作业调度/入队/认领指标；`cmd/server` 的 `TestStartPprof`、`TestStartPprofServesMetricsAfterBoot`、`TestOpenLogPropagatesCorrelation`、`TestParseConfigOTLP`、`TestOTLPConfigErrorsRedactSecrets`、`TestServerStartupLogRedactsOTLPEndpointQuery` 与 `TestIdleQueries` 核对 pprof/metrics 端口、日志关联、OTLP 配置与凭据脱敏及零额外空闲查库；`cmd/desktop` 的 `TestNewLogHandlerFormatsLevelsAndCorrelation`、`TestNewDesktopCarriesMetricsAddr`、`TestParseConfigOTLP` 核对桌面日志关联与配置透传。
