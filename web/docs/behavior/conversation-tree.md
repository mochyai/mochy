# 会话树：分支、地图与消息菜单

一个会话是一棵消息树。本篇管：历史消息怎么拆成行、分支分页器出现在哪、编辑/重试/Fork 怎么开新枝、会话地图的实时状态、消息右键/长按菜单、压缩分割线。侧栏里"一棵树收拢成几行"见 [sessions.md](sessions.md)；地图和菜单的动效编排见 [../motion.md](../motion.md) 第 4 节。

## 依赖的后端行为

出处是旧后端仓库的前端契约文档（第 7.6、10、11 节）。

- `GET /sessions/{id}` 的每条消息带 `branch {current,total,options}` 和 `starts_branch`；压缩过的分支另带 `context_start`。
- `GET /sessions/{id}/tree` 收树里任一分支的 id，一次返回整棵树的扁平消息。
- 分支收拢成线的规则只在后端算：activity 给每个条目 `group` 和 `primary`，前端不重算。
- activity 每个分支都带 `latest_run`，可能是几天前结束的；`path_end` 是分支路径末端的消息 id（重试分支首条回复落库前也有）。
- 子会话的 `origin` 带 `spawned_by_tool_call_id` 和 `parent_tree_id`。
- 压缩事件是 `STEP_STARTED/FINISHED {stepName:"context_compaction"}`，成功时中间夹一个 `ACTIVITY_SNAPSHOT(context_compaction)`。

## 1. 历史消息拆成行

### 一条带工具调用的助手消息拆成"正文行 + 每个调用一行"，行 id 两两不同

有正文先出正文行，再每个工具调用一行；工具结果折进对应调用，不单独成行。工具行的 id 是 `${公开 id}:tc:${调用 id}`，没有公开 id 时退回 `${会话}-tool-${调用 id}`。

- 为什么：`reconcileMessageList` 按 id 合并新旧列表，撞 id 会让正文行被工具行覆盖。
- 代码：`src/features/chat/mappers/sessionMappers.ts` 的 `mapSessionMessages`；`src/features/chat/messageIdentity.ts` 的 `toolMessageId`
- 测试：`src/features/chat/mappers/sessionMappers.test.ts`「gives split text, tool calls, and fallback messages distinct stable IDs」

### 分支信息留在拆出的第一行；显示气泡不跨开枝点、不跨压缩起点

`branch` 和 `startsBranch` 跟着正文行，没有正文时跟着第一个工具行，不要挪到最后一个工具行。合并工具气泡时，遇到开枝点（`startsBranch` 或 `branch.total > 1`）、带压缩分割线的行、被取代输出的边界都先断开。

- 为什么：两个兄弟回答都要能单独点到，开枝点要靠这一刀单独寻址；分割线必须在它那条消息上方，不能被前面的组吞进去。
- 代码：`sessionMappers.ts` 的 `mapSessionMessages`；`src/features/chat/utils/conversationDisplayMessages.ts` 的 `conversationDisplayMessages`
- 测试：`src/features/chat/utils/conversationDisplayMessages.test.ts`「keeps sibling answers separate from their shared tool bubble」「starts a new group at the compaction boundary so its divider stays above that message」

## 2. 分支分页器

### 分页器只出现在用户消息和一轮回复的最后一行

用户消息显示自己的 `branch`。助手这边，一轮回复（从用户消息到下一条不续接的用户消息）的分页器取这一轮里第一个 `total > 1` 的分支信息，只画在这一轮最后一行上。`MessageBubble` 只认传进来的 `branchInfo`，不回落到 `message.branch`。

- 为什么：开枝消息拆成多行后每行都可能带 `branch`。气泡自己回落，一段回复中间会多出几个 "1/2"。
- 代码：`src/components/chat/ChatCard.vue` 的 `branchForMessage`；`src/features/chat/utils/turnBranches.ts` 的 `turnBranches`
- 测试：`src/components/chat/ChatCard.branchPager.test.ts`「shows once at the end of a reply whose fork message has text and tool calls」；`src/features/chat/utils/turnBranches.test.ts`「takes the first switcher when a turn has several」

### 切换分支就是打开那个分支的条目

点分页器切到另一枝，等于打开它对应的列表条目：它本身是条目就打开它，否则打开从它延续出去的最新条目。

- 为什么：列表条目就是枝头，所有 `/sessions/{id}/...` 只认分支 id。
- 代码：`src/features/chat/composables/useChat.ts` 的 `switchMessageBranch`、`selectConversation`
- 测试：`src/features/chat/composables/useChat.test.ts`「map leaf selection opens the leaf entry and clears an earlier historical anchor」
- 暂缓：一次被 `refreshPersistedBranch` 取代的对账加载不会重试，签名停在旧值，之后切回这个条目会复用内存里的消息不再刷新，要等下一次 activity 变化才补上（`useChat.ts` 里 `activitySignature` 一段）。待核实是否仍能复现。

## 3. 编辑、重试、Fork

### 编辑、重试、从历史节点发送或继续，都在原会话里发生，202 才建出新分支

这些操作不经过草稿，也不先插一行 `local_` 分支。气泡先显示在当前视图上：原会话仍是打开的会话（`activeConversationId` 就是它），地址仍是 `/chat/c/<原 id>`，标题栏、列表高亮、会话面板和输入框都是原会话自己的；内容区在原会话的消息上盖一层视图（`EntryView`）：先是它延续的那段路径（地图上选中的节点之前的路径，或编辑、重试的那条消息之前的原会话消息），从它发出的那一轮接在后面。一个打开的会话同时只有一层视图，地图上选中的节点就是这一层，这时它只有路径；编辑、重试、从节点发送或继续都把这一轮写进这层视图，对视图路径上的消息编辑、重试，则在同一分支的那条消息处换上一层新的。视图记下延续的分支和开枝点，以及这一轮的请求和计时行；树是原会话的那棵，发送那一刻才读（选中节点之后才读到的树也用得上）；202 之前它不进列表，也不压自己的历史。原会话自己的消息不动，它若在跑也照跑。从视图发出过一轮之后，停止按钮和计时行只管视图这一轮，原会话自己的运行不在屏上：原会话上一轮的结局（本轮已停止、运行失败、已中断）、它的后台任务提示、它排队的消息和收件箱错误、已读与新气泡计数都不出现，视图走了才回来。地图节点上还没发出过东西时，节点视图没有自己的运行，这些都是原会话自己的，原会话在跑也照常能停。视图显示时不给"继续"：视图这一轮还没有落库，节点也不是请求会用的那条分支。

服务端的 202 一给出新分支 id，就用真 id 建出这个条目：这时才出现列表行（标题、头像取自原会话，原会话还没有标题时用预览显示名称；推送流先列出了这条分支的，用那一行），流和运行状态从一开始就挂在真 id 上，计时行就是视图那一个，接着走；之后不再改名，`RUN_STARTED` 只做确认。视图还在屏上时，新分支成为打开的会话，地址 push 成 `/chat/c/<新 id>`（返回回到原会话）；已经不在屏上的，新分支只出现在列表里，画面和地址都不动。卡片把屏上的这次交接当成同一画面接着走，和草稿的 202 一样：刚发出的气泡照常播完入场，计时行的符号和路由提示行不重来，模式、模型和会话面板里的选择也接着用。输入框不跟过去：视图的输入框是原会话的，请求在路上时打的字留在原会话名下（见 [composer.md](composer.md)）。

打开任何别的东西（别的会话、草稿、手机上回到列表），或者再打开一次原会话自己（点它的行、分支切换落回它自己），视图就不再显示，原会话显示它自己；停在地图节点上（从节点还没发出过东西）被离开的，下次显示时重读自己的历史（它正在本页流式时不读），发出过一轮的视图走了不重读，原会话的消息视图从来不动。请求还在路上的视图照跑，202 到了照常变成新分支。请求没等到 202 就结束（被拒、失败、发出后被停）的视图，它用户那一轮的字和图片经退回队列（`restoreToComposer`）回到原会话的输入框：在屏上结束的，视图被离开时退（另一层视图顶掉它也算离开；地图上 Fork、重试顶掉它时，退回的那一轮排在 Fork 填进的节点原文前面，重试清空后只剩它）；不在屏上时才结束的，结束时退。两种先后都只退一次，打过的字不会丢；重试那一轮没有用户的字可退；请求还没发出就被停的那一轮已经退过；原会话被删、账号重置时不退。视图路径上的分支切换和在原会话里一样打开兄弟分支；分支切换还在向服务端解析时就开出了视图（编辑、重试、地图选点），以视图为准，切换落定时不再挪动画面。从设置返回仍落在原会话的地址上，视图照旧显示。原会话被删除（本机或别处）时，视图跟着让位，画面按删掉打开的会话那样回退。

请求被拒、或发出后在 202 之前被停止时，视图留在原会话上显示结局（错误气泡、停止）：从输入框再发送，或重试、编辑视图自己这一轮，都从同一点整轮重发；对视图路径上的消息编辑、重试，从视图站的那条分支、在那条消息处再开一层视图。请求还没发出就被停止（从演示会话发出、在等默认电脑的读取）时，视图什么也不剩：它让位，字退回原会话的输入框。从演示会话发出的那一轮是演示上的视图，开新树（不带树和分支），202 之后新会话顶替演示会话的行；在失败的演示视图里重试、编辑演示自己的某条消息，只显示到那条消息之前的路径，加上重发的问题。会话面板显示原会话的电脑，在这里换电脑就是换原会话的；视图的运行带的是发送那一刻原会话的电脑选择。

- 为什么：同一节点可以并发起多个 run，各自成枝；开枝点必须在请求被拒、启动前被停止之后仍然有效，下次发送还从同一点分出。条目 id 只来自服务端，不用前端编的 id 再改名。在服务端受理之前，这一轮是原会话里的一次操作，不是一个新会话，所以输入框、电脑和地址都是原会话的，视图来去都不用搬东西。地图节点和编辑、重试的分叉是同一种东西（原会话树上某条分支的一段路径，加从它发出的这一轮），只用一层视图，两者不会互相顶掉或各说各的。
- 代码：`src/features/chat/types.ts` 的 `EntryView`、`HeldSend`；`src/features/chat/stores/chatStore.ts` 的 `showView`、`viewOf`、`heldView`、`viewMessages`、`showsView`、`leaveView`、`giveBackTurn`、`needsHistoryReload`、`setActiveConversation`、`removeConversation`、`adoptStreamingRequest`、`unadmittedSends`；`src/features/chat/shownKey.ts` 的 `heldOn`、`shownOn`、`goesOnAs`、`shownMessages`；`useChat.ts` 的 `openView`、`showView`、`demoView`、`heldRun`、`displayMessages`、`reopenForResend`、`sendMessage`（`sendHeld`）、`regenerateMessage`、`editMessage`、`continueRun`、`selectConversation`、`selectMapTarget`、`stopStreaming`，`executeStream` 的 `holderOf`、`adopt`、`finalizeStreamRequest`；`src/features/chat/composables/useConversationRoute.ts` 的 `openConversation`；`src/components/chat/ChatCard.vue` 的 `held`、`shown`、`shownEntry`、`canContinue`；`src/components/chat/AgentChatCard.vue` 的 `activeInstructionsHash` 和换会话时的 `startSession`；`src/components/chat/ChatInput.vue` 的 `restoreQueuedInput`
- 测试：`useChat.drafts.test.ts` describe「a branch run before its 202」下全部用例，其中「rejected while shown, then left: gone, its user turn back in the source’s composer」「stopped once sent, then its source opened again: its user turn back in the composer」「failing unseen, it goes and gives its user turn back to its source’s composer」「a failed retry, left while shown, gives nothing back: it has no user turn」管退字的两种先后，「back at its source after its 202, the source shows as it was, not read again」管不重读；`ChatInput.test.ts`「a turn given back as a text is set comes ahead of it, nothing of either lost」；`useConversationRoute.test.ts` describe「a fork on the phone」「a fork on desktop」下全部用例；`chatStore.test.ts` describe「the view over the open entry」下全部用例，以及「adopting a stream no entry held until its 202 carries on the indicator it showed」；`ChatCard.shownScope.test.ts` 全部用例；`ChatCard.selection.test.ts`「keeps the session when %s becomes its branch at the 202」；`ChatLayout.test.ts`「on the phone, a conversation left for the list with a fork over it waits there as itself」；`ChatCard.draftRoute.test.ts`「a conversation keeps its title chip, a fork over it too; a new conversation’s draft has none」；`ChatCard.continue.test.ts`「分叉显示在会话上，即使末尾是出错的回复」「分叉显示在会话上时，计时行是分叉这次发送的，不是会话自己的运行」「地图节点显示在会话上、还没从它发出时，计时行是会话自己的运行」「分叉显示在会话上、发送被拒时，计时行不报会话上一轮的结局」「分叉显示在会话上时，不报会话的后台任务」「分叉显示在会话上时不列出，分叉走后回来」；`AgentChatCard.cacheNotice.test.ts`「hides the notice while a view (a historical map node) shows over the branch, and restores it when it goes」；`AgentChatCard.session.test.ts`「%s going on as its branch at the 202 keeps the session」；`useChat.machineMount.test.ts`「a send from the demo stopped before it goes out gives the screen back to the demo, its text in the demo’s composer」「sends a fork with its conversation’s machine choice as it stands when sent」；`SessionPanel.test.ts`「under a fork shows its conversation’s mount, and a choice mounts that conversation」；`useChat.test.ts`「retains the selected branch after a rejected request before RUN_STARTED」「a rejected fork, once left, is gone and its entry shows its own branch」「a fork stopped before its 202 still branches at its node」「a send from a node becomes the new branch only once the server names it」「keeps the historical anchor when retrying a rejected fork」「a retry opens its entry with the avatars of the entry it came from, listed only then」；`useChat.retryTitle.test.ts`「首轮失败后重试保留会话名称」

### 生成中仍可编辑、重试已完成的轮次；正在写的那一轮不能重试；父组件不能发送时两者都挡住

重试只对"生成中且是最后一个显示行"的那一轮隐藏。编辑只给用户自己打的消息，系统通知（`hidden`）不给。`sendDisabled`（比如 Agent 卡片还没就绪）时编辑和重试都不出现。

- 为什么：生成中重试上面的轮次是预留行为，它会作为另一枝运行；`sendDisabled` 不挡住的话，编辑写进输入框的草稿会丢。
- 编辑不开就地编辑框，而是把输入框移到那条消息处、填入原文和图片（`ChatMessageRow.vue`）。
- 从一轮里任一气泡发起重试，都重试整轮（锚点是这一轮之前最近的用户消息）。
- 代码：`ChatCard.vue` 的 `canRetryMessage`、`canEditMessage`；`useChat.ts` 的 `regenerateMessage`
- 测试：`src/components/chat/ChatCard.messageMenu.test.ts`「a right click on a finished reply offers retry; the reply still being written does not」；`src/components/chat/ChatCard.rowSkip.test.ts`「editing another message moves the composer there, with that message in it」

## 4. 会话地图

### 地图运行中也能打开，并实时显示运行

地图入口在运行中也能用。第一次打开才加载地图代码，每次打开读取一份消息树。同树任一分支的活动版本变化时，立即更新运行占位，80 毫秒内合并读取一次消息树。一次只发一个请求。打开或读取期间有新版本，完成后再补一次。

有分支运行或活动流断开时，每 5 秒只查这棵树的活动。页面隐藏时暂停定时请求，回前台、恢复网络或活动流重连后立即核对。版本没变就沿用已有消息，查不到该树时重读消息兜底。地图关闭时取消请求和定时器。

首次加载失败等用户点重试。打开后同步失败保留画面，1 秒后重试，连续失败时等待时间翻倍，最长 30 秒。恢复成功后重新从 1 秒起算。

- 为什么：活动推送可能晚到或丢失。只读消息无法找回漏掉的运行终态。
- 代码：`src/components/chat/AgentChatCard.vue` 的 `toggleMap`、`src/features/chat/composables/useConversationMapSync.ts`
- 测试：`src/components/chat/AgentChatCard.mapSync.test.ts` 覆盖多分支、打开和读取期间的变化、回前台、重连和失败退避。

### 运行中的分支挂占位节点；终态只保留给"这张地图亲眼看着结束"的运行

占位挂在分支末尾，重试分支还没有消息时挂在 `path_end`；每个运行中的分支各有一个，刷新不重排。已落库的回复出现后占位交给那条真实节点（按 `final_message_id` 找），镜头不动，选中随之移过去。本客户端持有流的分支在占位上写出流式文字，其余只画骨架线。运行结束后占位按 `LIVE_END_HOLD_MS` 保留一会儿再撤，但只给本地图见过它处于 running 的运行，并从结束那一刻起算；切换会话时清空记录。

- 为什么：每个分支都带 `latest_run`，按"本地第一次看到"计时，每次打开地图都会闪一下几天前的旧终态。
- 代码：`useConversationMapSync.ts` 的 `projectMapTree`（`seenRunning`、`runEndedAt`）；`src/features/chat/utils/conversationTree.ts` 的 `addLiveRunPlaceholders`
- 测试：`e2e/conversation-map-live-state.spec.ts`「打开一个早已失败的会话，不凭空出现终态占位」「重试分支首条回复落库前，占位挂在它分出来的问题下」

### 地图上点节点：分支末尾打开那个条目，其他节点显示截至它的路径

点到中间节点，就是在条目上盖那一层视图（第 3 节）：截至它的路径，加上它所在的分支和开枝点；盖着的别的视图让位。不改写条目的规范 `sessionId`、消息列表与指令哈希，下一次发送另起一枝；条目若在运行，流照跟；节点上还没发出过东西时，节点视图没有自己的运行，停止按钮、计时行和结局都是条目自己的，照常能停；从节点发出一轮之后，和所有发出过的视图一样，屏上只显示这一轮的运行状态。Fork 用户节点：回到该消息之前，原文和图片填进输入框，发送时成为兄弟枝。重试 AI 节点：回到父节点，地图收起后用会话页同一个重试处理函数生成，旧回答保留。地图开着时聊天区交互被挡住（`interactionBlocked`）。卡片把选中节点、换节点、节点让位都当成换了显示的内容：入场动画、保留的折叠和编辑状态清掉，落到底部。

- 为什么：地图和聊天共用同一套开枝路径，不另造一种"历史续写"；视图与规范状态隔离，刷新页面或重载失败都不会污染原分支的续写目标与指令哈希。
- 代码：`AgentChatCard.vue` 的 `prepareMap`、`mapClosed`；`useChat.ts` 的 `selectMapTarget`、`showView`
- 测试：`src/features/chat/utils/conversationMapActions.test.ts`「forks a user message from its parent and preserves the exact draft」；`useChat.test.ts`「keeps a historical map view separate while the original branch is running」；`useChat.mapView.test.ts`，其中「under a node, the entry’s run shows and stops; a send from it holds its own」「a send from a node names its entry’s tree as known when sent, not when chosen」；`ChatCard.shownScope.test.ts`「a map node chosen shows its path as it is, the working symbol started fresh」

### 离开地图节点后再打开条目，回到它自己的整条分支

一个条目停在地图节点上（只显示截至节点的路径）时，在地图上点回它自己的末尾、打开别的条目、从列表返回、新开对话，或者点它自己的行，节点视图都当场让位，条目显示它自己的整条分支：去掉开枝点与视图层、按需刷新（`needsHistoryReload`，它正在本页流式时不刷），指令哈希也随之回来，中途改提示词的缓存重建提示照常出现；即便刷新失败也不清空已有规范消息与指令哈希，并在下次打开或重连对账时重试。在途的分支或历史请求若晚于更新的地图选点返回，不会撤掉新选定的开枝点。从节点发出过一轮的视图，和编辑、重试的视图一样，走了不重读：视图从不改动条目自己的消息，那段期间的历史读取照常更新它们。

- 为什么：停在节点上的视图只属于那一次浏览；保留下来，下次打开会把半截路径当成整条分支，续写和提示都对不上。
- 代码：`chatStore.ts` 的 `leaveView`、`setActiveConversation`；`useChat.ts` 的 `selectConversation`、`loadSessionMessages`
- 测试：`useChat.test.ts`「a node on the own path gives way to the reloaded branch (left through %s)」；`useChat.mapView.test.ts`；`chatStore.test.ts`「left at a map node, its entry reads its history again when next shown, unless it streams here」「left once a send went from it, its entry reads nothing again」

### 地图上的节点收拢不改变聊天和续写锚点

连续的纯工具节点在地图上收成一叠：有后续 AI 文字时归入该回复，没有时留一个汇总节点；中间文字、实际分叉、图片和失败的工具保留。总览把用户消息之间的 AI 回复归成一张工作卡，不依赖模型给的 `phase` 字段。这些只影响地图显示。

- 代码：`src/features/chat/utils/collapseConversationTools.ts`、`src/features/chat/utils/conversationWorkGroups.ts`
- 测试：`src/features/chat/utils/collapseConversationTools.test.ts`「does not hide failed tools or image replies」；`src/features/chat/utils/conversationWorkGroups.test.ts`「keeps the full inner history and user boundaries without requiring phase metadata」

## 5. 消息菜单

### 消息操作只在菜单里：电脑右键、手机长按、键盘菜单键

气泡下面不放复制/重试/编辑按钮。触发方式：鼠标右键；触屏长按 `LONG_PRESS_MS`；焦点在气泡上按菜单键或 Shift+F10。菜单项顺序是复制、选择文本（触屏）、工具原文（气泡内有工具卡时）、重试、编辑、多选（打开分享预览并只选中这条）。没有删除，因为后端没有单条删除。按住 Shift、点在链接上、选区在代码块里时走浏览器原生菜单。菜单开着时列表被流式贴底滚动，菜单跟着气泡走；那条消息消失或换会话时关闭。图片条和以工具卡结尾的回复也是菜单表面（纯图片回复可重试，纯图片的用户消息可编辑，工具卡结尾的回复可看工具原文和重试、不可复制）。点“工具原文”按点取最近的 `[data-tool-ids]`（单卡、文件组内单行或整组），无按点（⋮ 或菜单键）或按在正文上时取气泡内全部工具卡。

- 为什么：按真人 IM 的习惯组织操作，同时保证键盘可达。
- 代码：`src/components/chat/messageMenu/useMessageMenuTrigger.ts` 的 `useMessageMenuTrigger`、`menuSurfaceAt`；`src/components/chat/messageMenu/MessageMenu.vue`（“选择文本”与“工具原文”由 `MessageMenu` 自己拥有并处理，其余动作在 `ChatCard`，气泡只标 `data-message-surface`）
- 测试：`ChatCard.messageMenu.test.ts`「Shift keeps the browser menu, and so does a link inside a bubble」；`e2e/message-menu.spec.ts`「the keyboard reaches it: Tab to a bubble, the menu key, arrows, Escape」
- 暂缓：手机上常驻的菜单入口没做。

### 触屏按压：控件上的按压不算按气泡；下沉与菜单是同一状态；"选择文本"从手指处开始

按在 `button, [role="button"], input, label` 上时气泡不下沉、不计长按；移动超过 `LONG_PRESS_SLOP` 视为滚动；Android 自带的触屏 contextmenu 被挡掉。手机上轻点和滚动起手气泡都不下沉，按满 `LONG_PRESS_MS` 才下沉，和菜单同时出现，手指抬起就回到原位（菜单有箭头）；电脑右键或 ⋮ 打开时保持下沉到菜单关闭（列表菜单没有箭头）；时长幅度见 [../motion.md](../motion.md) 第 4 节"按压下沉"。选择文本时多行选手指下那一行、单行选手指下那个词（`Intl.Segmenter`），命中失败选第一个词、不全选。复制结果用提示药丸报告"已复制"或"复制失败"（http 页面没有剪贴板也算失败）。

- 为什么：点工具卡按钮、提问选项时整条气泡下沉是误反馈；同理，按下就沉会让每次轻点、每次滚动起手都抖一下。
- 代码：`useMessageMenuTrigger.ts` 的 `CONTROL`；`messageMenu/selectMessageText.ts` 的 `selectMessageText`
- 测试：`ChatCard.messageMenu.test.ts`「a press on a tool card's button is the button's: the card neither gives nor opens its menu」「a tap, a scroll, or a press let go or cancelled early neither moves the bubble nor opens its menu」「a held bubble goes down only once it is a hold, at once, as the menu opens, and up as the finger lifts」「select text starts at the word under the finger in a one-line message」

### 电脑端 ⋮ 只在能悬停的精确指针下出现，钉在气泡底边

`(hover: hover) and (pointer: fine)` 才挂载。它放在消息内容层里、按内容坐标定位并随内容原生滚动，所以标题栏和输入框会盖住它，不会浮在它们上面。点它在下方打开同一个右键菜单，菜单开着时它让开。

- 代码：`messageMenu/MessageMenuHandle.vue`；`ChatCard.vue` 的 `hasHoverPointer`
- 测试：`ChatCard.messageMenu.test.ts`「lies in the content, at its bubble bottom, under the header and the composer」「is not there for a touch, while sharing, or without a mouse that hovers」

## 6. 压缩分割线

### 分割线落在"模型还能看到原文的第一条消息"上方，整条列表只有一条

历史从 `context_start`、直播从 `ACTIVITY_SNAPSHOT(context_compaction)` 定位：有公开 id 按公开 id 找，否则按数据库 id。每次标记都重写整条列表，保证只剩一条。压缩没提交（只有开始和结束事件）不留分割线。压缩期间运行状态条进入"压缩中"。分割线只在直播时入场，刷新、加载历史时静态显示，分享预览切换用 `hidden` 隐藏不重播（入场编排见 [../motion.md](../motion.md) 第 4 节"历史里的标记"）。

- 代码：`sessionMappers.ts` 的 `markContextStart`；`src/components/chat/ChatMessageRow.vue`（`<Transition :css="false">`，不加 `appear`）
- 测试：`src/features/chat/composables/useChat.compaction.test.ts`「分隔线在起点消息拆出的第一段上方；刷新后随起点移动，只保留一条」「压缩失败（只有开始和结束）不留分隔线；运行中断时运行随之结束（压缩态只在运行中显示）」
