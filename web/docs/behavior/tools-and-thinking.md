# 工具卡与思考过程

本篇管：工具卡怎么判断状态和失败、什么时候展开收起、怎么读工具结果、子 Agent 卡和后台任务卡、思考过程的标题、系统注入消息的提示药丸。工具卡在一条流里何时出现、何时收尾由排队器决定，见 [streaming.md](streaming.md)；停止时的"已中止"见 [../design/run-stop.md](../design/run-stop.md)；动效编排（运行灯呼吸、+N/−N 翻牌、壳宽度）见 [../motion.md](../motion.md)。

## 依赖的后端行为

出处是旧后端仓库的前端契约文档（第 7.4、7.5、10.1、14 节）。

- `TOOL_CALL_END` 只表示参数流完，执行完看 `TOOL_CALL_RESULT`。
- 工具失败是 `TOOL_CALL_RESULT` 带 `{"error":"..."}` 结果，不是 `error` 状态；被停止打断的调用没有结果。
- 直播的 `CUSTOM tool_result_metadata` 和历史里工具结果消息的 `extra._display` 子键相同，前端两边用同一套解析。
- profile 3 把资料和结果合成一帧时，`TOOL_CALL_RESULT` 的 `metadata["mochy.display"]` 与历史的 `display` 同形，图片是内容里的 image 分片；三处来源共用 `displayMeta` 一个解析函数（`src/features/chat/mappers/displayMetadata.ts`）。
- `CUSTOM tool_progress` 只在直播里有；`round` 是子 Agent 正在跑的第几轮。
- 命令类工具（`exec_command`、`write_stdin`、会话的 `TaskStop`）结果的头几行格式是契约，前端逐字匹配。
- `Grep` 的结果是文本，三种模式各有固定的头尾句子（`internal/tools/domain/grep_text.go` 的 `GrepText`），创建了沙箱的那次结尾再加一行说明（`envnote.go` 的 `CreatedNote`），前端逐字匹配。
- 只有挂载审批会把 `use_environment` 的结果换成纯文本（拒绝或超时的说明）；它自己的结果是 JSON 或 `{error}`。
- `CUSTOM reasoning_duration` 与历史的 `extra._reasoning_ms` 是同一个值；测不出时长时两边都没有。
- 后台任务列表 `GET /sessions/{id}/tasks` 只在这棵树的 activity `version` 变化等事件后才重读；子 Agent 的步数也靠父树 `version` 推进。

## 1. 状态与失败

### 判断工具失败用 `getToolCallFailure`，不只看 `status === 'error'`

先看调用自身的 `error`，否则解析 `{error}` 结果。单卡和文件组的表头状态灯遇到 `getToolCallFailure`（或后台任务失败）且当前不在运行/等待中时，统一亮红灯（`失败`）；命令非零退出码不算工具失败，表头仍亮绿灯。所有工具卡（友好单卡、未识别原始单卡，以及友好或降级原始的文件组）都在表头之下、`.tool-details` 之外统一挂一个 `ToolCallFailureBar`（`role="alert"`），收起时为单行截断错误条，展开后原地切换为完整换行错误框（收起动画无重影、DOM 始终最多一个 `role="alert"`）；没有正文详情的纯错误友好卡不挂载空的 `.tool-details`，表头 `aria-controls` 直接指向错误条。带失败信息或转存元数据的卡片总是可展开。超长输出转存提示（`ToolOutputNotice`）放在展开区 `.tool-details` 内（单卡与文件组一致），表头仅在收起态以轻量标签（`已转存` / `转存失败`）交代状态，展开后隐藏以避免重复。命令卡也显示这个错误框，不把它当成 stderr 豁免掉。

- 为什么：生产里流处理和历史映射都把收到结果的调用置为 `done`，只认 `error` 状态的失败展示和红灯永远不会触发；收起时保留一行错误摘要让失败原因一眼可读，点开后看完整错误与详情且不重复渲染。
- 代码：`src/components/chat/toolCall/toolCallFriendly.ts` 的 `getToolCallFailure`；`src/features/chat/utils/toolCallDisplayStatus.ts` 的 `toolCallIndicatorStatus`、`toolUnexecutedLabel`；`src/components/chat/toolCall/toolFailure/ToolCallFailureBar.vue`；`src/components/chat/toolCall/ToolCallBubble.vue`；`src/components/chat/toolCall/ToolCallFileGroupBubble.vue`
- 测试：`src/components/chat/toolCall/ToolCallGroupBubble.error.test.ts`；`src/components/chat/toolCall/ToolCallBubble.cloudTree.test.ts`；`src/components/chat/toolCall/ToolCallBubble.disclosure.test.ts`

### 判定里用 `settled` 的工具，失败时保留自己的卡片：显示输入，不报空结果

这些工具是 Read、Grep、WebFetch、WebSearch，以及环境、云端文件对象、云端目录、Skill 和 TaskStop。结果是 `{error}` 时，卡片照常显示它的输入（文件、搜索词、网址、目标环境），失败文字只在错误框里出现一次；Grep 不写"找到 0 个文件"之类的空结果摘要。只有结果既不是这个工具自己的格式、也不是 `{error}` 时才走原始视图。挂载审批用文本回答的 `use_environment` 同样保留卡片，审批的结论由审批区显示。Glob、目录列表和云端同步还没有按这条处理。

- 为什么：线上 WebFetch、WebSearch 的抓取和搜索失败、审批超时的环境切换都掉成了原始 JSON 或原始文本。
- 代码：`src/components/chat/toolCall/toolCallFriendly.ts` 的 `buildFriendlyToolView`（`settled`、`gated`）；`src/components/chat/toolCall/ToolCallGrepView.vue` 的 `resultSummary`
- 测试：`src/components/chat/toolCall/ToolCallBubble.results.test.ts`「reports a failed Grep once, without an empty result」「keeps a switch whose mount approval timed out as the switch」；`src/components/chat/toolCall/toolCallFriendly.web.test.ts`「keeps the card of a failed fetch and reports the failure」

### 参数流完、结果没到时显示运行中；没有结果且整棵树上没有运行在跑时显示"已中止"

`TOOL_CALL_END` 后调用标记 `awaitingResult`，显示状态仍是运行中；结果先于 END 到达也各自独立完成。有待答提问时状态灯显示"等待你回应"，行为（光标、输出放出）仍按显示状态走。"已中止"看的是这棵会话树上有没有活跃运行，另一条分支在跑也算在跑；已经失败的调用不再叠加"已中止"。

- 为什么：停止是用户操作，被打断的调用要中性地说明"做了一半"，规则见 [../design/run-stop.md](../design/run-stop.md)。
- 代码：`src/features/chat/utils/toolCallDisplayStatus.ts` 的 `toolCallDisplayStatus`；`src/components/chat/toolCall/useToolAborted.ts` 的 `useToolAborted`
- 测试：`src/features/chat/composables/agUiStreamHandler.test.ts`「keeps waiting tools running visually and completes each result independently, including result-before-END」；`src/components/chat/ChatCard.continue.test.ts`「另一个分支在跑时仍算运行中，不显示“已中止”」

## 2. 展开与收起

### 自动展开只管正在流的末尾；读者手动重开后，自动逻辑不再改它；历史卡片的操作放在头部

自动展开中的卡片不响应切换；自动收起之后读者可以重开，重开的状态在行被虚拟化卸载再挂载后仍保留。卡片入场动画落定前不自动展开。打开历史时所有行直接出现、全部收起，所以需要在历史里点的操作（如"打开子会话"，`data-open-subagent`）放在卡片头部，不放进详情。

- 为什么：同一表面上入场和展开两个动作叠加会冲突；读者的选择优先于自动编排；收起时详情不可达。
- 代码：`src/components/chat/toolCall/useToolAutoDisclosure.ts` 的 `useToolAutoDisclosure`；`ToolCallBubble.vue` 的 `openAgentChild`
- 测试：`src/components/chat/ChatCard.autoTools.test.ts`「keeps a reader-reopened tool open through later automatic folds」「shows opened history at once: every row, nothing open」

### 文件工具的展开面板和悬停浮框是同一套组件；面板开着时不弹浮框

Edit 先按行裁剪首尾相同的上下文行、各保留一行中性上下文再渲染红绿 diff（1–4 行成对改动叠一层行内字符高亮，超过 4 行单按钮折叠，支持多块同步弹簧），Read/Write 显示带行号的行。两处都用 `ToolCallEditDiff.vue` 和 `ToolCallFileLines.vue`，改展示就改这两个组件；悬停浮框里的 Edit 保持不折叠，内联面板超长时默认折叠。`Write` 折叠预览贴底显示（`ToolInnerFold` `pin="bottom"`、顶部渐隐遮罩）以持续露出正在写入的末尾；工具卡片头部与各视图的流式参数统一共用聊天流的临界阻尼弹簧打字机追随与 180ms 行内渐显（`useToolStreamText`、`ToolStreamText`）。面板开着（自动展开或读者重开）时浮框禁用，收起后恢复；历史里悬停照常有浮框。

- 代码：`ToolCallBubble.vue` 的 `fileDetailsOpen`（传给 `:preview-disabled`）；`src/components/chat/toolCall/editDiff/editDiff.ts`；`src/components/chat/toolCall/useToolCallFloatingPreview.ts` 的 `disabled` 选项
- 测试：`src/components/chat/toolCall/ToolCallFilePreviewGate.test.ts`「shows no preview for a file streaming open, and shows it once the file folds」「shows no preview while the reader has the folded group reopened」；`src/components/chat/toolCall/editDiff/editDiff.test.ts`、`ToolCallEditDiff.test.ts`

### 内层折叠：外层只会折起内层，永远不会展开它

工具卡详情里的长内容（Read/Write/Edit 文件面板、Glob/Grep 结果、WebSearch 结果、exec_command 命令与输出、write_stdin 输入与输出、无摘要 SendMessage 正文，以及未知工具正文、Agent 任务说明/结果、有摘要 SendMessage 正文）默认按“次要长内容”偏好折叠（Agent 任务说明/结果与有摘要 SendMessage 始终默认折叠）。外层随流自动展开或读者重开外层时，不会展开内层；外层下一次重新打开之前，把内层复位回折叠（偏好为“始终展开”时，读者手动折上的块也不会被外层重开再次展开）。行在虚拟列表卸载重挂期间不算重新打开，读者的选择保留（含 Agent 两处折叠）；文件组内每个文件各自保留独立状态。分享导出时，通过 `ToolInnerFold` 管理的内层折叠全部展开并隐藏开关。

- 为什么：外层随流自动展开时若把几十行文件/搜索内容全摊开会瞬间冲走视野；外层收起再重开时复位避免陈旧展开状态残留。
- 代码：`src/components/chat/toolCall/useToolAutoDisclosure.ts` 的 `useInnerFold`、`provideToolInnerFoldExpand`、`useToolInnerFoldForceOpen`；`src/components/chat/toolCall/toolFold/ToolInnerFold.vue`；`src/components/chat/toolCall/ToolCallFileDetails.vue`
- 测试：`src/components/chat/ChatCard.autoTools.test.ts`；`src/components/chat/toolCall/toolFold/ToolInnerFold.test.ts`；`src/components/chat/toolCall/ToolCallBubble.retained.test.ts`；`src/components/chat/ChatCard.share.test.ts`

### 工具原文查看器：去掉卡片上的 `</>`，改由消息菜单在工作区打开

卡片和文件组表头不再放置 `</>` 切换按钮，也不在卡内原地切到有损的原始视图（认不出的工具和含未识别成员的组正文仍照旧用 `ToolCallRawView`）。读者在消息右键/长按/键盘菜单选“工具原文”，在工作区（桌面第三栏，手机全屏层）打开忠实排版面板：按点取最近的 `[data-tool-ids]`（单卡、组内文件行或整组），无按点时取气泡内全部调用；多调用用标签条切换，持有的 `ToolCallState` 原地跟随流式增长且不自动跳滚。屏幕上显示的字都是原文里的字（仅规范转义的多行 JSON 字符串展开成解码代码块，逆变换为 `JSON.stringify`），不可见字符以 CSS 生成内容标记，不参与复制，每块右上角“复制”写入精确原文。

- 代码：`src/components/tool-source/sourceLayout.ts`、`ToolSourcePane.vue`、`ToolSourceCall.vue`、`ToolSourceText.vue`、`ToolSourceLegend.vue`；`src/features/chat/stores/toolSourceStore.ts`
- 测试：`src/components/tool-source/sourceLayout.test.ts`、`ToolSourcePane.test.ts`；`src/components/chat/ChatCard.messageMenu.test.ts`

### 工具还在排队时，等待三点一直撑到第一个工具出现，由同一个壳形变过去

`isWaitingForFirstToken` 把"工具调用比已显示的多"（`toolsQueued`）也算作在等，三点不提前卸载。

- 为什么：并行工具在轮末一起结束、却还排在思考打字机后面时，三点壳先被卸载，新壳挂载后形变不拥有它的宽度弹簧，宽度被钉成三点的窄宽、永久残留。壳宽度的 owner 规则见 [../motion.md](../motion.md) 第 3 节 `sharedSpring.ts`。
- 代码：`src/components/chat/MessageBubble.vue` 的 `toolsQueued`、`isWaitingForFirstToken`；`src/components/chat/messageBubble/useAssistantHandoff.ts`（`takeOver`）
- 测试：`src/components/chat/MessageBubble.layout.test.ts`「a waiting reply whose first output is a tool card keeps its surface: the dots become the card」

## 3. 读工具结果

### 按工具名挑卡片：名字去空白、转小写后查表；认不出的走原始视图

环境 id 以 `m-` 开头的是用户电脑，否则是容器；结果没回来时就靠这个前缀区分。`tool_progress` 只更新还没结果的调用，转到后台后此前的传输进度不再显示。读图片的 Read 在卡片里显示缩略图（收起时也显示），没有悬停行预览。

- 代码：`toolCallFriendly.ts` 的 `normalizeToolName`、`MACHINE_ID_PREFIX`；`agUiStreamHandler.ts`（`tool_progress` 分支）
- 测试：`src/components/chat/toolCall/toolCallFriendly.environment.test.ts`「tells a machine target from its id while the switch is pending」；`agUiStreamHandler.test.ts`「ignores progress that arrives after the result」

### 结果整体按 JSON 解析，不是 JSON 就是工具的文本

参数是一段段流进来的，用 partial-json 补全括号；结果和溢出预览都是一次到齐的（预览是首尾拼起来的文本），整段能解析成 JSON 才当 JSON，否则原样当文本。

- 为什么：partial-json 会把以 `[Skip to content](…)` 开头的网页正文读成 `[]`、把以 `42-` 开头的搜索行读成 `42`，这些卡片都掉成了原始视图。
- 代码：`src/components/chat/toolCall/toolCallFormat.ts` 的 `parseToolArgs`、`parseToolResult`、`parseToolCallPayload`；`ToolCallBubble.vue` 解析 `toolOutput.preview` 处
- 测试：`src/components/chat/toolCall/toolCallFormat.test.ts`「keeps text that starts like JSON as text」；`ToolCallBubble.results.test.ts`「shows a saved page from its preview when that starts with a link」

### Grep 结果按服务端的文本格式逐模式解析，认不出的走原始视图

服务端只回文本，模式取调用参数里的 `output_mode`。files：`No files found`，或 `Found N file(s)`（可带分页说明）加每行一个路径。content：匹配行或 `No matches found.`，后面可有 `[Showing results with pagination = …]`；每行都带位置，`文件:行号:文字` 是匹配、`文件-行号-文字` 是上下文，`--` 分组；只搜一个文件时行里没有文件名（`行号:文字`、`行号-文字`），文件取调用参数里的 `path`；有一行没有位置就不算这个格式。count：`路径:次数` 行或 `No matches found.`，后面一行 `Found T total occurrence(s) across F file(s).`。超出大小上限时结尾多一段截断说明；这次搜索顺带创建了沙箱时，最后再多一行 `Environment auto-created: …`。结果太长存盘后，卡片读的是预览：开头和结尾中间隔一行 `…N bytes omitted…`，结尾的第一行可能从半行开始，这半行不算。分页、截断、创建沙箱和省略的说明都不算匹配。这几句英文是和后端的文本契约，两边要一起改。

- 代码：`src/components/chat/toolCall/grepTool/grepToolView.ts` 的 `parseGrepResult`、`buildGrepView`
- 测试：`src/components/chat/toolCall/grepTool/grepToolView.test.ts`

### WebSearch 的回答里没有 `Links:` 行就是没有结果；超过 4 条可展开看全部

现在的回答没有结果时写 `No links found.`；更早的回答只是不写 `Links:` 行。两种都显示"没有找到结果"。客户端拿到超过 4 条结果时，默认折到 4 条加第 5 条上半截（静止折叠时只挂前 5 条，避免提前请求其余站点图标），摘要照旧显示 `· +M`；点列表下方“展开 / 收起”查看全部结果，展开后 `· +M` 随未完整显示条数归零消失。

- 代码：`src/components/chat/toolCall/toolCallFriendly.ts` 的 `resultHasNoWebSearchResults`；`src/components/chat/toolCall/ToolCallWebSearchView.vue`
- 测试：`src/components/chat/toolCall/toolCallFriendly.web.test.ts`「reads an answer without a Links line as no results」；`src/components/chat/toolCall/toolFold/ToolInnerFold.test.ts`

### 会话工具用紧凑列表、角色图标和消息摘要展示详情

`ListSessions` 的会话名左对齐，置顶图钉静态显示在行右侧。`ReadSession` 的助手和用户摘录分别用 Agent、用户图标加冒号标记。`SendMessage` 的目标前加 `@`；没有摘要（含纯空白）时隐藏摘要行、直接显示正文（超过 3 行或 300 字时走内层折叠，可手动展开），有摘要时正文默认折叠，可手动展开。摘要和正文原文不截断。

- 代码：`src/components/chat/toolCall/sessionTools/ToolCallSessionDetails.vue`、`sessionToolView.ts`
- 测试：`src/components/chat/toolCall/sessionTools/ToolCallSessionDetails.test.ts`、`ToolCallSessionView.test.ts`

### Monitor 工具卡：头部写说明和节拍，详情写任务、命令和时间；停止沿用 TaskStop 卡

`Monitor` 卡头写"创建 Monitor"、说明和节拍（"每 10 分钟"，只触发一次时加"· 一次"；定时型写"定时 12月5日 09:00"；日期用汉字写，因为界面字体里空格太窄，"12-05 09:00"两串数字会粘在一起），详情写任务、检查命令（长的走内层折叠）、首次检查（定时型写"定时"）和到期时间。`MonitorList` 卡头写"查看 Monitor"和个数，详情每个 Monitor 一行：说明、状态（运行中或结束原因）、已触发次数、最后一次错误。调用失败或结果是 `{error}` 时保留卡片，卡头不写节拍（没有建成）；结果没有 `task_id` 或 `monitors` 时走原始视图。展开收起和其他工具卡一样（第 2 节）：流式时跟随"自动展开工具"偏好。`TaskStop` 停 Monitor 时结果是 `{id, tool: "Monitor", status}`，和停后台任务是同一张卡：`cancelled` 写"Monitor · 已取消"，别的状态说明它早已结束，写"Monitor · 已结束（失败）"这样，免得结束原因读成停止失败。

- 代码：`src/components/chat/toolCall/monitorTools/monitorToolView.ts`、`ToolCallMonitorDetails.vue`
- 测试：`src/components/chat/toolCall/monitorTools/monitorToolView.test.ts`、`ToolCallMonitorView.test.ts`；`src/components/chat/toolCall/toolCallFriendly.taskStop.test.ts`「shows a stopped monitor on the same card」

### 命令结果按固定头部逐字解析，不符合格式的整段当输出显示

头部是：可选的说明行，`Wall time`，退出码行或"仍在运行"行，可选的 `Original token count`，可选的"全文已保存到某路径"或"全文没能保存"，然后 `Output:`。只认结果开头的那一段，输出里长得像的行不算。这几句英文是和后端的文本契约，两边要一起改。

- 代码：`toolCallFriendly.ts` 的 `EXEC_RESULT_HEADER`、`parseExecResult`、`resultAsExec`
- 测试：`toolCallFriendly.exec.test.ts`「takes the header from the result, not from look-alike lines in the output」「shows an error text that is not in the layout as plain output」

## 4. 子 Agent 与后台任务

### 子 Agent 卡区分启动与发消息，只在同一棵树里找子会话；表头显示"第 N+1 步"

`Agent` 调用有非空 `session_id` 时显示“发消息”，否则显示“子 Agent”；对应的输入折叠项分别是“消息内容”和“任务说明”。状态和失败原因属于这次调用，不代表目标子会话所有运行的结果。先看调用续接的子会话；否则在列表里找 `origin.spawned_by_tool_call_id` 等于这个调用、且 `origin.parent_tree_id` 等于当前树的条目。子会话还没出现时不给"打开"。子会话页顶部的父链接只认父分支，不指向同树兄弟。运行中表头写"第 N+1 步"：前台时 N 是 `tool_progress.round`，转到后台后是任务的 `rounds`；结束后只有非正常结束（步数上限、已取消、出错）写结尾标签。"轮"指一次 run，"步"指一次模型调用。

- 为什么：模型给的调用 id 只在一次回复内唯一；从子枝反查，转到后台时子枝还没建好的调用之后也能找到它。
- 代码：`src/components/chat/conversationListDisplay.ts` 的 `subagentBranchId`；`ToolCallBubble.vue` 的 `agentChild`、`headerAgentRound`
- 测试：`src/components/chat/conversationListDisplay.test.ts`「matches the call only within the conversation it was made in」；`src/components/chat/toolCall/ToolCallBubble.background.test.ts`「counts a backgrounded sub-agent's steps from its task as the list refreshes」

### 后台任务卡读任务的真实状态，不看完成通知有没有送达

任务 id 优先取工具结果的 `background_task` 元信息，旧数据才解析回执里的 JSON。拿到 id 后去会话的任务列表里找状态；列表里还没有时当作仍在运行。失败任务的 `failure_reason` 随列表返回，卡片直接显示这次任务的失败原因，启动回执只表示受理。旧记录没有原因时不猜测。任务列表读失败 3 秒后重试。卡片保留工具自己的视图和输入，不显示任务 id 和回执；停止按钮在表头，停止请求发出后显示"停止中"、不给第二次。

- 为什么：完成通知要等下一次模型调用前才送达，比真实完成晚几秒，以它为准卡片和对话会互相矛盾。
- 代码：`src/features/chat/composables/backgroundTasks.ts` 的 `backgroundTaskId`、`useBackgroundTask`、`useBackgroundTasks`；`ToolCallBubble.vue` 的 `headerStatus`
- 测试：`src/features/chat/composables/backgroundTasks.test.ts`「associates plain-text receipts through metadata and prioritizes it over legacy text」；`ToolCallBubble.background.test.ts`「shows a requested stop as stopping, with no second stop」

## 5. 思考过程

### 思考折叠行写"思考 N 秒"，没有记录写"思考过程"；时长跟着思考所在的行走

不足 60 秒写"思考 N 秒"（四舍五入，不足 1 秒按 1 秒），否则"思考 M 分 S 秒"；没有时长（旧消息、测不出时长的思考）写"思考过程"。默认样式下思考进行中没有这一行；打开"带标题"偏好时进行中写"思考中"、不跳秒。读者在思考结束前展开过的，结束后不自动折叠。一轮先出工具、后出正文时，思考从第一个工具行挪到正文行，`reasoningMs` 一起挪；`reasoning_duration` 只落到带思考内容的那条消息上。

- 代码：`src/components/chat/messageBubble/reasoningLabel.ts` 的 `reasoningLabel`；`agUiStreamHandler.ts`（`reasoning_duration` 分支）
- 测试：`src/components/chat/MessageBubble.retained.test.ts`「shows the recorded time once folded, and 思考过程 without one」；`agUiStreamHandler.test.ts`「moves with the thought when the round's text arrives after its tool call」

### 只有紧挨着的助手气泡以工具续接时才用窄间距，中间隔着任何元素都用正常间距

只有上一行以助手气泡结尾、且紧邻的下一行直接以工具气泡开头时才用窄间距（4px）；中间插着系统提示药丸（Monitor、后台任务、技能更新等隐藏通知，即便 `continuesRun` 也不跳过）、时间分隔、压缩分隔线、新发言者/新 run/已中断边界、思考过程、故障/重试提示行或末尾图片（含 Markdown 顶层附件图片）时，一律用正常间距（8px），避免上下间距长短不一。间距数值见 [../design-system.md](../design-system.md)。

- 代码：`src/features/chat/utils/conversationLabels.ts` 的 `isTightlyFollowedByTool`；`src/features/chat/composables/runTroubleState.ts` 的 `shownTroubleOf`；`ChatCard.vue` 的 `followedByTool` / `shareFollowedByTool`
- 测试：`src/features/chat/utils/conversationLabels.test.ts`「tight tool bubble spacing」；`src/components/chat/ChatCard.rowSkip.test.ts`「only a round opening on its tools sits close under the row above, not one that thinks first」「keeps full spacing when a monitor notice pill, time separator, or trailing attachment image sits between bubbles」

## 6. 系统注入消息

### 被一个标签整体包住的隐藏消息显示成居中提示药丸，纯文本回退原文；通知不打断回复分组

只对 `hidden` 的消息生效。能认出的显示具体文案（后台任务完成/失败、后台命令可能在等输入、"Monitor 已触发：<说明>"、"Monitor 已停止（检查连续失败）：<说明>"或"Monitor 已停止（环境已不可用）：<说明>"，说明为空时用 Monitor 的 id、已提醒更新待办、已载入记忆、已附上委派说明），其他被单个标签包住的统一写"系统提示"，没有标签的纯文本照原文显示。药丸末尾的 `</>` 图标展开原文，展开状态在行重挂后保留；折叠时原文 `inert`（写成 `cond || undefined`，见 [../knowledge/libraries.md](../knowledge/libraries.md)「`:inert="false"` 在 jsdom 里会留下属性」）。一条通知插在两轮之间开启新 run 时，上一条回复的重试和新标题都保留，从历史恢复时分组与直播时相同。

- 为什么：居中表示"系统发生的事"，这是 IM 的位置约定；它们是给模型的上下文，不是对话。
- 代码：`src/features/chat/utils/systemNotice.ts` 的 `systemNoticeLabel`；`src/components/chat/SystemNoticePill.vue`
- 测试：`src/features/chat/utils/systemNotice.test.ts`「leaves ordinary messages alone, even when they look like context」「labels a monitor %s notice with its reason and description」「names a monitor notice without a description by its id」；`src/features/chat/mappers/displayMetadata.monitor.test.ts`；`src/components/chat/ChatCard.hiddenTurn.test.ts`「restores the same reply grouping from saved notices」；展开原文无测试

### 子代理后续运行

前台返回的结果保留原样。结果元数据的 `background_work_pending` 表示本轮结束时仍有后台工作，卡片显示对应提示。子会话 activity 或父树任务列表出现后续运行时，卡片显示“子代理继续运行中”。历史提示与当前运行状态分开；刷新后从历史元数据和任务接口恢复。

`session_id` 连接同一个子代理；后续运行使用新的 task_id，call_id 留空。任务列表沿用实际任务的停止入口，不修改旧调用的结果或状态。覆盖：`toolCallFriendly.agent.test.ts`、`ToolCallBubble.background.test.ts`。
