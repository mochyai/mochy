# 上下文构建重设计与多形态收敛方案

状态：已实现，随桌面首版（PR #4）合入 `main`（除 4.3.3 的导出方和入口外，Phase 0–4 均已落地，含后端读写分离 Reconciler / Pure Compiler、工具装配收敛与方案 A、桌面未同步云空间关闭与 `~/.agents/skills` 实时发现、前端按能力显隐与缓存重建提示、两层前缀守卫与端到端验证）。4.3.3 写的原生跨部署分支导出/导入只做了接收端，没有导出方，也没有入口。

本文描述 Mochy 模型请求上下文构建（Context Construction）的完整重设计，以及与之耦合的 `tools` 装配收敛、前置历史清理、桌面形态能力收敛（云空间、技能、容器页、记忆）与两层前缀缓存守卫方案。

文中包路径相对模块根并省略 `internal/` 前缀（与 `AGENTS.md`、`internal/testkit/layers/layers.go` 一致）。设计基线核对自 `origin/feat/desktop-shell`（`6c84406`）合入 `origin/main`（`5db5b46`）后的代码。

---

## 1. 背景、目标与非目标

### 1.1 现状问题（从第一性原理拆解）

今天一次模型请求的上下文拼装横跨四个位置，把“读取运行时活状态”和“构造历史请求字节”混在了一起：

1. **工具声明承载易变状态，破坏前缀缓存**：
   - `agent/skilltool` 实现 `toolrt.Selective`，把 `<available_skills>` XML 列表和 `name` 参数 `Enum` 拼进 `activate_skill` 的 `ToolInfo`；
   - `run/delegatetool` 实现 `toolrt.Selective`，把 `Saved agents` 列表拼进 `Agent` 的 `ToolInfo.Desc`；
   - `tools/app/web.go` 在进程启动时把 `now.Format("January 2006")` 烤进 `WebSearch` 的 `ToolInfo.Desc`；
   - `tools/app/read.go` 把 `files://` 云空间说明写死在 `Read` 的静态描述里；
   - `agent/app/resolve.go` 在准入时把完整的 `Skills`（含正文与描述）和 `Presets` 快照冻死在 `RunConfig` 中，导致运行中修改技能或预设无法生效，跨轮次修改又直接改写 `tools[]` 前缀。
2. **临时注入抬升至 `Lead`，每次出现和消失都打断前缀缓存**：
   - `run/domain/loop/context.go` 的 `PlanModel` 把 `TodoReminder` 这类 `RoleInjection` 抬升到 `ModelContext.Lead`（插在历史最前面），只给本轮所在的 run 看、下一次 run 又撤掉，导致出现时全量重建缓存、消失时再次全量重建缓存。
3. **跨设备 / 切模式 / 切预设导致 `tools[]` 收缩，触发上游 400**：
   - 硬协议事实：**Anthropic Messages API 与 Google Gemini API 要求 `messages[]` 中出现过的每一个 `tool_use` / `functionCall` 工具名都必须存在于当前请求的 `tools[]` 声明中，否则直接返回 HTTP 400**。
   - 一旦会话从云端同步到无云空间的桌面端、从 Agent 模式切到 Chat 模式、或切换到工具更少的 Agent 预设，按当前配置重算 `tools[]` 会直接把历史里调用过的工具删掉。
4. **滚动发布与桌面/服务端版本差导致 `tools[]` 字节漂移**：
   - 每次 `Drive` 直接调活的 `Tools.Describe(sel)` 读取当前二进制编译出的 `ToolInfo`；只要新版二进制微调了一句工具描述或参数文案，进行中的长会话在滚动发布后就会全量缓存失效。
5. **`tools` 装配存在两套重叠路径与形态泄露**：
   - `tools/domain` 同时存在 `Select` 和 `Assemble`、`WorldCaps` 和 `RequireNeeds`，但生产代码 `Catalog.AssembleToolSet` 已无任何调用方，仅剩测试还在维护；`Needs.Files` 仍由 `Catalog.caps` 硬编码 `Files: true` 敷衍过去；桌面端仍然无条件注册 `CloudTools`、挂载云空间路由、前端硬编码显示云空间与容器标签页；`memory` 则另起炉灶在 `memory_threads.context` 与 `memory_runs` 里手工钉死上下文。

### 1.2 从基本事实推出的核心结论

基于五条硬事实：

- **事实 1（缓存匹配是严格字节前缀）**：各家 Prompt Cache 按 `tools[] -> system -> messages[0..k]` 的顺序做严格前缀匹配；任意前部字节变动都会让其后全部 token 缓存失效。
- **事实 2（协议禁止孤儿 `tool_use`）**：Anthropic 与 Gemini 拒绝 `messages[]` 中存在但 `tools[]` 中缺失的工具调用；但它们允许 `tools[]` 声明一个模型不再被允许调用的工具，且我们可以在执行层硬拒绝。
- **事实 3（多实例与崩溃恢复要求历史即检查点）**：不能依赖进程内存中的“上一轮工具清单”；所有决定请求字节的元数据必须随分支日志持久化，且在 PostgreSQL `READ COMMITTED` 并发下正确。
- **事实 4（网关普遍拒绝对话中途 `role: "system"`）**：Gemini 及众多聚合网关只接受顶部 `system` / `systemInstruction`，对话中途插入 `role: "system"` 会直接 400 或被丢弃；状态变更通知必须作为 `wire.RoleInjection`（映射为 `schema.User`）落盘，并向 UI 和 `ReadSession` 隐藏。
- **事实 5（回滚窗口要求单发版兼容上一版读取）**：CI 的 `scripts/rollback-check.sh` 会用上一版 `cmd/server` 二进制读取并继续写入本版迁移后的同一条分支，且上一版 `msg/wire` 对未知 `EntryType.Kind` 与未知 `Part` 直接报错，而对 `KindNode` v1 上新增的可选 JSON 字段静默忽略。

由这五条事实直接推出整套方案：

1. **读写两阶段彻底分离**：写路径 **Reconciler** 是唯一允许读活状态的地方，在每轮模型调用前的 `boundary` 运行，折叠当前 Epoch + Delta 结构化状态并与活状态做 diff，仅将变更写入分支日志尾部；读路径 **Pure Compiler** 是 100% 纯函数，只读已提交分支日志与内容寻址工具快照（CAS），在结构上无权访问活的 DB 配置、技能、预设、`Catalog` 或 `World`。
2. **工具集在压缩 Epoch 内严格单调非收缩（方案 A）**：任何原因的工具收缩都不从 `tools[]` 移除声明，而是追加 `RoleInjection` Delta 声明禁用并在 `Catalog.Execute` 硬拒绝；新增工具追加到 `tools[]` 尾部并落盘 CAS 引用 + Delta；只在显式 Re-bake 边界（压缩 `Segment` 之后或 `compat_version` 破坏性升级）才开启新 Epoch 清理僵尸工具与历史 Delta。
3. **能力即注册，规则统一**：彻底删除 `WorldCaps`、`domain.Assemble`、`Catalog.AssembleToolSet`、`RequireNeeds`、`Needs.Files` 与 `toolrt.Selective`；统一为单一 `Catalog.Select(sel)` 与两道清晰执行门控；桌面端通过部署选项不注册云空间工具与路由，前端按部署能力事实隐藏页面，业务代码零形态分支。

### 1.3 目标与非目标

**目标**：

- 正常多轮、跨 run、跨重启、滚动发布、未压缩父分支 `fork: true`、切模式/切预设不收缩工具集时，Prompt Cache 前缀逐字节稳定。
- 用户在运行中修改本会话已选（`sel.Skills` 白名单内）的本地技能（含桌面 `~/.agents/skills`）或云空间技能，或增删改已保存 Agent 预设，下一轮 `boundary` 即自动感知并增量同步，且无变更轮次零文件读取、零 S3/blob GET；在 `~/.agents/skills` 新建技能后无需重启即可被 `ListSkills` 发现，选入预设或会话后立即生效（不向未选择该技能的 Agent 自动注入）。
- 彻底收敛 `tools` 装配与执行模型，清理 `PlanModel.Lead` 与工具描述中的动态目录，统一 `memory` 上下文钉住到 Epoch 模型。
- 桌面端干净关闭未同步的云空间与容器页、接入 `~/.agents/skills`，并支持跨部署 `A -> Desktop -> B` 的云空间身份变更感知（做了 Reconciler 一侧；跨部署同步本身还没有入口，见 4.3 第 3 小节）。
- 通过两层 Prefix Hash 守卫把前缀稳定性机械化，同时守住 `difftest/load/budget.json` 性能预算与 `scripts/rollback-check.sh` 回滚检查。

**非目标**：

- 不依赖 Anthropic beta 的 `tool_addition` / `tool_removal` 协议特性。
- 不在新增工具时主动触发机会主义压缩（仅预留可插拔 `RebakePolicy` 钩子，首版默认不触发）。
- 不追踪已激活技能正文（`SKILL.md` body）的运行中热更 diff，只追踪目录级（新增/删除/描述变更）；重新调用 `activate_skill` 时读取最新正文即可。
- 桌面端默认开启本机记忆适配器（`~/.agents/memories`，由 `memory/data.Local` 直接读写本机 Markdown；用户开关 `memory_enabled` 默认关闭），并与三形态共用同一 Epoch 记忆上下文管线。
- 不为极少数旧会话维护长期历史兼容包袱；已有无 Epoch 历史的分支在下次运行时自动补建基线 Epoch。

---

## 2. 概念账单与设计原则对照

按 `docs/principles.md` §4.1，先亮明本次方案的概念加减账：

- **去掉的概念（9 个）**：
  1. `tools/domain.WorldCaps`（及其 `Catalog.caps`）
  2. `tools/domain.Assemble` 与 `tools/app.Catalog.AssembleToolSet`
  3. `tools/domain.RequireNeeds`
  4. `tool.Needs.Files`（`Needs.Web` 在 `feat/desktop-shell` 上已删除）
  5. `toolrt.Selective` 接口与 `Catalog.shown`（`skilltool` 与 `delegatetool` 静态化后不再存在任何按 selection 变体的工具）
  6. `run/domain/loop.ModelContext.Lead`（彻底移除前插抬升区）
  7. `agent/domain.RunConfig` 中冻死的完整技能正文/描述快照与预设目录快照（`tool.Selection.SkillPins`、`tool.Selection.Presets`）
  8. `inject.Instructor`（并入统一的 Epoch 上下文提供契约）
  9. `memory_threads.context` 作为独立的上下文钉住真源（本版停写并由 Epoch 接管，下版删列）
- **新增的概念（4 个，净减 5 个概念）**：
  1. **Context Epoch（日志条目 `context_epoch`，`wire.ContextEpochEntry` = 载荷 `wire.ContextEpoch` + 冻结文本 `Text`）**：压缩周期内的不可变前缀基线（工具列表 CAS 引用、禁用工具集、初始环境状态、固定记忆片段、有效指令）。
  2. **Context Delta（日志条目 `context_delta`，`wire.ContextDeltaEntry` = 载荷 `wire.ContextDelta` + `Text`）**：追加在消息尾部的结构化状态补丁 + 冻结的可读文本。
  3. **Tool Snapshot CAS（`wire.ToolSnapshot` / `conv_tool_snapshots`）**：按 sha256 内容寻址的不可变工具定义快照。
  4. **Cloud Space Identity（`files_spaces.space_id`）**：每部署每用户的持久化随机 UUID，用于识别跨部署云空间切换。

### 设计原则逐项核对

| 原则 / 红线 | 状态 | 说明与代价 |
|---|---|---|
| 一份代码三种形态（原则 4.4 / 红线 1） | 符合 | `cmd/desktop` 通过 `wire.Options.DisableCloudSpace` 和 `SkillsDirs` 选项配置；业务包零 `FormDesktop`/`FormSingle` 判断；前端按 `/capabilities`（`cloud_space` 与 `sandboxes.length > 0`）能力事实显隐。 |
| 一种形态一个存储引擎（原则 4.7 / 红线 2） | 符合 | `conv_tool_snapshots` 与 `files_spaces` 均走主库（SQLite / PG 对等迁移），不引入第二个存储。 |
| 多实例与 PG 并发正确（原则 4.5、4.8 / 红线 3） | 符合 | CAS 写入用 `ON CONFLICT (hash) DO NOTHING`；`space_id` 用 `ON CONFLICT (owner) DO NOTHING`；分支追加继续受 `WriterKey` 租约围栏与 `expected_seq` 保护；进程内缓存仅缓存不可变内容（sha256 / `EntryView.Token` / 不可变 `space_id`），多实例天然一致。 |
| 依赖方向等于调用方向（原则 5 / 红线 4、5、6） | 符合 | CAS 归 L2 `conversation`；工具快照编解码归 L0 `toolrt`；记忆经 L0 `inject` 接缝接入 L7 `run`；不新增顶层上下文，不新增 `registrationPoints`，`host/wire` 零适配器。 |
| crash-only（原则 4.9） | 符合 | Epoch 与 Delta 均随分支日志原子提交；压缩后崩溃接管时，下一轮 `boundary` 从日志折叠出 `Segment` 尚未开新 Epoch 并自动补开，无进程内存必须抢救状态。 |
| 回滚兼容（原则 4.15 / 红线 13） | 符合 | 仅做扩展式 SQL 迁移，不删旧列。Epoch/Delta 最初作为可选字段承载于既有 `KindNode` v1 (`RoleInjection`)，经两阶段发布升为日志自己的 kind（`context_epoch` / `context_delta`）：只读版先上线读路径，本版切换为直接写入原生条目并原样导入，同时永久保留旧 `RoleInjection` 节点的读取与导入，对只读版跑 `scripts/rollback-check.sh` 验证读写兼容（见 4.1）。 |
| 不擅自改变已有业务行为（原则 4.14 / 红线 11） | 符合（有意变更有界并列出） | 第 10 节逐条列出所有用户可见或协议可见的行为变化（均为已确认需求或必然推论）。 |
| 代价与性能预算（原则 4.16 / 红线 3） | 符合 | 详见第 12 节核算：删去准入期 `presets.List` 并引入不可变缓存后，稳态每轮 SQL/事务/RTT 均落在 `budget.json` 1% 容忍度内。 |

---

## 3. 核心架构：写路径（Reconciler）与读路径（Pure Compiler）分离

### 3.1 总体数据流

```mermaid
flowchart LR
  subgraph Live["活运行时状态（仅写路径可读）"]
    Cat["tools/app.Catalog.Select(sel)"]
    Pre["agent presets.ListAt<br/>(复用 boundary db.Read 快照)"]
    SD["skilldir (mtime,size 缓存)"]
    US["userskills (EntryView.Token 缓存)"]
    CS["files SpaceID (不可变缓存)"]
    Mem["inject.EpochContributor (memory)"]
  end

  subgraph WritePath["写路径：Reconciler（每轮 boundary，StepCall 前）"]
    Fold["折叠已提交日志<br/>active Epoch + Deltas"]
    Diff["Diff 活状态 vs 折叠状态<br/>+ 检查 Re-bake 触发器"]
    Commit["单一围栏事务提交<br/>CAS Snapshots + Epoch/Delta<br/>+ FileNotice + TodoReminder"]
  end

  subgraph Store["持久化真相（L2 conversation）"]
    Log["conv_log (分支日志)<br/>Node / Segment / Epoch / Delta"]
    CAS["conv_tool_snapshots<br/>sha256 -> ToolSnapshot"]
  end

  subgraph ReadPath["读路径：Pure Compiler（100% 纯函数）"]
    Compile["Compile(Path, Segment, CAS)<br/>-> System, Messages[], Tools[]<br/>+ Layer-1 Canonical Prefix Hash"]
  end

  subgraph Model["模型执行层（L4 model）"]
    ADK["adk.ChatModelAgent<br/>ToolsConfig = CAS 静态桩"]
    Adapter["protocol (origin / hoist / claudeBreakpoints)<br/>+ Layer-2 Wire Prefix Guard"]
  end

  Live --> Diff
  Store --> Fold
  Fold --> Diff
  Diff -->|无变化: 0 写事务| Compile
  Diff -->|有变化或 Re-bake| Commit
  Commit --> Store
  Store --> Compile
  Compile --> ADK
  ADK --> Adapter
```

### 3.2 写路径：Reconciler（轮次边界协调器）

Reconciler 位于 `run/app/loop`（核心状态折叠与 diff 规则为纯 Go 函数，放在 `run/domain/loop`），是整个执行循环中**唯一允许接触外部活状态**的组件。

**执行时机**：位于 `attempt.boundary(ctx)` 中 `s.Kind == domain.StepCall` 分支内（与 `noticeFiles` 同处一处），即**每次模型调用之前**都会执行，而不是只在 `Drive` 开始时执行一次。

**执行步骤**：

1. **折叠日志状态（纯内存，O(epoch 内条目数)）**：
   - 从 `a.entries` 与 `a.segment` 定位当前生效的 `activeEpoch` 与其后所有 `ContextDelta`，折叠得到 `FoldedState`：
     - `EpochID` / `SegmentID`（该 Epoch 绑定于哪个 `Segment`，未压缩时为空）
     - `Layout int`（该 Epoch 按哪一版请求布局开的，见 3.3“请求布局”）
     - `Tools []wire.ToolRef`（有序列表 `[{Name, Hash}]`，决定 `tools[]` 顺序）
     - `DisabledTools map[string]bool`
     - `Instructions string` 与 `InstructionsHash string`
     - `Skills []wire.SkillSummary`（当前对模型可见的技能目录）
     - `SavedAgents []wire.PresetSummary`（当前对模型可见的已保存 Agent 目录）
     - `CloudSpace wire.CloudSpaceState`（`{Available, SpaceID, LastSpaceID}`）
     - `WebMonth string`（当 `WebSearch` 活跃时记录当前年月提示，替代旧 `WebSearch` 静态描述里硬编码的启动年月）
2. **判断是否需要 Re-bake（开新 Epoch）**：
   记 `currentSegID` 为 `""`（当 `a.segment == nil`）或 `a.segment.ID`（当 `a.segment != nil`）。满足以下任一条件则进入 **OpenEpoch** 路径，否则进入 **ReconcileDelta** 路径：
   - `activeEpoch == nil`（新分支首次调用、从 `GenesisSite` 分叉、在首条用户消息处 Regenerate、或无 Epoch 的历史旧分支）；
   - **`activeEpoch.SegmentID != currentSegID`**，同时覆盖两种情况：
     1. `a.segment != nil && activeEpoch.SegmentID != a.segment.ID`（本分支刚刚完成上下文压缩，`Reason: "compaction"`）；
     2. **`a.segment == nil && activeEpoch.SegmentID != ""`**（从已压缩父分支分叉：因 `conversation/domain/fold.go:21-23,69-72` 的 `FoldPath` 在子分支丢弃祖先 `Segment`，子分支重新暴露压缩前的原始节点，而继承的父 Epoch 已清理过旧工具；此时必须立即 Re-bake 并找回历史 `tool_use` 声明，避免 Anthropic/Gemini HTTP 400，`Reason: "fork_uncompacted"`）；
   - 当前活跃工具中存在 `compat_version` 与本进程 `Catalog` 不一致的破坏性升级（`Reason: "compat_version"`）；
   - 可插拔策略 `RebakePolicy.ShouldRebake(...)` 返回 `true`（首版默认 `NoRebake` 恒返回 `false`）。
3. **读取必要的活状态（严格按需、复用快照与缓存）**：
   - `desiredTools, activeTraits := a.d.p.Tools.Select(a.spec.Owner, a.spec.Config.Selection)`（纯内存，零 I/O，不读 `World`）。
   - `currentInstructions := a.spec.Config.Instructions`（来自本 run 配置）。
   - **已保存 Agent 目录（零额外事务）**：`store.DB` 仅提供 `InTx` 与 `Read`（每次独立 `db.Read` 都产生 `BEGIN REPEATABLE READ READ ONLY` + 查询 + `ROLLBACK` = 3 语句 / 1 事务 / 3 RTT）。因此 `boundary()` 将 `a.pending(ctx)` 升级为**单一共享只读快照** `db.Read`（沿用 `inbox/app.Service.NoticeStatesAt` 与 `run/app/session_list.go` 的既有 `*At(sn store.Snapshot, ...)` 惯例）：
     1. 先在 `sn` 上执行既有 `Inputs.ClaimableAt(sn, a.spec.Branch, inboxdomain.RoundBoundary)`；
     2. 仅当 `len(pending) == 0`、对应步骤为 `StepCall`、且 `Agent` 工具在 `desiredTools` 中时，在**同一个 `store.Snapshot`** 上追加执行 1 条 `Agents.ListPresetsAt(sn, a.spec.Owner)`（`+1 语句 / 0 额外事务 / +1 RTT`）；Chat 模式、未启用 `delegation` 组、或本轮为 `StepClaim`/`StepDispatch`/`StepFinish`/`StepPark`/`StepCompact` 时 **0 额外查询**。
   - **技能目录（显式白名单语义）**：`sel.Skills` 维持显式白名单语义——仅当 `len(a.spec.Config.Selection.Skills) > 0` 时读取 `skilldir`（`(mtime, size)` 缓存）与 `userskills`（云空间开启时 `ListSpace` + `EntryView.Token` 缓存；云空间关闭时 nil，0 查询），仅针对 `sel.Skills` 中的技能追踪运行中描述编辑、删除与恢复并产生 Delta；用户在 `~/.agents/skills` 新建的全新技能会被 `ListSkills` 立即发现（无需重启），但在被选入预设或会话的 `spec.Skills` 之前不会自动注入未选择它的 Agent。
   - **云空间身份**：由部署注入的 `CloudSpaceInfo` 获取 `{Available, SpaceID}`（关闭时零查询；开启时首次按 owner 查 `files_spaces` 后进程内不可变缓存，后续 0 查询）。
   - **记忆片段**：**仅在 OpenEpoch 时**调用注册的 `inject.EpochContributor`（`memory`），Delta 路径完全不调用。
4. **计算变更并合并边界写入**：
   - **OpenEpoch**：
     - 计算可见历史起点 `start`（`a.segment == nil` 时 `start = 0`；否则为 `a.segment.UpTo` 之后的首个条目），扫描 `a.entries[start:]` 中所有非 `Superseded` 节点的 `wire.ToolCall.Name` 得到 `keptCallNames`。
     - `newTools = desiredTools`（按 `modelOrder` 排序），再把 `keptCallNames \ desiredTools` 追加到尾部并记入 `DisabledTools`：**优先扫描整条路径上所有历史 `ContextEpoch` / `ContextDelta` 找回该工具原 `ToolRef` CAS 哈希（取最近一次引用）**，这样即使该工具在本部署根本未注册（如云端同步到离线桌面或跨发版下线，或从已压缩父分支分叉重新暴露早期工具调用），也能完整还原其原始 CAS 快照；仅当历史无任何 Epoch（旧分支补建）时才回退到活 `Catalog` 取当前快照。彻底杜绝任何路径上的 Anthropic/Gemini 400。
     - 生成冻结的初始环境文本（`<available_skills>`、已保存 Agent 列表、云空间 `space:/` 指南、`DisabledTools` 提示、当前搜索年月提示——按需分段拼接；非空时在末尾附背景上下文禁述提示并以 `<system-reminder>...</system-reminder>` 包裹，同时转义内部 `<system-reminder` / `</system-reminder` 标签防逃逸；全部为空时原生条目的 `Text` 为空字符串，旧格式节点对应 `Parts` 为 `nil`）。
     - 构造一条原生条目 `wire.ContextEpochEntry{ContextEpoch: epoch, Text: rendered}` 直接提交（见 4.1）。
   - **ReconcileDelta**：
     - 对 `Tools` 执行方案 A 单调 diff（`AddTools` 仅追加尾部、`DisableTools` / `EnableTools` 仅改禁用集合，绝不删除 `Tools` 元素）。
     - 对 `Instructions`、`Skills`、`SavedAgents`、`CloudSpace` 做结构化 diff。
     - 若全部无变化：**不生成任何节点，0 写事务**。
     - 若有变化：生成结构化 `wire.ContextDelta` 和冻结的增减说明文本 `Text`（非空时同样追加背景上下文禁述提示并经 `WrapSystemReminder` 包裹与转义；无用户可见变更段时——例如仅 `SetInstructions` 变化——原生条目的 `Text` 为空字符串，旧格式节点对应 `Parts` 为 `nil`），构造一条原生条目 `wire.ContextDeltaEntry{ContextDelta: delta, Text: rendered}` 直接提交。
   - **事务合并与顺序（守住 `budget.json`、`StepClaim` 顺序与重试幂等性）**：
     - 边界循环先处理 `StepClaim`（若有待领取的收件箱排队输入，先完成 `ClaimInputs` 提交，确保用户排队消息进入 `a.entries`），随后进入 `StepCall`。
     - `TodoReminder` 不再挂在 `StepClaim` 的 `a.lead` 上（彻底删除 `attempt.lead`、`attempt.injected` 与 `StepInput.Injected`），改为在 `StepCall` 前（仅 `a.view.Committed == 0` 且 `update_plan` 处于当前活跃工具集时）与 `Reconciler`、`FileNotice` 一起求值；`FileNotice` 同样经 `WrapSystemReminder` 包裹 `<system-reminder>...</system-reminder>` 并转义路径/文本内嵌标签。**重试幂等性双保险**：单次 attempt 内若因 `ErrInputsChanged` 重跑边界，由 attempt 级 `todoChecked` 标志保证不重复计算；若提交后发生崩溃并由新 attempt 接管（此时 `a.view.Committed` 仍为 0），`TodoReminder` 折叠已提交历史中的 `TodoReminder` 节点并调用 `TodoFold.Reminder()` 将轮次计数归零，绝不重复追加提醒。
     - 将本边界待写入的 `[Epoch/Delta 节点, FileNotice 节点, TodoReminder 节点]` 以及需要落盘的新 `ToolSnapshot`s 合并进**同一笔围栏边界事务**（`Writes.CommitBoundary`，复用于 `ClaimInputs` 同一路径：检查 `inbox` 未变化——若期间有新输入到达返回 `ErrInputsChanged` 重跑边界——同事务写 CAS `ON CONFLICT DO NOTHING` 并一次性 `AppendMessages`）。
     - **单一 Epoch / Delta 写入入口**：`Writes.OpenStream` 仅负责打开流与恢复中断输出，绝不捎带开 Epoch 或提前触发 `EpochContributor`；包括首轮、遗留分支接管、排队建树与中断恢复在内的所有 Epoch / Delta 创建一律经由围栏内的 `boundary() -> prepareCall()` 路径（单次 `FoldContext` + `NeedsEpoch`，仅 `open == true` 时采集 `MemoryFragments` 与 `FallbackSnapshots`，再调用 `OpenEpoch` 或 `PlanDelta`）。无变化轮次 **0 写事务**。

### 3.3 读路径：Pure Compiler（纯函数上下文编译器）

Pure Compiler 拆成两层，严格遵守 `archtest` 的 `domain` 纯 Go 规则：

1. **`run/domain/loop.CompileContext(in CompileInput) CompiledPlan`**（纯 Go，零 eino，零 I/O）：
   - **输入仅包含**：
     - `Nodes []CompileNode`（已提交路径的不可变切片，支持传入 `Nodes[:cut]` 供压缩摘要复用）；
     - `Segment *convdomain.SegmentView`（当前生效的 `Segment`，可为 nil）；
     - `Snapshots map[string]wire.ToolSnapshot`（由 `conversation` 随历史读出的 CAS 快照表）。
   - **结构性禁止**：函数签名与所在结构体不持有任何 `Catalog`、`World`、`DB`、`Presets`、`Skills` 或 `Clock` 引用。
   - **输出 `CompiledPlan`**：
     - `EpochID kernel.NodeID`
     - `Instructions string` 与 `InstructionsHash string`
     - `Snapshot *Snapshot`（上下文快照：当前 Epoch 冻结的环境文本与 `MemoryFragments` 合成的一条 user 消息，见下方“请求布局”）
     - `Tools []wire.ToolSnapshot` 与 `ToolsHash [32]byte`（按 `activeEpoch.Tools + deltas.AddTools` 精确顺序还原的完整不可变快照及其顺序哈希）
     - `Segment *convdomain.SegmentView`
     - `Body []Shown`（原 `PlanModel` 的规范化体，彻底删除 `Lead`；**不含任何 Epoch 条目**（原生与旧格式都不含，它们只经快照显示），**也不含当前 Epoch 之前的 Delta**；当前 Epoch 之后的 Delta 与事件类注入（`FileNotice`、`TodoReminder`、预召回、旧后端迁来的无载荷隐藏消息）原地保留；跳过空 `Parts` 的 `ContextDelta`——例如仅改变 `SetInstructions` 的 Delta——绝不向 Anthropic/Gemini 发出空内容 `schema.User` 消息）
     - `PrefixHashes [][32]byte`（Layer-1 规范滚动前缀哈希）
2. **`run/app/loop` 物化层与“每轮恰好一次 Reconcile”执行流**：
   - 将 `CompiledPlan.Tools` 经 `toolrt.ToolInfoOf(snap)` 反序列化为 `[]*schema.ToolInfo`，包装为纯静态 `compiledToolStub`（实现 `einotool.BaseTool` 仅返回冻结的 `*schema.ToolInfo`，永远不接触活 `Catalog`）交给 `adk.ChatModelAgentConfig.ToolsConfig.Tools`。
   - 将 `Instructions`、`Snapshot`、`Segment`（`Handoff(Summary)`）和 `Body` 拼成 `[]*schema.Message`：
     `[System(Instructions)?, User(Snapshot)?, User(Handoff)?, Body...]`。压缩摘要请求复用同一布局，末尾追加 `CompactionPrompt`。
   - **请求布局（负责人 12-04 定，见 `docs/decisions.md`“上下文快照是正文开头的一条 user 消息”）**：
     - system 只放 Agent 提示词；提示词为空时请求没有 system。
     - **当前 Epoch** 是完整时间线折叠出的那个（`FoldedState.EpochIndex`，`Cut` 时也按整条路径取），并且没有绑定在本请求未生效的压缩段上（`epochShown`）；不满足时没有快照，记忆也不发。
     - **快照合成只有一个函数**（`run/domain/loop/context_snapshot.go`）：冻结文本取原生条目的 `Text`，或只含文本 part 的旧格式节点把各 part 直接拼接；文本是渲染器写的外壳 `<system-reminder>
…

{背景上下文禁述提示}
</system-reminder>` 时剥出正文，接上记忆片段，补一次禁述提示，再经 `WrapSystemReminder` 包一次（转义记忆里的标签）；外壳不符时冻结文本原样保留，记忆作为同一条消息的第二个 `<system-reminder>` part；只有记忆时同样带一次禁述提示。
     - **Chat run 不显示记忆**（负责人 12-04 定）：`CompileInput.Mode` 是本 run 的模式，Chat 时快照不带记忆片段，主请求和压缩摘要请求一样；这条规则只在渲染这一处，对哪种 epoch（原生、旧格式节点、部署已关记忆时留下的）都成立。同一个 epoch 在 Agent run 里显示记忆、在 Chat run 里不显示，所以互切不 rebake；Chat run 在已有 epoch 上沿用当前 epoch 的记忆作用域（`ResolveMemoryScope`），不让 `ScopeRebakePolicy` 把互切或在 Chat 下开关记忆误判为换了作用域。记忆启用状态（`EnvState.MemoryEnabled`，经消费端登记点 `run/app/loop.EpochContributor.EpochEnabled` 在每次 `StepCall` 边界的共享只读快照内实时检查，并在开新 Epoch 时将本轮已确认的结果传给贡献器避免重复查库）与分区集合、指南档位（`EnvState.MemoryReadOnly`：Agent run 没有 Write、Edit 时为只读，否则可写）统一归一化为 `MemoryScope`：未启用记忆时后两项恒归零且被 `ScopeRebakePolicy` 忽略（切只读/可写预设或带分区的预设绝不误触发 rebake）；记忆启用状态在 Agent 轮发生开/关切换，或记忆启用期间分区/读写档位变化、桌面 `HostScope` 变更、或 `memory_epoch_anchors` 判定折叠 Epoch 已过 `Reset`（`StaleFoldedEpoch`）时，才触发 `memory_scope_changed` 开新 epoch。`CommitBoundary` 在 `CutTx` 内先调用 `AnchorEpochTx` 原子锚定或原地剥离旧摘要；所有 `CompileContext` 路径（新开 Epoch、Delta/Notice/Snapshot、稳态轮次及压缩摘要）都在编译前以独立新 `DB.Read` 复核 `EpochEnabled`，若中途发生 `Reset` 或 `HostScope`/云空间切换则置 `HideMemory = true`。旧 epoch 没有 `MemoryEnabled` 字段时按 `len(MemoryFragments) > 0` 兼容折回。
     - **模型级补充指令（`ModelInstructions`）**：随开局冻结进 `ContextEpoch.ModelInstructions` 并纳入 Layer-1 `CanonicalPrefixHash` 守卫（物化层只读 `CompiledPlan.ModelInstructions`，不再直读活配置）；同一 Epoch 内中途变更或清空模型补充指令时，不改写请求头，而是在队尾追加一条 `ContextDelta.SetModelInstructions`（`<system-reminder>` 内带 `<model_instructions>` 更新或失效声明），保持头部缓存前缀和 `HeaderCutIndex` 纹丝不动；后续压缩或重烤开新 Epoch 时再将当前生效值烤入新头部。
     - 含图片的旧格式 Epoch 节点按存储原样作为快照，和 `Body` 在**同一次**图片投影里处理（`CompiledPlan.ProjectionBody`：共享张数与字节预算、逻辑去重，`warmImageSizes` 一并取尺寸），记忆在投影之后追加为最后一个 part。
     - 快照放在 Handoff 之前：压缩时两者一起变；段内非压缩 rebake 只换快照，Handoff 随之失去缓存但很短。
     - 有压缩段时，任何原因开的 Epoch 都重新规划这一段找回的技能（`openEpoch` 与 `boundary.go` 不再只看 `compaction`），每个 Epoch 自给自足；`ElideDuplicateSkill` 只看当前 Epoch（与 `FoldContext` 同一规则：最后一个未被 superseded 的 Epoch）。
     - 自给自足也包括说明文字：之前的 Epoch 和 Delta 不再显示，新 Epoch 的说明必须对它所配的正文单独成立。所以 `openEpoch` 扫描可见范围（`entries[start:]`，与找回 `tool_use` 声明同一范围）里的 Epoch/Delta：其中记录过与当前不同的云空间 ID 时，新 Epoch 照样写“此前的 `space:/` 引用属于另一个云空间”；其中有 `compat_version` Epoch 时，新 Epoch 照样写“工具 schema 已更新”。压缩把这些轮次收进摘要后，可见范围里不再有它们，提示随之消失。
     - 段内非压缩 rebake 读找回技能失败（`LoadSkills` 报错，即使只读到一部分）时，这一轮不开新 Epoch，也不写 Delta：当前 Epoch 已带着这一段找回的技能正文，换掉它会丢正文；Delta 会记下触发 rebake 的活状态（如新的云空间），策略下一轮就不再触发。本轮沿用当前 Epoch，下一个边界重新判断。`compat_version` 不等（声明的 schema 已和工具对不上），压缩和 `fork_uncompacted` 开的是新段的 Epoch，照旧按读到的部分找回。
     - `ContextEpoch.Layout` 只标识请求结构布局版本（`layout == 0` 为无头快照旧格式，`layout >= 1` 为请求头唯一快照；本版新开 Epoch 记 `ContextLayout = 2`）。`needsEpoch` 仅对 `Layout < 1` 触发 `layout_upgrade`；**新版本发布与新增系统静态规则绝不再通过递增 `ContextLayout` 重开存量会话的 Epoch**，而是统一经 `ContextEpoch.Notes` / `ContextDelta.AddNotes` 在存量会话尾部追加一次 Delta。`ScopeRebakePolicy` 新增比较字段时，旧 Epoch 缺失该字段必须视为沿用当前值，不因发版触发 rebake。
   - **消除首轮重复 `boundary()` 并正确处理 `errToolsChanged`**：现有实现中 `drive.go:55` 先调 `a.boundary(ctx)`，进入 `runAgent` 后 `loop.go:27`（`BeforeModelRewriteState`）在 Round 1 前又立即调第二次 `a.boundary(ctx)`；且 `drive.go:75` 未处理 `errToolsChanged`。改造为严格**每轮调用一次 `boundary()`**：
     1. `a.boundary(ctx)` 返回 `(domain.Step, *domain.CompiledPlan, error)`；仅在 `StepCall` 时执行 Reconciler、`CommitBoundary` 与 Pure Compiler `CompileContext` 并产出 `plan`（同时将本次 Reconciler 从 `Catalog.Select(sel)` 得到的当前活跃工具属性写入 `a.activeTraits`）。
     2. `drive.go` 外层 `for` 循环调用 `s, plan, err := a.boundary(ctx)`；对 `StepPark` / `StepFinish` / `StepCompact` 按现有逻辑处理；对 `StepCall`，进入内层循环调用 `a.runAgent(ctx, plan)`：
        - `runAgent(ctx, plan)` 以 `plan.Tools` 构建 `adk.ChatModelAgent`，构造 `&loop{a: a, initial: plan, toolsHash: plan.ToolsHash}` 并启动 `adk.Runner`。
        - `loop.BeforeModelRewriteState`：
          - **第 1 次迭代（`l.initial != nil`）**：直接消费 `p := l.initial; l.initial = nil`，调用 `a.openRound()`、执行 Layer-1 前缀断言、设置 `st.Messages = a.materialize(p)` —— **零重复 `boundary()`、零重复 `db.Read`、零重复 Reconcile**；
          - **第 `>= 2` 次迭代（`l.initial == nil`，工具执行完成后）**：调用 `s, nextPlan, err := a.boundary(ctx)`；若为 `StepPark` 返回 `ErrPark`，`StepFinish` 返回 `errFinished`，`StepCompact` 返回内部哨兵 `errCompactNeeded`；若为 `StepCall` 且 `nextPlan.ToolsHash != l.toolsHash`（运行中新增工具或刚开新 Epoch），将 `nextPlan` 暂存于 `a.nextPlan` 并返回 `errToolsChanged`；否则直接复用当前 `adk` runner，调用 `a.openRound()` 并替换 `st.Messages = a.materialize(nextPlan)`。
        - `drive.go` 接住 `a.runAgent(ctx, plan)` 的返回错误：
          - 若 `errors.Is(err, errToolsChanged)`：取出 `plan = a.nextPlan; a.nextPlan = nil`，**直接重新进入 `a.runAgent(ctx, plan)`**（以新工具集重建 `adk.ChatModelAgent`，绝不再多调一次 `boundary()`，0 额外模型调用）；
          - 若 `err == nil || errors.Is(err, ErrPark) || errors.Is(err, errFinished) || errors.Is(err, errCompactNeeded) || a.overflowed(err)`：跳回外层 `for` 循环重新进入 `a.boundary(ctx)` 完成停泊、结束、压缩或领取新输入；
          - 其余错误照旧走 `a.end(ctx, err)`。

### 3.4 关键时序图（轮次边界与压缩 Re-bake）

```mermaid
sequenceDiagram
  participant D as loop.Driver
  participant B as boundary / Reconciler
  participant C as conversation (L2)
  participant P as Pure Compiler
  participant M as Model (protocol)

  Note over D,M: 正常轮次（Turn 2，环境未变）
  D->>B: StepCall 前进入 boundary
  B->>B: 折叠内存日志 -> FoldedState
  B->>B: 读活状态 (skilldir mtime命中 / presets 复用 boundary 快照 / space_id 缓存命中)
  B-->>D: diff 为空 -> 0 写事务
  D->>P: CompileContext(nodes, segment, CAS)
  P->>P: 校验 Layer-1 PrefixHash == prev[prevLen-1]
  P-->>M: 发送字节一致的 tools[] + system + messages[]

  Note over D,M: 上下文超长 -> 压缩 -> 自动 Re-bake
  M-->>D: FailContextOverflow
  D->>P: summarize(cut): CompileContext(nodes[:cut], oldSeg, CAS)
  P-->>M: 使用旧 Epoch 的 tools[]/system/messages[:cut] + CompactionPrompt (100% 缓存命中)
  M-->>D: <summary>...</summary>
  D->>C: CommitSegment(UpTo: cut-1, Summary)
  D->>B: 下一轮 boundary 检测到 segment.ID != activeEpoch.SegmentID
  B->>B: 扫描 nodes[keep:] 保留残留 tool_use + 取当前 Catalog.Select + 活 EnvState + 活 Memory
  B->>C: 单一围栏事务写入 CAS Snapshots + 新 ContextEpoch 节点
  D->>P: CompileContext(nodes, newSeg, CAS) -> 清爽新 Epoch
  P-->>M: 发送新 Epoch 请求
```

---

## 4. 数据模型、存储与并发安全

### 4.1 持久化格式（`msg/wire` L0，纯 Go，零第三方依赖）

在 `internal/msg/wire` 新增纯值类型（文件 `context.go`）。Epoch/Delta 是日志自己的两种条目（与 `Segment`、`Failure` 同为控制条目），旧历史里同样的载荷挂在 `wire.Node` 的两个可选字段上（`KindNode` 写版本 `write: 1`），永久可读：

```go
// wire/context.go — 日志条目：载荷不变，另加冻结文本
type ContextEpochEntry struct {
    ContextEpoch
    Text string `json:"text,omitempty"`
}
type ContextDeltaEntry struct {
    ContextDelta
    Text string `json:"text,omitempty"`
}
// EntryType: {"context_epoch", 1} / {"context_delta", 1}

// 读方一律经提取器，不直接碰 Node 上的旧字段；提取器只识别载荷，不看 Superseded
func ContextEpochOf(e Entry) (ContextEpoch, bool)
func ContextDeltaOf(e Entry) (ContextDelta, bool)
func EntryInstructionsHash(e Entry) (string, bool)
```

载荷结构与旧格式逐字段相同，所以旧节点的解码、再编码与导入回执哈希都不变；旧载荷里夹带的 `"text"` 照旧被忽略。

```go
// wire/entry.go — Node 新增字段（omitempty，兼容上一版 json.Unmarshal）
type Node struct {
    // ... 既有字段不变 ...
    ContextEpoch *ContextEpoch `json:"context_epoch,omitempty"`
    ContextDelta *ContextDelta `json:"context_delta,omitempty"`
}

// wire/context.go — 纯语言类型，零第三方依赖
type ToolRef struct {
    Name string `json:"name"`
    Hash string `json:"hash"` // hex sha256 of canonical ToolSnapshot
}

type ToolSnapshot struct {
    Hash          string          `json:"hash"`
    Name          string          `json:"name"`
    Desc          string          `json:"desc"`
    ParamsJSON    json.RawMessage `json:"params_json"` // canonical sorted-key JSON Schema
    CompatVersion int             `json:"compat_version"`
}

type SkillSummary struct {
    Name        string `json:"name"`
    Description string `json:"description"`
}

type PresetSummary struct {
    ID          string `json:"id"`
    Name        string `json:"name"`
    Description string `json:"description"`
}

type CloudSpaceState struct {
    Available   bool   `json:"available"`
    SpaceID     string `json:"space_id,omitempty"`
    LastSpaceID string `json:"last_space_id,omitempty"` // 记住跨离线桌面前的最后一个非空 space_id
}

type EnvState struct {
    Skills      []SkillSummary  `json:"skills,omitempty"`
    SavedAgents []PresetSummary `json:"saved_agents,omitempty"`
    CloudSpace  CloudSpaceState `json:"cloud_space"`
    WebMonth    string          `json:"web_month,omitempty"`
    // MemoryEnabled 记录本 epoch 开启时记忆是否启用（旧 epoch 缺失时按 MemoryFragments 非空判定）；
    // 仅在启用时记录常驻记忆分区（排序去重）与指南档位（MemoryReadOnly 为真时只读），关闭时三者皆为零值。
    MemoryEnabled  bool     `json:"memory_enabled,omitempty"`
    MemorySections []string `json:"memory_sections,omitempty"`
    MemoryReadOnly bool     `json:"memory_read_only,omitempty"`
}

type RecoveredSkill struct {
    Name        string `json:"name"`
    ContentHash string `json:"content_hash,omitempty"` // sha256 hex of rendered <skill_content>（未截断时记录）
    Truncated   bool   `json:"truncated,omitempty"`
}

type ContextEpoch struct {
    SegmentID         string           `json:"segment_id,omitempty"` // 绑定于哪个 Segment；未压缩为空
    Tools             []ToolRef        `json:"tools,omitempty"`
    DisabledTools     []string         `json:"disabled_tools,omitempty"`
    Instructions      string           `json:"instructions,omitempty"`
    InstructionsHash  string           `json:"instructions_hash"` // sha256 hex of Instructions（空串亦非空）
    ModelInstructions string           `json:"model_instructions,omitempty"`
    MemoryFragments   []string         `json:"memory_fragments,omitempty"`
    Env               EnvState         `json:"env"`
    Reason            string           `json:"reason,omitempty"` // initial | compaction | fork_uncompacted | compat_version | layout_upgrade | legacy_baseline，或 RebakePolicy 给的原因
    RecoveredSkills   []RecoveredSkill `json:"recovered_skills,omitempty"`
    Layout            int              `json:"layout,omitempty"` // 按哪一版请求布局开的；旧 Epoch 为 0
}

type ContextDelta struct {
    AddTools             []ToolRef        `json:"add_tools,omitempty"`
    DisableTools         []string         `json:"disable_tools,omitempty"`
    EnableTools          []string         `json:"enable_tools,omitempty"`
    SetInstructions      *string          `json:"set_instructions,omitempty"`
    InstructionsHash     string           `json:"instructions_hash,omitempty"`
    SetModelInstructions *string          `json:"set_model_instructions,omitempty"`
    SkillsAdded          []SkillSummary   `json:"skills_added,omitempty"`
    SkillsUpdated        []SkillSummary   `json:"skills_updated,omitempty"`
    SkillsRemoved        []string         `json:"skills_removed,omitempty"`
    AgentsAdded          []PresetSummary  `json:"agents_added,omitempty"`
    AgentsUpdated        []PresetSummary  `json:"agents_updated,omitempty"`
    AgentsRemoved        []string         `json:"agents_removed,omitempty"`
    CloudSpace           *CloudSpaceState `json:"cloud_space,omitempty"`
    WebMonth             string           `json:"web_month,omitempty"`
}
```

**不变量与关键约束**：

1. **闭合的控制条目**：原生条目不占消息编号 No、不进节点索引 `conv_nodes`、不移动叶节点、不发 `MessageCommitted`，写入后推进 `LastClosed`；模型可见的渲染文本冻结在 `Text` 中（旧格式冻结在 `RoleInjection` 节点的 `Parts`，`Origin.Run` 为写入它的 run，`Notices` 为空），后续代码升级模板文案绝不重写历史条目。编译时 Delta 原生条目物化为 `schema.UserMessage(Text)`，Epoch 只经请求开头的快照显示（3.3 “请求布局”）；两者都与只含这一段文本的旧节点逐字节等价；`Text` 为空时跳过。
   - **原生写入与旧格式共存**：模型循环由 Reconciler 直接产出原生 `wire.ContextEpochEntry` / `wire.ContextDeltaEntry`，经 `Writes.CommitBoundary` 与 `Stores.AppendEntries` 统一做 `wire.SanitizedEntry` 清洗并落盘，提交返回的 `Claimed.Entries` 把清洗后的条目回填内存，保证内存与落盘持有同一个值；导入的 `RekeyImport` 原样接收原生条目。只读版上线后本版开启原生写入，回滚到只读版仍可完整读取并续跑；历史里既有的旧格式 `RoleInjection` 上下文节点永久可读、可原样导入。
2. **永远不在 `tool_use` 与 `tool_result` 之间**：`boundary()` 仅在所有 `OpenCalls` 结清后才进入 `StepCall`；存储侧 `conversation/domain/append.go` 的 `check` / `checkPairing` 机械保证 `len(v.OpenCalls) > 0` 时写入原生上下文条目或任何非 `RoleTool` 节点（`Superseded` 节点除外）均返回 `ErrToolCallOpen`。
3. **对 UI 与 `ReadSession` 完全隐藏**：原生条目不是节点，`/messages`、`/trees/{id}/messages`、`/v1/sessions/{id}` 本来就不返回；旧格式节点由 `conversation/domain/rows.go` 的 `visible(RoleInjection) == false` 与 `run/app/session_read.go 的 sessionHistory` 自动隐藏所有 `RoleInjection` 节点，无需修改任何前端消息列表过滤逻辑。
4. **分支继承语义**：因为 `ContextEpoch` 和 `ContextDelta` 是分支日志中的条目，分叉按物理坐标继承它们。委派分叉（`fork: true`）一律以父分支 `LastClosed` 为日志分叉点，所以 `LastClosed` 是上下文条目时子分支路径也包含它；`BranchForked` 事实命名其前最后一个消息节点（ref + No），activity 只看消息坐标。压缩段的 `UpTo` 可以落在上下文条目上，`cut-1` 是 Delta 时恰好把它覆盖：
   - **未压缩父分支上的子 Agent `fork: true` 与用户中间分叉**：父分支 `activeEpoch.SegmentID == ""`，子分支 `FoldPath` 后同样 `a.segment == nil`；因 `activeEpoch.SegmentID == currentSegID == ""` 且子 Agent 沿用父配置，首轮 diff 为空，与父分支共享 **100% Prompt Cache 前缀**。
   - **已压缩父分支上的分叉（用户分叉或 `fork: true`）**：`conversation/domain/fold.go:21-23,69-72` 会在子分支丢弃祖先 `Segment`，使子分支 `a.segment == nil` 而可见路径重新包含压缩前的原始节点（含早期 `tool_use`）。此时子分支首轮检测到 `activeEpoch.SegmentID != ""`（不等于 `currentSegID == ""`），自动触发 `OpenEpoch`（`Reason: "fork_uncompacted"`）并从整条路径上的早期 Epoch/Delta 找回所有可见 `tool_use` 的原始 CAS 快照，确保**绝不触发 Anthropic/Gemini 400**（代价是已压缩父分支的子分支首轮重建一次前缀）。子分支上，父分支压缩时开的那个 Epoch 绑定的是被丢弃的段：它的“压缩前已加载的技能”说明、找回的技能正文和目录都不再渲染，重复激活技能的省略也不再拿它比对；请求只显示当前 Epoch，所以子分支首轮起显示的是自己新开的 `fork_uncompacted` Epoch，压缩之前的早期 Epoch 也不再显示。
   - **编辑首条消息（`GenesisSite`，Seq=1）或在首条用户消息处 Regenerate（Seq=2，而 `E1` 在 Seq=3）**：分叉点之前无 Epoch，子分支首轮自动开干净的新 Epoch，自动吃进用户新选的预设/指令/工具。

### 4.2 回滚兼容（`scripts/rollback-check.sh` 与两阶段发布前置条件）

原生 `context_epoch` / `context_delta` 条目按两阶段发布（遵循 `principles.md` §4.15 与 `msg/wire/entry.go` 的编解码回滚规则）：

1. **只读版先行（`36a19a21`）**：已上线完整的原生读路径（`wire.Upcast` 解码 `context_epoch` v1 / `context_delta` v1、`FoldPath` / `BranchHistory` / `ReadHistory` / `CompileContext` / 压缩 `UpTo(NodeRef)` / 委派 `LastClosed` 物理分叉与消息坐标事实、导入先查回执再校验），同时写入端仍通过旧格式节点落盘，保证对更早版本可无损回滚。
2. **开启原生写入前的人工发布前置条件**：因为 CI 的 `scripts/rollback-check.sh "$BASE"` 只验证相对 `BASE` 的回滚，无法证明线上或桌面实际回滚目标版本，合并或发布开启原生写入的版本前必须确认：
   - 线上全部在运行的服务端实例以及实际回滚目标镜像均已 ≥ 只读版（`36a19a21`）；
   - 桌面端已单独发布包含只读版的 tag。
3. **本版回滚到只读版（`scripts/rollback-check.sh 36a19a21`）**：
   - `HEAD` 零 SQL 迁移，写入原生 `context_epoch` v1 / `context_delta` v1 条目（不写 `conv_nodes`、不占 `No`、不动 `Leaf`，推进 `LastClosed`）；
   - 回滚到只读版后，只读版能完整解码、折叠并编译这些原生条目，原样续跑含原生 Epoch + Delta 的分支、正确处理 `Segment.UpTo` 落在原生条目上的压缩段、正确读取并续跑在原生 `LastClosed` 处分出的 `fork: true` 委派子分支，且 `/api/branches/{id}/history`、`/api/branches/{id}/messages` 与 `/api/v1/sessions/{id}` 的消息编号、父子关系与 `instructions_hash` 保持一致；
   - 已在本版提交成功的含原生条目导入，回滚后同 key 同内容重试因回执先于格式校验命中，仍返回原 `Duplicate + Nos`（同 key 不同内容报 `ErrImportKeyConflict`）；
   - `internal/e2e/rollback_test.go` 的 `TestRollbackCompat` 端到端覆盖上述全部路径（`native_epoch_and_delta_compat`、`native_compaction_upto_compat`、`native_delegate_fork_compat`）。
   - 注意：本版导出的含原生条目载荷若作为**首次导入**送入只读版或更早版本，会被拒为 `ErrImportMalformed`；需要回滚到早于只读版（`36a19a21` 之前）的版本不被支持，因为更早版本的 `wire.Upcast` 不认识新 kind。

### 4.3 新增存储表与 SQLite / PostgreSQL 对等迁移

只新增两张小表，均归属于现有 L2 上下文，不建新上下文：

#### 1) `conversation/data/migrations/{pg,sqlite}/0007_tool_snapshots.sql`

```sql
-- PG (pg/0007_tool_snapshots.sql)
CREATE TABLE conv_tool_snapshots (
    hash           text PRIMARY KEY,
    name           text NOT NULL,
    description    text NOT NULL,
    params_json    text NOT NULL,
    compat_version integer NOT NULL,
    created_at     timestamptz NOT NULL
);

-- SQLite (sqlite/0007_tool_snapshots.sql)
CREATE TABLE conv_tool_snapshots (
    hash           text PRIMARY KEY,
    name           text NOT NULL,
    description    text NOT NULL,
    params_json    text NOT NULL,
    compat_version integer NOT NULL,
    created_at     INTEGER NOT NULL
);
```

**并发与缓存设计（PG `READ COMMITTED` 安全）**：

- **写入**：`INSERT INTO conv_tool_snapshots (hash, name, description, params_json, compat_version, created_at) VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT (hash) DO NOTHING`。同一事务里与 `AppendMessages` 一起提交；因内容不可变且以 sha256 为主键，任意多实例并发写同一 hash 均幂等无锁争用。
- **读取**：`SELECT hash, name, description, params_json, compat_version FROM conv_tool_snapshots WHERE hash IN (...)`，在 `conversation/app.Service.ReadMessages` 的**同一个只读快照（`s.view.View`）**内一次性收集并批量读取整条路径上**所有 `ContextEpoch` 与 `ContextDelta` 节点**引用的全部 hash（不仅限于最新 Epoch，以支撑压缩分叉 `fork_uncompacted` 与压缩 Re-bake 找回早期 CAS 快照），不增加额外事务，且由下方进程内缓存覆盖后稳态 0 SQL。
- **进程内不可变缓存（归属每个 `conversationdata.Store` 实例，非全局）**：
  - 因 `hash = sha256(canonical(name, description, params_json, compat_version))` 永久不可变，每个 `Store` 实例持有带上限的只读/写穿缓存（如容量 1024，受 `sync.RWMutex` 保护）：
  - **写穿**：`PutSnapshots` 仅对缓存中未命中的 hash 执行 `INSERT ... ON CONFLICT DO NOTHING`，并在 `tx.OnCommit` 回调里（严守红线 10：`InTx` 闭包不直接改外层状态！）将已提交的 hash 放入缓存。
  - **读穿**：`GetSnapshots` 先查缓存，仅对未命中的 hash 发 1 条 `SELECT ... WHERE hash IN (...)`，读回后写入缓存。
  - **多实例安全性**：不可变内容不存在脏读或失效问题；跨进程滚动发布遇到新 hash 时自动走一次 `SELECT` 并缓存。
- **不参与分支清理误删**：`conv_tool_snapshots` 按内容去重、总行数仅随工具数量 × 发版次数线性增长（通常几十到几百行、总计几百 KB），删除/清理分支时不删 `conv_tool_snapshots`，避免跨分支引用悬空与并发引用计数复杂度。

#### 2) `files/data/migrations/{pg,sqlite}/0004_space_identity.sql`

```sql
-- PG (pg/0004_space_identity.sql)
CREATE TABLE files_spaces (
    owner      text PRIMARY KEY,
    space_id   text NOT NULL,
    created_at timestamptz NOT NULL
);

-- SQLite (sqlite/0004_space_identity.sql)
CREATE TABLE files_spaces (
    owner      text PRIMARY KEY,
    space_id   text NOT NULL,
    created_at INTEGER NOT NULL
);
```

**并发与缓存设计（PG `READ COMMITTED` 安全）**：

- `filesapp.Space.SpaceID(ctx, owner)`：
  1. 先查 `Space` 实例内的不可变缓存 `map[kernel.OwnerID]string`（命中即返回，0 SQL）；
  2. 未命中时，在单个事务内执行 `INSERT INTO files_spaces (owner, space_id, created_at) VALUES (?, ?, ?) ON CONFLICT (owner) DO NOTHING`，紧接着 `SELECT space_id FROM files_spaces WHERE owner = ?`；
  3. PG 下两个进程同时首次访问同一 owner，只有一个 `INSERT` 成功，另一个 `DO NOTHING`，双方 `SELECT` 都读到**完全相同的胜出 UUID**；
  4. 提交后经 `tx.OnCommit` 写入实例缓存，此后该进程对该 owner 永久 0 SQL。

#### 3) `conversation` 导出 / 导入（`session_import` 与跨部署同步）

- 外部 JSON 导入（`host/compat/imports`）：仍只导入 `user`/`assistant`/`tool` 节点，无 Epoch；首次续聊时 Reconciler 自动创建基线 Epoch。
- 原生分支导出/导入（跨部署同步 `A -> Desktop -> B`）：现在只有 `conversation/{domain,app}` 里的接收端，没有任何入口走得到它。
  - 载荷：`ImportContent` 带可选的 `ToolSnapshots []wire.ToolSnapshot`，装分支 Epoch/Delta 引用的全部 `ToolSnapshot`，导入的规范哈希把它们算在内；
  - `conversation/domain.ImportContent.RekeyImport` 原样放行原生 `ContextEpochEntry` / `ContextDeltaEntry` 以及携带 `ContextEpoch` / `ContextDelta` 的旧格式 `RoleInjection` 节点（保持拒绝无结构化标记的非法外部注入）；导入先在写事务里查回执、命中即返回，没命中才校验内容，保证回滚后重试已成功导入仍拿到原回执；`conversation/app` 的导入在同一事务中先 `PutSnapshots`（`ON CONFLICT DO NOTHING`），再核对条目引用的快照都在，然后追加条目；
  - 还没有的：把分支日志连同它引用的快照打成这份载荷的导出方，以及接收它的路由。现有的两个导入入口（`conversation/httpapi` 的 `POST /conversation-imports`、兼容层 `host/compat/imports`）都不填 `ToolSnapshots`，并且丢掉 `user`/`assistant`/`tool` 以外的消息，所以 Epoch/Delta 节点和快照目前只有测试送得进导入。

---

## 5. 工具集单调性（方案 A）、Epoch 重烤与 `tools` 彻底收敛

### 5.1 工具集单调性规则（方案 A）

在一个活跃压缩 Epoch 内部，定义 `folded.Tools`（有序切片 `[]ToolRef`）与 `folded.DisabledTools`（集合）：

| 场景 | 触发原因举例 | `tools[]` 声明变化 | `messages[]` 尾部追加 | 执行层 (`Catalog.Execute`) | 缓存影响 |
|---|---|---|---|---|---|
| 稳态无变化 | 常规多轮、跨重启、非破坏性发版 | **0 变化**（锁定旧 CAS hash） | 无 | 正常执行 | **100% 命中** |
| 工具收缩 | 云端→离线桌面、Agent→Chat、切到更少工具的预设、删掉全部技能 | **绝不删减**，原位保留原 CAS 声明 | 追加 `RoleInjection` Delta (`DisableTools`) 说明这些工具当前不可用、请勿调用 | **硬拒绝**（`ErrToolNotInSet` / 工具不可用明确错误） | **100% 命中**（前缀零破坏） |
| 禁用工具重新启用 | Chat→Agent、离线桌面→云端、切回原预设 | **0 变化**（工具已在原索引位） | 追加 `RoleInjection` Delta (`EnableTools`) 说明恢复可用 | 恢复正常执行 | **100% 命中** |
| 首次新增工具 | Chat 开局→切 Agent、桌面开局→云端、切到含新工具组的预设 | 新工具按 `modelOrder` 相对序**仅追加到 `tools[]` 尾部**（原有 `0..k-1` 索引不动） | 追加 `RoleInjection` Delta (`AddTools`) 说明新增工具 | 正常执行 | 仅首次新增 1 次重建；之后来回切换 **100% 单调命中** |

**为什么不选替代方案**：

- **不删旧工具**：Anthropic 与 Gemini 遇到历史 `tool_use`/`functionCall` 对应工具不在 `tools[]` 中会直接 HTTP 400。
- **不用 Anthropic beta `tool_addition`/`tool_removal`**：仅单厂商实验特性，Gemini 与 Chat Completions / OpenRouter 不支持，引入厂商特判违背红线 12。
- **不在新增工具时触发机会主义压缩**：会把本可正常继续的短对话强行摘要，造成不可逆信息损失和额外一次模型调用延迟。

### 5.2 显式 Re-bake（开启新 Epoch）触发器

只有三种显式触发器允许开启新 Epoch（重构干净的 `tools[]`、采用最新二进制 schema、折叠环境状态并清空历史 Delta）：

1. **上下文压缩与压缩后分叉（`activeEpoch.SegmentID != currentSegID`）**：
   - `summarize(ctx, cut)` 仍调用 Pure Compiler 编译 `nodes[:cut]`，使用**旧 Epoch**（100% 命中溢出前的缓存前缀）。
   - `CommitSegment` 提交后，下一轮 `boundary` 发现 `a.segment.ID != activeEpoch.SegmentID`，自动开新 Epoch：
     - 凡 `tool_use` 已被 `Segment` 摘要成纯文本的僵尸工具，从 `newEpoch.Tools` 中**彻底清理**；
     - **保留尾部安全不变量**：因为 Mochy 的压缩保留最后一个 assistant 回合的原始节点（`nodes[keep:]`），若 `nodes[keep:]` 中仍包含某个已被禁用工具的 `ToolCall`，新 Epoch 自动从路径历史 Epoch/Delta 找回其原始 CAS 引用保留在尾部并记入 `DisabledTools`，彻底杜绝压缩后首轮 400；待下一次压缩越过该回合后自然清除。
     - 同时刷入最新非破坏性工具 schema、折叠后的精简 `EnvState` 以及 `memory` 最新摘要，**零额外缓存代价**（压缩本身已重建前缀）。
   - **已压缩父分支的子分支分叉**：因 `FoldPath` 丢弃祖先 `Segment`，子分支 `currentSegID == ""` 而继承的 `activeEpoch.SegmentID != ""`；首轮同样命中 `activeEpoch.SegmentID != currentSegID`，立即触发 `OpenEpoch`（`Reason: "fork_uncompacted"`），扫描全部可见历史 `nodes[0:]` 并从路径上所有早期 Epoch/Delta 找回历史 `tool_use` 的原始 CAS 快照（含当前部署已未注册的工具），确保绝不触发 400。
2. **破坏性工具 Schema 不兼容（`compat_version` 变更）**：
   - 每个工具声明整数 `CompatVersion`（默认 `1`，放进 `tool.Traits` 或默认 `1` 仅在破坏性参数变更时递增）。
   - 普通文案调整、补充说明、增加可选字段**不升 `CompatVersion`**，活跃 Epoch 继续沿用旧 CAS hash，跨滚动发布零缓存抖动。
   - 若工具入参契约发生破坏性变更而递增 `CompatVersion`，Reconciler 检测到 `activeEpoch` 中该工具的 `CAS.CompatVersion != live.CompatVersion` 时，主动触发 Re-bake 开新 Epoch，换入新版 CAS 快照并提示模型参数已更新。
3. **未来可插拔策略钩子（`RebakePolicy`）**：
   - 在 `run/domain/loop` 定义 `type RebakePolicy func(RebakeInput) (reason string, ok bool)`，默认实现 `NoRebake` 恒返回 `("", false)`，为未来的空闲超时（如超过 Anthropic 5 分钟或 OpenAI 1 小时缓存 TTL）或近窗口主动压缩预留干净扩展点，首版不实现具体定时策略。

### 5.3 `tools` 彻底收敛

彻底清除旧的两套工具装配路径，只保留一套清晰模型：

1. **删除列表**：
   - 删除 `tools/domain.WorldCaps`（`tools/domain/set.go`）及 `Catalog.caps`（`tools/app/catalog.go`）；
   - 删除 `tools/domain.Assemble`（`tools/domain/set.go`）及 `Catalog.AssembleToolSet`（`tools/app/catalog.go`）；
   - 删除 `tools/domain.RequireNeeds`（`tools/domain/set.go`）；
   - 删除 `tool.Needs.Files`（`tool/traits.go`；`Needs.Web` 已在 `feat/desktop-shell` 删除），`tool.Needs` 仅保留 `World bool`；
   - 删除 `toolrt.Selective`（`toolrt/toolrt.go`）及 `Catalog.shown`（`tools/app/catalog.go`）；
   - 删除 `Catalog.Describe`，由 `Catalog.Select` 取代。
2. **唯一选择入口：`Catalog.Select(owner kernel.OwnerID, sel tool.Selection)`**：
   - 输入：`sel tool.Selection`（不再含 `SkillPins` 与 `Presets`，改为 `{Mode string, Groups []string, Skills []string}`；其中 `GroupSkills` 按 `len(sel.Skills) > 0` 判定）。
   - 可选扩展点：`Deps.AllowTool func(owner kernel.OwnerID, name tool.ToolName) bool`（未来账户级开关钩子，nil 表示全部允许）。
   - 逻辑：仅基于**本部署注册的工具表 `c.reg`**（以及 `sel` 和可选账户断言），按 `modelOrder` 排序，**绝不读取 `execenv.World`**。
   - 返回：`([]wire.ToolSnapshot, map[string]tool.Traits)`（每个工具在 `RegisterTools` 启动时即一次性预算出不可变的 `wire.ToolSnapshot` 与 canonical sha256，运行期零重复序列化、零分配）。
   - 桌面端没有云空间，只需在 `host/wire/stack_loop.go` 的 `buildTools` 中不注册 `CloudTools` 即可（红线 1 / 原则 4.4）。
3. **读写隔离与方案 A 禁用工具执行隔离**：
   - Reconciler 调用 `Catalog.Select(sel)` 获取本部署当前期望的工具快照与**当前活跃选中工具属性集 `activeTraits`**（`map[string]tool.Traits`，只包含本部署已注册且属于本轮 `sel` 及可选 `AllowTool` 的工具），在 `Drive` 启动（供 `takeover` 复用）及每轮 `boundary` 更新 `a.activeTraits`；
   - Pure Compiler **绝不持有也不调用 `Catalog`**；
   - **`dispatch.go` 与 `call.go` 严禁读取全局未过滤的 `Catalog` 属性**：若直接查全局已注册表，方案 A 留在 `tools[]` 中的已禁用工具（如 Chat 模式下的 `exec_command` 或缩权预设下的 `AskUserQuestion`）仍会命中全局 traits，导致 `ordinary`/`resolve`/`adopt` 无故挂载 `World`、开执行记录，或 `mayAsk` 排队提问。因此 `ordinary`、`resolve`、`mayAsk` 与 `runCall` 一律以 **`a.activeTraits`** 为唯一执行门控（不需要导出全局 `Catalog.Traits(name)`）：
     - 若模型调用的工具不在 `a.activeTraits` 中：`ordinary` 跳过（不解析 `World`、不 `AdoptExecs`），`mayAsk` 返回 `false`（不排队提问）；
     - `runCall` 立即直接结算一条错误工具结果（不触发 `Catalog.Execute`），并清晰区分两类原因：
       - 工具存在于当前 Epoch 的声明工具集 `folded.Tools`（即方案 A 禁用或跨部署不可用工具）：返回明确禁用/不可用错误文案（`TextToolDisabled`，与 `Catalog.Execute` 门控 1 语义一致）；
       - 工具完全未在当前 Epoch 声明（模型幻觉捏造的工具名）：保持返回既有 `TextUnknownTool`（`"There is no tool with this name."`）。
     - 同时 `Catalog.Execute` 门控 1 仍独立校验 `domain.Admit(domain.Select(c.reg, inv.Selection), ...)` 作为纵深防线。
4. **`Catalog.Execute` 仅保留两道清晰门控**：
   - **门控 1（部署/账户/选择支持）**：调用 `domain.Admit(domain.Select(c.reg, inv.Selection), inv.Name, inv.Args)`（若设置了 `AllowTool` 则同步校验），检查工具是否已在本部署注册、是否属于本次 `Selection`（从而硬拒绝方案 A 保留在 `tools[]` 中的已禁用/跨形态缺失工具），并验证 `inv.Args` 为合法 JSON 对象；否则返回明确的工具不可用错误结果。
   - **门控 2（运行时 World 存在性）**：若 `e.Traits.Needs.World` 为 true，检查 `hasWorld(inv.World)`（`inv.World != nil && (inv.World.Capabilities().FS || inv.World.Capabilities().Process)`）；缺失返回 `domain.ErrNeedsWorld`；若 `World` 仅具备 `FS` 或 `Process` 之一而调用了另一半能力，由 `World` 实现本身返回 `execenv.ErrUnsupported`。
5. **解除 `WebSearch` 启动日期对工具 Schema 的污染**：
   - `tools/app/web.go` 中的 `webSearchDesc` 去掉 `{{CURRENT_MONTH_YEAR}}` 的进程启动时替换，保持 `WebSearch` 的 `ToolInfo` 在跨月与重启时字节恒定（CAS hash 永久稳定）；
   - 将 `"Current month/year for time-sensitive web searches: <January 2006>"` 移入 `Epoch.Env.WebMonth`（仅当 `WebSearch` 在 Epoch 工具集中时随初始 EnvState 写入，且跨月后无需为日期发无谓 Delta，压缩开新 Epoch 时自动刷新）。

---

## 6. 前置清理清单（纳入同一分阶段计划）

在启用 Epoch / Delta 之前或同步完成五项前置瘦身，消除所有已知缓存破坏源：

1. **彻底删除 `PlanModel.Lead`，`TodoReminder` 改为 `Body` 原地追加**：
   - 删除 `run/domain/loop.ModelContext.Lead` 字段；`ModelContext` 简化为 `{Segment, Body}`。
   - 删除 `PlanModel` 中按 `n.Run == run` 将 `RoleInjection` 分流到 `Lead` 的分支，所有 `RoleInjection` 均留在 `Body` 原位，不再因换 run 而凭空出现/消失。
   - `tools/app.TodoReminder` 在 `boundary`（`StepCall` 前，仅 `a.view.Committed == 0`）与 `FileNotice` / `Delta` 一并提交到历史尾部，进入 `Body` 原位；单次 attempt 内靠 `todoChecked` 标志防 `ErrInputsChanged` 重试重复生成，崩溃接管后（`Committed == 0`）`domain.TodoFold` 扫描已提交历史中的 `TodoReminder` 节点触发 `f.Reminder()` 自动归零计数，实现重试严格幂等并彻底消除 `Lead` 导致的双重缓存失效。
2. **从 `activate_skill` 驱逐 `<available_skills>` 与 `Enum: names`**：
   - `agent/skilltool/skilltool.go`：`Tool` 不再实现 `toolrt.Selective`；`Info()` 返回完全静态的描述（`"Load the full instructions for a skill by name. See the available skills listed in the conversation context."`），`name` 参数变为普通必填 `schema.String`（移除 `Enum`）。
   - `<available_skills>` XML 目录整体迁入 `ContextEpoch` 初始 `EnvState`（及后续增删改 `ContextDelta`）。标记了 `disable-model-invocation: true`（`NoModelInvocation == true`）的技能继续从 `<available_skills>` 中隐藏，但由于 `name` 不再受 `Enum` 限制且 `sel.Skills` 仍保留其名称，用户显式要求调用 `activate_skill(name)` 时照常可激活，既有语义完全保留。
   - `agent/app.ActivateSkill.Load` 不再从 `sel.SkillPins` 读冻死正文与做 `CheckActivation` 哈希锁，改为校验 `name` 在 `sel.Skills` 中且实时从 `skilldir` / `userskills`（带缓存）读取最新正文与资源列表。
   - 保持简单：不追踪已激活技能正文的编辑 diff，只追踪目录级（新增/删除/描述修改）。
3. **从 `Agent` (`delegatetool`) 驱逐 `Saved agents` 列表**：
   - `run/delegatetool/tool.go`：`Tool` 不再实现 `toolrt.Selective`；`Info()` 移除 `catalog(t.presets)` 动态后缀，文案 `agent_id` 处将 `"listed below"` 改为 `"listed in the conversation context"`。
   - 已保存 Agent 目录整体迁入 `ContextEpoch` 初始 `EnvState`（及后续 `ContextDelta`），仅在 `Agent` 工具活跃时由 Reconciler 查询。
4. **`Read` 工具描述保持形态中立 + 拆分图片存储与云空间读取**：
   - `tools/app/read.go`：`readDesc` 移除 `- A file_path starting with files:// reads the user's cloud space.`，使桌面版与服务端 `Read` 的 CAS 工具定义完全一致。
   - 云空间 `space:/` 读取说明迁入 `ContextEpoch` / `ContextDelta`（仅在 `CloudSpace.Available == true` 时输出）。
   - 拆分 `tools/app/ports.go` 的 `Files` 接口：
     - `ImageStore`（`PutImage`）：始终接线到 `s.Files.Keys`，保证桌面端无云空间时 `Read` 读图和聊天图片附件照常工作；
     - `CloudSpace`（`files.Space`，`Read`、`Write`、`Edit`、`Glob` 按空间路径访问，不认附件键）：云空间关闭时传 `nil`，使这些工具收到 `space:/` 时明确返回 `"the cloud space is not available"`。
5. **`RunConfig` 停止冻结易变快照**：
   - `agent/app/resolve.go` 的 `ResolveRunConfig.Do` 不再调用 `u.catalog`（`presets.List`），也不再把 `SkillPin` 的正文/描述/哈希冻进 `RunConfig`；当 `len(spec.Skills) > 0` 时仅借助已缓存的 `skilldir`/`userskills` 校验所选技能名存在（保留准入期 `domain.ErrUnknownSkill` 拒绝行为，且无技能配置时 0 I/O 0 SQL）。
   - `RunConfig` 仅保存技能名列表（`SkillNames []SkillName`）与工具组名；`snapshotWire`（`agent/app/snapshot.go`）新增 `skill_names` 字段并继续兼容读取旧版快照里的 `skills` 字段提取名称，保证存量排队任务与回滚期无缝解码。

---

## 7. 对话中途切换 `Instructions` / Agent 预设与前端提示

### 7.1 后端语义

- 当用户在同一分支续聊时切换了 Agent 预设或修改了草稿 `Instructions`：
  1. Reconciler 比对 `a.spec.Config.Instructions` 与 `folded.Instructions`；若不同，在 `ContextDelta` 中记录 `SetInstructions: &newInstr` 和 `InstructionsHash: sha256Hex(newInstr)`。当且仅当本轮只有 `SetInstructions` 变更、无其他环境/工具 diff 时，**固定设原生条目的 `Text = ""`**（旧格式节点对应 `Node.Parts = nil`，不写冗余用户文本，由 `CompileContext` 跳过不发空消息）；`SetInstructions` 本身直接覆盖编译出的顶层 `system` 消息，保持**完整权威性**，不降级成弱约束的 user 消息。
  2. `tools[]` 严格遵守方案 A 单调非收缩：
     - 若新预设没有新增工具（如仅改系统提示词，或工具变少）：`tools[]` 字节 100% 不变，Anthropic 上 `tools` 层缓存依然命中，`system` 起重建；
     - 若新预设工具变少：同时附加 `DisableTools` Delta；
     - 若新预设新增工具：追加到 `tools[]` 尾部 + `AddTools` Delta。
  3. 压缩 `summarize(cut)` 编译的是 `nodes[:cut]`，若切换发生在溢出轮次（在 `cut` 之后），摘要请求仍自动使用 `cut` 时的旧 `Instructions` 并命中旧缓存。

### 7.2 暴露 `instructions_hash` 与前端非阻塞提示

- **后端暴露**：
  - `conversation/domain.History`（及 `BranchRows`）在折叠分支时计算当前活跃有效指令的 `InstructionsHash`（从最新 `ContextEpoch` + 后续 `ContextDelta.InstructionsHash` 折叠得到；无 Epoch 时为空字符串；有 Epoch 时即使指令为 `""` 也返回 `sha256("")` 64 位 hex，确保从空指令改为非空指令同样被检测到），并同步返回当前活跃 Epoch 是否携带非空记忆片段（`EpochHasMemory`）。
  - 在 `GET /v1/sessions/{id}`（`host/compat/sessions/history.go` 的 `sessionResponse`）、`GET /branches/{id}/messages` 和原生 `GET /branches/{id}/history` 响应中增加可选字段 `instructions_hash?: string` 与 `epoch_has_memory?: boolean`（均为 `omitempty`，无记忆时不输出字段）。
  - 当一轮写入新 Epoch 或 `SetInstructions` Delta 时，在执行流上发送轻量自定义事件 `context_state`（含 `{instructions_hash, epoch_has_memory?}`），让当前打开的会话实时更新本地记录，无需重拉历史。
- **前端交互**：
  - 在 `AgentChatCard.vue`（经 `cacheRebuildNotice.ts`）中维护当前分支的 `activeInstructionsHash` 与 `activeEpochHasMemory`（来自会话历史响应与流事件更新）。
  - 计算当前 composer 有效指令的 SHA-256（实现轻量纯 JS SHA-256 工具函数，兼容 HTTP 非安全上下文与 Vitest/jsdom，不强依赖 `crypto.subtle`）。
  - 触发条件：`hasHistory`（当前分支已有至少一条消息）且 `activeInstructionsHash !== ''` 且以下任一成立：
    1. `sha256(effectiveDraftInstruction) !== activeInstructionsHash`（覆盖切换 Agent 预设、修改草稿指令、以及 Agent/Chat 切换导致有效 `system_prompt` 变化）；
    2. `activeEpochHasMemory === true` 且草稿模式与分支最后一条助手消息的模式不同（`Agent <-> Chat` 互切增减请求头记忆快照，即使两侧均为空提示词也会提醒）。
  - UI 表现：在输入区上方/工具栏旁展示一条柔和的**非阻塞提示条**（例如：“提示词已变更，下次发送将重建上下文缓存”或“模式切换将变更记忆上下文，下次发送将重建上下文缓存”），不弹窗、不禁用发送按钮、不影响用户输入节奏。

---

## 8. 三形态 × 四轴行为、桌面形态收敛与记忆统一

### 8.1 三形态 × 四轴行为矩阵

| 维度 | `desktop` (`cmd/desktop`) | `single` (`cmd/server --form=single`) | `cloud` (`cmd/server --form=cloud`) |
|---|---|---|---|
| **身份轴** | `identity/local`（单用户） | `identity/local` 或 `identity/oidc` | `identity/oidc`（多用户隔离） |
| **存储轴（DB & Blob）** | SQLite + `blob/localfs`；`conv_tool_snapshots` 落本地 SQLite；附件与 `Read` 读图共用 `s.Files.Keys` | SQLite 或 PG + `blob/localfs` 或 `blob/s3`；`conv_tool_snapshots` & `files_spaces` 落主库 | PG + `blob/s3`；`conv_tool_snapshots` & `files_spaces` 落共享 PG，多实例并发幂等 |
| **执行环境轴** | 本机 `inproc` + `hostexec`（无 Docker 沙箱，`sandbox: false`） | 可选 Docker 沙箱 + 配对电脑 | Docker 沙箱 + 配对电脑 |
| **进程拓扑轴** | 单进程；不可变缓存仅本进程 | 单进程（或 PG 多进程）；不可变缓存天然多实例安全 | N 进程无状态；`CAS` / `userskills Token` / `space_id` 均为不可变键缓存，零跨进程一致性状态 |
| **云空间** | **未同步时关闭**（`DisableCloudSpace: true`）：不注册 `CloudTools`、不挂云空间路由、`Read`、`Write`、`Edit`、`Glob` 拒 `space:/`、`UserSkills=nil`、前端隐藏云空间页、`SpaceID=""` | **开启**（默认）：注册 `CloudTools`、挂云空间路由、`files_spaces` 持久化 `space_id` | **开启**：同 `single`，多实例共享 PG 中同一 `space_id` |
| **技能目录** | `~/.agents/skills`（`skilldir` 实时 `(mtime, size)` 缓存，目录不存在也持续观察） | `SKILLS_DIRS`（`skilldir` 实时缓存）+ 云空间 `.agents/skills`（`userskills` Token 缓存） | 同 `single`（全局 `SKILLS_DIRS` + 各自云空间 `.agents/skills`） |
| **容器页** | `sandbox == false` -> 前端隐藏容器导航与面板 | 按是否配置 `--sandbox=docker` 决定 `sandbox` 事实，前端据此显隐 | `sandbox == true` -> 前端显示容器页 |
| **记忆** | 默认启用本机记忆（`Memory.Enabled = true`，`MemoryDir = ~/.agents/memories`，由 `memory/data.Local` 读写本机 Markdown；用户开关 `memory_enabled` 默认关），Epoch 直接注入本机路径、不输出 `cloud_pull`/`cloud_push` | 按部署 YAML `memories.enabled` 开关，走统一 Epoch 钉住 | 同 `single` |

### 8.2 桌面形态四项具体收敛

1. **云空间关闭（无 `FormDesktop` 业务分支）**：
   - `host/wire/options.go` 增加 `DisableCloudSpace bool`（零值 false = 开启，兼容现有 `cmd/server` 与测试）；`cmd/desktop/desktop.go` 显式传入 `DisableCloudSpace: true`。
   - `host/wire/stack_loop.go` 的 `buildTools`：仅在 `!opt.DisableCloudSpace` 时注册 `toolsapp.CloudTools(...)` 并传入 `GeneralDeps.CloudSpace = s.Files.Space`；始终传入 `GeneralDeps.Images = s.Files.Keys`。
   - `host/wire/stack.go`：仅在 `!opt.DisableCloudSpace` 时构造 `s.AgentCfg.User = s.Files.userSkills()`，否则为 `nil`（`agent/app` 将 `nil` `UserSkills` 视为空目录，0 SQL）。
   - `host/wire/compat.go`：`!opt.DisableCloudSpace` 时 `kit.Services.Space = s.Files.Space`，否则 `nil`；同时修补 `host/compat/cloudspace/cloudspace.go:59-64` 的 `Signed(s)`，在 `s.Space == nil` 时返回 `nil`（不挂载 `/api/signed/cloud-space/*`）。
   - `host/domain/capabilities.go` 与 `host/httpapi/httpapi.go`：`Capabilities` 新增 `CloudSpace bool`（JSON 字段 `"cloud_space"`），由 `hostdomain.Optional{WebSearch, CloudSpace: !opt.DisableCloudSpace}` 派生。
   - **前端**：新增 `web/src/shared/api/capabilitiesApi.ts` 与 `web/src/shared/stores/capabilitiesStore.ts` 启动时拉取 `GET /capabilities`；`ChatLayout.vue` 将 `showCloudSpace` 传给 `SidebarNavBar.vue`，关闭时隐藏“云空间”导航项且不挂载 `CloudSpaceSidebar`（若当前 `sidebarView === 'cloud-space'` 自动回退 `'conversations'`）。
   - 副作用红利：`compat/agents/groups.go` 已按 `s.Tools.Groups()` 自动推导 `/registry/tools`，不注册 `CloudTools` 后前端工具开关自动隐去 `s3`（“云端文件”），零额外代码。
2. **跨部署云空间身份（`A -> Desktop -> B`）**：
   - 同步本身尚无入口（见 4.3 第 3 小节）。同一部署里 `Available` 由启动配置定、`SpaceID` 每个用户一旦生成就不变，所以下面几种切换今天碰不到；这里写的是 Reconciler 收到跨部署同步来的日志后的反应，由 `run/domain/loop` 的 `TestCloudSpaceCrossDeploymentTransitions` 覆盖。
   - `EnvState.CloudSpace` 记录 `{Available, SpaceID, LastSpaceID}`：
     - 首次在云端 A：`Available=true, SpaceID=A, LastSpaceID=A` -> 初始 EnvState 输出 `space:/` 用法指南。
     - 同步到离线桌面：`Available=false, SpaceID=""`（保留 `LastSpaceID=A`！）-> Delta 禁用 `CloudTools` 并声明云空间当前不可用、历史 `space:/` 路径无法读取。
     - 同步到云端 B（`SpaceID=B != A`）：`Available=true, SpaceID=B, LastSpaceID=B` -> Delta 恢复 `CloudTools` 并明确告知模型“当前云空间已切换，此前对话中的 `space:/` 引用属于另一个云空间，可能不存在或内容不一致”。
     - 同步回云端 A（`SpaceID=A == LastSpaceID`）：恢复 `CloudTools` 与正常云空间可用提示，不误报切换。
3. **桌面本地技能（`~/.agents/skills`）**：
   - `cmd/desktop/desktop.go` 解析 `os.UserHomeDir()` 后，若用户未显式配置 `SkillsDirs`，默认设为 `filepath.Join(home, ".agents", "skills")`。
   - `agent/data/skilldir` 改造：
     - 保留所有配置的目录路径（即使启动时目录不存在也不丢弃），同时兼容已有 `Scan(roots ...Root)` 测试入口（内存 `fs.FS` 照常工作，本地路径走带 `(mtime, size)` 缓存的实时扫描）。
     - 拆出轻量目录扫描（仅 `ReadDir` + `Stat("SKILL.md")` -> 缓存命中 0 `ReadFile` 0 YAML 解析；不扫描 `scripts/references/assets` 资源子目录），资源子目录仅在 `ActivateSkill.Load` 与 `Get` 详情时按需列举。
4. **桌面容器页隐藏**：
   - 直接消费 `GET /capabilities` 返回的 `sandboxes` 列表（`capabilitiesStore.sandboxes.length > 0`），不额外触发 `/v1/environment/default` 请求，也不依赖 `machineStore`：
   - `useSidebarCapabilities.ts` 以 `showContainers = computed(() => capabilitiesStore.sandboxes.length > 0)`（首帧用上次按 API 源记下的答案，第一次访问才默认隐藏，避免桌面版首帧闪现容器图标；加载失败时，窗口重新获得焦点或恢复联网就重试）控制 `SidebarNavBar.vue` 的“容器”入口及 `ChatLayout.vue` 的 `ContainerInspectorSidebar` 挂载；若 `sidebarView === 'containers'` 且 `!showContainers`，回退到 `'conversations'`。
   - `SidebarNavBar.vue` 根据可见 `items` 动态计算 `activeIndex` 与移动端 `tabs`，桌面竖排滑块偏移与移动端底栏均保持对齐。
5. **记忆上下文钉住统一（三形态管线齐备）**：
   - 在消费方 `internal/run/app/loop/epoch_contrib.go`（L7，登记于 `archtest` `registrationPoints`）定义窄接口 `EpochContributor`（原 L0 `internal/inject` 已退役）：
     ```go
     type EpochScopeReq struct {
         Owner      kernel.OwnerID
         SourceKind string
         SourceID   string
         Tools      []string
     }
     type EpochReq struct {
         Owner          kernel.OwnerID
         Tree           kernel.TreeID
         Branch         kernel.BranchID
         Run            kernel.RunID
         SourceKind     string
         SourceID       string
         Tools          []string
         MemorySections []string
         MemoryReadOnly bool
         GateVerified   bool
     }
     type EpochContributor interface {
         EpochEnabled(ctx context.Context, sn store.Snapshot, r EpochScopeReq) (EpochScopeState, error)
         ContributeEpoch(ctx context.Context, r EpochReq) ([]string, error)
     }
     ```
   - `memory/app.Service` 实现 `inject.EpochContributor`：
     - 仅在 Reconciler 开新 Epoch（首轮或压缩后 Re-bake）时被调用；
     - 读取 `memory_settings.enabled`，若开启且 `cfg.UseMemories`，读 `.agents/memories/memory_summary.md` 并根据 `cfg.DedicatedTools` / `r.HasCloudSpace` 选择访问指引（无云空间且开 `DedicatedTools` 时用 `toolsMapping`，不再强绑定 `cloud_pull`/`cloud_push`），返回片段交由 Reconciler 冻结进 `ContextEpoch.MemoryFragments`；
     - 同步确保 `memory_threads` 行存在（原用于兼容旧表与 `ModeDisabled` 状态；后续已移除外部内容污染门控，改为在 `memory_cursors.closed` 统一维护显式关闭态，详见 `docs/decisions.md`），**停止写 `memory_threads.context`**（列保留，下版收缩）；
     - `OnRunEnded` 不再依赖每轮写 `memory_runs` 表，直接在结束事务中读 `memory_settings` + `memory_threads` 决定是否入队 `memory.generate`（子分支尚未建 `memory_threads` 行时，交由 `memory.generate` worker 按父分支 `Lineage` 继承 `Mode`）；`memory_runs` 表结构保留停写以兼容单发版回滚，下版再收缩。
     - **同步更新 `internal/memory/tool/run.go`**：当前 `runTool.InvokableRun`（`run.go:49-55`）通过 `t.svc.RunUse(ctx, sc.RootRun)` 查 `memory_runs` 决定是否允许 `memories_*` 专用工具；停写 `memory_runs` 后必须同步改为调用新增的 `t.svc.ToolsAllowed(ctx, sc.Owner)`（校验 `s.cfg.UseMemories && s.cfg.DedicatedTools` 并读取 `memory_settings.Get(ctx, sc.Owner)` 的 `Enabled()` 实时开关，未开启时同样返回 `app.ErrOff`），避免所有 `memories_*` 工具失效。
   - 桌面端通过 `wire.Options.Memory.Enabled = true` 与 `wire.Options.MemoryDir = ~/.agents/memories`（可用 `--memories-dir` / `MOCHY_MEMORIES_DIR` 覆盖）启用本机记忆：`memory/data.Local` 基于 `os.Root` + SHA-256 CAS 原子读写本机 Markdown 文件（多用户认证部署拒绝平面 `MemoryDir`），`Service` 在 `LocalRoot != ""` 时将 `read_path_v2` 的 `base_path` 指向本机目录且不输出 `cloud_pull`/`cloud_push` 指引；用户开关 `memory_enabled` 仍默认关闭，未开启时不创建目录、不运行提取。

---

## 9. 依赖边界与 `archtest` 合规检查

核对 `internal/testkit/layers/layers.go`、`internal/archtest/rules_test.go`、`points_test.go`、`wire_test.go`：

| 改动所属包 | 层号 | 职责 | 依赖方向与 `archtest` 核对 |
|---|---|---|---|
| `msg/wire` | L0 (pureLanguage) | `ToolRef`、`ToolSnapshot`、`EnvState`、`ContextEpoch`、`ContextDelta`、`Node` 可选字段 | 仅依赖 stdlib + `kernel` + `tool`；零 eino、零第三方（过 `rule2`） |
| `tool` | L0 (pureLanguage) | 删除 `Needs.Files`；`Selection` 精简为 `{Mode, Groups, Skills}`；`Traits` 增加可选 `CompatVersion int` | 仅 stdlib + `kernel`（过 `rule2`） |
| `toolrt` | L0 (eino 绑定) | 删除 `Selective`；新增 `SnapshotOf(*schema.ToolInfo, int) (wire.ToolSnapshot, error)` 与 `ToolInfoOf(wire.ToolSnapshot) (*schema.ToolInfo, error)` | `toolrt` 已在 `einoPkgs` 且 `thirdParty["toolrt"]` 已含 `github.com/eino-contrib/jsonschema`，且已 import `msg/wire` -> **零 archtest 白名单新增** |
| `inject` | L0 (接缝定义包) | `Contributor`（边界原地追加契约）+ `EpochContributor`（Epoch 静态系统片段契约） | L0 接缝，L5 `tools` 与 L8 `memory` 实现均向下依赖 L0，不进 `registrationPoints`（过 `TestUpwardOnlyAtRegistrationPoints`） |
| `conversation/{domain,app,data}` | L2 | `conv_tool_snapshots` 迁移与 CAS 读写（带 Store 实例不可变缓存）；`ReadMessages` 同快照收集并返回路径上所有 Epoch/Delta 引用的 `Snapshots`；`History` 折叠 `InstructionsHash`；`RekeyImport` 支持 Epoch/Delta + CAS 打包 | 仅向 L0/L1 依赖；SQL 仅在 `conversation/data`（过 `rule1`、`TestMigrationParity`） |
| `inbox/{app,data}` | L3 | 新增 `Service.ClaimableAt(sn store.Snapshot, ...)` 与 `Snapshot.PendingAt`（沿用既有 `NoticeStatesAt` 共享快照惯例） | 仅向 L0–L2 依赖；SQL 仅在 `inbox/data`（过 `rule1`） |
| `files/{domain,app,data}` | L2 | `files_spaces` 迁移与 `Space.SpaceID`（PG/SQLite 对等 + 实例缓存） | 仅向 L0/L1 依赖；SQL 仅在 `files/data`（过 `rule1`、`TestMigrationParity`） |
| `tools/{domain,app}` | L5 | 删除 `WorldCaps`/`Assemble`/`AssembleToolSet`/`RequireNeeds`/`Describe`；新增 `Catalog.Select`（返回快照与当前选中 `activeTraits`）；`Execute` 双门控；`Read` 中立文案 + 拆 `ImageStore`/`CloudReader`；`WebSearch` 去启动年月 | 向 L0–L4 依赖（过 `rule1`） |
| `agent/{domain,app,data/*,skilltool}` | L6 | `skilldir` `(mtime, size)` 实时缓存；`userskills` `EntryView.Token` 不可变缓存；`skilltool` 静态化；`ResolveRunConfig` 停冻 `Skills`/`Presets`；`agent/data/sql` 补 `ListAt(sn store.Snapshot, owner)`；`agent/app` 新增 `LiveCatalog`（含 `ListPresetsAt` 与技能目录）供 Reconciler 复用快照读取 | 向 L0–L5 依赖（过 `rule1`） |
| `run/{domain/loop,app/loop,delegatetool}` | L7 | 删 `PlanModel.Lead`；`domain/loop` 放纯函数 `FoldContext` / `NeedsEpoch` / `OpenEpoch` / `PlanDelta` / `CompileContext` / `CanonicalPrefixHash` / `RebakePolicy`；`app/loop` 放共享只读快照 `boundary` + Reconciler + 每轮一次 `boundary()` + `a.activeTraits` 禁用隔离 + CAS 静态工具桩 + 合并边界 Tx；`delegatetool` 静态化 | `run` (L7) 向下调 `agent/app` (L6)、`tools/{domain,app}` (L5)、`files/app` (L2)、`conversation/app` (L2)、`inbox/app` (L2)，经 L0 `inject` 调 L8 `memory`；**零向上边、零新增 `registrationPoints`** |
| `model/data/protocol` | L4 | Layer-2 协议线级前缀校验测试与观测辅助（剥离移动 `cache_control`，按 `(format, origin, inline)` 归组） | 不改动层关系；不引入渠道名特判（过 `TestModelRules`） |
| `memory/{app,data,tool}` | L8 | 实现 `inject.EpochContributor`；停写 `memory_threads.context` 与 `memory_runs`；`OnRunEnded` 去 `memory_runs` 依赖；`memory/tool/run.go` 改调 `Service.ToolsAllowed` 读 `memory_settings` | 向下调 L0 `inject`/`tool`/`toolrt`、L2 `conversation`/`files`（过 `rule1`） |
| `host/{domain,httpapi,wire,compat}` & `cmd/*` | L10 | `DisableCloudSpace` 选项、`Capabilities.CloudSpace`、`cloudspace.Signed` 守卫、`cmd/desktop` 默认 `~/.agents/skills` | `host/wire` 仅组装，零适配器（过 `TestWireHoldsNoAdapters`）；`cmd/desktop` 不链接服务端驱动（过 `rule4`） |

**`TestNoDataOnlyPorts` 与 `scripts/guard/ratchet.sh` 特别检查**：
- `TestNoDataOnlyPorts`：`run/app/loop` 通过 `agent/app.LiveCatalog`（而非直接调 `agent/data/sql`）复用 `store.Snapshot` 读取活预设与技能目录，经 `inbox/app.Service` 调 `ClaimableAt`，经 `files/app.Space` 读 `SpaceID`，经 `conversation/app.Service` 读写 CAS，确保不出现“仅由另一上下文 `data` 实现的端口”。
- `deadcode` 棘轮：`loop.NewDriver` 默认将 `RebakePolicy` 接线为 `domain.NoRebake`（不为 `Catalog` 添加无人调用的 `Traits(name)`），保证无新增不可达函数。
- `single_impl` 棘轮：本次新增的接口（`inject.EpochContributor`、`tools/app.ImageStore`、`tools/app.CloudReader`、`loop.LiveCatalog`）均配套单元测试/契约测试 fake 实现（至少 2 个实现），不推高单实现接口计数。

---

## 10. 与旧系统的行为变化清单

按 `docs/principles.md` §4.14，明确列出本方案相对旧系统（及当前 `feat/desktop-shell`）的所有行为差异：

1. **工具集在压缩前不再收缩（方案 A）**：切 Chat 模式、切工具更少的预设、或云端会话切到离线桌面时，同一 Epoch 内 `tools[]` 仍保留原声明（不再从 `tools[]` 中剔除），改为尾部注入禁用说明并在执行层硬拒绝。压缩开新 Epoch 后清理。
2. **运行中修改技能/预设即时生效（`sel.Skills` 维持白名单）**：用户修改本会话 `sel.Skills` 白名单内的本地/云端 `SKILL.md` 描述（或删除/恢复）或增删改已保存 Agent 预设，不再需要等下一条消息重新准入，在正在运行的会话**下一轮模型调用前**即通过尾部 Delta 生效；新建的未选中技能不会自动注入未选择它的 Agent，选入预设/会话后即生效。
3. **`activate_skill` 与 `Agent` 的工具声明精简**：`activate_skill` 移除 `<available_skills>` 与参数 `name` 的 `Enum` 约束，改为普通字符串校验；`Agent` 移除工具描述末尾的 `Saved agents` 列表；两份目录改由会话上下文中的 Epoch/Delta 注入。
4. **`TodoReminder` 位置变更**：从每次运行动态抬升到消息最前部的 `Lead`（且下个 run 消失），改为在触发的轮次边界原地追加到 `Body` 尾部并永久留在历史中。
5. **桌面端云空间与容器页**：未开启云同步的桌面版不再暴露云空间工具（`cloud_pull`/`cloud_push`/`cloud_tree`/`get_download_url`/`get_object_info`）、不再挂载 `/api/v1/cloud-space/*` 与 `/api/signed/cloud-space/*`、拒绝 `Read`、`Write`、`Edit`、`Glob` 的 `space:/`、前端隐藏云空间页与容器页（当 `sandbox == false`）。聊天图片附件与 `Read` 读取本地图片保持不变。
6. **桌面端默认加载 `~/.agents/skills`**：此前 `cmd/desktop` 传空 `SkillsDirs` 导致本地技能不生效；现在默认加载并实时感知 `~/.agents/skills`。
7. **`Read` 与 `WebSearch` 描述中立化**：`Read` 静态描述不再硬编码 `space:/`（改由有云空间时的 EnvState 说明）；`WebSearch` 静态描述不再硬编码启动年月（改由 EnvState 说明）。
8. **中途改提示词/切预设的非阻塞前端提示**：在有历史消息的分支上切换预设或修改指令时，输入区显示非阻塞缓存重建提示；后端直接替换顶层 `system` 保持与旧行为一致。
9. **记忆在压缩后刷新，且 `memories_*` 工具权限实时读取用户开关**：记忆摘要从整个分支一生只钉一次（`memory_threads.context`）改为按 Epoch 钉住——分支内未压缩时同样全程不变，压缩开启新 Epoch 时可吸收新整合的记忆摘要；同时因停写 `memory_runs`，`memories_*` 专用工具的执行权限由原本冻结在 `memory_runs` 改为实时读取 `memory_settings.Enabled()`（即用户在运行中途开关记忆会立刻影响同一 run 后续 `memories_*` 工具调用，而本 Epoch 已注入的 `MemoryFragments` 保持不变）。
10. **Epoch/Delta 与记忆抽取的边界**：`ContextEpoch` / `ContextDelta` 不再作为普通对话消息混入证据正文（`memory/domain.MessageEvidence` 仍排除其原始条目与 `MemoryFragments`）；后台图书管理员改为通过独立的 `SourceContext`（`<source-system-prompt>`、`<source-leading-context>`）与 `ContextTransition` 接收源对话的系统提示、开局冻结环境/规则及中途变更，供其理解对话语境而不将参考资料误存为用户事实（详见 `docs/decisions.md`）。`TodoReminder`、`FileNotice`、子 agent 上下文照旧作为 `[harness context]`。
11. **Reconciler 的活状态先按落盘的 NUL 规则规范化**：技能描述、预设或指令含 NUL 时，不再每个边界都判成“已更新”多追加一条 Delta（升级后的分支最多再多发一条，之后不再）；指令含 NUL 时 `instructions_hash` 按清洗后的指令计算，与实际发给模型的 system 一致。
12. **`GET /api/branches/{id}/history` 原始条目种类变更**：新写入的上下文基线与增量的 `kind` 由 `"node"` 变为 `"context_epoch"` / `"context_delta"`；存量旧格式条目保持不变，`/messages`、`/trees/{id}/messages`、`/v1/sessions/{id}` 的响应形状不变。
13. **后续消息编号 `No` 不再为上下文条目递增**：既有消息的 `No` 不变且仍可寻址（`ForkAtNo` / `Regenerate`）；原生 `context_epoch` / `context_delta` 不再消耗 `conv_node_seq`，此后分配的消息编号不再跳过隐藏上下文条目。
14. **`Leaf` 与 activity 计数不再受尾部原生上下文条目影响**：分支末尾写入原生 `context_epoch` / `context_delta` 时不再移动 `Leaf`，也不计入 `OwnNodes` / `HeadSeq` / `Spans`；`FileNotice` 与 `TodoReminder` 仍是 `Node`，照旧移动 `Leaf`。
15. **窄路径下的 activity 分组变化（Regenerate → 原生 Epoch → 委派 → 委派内用户分叉）**：因在原生 `LastClosed` 处委派时 `BranchForked` 事实锚定在其前最后一个消息节点，当 `root`（分叉点后三轮以上）→ 首条用户消息处 Regenerate 得到置顶分支 `C` → `C` 写原生 Epoch → 在 `C` 内 `fork: true` 得到委派 `D` → 用户在 `D` 内分叉得到 `U`（且 `D` 加 `U` 不足三轮）时，`U` 的共同祖先变为 `root` 的用户节点，由随 `C` 归入置顶分组改为归入主线 `0`。
16. **尚无自有消息的委派条目的 activity `path_end`**：`PathEnd` 在 `MaxNo == 0` 时取 `ForkNo`；在原生上下文条目处委派时它取其前最后一个消息节点的编号，而非隐藏注入节点的编号，与首轮 `ReconcileNoop` 时的形状一致，前端“生成中”占位可正确挂载。
17. **`GET /trees/{id}/map` 的 `fork_at` 输出物理坐标**：在原生 `LastClosed` 处分出的委派分支，其 `fork_at` 指向原始 `/history` 中存在、`/messages` 中不存在的原生上下文条目。
18. **跨版本导入与导入校验顺序**：含原生 `context_epoch` / `context_delta` 条目的导出仅支持由接受原生导入的版本首次导入，早于本版的部署会将其拒为 `ErrImportMalformed`。导入校验位于写事务内回执 `Find` 之后：同一 key 重试但内容不同且不合法时由 `ErrImportMalformed` 变为 `ErrImportKeyConflict`（均为拒绝），首次导入非法内容会多开并立即回滚一个不写行的写事务。

---

## 11. 两层 Prefix Hash 守卫设计

把“前缀稳定”从口头目标变成机械可验证的不变量：

### Layer 1：协议无关规范前缀守卫（`run/domain/loop` + `run/app/loop`）

- **纯领域实现（过 `archtest` `rule2`）**：`CanonicalPrefixHash` 位于 `run/domain/loop`，只哈希纯 Go 的 `wire` / `CompiledPlan` 类型（`wire.ToolSnapshot`、`Instructions`、`Snapshot`、`Segment`、`wire.Node` / `Shown`），**零 eino 依赖**。
- **计算规则**：
  - `H(-1) = sha256("v1|tools:" + canonicalJSON(CompiledPlan.Tools) + "|sys:" + canonicalJSON(Instructions, 渲染后的 Snapshot))`；快照按投影前的 part 与旧格式节点的 `Extras` 规范化，没有 `Extras` 的纯文本旧节点与原生 `Text` 哈希相同。`SnapshotHash` 在同一 Epoch 内不许变（快照只取自冻结条目），变了判为意外漂移。守卫只比较同一 attempt 内相邻两轮，一个 run 的模式不变，所以 Agent 与 Chat 互切（快照因记忆显示与否而变）不会落在一次比较的两边，不需要例外。
  - 对 `CompiledPlan.Body` 对应的每条纯 `wire` 规范化消息 `m[i]`（仅含稳定字段：Role、Parts、ToolCalls/ToolResult、Handoff，不含瞬态时间戳/内存指针）：
    `H(i) = sha256(H(i-1) || canonicalJSON(m[i]))`
- **跨轮比对不变量**：
  - 同一 `attempt` 内记录上一轮发给模型的 `{EpochID, ToolsCount, InstructionsHash, MsgCount, PrefixHashes}`。
  - 下一轮编译完成后，若**未发生以下显式允许的前缀变更事件**：
    1. `newEpoch`（压缩 / `compat_version` / 策略重烤）
    2. `tools_added`（方案 A 尾部新增工具）
    3. `instructions_changed`（用户主动切换指令/预设）
    则**必须满足**：
    `curr.MsgCount >= prev.MsgCount` 且 `curr.PrefixHashes[prev.MsgCount-1] == prev.PrefixHashes[prev.MsgCount-1]`！
  - 跨 `attempt` / 跨重启场景同样可由测试从提交日志重放每轮编译结果做逐轮比对。
- **失败处理**：
  - 单元/集成/e2e 测试中：通过 `loop.Options.OnPrefixDrift` 钩子直接 `t.Fatalf` 硬失败。
  - 生产环境：输出结构化 `slog.Warn`（含 `branch`、`run`、`round`、`epoch_id`、`prev_len`、`prev_hash`、`curr_hash`），绝不中断用户请求。

### Layer 2：协议线级前缀守卫（`model/data/protocol` + `e2e` fake upstream）

Layer 1 验证的是逻辑输入；真实发往厂商 HTTP 端点的 JSON 字节还经过 `originModel`、`hoistModel`、`media.prepare` 与 SDK 序列化（特别是 Anthropic 的移动 `cache_control` 断点），因此必须加第二层守卫：

- **归组键**：`(format, origin, inline_images_mode)`。
  - 换渠道/换模型（`origin` 变化）时，`originModel` 会合理剥离外源思考签名 `Extra`（`origin.go:69-86`）；
  - 渠道拒收图片 URL 触发 `inline_images` 回退（`media.go:85`）时，图片从 URL 切换为 base64；
  - 同一 `(format, origin, inline_images_mode)` 内的连续轮次，线级前缀**必须逐字节稳定**。
- **瞬态标记归一化**：
  - **Anthropic (`claude_request.go`)**：`claudeBreakpoints` 用满四个断点：system 末块、最后一个客户端工具、第一条消息的末块（消息不止一条且该块可缓存时；文本块还须非空，即上下文快照），以及每轮从上一轮末尾移到本轮末尾的最后一条消息末块。Layer 2 在做 JSON 规范化时递归剔除所有 `cache_control` 字段，再对 `tools` + `system` + `messages[0..prevWireLen-1]` 计算 sha256。
  - **Google Gemini (`gemini_request.go`)**：对 `tools` + `systemInstruction` + `contents[0..prevWireLen-1]` 计算规范 JSON sha256（含 `thoughtSignature` 稳定回传校验）。
  - **OpenAI Chat Completions / DeepSeek / OpenRouter (`chat.go`, `chat_request.go`)**：对 `tools` + `messages[0..prevWireLen-1]` 计算规范 JSON sha256（验证 `hoistModel` 提升历史工具图片时对旧轮次完全确定性、不抖动）。
- **落地位置**：
  - `internal/model/data/protocol/prefix_guard_test.go`：覆盖全部五种线格式（Anthropic、Google、Chat Completions、OpenRouter、Responses）的多轮、带图、工具调用、工具禁用、工具尾部追加场景；
  - `internal/e2e/`：在 `fakeoai`（及多协议录制断言）上捕获真实 HTTP body，端到端断言完整 `Drive` 跨多轮、跨重启、跨 `fork: true` 的线级前缀 100% 稳定。

---

## 12. 代价分析与性能预算（对照 `difftest/load/budget.json`）

### 12.1 现有预算基准

来自 `difftest/load/budget.json`（基准提交 `50220beb`，容忍度 **1%**）：

| 压测档位 | 基准每轮语句数 | 基准每轮事务数 | 基准每轮 RTT | 1% 容忍余量（每轮） |
|---|---|---|---|---|
| `default` (`16 convs × 5 turns, tool_every: 4`) | `220.4` | `49.0` | `321.0` | `+2.2 stmts / +0.49 tx / +3.2 RTT` |
| `computer` (`8 convs × 5 turns, tool_every: 4`) | `250.4` | `59.6` | `376.8` | `+2.5 stmts / +0.59 tx / +3.7 RTT` |

关键硬约束：**每轮平均不能增加超过 0.49 个事务和 2.2 条语句**。

### 12.2 逐项增减账（核对 `difftest/load/client.go` 真实负载，按 5 轮摊销）

核对 `difftest/load/run.go:166` 与 `difftest/load/client.go:33-41`：
- 两组压测在开始计数前均先执行 1 次 **warm-up turn**，因此正式计数阶段开始时 `conv_tool_snapshots` 与 `files_spaces` 的进程内不可变缓存均已预热。
- `default` 负载发送 `mode: "agent", tools: ["runner"]`（不含 `agent`/`delegation` 组，无技能）；`computer` 负载发送 `mode: "agent", tools: ["runner", "agent"]`（含 `delegation` 组，无技能）。

| 操作 | 改造前（5 轮合计） | 改造后（5 轮合计） | 净差（每轮摊销） |
|---|---|---|---|
| **准入期 `presets.List`**（`ResolveRunConfig.Do`） | `default`: 0；`computer`（含 delegation）: 每轮 1 次 `db.Read` = `15 stmts / 5 tx / 15 RTT` | **删除** = 0 | `default`: **0**；`computer`: **`-3.0 stmts / -1.0 tx / -3.0 RTT`** |
| **边界 `presets.ListAt`**（Reconciler，复用 `boundary` 的 `db.Read` 快照） | 0 | `default`: 未启用 `Agent` 工具 -> **0**；`computer`: `boundary` 6 轮 `StepCall` 复用既有 `db.Read`（`inbox.ClaimableAt` 同快照）各 +1 条索引 `SELECT` = `6 stmts / 0 tx / 6 RTT` | `default`: **0**；`computer`: **`+1.2 stmts / 0.0 tx / +1.2 RTT`** |
| **`skilldir` 本地扫描** | 启动扫一次 | `len(sel.Skills) == 0` 时 **0 扫描**；启用技能时 `(mtime, size)` 缓存仅 `ReadDir` + N 次 `Stat`，无变更 **0 `ReadFile` / 0 YAML 解析**（`< 0.1 ms`） | **0 SQL / 0 tx / 0 文件读** |
| **`userskills` 云空间技能** | 仅 `len(spec.Skills) > 0` 时调 `ListSpace` + N 次 S3 GET | 仅 `len(sel.Skills) > 0 && CloudSpace.Available` 时 1 条 `ListSpace` + `EntryView.Token` 缓存 -> 无变更 **0 S3/blob GET**；无技能或桌面关闭云空间 **0 SQL** | **0 SQL（压测无技能）；0 S3 GET（稳态）** |
| **`files_spaces` (`space_id`)** | 0 | warm-up 后命中 `Space` 实例不可变缓存 -> **0 SQL** | **`0 stmts / 0 tx / 0 RTT`** |
| **`conv_tool_snapshots` (CAS) 读写** | 0 | warm-up 后命中 `conversationdata.Store` 实例不可变缓存 -> **0 `INSERT`、0 `SELECT`** | **`0 stmts / 0 tx / 0 RTT`** |
| **Turn 1 初始 `ContextEpoch` 写入** | 0 | 首轮 `boundary()` 通过 `CommitBoundary` 围栏 `InTx` 写入初始 Epoch（约 `8–9 stmts / 1 tx`），Turns 2–5 稳态 diff 为空 **0 写入** | **`+1.6 ~ +1.8 stmts / +0.2 tx / +1.6 ~ +1.8 RTT`** |
| **消除首轮重复 `boundary()` 调用**（§3.3：`drive.go:55` + `loop.go:27`） | 两组负载每轮在 Round 1 前重复跑 1 次 `a.pending`（`db.Read`）= `15 stmts / 5 tx / 15 RTT` | `BeforeModelRewriteState` 第 1 次迭代直接复用 `drive.go` 产出的 `CompiledPlan` = 0 | **`-3.0 stmts / -1.0 tx / -3.0 RTT`**（两组负载均受益） |
| **记忆上下文钉住**（启用记忆时） | 每 run 首次 2 次写 Tx（`memory_threads` + `memory_runs`） | 仅开 Epoch 写 1 次 `memory_threads`；停写 `memory_runs` | **`-1 ~ -2 tx/turn`**（记忆开启时净省） |

**合计净影响（对照 1% 容忍度）**：
- **实际口径（计入 §3.3 消除首轮重复 `boundary()`）**：
  - `default` 档位：5 轮合计净降事务与往返，语句数在 `budget.json` ±1% 红线内；
  - `computer` 档位：计入删除准入期 `presets.List` 后净优于基准（`budget.go` 对低于预算仅提示重录，不会判失败）。

### 12.3 防超标硬约束

1. **禁止为 Reconciler 读操作新开独立 `db.Read`**：`store.DB` 不提供 autocommit 单句查询，任何独立 `db.Read` 在 PG 上都会额外付出 `BEGIN REPEATABLE READ READ ONLY` + `ROLLBACK`（`+2 stmts / +1 tx / +2 RTT`）。Reconciler 读取 `presets` 必须复用 `boundary()` 既有的 `db.Read` 快照（与 `inbox.ClaimableAt` 共享 `store.Snapshot`），**零额外事务且不改动 L0 `store` 接缝**。
2. **严格每轮一次 `boundary()` 与按需门控查询**：
   - `BeforeModelRewriteState` 首迭代复用 `drive.go` 传入的 `CompiledPlan`，`errToolsChanged` 直接以 `a.nextPlan` 重建 agent，禁止重复 `boundary()`；
   - 未启用 `Agent` 工具（Chat 模式或关闭 `delegation`）或 `StepKind != StepCall` -> 不调 `ListPresetsAt`；
   - `len(sel.Skills) == 0` -> 不扫 `skilldir`，不调 `userskills`；
   - `DisableCloudSpace == true` -> 不查 `userskills`，不查 `files_spaces`。
3. **实施期实测门禁**：Phase 2 与 Phase 4 必须实跑 `make -C difftest budget`（PG），以 pgwire 真实计数为准，不凭估算放行。

---

## 13. 验证与测试计划

按 `docs/principles.md` §3.5（测试按需求写）逐条覆盖所有场景：

### 13.1 单元测试与契约测试（SQLite + PG 矩阵）

1. **`tools` 收敛与双门控**（`internal/tools/domain/`, `internal/tools/app/`）：
   - `Catalog.Select` 仅按注册工具 + `sel` 排序，不依赖 `World`；
   - `Catalog.Execute` 门控 1（未注册工具 / 不在 `sel` 中的已禁用工具返回明确错误）与门控 2（`Needs.World` 缺 `World` 返回 `ErrNeedsWorld`，缺 `FS` 或 `Process` 半边透传 `execenv.ErrUnsupported`）；
   - `Read` 静态描述不含 `space:/`；`CloudSpace == nil` 时 `Read("space:/...")` 报错但 `Read("/path/a.png")` 仍正常经 `ImageStore.PutImage` 返回图片；
   - `WebSearch` 在不同启动时间下产出的 `ToolSnapshot.Hash` 逐字节一致。
2. **缓存与活目录**（`internal/agent/data/skilldir/`, `internal/agent/data/userskills/`, `internal/files/app/`, `internal/conversation/data/`）：
   - `skilldir`：未修改时二次 `List` 断言 **0 次 `ReadFile`**；修改 mtime/size 后立即刷新；启动时不存在的目录在运行中新建后立即被发现；
   - `userskills`：同 `EntryView.Token` 二次 `List` 断言 **0 次 `ReadEntry`/blob 读取**；覆盖写入新 `Token` 后自动重读；
   - `files_spaces`：PG 并发测试 `TestSpaceIDConcurrentPG`（16 协程并发首次取同一 owner 的 `SpaceID`，全部返回同一 UUID，无冲突错误）；
   - `conv_tool_snapshots`：SQLite + PG 矩阵测试 + PG 并发测试 `TestPutSnapshotsRacePG`（多协程并发写同一 hash 幂等成功，跨 `Store` 实例读回一致，同 `Store` 实例二次读零 SQL）；
   - `TestMigrationParity`：覆盖 `conversation/data` (`0007`) 与 `files/data` (`0004`) 的 SQLite/PG 迁移版本号对等。
3. **纯函数 Reconciler / Compiler / 方案 A**（`internal/run/domain/loop/`, `internal/run/app/loop/`）：
   - 方案 A 全场景与禁用执行隔离：云端→离线桌面、Agent→Chat、Chat→Agent、切少工具预设、切多工具预设、反复来回切换（断言 `tools[]` 严格单调非收缩、尾部新增顺序稳定、恢复可用零 `tools[]` 变更；**当模型调用已禁用工具如 Chat 下的 `exec_command` 或缩权预设下的 `AskUserQuestion` 时，断言 `WorldResolver.Do` / `AdoptExecs` / `AskIn` 调用次数为 0，且返回明确禁用错误 `TextToolDisabled` 而非 `TextUnknownTool`**）；
   - 压缩 Re-bake 与压缩后分叉防 400：断言 `summarize(cut)` 使用旧 Epoch（100% 命中旧前缀）；压缩后新 Epoch 清理已摘要的僵尸工具，但对 `nodes[keep:]` 仍残留的禁用 `tool_use` 予以保留；**专门覆盖“已压缩父分支 -> 用户分叉 / `fork: true` 子分支”**：因 `FoldPath` 丢弃祖先 `Segment`，子分支首轮触发 `fork_uncompacted` Re-bake 并从路径早期 Epoch/Delta 找回原始 CAS 快照（含本部署已未注册的工具），验证零孤儿 `tool_use`；
   - 单一 `boundary()` 开 Epoch 安全边界：覆盖干净首轮、遗留分支带 `OpenCalls` 崩溃接管、排队消息开启的空根分支（防破坏 Seq=2 Regenerate）、`recoverStream` 恢复出中断输出 `n != nil`、以及已完成旧 run 接管五种情形，断言 `OpenStream` 不捎带 Epoch 且不提前触发 `EpochContributor`，统一由围栏内的 `boundary()` 在 `StepCall` 干净开 Epoch；
   - 单次 `boundary()` 与 `errToolsChanged`：断言 Turn 1 模型调用前 `boundary()` / Reconciler 仅执行 1 次；轮内新增工具触发 `errToolsChanged` 时直接以 `a.nextPlan` 重建 agent、不再重复 Reconcile；
   - 破坏性 `compat_version` 升级触发 Re-bake；非破坏性描述修改沿用旧 CAS hash；仅 `SetInstructions` 变更的 Delta `Parts == nil` 且 `CompileContext` 跳过不发空 `schema.User`；
   - 运行中编辑 `sel.Skills` 白名单内的技能描述 / 删技能 / 恢复技能 / 增删预设 -> 下一轮 `boundary` 即生成精确 Delta；新建但未选入 `sel.Skills` 的技能不注入未选择它的 Agent；
   - `PlanModel` 无 `Lead`：`TodoReminder` 原地留存 `Body`，跨 run 前缀不变，且在 `Committed == 0` 下经 `ErrInputsChanged` 重试与崩溃接管重跑均不重复追加；
   - `A -> Desktop -> B` 与 `A -> Desktop -> A` 跨部署云空间 `space_id` 转换测试；
   - 未压缩父分支上的 `fork: true` 子 Agent 与用户中间分叉继承 Epoch 前缀零 diff；`GenesisSite` 与首条消息 Regenerate 开干净新 Epoch；
   - 崩溃接管：在 `CommitSegment` 之后、开新 Epoch 之前模拟崩溃，新 attempt 从日志恢复并补开新 Epoch；
   - 历史无 Epoch 旧分支首次续聊自动建立基线 Epoch；
   - `memory` `EpochContributor` 与 `memory/tool` 统一测试：开 Epoch 钉住记忆、分叉继承、压缩后刷新、`memories_*` 工具经 `ToolsAllowed` 实时检查 `memory_settings`、桌面本机目录（`~/.agents/memories`）适配与未开用户开关时不建目录；同步更新既有断言 `RunUse` / `memory_runs` 的 `internal/memory/data/pipeline_test.go`、`week_test.go`、`internal/memory/app/runuse_test.go` 与 `internal/host/wire/compat_memory_test.go`（改为按 Epoch 钉住与 `memory_threads`/`ToolsAllowed` 新契约验证）。
4. **两层 Prefix Hash 守卫**（`internal/run/app/loop/`, `internal/model/data/protocol/`）：
   - Layer 1 在所有多轮/跨 run/工具禁用/文件变更/TodoReminder 用例中开启硬断言；
   - Layer 2 在 `protocol` 对 Anthropic（剥离移动 `cache_control`）、Google、Chat Completions（含 `hoistModel`）、OpenRouter、Responses 逐一验证多轮 wire JSON 前缀一致，以及跨 `origin` 和 `inline_images` 切换时正确归组。

### 13.2 端到端与前端测试

- **后端 e2e**：
  - `make verify-static`、`make verify-test`、`make verify-e2e`（含 `TEST_DATABASE_DSN` 跑真 PG）；
  - `GOWORK=off go test -count=1 ./internal/archtest`（规则 1–5、`TestUpwardOnlyAtRegistrationPoints`、`TestNoDataOnlyPorts`、`TestWireHoldsNoAdapters`、`TestGuard`）；
  - `TEST_DATABASE_DSN=postgres://... scripts/rollback-check.sh origin/main`（真双二进制回滚验证）；
  - `make -C difftest budget`（确认不超 `budget.json` 1% 预算）与 `make -C difftest diff`（确认无未预期协议回归）。
- **桌面专项测试**：
  - `cmd/desktop` 无云空间启动：`/capabilities` 返回 `cloud_space: false, sandboxes: []`；`/api/v1/cloud-space/*` 与 `/api/signed/cloud-space/*` 返回 404；`GET /tools` 不含云空间工具；`Read` 读本地图片成功、读 `space:/` 被拒；在临时 HOME 的 `.agents/skills` 新建技能后无需重启即可由 `ListSkills` 发现，选入预设/会话 `spec.Skills` 后即可激活（未选入的 Agent 不自动注入）。
- **前端测试**（`web/` 下 `npm test` / `vitest`）：
  - `SidebarNavBar.test.ts` & `ChatLayout.test.ts`：按 `capabilitiesStore.cloudSpace` 与 `capabilitiesStore.sandboxes.length > 0` 分别显隐云空间与容器导航及侧边栏，禁用视图自动回退 `conversations`；
  - `AgentChatCard` / `ComposerResponder` 测试：有历史分支切换预设或改指令触发非阻塞缓存重建提示，新会话或指令哈希一致时不显示，发送不阻塞。

---

## 14. 分阶段并行实施计划

拆分为 5 个阶段，每个阶段内明确可由不同 swarm worker 并行认领的切片，确保**同阶段切片之间零文件冲突**。

### Phase 0：基础数据层与 L0 契约（可 3 路并行）

| 切片 | 拥有文件（互不重叠） | 交付内容与验收 |
|---|---|---|
| **P0-A：`msg/wire` + `tool` + `toolrt` L0 契约** | `internal/msg/wire/{entry.go,context.go,*_test.go}`、`internal/tool/{traits.go,tool.go,*_test.go}`、`internal/toolrt/{toolrt.go,snapshot.go,*_test.go}` | 新增 `ContextEpoch`/`ContextDelta`/`ToolSnapshot` 及 golden 编码测试；删 `Needs.Files`、`Selective`；新增 `toolrt.SnapshotOf`/`ToolInfoOf` 规范哈希测试；`archtest` 全绿。 |
| **P0-B：`conversation` CAS 表与迁移** | `internal/conversation/data/migrations/{pg,sqlite}/0007_tool_snapshots.sql`、`internal/conversation/{domain,app,data}/*` | 落地 `conv_tool_snapshots` 读写（`ON CONFLICT DO NOTHING` + `Store` 实例不可变缓存）；`ReadMessages` 同快照收集并返回路径上所有 Epoch/Delta 引用的 `Snapshots`；`History` 折叠 `InstructionsHash`；`RekeyImport` 支持 Epoch/Delta + CAS 打包；过 SQLite+PG 矩阵与并发测试。 |
| **P0-C：`files` 云空间 `space_id` + `inbox` 共享快照读** | `internal/files/data/migrations/{pg,sqlite}/0004_space_identity.sql`、`internal/files/{domain,app,data}/*`、`internal/inbox/{app,data}/*` | 落地 `files_spaces` 表与 `Space.SpaceID(ctx, owner)`（PG `ON CONFLICT DO NOTHING` + 不可变缓存）；在 `inbox/{app,data}` 补齐 `Service.ClaimableAt` / `Snapshot.PendingAt` 复用 `store.Snapshot`；过 SQLite+PG 矩阵与并发测试。 |

### Phase 1：`tools` 收敛、前置清理与技能缓存（依赖 Phase 0，可 3 路并行）

| 切片 | 拥有文件（互不重叠） | 交付内容与验收 |
|---|---|---|
| **P1-A：`tools` 彻底收敛与 `Read`/`WebSearch` 清理** | `internal/tools/domain/*`、`internal/tools/app/*`（含 `todo.go`） | 删除 `WorldCaps`/`Assemble`/`AssembleToolSet`/`RequireNeeds`/`Describe`；落地 `Catalog.Select`、`Catalog.Execute` 双门控；`Read` 中立描述 + 拆 `ImageStore`/`CloudReader`（含测试 fake）；`WebSearch` 去启动年月；全包 `-race` 通过。 |
| **P1-B：`agent` 静态化、技能双缓存与 `ListAt`** | `internal/agent/{domain,app,data/sql,data/skilldir,data/userskills,skilltool}/*` | `skilldir` 升级 `(mtime, size)` 实时缓存并持续观察未建目录；`userskills` 升级 `EntryView.Token` 不可变缓存；`skilltool` 静态化（去 `<available_skills>` 与 `Enum`）；`ResolveRunConfig` 停冻 `Skills`/`Presets`；`agent/data/sql` 补 `ListAt(sn store.Snapshot, owner)`；`agent/app` 新增 `LiveCatalog` 供 Reconciler 复用快照查询；全包 `-race` 通过。 |
| **P1-C：`delegatetool` 静态化 + `memory` Epoch 与工具统一** | `internal/run/delegatetool/*`、`internal/memory/{app,data,tool}/*` | `delegatetool.Tool` 移除 `Selective` 与 `Saved agents` 动态后缀；`memory/app.Service` 实现 `inject.EpochContributor`（含测试 fake）、停写 `memory_threads.context` 与 `memory_runs`、`OnRunEnded` 去 `memory_runs` 依赖、支持无云空间 `DedicatedTools` 提示；`memory/tool/run.go` 改为调 `ToolsAllowed` 读 `memory_settings`；更新 `memory` 既有测试；两包 `-race` 通过。 |

### Phase 2：核心引擎（Reconciler + Pure Compiler + 方案 A + Layer-1 Guard，依赖 Phase 1）

| 切片 | 拥有文件 | 交付内容与验收 |
|---|---|---|
| **P2-A：`run/domain/loop` 纯领域引擎** | `internal/run/domain/loop/*` | 删除 `PlanModel.Lead`；实现纯 Go（零 eino）的 `FoldContext`、`NeedsEpoch`/`OpenEpoch`/`PlanDelta`（方案 A + `activeEpoch.SegmentID != currentSegID` 覆盖压缩与压缩分叉 `fork_uncompacted` + 扫描全路径历史 CAS 找回 + `compat_version` + `RebakePolicy`/`NoRebake` + 仅活跃云工具/Read 追踪的 `A->Desktop->B` `space_id` 判定）、`CompileContext`（支持 `Cut` 复用活跃 header、跳过空 `Parts` 的 Epoch 与 Delta）、正交 Layer-1 `CanonicalPrefixHash`/`CheckPrefixDrift`、`WrapSystemReminder`；高覆盖率纯内存单测。 |
| **P2-B：`run/app` & `run/app/loop` 接线与边界合并事务** | `internal/run/app/*.go`、`internal/run/app/loop/*` | 在 `boundary` 接入共享 `db.Read` 快照（`ClaimableAt` + 按需 `ListPresetsAt`）、单一围栏 Reconciler 路径（`OpenStream` 绝不捎带 Epoch，不提前触碰 `EpochContributor`）、`TodoReminder` 原地化（含 `todoChecked` + `TodoFold.Reminder()` 幂等）、`FileNotice` 经 `WrapSystemReminder` 包裹并合并进 `CommitBoundary` 事务；消除 Round 1 前重复 `boundary()` 调用并正确处理 `errToolsChanged` 直接以 `a.nextPlan` 重建 agent；`dispatch.go`/`call.go` 以 `a.activeTraits` 隔离禁用工具并区分 `TextToolDisabled` 与 `TextUnknownTool`；`loop.NewDriver` 默认接线 `NoRebake`；`summarize(cut)` 复用 Pure Compiler 命中旧 Epoch；接入 Layer-1 Prefix Hash 守卫（测试硬断言、生产 warn 日志）；流事件发送 `context_state` (`instructions_hash`)；全包 `-race` 通过。 |

### Phase 3：形态接线、线级守卫与前端（依赖 Phase 2，可 3 路并行）

| 切片 | 拥有文件（互不重叠） | 交付内容与验收 |
|---|---|---|
| **P3-A：`host` / `cmd/desktop` / `cmd/server` 接线** | `internal/host/{domain,httpapi,wire,compat}/*`、`cmd/desktop/*`、`cmd/server/*` | `DisableCloudSpace` 选项与 `Capabilities.CloudSpace`；`cloudspace.Signed` 守卫 `s.Space == nil`；`cmd/desktop` 默认 `DisableCloudSpace: true` + `~/.agents/skills`；`compat/sessions` 与 `conversation/httpapi` 暴露 `instructions_hash`；同步更新 `internal/host/wire/compat_memory_test.go`（去 `memory_runs` 计数断言）；三形态接线与 `archtest` 全绿。 |
| **P3-B：`model/data/protocol` Layer-2 Wire Prefix Guard** | `internal/model/data/protocol/*` | 实现剥离移动 `cache_control` 且按 `(format, origin, inline)` 归组的线级前缀校验；覆盖 Anthropic、Gemini、Chat Completions (`hoistModel`)、OpenRouter 多轮测试。 |
| **P3-C：`web/` 前端能力显隐与缓存重建提示** | `web/src/**` | 拉取 `/capabilities`；`useSidebarCapabilities.ts` / `SidebarNavBar.vue` / `ChatLayout.vue` 按 `cloudSpace` 与 `sandboxes.length > 0` 隐藏云空间/容器页并安全回退；`AgentChatCard.vue` 按 `instructions_hash` 比对展示非阻塞缓存重建提示；补充 Vitest 测试。 |

### Phase 4：全链路验收与门禁（依赖 Phase 3）

- 补全 `internal/e2e/` 端到端用例（多轮前缀稳定、方案 A 跨形态/切模式/切预设、运行中改技能/预设、压缩 Re-bake、崩溃接管、桌面无云空间 + `~/.agents/skills`）；
- 运行全套门禁：`make verify`（带 PG `TEST_DATABASE_DSN`）、`scripts/rollback-check.sh origin/main`、`make -C difftest budget`、`make -C difftest diff`、`web/` 测试与构建；
- 独立需求审查与设计审查，确认无误后合入。

---

## 15. 后续演进：动态工具（`defer_loading` / `tool_search`）与协议能力上报

当前实现采用跨协议通用的**方案 A（Epoch 内单调非收缩工具集）**：首次新增工具追加到 `tools[]` 尾部（触发一次前缀重建），禁用/恢复时保持 `tools[]` 字节不变。之所以本阶段不引入动态工具协议，是因为不同模型与不同 API 协议对动态工具的支持尚未统一，且 Mochy 一个模型可以挂多个渠道并在中途故障切换。

随着新一代模型陆续支持原生动态工具 / 延迟加载，后续可在当前 Epoch + Delta 模型之上平滑演进，**无需推翻日志结构**：

### 15.1 各模型系列与协议现状（2026-11 调研基线）

| 模型系列 | 动态工具机制 | 协议要求与限制 | Mochy 接入前置条件 |
|---|---|---|---|
| **Claude 5.x（含 5.5）** | Anthropic Messages API 原生支持 `defer_loading: true` + `ToolSearch`（`tool_reference`）；此外有第一方实验 beta（如 `mid-conversation-tool-changes` / `inline-tools`） | 仅 Anthropic Messages 协议；第三方中转可能拒绝实验 beta 或过滤 `defer_loading` | `FormatAnthropic` 扩展 `defer_loading` 与实验特性协商，遇 400 拒绝自动锁回退 |
| **OpenAI GPT-5.4 / GPT-6+** | Responses API 原生 `{"type": "tool_search"}` + 函数/命名空间/MCP `defer_loading: true` | **仅限 Responses API**，Chat Completions 不支持 | Responses 行已接入，但不发原生 `tool_search`：工具定义全量下发 |
| **DeepSeek V4.1（含 V4.1-Flash-1017+）** | 支持 `defer_loading: true`（在官方 Anthropic 兼容端点与 Responses 端点可用） | 强校验至少保留 1 个非 deferred 工具（全部 deferred 返回 400）；普通 Chat Completions 中转通常透传失败或忽略 | 同 `FormatAnthropic` / `FormatOpenAIResponses` 接线，并保证至少 1 个常驻非 deferred 工具 |
| **Gemini 3.6+ / Gemini 4** | Interactions API（`v1beta` 预览）提供 `{"type": "tool_search"}` + `defer_loading: true`（支持服务端单轮或客户端执行） | 仅 Interactions API，传统 `generateContent` 不支持 | 后续扩展 Google 协议适配层时对接 |

### 15.2 架构接入方式（能力上报与无损回退）

由于同一逻辑模型可能绑定多条不同协议/上游的渠道，动态工具支持**不能只看模型名，也不是单次前端静态声明**，而是 **`(Format × Family × 渠道运行时拒绝状态)`** 三元组的性质：

1. **协议与家族特性声明**：在 `internal/model/domain/format.go`（`FormatTraits`）和 `family.go` 增加协议/家族级能力位（如 `DeferLoading` / `InlineTools`），由 `model/data/protocol` 在线编码时消费，不写渠道名特判（守红线 12）。
2. **渠道级运行时拒绝回退（沿用 `linkrefused.go` 范式）**：当某条渠道（如未跟进新字段的中转）对 `defer_loading` 或动态工具头返回 HTTP 400 时，在 `model/app` 记录该渠道的粘性拒绝标记并自动退化回方案 A，无需重启也不中断对话。
3. **向上向 `run/app` 汇报能力**：在 `model/app.Bound`（或 `model/domain.ModelCaps`）暴露解析后的有效工具协议能力给 `run/app/loop`，使编译层按当前绑定的渠道能力决定：
   - 不支持动态工具的协议/渠道：沿用现有方案 A（`ContextEpoch.Tools` + `ContextDelta.AddTools` 拼为扁平 `tools[]`）；
   - 支持 `defer_loading` 的协议/渠道：将 `ContextEpoch.Tools` 作为常驻基线，可选地将非常用或半路启用的工具编码为 `defer_loading: true`（或在支持的协议上走内联动态声明），同时保持 `ContextEpoch` / `ContextDelta` 日志格式完全向后兼容。

### 15.3 压缩前工具结果裁剪（零模型调用保对话原文）

当上下文逼近压缩阈值、但主要占用来自早期大型工具输出（如大段 `Read` / `Grep` / `exec_command` 结果）而非用户与助手对话正文时，可在昂贵的 LLM 摘要压缩（开新 `ContextEpoch`）之前增加一层轻量级**零模型调用的工具结果裁剪**作为一级缓冲——用简短占位说明替换最旧一批大型 `RoleTool` 输出正文，完整保留全部用户与助手对话原文及工具调用骨架，延缓甚至避免有损摘要。

该机制接入时需守住四条不变量：

1. **水位线批处理（绝不逐轮滑窗）**：跨过高水位线时一次性裁剪最旧一批大型工具输出，使上下文回落至低水位线，避免每轮递增微调边界造成反复缓存失效。
2. **保护近期工作集与调用配对完整**：保护尾部最近若干轮活跃工具结果不被裁剪；被裁剪条目严格保留 `ToolCall` + `ToolResult` 结构配对（仅将 `ToolResult.Content` 替换为简短占位提示，如 `[tool output pruned; re-run tool if needed]`，绝不制造孤儿 `tool_use`）；同时豁免小体积结果、`<skill_content>` 正文与记忆摘要等高价值指令片段。
3. **显式持久化裁剪边界（崩溃、重启与前缀守卫兼容）**：不改写历史原始 `conv_nodes`，而是将已生效的裁剪边界记入分支日志 / 增量条目，确保后续轮次、崩溃恢复、服务重启与子分支分叉看到的投影前缀完全一致，与第 11 节 Layer-1 `CanonicalPrefixHash` 守卫天然兼容。
4. **净省不足直接退避到常规压缩**：裁剪后若释放的 token 低于最小有效门槛（说明上下文膨胀来自对话原文而非旧工具输出），立即放弃循环裁剪并转入常规 LLM 摘要压缩（开新 `ContextEpoch`），防止反复触发无效裁剪。

---

## 16. 技能渐进加载增强

在 Epoch / Delta 上下文模型之上，为技能目录与 `activate_skill` 增加三项渐进加载能力（0 新增数据库表，全部经 `ContextEpoch` 可选字段保持单发版回滚兼容）：

1. **目录描述限长与变更提示**：
   - 沿用仓库统一的 `4 UTF-8 字节 ≈ 1 token` 估算口径，在 `run/domain/loop` 定义 `MaxSkillDescTokens = 400`（`1600` UTF-8 字节）。
   - `normalizeSkills` 与 `applyContextDelta` 统一按 UTF-8 rune 边界做头部截断并追加 `"…"`（总字节数严格不超过 `1600`），保证 `openEpoch`、`FoldContext` 与 `PlanDelta` 零漂移；目录总预算与半衰期衰减暂不引入。
   - `SkillsUpdated` 增量提示明确提醒模型正文可能已变、如需最新完整指令应重新调用 `activate_skill`。
2. **重复激活去重（三态区分）**：
   - `<skill_content>` 渲染统一归口至 `agent/app.FormatSkillContent`，供 `agent/skilltool.Content` 与 `agent/app.LiveCatalog.LoadSkills` 共用，保证逐字节一致。
   - 在 `run/app/loop/call.go` 结清成功的纯文本 `activate_skill` 结果前，在 `a.mu` 锁内与 `recordLocked` 串行执行 `domain.ElideDuplicateSkill`（同一轮并发调用两次相同技能时，第二次也能看到第一次已提交的结果并去重）；非 `<skill_content>` 正文（如无 FS 环境超 30KB 被 `shape` 裁剪出的 `UnsavedText` 预览）直接原样透传不做去重。对其余结果扫描当前段之后的可见历史（从新到旧）做三态区分：
     1. 已有字节完全一致的 `activate_skill` `ToolResult`（含曾带截断重调用前缀的完整结果）：返回简短的“已加载且未变化”提示；
     2. `ContextEpoch.RecoveredSkills` 中存在未截断且 `ContentHash == wire.SkillContentHash(rendered)` 的恢复条目：返回简短的“本次为新调用，请按上方恢复内容重新执行（含初始化步骤）”覆写提示，解除恢复区块的禁重执约束；
     3. `ContextEpoch.RecoveredSkills` 中该技能被截断且其后未再加载过完整副本：返回完整正文，并附带“前次恢复副本已被压缩截断，以下为完整指令”前缀；
     4. 未在可见历史中出现、被压缩预算省略或磁盘/云端 `SKILL.md` 正文已修改：原样返回最新完整正文。
3. **压缩后已激活技能自动恢复**：
   - `wire.ContextEpoch` 新增精简的可选元数据字段 `RecoveredSkills []RecoveredSkill`（仅存 `Name`、未截断时的 `ContentHash`、`Truncated`，`omitempty` 并经 `wire.SanitizedEntry` 清理 NUL；完整正文与路径仅在渲染后的原生条目 `Text`（旧格式节点为 `Node.Parts`）中冻结一份，避免 Epoch JSON 体积翻倍）。
   - 有压缩段生效、`activate_skill` 活跃、且本轮要开 Epoch 时（不论原因），`boundary` 调用 `domain.CollectCompactedSkillNames` 收集在 `nodes[:segIdx+1]` 中被压掉过的真实非 `Superseded` 成功 `activate_skill` 技能，并按整条只追加路径上最近一次成功调用倒序排序（保留尾部里的重复激活/已去重调用也会刷新其恢复优先级；跨多次压缩仍准确保持真实激活序，不被前次 Epoch 位置倒置），再单次批量调用 `LiveCatalog.LoadSkills`（用户源与全局源各只列举一次）按当前 `Selection.Skills` 白名单读取最新正文——已撤销或已删除的技能绝不复活。读取失败时段内非压缩 rebake 推迟到下一个边界，见 3.3“请求布局”。
   - `domain.PlanRecoveredSkills` 在 `openEpoch` 内执行三步打包：跳过已完整出现在保留尾部 `nodes[start:]` 中的技能；单技能超 `RecoveredSkillMaxTokens = 5000`（`20,000` UTF-8 字节）时按 rune 边界截断并附带调用 `activate_skill` 重载提示与闭合 `</skill_content>` 标签，标记 `Truncated = true`；总预算 `RecoveredSkillsTotalTokens = 25000`（`100,000` UTF-8 字节）内贪心 `continue`（跳过放不下的技能并收集待渲染的省略名单，让更早的较小技能仍可装入）。
   - `renderEpochText` 将本次规划的恢复技能（附“仅作参考、不构成新调用、勿重复已完成的一次性步骤但继续当前请求未完成工作”提示与可选 `Path`）及被省略技能名单渲染在同一个 `<system-reminder>` 块内，经 `WrapSystemReminder` 自动转义正文内嵌的 `<system-reminder>` 标签。
