# 运行

本篇管一轮运行（run）在界面上的生命周期：是否在跑、怎么停、出错后怎么显示与继续、断线时说什么、Agent 符号报什么、提问卡怎么等人、运行中再发的消息去哪、体验录制录什么、什么时候发系统通知。流式上屏与续流见 [streaming.md](streaming.md)，工具卡见 [tools-and-thinking.md](tools-and-thinking.md)，停止的呈现原则见 [../design/run-stop.md](../design/run-stop.md)。下面“依赖的后端行为”出自旧后端仓库的前端契约文档。

## 依赖的后端行为

- 运行流以 `RUN_STARTED` 开头，以 `RUN_FINISHED` 或 `RUN_ERROR` 结尾，用户停止是 `RUN_ERROR code=cancelled`。服务端因连接期限主动结束流时先发 `CUSTOM mochy.stream_reset` 再关闭，前端静默按游标续接；没有结尾事件就提前关闭的流（`src/shared/api/sse/agUiAdapter.ts` 的 `ensureCompleted`）同样按可恢复断流走有界游标重连，连续无进展达到上限后先查后端运行状态：已结束则从库重载收敛，仍在运行或查询失败才报错。
- 同一个 `runId` 加同样的请求体重发只跑一次。所以拿到 `RUN_STARTED` 前遇到网络、超时、502/503/504 就原样重发（`src/features/chat/api/chatApi.ts` 的 `isServiceRecovering`；测试 `src/features/chat/api/chatApi.admission.test.ts`「retries a lost response before RUN_STARTED, but never after it」）。
- `RUN_ERROR` 不落库，刷新后只剩历史里截断回复的 `_incomplete` 和会话列表里失败运行的 `stop` 字段。分支正忙时流里先回 `RUN_ACTIVE`（早于 `RUN_STARTED`），停机期间普通发送回 202 排队回执。
- 收件箱用 `submission_id` 去重，409 表示已有终态。提问截止只由服务端判，在场租约 30 秒。
- 后端把客户端消息 id 存成 `extra._message_uid`，刷新后前端靠它认出同一条消息（`src/features/chat/messageIdentity.ts`）。重载出的 id 形如 `${tree}-${dbId}` 而对不上时，先查后端有没有存，否则失败发送的报错气泡会在刷新后消失。

## 1. 运行状态

### 是否在跑只有一个来源

条目"在跑"= 本页在跟它的流，或列表推送里它 `running` 为真；运行状态只存在 `chatStore.activities`。本页的流看到某个 run 结束后，即使列表推送还报它为 `active_run`，也当作空闲。

- 为什么：存两份时侧栏卡在"运行中"。列表推送比 `RUN_FINISHED` 晚约 20ms，不先认流的结束，刚结束就发送会被误送进收件箱；不要靠调小后端合并窗口解决。
- 代码：`src/features/chat/stores/chatStore.ts` 的 `isConversationRunning`、`endRun`
- 测试：`src/features/chat/stores/chatStore.test.ts`「lists one entry per branch with its own run state」；`src/features/chat/composables/useChat.test.ts`「回复刚结束立即发送：仍走新的运行，不因 feed 尚未报告结束而排队」

### 流状态按条目记账，出错出口统一收敛

每个条目各有流控制器、计时、补发保持和探测（`runs` Map），可以同时流；刷新后重新跟随本标签页跟过的条目（sessionStorage）。流以任何方式出错结束都调 `forceClose()`，思考、工具、待答提问、重试行全部收尾。

- 为什么：同一棵树的多个分支可以并发运行。漏掉一个出错出口，那一行会一直显示"思考中"。
- 代码：`src/features/chat/stores/chatStore.ts` 的 `runs`；`src/features/chat/composables/useChat.ts` 的 `executeStream`（`onError` 与外层 catch）
- 测试：`src/features/chat/composables/useChat.test.ts`「stopping one entry leaves the others streaming」「流中途因不可重连的错误失败：消息为错误，思考、工具与待答提问都收尾」

## 2. 停止

### 停止以服务端结束为准，之后以库为准

点停止后计时行立刻说"停止"，流保持打开，直到服务端以 `cancelled` 结束；再点不重发。没拿到 `RUN_STARTED` 时按 `runId` 取消，回执失败显示「停止尚未确认：」加原因。新会话还在等 202 时也能停：请求还没发出（在等默认电脑的读取）就收回气泡、把字退回输入框（从演示会话发出的那一轮是演示会话上的视图，收回后视图让位，字退回演示会话的输入框）；已发出就按 `runId` 取消，结果（停住的气泡，或「停止尚未确认」）留在草稿或视图里；202 仍然先到的，照常变成会话，显示这次运行自己的停止状态，计时行就是 202 之前的那一个。停止按的是屏上显示的那个：草稿按它的 key，会话按它的 id；会话上盖着发出过一轮的视图（编辑、重试，或从地图节点发出，在 202 之前，见 [conversation-tree.md](conversation-tree.md)）时，停的是视图这一轮，不是会话自己的运行；地图节点上还没发出过东西时，节点视图没有自己的运行，停止按钮、计时行和停止都是会话自己的。草稿、视图和会话的按 `runId` 取消走同一个处理；计时行的"停止中"由停止的那一方写（会话的走 `setRunStopping`，草稿或视图的写在它自己的计时行上），"在重连"只经 `setReconnecting` 写。按分支取消失败，或成功后 5 秒流还没关，只断开被停的那条本地流，之后起的新运行不受影响。断网卡住确认时横幅说「正在等待服务恢复并确认停止…」。结束后走 `closeStopped()`（删掉完全空的回复占位）并从库重载，"继续"由历史里的 `_incomplete` 带出；计时行结局（本轮已停止 / 运行失败 / 已中断）取自本分支的 `latest_run`，会话上盖着发出过一轮的视图时不报（视图的结局是它自己的气泡）；没结果的工具显示中性的"已中止"。

- 为什么：停在哪、截断到哪只有服务端和历史知道，本地自己宣布会和刷新后的样子不符。
- 代码：`src/features/chat/composables/useChat.ts` 的 `stopStreaming`、`stopAdmission`；`src/features/chat/shownKey.ts` 的 `heldOn`；`src/features/chat/stores/chatStore.ts` 的 `heldView`、`setRunStopping`、`setReconnecting`；`src/layout/ChatLayout.vue` 的 `@stop`；`src/components/chat/ChatCard.vue` 的 `terminalNotice`、`stopHeldUp`
- 测试：`src/features/chat/composables/useChat.stop.test.ts`「shows the stop at once and keeps showing it until the server ends the run」；`src/features/chat/composables/useChat.drafts.test.ts`「stopped once sent, cancels it by its key and keeps the message in the draft」「stopped once sent, shows a stop the server has not confirmed」「a 202 that comes after the stop is still adopted, its run showing stopped」「carries its working bar on as the branch’s run: one object, its start and retries kept」「a stop names what is shown: under a fork, its send, not the source’s run」；`src/features/chat/composables/useChat.mapView.test.ts`「under a node, the entry’s run shows and stops; a send from it holds its own」；`src/layout/ChatLayout.test.ts`「a stop names what is shown: the conversation, or the draft by its key」；`src/features/chat/composables/useChat.machineMount.test.ts`「can stop a first send waiting on the default machine read, taking back its bubble and restoring the composer」「a send from the demo stopped before it goes out gives the screen back to the demo, its text in the demo’s composer」；`src/features/chat/composables/useChat.reconnect.test.ts`「a delayed cancellation receipt never closes the newer stream on the entry」；"等待服务恢复并确认停止"横幅无测试

## 3. 出错与继续

### 运行报错只在本页保留，历史刷新不冲掉

`RUN_ERROR` 打在出错消息的 `runError{sessionId, settled}` 上。历史重载时，末尾是本分支的报错、且历史末条已在屏上就保留它（后端确认的保留报错文字，传输失败的在历史有内容时以历史为准），历史出现新回复时让位。渠道上停下的失败运行，刷新后从列表推送的 `stop` 恢复"已停止"提示行和按钮。

- 为什么：不保留的话 run 结束后那次历史刷新会丢掉报错，会话停了却看不到原因。整页刷新后普通报错仍会丢，这是接受的代价。不要在切分支加载前清 `runError`，换分支统一靠 `sessionId` 比较挡住。
- 代码：`src/features/chat/composables/useChat.ts` 的 `reconcileMessageList`、`attachRunStop`
- 测试：`src/features/chat/composables/useChat.test.ts`「搜索后的 RUN_ERROR 在历史刷新后仍保留，直到历史出现新的回复」「历史刷新保留同一条半截回答的错误状态，但不带入其他分支」

### 重试、切换、恢复、停止共用回复下的一行

这几种状态都显示在回复下方同一行：灰色标题加最新一条报错，可展开全部；按钮只在这行属于页面现在能操作的运行时出现。不另起系统卡片，这一行没有长按菜单。

- 为什么：独立卡片对渠道报错过重；旧运行上的按钮会作用到错的运行。
- 代码：`src/components/chat/RunTrouble.vue`；`src/components/chat/runTrouble.ts` 的 `RunTroubleHost`
- 测试：`src/components/chat/RunTrouble.test.ts`「not the run the page can act on: none, in any state」；`src/components/chat/ChatCard.trouble.test.ts`「on a stopped run once another run started after it」

### 继续按钮：除了正常结束都能继续

整棵树没有运行、且最后一条可见消息不是完整的纯文字回复时，发送位换成"继续"；只在输入框为空时出现，回车不触发。点击发 `continue: true`、`messages: []`；被取代的半截输出折叠成"已中断的输出"。中断输出和后续回复各自保留 AI 身份标题，首句拒绝后的报错行也一样。

- 为什么：历史就是恢复点，半截输出、工具结果未知、确定性失败、长度截断都走这条路；回车触发会误跑。
- 代码：`src/features/chat/utils/runContinuation.ts` 的 `canContinueBranch`、`supersededInterrupted`；`src/components/chat/ChatCard.vue` 的 `canContinue`
- 测试：`src/components/chat/ChatCard.continue.test.ts` 的「继续按钮：出现」「继续按钮：不出现」两组；`src/components/chat/ChatInput.test.ts`「Enter in an empty composer does not continue」；`src/components/chat/ChatCard.trouble.test.ts`「sender labels around interrupted output」

## 4. 断线

### 断网横幅只看设备是否在线，Agent 状态不写重连

标题栏下的横幅只在 `navigator.onLine === false` 时出现，文案「网络已断开，请检查网络连接」；设备在线、消息流在重连时不出横幅，Agent 状态行也不写"重连"。"重连中"挂在运行计时 `LocalRunTiming.reconnecting` 上（每次断线重新置位；发送的那一轮从发出到结束都写同一个计时对象，202 前后不分两处），计时行动词显示"重连"。续流见 [streaming.md](streaming.md)，侧栏「未连接」见 [sessions.md](sessions.md)。

- 为什么：流断了是我们和 agent 之间的连接问题，写进 agent 状态会被误读成 agent 出错；工具在服务端跑时没有正在写的消息，挂在消息上无处显示。
- 代码：`src/components/chat/ChatCard.vue` 的 `isOffline`；`src/features/chat/stores/chatStore.ts` 的 `setRunReconnecting`
- 测试：`src/components/chat/ChatCard.continue.test.ts`「设备在线时，消息流重连不显示断网提示」「设备断网时显示提示，Agent 状态不写重连」

## 5. Agent 符号与计时行

### 符号的状态语义

五种状态：静止、工作中、等待、完成、失败。`running` 是工作中，`succeeded` 是完成，`failed` 和 `interrupted` 是失败，用户停止是静止。完成和失败的表情只在亲眼看着结束时播（上一个状态是工作中或等待）。后台任务还在跑而主 agent 已停时，计时行说「后台任务仍在运行」，不报结局；有待答提问时固定说「正在等待你的回复」（无 Agent 名、无省略号，计时照走）。侧栏角标：在跑是工作中，打开着的会话静止，其余取最新一次未读运行的结局，读过即静止。

- 为什么：停止是用户自己的操作，不算失败；没看到的结束补播会被当成刚发生。只有输入框上方的符号负责展示状态，小角标看不清就不看。动效编排见 [../motion.md](../motion.md) 第 4 节。
- 代码：`src/components/chat/agentState.ts` 的 `runStatusState`；`src/components/chat/conversationListDisplay.ts` 的 `conversationAgentState`
- 测试：`src/shared/ui/AgentSymbol.test.ts`「rest → done (an ending that just loaded) swaps the glyph and blinks into ^^ at once, without the beat」；`src/components/chat/ChatCard.continue.test.ts`「后台任务仍在运行时不报这一轮已结束」
- 暂缓：侧栏条目显示"等待提问"没做，后端列表推送没有这个字段。

### 用量按最近一轮算上下文

计时行旁的用量只显示、不可点：上下文 = 最近一轮的输入加输出（含思考），到窗口 80% 进入警示，没有窗口值时只显示 token 数。一次模型调用拆成多行时只算一次；实时和历史读出的数字相同。

- 为什么：只看输入会偏低，按行重复计会翻倍。
- 代码：`src/features/chat/usage.ts` 的 `summarizeUsage`；`src/components/chat/ContextFootnote.vue`
- 测试：`src/features/chat/usage.test.ts`「counts a round once though its tool calls are split into several entries」；`src/components/chat/ChatCard.usage.test.ts`「reads the same numbers from history as from the live stream」

## 6. 提问卡

### 截止只在服务端；没人在看才显示倒计时

倒计时到 0 不提交，等流里的 `TOOL_CALL_RESULT`；只在没人在看、用户也没开始作答时显示。"在看"= 页面可见、聚焦、且 `ASK_USER_IDLE_MS`（60 秒）内有输入；在看时每 `ASK_USER_HEARTBEAT_MS`（10 秒）续一次心跳，状态一变立刻上报，问题结算或卡片卸载时报一次"离开"。

- 为什么：前端到点提交会和服务端双重提交；关页后靠租约过期计时，run 不会永久挂起。
- 代码：`src/features/chat/composables/useAskUserPresence.ts`；`src/features/chat/composables/useAskUserCountdown.ts`
- 测试：`src/components/chat/toolCall/ToolCallAskUserView.test.ts`「never answers at zero and waits for the server」「treats a visible but untouched page as away after the idle window」

### 待答的卡强制展开；超时不替用户选

提问在等时卡片强制展开、隐藏折叠按钮（监听必须 `immediate`，否则挂载即待答的卡结算后会塌缩）。模型提问超时后什么都不选、不显示"默认"标记；服务端发起的授权提示超时后显示它落定的选项。被新消息取代的提问显示为已关闭；打开会话时向服务端要待答列表恢复卡片。

- 为什么：在等用户的卡折起来就看不见；超时由模型自己判断，不替用户做决定。
- 代码：`src/components/chat/toolCall/ToolCallBubble.vue` 的 `askUserPending`；`src/features/chat/composables/useAskUserCard.ts` 的 `settledAnswers`
- 测试：`src/components/chat/toolCall/ToolCallAskUserView.test.ts`「forces the card open while pending and hides the toggle」「shows a timed-out question with nothing picked, even over a local draft」

### 离线作答的恢复记录由数据层按服务端结果清

没确认的作答存在 sessionStorage，刷新后恢复到卡片上。加载历史时对非待答的提问清掉记录（在对账之前），流里 `tool_result_metadata` 带非待答状态时也清；本地流关闭时提问标为已取消，但不清记录。

- 为什么：作答请求可能晚于刷新才被处理，刷新后的卡片从没见过"待答"，靠卡片看状态转换就永远没人清。
- 代码：`src/features/chat/questionRecoveryStorage.ts` 的 `forgetSettledQuestion`
- 测试：`src/features/chat/composables/useAskUserCard.test.ts`「keeps a restored answer while unconfirmed and clears it when the server settled first」

### 「其他」输入框回车提交，输入法组合中的回车不提交

全部题目填好后，在「其他」输入框按 Enter 提交；输入法组合态判定同 [composer.md](composer.md) 第 1 节，任一为真时 Enter 只确认候选词，不拦截默认行为也不提交。

- 为什么：框里已有文字时继续敲中文，确认候选词也是 Enter，直接拦截提交会把还没上屏的后半句丢掉。
- 代码：`src/components/chat/toolCall/ToolCallAskUserView.vue` 的 `onOtherKeydown`、`onOtherCompositionStart`、`onOtherCompositionEnd`
- 测试：`src/components/chat/toolCall/ToolCallAskUserView.test.ts`「ignores Enter while composing in "其他" and submits once composition ends」

## 7. 运行中发送：收件箱

### 在跑时发送进收件箱；按 submission_id 对账；断网不打扰

条目在跑时发送排进收件箱，不打断当前流；新会话草稿的第一条、或会话上盖着的视图那一轮还在等 202 时再发送，没有服务端分支可排，文字退回输入框（视图的退回原会话的输入框；走 `chatStore.composerRestores`，排在正在输入的文字前）。服务端回 `RUN_ACTIVE` 或 202 时也改为排队。排队的消息可"立即发送"或改成"本轮结束后"；后台任务通知是隐藏的用户轮，不能编辑。送达或撤回通知比 POST 响应先到时记在 `settledInbox` 里结算；POST 失败时 4xx（408 除外）退回输入框，网络类失败标"待确认"，重试用同一个 `submission_id`。查询遇到网络或超时失败不出提示，排队区保持原样；联网后快照报"已送达"而对话里还没有这条时，占位保留（外观不变，只禁按钮），等历史重载接手。

- 为什么：新说的话要在下一次调模型前送达，不打断工作。排队请求不幂等，不能盲目重发。快照常比历史重载先到，直接删占位会让消息先"飞回输入框"再出现。
- 代码：`src/features/chat/composables/sessionInbox.ts`；`src/features/chat/composables/useChat.ts` 的 `sendMessage`（`isConversationRunning` 分支，以及 `sendHeld`）
- 测试：`src/features/chat/composables/useChat.test.ts`「运行中发送改为入队：不中断当前流，送达后插入用户气泡并出队」；`e2e/queued-turns-offline.spec.ts`「catches up after reconnecting: a turn delivered meanwhile hands off in place」；`src/features/chat/composables/useChat.machineMount.test.ts`「returns a second send to the composer while the first waits on the default machine read」；`src/features/chat/composables/useChat.drafts.test.ts`「a send while it still awaits its 202 goes back to the source’s composer」

## 8. 体验录制

### 一轮一份录制；回放时读请求永不停播

一次发送、重新生成、继续或编辑调用，到它的 promise 结束为止算一轮：录开始时的本会话历史快照、本会话的界面操作、本次运行的聊天流和本会话历史读取，封口后一次上传。新会话草稿上的一轮不算任何会话（不录 session）：本页按草稿的 key 认它，在 202 之前草稿上的后续操作（202 之前的停止，草稿里的重试、编辑）也录进这一轮，开这一轮的那次发送本身同样录进去；录下来和上传的东西里没有草稿的 key，操作参数里的 key 和快照里的地址都换成固定的 `new`（地址 `/chat/draft/new`），回放时打开的就是这个 key 的草稿。会话上盖着视图时的一轮算在这个会话名下，视图的受理请求由它的树认领。未在本账号下同意不录，没开跑的轮丢弃，停止不算运行出错；服务端只录上游模型的原始请求和响应。事件种类 `ClientKind` / `ServerKind` 逐字镜像后端仓库 `internal/ports/experience/kind.go`，改动两边一起改。回放时录制里没有的读请求按"没有这个接口"应答并报告，不停播；严格模式下没录到或请求体不同的写请求在第一处差异停播。

- 为什么：要回看的是 AI 送来的流式效果，录整个页面会被别的流量淹没；种类是跨端契约；否则每新增一个读接口，旧录制就全部放不了。
- 代码：`src/shared/experience/recorder.ts`（`TurnEntry.localKey`、`openTurn`、`recordAction`）；`src/features/experience/actions.ts` 的 `recordChatActions`；`src/features/experience/recordedDraft.ts`；`src/main.ts` 的 `configureRecording`；`src/features/experience/replayTransport.ts`（文件头注释是完整规则）
- 测试：`src/features/experience/recording.test.ts`「keeps only the run's admission, stream and its session's history reads: no other API, no other stream」「a retry on a draft records no session, never its key; one under a fork, its entry」「holds the send that started it, and a stop before its 202, under the recorded key」；`src/features/experience/recordedDraft.test.ts` 全部用例；`src/features/experience/replayLenient.test.ts`「a read the recording never saw stays 404 and is reported」；种类与后端的一致性只有前端单边测试

## 9. 系统通知

### 任何会话的运行结束、本页跟着的提问开始等待时通知；正在看这个会话时不通知

设置 › 功能里的「浏览器通知」只对这台设备生效，默认关。打开时在这次点击里向浏览器申请权限；浏览器拒绝或不支持时开关保持关，并说明原因；在浏览器设置里撤销权限后，回到页面开关即显示为关。

- **运行结束**：看账号的活动推送，侧栏列出的所有会话都算，包括这个页面没打开过的、后台任务唤醒的。
  - 成功结束时，正文是会话的最后一条消息，没有就写「已完成」。
  - 失败时，正文是「运行失败：」加它停下时的报错。
  - 用户停止的不通知；中断的不通知，因为发版后它会续上，到时再报结局。
  - 子 agent 的会话不通知，由发起它的那一轮报。
  - 页面加载前已经结束的不补报。页面开着期间新出现的会话（别处新建、断线期间出现），第一次看到时运行已经结束的照样通知，按会话的更新时间是否晚于页面加载判断。
- **提问开始等待**：只有本页跟着的流（发出的一轮、续上的运行）带着提问，活动推送里没有。模型提问取第一问，服务端的授权提示取它的问题。同一个提问只通知一次，在场时看到过的之后也不补。

标题和侧栏一样取会话名（`conversationTitle`）。页面在前台、获得焦点、且地址就是这个会话时不通知。运行结束的通知按会话替换上一条，提问各占一条。点击通知把已打开的窗口带到前台、在原页打开会话，不刷新；没有窗口时打开一个。

- 为什么：用户把任务交出去后会切走，回合交还时要能被叫回来，不管是哪个会话。在看着的会话里再弹通知是打扰。权限只能在用户操作里申请，所以要一个开关。通知走 service worker，因为 Android Chrome 和 iPhone 主屏应用只认这条路；点击不用 `client.navigate`，那会整页刷新、丢掉聊天状态。
- 代码：`src/features/chat/attentionNotification.ts` 的 `watchRunEnds`（`src/main.ts` 启动）和 `announceQuestion`（由 `src/features/chat/composables/useChat.ts` 的 `createRunFollower` 在每个事件应用后调用）；`src/shared/services/systemNotification.ts`；`public/notification-sw.js`（由 `vite.config.ts` 的 `workbox.importScripts` 引入）；`src/components/chat/SettingsPanel.vue` 的 `setNotifications`
- 测试：`src/features/chat/attentionNotification.test.ts` 全部用例；`src/features/chat/composables/useChat.attention.test.ts` 全部用例；`src/shared/services/systemNotification.test.ts`、`src/shared/services/notificationServiceWorker.test.ts` 全部用例；`src/components/chat/SettingsPanel.notifications.test.ts` 全部用例
- 暂缓：
  - 只有这个页面开着（可以在后台）才会通知，页面被系统挂起（iPhone 切走主屏应用）或关掉后不通知。
  - 本页没跟着的会话里的提问不通知。
  - 这两点要靠服务端 Web Push 解决，还没做（旧后端仓库 issue #166）。推送上线后，删掉页面里本地发通知的这条路径。
