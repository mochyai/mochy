# Mochy 后端：给接手开发的人和 agent

本文件是入口。先读完这一页，再按第 5 节的路由表读对应文档。规则以本仓库的文档和代码为准；个人记忆、会话历史、外部笔记都不是依据。

## 1. 这是什么

Mochy 是一个自己部署的 AI 聊天加 agent 应用：在网页或手机上和模型对话；agent 能读写文件、跑命令、上网；对话是一棵树，任意消息都能分叉并行；可以把自己的电脑接进来执行工具；一个模型可以挂多个渠道，失败自动切换。

本目录是后端 Go 模块 `github.com/mochyai/mochy`。一份代码支持三种部署形态：桌面应用、单机服务器、多实例云端。

除了 `cmd/`（服务端 `cmd/server`、桌面端 `cmd/desktop`、客户端 `cmd/mochy` 以及沙箱辅助二进制 `cmd/sandbox-helper`），所有包都在本目录的 `internal/` 下：模块要公开，只有二进制是它的对外部分。文档和 archtest 写包路径时省掉这个前缀，`run/app` 指 `internal/run/app`。

- 前端（Vue 3）在 `web/`，入口是 `web/AGENTS.md`。
- 2026-11-14 起线上跑的是本模块。提交历史和早期文档里的“v1”是重构期的代号，指本模块这一代后端，不是版本号。发布版本号接着旧客户端往下排，从 v0.7.0 起。旧后端（模块 `devops-backend`）已停，代码在已归档的旧仓库里，作参照和回退；它的行为约定仍是新代码要守住的基线。发布前必须通过 main 实际提交对应的完整验证。
- 重构正在进行，过程文档是 `docs/architecture/`；它服务于重构，其中的长期内容逐步沉淀进本目录的 `docs/principles.md`、`docs/decisions.md`、`docs/verification.md`、`docs/knowledge/`。

## 2. 红线

违反下面任何一条的改动不能合并。每条后面的括号写今天靠什么挡：写了检查名的是机械检查，都在 `make verify` 或 CI 的 `backend` 工作流里；“评审”表示没有机械检查，评审时逐条对照。理由和展开见 `docs/principles.md`，各检查的现状见 `docs/verification.md`。

1. **一份代码三种形态。** 形态差异只在按轴划分的适配层和配置里，不许按形态分叉代码路径。新功能的方案要写清它在三种形态下的行为。（archtest 规则 4：只有 `cmd/` 选实现，桌面不链接 PG；其余靠评审）
2. **一种形态一个存储引擎。** 桌面和单机用 SQLite，多实例用 PostgreSQL；换引擎只改适配层。SQL 方言、驱动错误码只出现在 `store/` 和各上下文的 `data/` 里。（archtest 规则 1、3：只有 data 层跑 SQL，驱动只在 `store/pg`、`store/sqlite`）
3. **正确性不依赖 SQLite 单写者。** 先读后写一律用 CAS、`ON CONFLICT` 或行锁。存储矩阵是顺序执行的，两个引擎都绿不代表 PG 上没有竞态。（评审；PG 一侧的并发用例：inbox/data 的 `TestSameKeyEnqueueRacePG`、conversation/data 的 `TestForkDeleteInterleavePG` 等）
4. **依赖方向等于调用方向。** 层号表覆盖每个顶层目录；回调、函数类型注入、登记点同样算依赖边，只能出现在登记点名单里。不许为了绕开 import 环而声明接口。L0 定义包（如 `inject`、`store`、`execenv`）里的接口是接缝：契约写在定义包、由契约测试守，谁实现都不算向上的边，不进登记点名单。（archtest 规则 1 管 import 方向；`ruleLayers`：不在层号表、也不在 `unlayered` 名单里的顶层目录判失败；`TestUpwardOnlyAtRegistrationPoints` 跨 `linux`/`darwin`/`windows` 检查具名与已实例化泛型类型对低层接口的实现，只许出现在 `registrationPoints` 名单里；`TestUpwardCallbacksOnlyAtRegistrationPoints` 检查静态可解析的直接向上函数回调注入，只许出现在 `callbackRegistrationPoints` 名单里；动态或间接回调流靠评审）
5. **跨上下文只经对方导出的 app 用例或 domain 类型。** 不许用结构类型去接别的上下文的 `data` 实现。（archtest 规则 1 管 import；`TestNoDataOnlyPorts`：一个接口在本上下文以外只由别人的 `data` 类型实现，判失败）
6. **组合根只组装。** `host/`、`cmd/` 里不写业务规则、错误映射、默认值规则。（archtest 的 `TestWireHoldsNoAdapters`：`host/`、`cmd/` 里的类型，导出的和未导出的都算，实现了某个上下文声明的接口就判失败；业务规则、错误映射、默认值靠评审）
7. **每条业务规则只有一个主人。** HTTP 接口统一由各上下文的 `httpapi` 导出（兼容层 `host/compat/` 已退役）。（评审）
8. **错误不静默。** 不许 `_ =` 丢弃错误，不许把所有错误当成写冲突吞掉，不许 `x, _ := Parse*`。最佳努力的写入也要记日志。（`bare_discard` 棘轮含同行块 `{ _ = ... }`；`bare_discard_typed` 以 0 基线硬禁止多返回值丢弃 `error`；错误处理语义靠评审）
9. **不可信代码不拖垮进程。** 自己开的 goroutine 里执行工具、handler 等外部代码，必须 recover 并转成失败结果。（评审；`toolrttest` 的 `ToolPanicIsResult` 守工具这一处）
10. **事务内状态跟着事务走。** 句柄、计数、缓存挂在 `Tx.OnCommit/Done` 上；InTx 闭包会被重做，不许捕获并修改外层变量或发送/关闭外层通道。（`intx_capture` 棘轮；闭包外写入、通道发送与关闭由 AST + 类型检查）
11. **不擅自改变已有业务行为。** 新的拒绝、上限、默认值，先查旧系统有没有、需求里有没有；旧系统兜住的边界（panic、坏数据、空参数、取消竞态）迁移时逐条核对。（评审；`docs/legacy-tests.tsv` 由 archtest 的 `TestLegacyTestsHaveOwners` 核对）
12. **通用底座。** 不写渠道特判、应用特判；provider 适配只对齐最新一代模型；注释、测试名、提交信息只描述规则，不写渠道名。（archtest 的 `TestModelRules` 查生产代码里按渠道名分支，`TestTestNamesNameNoChannel` 查测试函数名；注释和提交信息靠评审）
13. **迁移能回滚。** 上一版还在读写的列和默认值，本版只停用不删除，下一版再收缩。（`scripts/rollback-check.sh`：CI `backend` 工作流的 `harnesses-and-rollback` 任务用上一版的 server 在本版迁移后的库上读写一遍）
14. **提交卫生。** 提交里不出现密钥、本机路径、内网地址、主机名、会话标识，不提交编译产物和超过 1 MiB 的文件。（`scripts/guard/hygiene.sh`：本地 pre-commit 钩子查暂存区，CI 按提交范围检查这次推送或 PR 新增的提交）
15. **测试只增不减。** 删除测试或任何降级（双引擎改单引擎、真进程改进程内、放宽断言、替换独立 oracle、降低执行频率）必须附可复现变异证据：改坏目标生产代码后，替代测试在同一道门禁下会变红，并在 PR 中列出对照表。（评审；详见 `docs/verification.md` 第 0 节）

## 3. 怎么干活

1. **开工。** 不在主检出上读写。从最新的目标分支开 worktree，执行一次 `git config core.hooksPath .githooks` 打开提交前检查：钩子查本模块，再调用 `web/.githooks/pre-commit` 查前端。这项配置在所有 worktree 之间共用。手跑 go 命令一律加 `GOWORK=off`（Makefile 和 CI 已经设好）。
2. **读。** 按第 5 节读相关文档和代码。改的是旧系统已有的功能，先读它的行为约定和旧代码。
3. **定方案。** 非平凡改动先写方案：三种形态下的行为、改变了哪些已有行为、怎么证明它对、代价（语句数、往返数）。会改变用户可见行为的，先确认再做。
4. **实现。** 守红线，过三问自检（最简、必要、忠实，见 `docs/principles.md` 3.1–3.3）。
5. **验证。** 推送和交付前，按[验证指南第 8 节](docs/verification.md)对最终候选一次跑齐本次改动能等价执行的 CI 检查。遇到规模提示，交付前必须按第 6 节检查项目卫生。交付时分三栏写清实现、应跑检查和实跑结果，列明缺项及原因。
6. **审查。** 准备合并前做隔离审查：需求、设计各一个独立只读审查者，质量由自己审。做法和快照命令见 `docs/principles.md` 3.6。
7. **分支与合并（`main` / `feat/*` / `dev`）。** 只推分支、走 PR，不直推 `main`。分支上的提交和推送不用先问；开 PR 和合并进 `main` 之前要先得到项目负责人确认。同步更新受影响的文档和例外清单。
   - **`main`** 只接收达到公开交付标准的 Squash PR，独占 `:latest` 镜像与 `v*` Release 发布；线上修复与已成熟小改动直接提 PR 进 `main`。
   - **`feat/*`（或 `chore/*`）** 是唯一写新功能与修 bug 的源分支：每个独立功能各自保留一条紧贴 `main` 的分支（仅在确有无法拆开的强底座依赖时允许挂一层底座分支，最多两层），未毕业进 `main` 前不删；内测修 bug 一律回源分支提交，平时随 `main` 推进做 `rebase` 保持最小纯净增量。
   - **`dev`** 是只合不写的预发布联调线，严禁直接在 `dev` 上改业务代码。由 `scripts/dev-sync.sh` 从最新 `origin/main` 出发按当前合并记录重拼而成（零清单文件，支持 `+分支` 加入、`-分支` 撤出、`--list` 查看、`--push` 同步）；某个功能达标毕业时，直接从它自己的 `feat/*` 提 PR 进 `main`（绝不把整条 `dev` 合进 `main`），合完删源分支再跑一次 `scripts/dev-sync.sh` 自动清理。

## 4. 命令

在本目录（模块根）下：

```sh
make verify                                          # 后端主模块的 verify-static、verify-test、verify-e2e
make verify TEST_DATABASE_DSN=postgres://...         # 同上，PG 一侧必须真跑（缺 DSN 的 PG 测试判失败）
make verify-static                                   # gofmt、go mod tidy -diff、vet、staticcheck（含 e2e 标签）
make verify-guard                                    # 全量 ./internal/archtest（-race 过 SKIP 名单）以及 singleimpl/skipcheck 单测（无需数据库）
make verify-unit P=1                                 # -race 跑除 internal/archtest 外的全部包，P 与 UNIT_PARALLEL 默认按核数自适应（容器 cgroup 感知）
make verify-test P=1                                 # 依次跑 verify-guard 和 verify-unit
make verify-e2e E2E_PARALLEL=2                       # 真二进制 e2e，带 race 跑一遍；E2E_PARALLEL 默认按核数自适应
make verify-fuzz                                     # 每个 Fuzz 目标跑 FUZZ_TIME（默认 20s）
make verify-flake                                    # 手动触发：verify-fuzz，偶发历史包 20 遍，e2e 2 遍，全包 shuffle 3 遍（带机器浸泡和 60s 空闲窗口）
GOWORK=off go test -count=1 ./internal/archtest               # 依赖规则加防腐脚本；只看 import 规则加 -run '^TestArchitecture$'（一两秒），含三平台类型规则加 -run 'TestArch|TestUpward|TestNoData|TestWire'（约 10 秒）
scripts/guard/shape.sh                               # 文件行数、目录文件数（archtest 的 TestGuard 也跑它）
scripts/guard/ratchet.sh                             # 只降不升的存量计数（注释里的过程编号；同上）
scripts/guard/hygiene.sh --staged                    # 提交前（要装 gitleaks）；--range BASE..HEAD 查一段提交
make -C difftest load                                # 压测与每轮往返数
make -C difftest budget                              # 每轮语句数、事务数、往返数对 difftest/load/budget.json，超预算失败
TEST_DATABASE_DSN=postgres://... scripts/rollback-check.sh <上一版提交>  # 上一版 server 在本版迁移后的库上读写
scripts/dev-sync.sh [--list | +feat/... | -feat/... | --push]  # 从最新 origin/main 重拼预发布 dev 联调分支（零清单文件，只合不写）
scripts/desktop/build.sh [版本] [输出目录] [os/arch ...]  # 桌面应用：前端嵌进二进制，macOS 出 .app（只做 ad-hoc 签名）与 tar.gz，Linux 出 tar.gz，Windows 出 .zip
```

`cmd/desktop` 链接 Wails，用它的免 cgo 后端（`purego` 标签）。`make` 经 `GOFLAGS=-tags=purego` 统一带上；不经 `make` 直接跑会编到 `cmd/desktop` 的 go 命令时也要带上，否则会编 cgo 后端，Linux 上要装 GTK 和 WebKitGTK 的开发包。

PG 测试没设 `TEST_DATABASE_DSN` 时跳过；设了 `MOCHY_REQUIRE_PG=1` 时改为失败。`make verify` 带 DSN 时自动设它，CI 一律设它，所以那两种跑法里“PG 没跑”不会被报成通过。不经 `make` 手跑时，跳过照旧，要自己确认。怎样才算过、每层查什么、已知缺口，见 `docs/verification.md`。

## 5. 改什么，先读什么

| 要做的事 | 先读 |
|---|---|
| 任何设计决策 | `docs/principles.md`、`docs/decisions.md` |
| 加包、改依赖、跨上下文调用 | `internal/testkit/layers/layers.go`、`docs/principles.md`、`internal/archtest/` |
| 某个上下文的功能 | `docs/architecture/03-context-*.md`（重构期的设计，和代码、`docs/decisions.md` 不一致时以后者为准）；记忆读 `docs/architecture/memory-v2.md`，Monitor 读 `docs/monitor.md`、`docs/monitor-sources.md`；以及旧系统对应功能的行为约定 |
| 存储、事务、迁移 | `docs/knowledge/postgres.md`、`docs/knowledge/sqlite.md`、`store/storetest/` |
| 模型、渠道、协议、思考参数 | `docs/knowledge/model-protocols.md` |
| 工具、执行环境、Docker | `docs/knowledge/docker-and-exec.md`、`docs/knowledge/agent-tools-reference.md`（对齐 Claude Code / Codex 原版语义） |
| 加、删、移测试 | `docs/verification.md` 第 0 节 |
| 测试、门禁、性能、差分 | `docs/verification.md` |
| CI | `.github/workflows/`、`docs/verification.md` 第 8 节；私有环境和部署资料不入库 |
| Go 运行时、PG、SQLite 的已知怪癖 | `docs/knowledge/README.md` |

`docs/architecture/` 是重构期的设计文档，写的是目标结构；代码和它不一致时以代码为准，并把出入记下来。

## 6. 项目卫生、例外和债务

**规模超限必须审查结构。** 子包或路径的包体大小、目录文件数、文件长度超限时，数值本身不挡交付。对本次涉及的存量和新增一视同仁，检查职责边界、重复逻辑和整体结构。文件或目录过大，看能否精简、合并重复或按职责拆分。包体变大，追查引入的依赖和产物来源。

明显能改善可读性或架构的，这次就做，不能以“原来就有”或“不属本次任务”为由跳过。没有实际收益就不重构，别为轻微超限挤行、删有用的注释或硬拆文件。交付时简述检查了哪里、改进了什么，保留超限要说清具体理由。提交卫生、测试覆盖率和数据库语句预算等硬约束照旧。

以下存量问题按清单管理，登记现状，只许变少，新增即失败，删到 0 后规则转为硬禁止。

- `scripts/guard/ratchet/*.txt`：按文件记录的存量计数，规则在 `scripts/guard/ratchet.conf`。包括过程编号、未说明理由的错误丢弃（含 0 基线硬禁止的多返回值类型化检查 `bare_discard_typed.txt`）、测试 Sleep、不可达函数、单实现接口和事务闭包外写入。
- `scripts/guard/skips.txt`：SKIP 的适用条件和理由；名单外的 SKIP 和已失效的条目都失败。
- archtest 里的登记点名单（`registrationPoints`、`callbackRegistrationPoints`）、测试专用包前缀名单（`testOnlyPrefixes`）、时钟存量（`clockDebt`）、`WithoutCancel` 计数名单（`withoutCancelAllow`）、自建 context 名单（`backgroundRoots`）以及裸 `<-time.After` 测试名单（`bareTimeAfterAllow`）。类型级规则的残留名单已经删到 0，转成了硬禁止。
- `scripts/guard/hygiene-allow.txt`：卫生规则的豁免，每条要能说出理由。

改代码时让这些名单变短是好事；让它们变长需要在 PR 里单独说明为什么不能不加。

**碰到耦合太紧的代码**（改一处牵动好几处、边界说不清、抽不出去），不要绕开，它本身就说明那里的实现已经不好了。查清楚是哪里缠在一起，作为单独一项顺手清理掉（单独的提交），让代码保持整洁；要改变用户可见行为的，先确认再做。

## 7. 写作

- 文档用中文，说人话，先写意思再写出处。提交信息用英文，格式 `type(scope): summary`（type 取 feat、fix、perf、refactor、test、docs、chore；scope 是上下文名），写这次改动带来的行为，不写过程编号。
- 注释写不变量和非显然的理由，给下一个读代码的人。不写内部过程编号（会话、轮次、编号），理由直接写出来。（`scripts/guard/ratchet.sh`，存量只降不升）
- 测试名和注释只描述规则，不写渠道名或某次事故。
- 指本模块不写“v1”，免得和版本号混淆。和旧系统对照时，中文写“新系统”。英文注释一般写 the server，和旧接口、旧名字对照时写 native；`difftest` 里，和 old 相对写 new。协议、存储格式、接口路径里的 v1 是真版本号，照旧；重构手册里的差距跟踪表目录 `v1-gaps` 是已有文档名，引用时照旧。
