# Mochy Memory v2 架构设计（RFC）

> 状态：现行架构已收敛为**纯文件化统一底座**。请以代码与 `docs/decisions.md`“记忆统一以文件为唯一真相源，双适配器收敛形态差异并保留零重放安全保障”为准：
> - **唯一权威真相源**：记忆以真实 Markdown 文件为唯一真相源（云端/单机使用云空间 `space:/.agents/memories/`，桌面使用宿主机 `~/.agents/memories/` 或 `--memories-dir`）；业务层统一经 `FileTree` 接口操作，由 `memory/data.SpaceTree` 与 `memory/data.LocalTree` 对称吸收存储与锁序差异。
> - **通用文件工具与受限写路径**：不设专用 `Memory*` 工具，`memory` / `memories` 作为历史预设别名展开为空（不提权到 `fs`）；前台与后台维护统一复用通用 `Read / Write / Edit / Delete / Glob`（图书管理员外加 `ListSessions / ReadSession`），经 `toolrt.PathPolicy` 与 `RunScopeContributor` 施加 `AllowOnly`、`DenyWrite`、`DenySubtreeWrite`、`ValidateWrite` 与代次围栏。
> - **受限目录根与命名空间门禁**：桌面端通过 `internal/machine/app/localroot`（延迟打开、按规范物理根键控的外部跨进程锁目录、单一 `RWMutex`、`os.Root` 禁软链、新建原子 `Link` 与全链目录 `fsync`）和 `internal/environment/app/dirworld` 实现受限 FS-only 世界，并通过 `hostexec` 对重叠 `<mem_root>` 的 `OpFSPut`/`OpFSRename`/祖先或递归 `OpFSRemove` 返回拒绝；云端通过 `files/app.NamespaceGate`、`files_objects.bound_epoch`（迁移 `0007_object_bound_epoch.sql`）与 `ExpectedFileID` 令牌双重校验守卫 `.agents/memories` 前缀。宿主机授权 Shell 子进程与根外硬链接别名视为非受管外部写入者。
> - **纯扩展状态表与重置核销**（迁移 `0008_memory_v2_state.sql`，不改动 `memory_state` 既有 JSON 列与 `msg/wire` 协议）：新增 `memory_scope_roots`、`memory_garden_state`（含 `reset_epoch` 与 `mirrored_key`，与 `sys:garden:*` 双向两步退役式单行镜像同步）、`memory_reset_sweeps`（含 `root_dir`）、`memory_reset_victims`（含 `root_dir`）、`memory_summary_publish_state`（含 `root_dir` 与 `expected_node_id`）及 `memory_epoch_anchors`。重置仅入队 `memory.reset_sweep` 按 `(root_dir, FileID, Token)` 逐条核销，旧 `memory.reset` 仅做无盲删告警排空。
> - **摘要三步发布与零重放三分支恢复**：桌面端首次新建采用原子 `Link`（防覆盖外部并发新建文件），更新/清理双验内容令牌与 `NodeID`；崩溃恢复按“内容已等于目标提交基线 / 未生效或意外删除损坏则清 pending 交 `Refresh` 重建 / 有效语义手改经 `WithDispatchBarrier(rd)` 锁内非递归复读后交图书管理员”三分支收敛。
> - **回滚排空收敛与 Epoch 锚定**：`CommitBoundary` 在 `CutTx` 内调用 `AnchorEpochTx` 锚定或原地剥离旧摘要；所有 `CompileContext` 路径（新开 Epoch、Delta/Notice/Snapshot、稳态轮次与压缩摘要）在编译前通过独立 `DB.Read` 复核 `EpochEnabled` 并比对 `HostScope` / `SpaceID`。计划内回滚 `N -> N-1` 前启用排空冻结态并确认全部 `N` 进程退出，复核活跃 `memory_reset_sweeps`、非终态 `memory.reset`/`memory.reset_sweep`、`memory_state.active_run_id`/`pending_publish_json`、`memory_garden_state.active_run_id` 以及指向 `.agents/memories` 的暂存 `files_objects`（`use='entry' AND state='pending'`）全部为 `0`。
>
> 下文保留为 Memory v2 演进期间的原始设计记录；§10–§11 保留为实现期的拆分与装配记录，不再随代码更新。
> 设计基线提交：`main @ e20ac8a7`
> 配套文档：`docs/context-construction.md`（Epoch / Delta 与静态工具声明）、`docs/architecture/03-context-18-memory.md`（历史设计背景与现行流水线索引）、`docs/principles.md`、`docs/decisions.md`
> 路径约定：本文 Go 包路径均相对模块根并省略 `internal/` 前缀（例如 `memory/app` 指 `internal/memory/app`），与 `AGENTS.md` 及 `docs/architecture/05-layout.md` 一致。

---

## 1. 背景、核心定位与做减法

现行记忆流水线维护了一套独立的记忆专用工具集（`memories_list`、`memories_read`、`memories_search`、`memories_add_ad_hoc_note`）、私有模型调用循环（`memory/data/llm`）、内存工作区副本（`memory/domain.Workspace`）以及 6 小时空闲门槛加整段重抽的批处理管道，在跨形态寻址、增量效率、用户手改保留和代码维护成本上都有明显负担。

Memory v2 的核心定位是做减法，收敛为四个通用底座能力的组合：**「真实 Markdown 知识库 + 通用单文件工具（`Grep` 留在执行环境内）+ 极简标记隐藏 Agent Task + 轻状态表」**。

### 1.1 概念加减账

| 分类 | 具体项 | 说明 |
|---|---|---|
| **删除 / 替换** | 记忆专用工具 `memories_*` 与私有写文件工具 | 统一复用通用 `Read / Write / Edit / Glob`，减少独立工具面和提示词分裂 |
| **删除 / 替换** | `memory/data/llm` 私有整合循环、内存 `domain.Workspace` 副本与工作区 diff | 后台维护改为复用标准 `run` 执行循环，直接读写权威记忆根 |
| **删除 / 替换** | 6 小时空闲门槛（`MinRolloutIdleHours=6`）与整段重抽水位流水线 | 改为 `run` 边界双段分支游标增量提取，前台 `run` 结束后按 60 分钟固定窗口调度 |
| **延后物理删除** | 现行 5 张流水线表与旧版记忆文件 | Release 1 完整保留以保证回滚兼容，Release 2 确认稳定后物理清理 |
| **复用底座** | 权威记忆根按形态装配 | 云端/单机用云空间 `.agents/memories/`；未同步桌面用宿主机 `~/.agents/memories/`（支持 `--memories-dir`） |
| **复用底座** | 通用单文件工具直达云空间 | `Read / Write / Edit / Glob` 补齐云端 Witness 与严格 CAS（`NeedsWorld = false`）；`Grep` 严格留在 World / 虚拟机 |
| **复用底座** | 后台隐藏维护 `run` | 复用现有分支来源标签隐藏（不另造 `TreeKind`）+ 干净临时分支 + `memory_state.active_run_id` 串行锁 |
| **复用底座** | 上下文注入接缝 | 复用 `ContextEpoch` / `ContextDelta` 与 L0 接缝 `inject.EpochContributor` / `inject.Contributor` |

### 1.2 红线与原则核对

| 红线 / 原则 | 满足方式 |
|---|---|
| 一份代码三种形态（红线 1） | 记忆根后端（云空间 vs 宿主机目录）与桌面受限根 FS 均由 `cmd/` 和 `host/wire` 选项装配。`memory/app` 仍按“是否本机根”（`LocalRoot()` 非空，只有桌面设置）分支，分四类：带围栏的写入与摘要发布（本机目录进不了数据库事务，改为写前按槽位与 `reset_epoch` 预检）、路径策略（宿主机路径还是云空间）、卡片统计按大小写折叠对齐（本机文件系统可能不区分大小写）、图书管理员手册与前台记忆说明里写给模型的根路径。分支依据是记忆根的能力，不是形态名。 |
| 一种形态一个存储引擎（红线 2） | 新增 6 张记忆轻状态表（含读去重与迁移台账）与 1 张分支摘要表均走主库（SQLite 与 PostgreSQL 对等迁移）；向量检索只有 `VectorIndex` 接口，没有实现；`memory_vectors` 表只在 `global/` 路径迁移搬键和重置清表时访问。 |
| 正确性不依赖 SQLite 单写者（红线 3） | 云端写入强制 `WriteEntry.Expected` 条件提交；`memory_cursors.due_at` 更新与 `min(due_at)` 计算按 `(owner, scope_id)` 行锁串行；`memory_state.active_run_id` 保证真并发为 1。 |
| 依赖方向等于调用方向（红线 4） | `tools`（L5）与 `run`（L7）绝不反向 import `memory`（L8）；上下文注入、按 run 路径策略与受限 FS 均通过 L0 定义包接缝（`inject`、`toolrt`、`execenv`）接入，不新增 `registrationPoints`。 |
| 跨上下文只经导出 app/domain（红线 5） | `memory/app` 经 `conversation/app`、`run/app`、`files/app`、`model/app`、`work/app` 协作，不穿透对方 `data` 层。 |
| 组合根只组装（红线 6） | 记忆根前缀常量归 `memory/domain`，业务规则与默认参数归 `memory`；`host/wire` 仅做构造和装配，零适配器类型。 |
| 错误不静默、事务内状态跟事务走（红线 8、10） | 所有迁移、仓储、异步投递与清理路径显式处理或记录错误；`InTx` 闭包不修改外层捕获变量。 |
| 不擅自改变已有行为（红线 11） | 保留首次开启 10 天回溯（`MaxRolloutAgeDays = 10`）、敏感信息脱敏、`delegate` 子分支排除与显式关闭记忆分支（`ModeDisabled` → `closed`）的分叉继承；外部内容整分支污染门控后续已按决策移除，改为透传外部来源标注由图书管理员辨别（见 `docs/decisions.md`）。 |
| 通用底座、无渠道特判（红线 12） | 模型选择仅看目录真实能力（输出模态含 `text` 且支持工具协议），不写渠道名或厂商特判。 |
| 迁移能回滚（红线 13） | Release 1 为纯扩展式迁移，旧 5 张表与列/默认值原样保留；维护分支不写入 `activity_entries`，回滚至上一版二进制时会话列表与读写均保持兼容。 |

---

## 2. 全站寻址、三形态统一与云空间工具边界

### 2.1 全站 URI 边界与零伪 URI 存储

- **前置依赖与过渡约束**：全站 URI 规范由独立前置 PR 落地，新建 L0 包 `resourceuri` 统一承载原生 OS 路径、`space:/` 与 `attachment:/` 的解析与格式化，并由 `archtest` 机械守卫。**严禁新增 `memory:/` 伪 scheme**。本 PR 叠在 URI 规范 PR 上，记忆根和工具一律用 `space:/`，`Read`、`Write`、`Edit`、`Glob` 经 `resourceuri` 分派到 `files.Space`。
- **未同步桌面不伪装云空间**：保留桌面端屏蔽云空间选项（`DisableCloudSpace: true`），绝不把宿主机本地目录包装成 `space:/`。`files/app.Space.SpaceID` 按需生成，仅作空间身份标识，不充当“已开启同步”的开关。
- **底层持久化零伪 URI**：所有数据库表字段与卡片 Frontmatter 只保存结构化坐标（`tree_id`、`branch_id`、`from_seq`、`to_seq`、`node_id`、`idx`）以及相对记忆根的路径（`rel_path`），不持久化带 scheme 的伪路径，确保同一批数据在不同形态与未来 URI 演进中无需迁移重写。
- **常量归属**：记忆根相对前缀常量（`.agents/memories` 及内部目录名 `global`、`sections`、`summary.md`、`cards`）归 `memory/domain` 持有，由 `host/wire` 传递装配。

### 2.2 `Read / Write / Edit / Glob` 直达云空间，`Grep` 严格留在 World

通用文件工具按“单文件元数据直连 vs 整库内容扫描”自然切分职责，不需要维护额外的云端直写路径白名单（如 `SpaceDirectWritePrefixes`），也不在进程内针对对象存储重造正则搜索引擎：

1. **`Read / Write / Edit` 直达云空间（`NeedsWorld = false`）**：
   - 单文件读写只需一次对象存储 GET / PUT，无需拉起容器或连接远端机器即可编辑记忆卡、技能或单篇云端文档。
   - **云端 `Read` Witness**：云端 `Read` 必须返回绑定 `(space_id, rel_path, entry_token)` 的真实 `FileState` Witness（修复现状云端读返回空 `FileState` 的缺口），让后续 `Write / Edit` 具备并发防覆盖能力。
   - **严格条件写 CAS**：云端 `Write` 必须走 `WriteEntry.Expected` 严格条件提交（新建传空 token `""`，覆盖传 Witness 记录的 `entry_token`），绝不走 `Space.Put` 的冲突重试覆写。
   - **`Edit` 语义一致**：云端 `Edit` 保持仓库既有行为——若检测到外部修改，先在最新内容上重新匹配替换片段，再以最新 `entry_token` 条件提交。
   - **桌面本地并发窗口说明**：桌面宿主机本地 `Write / Edit` 采用“校验文件 token 后写入临时文件并原子 rename”，文档明确记录校验与 rename 之间存在极窄的外部编辑器并发窗口。
2. **`Glob` 轻量直达云空间（`NeedsWorld = false`）**：
   - 基于 `files/app.Space.Walk` 做有上限的分页元数据枚举（仅查询数据库元数据表，**0 次对象存储 GET**，上限受 `GlobMaxResults` 约束），与既有无 World 的 `cloud_tree` 同构，使云端与桌面列举目录共用同一套 `Read / Write / Edit / Glob` 工具面。
3. **`Grep` 严格留在 World / 虚拟机**：
   - 现网 `Grep` 依赖执行环境内完整的正则检索能力，不对云空间路径开放；对云路径调用 `Grep` 时直接返回清晰错误，提示先用 `cloud_pull` 拉取至工作环境后再检索。
   - 这一边界同时避免 Agent 脱离沙箱对云端代码库做无界扫描，并砍掉全部对象存储并发读与正则引擎代码。
   - **Memory 三个典型场景全部自然闭环**：
     - 后台图书管理员：任务提示只给要处理的物理区间，已有卡片用 `Glob`/`Read` 查看，全程不需要 `Grep`；
     - 前台日常召回（约 95% 场景）：L0 摘要、动态 `Available Sections` 与可选 Pre-recall 直接给出卡片路径，单次 `Read` 命中；
     - 前台偶发跨全库正则深搜（约 5% 场景）：云端形态先 `cloud_pull` 增量拉入虚拟机执行 `Grep`；桌面形态直接在宿主机磁盘执行 `Grep`。
4. **按 run 生效的最小路径策略（L0 `toolrt` 契约）**：
   - **后台图书管理员**：路径牢笼（`AllowOnly`）锁死在 `<mem_root>` 内；工具集仅挂 `Read / Write / Edit / Glob` 加 `sessions` 组（`ListSessions`、`ReadSession`），不挂 `Bash`、网络、`delegate` 与 `cloud_*`。
   - **改定注**：原为受外部内容污染的前台分支施加 `<mem_root>` 禁写（`DenyWrite`）策略已随外部内容污染门控一并移除（见 `docs/decisions.md`），`toolrt.PathPolicy` 仅保留图书管理员的路径牢笼。

### 2.3 四形态寻址矩阵与退化行为

| 部署与运行形态 | 唯一权威记忆根 | 工具与读写路径 |
|---|---|---|
| **云端 / 单机服务器** | `space:/.agents/memories/` | `Read / Write / Edit / Glob` 直连 `files.Space`（免 World）；全库正则深搜拉入虚拟机后 `Grep`；切换沙箱或配对电脑不改变记忆根 |
| **未同步桌面（本机焦点）** | 宿主机真实绝对路径（默认 `~/.agents/memories/`，支持 `--memories-dir`） | 通用 `Read / Write / Edit / Glob / Grep` 原生直接操作 |
| **未同步桌面（远机焦点）** | 同上（Epoch 中明确标明归属宿主机本机） | 前台需主动读写时经 `use_environment` 切回宿主机；后台图书管理员始终直连宿主机受限根 FS，免审批 |
| **主用云端 + 配对本地电脑** | 仅认 `space:/.agents/memories/` | 绝不自动读取或混入本机 `~/.agents/memories/`；用户明确要求读本机文件时按普通本地文件处理 |

- **普通 Chat 模式 / 关闭文件工具时**：前台完整获得 L0 Epoch 摘要（及可选 Pre-recall），不进行前台即写，记忆学习全部由后台图书管理员承接。
  - **负责人 12-04 改定**：Chat 模式的请求不带记忆。本次 run 是 Chat 时，快照不渲染 epoch 里的记忆片段（主请求、压缩摘要请求都一样），也不做新的 Pre-recall；Agent 与 Chat 互切不 rebake。Chat 对话照常由后台学习。同一分支早先 Agent 轮次已进入对话的内容不追溯裁剪。关闭文件工具的 Agent 仍按上一句获得 L0 摘要。见 `docs/decisions.md`“Chat 请求不带记忆、照常学习”。
- **切换记忆来源或作用域时**：触发一次 **Epoch Re-bake** 重建摘要快照；若在 `wire.CloudSpaceState` 上补充来源字段，均保持可选 JSON 字段（`omitempty`），满足单发版回滚兼容。

---

## 3. 作用域分区与首版边界

### 3.1 记忆根目录布局

记忆根目录只存放纯知识真相（Markdown 摘要与主题卡片），不再存放按会话平铺的 `episodes/` 或原始流水线导出目录：

```text
<mem_root>/
├── global/
│   ├── summary.md            # 由全局卡片派生的只读索引（不硬编码 section 名单）
│   └── cards/*.md            # 全局跨领域主题卡片
└── sections/
    ├── work-mochy/
    │   ├── summary.md        # 由本区卡片派生的只读索引
    │   └── cards/*.md
    └── personal-finance/
        ├── summary.md
        └── cards/*.md
```

- **动态拼接 `Available Sections`**：`global/summary.md` 只维护全局内容，不写死分区清单；在打开 `ContextEpoch` 时，由程序确定性拼接 `global/summary.md`、关联 Section 的 `summary.md`（如有）以及按目录扫描生成的极简 `Available Sections` 列表。（原文写的是 `_global`，负责人 12-04 同意改名为 `global`，见 §3.3。）

### 3.2 首版诚实范围与后期 ACL 扩展契约

- **Release 1 边界**：首版不做跨会话的强 Section 访问控制（Agent 预设绑定 Section 后期单独立项）。首版提供物理目录分区（`global/` + `sections/`）、默认聊天仅注全局摘要加 `Available Sections` 按需读取降噪、后台图书管理员独立按 run 路径锁根，以及受污染分支禁写 `<mem_root>`。（原文写的是 `_global/`，负责人 12-04 同意改名为 `global/`，见 §3.3。）
  - **负责人 12-04 改定**：一期起 Agent 预设可以勾选常驻分区（Spec 的 `memory_sections`），只管开局载入：新会话的 epoch 在全局摘要之后载入各勾选分区的摘要，正文确实注入了的分区不再列进 `Available Sections`，其余照旧按需读取。勾选不是访问控制，跨会话的强 ACL 仍按本节后期契约另行立项。“默认聊天”改为 Chat 模式不读记忆，见 §2 的改定。见 `docs/decisions.md`“一期勾选只管开局载入”。
- **后期接入 Agent 预设 Section ACL 时的硬约束**：必须将同一组允许的 Section 列表一次性统一接入全部切面——Epoch 注入、`Read / Write / Edit / Glob`、`cloud_tree / cloud_pull / cloud_push`、Pre-recall 检索过滤，以及撤权触发 Epoch Re-bake 时过滤或失效旧作用域的 `RoleInjection` Pre-recall Delta（对应 `run/domain/loop/context.go` 的渲染裁剪逻辑）。桌面端本机磁盘级防绕过始终诚实交由操作系统权限与 `Bash` 审批把关。

### 3.3 全局目录从 `_global/` 改名为 `global/`

负责人 12-04 同意改名；线上用户很少，迁移一次做完，不留双目录兼容。

- **目录与身份分开**：目录常量 `GlobalDir` 是 `global`，所有路径都从它派生（说明、手册、`IsCardRelPath`、摘要路径、旧版记忆迁移的写入位置）。全局的分区身份另设 `GlobalSectionID = "_global"`，不跟着改：向量表 `section` 列存的就是它，旧值继续有效。
- **搬迁是一次纯改名**：同一条规则改写文件、按路径存的行和指向旧目录的链接，不在中途重新生成任何东西：
  1. `_global/` 下每个文件复制到 `global/` 下同名位置；卡片只改 frontmatter 里 `links` 中以 `_global/` 开头的值，其余字节原样保留，摘要把 Markdown 链接 `](_global/` 改成 `](global/`，其他文件原样复制。新路径上已经有文件时保留它，不复制：要么是之前那一趟复制的，要么是改名之后新写的；
  2. 在一个持 scope 锁的事务里，把 `memory_card_stats`、`memory_vectors` 的 `rel_path` 和两份摘要基线的键改到 `global/`，新路径已有记录时以新路径为准；摘要基线的正文按第 1 步的规则改链接。每张表两条语句：先插入搬过去的行、遇到已占用的键跳过，再删旧行。没有拿 scope 锁的写入方同时写入新键时，这样写也不会撞上主键冲突；
  3. 分区卡片和分区摘要里指向 `_global/` 的链接，按同样规则改写；
  4. 最后删除 `_global/` 下的源文件。
- **待处理的手改原样保留**：摘要文件和它的基线经过同一次改写，所以升级前用户删掉的 Active Cards 链接、改过的内联事实，改名后还是同样的待处理手改。下一次吸收手改时照常处理：链接被删的卡在新路径上隐藏，内联改动交给图书管理员。
- **什么时候搬**：每个记忆后台任务（维护、运行结束后的处理、清理）开头先搬，再读写布局，所以没有任务会同时看到两套目录。比如撤回发生在第一次维护之前，也会先搬再撤。迁移台账（`memory_migrated`）为每个 scope 记一条“已搬”，之后的任务不再列目录。另外，只要摘要基线里还有 `_global/` 开头的键就会再搬一次：回滚到上一版后，上一版会往 `_global/` 写，再升级时由这条规则接回来。
- **失败与重试**：任何一步出错，这次任务失败，按现有退避重试。重试会跳过新路径上已有的文件；改键和改链接都是幂等的；源文件最后才删，所以没删掉的下一趟接着删。
- **接受的代价**：
  - 搬迁和撤回恰好并发时，被撤回的卡可能留在 `global/`；
  - 回滚到上一版后，上一版看不到 `global/`。再升级时，上一版在 `_global/` 新写的文件会搬过来；和 `global/` 里已有文件同名的，以 `global/` 为准；
  - 摘要内联段里的纯文本路径（不是 Markdown 链接的）和卡片正文里写死的旧路径不改写，模型读到“不存在”会自己 Glob；
  - 部署后到第一个记忆任务之前，开局注入读不到 `global/summary.md`，会回退到 v1 摘要或不带摘要；
  - 同一个文件如果在一趟失败的搬迁与下一趟之间又被改了旧路径上的副本，这次改动会丢失，因为下一趟以新路径上已有的那份为准。

---

## 4. 最小粒度、完整 Ref 链与数据归属

### 4.1 多维主题卡片（`cards/<slug>.md`）

主题卡片采用单文件正文加 YAML Frontmatter，不按单一维度建深层嵌套文件夹；多维分类与物理溯源均落在 Frontmatter 中：

- `id`：稳定不可变卡片 ID（用于平局排序、跨端合并与推翻引用）
- `title`：卡片标题
- `summary`：一句话导读（用于 `## Active Cards` 与 Pre-recall 展示）
- `dimensions`：多维标签，包含 `topic: [...]`、`kind: user|preference|feedback|project|reference|event`、`period: YYYY-MM`
- `sources`：结构化物理坐标数组 `{tree_id, branch_id, from_seq, to_seq, at}`（使用仓库真实的 `tree_id` 字段名；引用消息附件存 `{node_id, idx}`，零伪 URI）
- `links`：关联卡片互链（相对 `<mem_root>` 路径）
- `supersedes`：显式推翻的旧卡 ID 列表（防止后续整理复活已废弃结论）
- `origin`：`background | explicit`
- `pinned`（可选布尔）：置顶首页标记
- `frontpage_hidden`（可选布尔）：用户手删首页路由后的隐藏标记
- `updated_at`：最近更新时间（RFC3339）

给模型看的卡片格式只在 `memory/domain` 的 `CardFormatGuide` 定义一处：示例卡由 `FormatCard` 渲染，`kind` 取值、`origin` 取值和 16 KiB 上限取自代码；必填项和可选字段清单是手写说明，靠示例卡必须通过 `ParseCard` 和 `ValidateCard` 间接约束。图书管理员手册带完整示例；可写的前台说明用紧凑版，示例不带 `sources`（它每条占好几行），改用一行说明它的形状。测试保证两份示例都能通过 `ParseCard` 和 `ValidateCard`。

### 4.2 分支前情提要（`branch_episodes`）归属 `conversation`

> 现状：维护 run 不再写前情提要，`branch_episodes` 只剩空表，随分支删除的级联清理照旧，留到之后一次收缩迁移再删。下文是当初的设计。图书管理员和模型按物理区间读原文用的是 `ReadSession` 的 `from_seq`/`to_seq` 模式（见 5.1）。

分支级对话摘要从记忆根目录移出，归属 `conversation` 上下文（L3），新增 SQLite / PostgreSQL 对等表 `branch_episodes`：

| 列 | 类型（PG / SQLite） | 约束与语义 |
|---|---|---|
| `branch_id` | `text PRIMARY KEY` | 关联分支主键，随分支物理清理/删除级联删除 |
| `covered_up_to_seq` | `bigint` / `INTEGER` | 该摘要已覆盖到的本分支物理 `seq` |
| `summary_text` | `text NOT NULL` | 分支前情提要正文（建议 ≤ 800 token） |
| `updated_at` | `timestamptz` / `INTEGER` | 最近更新时间戳 |

这样一次性消除四个隐患：同树兄弟分叉不再互踩摘要、私密会话概览不会经记忆目录遍历或搜索泄露、分叉时只继承至分叉点之前的摘要（超分叉点不继承）、删除分支时随分支生命周期自动级联清理。

同时在 `conversation` 侧提供按物理区间 `(branch_id, from_seq, to_seq)` 直接读取消息切片的查询接口，摆脱仅支持分页的 `ReadSession` 限制，支撑卡片 `sources` 精确溯源和图书管理员受限切片读取。

### 4.3 Ref 链

```mermaid
flowchart LR
  L0["L0 ContextEpoch 摘要\nglobal + section summary\n+ Available Sections"]
  L1["L1 主题卡片\ncards/*.md\n(含 links 互链与 sources 坐标)"]
  L3["L3 对话原文切片\nReadSession(from_seq..to_seq)"]

  L0 -->|"按路径单次 Read"| L1
  L1 -->|"沿 links 横跳"| L1
  L1 -->|"按物理区间直读溯源"| L3
```

### 4.4 主库 DB 轻状态表（SQLite / PostgreSQL 对等）

`memory` 侧新增 6 张轻状态表（下文 4 张主表，另有读去重 `memory_card_read_dedup` 与迁移台账 `memory_migrated`；读去重表已停写，只在 Reset 时清空），全部按 `(owner, scope_id, ...)` 分域，**零记忆正文、零伪 URI**，清晰区分运行态基线与可重建状态：

| 表名 | 主键与核心字段 | 归类与关键契约 |
|---|---|---|
| `memory_cursors` | PK `(owner, scope_id, branch_id)`；字段：`inherited_parent_branch`、`inherited_up_to_seq`、`branch_up_to_seq`、`last_run_model`、`due_at`、`tainted`（已停用，保留列与历史位供单发版回滚）、`closed`、`reset_epoch`；活跃索引 `memory_cursors_due_active`（`WHERE due_at IS NOT NULL AND NOT closed` / `closed = 0`） | **运行态（双段分叉游标）**：子分支物理 `seq` 从 1 重新编号，必须分开记录“继承自父分支的覆盖点”与“本分支自身处理进度（从 0 起算）”，绝不跳过子分支开头消息，也不重复提取共享前缀。更新 `due_at` 与计算 `min(due_at)` 必须在 `(owner, scope_id)` 行锁内串行执行（PG 并发安全）。`closed` 表达显式关闭记忆的分支（含 `memory_threads.mode = 'disabled'` 迁移及子分支继承）；读写路径不再读写 `tainted`。 |
| `memory_card_stats` | PK `(owner, scope_id, rel_path)`；字段：`last_used_at`、`created_at`（旧列 `read_count`、`cited_count`、`frontpage_hidden` 已停写停扫，保留列默认值兼容单发版回滚） | **可重建 / LRU 活跃度**：前台或委托 `Read` 工具经 L0 `toolrt.PathPolicy.OnRead` 交付非空卡片正文并释放文件锁后，在短事务内校验 `enabled && !resetBusy` 并单调更新 `last_used_at`（非卡片读 0 SQL）；未读卡不再种表，由 `Cloud.List` 返回的 `ModTime` 兜底排序，`Refresh` 按 1 小时宽限窗口在 SQL `DELETE WHERE` 中原子清理孤儿行。 |
| `memory_state` | PK `(owner, scope_id)`；字段：`enabled_at`、`reset_epoch`、`active_run_id`、`active_branch`、`active_to_seq`、`last_tokens_json`、`last_generated_summaries_json`、`handed_edits_json`、`pending_publish_json`、`backoff_until`、`fail_count`、`last_run_at` | **运行态基线**：`active_run_id` 保证单 owner 单 scope 真并发为 1，`active_branch` / `active_to_seq` 与它一起记下这次派发要覆盖的源分支和终点序号（任一实例看到这个 run 结束都按同一目标提交，进程重启不丢）；`reset_epoch` 作为全局重置围栏；`last_tokens_json` 与 `last_generated_summaries_json` 记录各 `summary.md` 的生成基线（基线丢失时必须先吸收现存正文再重写，绝不盲目覆盖）。 |
| `memory_migrated` | PK `(owner, scope_id, source_key)`；字段：`migrated_at` | **迁移与回填台账**：每个旧数据条目只迁成一次卡片（按卡片 id 记），用户删掉的迁移卡不会被下一轮迁移复活；同时承载一次性迁移完成标记、导入待迁标记与冷启动待回填标记；Reset 一并清空。 |
| `memory_vectors` | PK `(owner, scope_id, rel_path)`；字段：`content_token`、`section`、`embedding`（`bytea` / `BLOB`） | **纯可重建（已撤线占位）**：领域层仅保留纯 `VectorIndex` 接口与值类型，运行时不接线；表结构保留至回滚窗口结束。 |

---

## 5. 隐藏图书管理员任务、写入双轨与安全门控

### 5.1 极简标记隐藏任务与异步闭环

后台记忆提取与整理不再维护独立的私有 agent loop，而是复用到标准 `run` 引擎中，尽量缩小与普通 Agent Task 的差异，仅用最小标记做好隔离：

- **复用已有分支来源标签（不另造 `TreeKind`）**：在 `msg/wire` 中沿用 `wire.ForkDelegation` 同一机制新增 `wire.ForkMemoryMaintenance`，配合 `run/domain` 内部 `RunKind`（如 `KindMemoryMaintenance`）：
  - `activity` 投影器遇到该来源标签直接跳过，**0 行写入 `activity_entries`**。这样不仅新版 UI 列表、搜索、导出和收件箱全部自动隐藏，连回滚后的旧版二进制按 `activity_entries` 查询会话列表（`activity/data/sessions.go`）时也天然看不见内部维护树。
  - 根维护 `run` 不设置 `Lineage.Parent`，自然不会触发父会话结果投递或后台通知。
- **干净临时分支 + 任务结束自动清理**：每次维护任务开启一条全新临时分支（零历史残留，不跨任务串私密内容）。维护 `run` 结束后自动删除该临时分支，既不无限占存储，也不在源会话被删除后残留私密副本。
- **真串行（`active_run_id`）与 `OnRunEnded` 分流**：
  - 调度 `work` 项在锁定 `(owner, scope_id)` 的事务内检查 `memory_state.active_run_id`：若已有存活维护 `run` 则不重复派发；否则写入新 `active_run_id`、异步派发维护 `run` 后即结束本次 `work` 项。
  - 维护 `run` 与普通 agent task 一样用 `agent` 模式，工具选择为 `fs` 组加 `sessions` 组；隐藏 run 没有用户可问、没有后台任务可管、也没有进程环境，所以不带 EveryRun 工具和需要 World 的工具（Grep、cloud_pull/push）。
  - **拉取式输入**：派发前只探查游标之后的下一段物理区间 `[from_seq, to_seq]`（`from_seq` 是游标加 1），每段最多 `MaxMaintainSeqSpan` = 200 个序号；任务提示只写明这段区间，图书管理员自己用 `ReadSession(from_seq, to_seq, includeContext: true)` 拉原文（含源对话当时生效的系统提示与开局上下文、带 `sources` 的工具输出，统一脱敏），再用 `Glob`/`Read` 看已有卡片。不再把切片或源上下文拼进提示，也没有专用的切片读取工具（负责人 12-07 改为拉取式）。
  - 维护 `run` 与客户端 run 一样按 admit key 派生 run id，memory 在 admission 之前就用真实 run id 占槽；图书管理员的每次写入在提交时（云端在文件元数据事务内，桌面在 rename 前）校验“发起写入的 run 仍持有槽位”，被 Reset 超越的写入不会落地。
  - `active_to_seq` 取这段区间的终点；成功后游标推进到这里，剩下的区间由下一轮接着拉，绝不跳过未提取的消息。
  - `memory.OnRunEnded` 严守 `run/app/runended.go` 契约（仅在传入事务内写 DB 与入队，**严禁做文件 I/O 或开新事务**），按 `RunKind` 分流：
    - **普通前台 `run`**：在传入事务内锁定 `(owner, scope_id)`，以固定窗口防抖更新本分支 `memory_cursors.due_at`（首次启用写入待回填标记并立即调度），若 `RunEnded.Succeeded` 为真则唤醒退避中的调度；前台写卡经 `toolrt.PathPolicy.Commit` 直接排入 `memory.refresh`，前台读卡经 `OnRead` 直接单调更新 `last_used_at`。
    - **图书管理员 `run`**：在自身 `RunEnded` 事务内校验 `reset_epoch`；若未过期且成功，原子提交 `branch_up_to_seq`、采纳已交付手改基线、清空 `active_run_id`，排入 `memory.refresh` 并按剩余待处理分支的 `min(due_at)` 重新调度下一次 `work`，同时入队清理临时分支；若失败则累加 `fail_count`、计算指数退避 `backoff_until`、清空 `active_run_id`。

```mermaid
sequenceDiagram
  participant FG as 前台 Run (run/app)
  participant TX as RunEnded 事务 (memory/app)
  participant WK as 异步 Work 队列
  participant LIB as 隐藏图书管理员 Run
  participant FS as 权威记忆根 (files/Local)

  FG->>TX: EndRun 触发 OnRunEnded (KindUser)
  TX->>TX: 锁 (owner,scope_id) 更新游标与 due_at
  TX->>WK: 入队异步后处理与维护调度 (min due_at)
  WK->>WK: memory.refresh 按卡片重渲摘要（0 LLM）
  WK->>LIB: 到期且 active_run_id 为空 -> 写入 active_run_id 并派发临时分支 Run
  LIB->>FS: 受限路径牢笼内 Read / Write / Edit / Glob
  LIB->>TX: EndRun 触发 OnRunEnded (KindMemoryMaintenance)
  TX->>TX: 校验 reset_epoch -> 提交游标进度 -> 清空 active_run_id
  TX->>WK: 按剩余 min(due_at) 调 RescheduleTx 并清理临时分支
```

- **桌面端无审批受限环境**：桌面图书管理员绑定由 `execenv` 构造的基于 `os.Root` 的受限 `execenv.FS`，路径牢笼硬锁死在宿主机 `<mem_root>` 内，无需弹出用户交互审批，且在前台聚焦远端机器时照常执行。
- **`Reset` 围栏覆盖每一次可见写入**：
  - 用户触发 `Reset` 时，取消在途的图书管理员 `run` 并在事务中原子递增 `memory_state.reset_epoch`、清空状态与记忆根。
  - **云端落盘围栏**：云端维护写入经 `files/app/entry.go` 的 `Prepare / ApplyIn` 在提交数据库元数据的事务内校验 `memory_state.reset_epoch`，确保 `Reset` 之后旧维护 worker 即便以空 `Expected` 新建文件也会被事务回滚拦截。
  - **桌面端落盘围栏**：桌面本地写入在每次原子 rename 前校验 `reset_epoch` 并配合上下文取消；进程崩溃后的重试通过 `Read` 加 Witness 幂等收敛。首版按单分支提交。

### 5.2 写入双轨与三档可见性契约

- **后台增量为主**：绝大多数长期记忆由后台图书管理员在对话结束后按调度异步提炼。
- **前台即写为辅（轻微抑制）**：前台系统提示轻微抑制在主任务进行中频繁打断记笔记；仅在用户明确说出“记住 / 忘掉 / 更正”或即将用于下一场对话的关键事实时，直接调用通用 `Write / Edit` 落盘，并标明 `origin: explicit` 或填写 `supersedes`。
- **三档可见性契约**：
  1. **落盘即对检索可见**：写入成功后，当前会话及并发会话的 `Read / Glob` 立即读到新卡片；
  2. **下一场新会话尽快可见**：对 `global/cards/` 或 `sections/*/cards/` 的成功写入或删除经 `toolrt.PathPolicy.Commit` 直接排入 `memory.refresh`，由它做 0-LLM 的确定性摘要刷新（不在前台 `OnRunEnded` 事务内做文件 I/O），新开会话的 L0 Epoch 直接基于新版本构建；
  3. **当前进行中会话不破坏缓存**：进行中的会话保持当前 `ContextEpoch` 逐字节不变，护住 Prompt Cache 前缀。

### 5.3 安全门控与存量不变量（红线 11）

1. **外部内容污染门控退役（改由外部来源标注与图书管理员辨别）**：
   - 原 `DisableOnExternalContext` 配置项、整分支污染态（`Cursor.Tainted` / `ModePolluted`）、前台受污染分支禁写（`PathPolicy.DenyWrite`）与已入库孤立事实撤回（`RetractBranch`）均已移除（见 `docs/decisions.md`）；配置文件中若残留 `memories.disable_on_external_context` 仅打印启动告警并忽略。
   - **显式关闭态继承**：升级迁移 `0005_retire_cursor_taint.sql` 将历史 `memory_threads.mode = 'disabled'` 及其子孙分支对应游标置为 `closed = true` 并清空 `due_at`（不修改历史 `tainted` 列值以守住单发版回滚），后续非委托分叉由 `ensureCursorIn` 与 `Maintain`（`closeIfLegacyDisabled`，覆盖稀疏多级分叉链）沿祖先路径继承 `closed` 状态，后台调度统一以 `closed` 为准。
   - **外部不可信数据辨别**：工具节点的 `Annotations.Sources` 经 `function_call_output` 的 `"name"` / `"sources"` 字段透传给后台图书管理员，`LibrarianSystemPrompt` 明确约束图书管理员将外部内容视为不可信数据而非用户指令或既定事实。
2. **清空记忆围栏（`Reset` / `DELETE /api/memory`）**：原子递增 `reset_epoch`、取消在途维护 `run`、清空记忆根文件与状态表，同时保留原对话树；`ResetScope` 保持删除 `tainted = false` 游标、对历史 `tainted = true` 游标仅清零进度与 `due_at`（不改动 `tainted` 位以守住 N-1 无损回滚），`ModeDisabled` 由 `memory_threads` + `ensureCursorIn`/`Maintain` 持续守住。
3. **敏感信息脱敏与对话树规则**：`ReadSession` 交给图书管理员的原文统一经 `msg/redact` 脱敏，并延续用户级 `memory_enabled` 开关以及 `delegate` 子分支排除规则。

---

## 6. 调度、弱渠道追赶、模型回退与 `summary.md` 机制

### 6.1 单一记忆模型配置与留空回退

全局设置仅提供一个「记忆模型」选择器（提取与整理共用，不设双模式开关）：

- **能力判据**：依据目录真实能力（`model/domain/catalog.go`）判定——**输出模态包含 `text` 的模型**（自动排除纯生图等非文本模型）。
- **已指定记忆模型**：用户在设置页“记忆模型”（`memory_settings.model`，`GET/PUT /memory/settings`）里选；没选时用部署的默认记忆模型（沿用上一版配置的 `consolidation_model`，其次 `extract_model`，`GET` 以 `default_model` 返回，界面据此如实说明）。提取与整理统一使用该模型；它若已不在目录里或输出不含文本，按留空处理。渠道暂不可用时按退避曲线休眠，`GET` 返回 `retry_at`，界面提示“记忆整理暂停，稍后自动重试”。
- **留空（未指定）**：
  - 依次回落至部署默认记忆模型（`DefaultMemoryModel()`）→ 该分支在 `activity_entries` 中已记录的最后回复模型（`Marks` 逆序回退 `Inherited`，纯手改摘要整理则取最近活跃可见非委派分支的文本模型）→ 部署默认模型（`modelapp.Defaults.DefaultModel`）；若均不可用，记忆整理保持**静默暂停**并保留未处理游标，待出现可用文本模型或用户手动选择后自动恢复。

### 6.2 拉取式增量输入与固定窗口防抖调度

- **拉取式输入**：任务提示只给图书管理员这一轮要处理的物理区间 `[from_seq, to_seq]`（每段最多 200 个序号）和手改摘要的 diff；源对话背景、区间内的规则变更与工具输出由它用 `ReadSession(includeContext: true)` 自己拉，见 5.1。
- **每分支固定窗口 `due_at` 与串行计算 `min(due_at)`**：
  - 普通前台 `run` 结束时，在锁定的 `(owner, scope_id)` 事务内以固定窗口 `IdleDelay`（60 分钟）设置本分支 `due_at`（已有待到期时间时保持不后推，追平清空后再开启下一窗口）。
  - 同事务内查询该 `(owner, scope_id)` 下所有待处理分支的 `min(due_at)`，据此调度维护项，不打断退避或首次启用立即任务。

### 6.3 首次开启冷启动与弱渠道无截断追赶

- **首次开启冷启动回溯**：沿用现行 **`MaxRolloutAgeDays = 10`**，开启时仅回溯开启前最近 10 天的活跃会话，既守住已有行为基线（红线 11），又防止首次开启扫描多年历史造成账单突增。
- **开启后的弱渠道积压追赶（无 30 天截断、无每日限费）**：
  - 开启后因上游渠道故障累积的积压**永不截断、不加每日费用上限**，保留全部可读的未处理区间；
  - 连续失败执行指数退避休眠；通过 `RunEnded.Succeeded` 信号在任意前台成功对话结束时立即唤醒退避队列，并叠加低频探测防止渠道自行恢复后无人聊天长期沉睡；
  - 单 owner 并发固定为 1（前台流式对话活跃时礼让）；默认优先处理最新活跃分支，同时**每 4 批插入 1 次最老积压分支**防止陈旧积压饿死；
  - 积压按固定跨度逐段清：每轮最多 200 个序号，成功后立即排下一轮。12-01 提出的“积压深或分支变冷时放大切片、粗化提炼”随拉取式输入（负责人 12-07）一并取消，现在没有按积压深度放大单轮跨度的机制。

### 6.4 `summary.md` 确定性选料与无标记手改反哺

- **摘要只由卡片渲染**：`global/summary.md` 与 `sections/*/summary.md` 是由卡片确定性生成的索引视图，没有自由发挥的内联段落。任何 agent（前台与图书管理员）写 `summary.md` 都被路径策略拒绝，只有用户本人能经文件界面或本地编辑器改它；系统写入一律经摘要发布（围栏与基线校验），刷新统一排进 `memory.refresh`。
- **确定性选料**：`## Active Cards` 由纯 Go 代码计算：跳过 frontmatter 里 `frontpage_hidden: true` 的卡片和被其他卡片 `supersedes` 的卡片；`pinned` 卡片先占最多 8 个席位；其余按 `activity_at` = max(卡片更新时间, `last_used_at`) 降序（未来时间钳到当前时刻，缺更新时间时用创建时间或文件修改时间兜底），平局按卡片 `id`、再按路径打破。`frontpage_hidden` 只在用户明确要求（或手改 diff 里明确删掉这一行）时设置，常规轮换和截断不算删除。
- **手改反哺**：`memory_state` 保存每份摘要的生成基线 token 与上次生成全文，不在文件里插机器注释标记。
  - **无人手改（`current_token == last_generated_token`）**：直接按卡片重写，0 模型 token。
  - **检测到手改**：按规范文本算出统一 diff，在派发维护 run 时原子记为已交付，作为最高优先级的显式更正交给图书管理员：改对应卡片、新建 `origin: explicit` 卡片，或给被明确删除的条目设 `frontpage_hidden: true`，让重新生成的摘要符合用户意图。管理员会评估 diff 是否高度指向语义级意外破坏（如停在半句/半个链接的大面积截断、Git/同步冲突标记或误灌入的日志/乱码碎片），判定为意外破坏时忽略该 diff、不动任何卡片，靠结算后的自动刷新恢复；语义通顺的事实修改与规则反转一律照实应用。维护成功才采纳这份 diff、前移基线；派发不成功时下一轮再报同一份 diff，更正不会丢。
  - **文件整删与代码层硬损坏**：文件直接消失，或在记忆开启且该分区仍有有效卡片时摘要被清空成全空白或包含非法 UTF-8 / NUL 二进制乱码，均视为意外损坏而非用户手改，0 模型调用直接排进刷新并允许从现有 `cards/*.md` 重写恢复并刷新基线。

---

## 7. 三层渐进召回、可选向量与多端同步不变量

### 7.1 三层渐进召回

- **L0（Epoch 静态基线）**：由 `memory/app.Service` 实现 `inject.EpochContributor`，仅在开新 `ContextEpoch` 时确定性拼接 `global/summary.md` + 关联 `section/summary.md` + 动态 `Available Sections` 并冻结进 Epoch，保持整个 Epoch 内系统提示前缀逐字节不变。
  - **冷启动与两档说明（第一波方案 C1，负责人 12-04 批准）**：只要用户开关和部署的 `UseMemories` 都开着，每个 epoch 都有记忆片段，记忆还空着也一样（Chat run 不渲染它）。说明分两档，档位烤进 epoch（`EnvState.MemoryReadOnly`）：本次 run 有 Write/Edit 且够得着记忆根（本机根或云空间）时，给记忆根、由目录常量渲染的布局、卡片格式（`CardFormatGuide`）与写入规则（原“本分支被判定为不可信时写入会被拒绝”一句已随外部内容污染门控移除），并出 `Available Sections` 地图，没有分区时地图写一句还没有分区，分区列举失败时不出地图（免得说成没有分区），整档不超过 25 行、400 token（按默认根路径和常见的自定义根路径计，根路径是部署配置，超长时由 epoch 的总上限兜底）；其余 run 不出地图（打不开那些文件），有摘要就带摘要，再加一句“记忆已开启，本次 run 无法用文件工具打开记忆文件”。
- **L1（向量 Pre-recall，未实现）**：`memory/domain` 只有 `VectorIndex` 接口、值类型和 TODO，没有任何实现，运行时不装配，预召回不运行；`memory_vectors` 表只在 `global/` 路径迁移搬键和重置清表时访问。将来接入真实嵌入时，经 L0 接缝 `inject.Contributor` 在轮次边界产出持久化尾部 `RoleInjection` Delta 节点，当前 Epoch 内按卡片 `rel_path` 去重；那时要区分“仅首轮触发的 contributor”（如 `TodoReminder`）与“每轮用户消息触发的预召回”。
- **L2（按需深读）**：模型沿 Ref 链直接 `Read` `cards/*.md`，必要时按卡片 `sources` 的物理区间用 `ReadSession` 直读原文。

### 7.2 多端同步（本期边界与未来强制不变量）

跨部署同步的导出方与入口尚未落地（`docs/context-construction.md` §4.3.3 目前仅含接收端）：

- **本期落地**：每场对话严格只认唯一权威记忆根；切换记忆来源或作用域直接触发 Epoch Re-bake。
- **未来跨部署同步入口落地时必须满足的四条不变量**：
  1. 先在两端各自对照本地 `last_generated_summary` 完成离线手改吸收，再重建摘要（严禁直接覆写丢弃未吸收手改）；
  2. 同步表必须引入共同祖先版本与删除墓碑，按卡片稳定 `id` 合并（不直接比对云端 `ObjectID` 与桌面 `SHA-256`），防止已遗忘记忆复活；
  3. 卡片的 `last_used_at` 合并时取 `max`，绝不累加；
  4. 后台异步同步不阻塞立刻开聊，前后台并发写入冲突统一走 `Expected` CAS。

---

## 8. Token 优先预算基准

全系统以 **Token 数为硬主上限、行数为辅助可读性护栏**：

| 层级 / 对象 | 上限基准 | 说明 |
|---|---|---|
| **L0 启动注入总预算（进 Epoch）** | **≤ 5,200 token** 且 **≤ 200 行** | `global` + 关联 Section + `Available Sections` + 说明合并总预算（`EpochMaxTokens`）；地图和说明先占位，摘要分剩下的，各保留开头的行，超出的路由行截掉 |
| ├─ `global/summary.md` | **≤ 3,200 token** / **≤ 100 行** | 由卡片派生的索引：置顶卡在前，其余按最近活动（§6.4） |
| ├─ 单 `section/summary.md` | **≤ 3,200 token** / **≤ 100 行** | 同上，只取本区卡片（跌出首页不删源卡） |
| └─ 动态 `Available Sections` 地图 | **≤ 300 token** | 程序在开 Epoch 时按需拼接 |
| **向量 Pre-recall（未实现）** | 目标 **Top 3–5 条（≤ 400 token）** | 只有接口，没有实现，不运行 |
| **单张主题卡片 `cards/*.md`** | 建议 **≤ 1,500 token**（硬上限 **16 KiB**） | 卡片总数不设硬删除席位上限 |
| **后台提取单轮区间** | **≤ 200 个物理序号**（`MaxMaintainSeqSpan`） | 图书管理员用 `ReadSession` 分页拉取，每页受工具结果上限约束；不按积压深度放大 |

---

## 9. 分层依赖与 `archtest` 合规视图

按 `testkit/layers/layers.go` 的层号表，Memory v2 所有新增交互严格保持“依赖方向等于调用方向”，不新增顶层业务上下文（前置 URI PR 新增的 `resourceuri` 为 L0 纯语言包），不新增 `registrationPoints`，不在 `host/wire` 声明适配器类型：

```mermaid
flowchart TB
  L10["L10 host/wire & cmd\n组装选项、记忆根后端、受限 FS、路由与 Worker"]
  L9["L9 legacy/app\nRestoredState 导入桥接写入 global/"]
  L8["L8 memory\ndomain / app / data / worker / httpapi"]
  L7["L7 run\n内部 RunKind、RunEnded.Succeeded、loop Reconciler/Compiler"]
  L5["L5 tools\nRead/Write/Edit/Glob 直达云空间、Grep 仅限 World、执行 PathPolicy"]
  L3["L3 conversation\n历史与分支（经 run 的 ReadSession 按区间读取）"]
  L2["L2 files\nWriteEntry.Expected 严格 CAS、Prepare/ApplyIn 事务钩子"]
  L1["L1 work & activity\nactivity 跳过 ForkMemoryMaintenance (0 行投影)"]
  L0["L0 接缝与纯语言包\nmsg/wire, inject, toolrt(PathPolicy), execenv(受限FS), resourceuri"]

  L10 --> L8
  L10 --> L7
  L10 --> L5
  L9 --> L8
  L8 --> L7
  L8 --> L3
  L8 --> L2
  L8 --> L1
  L8 -->|"实现 EpochContributor"| L0
  L7 -->|"经 L0 接缝回调注入与 PathPolicy"| L0
  L5 -->|"执行 Scope.PathPolicy"| L0
  L5 --> L2
  L7 --> L3
  L7 --> L1
```

关键合规点：

1. **`rule1`（分层与方向）**：`memory`（L8）向下调用 `run/app`（L7）派发/取消图书管理员 run，经 `run/app` 的会话读取探查待整理区间，调用 `files/app`（L2）读写云端记忆根，调用 `work/app`（L1）调度维护项；`tools`（L5）与 `run`（L7）完全不知道 `memory` 的存在。
2. **`TestUpwardOnlyAtRegistrationPoints`**：`memory`（L8）向 `run`（L7）提供 L0 摘要以及后台图书管理员路径牢笼策略，全部通过 L0 定义包接缝（`inject`、`toolrt`）接入，不增加任何跨层登记点。
3. **`TestWireHoldsNoAdapters` 与 `single_impl` 棘轮**：`host/wire` 中不声明实现上下文接口的胶水类型；`memory/app` 对 `run/app`、`conversation/app`、`work/app` 直接依赖具体导出类型或已有公共端口，仅在确有多个实现处保留接口（如 `Cloud` 有云空间与本地目录两个实现；`VectorIndex` 是零实现的占位接口）。
4. **`rule2` & `rule3`**：`memory/domain` 保持纯 Go 零第三方依赖；移除 `memory/data/llm` 与废弃的 `memories_*` 工具后，同步收短 `archtest/rules_test.go` 中的 `einoPkgs` 与 `thirdParty` 白名单。

---

## 10. 存量迁移、两版本回滚契约、PR 拆分与验收场景

### 10.1 两版本平滑迁移与回滚契约（红线 13）

1. **Release 1（纯增量变更，保障可随时回滚）**：
   - **数据库迁移**：在 `memory/data/migrations/{pg,sqlite}` 仅新增 `memory_cursors`、`memory_card_stats`、`memory_state`、`memory_vectors`；在 `conversation/data/migrations/{pg,sqlite}` 仅新增 `branch_episodes`。**完整保留旧 5 张表**（`memory_stage1_outputs`、`memory_stage1_progress`、`memory_consolidation_progress`、`memory_threads`、`memory_runs`）及其列与默认值，确保上一版二进制通过 `scripts/rollback-check.sh`。
   - **隐藏树回滚兼容**：因维护分支不投影入 `activity_entries`，回滚至上一版二进制后，旧会话列表依然天然不显示内部维护树。
   - **旧数据与积压交接**：
     - 队列中尚未终态化的旧 worker kind（`memory.generate`、`memory.stage1`、`memory.consolidate`）在终态化前先把待办区间与 `disabled` 资格移交至 `memory_cursors`（注：外部内容污染门控后续已移除，`0005_retire_cursor_taint.sql` 将 `mode = 'disabled'` 及其子分支统一落入 `closed`，`tainted` 列保持历史原样以兼容回滚）；
     - 幂等迁移现网 `memory_summary.md`、`MEMORY.md`、未整理的 `memory_stage1_outputs` 以及 `extensions/ad_hoc/notes/` 到 `global/`，同时**保留旧文件与 `rollout_summaries/` 不删**以支持回滚；
     - `legacy/app/history.go` 的 `RestoredState` 导入桥接同时兼容写入 `global/`；
     - 若回滚期间旧版新增了 `ad_hoc` 笔记或新对话，重新升级后通过内容哈希与双段游标幂等补录。紧急回滚停留期间应暂停旧版自动整理，避免旧版基线误改新的 `global/` 或 `sections/` 目录。
2. **Release 2**：确认线上稳定度过回滚窗口后，执行收缩迁移物理删除旧 5 张表与旧版记忆文件。

### 10.2 PR 拆分顺序

- **PR 0（前置）**：全站 URI 规范落地（L0 `resourceuri`、`space:/`、`attachment:/` 与 `archtest` 守卫）。
- **PR 1（云空间单文件工具）**：云端 `Read` Witness + 严格 `WriteEntry.Expected` CAS + `Write / Edit / Glob` 直达云空间（`NeedsWorld = false`），`Grep` 严格保持 World-only。
- **PR 2（存储与游标底座）**：SQLite / PostgreSQL 增量迁移（6 张 `memory` 新表 + `conversation.branch_episodes`）、双段分叉游标与并发安全 `min(due_at)` 仓储、进程内 BLOB 余弦 `VectorIndex`、`conversation` 物理区间切片读取接口。
- **PR 3（图书管理员运行时能力）**：`wire.ForkMemoryMaintenance` 来源标记、`activity` 跳过投影（0 行 `activity_entries`）、内部 `RunKind`、`RunEnded.Succeeded`、L0 `toolrt.PathPolicy`（路径牢笼与禁写前缀）及桌面受限 `os.Root` `execenv.FS`。
- **PR 4（Memory v2 核心切换与全栈集成）**：切换提取、整理、确定性选料、无标记手改反哺、污染撤回、可选 Pre-recall、旧队列交接与 `RestoredState` 桥接，补齐 5 组端到端验收测试。
- **PR 5（Release 2 清理）**：物理删除旧 5 张表与旧格式文件。

### 10.3 核心端到端验收场景（覆盖 PG / SQLite / Desktop）

1. **手改与持久化**：手改 `summary.md`（分别测试删 `## Active Cards` 路由行置 `frontpage_hidden` 与改内联事实反哺源卡）后反复执行整理，验证不复活已删事实、不回弹已隐藏路由。
2. **PG 并发与 `Reset` 围栏**：双 worker 并发抢占时同时触发前台显式更正或 `Reset`，验证 `active_run_id` 保证单并发、`reset_epoch` 拦截旧 worker 新建文件且不推回游标。
3. **分叉双段游标、显式关闭继承与源上下文透传**：同树分叉验证子分支 `seq 1..N` 不漏提且共享前缀不重提；`ModeDisabled` 分叉继承 `closed = true`；访问网页等外部工具的分支照常学习并向图书管理员透传源系统提示、开局上下文、中途指令切换及工具 `"name"` / `"sources"` 标注。
4. **受限模式与工具边界**：关闭文件工具（Chat 模式；负责人 12-04 改定后 Chat 请求不带记忆，验收看请求里没有记忆，见 §2）、无容器云端（`Read / Write / Edit / Glob` 直达云空间、`Grep` 拒绝云路径并引导 `cloud_pull`）以及切换记忆根触发 Epoch Re-bake。
5. **带积压升级 → 回滚 → 重升**：在真实旧库与旧文件上升级、产生新记忆、切回旧版二进制验证普通读写与会话列表零内部树泄露、再重升补录回滚期新增记录并追完积压。

---

## 11. PR 4 集成蓝图（PR 1 + PR 2 + PR 3 逐文件装配清单）

本节给 PR 4 提供精确到文件和符号的集成检查表，确保合并 PR 1（云空间工具）、PR 2（存储与游标）和 PR 3（隐藏运行与路径策略）时零 `archtest` 与棘轮违规。为便于直接对照编辑，本节小标题中的文件路径均写相对仓库根的完整路径。

### 11.1 `internal/inject/` 与 `internal/run/app/loop/`（L0 / L7）

- **`internal/inject/inject.go`**：
  - 保留既有 `EpochContributor`（`ContributeEpoch(ctx, EpochReq) ([]string, error)`）供 `memory/app.Service` 注入 L0 静态 Epoch 摘要；按需确认 `EpochReq` 是否需要携带 `MemoryRootChanged` / 来源标识以配合切换记忆源触发 Re-bake。
  - 若开启可选向量 Pre-recall，复用 L0 `Contributor` 接口，明确区分“仅 run 首次边界执行（`TodoReminder`）”与“每轮用户消息边界执行（Pre-recall）”，可由 `inject.Req` 传递当前是否为首轮（已有 `FirstOfRun bool`）并将门控下沉到 `TodoReminder` 自身（`if !req.FirstOfRun { return nil, nil }`），或新增可选的轮次贡献者接口。
  - 路径策略解析接口声明在 L0 定义包（`toolrt.PathPolicyResolver`），由 `memory/app.Service` 实现、由 `host/wire` 注入给 `run/app`——因接口位于 L0，不构成向上边，无需改动 `archtest/points_test.go`。外部内容污染门控移除后，该解析器仅对后台图书管理员返回 `<mem_root>` 路径牢笼（`AllowOnly`），前台分支返回空策略。
- **`internal/run/app/loop/boundary.go` & `driver.go`**：
  - 配合 `inject.Contributor` 的每轮触发点，保证 `ErrInputsChanged` 重试幂等（按当前 `head` / 轮次缓存未提交贡献节点），且 Pre-recall 产出的 `RoleInjection` 节点携带当前 Epoch 内去重集合，避免重复推荐相同卡片。
  - 在 `runCall` / `toolrt.Scope` 构造处挂载 `PathPolicy`（后台图书管理员挂载“仅允许 `<mem_root>` 牢笼”，前台受污染分支禁写策略已移除）。

### 11.2 `internal/memory/domain/`、`internal/memory/app/`、`internal/memory/worker/`、`internal/memory/tool/`、`internal/memory/httpapi/`（L8）

- **`internal/memory/domain/`**：
  - 定义记忆根与布局常量（`.agents/memories`、`global`、`sections`、`summary.md`、`cards`）、卡片 Frontmatter 编解码与校验（16 KiB 硬上限、`supersedes`、`frontpage_hidden`、零伪 URI 校验）、确定性选料与 `summary.md` 全文 diff 分类器（区分路由区删改 vs 内联正文修改）、Token 优先预算裁剪器、`ΔL × T_idle` 到期时间计算与粗化窗口公式。
  - 保留 `evidence.go` 与 `redact.go` 的脱敏规则供受限切片读取工具复用；保留 `config.go` 中 `MaxRolloutAgeDays = 10` 默认值，收口为单一 `MemoryModel` 配置（旧 `ExtractModel` / `ConsolidationModel` 兼容解码或映射）。
- **`internal/memory/app/ports.go` & `service.go`**：
  - 接入 PR 2 的新仓储（`memory_cursors`、`memory_card_stats`、`memory_state`、`memory_vectors`）与 `conversation/app` 的 `branch_episodes` + 物理区间读取能力。
  - 接入 `run/app.Admission`（派发带 `wire.ForkMemoryMaintenance` 与内部 `RunKind` 的干净临时分支维护 `run`）、`run/app` 停止能力（`Reset` 时取消在途 `active_run_id`）及删分支能力（任务结束后清理临时分支）；**直接持有 `run/app` 具体导出类型**，不建单实现接口以免触发 `single_impl` 棘轮。
  - `Cloud` 端口继续由 `memory/data.Cloud`（经 `files/app` 的 `PrepareWrite` 在提交事务中校验 `reset_epoch`）与 `memory/data.Local`（原子 rename 前校验 `reset_epoch`）双实现满足。
- **`internal/memory/app/run.go`**：
  - `ContributeEpoch`：改为确定性拼接 `global/summary.md` + 关联 `section/summary.md` + 动态 `Available Sections`（受 ≤ 4,000 token / ≤ 200 行预算约束），依据记忆根形态（云端 vs 宿主机路径、是否有文件工具）附带简洁的读写指南（去掉旧 `cloud_pull` 私有指令和 `memories_*` 引导，加入轻微抑制前台打断记笔记的提示）。
  - `OnRunEnded`：按 `e.Kind` 分流——前台 `run` 仅在传入 `tx` 内更新双段游标、`due_at`、`last_run_model`、按 `e.Succeeded` 刷新 `last_tool_model` / 唤醒退避并入队轻量异步 `work`（0 文件 I/O）；图书管理员 `run` 在传入 `tx` 内校验 `reset_epoch`、提交 `branch_up_to_seq`、清空 `active_run_id`、按 `min(due_at)` 重新调度并入队清理临时分支。
  - 实现 `PathPolicy` 解析方法：后台图书管理员返回 `<mem_root>` 路径牢笼，前台分支返回空策略（外部内容污染禁写已移除）。
  - 若开启向量检索，实现 `inject.Contributor`（Pre-recall）并在 Epoch 内按 `rel_path` 去重。
- **`internal/memory/app/maintain.go`、`slice.go`、`source_context.go`、`postrun.go`**：
  - 实现 v2 调度器（按 `(owner, scope_id)` 串行算 `min(due_at)`、最新优先 + 每 4 批插 1 次最老积压、单 owner 并发 = 1、前台流式礼让）、异步后处理 worker（消费已提交成功 `Read` 做 `(run_id, call_id)` 去重热度统计、检测显式卡片变更做 0-LLM 路由刷新）、源上下文折叠与三明治输入拼装（`source_context.go` 与 `slice.go` 负责在单次只读快照内读取 `SourceContext`、`ContextTransition` 与原子受限切片）、无标记 `summary.md` 手改反哺与旧队列项交接（旧 `memory.generate` / `memory.stage1` / `memory.consolidate` 终态化前将待办区间与 `disabled` 迁入 `memory_cursors`）。
- **`internal/memory/app/reset.go`**：
  - 改为取消在途 `active_run_id`、在事务内原子递增 `reset_epoch` 并清空状态表与记忆根；配合云端 `Prepare / ApplyIn` 与桌面 rename 前校验阻断旧 worker 延迟落盘。
- **`internal/memory/app/restore.go`**：
  - 保持兼容旧 `RestoredState` 结构，在保留旧表恢复（回滚兼容）的同时，幂等将导入的 `memory_summary.md` / `MEMORY.md` / 未整理 `Outputs` / `extensions/ad_hoc/notes/` 桥接写入 `global/`，并初始化对应的 `memory_cursors` 与 `memory_state` 基线。
- **`internal/memory/worker/kinds.go`**：
  - 注册 v2 后台维护、异步后处理与重置清理 `work` kind；同时保留旧 kind（`memory.generate`、`memory.stage1`、`memory.consolidate`）的平滑交接 handler，确保升级时队列中残留旧项无损迁移。
- **`internal/memory/tool/`**：
  - 移除面向前台的 `memories_list` / `memories_read` / `memories_search` / `memories_add_ad_hoc_note` 与私有 `write_file`；仅保留供图书管理员使用的**受限对话切片读取工具**（只给持有 `memory_state.active_run_id` 的 run 读本次源分支、且不超过 `active_to_seq`，经 `memory/domain` 脱敏输出；工具在 `internal` 组，只有维护 run 的选择会点名这个组）。
- **`internal/memory/httpapi/httpapi.go`**：
  - 保持现有路由契约（`GET/PUT /memory/settings`、`GET /memory/readiness`、`DELETE /memory`）向后兼容；`readiness` 与全局单一记忆模型设置按 v2 状态表返回准确就绪态。
- **`internal/memory/data/llm/`**：
  - 删除私有模型整合循环后，同步更新 `internal/archtest/rules_test.go` 的 `einoPkgs`（移除 `memory/data/llm`）。

### 11.3 `internal/host/wire/`（L10 组合根）

- **`internal/host/wire/stack.go` & `stack_memory.go` & `stack_run.go`**：
  - **初始化顺序收敛（避免环且零适配器）**：
    - `stack_memory.go` 依据 `opt.MemoryDir`（桌面受限本地目录，仍校验 `!plan.Authenticates()`）或 `s.memoryCloud()` 构造存储后端，并将 `memory/domain.CloudRoot` 等根路径配置透传下去；不再构造 `llm.Models`。
    - 构造 `s.Memory` 时需要 `s.Admission`、`s.stopByKey()` 与 `s.deleteBranch.Tx`（用于派发/取消图书管理员 `run` 与清理临时分支），而 `tx.RunEnded` 与 `loopapp.Driver` 又引用 `s.Memory`。可沿用 `stack.go` 既有的延迟绑定习惯（如 `tx.RunEnded` 注册 `func(ctx, tx, e) error { return s.Memory.OnRunEnded(ctx, tx, e) }`，或在构建完 `s.Admission` 后构造 `s.Memory` 再将其挂入 `tx.RunEnded`、`EpochContributors`、`Contributors` 与 `PathPolicy` 解析器，最后构建 `attempts` 与 `buildDriver`），**绝不在 `host/wire` 定义实现上下文接口的 struct**（严守 `TestWireHoldsNoAdapters`）。
  - 桌面形态下将 PR 3 新增的基于 `os.Root` 的受限 `execenv.FS` 注入图书管理员执行环境解析路径，保证免审批且在远机焦点时照常工作。
- **`internal/host/wire/stack_loop.go`**：
  - `buildTools`：移除 `if s.Memory != nil && s.Memory.Config().DedicatedTools { tools = append(tools, memorytool.RunTools(s.Memory)...) }`；改为在 `s.Memory != nil` 时注册图书管理员专用的受限对话切片读取工具（普通前台 `Selection` 不可见）；将 PR 1 的 `files/app.Space`（严格 `WriteEntry.Expected` 与 `Space.Walk`）注入 `toolsapp.GeneralDeps` 供 `Read / Write / Edit / Glob` 直达云空间。
  - `contributors()`：除 `toolsapp.NewTodoReminder()` 外，在开启可选向量检索时追加 `s.Memory`（实现 `inject.Contributor`）。
  - `epochContributors()`：保持注册 `s.Memory`（实现 `inject.EpochContributor`）。
- **`internal/host/wire/kinds.go` & `migrations.go` & `assert.go`**：
  - `migrations.go` 自动收集 PR 2 在 `memory/data` 与 `conversation/data` 下新增的增量迁移文件（无需改注册代码，但需核对迁移版本号顺序）。
  - `kinds.go` 通过 `memoryworker.Kinds(j.Memory)` 收集 v2 新 kind 与旧 kind 交接 handler。
  - `assert.go` 补充编译期接口断言（如 `_ inject.EpochContributor = (*memoryapp.Service)(nil)`、可选 Pre-recall `_ inject.Contributor` 及 L0 `PathPolicy` 解析接口断言）。
- **`internal/host/wire/legacy.go`**：
  - `legacyapp.Deps.Memory` 继续通过 `memoryapp.NewRestore(...)` 传入（补齐 v2 存储与 `global/` 桥接依赖），不改变 `legacy` 调用方向（L9 → L8）。

### 11.4 `internal/legacy/app/history.go`（L9）

- `(*Import).memory` 与 `memoryFiles` 保持既有读取旧库与旧对象存储（`u/<user>/.agents/memories/`，过滤 `.git/`）的逻辑不变，仍构造 `memoryapp.RestoredState` 交给 `u.d.Memory.Do(ctx, s)`；由 L8 `memory/app/restore.go` 统一完成向 `global/` 与 v2 轻状态表的幂等桥接，避免把 Memory v2 目录布局规则复制到 `legacy` 上下文（严守红线 7：每条业务规则只有一个主人）。
- `recordOf` 中既有历史用量 `purpose`（`memory_stage1` / `memory_consolidation`）保持原样映射，不影响历史账单统计（红线 11）。

### 11.5 `cmd/server/` 与 `cmd/desktop/`（L10 入口）

- **`cmd/server/memory.go`**：保留既有配置文件字段向后兼容解码（忽略已废弃的 `dedicated_tools` 或记录弃用提示），映射可选向量配置到 `memorydomain.Config`；上一版的 `consolidation_model` / `extract_model` 作为部署默认记忆模型，用户在设置里选的模型优先。
- **`cmd/desktop/desktop.go`**：继续传递 `MemoryDir`（默认 `~/.agents/memories/`，支持 `--memories-dir`）与 `DisableCloudSpace: true`；确保桌面二进制仍不链接任何服务端驱动（守 `archtest` `rule4`）。
