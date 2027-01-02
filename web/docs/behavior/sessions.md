# 会话列表与会话面板

本篇管侧栏会话列表（数据来源与合并、冷启动缓存、推送流断线与刷新、未读）、桌面侧栏三态与手机底部导航，以及右上角的会话面板。冷启动恢复上次打开的会话见 [navigation.md](navigation.md)；停止、报错、继续见 [runs.md](runs.md)；会话地图见 [conversation-tree.md](conversation-tree.md)。

## 依赖的后端行为

出处是旧后端仓库的前端契约文档第 11 节和第 18 节。

- 列表只来自 activity：`GET /sessions/activity` 快照加 `GET /sessions/activity/events` 推送流，不轮询。推送流连上后第一条是完整快照，之后只发变化的树；每棵树带递增的 `version`，一次更新整组替换它的条目。
- 活动流每 2 秒一条保活注释。前端允许连续 20 秒没有收到字节，相当于 10 个保活间隔。
- 列表报"空闲"比流里的 `RUN_FINISHED` 晚约 20ms。每个跑过的分支都带 `latest_run`，可能是很久以前的。

## 1. 列表数据

### 按树版本整组替换；不再列出的条目移除，正在看或正在流式的留着

一棵树的 `version` 不大于手里的就丢弃，更大的用它的 `branches` 整组替换这棵树的条目。服务端不再列出的条目（不再是叶子，或被删了）移出列表，但当前打开的、本页正在流式的那条留到用户离开，并显示为"未在运行"。完整快照里没有、快照发出后也没被增量动过的树，视为在别处删了。

- 为什么：快照和推送并行，晚到的旧快照不能盖掉新数据；分支尾部长出新分支后旧条目不再是叶子，直接移除会让正在看的会话从脚下消失。
- 代码：`src/features/chat/stores/chatStore.ts` 的 `applyTree`、`applySnapshot`
- 测试：`src/features/chat/stores/chatStore.test.ts`「drops an entry that is no longer a leaf, unless it is open or streams」「reconciles absence only for authoritative reconnect snapshots」

### 运行状态只存一份；本页流已结束的运行，列表晚到的"运行中"不算

侧栏和会话卡读同一份 `chatStore.activities`，`Conversation` 上不放运行状态的副本。流里看到某个 run 结束后记下它的 run_id，列表的 `active_run` 还是它时也当作空闲；不要靠调小后端合并窗口解决。

- 为什么：存两份时树更新只改一份，侧栏卡在"运行中"、和卡片矛盾。列表报空闲晚约 20ms，这期间立刻发下一条会被错当成"运行中"而进收件箱排队。
- 代码：`chatStore.ts` 的 `activities`、`endRun`
- 测试：`src/components/chat/ChatSidebar.test.ts`「shows a kept, no-longer-listed entry as not running, like its card」；`src/features/chat/composables/useChat.test.ts`「回复刚结束立即发送：仍走新的运行，不因 feed 尚未报告结束而排队」

### 本页流式中的条目，最后一条消息以本页为准

列表更新时，正在本页流式的条目保留本页写的 `lastMessage`。草稿或会话上的视图（编辑、重试、从地图节点发送在 202 之前）的 202 带回分支 id 时才建出这个条目；推送流已经先把这条分支列出来的，就用那一行（标题、置顶、分组都是服务端的），只把本页的 `lastMessage` 写上去，不会出现两行。

- 为什么：回复还没落库，服务端的预览比屏幕上旧；反过来，新会话的"新对话"不能盖掉服务端已生成的标题。
- 代码：`chatStore.ts` 的 `applyTree`；`src/features/chat/composables/useChat.ts` 中 `executeStream` 的 `adopt`
- 测试：`useChat.test.ts`「新会话的列表行先于 202 到达：只有一个条目，回复过程中就显示服务端标题」「合并时置顶和分组也按服务端的列表行」；`src/features/chat/composables/useChat.retryTitle.test.ts`「首轮失败后重试保留会话名称」

### 有字的草稿才进列表，样子和"新对话"行一样

新会话在发出第一条消息、拿到分支 id 之前是一份草稿，不是条目，不进 `conversations`。草稿有字（输入框里有字，或者有一轮还没被受理的交换，即它用户那一轮：发送中、失败、停止）时才列成一行；只放了图不算，图也不跨刷新保存，这样的草稿仍是"新对话"回去的那份空草稿，回去时图还在。行的标题是"新对话"，预览是输入框里的字，没有字时是这份草稿最后一条消息的文字；时间是草稿第一次有字的时刻（不是建出的时刻，启动时建好、几小时后才打字的草稿不会排到更早的行下面），有字期间一直不变，打字时不跳位置，和条目一起按时间排。草稿行不能左滑、没有菜单；当前打开的草稿行高亮。草稿用掉时它的行直接消失（不播退场），由新条目接上。在任何输入框里打字，只有列着的草稿真的变了（预览的字变了，或有草稿进出列表），草稿行才重建；存着的草稿清单也只在有草稿进出时重写。编辑、重试、从节点发送在 202 之前不是草稿，永远不进列表：它是原会话上的一层视图，高亮的就是原会话的行，202 到了才出现新分支的行（见 [conversation-tree.md](conversation-tree.md)）。

- 为什么：空行没有意义，越叠越多（有字才进列表）；按第一次有字的时刻排序，行出现在它真正开始的位置，打字时也不会一直跳到顶上。每次按键都换掉整份输入框文字表，草稿行若跟着重建，侧栏就会每个字都重排一遍。
- 代码：`src/features/chat/stores/draftStore.ts` 的 `rows`、`stored`、`hasText`、`listedAt`、`ensureEmptyDraft`；`src/layout/ChatLayout.vue` 的 `listedConversations`；`src/components/chat/ChatSidebar.vue` 中 `conversation.draft` 的两处
- 测试：`src/features/chat/stores/draftStore.test.ts`「is listed only once it has text: in its composer, or its exchange; an image alone is not」「with only an image is still the empty draft "new conversation" returns to, image kept」「is when it got its text, however long it waited empty, and typing never moves it」「is when its first send gave it an exchange, for one sent without text」「typing rebuilds the rows only when a listed draft changed」「writes the kept drafts once one comes or goes, not on every keystroke」；`src/features/chat/composables/useChat.drafts.test.ts`「shows over its source with no row; at its 202 it is the open branch」；`src/components/chat/ChatSidebar.test.ts`「lets a draft row go at once, and offers it no swipe actions while listed」

## 2. 冷启动缓存

### 冷启动先用缓存画出列表，再用快照对账

启动时同步读出上次的列表立即渲染，快照到达后按发请求时的版本对账，在途新加载的树保留。移出窗口不播删除动画。按上一节的规则替换列表（后端已删的缓存条目被移除；草稿不是条目，不受影响）。缓存只存真实后端条目（跳过演示会话；草稿另存，见 [composer.md](composer.md)），`lastMessage` 只存纯文本；列表变化后防抖写回，删除时立即写回；登出时清缓存并取消挂起的写回。结构变了就加 `CONVERSATION_CACHE_VERSION`；缓存损坏不能让启动崩溃。

- 为什么：不缓存则冷启动闪空白；不对账则已删会话永久残留；登出后挂起的写回会把上一个账号的列表种回去。
- 代码：`useChat.ts` 的 `seedConversationsFromCache`、`persistConversations`
- 测试：`useChat.test.ts` describe「会话列表 stale-while-revalidate 缓存」下全部用例，如「revalidate 后，后端不再返回的缓存会话被移除（已删除场景）」「revalidate 不动还没发出的草稿：它不是条目，照样列出」

## 3. 推送流、断线与刷新

### 活动流连续静默 20 秒才判定断线，页面隐藏时不判

从发起连接开始计时，收到任何字节（含保活注释）都重新计时。页面可见时，连续 20 秒（`ACTIVITY_SILENCE_MS`）没收到字节就标离线并重连。网络报错立即标离线，服务端正常关流则直接进入同步状态。重连间隔从 1 秒起翻倍，封顶 `MAX_RECONNECT_DELAY_MS`（4 秒），收到快照后重置。

页面恢复可见或触发 `online` 时检查上次收包时间。仍在静默窗口内的正常连接只等剩余时间，已过期、离线或没有连接时立即重连。切换源站会取消旧连接，在页面可见时连接新源站。新连接自带快照，无需额外发 GET。

- 为什么：手机切网常不触发 `online`，连接假活、列表不更新；部分 iPhone 网络还会扣住 SSE 尾帧，见 [../knowledge/ios.md](../knowledge/ios.md)「部分 iPhone 网络路径会扣住 SSE 的上一帧」。列表的运行状态决定"继续"和"发送还是排队"，后端重启后要尽快恢复。
- 代码：`src/features/chat/composables/useConversationActivity.ts` 的 `useConversationActivity`
- 测试：`src/features/chat/composables/useConversationActivity.test.ts`「allows 20s of silence after each activity update or keepalive」「retries an outage at most every 4s, so run states return soon after the server」

### 手机下拉刷新；标题旁的收取状态，自动重连超过 1 秒才显示

手机列表从顶部下拉超过 `PULL_THRESHOLD`（64px）松手，立即重连一次（`sync`），期间列表上方转圈。下拉只读触摸、不移动内容；第一下横向移动算左滑行。桌面不传 `sync`，没有刷新入口。标题旁：离线立即显示"未连接"；非主动的重连显示"收取中"，延迟 1 秒淡入（通常 1 秒内就连上，避免闪烁）；主动下拉期间只转圈。

- 代码：`src/shared/composables/usePullToRefresh.ts`；`src/components/chat/ChatSidebar.vue` 的 `feedStatus`
- 测试：`src/shared/composables/usePullToRefresh.test.ts` 全部用例；`ChatSidebar.test.ts`「labels a reconnect as receiving and a failure as not connected」；1 秒延迟写在 CSS 里，无测试

## 4. 未读与"刚结束"

### 侧栏头像：运行中在动，结束后只对未读的最新运行显示结果

有运行在跑时显示"工作中"；当前打开的条目一律静止（结果在会话自己的计时行里）；其余按最新一个未读运行显示完成或失败，读过回到静止。

- 代码：`src/components/chat/conversationListDisplay.ts` 的 `conversationAgentState`
- 测试：`src/components/chat/conversationListDisplay.test.ts` describe「conversationAgentState」
- 暂缓：侧栏条目显示"等待提问"没有做，后端 activity 没有对应字段。

### 已读回执：看到底、渲染完 250ms 后一次发出

打开的条目渲染就绪（可见、不在加载历史、不在生成、气泡和打字机都放完）并滚到底，250ms 后把可读的运行一次性标已读；失败 3 秒后再试，同一个 run 不重复发。从头看着跑完的运行不必等消息拿到数据库 id。手动标未读的条目，打开后清掉标记。

- 代码：`src/features/chat/composables/useConversationReadReceipt.ts`；`useChat.ts` 的 `readOpened`
- 测试：`src/features/chat/composables/useConversationReadReceipt.test.ts`「acknowledges auto-followed output without waiting for database message IDs」；`src/features/chat/composables/useChat.sessionActions.test.ts`「clears a manual unread mark when its conversation is opened, after history loads」

### 表达"刚结束"，必须先亲眼见过它在跑

短暂保留终态时，只对本地看到过 `running` 的 run 计时，从变成终态那一刻起算，不能按"本地第一次看到"计时，否则每次打开都闪一下几天前的终态。现在只有会话地图这样用，保留 `LIVE_END_HOLD_MS`（3 秒）。

- 代码：`src/components/chat/AgentChatCard.vue` 的 `seenRunning`、`runEndedAt`
- 测试：`e2e/conversation-map-live-state.spec.ts`「打开一个早已失败的会话，不凭空出现终态占位」

## 5. 侧栏与底部导航

### 会话上传目录

开启文件空间时，首次上传在 `Uploads/` 下为会话树分配 UUID。分支复用同一目录，主标题随消息列表中的主线更新。浏览、复制、引用和工具读取始终使用真实路径。旧目录保留原路径，用户自己改名、移动过的目录按实际名称显示。

### 桌面侧栏三态：展开、图标栏、隐藏

列表头部按钮是"隐藏"：列表收走，只留主导航栏（`HIDDEN_SIDEBAR_WIDTH`），以便仍能切到云空间、容器、设置。把手的拖动和点击仍是"展开 ⇄ 图标栏"；隐藏时点把手、键盘切换、向右拖、点导航项都会恢复。隐藏只在桌面生效（桌面的内容区总有东西：会话、草稿或目的页），草稿页上也能用；切换会话不重置，也不持久化。桌面上列表不再有"铺满整行"的形态。改侧栏宽度或折叠逻辑时三态都要覆盖。

桌面消息、文件空间、环境共用一套让位规则。右侧工作区先缩，达到上次手调宽度推算的 35∶65 分界后改缩左栏。手调超过默认宽度时，按默认宽度计算右侧预留空间，避免换到小屏后列表过早消失。打开预览、工具原文或终端时，右侧至少先留 860px。默认宽度下，窗口小于 1060px 时自动隐藏列表，只留 40px 主导航。小于 840px 才让预览盖住中栏，低于 768px 沿用手机全屏。没有预览时，左栏放不下 168px 也会自动隐藏。

自动隐藏时点当前导航项或分隔把手，列表以抽屉浮在工作区上。选中、点击工作区或按 Escape 收回。关闭预览或拉宽窗口后按原来的宽度和展开状态恢复。自动让位不写入偏好。

- 代码：`src/features/chat/composables/useSidebarResize.ts` 的 `hidden`；`src/layout/ChatLayout.vue` 的 `listHidden`
- 测试：`src/features/chat/composables/useSidebarResize.test.ts` describe「useSidebarResize hidden list」；`src/layout/ChatLayout.test.ts`「on desktop something always shows beside the list: it never widens over the row」「on desktop a list mode change mid-step carries on from where the list is」

### 手机用底部浮动导航，打开会话或工作区时让开

视口不超过 767.98px 时，分区切换是浮在两层之上的底部导航条（左侧竖栏在手机上够不着）；打开会话或全屏工作区时收起，回到列表时出现；系统侧滑返回时直接落到终态，不在快照下重播。

- 代码：`ChatLayout.vue` 的 `mobileNavVisible`、`mobileNavRevealed`
- 测试：`src/components/chat/SidebarNavBar.test.ts`「keeps the mobile glass base, its neutral current tab and the desktop selection backgrounds」只测外观；显隐规则无测试

### 多成员 2×2 头像格只画模型图标

2×2 多成员头像格（每格 15–20px，受外框 `overflow-hidden` 裁剪）里，Agent 格只画模型图标（没有模型时画小号 `AgentSymbol`），不画角落角标以免被裁成残片；单头像（列表 32/24px、对话头 28px、消息发言人与输入框回答者 20px）均保留完整头像加 Agent 角标，角标底盘用 `--plate-solid` 与全不透明 `--accent-ink` 保持小尺寸清晰度。

- 代码：`src/components/chat/ModelAvatar.vue` 的 `cellKind`；`src/components/chat/agent/AgentAvatar.vue`
- 测试：`src/components/chat/ModelAvatar.test.ts`、`src/components/chat/agent/AgentAvatar.test.ts`

### 双方文件气泡统一、三类合法路径与在线 CAS 文本编辑

用户发送的文件附件与 Agent 交付的文件统一支持三类合法路径：`space:/<路径>`（文件空间）、`attachment:/<节点>/<序号>`（会话附件）以及焦点机器 / 执行环境文件路径（POSIX 绝对路径、Windows 盘符路径如 `C:\work\a.txt` 归一化为 `/C:/work/a.txt`，以及相对 `work_dir` 的合法文件路径；严格拒绝 `#`、`?`、`//`、`/api/`、`/proc|/sys|/dev`、目录尾部斜杠、未知 URL scheme 与受保护的 `.agents/`）。

独立成段或单换行独占一行的文件链接与图片链接均切分为独立文字气泡与独立文件卡片 / 图片气泡（严格避开围栏/缩进代码块、行内代码、表格、引用块、列表与行内嵌套样式）；混在句子中的文件链接保持行内不拆断，渲染为前置类型图标的可点击小按钮。卡片、行内按钮与右键 / 三点 / 长按菜单均支持「预览」与对应来源操作：

- `space:/<路径>` 严格按路径寻址：前端经只读 `POST /api/cloud-space/resolve-paths` 批量解析元数据并按路径编码 ID（`CloudFile.id`）读取预览与下载，不跟随改名或移动后的文件；文件空间关闭或路径不存在时诚实展示 `[文件不存在]`（逻辑 `file_id` 仅用于引用回输入框）。
- `attachment:/<节点>/<序号>` 始终经分支与附件引用读取预览和下载，保持会话不可变快照语义，未保存时支持「存入空间」。
- 执行环境路径仅按当前分支的权威焦点环境（保留 `environment_id`，不盲目回退到 `mountedMachineIds[0]`）解析，渲染期绝不自动探测或唤醒休眠环境：环境在线时副标题展示「类型 · 大小（若已知） · 环境名」，点击前二次复核状态，支持右侧分屏预览、下载以及（文件空间开启时）预检大小并防覆盖命名转存至 `Downloads/`；环境休眠或设备离线时诚实置灰提示「所在环境已休眠」或「所在设备已离线」，未鉴权或分享视图不发起环境文件请求。

在消息气泡正文划选文字时会浮出跨端「引用」胶囊，点击以 Markdown `> ` 段落插入输入框。

在右侧分屏预览窗（`FilePreviewPane`）与文件空间详情检视器（`SharedFileInspector`）中，文件空间的 Markdown 与纯文本文件（排除 `.agents/` 受保护目录及超出 2 MiB 的文件）均支持在线编辑、Markdown 实时预览切换与乐观并发保存（`PUT /api/cloud-space/entries/{id}/content` 携带 `expected_token`）；大小未知的交付项不会当作 0 字节空文件打开空白编辑器覆盖原内容，保存遇 409 版本冲突时保留当前草稿并提示复制或重新加载最新内容。

### 云空间文件交给浏览器下载

浏览器里的云空间侧栏和预览窗在默认会话 Cookie 鉴权下直接同步点击 `GET /api/cloud-space/files/{id}/download`，点击前不做异步签名往返；服务端按部署形态返回 `302` 重定向至直连存储或流式附件响应，由浏览器接管流式下载和传输报错，页面点击链接后不宣称文件已保存。

桌面应用只能把签名链接交给外部浏览器，因为外部浏览器没有应用的登录身份。必须由客户端添加鉴权头的网页端也会优先请求直连签名链接交由浏览器下载。仅当服务端返回代理模式、签名失败或外部打开失败时，应用才经 `/api/cloud-space/files/{id}/content?download=1` 读取完整的 Blob（桌面端受主机保存接口 64 MiB 上限约束）。外部浏览器接手后的传输错误，应用无法得知。用户取消或明确拒绝访问（`401`/`403`/`404`/`410`）时不再自动回退。

- `src/shared/utils/downloadCloudContent.ts` 供云空间侧栏和预览窗共用。
- `src/features/cloud-space/lib/download.test.ts` 的「downloadCloudFile」和 `src/features/file-preview/stores/filePreviewStore.test.ts` 的「streams a cloud download in the browser without signing or building a Blob」覆盖下载地址、取消、鉴权和主机保存。

## 6. 会话面板

### 用量统计覆盖当前路径

输入、输出、缓存和调用次数包含分叉点之前的父路径，排除兄弟分支。尾页的 `usage_before` 只统计首行之前的轮次，前端加上从首行开始的消息和实时用量。上翻不重复计数，重读尾页时更新边界。地图选点只汇总截至选中节点的路径。上下文圆环仍取最近一次读取上下文的模型调用。

- 代码与测试见 `src/features/chat/usage.ts`、`useChat.pagination.test.ts` 和 `AgentChatCard.contextWindow.test.ts`。

### 在跑的东西从当前分支的工具调用推导；停止按各自的途径

后台任务按 `task_id`、子 Agent 按它跑的分支（`subagentBranchId`）各列一次，最新在前；状态以任务列表或子分支的运行为准，列表到达前调用本身算在跑。已加载消息里的子 Agent 不按 `parent_session_id` 过滤（分叉后共享前缀里的仍可见），找分支只在当前树内匹配 `origin.spawned_by_tool_call_id`（工具调用 id 只在一次回复里唯一）。任务列表由面板和工具卡共用，仅面板打开时随列表返回子 Agent 的来源分支、父运行和当前执行 ID，侧栏外的子 Agent 也能定位。分页未加载完整时从列表补齐当前分支启动的任务与子 Agent，标题头像也用分支应答者补齐。地图选点只看选中路径上的调用。后台执行按当前任务 ID 停止，前台续跑按子分支停止，提供执行 ID 时只停匹配的那次运行。停止中不接受第二次点击，失败显示"停止失败，请重试"。会话面板统一以右上角磁贴浮层打开。

- 代码：`src/components/chat/sessionPanel/sessionResources.ts` 的 `sessionResources`；`useSessionResources.ts`
- 测试：`src/components/chat/sessionPanel/sessionResources.test.ts` 全部用例；`useSessionResources.test.ts`「stops a sub-agent by cancelling its branch's run」

### Monitor 按对话树列出，面板开着才读；下一拍按节拍往后推

Monitor 一块列这个对话根树下的全部 Monitor（子 Agent 建的也算，`GET /api/trees/{tree}/monitors`），以半宽磁贴展示并可钻取详情。磁贴只写个数（"2 个运行中"），不写说明，免得长说明把个数挤掉。只在面板打开时读：打开时、树的活动版本前进时、窗口重新聚焦或联网时各读一次，失败 3 秒后重试，关上就停。每行写说明、节拍和下一拍（"每 10 分钟 · 下次 14:32"、"定时 12月5日 09:00"）、带不带检查命令、已触发次数、最后一次错误，和取消按钮；已结束的收在"已结束 N"下，写结束原因（已完成、已过期、已取消、检查连续失败、环境已不可用、对话已删除、失败）。安静的一拍服务端不推送，所以存下的下一拍可能已经过去：间隔型按 `next_at + k × interval_ms` 推到第一个晚于现在的值，不晚于过期时间（服务端最后一拍就在过期时间），过期时间也已过去就写"检查中"；定时型写"检查中"；面板开着时每 30 秒按当前时间重算。取消走 `POST /api/trees/{tree}/monitors/{id}/cancel`，取消中不接受第二次点击，失败用错误色显示"取消失败，请重试"，下一次读到列表时撤掉（列表说明它现在的状态）。说明为空的行用 Monitor 的 id 当标题。

- 代码：`src/features/chat/composables/monitors.ts` 的 `useMonitors`；`src/features/chat/utils/monitorSchedule.ts`；`src/components/chat/sessionPanel/sessionMonitors.ts`、`useSessionResources.ts` 的 `cancelMonitor`
- 测试：`src/features/chat/utils/monitorSchedule.test.ts` 全部用例；`src/features/chat/composables/monitors.test.ts` 全部用例；`sessionMonitors.test.ts`；`useSessionResources.test.ts` describe「monitors」；`SessionPanel.test.ts`「lists each active monitor with its cadence, command, fires and last error」「folds the ended monitors under 已结束, with why each ended」「opens the Monitor page from its tile and cancels there」
