# 参照：Claude Code 与 Codex 的工具语义

我们的工具层（文件读写、命令执行、重试）尽量对齐 Claude Code 和 Codex 的原版行为，对不上的要写明理由。这里记下对齐时查到的原版事实，供改工具时对照。路径相对仓库根目录。

这些都是外部产品的行为，版本一变就可能不同。每条都写了查的版本。

## Claude Code

### Bash 的超时

- 事实：默认 120000ms，上限 600000ms；实际超时是 `min(传入值 > 0 ? 传入值 : 默认值, 上限)`。超时不杀进程，自动转到后台。
- 后果：照搬成“超时就杀”，长命令的输出会丢，行为也和模型预期的不一样。
- 我们的处理：命令工具采用 Codex unified exec 的 `exec_command` / `write_stdin` 接口，前台等待边界对齐 Claude Code：前台等 `yield_time_ms`（设定默认 120 秒、钳在 250ms–600s，`tools/domain/exec.go` 的 `ExecYield`）后自动转后台；不能转后台的前台上限 10 分钟（`domain.ForegroundLimit`），超时被杀（D-mp35-1）。空 `write_stdin` 轮询命中刚结束且完成通知仍未认领的会话时，直接返回通知正文并在同事务撤回该通知，避免重复投递。
- 适用：Claude Code 2026-10 版。

### Read 的限制

- 事实：不带 limit 且文件大于 256KB 时报错；内容超过 25000 token 截断，并标记为部分内容（isPartialView）。工具描述里写的 2000 行限制，代码里并不执行。上下文压缩后清空已读文件状态，再自动重读最近 5 个文件（每个最多 5000 token，合计 50000）。
- 后果：只看工具描述文案去对齐，会对出一个原版并不存在的 2000 行限制。
- 我们的处理：World 与云空间统一走流式 `ReadPage`，有意不沿用 Claude Code 对大于 256KB 文件无 `limit` 即拒读的门禁——流式读取已在所有后端上把单次输出与内存统一封顶在 120KB、原始扫描封顶在 16MB，超限时直接按整行截断并附带 `PARTIAL view` 警示与续读 `offset`，无需靠拒读来保护上下文或内存。单行超 120KB 报错，仅图片保留 16MB 大小上限，超 16MB 文本只读不签发写见证，详见 `tools/domain/page.go`、`tools/app/fstool/read.go`。
- 适用：Claude Code 2026-10 版（从二进制里导出的字符串核对）。

### Edit 与 Write 的未读文件门禁（preReadGuard）

- 事实：Claude Code `2.1.322` 仅对硬编码的旧模型黑名单（Claude 3.5～4.5）启用 `preReadGuard`；对 Claude 4.6+ 以及所有新模型、第三方模型默认跳过未读文件强制拦截（`guardSkipped = true`）。与此同时，只要该文件最近一次读取是截断的部分视图（`holdsOnlyStartOf` / `isPartialView`），全量覆盖的 `Write` 仍然被拦截（防止把未读到的后半截内容冲掉）并引导改用 `Edit`，而基于精确字符串匹配的 `Edit` 直接放行。
- 后果：继续对新一代模型强制执行“修改已有文件前必须在当前上下文保留 Read（压缩清空后也一律拒写）”，只会制造无谓的 `ErrNotRead` 往返。
- 我们的处理：provider 与工具层只对齐最新一代模型（红线 12），World 与云空间的 `Edit`、`Write` 统一对齐该规则（`tools/domain/witness.go` 的 `EditWitness`、`WriteWitness`）：
  1. 当前上下文尚无该路径的 `FileState`（从未 `Read`，或上下文压缩后记录已清空）时：`Edit` 与 `Write`（不超 `MaxFileBytes` = 16MB 的常规文本文件；图片、UTF-16 与二进制文件仍需先 `Read`）均不再以 `ErrNotRead` 拒绝，而是读取当前内容、版本与换行风格，`Edit` 靠精确唯一匹配 `domain.Replace` 保障定位，两者写回时都用读取到的版本做严格 CAS（`execenv.IfVersion(v)` / `v.Token`）挡住并发写，并返回新的 `*tool.FileState` 基线（此前无旧基线时不附带外部修改提示）。同时 `Write` 与 `Edit` 一样声明为非幂等（`Idempotent: No`），避免落盘成功但结果未记录就崩溃时，接管进程以最新磁盘版本重放覆盖崩溃后的外部修改。
  2. 最新 `FileState` 为 `Truncated == true` 时：`Write` 继续以 `ErrTruncatedRead` 拒绝，`Edit` 放行并沿用该基线版本检测外部变更。
  3. 最新 `FileState` 为 `Invalid == true`（上次写操作返回 `NotConfirmedError`，落盘状态未知，或文件刚被 `Delete`）时：`Write` 与 `Edit` 继续拒绝，直到模型用 `Read` 重新确认。
  4. 上下文已有有效基线 `w` 且磁盘版本已变（`w.Version != v`）时：`Write` 继续以 `ErrModifiedSinceRead` 拒绝，`Edit` 在 `old_string` 仍匹配时继续附带 `ChangedNotice` 展示外部变更。`Delete` 仍走完整 `Witness`，必须持有有效读/写基线。
- 适用：Claude Code 2.1.322，本机二进制与实测日志核对。

### max_tokens

- 事实：每次请求都发 max_tokens：按内置模型表取默认值和上限（未知模型 32k/128k）；可以被远程配置、网关 `/v1/models` 返回的 max_tokens（≥ 4096）、环境变量 `CLAUDE_CODE_MAX_OUTPUT_TOKENS`（不超过上限）覆盖。`stop_reason=max_tokens` 时不提高上限，而是注入 “Output token limit hit. Resume directly…” 让模型接着写，最多 3 次。遇到 “input length and max_tokens exceed context limit” 的 400 时，把 max_tokens 设成 `上限 − 输入 − 1000` 重试，小于 3000 就报错。自动压缩预留 `min(最大输出, 20000)`。
- 后果：适配 Anthropic 协议时，max_tokens 的取值和超窗口处理可以直接参照这一套。
- 我们的处理：Anthropic 格式已基于官方 `anthropic-sdk-go` 落地在 `model/data/protocol/anthropic/claude.go`：`claudeDefaultMaxOutput` 默认请求 128k（若目录记录了更小的 `max_output` 则向下钳位），`claudeFit` 解析超窗口 400 并返回 `app.OutputTooLong`，`model/app/fitoutput.go` 按 `window - input - 1000`（下限 `claudeMinOutput = 3000`）缩小预算重试一次，不足则按上下文超长处理；细节见 [model-protocols.md](model-protocols.md) 的“max_tokens 必填”。
- 适用：Claude Code 2.1.283。

### 重试参数

- 事实：默认重试 10 次（`CLAUDE_CODE_MAX_RETRIES`，最多 15）；延迟 `min(32s, 500ms × 2^(n−1))`，再加最多 25% 抖动，有 `Retry-After` 时取两者中较大的，合计约 2.5 分钟。
- 后果：作为“一轮里重试多少次、等多久”的参照。
- 我们的处理：参照值，具体策略见 `model/app/`。
- 适用：Claude Code 2.1.296。

### send now 的语义

- 事实：用户点 send now 时，正在跑的前台工具转到后台继续跑（不杀），新消息立刻进入当前轮，工具跑完再通知。只有 Esc 才是打断并立即发送。
- 后果：做“执行中插话”时，插话不等于打断。
- 我们的处理：参照值。
- 适用：2026-09 实测。

### 向运行中的子 agent 发消息

- 事实：SendMessage 对运行中 agent 入队后立即返回 `success: true`，不等待处理结果。提示为 “Message queued for delivery to {agentName} at its next tool round.”；非 diskless 环境还提示先结束会自动续跑并再次通知，应等通知后再决定是否重发。
- 我们的处理：`Agent(session_id)` 忙时同样立即返回排队回执，采用相同的投递与防重复发送提示；`session_id`、`item_id` 保留本系统格式，结果继续走已有回报路径。见[子代理输入](../subagent-input.md)。
- 适用：Claude Code 2.1.322，本机分发包内 SendMessage 的运行中分支核对。

### Monitor 与定时任务

- 事实：Monitor 跑一个常驻脚本，stdout 每一行是一个事件，`timeout_ms` 必填、最长 30 分钟，到期通知后要重挂；用 `TaskStop` 停。`CronCreate` 带 `prompt`、`recurring`，`CronList` 列出。Monitor 本身没有 `prompt`，因为它的意图还在当前上下文里。
- 后果：照搬 `timeout_ms` 会让模型按习惯传 300000，Monitor 5 分钟就结束，还会诱导它反复重挂。
- 我们的处理：定时、检查命令统一成一个 `Monitor`（`internal/monitor/`，方案见 [Monitor](../monitor.md) 与 [Monitor 事件源](../monitor-sources.md)）：服务端按 `interval_ms`、`at` 或按用户 IANA 时区读墙钟的 `cron` 表达式（`monitor/domain/cron.go`、`monitor/domain/wallclock.go`）每拍跑一次命令，命令必须自己退出，这一拍的全部输出就是事件，空输出就是没事；照搬 `description`、`command`、`TaskStop`，从 `CronCreate` 取 `prompt`、`recurring`；生命周期用可选的 `expires_in_ms`（默认 7 天，最长 30 天，到期不通知）代替 `timeout_ms`；`MonitorList` 对应 `CronList`。只带 `command`、不带时间时是进程流（`monitor/domain/stream.go`、`monitor/app/stream.go`），对应 Claude Code 的常驻脚本：每个非空行是事件，按模型的消化速度合批投递（一条没认领时攒着），令牌桶只截断不停止、保留最新的行，stdout 和 stderr 合并；不过期，除非给了 `expires_in_ms`；被跳过的行和长行全文用 `MonitorOutput` 按字节偏移读，不给输出文件路径（[Monitor](../monitor.md) 4.10）。目前暂未接入 webhook/`ws` 事件源。
- 适用：Claude Code 2026-12 版。

## Codex

### 搜索来源引用

- 事实：搜索工具提示词要求用描述性标题的 Markdown 链接引用来源，放在相关句子或段落末尾、标点之后，直接链接支持论述的页面，不在文末集中列来源。
- 我们的处理：WebSearch 的工具描述沿用这段引用规则，仅给标题加 short、删掉不适用的内部引用 ID 说明；结果不再追加引用提醒。桌面、单机和多实例共用。
- 适用：codex-rs `6ae8b8aa7c`，`ext/web-search/web_run_description.md` 的 Citations 段，由 `src/tool.rs` 放入工具 description。

### 重试参数

- 事实：`stream_max_retries` 默认 5，request 重试 4 次；退避从 200ms 起翻倍，±10% 抖动，合计约 6 秒。连接失败（ConnectionFailed）可以开无限重试，从 5 秒起，上限 60 秒。
- 后果：和 Claude Code 的 2.5 分钟差别很大，选参照时要说明取的是哪一家。
- 我们的处理：参照值。
- 适用：codex-rs main，2026-10。

### steer 的语义

- 事实：用户在执行中插话（steer）时，工具照常跑完，插话在下一次模型请求之前取出；`wait_agent` 例外，会被提前唤醒。
- 后果：同上，插话不打断工具。
- 我们的处理：参照值。
- 适用：codex-rs，2026-09。

### exec_command（unified exec）

- 事实：`tty` 默认 false，走 pipe，stdin 是 null；非 tty 时写 stdin 只有 `\u0003` 会转成 SIGINT。yield 默认 10000ms（范围 250–30000，Windows 下限 2 秒）。会话上限 64 个，按 LRU 淘汰，最近 8 个受保护。默认 shell 取用户的 `pw_shell`，不支持 fish。Windows 上默认关闭 unified exec。
- 后果：对齐命令工具时的参照。
- 我们的处理：参照值，命令工具在 `tools/app/`。
- 适用：codex-rs，2026-10 本地源码。

### write_stdin

- 事实：`session_id` 是整数；`chars` 默认空，表示只轮询；写入时 `yield_time_ms` 默认 250、上限 30000，空轮询夹在 5000–300000 之间；`max_output_tokens` 默认 10000。对非 tty 会话写入报 StdinClosed，唯独 `\u0003` 走中断。轮询看到进程退出后，要抑制重复的完成通知。
- 后果：同上。
- 我们的处理：参照值。
- 适用：codex rust-v0.157.1 源码。

## 会话工具

`SendMessage(to, message, summary?)` 参考 Claude Code 的点对点发送。`to` 为真实 session_id。参考 Codex 的 `ListSessions(mode?, limit?, cursor?)` 默认给出全部置顶和最近 10 个其他会话，history 模式按活动时间向前翻页。`ReadSession(session_id, cursor?, turnLimit?, includeOutputs?, maxOutputCharsPerItem?)` 默认最近 1 轮，工具输出默认关闭，每项输出或参数预览默认最多 2000 字符。

## 工具组与别名（`tool.Group*`）

- 规则定义在 `tool/groups.go`：`GroupSkills`（`"skills"`）由选中至少一个技能自动启用，不作为界面开关组；`GroupDelegation`（`"delegation"`）展开时隐含 `GroupSessions`（`"sessions"`），而单独选 `"sessions"` 只给只读会话查询（`ListSessions`、`ReadSession`）而不开委派。
- `GroupAliases` 把旧别名展开为原生组：`runner` → `fs`、`shell`、`todo`，`agent` → `delegation`、`sessions`，`memories` → 空（原专用记忆工具已由统一文件工具取代）。`ExpandGroups` 做去重展开；`SwitchableGroups` 按最宽别名收敛出界面可选组，并排除 `GroupSkills` 与客户端强制组。
- `tools/domain/cloud.go` 的 `GroupS3`（`"s3"`）作为兼容别名保留，仅在部署启用云空间时选入统一 `fs` 工具集里可访问 `space:/` 的子集（`tools/app/catalog.go`）。

## 同轮并发与写串行屏障

- 事实：Claude Code 按工具声明的并发安全属性把单轮多工具调用划分为连续的并发只读段与独占串行写屏障，确保前序写入落盘并刷新读见证后再执行后续读写或命令。
- 我们的处理：在 `tool.Traits` 中显式声明 `ConcurrentSafe`（注册时必须填 `Yes` 或 `No`，漏填的工具注册失败）：`Read`、`Glob`、`Grep` 等允许并发，`Write`、`Edit`、`Delete` 等严格按调用顺序串行。同一轮里两次写同一个文件因此总是一前一后：后一次拿到的读见证已经包含前一次的写入，文件工具不再另记同轮兄弟调用的写入。`Agent`/`SendMessage` 的 `Intent` 阶段可并发，进入 `park()` 前按 `(Pos.Round, Pos.Index)` 排序保证确定准入顺序。`send-now` 关闭批次级通道后，后续段的可转后台调用立即提交回执并在后台并发运行。
