# 路由、返回与冷启动

本篇管页面级的走动：路由表、应用内返回与系统手势返回、没有路由的全屏覆盖层、冷启动恢复上次会话、鉴权初始化、Service Worker 与失效构建的自救。设置页内部的行为见 [settings.md](settings.md)；会话列表见 [sessions.md](sessions.md)；平台细节见 [../knowledge/ios.md](../knowledge/ios.md)、[../knowledge/webkit.md](../knowledge/webkit.md)。

## 依赖的后端行为

- 前端和 API 同源；凡是要整页跳到服务端的地址（登录 `/api/auth/login`、OIDC 回调）都在 `/api/` 下。
- `GET /api/auth/userinfo` 返回 401 表示确认没登录；网络失败、超时不代表没登录。返回体里的 `sub` 是账号身份。
- 读自己这条分支的历史得到 404，表示这个条目已在别处删除；读历史节点的分支得到 404 不代表条目没了。
- 部署侧给 `/sw.js` 设 `no-store`（仓库里的 `Caddyfile`）。边缘缓存旧 sw.js 会让浏览器一直用旧的预缓存，入口 chunk 404 后永久白屏。
- 出处：旧后端仓库的前端契约文档第 1–3 节、第 18 节第 25 条。

## 1. 路由表

### 所有整页路由都挂在 `/chat` 下

列表 `/chat`，会话 `/chat/c/:id`，新会话草稿 `/chat/draft/:key`，设置 `/chat/settings/:section?/:sub*`，旧地址 `/chat/models` 和设置的 `?tab=` 重定向到对应的设置分区。新增整页路由一律放在 `/chat/*` 下，不做兄弟路径。

- 为什么：主屏 web app 的路径离开启动路径的前缀，地址栏就会一直显示，见 [../knowledge/ios.md](../knowledge/ios.md)「路径离开启动路径的前缀，地址栏就会一直显示」。
- 代码：`src/router/chatRoutes.ts` 的 `chatRoutes`；`src/shared/composables/useDestinationNav.ts` 的 `legacySettingsRedirect`
- 测试：`src/router/chatRoutes.test.ts`「redirect /chat/models to the section its tab is now, keeping the rest of the query」「redirect an old settings tab link to its own section」；"只在 `/chat/*` 下"本身无测试

### 每个会话是一条路由，ChatLayout 跨路由复用

会话层进了浏览器历史栈，所以系统侧滑返回、安卓返回键都是从会话回到列表。`/chat`、`/chat/c/:id`、`/chat/draft/:key`、`/chat/settings` 解析到同一个 `ChatLayout`，根 `<router-view>` 没有 `:key`，切换时不重挂，聊天状态和 watcher 都留着。主应用和体验回放的 frame 共用这份路由表。

- 为什么：iOS 主屏 web app 的边缘侧滑就是 `history.back()`，不需要自写手势，见 ios.md「系统边缘侧滑返回就是 `history.back()`」。
- 代码：`src/router/chatRoutes.ts`；`src/router/index.ts`
- 测试：`src/router/chatRoutes.test.ts`「resolve every chat path the same way in both routers」「navigate in the frame without any auth or admin guard」

### URL 是"打开了什么"的唯一来源

路由驱动 store：进 `/chat/c/:id` 选中该会话，进 `/chat/draft/:key` 打开那份新会话草稿（这时没有选中的会话），进 `/chat` 清空选中；设置页路由不碰 store。store 驱动路由：显示的东西变化时 push 它所在的地址（`shownLocation`），但在设置页上不动路由（冷启动恢复不会把用户从设置页拽走）。

地图上选中的节点，以及编辑、重试、从节点发送在 202 之前，都是原会话上的一层视图（见 [conversation-tree.md](conversation-tree.md)）：原会话仍是打开的会话，地址就是它自己的 `/chat/c/<原 id>`，视图没有自己的地址，也不压历史；从设置返回落在原会话地址时它照旧显示，打开别的东西就不再显示。202 给出新分支、视图还在屏上时 push `/chat/c/<新 id>`，历史是 `[…, 原会话, 新分支]`。视图显示时点原会话自己的行，路由会丢掉同地址的 push，`openConversation` 就直接再打开一次原会话，原会话显示它自己（地图节点视图也一样）。

桌面上列表旁边总有东西：`/chat` 当场 replace 成空草稿的 `/chat/draft/<key>`，所以桌面的历史栈里不留 `/chat`；删掉开着的会话、或 404 时照旧 push `/chat`，桌面因此落在空草稿上，手机落在列表上。手机上 `/chat` 仍是列表首页，草稿是压上去的一层，返回回到列表。从手机列表跨到桌面时同样当场打开空草稿。

草稿发出第一条消息、服务端的 202 带回分支 id 时，如果地址还是这份草稿的 `/chat/draft/<key>`，就 replace 成 `/chat/c/<真 id>`；用户已经离开这份草稿的，不动地址。之后（返回、前进）再打开这个已用过的 key，直接 replace 成它变成的会话。草稿的 key 只在前端用，不发给后端，体验录制里也只记成固定的 `/chat/draft/new`（见 [runs.md](runs.md) 第 8 节）；本标签页不认识的 key（空草稿刷新后、新标签页里打开）当作同 key 的新空草稿，画面不跳。

上一版的新会话还没发出时，字存在 `local_<时间戳>` 这个临时会话 id 名下，地址是 `/chat/c/local_<时间戳>`。现在没有这种会话了，路由打开这样的地址时，把那个 key 下存着的字搬进一份新草稿（`moveComposer`），地址 replace 成这份草稿的；什么都没存的，replace 成 `/chat`。不这样做，这个地址会被当成真会话去读，404 后连字一起删掉。

- 为什么：两边都先比较再动作，才不会互相回声成环；用 replace 换掉用过的草稿，返回手势才不会落在一份已经不存在的草稿上。桌面的 `/chat` 不留在栈里，返回才不会退到一个马上又被替换掉的地址。
- 代码：`src/features/chat/composables/useConversationRoute.ts` 的 `useConversationRoute`、`shownLocation`、`openConversation`；`src/features/chat/stores/draftStore.ts` 的 `open`、`adopted`；`src/features/chat/stores/chatStore.ts` 的 `setActiveConversation`
- 测试：`src/features/chat/composables/useConversationRoute.test.ts`「carries the previous release’s unsent new-conversation text into a draft, in its place」「a previous release’s new-conversation address with nothing kept opens /chat」「REPLACES (not pushes) a draft with the branch its first message opened」「stays where the user went when a draft left behind is adopted」「on desktop, /chat shows the empty draft beside the list, in place of /chat」「on the phone, /chat is the list: nothing is open」「opens the draft named in the URL; an unknown key as a new empty draft」「on desktop, the open conversation going away (a delete) leaves the empty draft」「places what is shown: a conversation at its address, a new draft at its own, nothing at the list」「does not leave a destination route when the active id is set (cold-start restore)」，以及 describe「a fork on the phone」「a fork on desktop」下全部用例

### 设置是目的页，不是模态框；进出都走路由

设置是 `ChatLayout` 内容区按路由名切换出来的页面。直接从设置路由启动时，路由等设置的面板 chunk 也加载完才落地，面板和布局一起出现。离开设置的出口：侧栏导航点击同时切视图并 `leaveDestination()`（有未保存修改时可被拦下，侧栏停在原来的分区）；在设置页点新建会话时显式路由到空草稿。`leaveDestination` 回到设置下面开着的东西所在的地址（`shownLocation`：会话或草稿；盖着视图的会话仍是打开的会话，回到它的地址，视图照旧显示），都没有就回列表（桌面上即空草稿）。只有删除确认这类瞬时操作用 `BaseDialog`。`ChatCard` 不引用路由，要去设置时发 `open-settings` 事件，由 `ChatLayout` 处理（这样测试能裸挂载 ChatCard）。

- 为什么：模态会打断操作并锁住画布；复用同一个 `ChatLayout` 实例，聊天状态不被拆掉。光切视图不改路由，内容区会卡在设置页。
- 代码：`src/shared/composables/useDestinationNav.ts` 的 `isDestination`、`leaveDestination`；`src/layout/ChatLayout.vue` 的 `handleNavigate`、`handleCreateConversation`
- 测试：`src/router/chatRoutes.test.ts`「land on settings only once its panes have loaded, so they render with the layout」；`src/shared/composables/useDestinationNav.test.ts`「leaveDestination returns to where what is open underneath lives: %s」；`useConversationRoute.test.ts`「is still shown on leaving settings for its source’s address」；`src/layout/ChatLayout.test.ts`「the new-conversation button opens the empty draft, from a settings destination too」

### 桌面主导航保持右侧对话连续，按需才切整页目的页

桌面上点击左侧主导航（消息 / 文件空间 / 环境）优先只切换左侧抽屉列表，不顶掉右侧玻璃窗里的当前对话；只有在列表里点选明确需要详情页的目标（例如环境条目、`.agents` 管理项、或文件空间树头的「管理」入口）以及点击「设置」时，才切换到整页目的页。

桌面点击文件空间左侧树里的文件时，若当前在对话中，直接在右侧分屏预览（`FilePreviewPane`）里打开该文件；悬停或聚焦「引用」以及把文件拖进输入框时，直接以结构化附件卡片加入当前输入框，不离开当前对话。

桌面进入「设置」时，左侧列表槽显示设置分区列表（`SettingsList`），右侧玻璃窗仅显示对应设置详情，不再出现三栏重复。手机端沿用原有路由导航行为。

### 主导航记住各自上次打开的位置

在同一标签页内切换功能，消息回原会话或草稿，文件空间回上次目录，环境回上次选中的设备或工作区及其选项卡，设置回上次分区和下钻页。文件空间和环境记住打开的文件，回来时重新读取预览，聊天附件独立保留。关闭预览或返回上一级后，以新位置为准。

只记成功到达的页面。直接链接和明确指定目标的操作优先，设备配对等一次性操作不重放。刷新页面仍按当前地址和原有冷启动规则打开。

### 我的电脑

选择本机或已配对的电脑，文件页默认打开该设备的工作目录。终端在这台电脑上启动，使用设备自己的 Shell。文件读写和命令按设备进程的用户权限执行，工作目录只是起点。只有设备所有者能直接访问，离线时暂停文件和终端操作。

## 2. 返回

### 应用内返回一律走 `backInApp`，其余 pop 都算系统手势

应用内任何返回都调 `backInApp(router)`，不直接 `router.back()`。不是它发起的 pop（iOS/安卓边缘侧滑、浏览器前进后退）判为原生，只影响这一次导航的首帧：手机上的滑轨、会话卡、列表错开入场和底部导航直接落到终态，afterEach 后两帧自动清除。

- 为什么：系统已经播过一次页面快照动画，真实 DOM 再播一遍转场，就会在快照下面重播。直接 `router.back()` 会被当成手势，吞掉应用内的转场。
- 代码：`src/shared/composables/useNativeTraversal.ts` 的 `backInApp`、`useNativeTraversal`；`src/layout/ChatLayout.vue` 的 `instantBack`；`src/components/settings/SettingsPages.vue`
- 测试：`src/shared/composables/useNativeTraversal.test.ts`「flags a back or forward pop the app did not start for its first paint only」「treats the in-app back as animated」；`src/layout/ChatLayout.test.ts`「lands on the settings list without replaying motion after an edge swipe」「keeps the animated reveal for the in-app back button」

### 列表按钮总是回到列表，滑动在点击当下就开始

上一条历史就是 `/chat` 时用 `backInApp` 退回去，否则 push `/chat`（比如深链直接进的会话、从设置来的）。返回滑动在点击这一刻开始，不等 `history.back` 的 popstate 回来。

- 为什么：用户点的是"列表"，不是"上一个会话"；等 popstate 会让按钮反应慢一拍。
- 代码：`useConversationRoute.ts` 的 `goBack`；`ChatLayout.vue` 的 `goBack`、`programmaticBack`
- 测试：`useConversationRoute.test.ts`「goBack falls back to the list when deep-linked straight into a conversation」「the list button reveals the list rather than the previously visited conversation」；`ChatLayout.test.ts`「starts button-back motion before the browser completes history navigation」「on the phone a draft is a layer over the list, again after the button back」

### 手机上离开的会话卡停在列表旁，滑走后丢掉渲染内容

手机回到列表后，会话卡仍挂载在屏幕外（或在列表旁露出一截）；滑出完成后（或兜底计时到）用 `v-show` 藏起它的内容，组件不卸载。系统手势返回时，第一帧实时画面仍保留内容；露出的卡从不藏；重新打开时同一帧恢复。停着的卡就是离开时显示的那个：会话（盖在上面的视图随离开让位，地图节点的也一样，卡上是会话自己），或新会话草稿；草稿的第一条消息还在路上时离开，202 到了卡就换成它变成的会话（用户的气泡和正在写的回复），不回到空白的开场画面。

- 为什么：WebKit 要等实时渲染树长到离开时的一半才撤掉侧滑快照。屏幕外整段长会话都算进渲染树，从长会话切到短会话再侧滑返回时，快照会盖满 3 秒，期间点按落在下面的实时页面上。见 [../knowledge/webkit.md](../knowledge/webkit.md)「快照什么时候撤掉」。
- 代码：`ChatLayout.vue` 的 `parkedContentHidden`、`hideParkedContent`、`sheetSnaps`、`displayedConversationId` / `displayedDraftKey`（及跟随 `drafts.adopted` 的那个 watch）
- 测试：`ChatLayout.test.ts`「keeps the card rendered while it slides away, then drops it」「keeps the card for the first live frame after an edge swipe」「never drops a card that peeks beside the list」「on the phone, a conversation left for the list with a fork over it waits there as itself」「on the phone, a draft left for the list in flight shows what its 202 made of it」
- 暂缓：开着"露出上一个会话"时，长会话切短会话再返回仍要等满 3 秒（露出的卡不藏）。待核实：代码里露出的卡确实从不藏，但没有在模拟器上复测等待时长。

### 没有自己路由的全屏覆盖层用 `useHistoryLayer`

覆盖层开着时，它在当前 URL 上占一条历史记录（`state[key]`）；系统返回就关掉它，下面的页面不动；应用内关闭用 `backInApp` 退掉这条记录；关掉后还有东西开着，就再压上一条。文件预览、工具原文和容器终端按打开先后组成工作区栈（`layout/useWorkspaceSlot.ts`），在手机上共用一层 `workspace`：返回等于点 ×，依次关闭栈顶面板并露出下一层（例如在工具原文里点“查看保存内容”打开文件预览，关闭预览回到工具原文；终端先关当前标签），栈空才收起。这类全屏面板在手机上都让出安全区。

- 为什么：只有 store 状态没有历史层时，侧滑会让下面的页面后退，覆盖层退不出去。
- 代码：`src/shared/composables/useHistoryLayer.ts`；`src/layout/useWorkspaceSlot.ts`（`useHistoryLayer('workspace', …)`）；`FilePreviewPane.vue`、`ToolSourcePane.vue`、`ContainerTerminalPane.vue` 的安全区内边距
- 测试：`src/shared/composables/useHistoryLayer.test.ts`「closes on back and leaves the page beneath where it was」「gives the entry back when closed in-app, so back is never a dead step」；`src/layout/useWorkspaceSlot.test.ts`；`ChatLayout.test.ts`「closes the terminal first, then the preview it was opened over」「closes a file preview opened over tool source first, then the tool source beneath it」

## 3. 冷启动

### 冷启动直接打开上次开着的会话，列表垫在它下面

从 `/` 或 `/chat` 启动、且存着 `lastConversationId` 时，在 `app.use(router)` 之前同步改写历史：先 replace 成 `/chat`，再 push `/chat/c/:id`。首帧就是会话，返回手势落到列表（桌面上即空草稿）。改写前不等任何帧，也不在等待期间加载路由 chunk 或插样式表。从其他路径启动不动。`lastConversationId` 只在打开真实会话时写入，打开草稿（这时没有选中的会话）、演示会话或回到列表时删除。

- 为什么：主屏 web app 在页面有内容或 `load` 之前不出帧，任何帧等待都会把会话拖到 `load` 之后（设备上多 0.7–1.8 秒）。代价是第一次侧滑返回看到的快照是 `/chat` 离开时拍的，那时什么都没画，是纯白，直到列表替换它；这一点已接受。见 [../knowledge/webkit.md](../knowledge/webkit.md)「第一次提交帧之前 push，快照是纯白」。
- 代码：`src/router/restoreLastConversation.ts` 的 `restoreLastConversation`；`src/main.ts` 中它在 `app.use(router)` 之前的调用；`src/features/chat/composables/useChatShell.ts` 中 `watch(activeConversationId)`
- 测试：`src/router/restoreLastConversation.test.ts`「reopens the conversation left open at once, with the list underneath it」「leaves any other start alone」；`src/features/chat/composables/useChatShell.test.ts`「does not persist a draft (no conversation is active) or the demo」

### 上次会话的历史先从本地缓存画出来，再强制刷新对账

只缓存一个会话的一条分支，按账号隔离，超过 100 万字符不缓存（`MAX_CHARS`）。打开时先用缓存画，同时照样强制请求历史，回来后在已显示的对象上原地更新（没变化就什么都不写）。网络失败时保留缓存画面。回到列表不清缓存，直到另一个会话替换它。目录、渠道的同步遮罩（`StoreSyncOverlay`）只用在设置页，不盖会话页。

- 为什么：冷启动不等网络就能看到内容；原地更新避免整屏重渲染和入场动画重播。会话页加遮罩会让每次冷启动都转一圈，模型药丸自己会表达加载和失败（见 [composer.md](composer.md)）。
- 代码：`src/features/chat/lastConversationCache.ts` 的 `readLastConversationMessages` / `writeLastConversationMessages`；`src/features/chat/composables/useChat.ts` 的 `loadSessionMessages`
- 测试：`src/features/chat/lastConversationCache.test.ts`「misses for another account signed in on the device」；`src/features/chat/composables/useChat.lastConversation.test.ts`「shows the cached history at once, then the loaded one, and resumes its run」「keeps the cached history on screen when the network fails」；`useChatShell.test.ts`「remembers the list destination without clearing the last conversation history」

### 只有条目自己的分支 404 才从列表删掉

读历史得到 404 且 `sessionId === conversationId`（读的是条目自己那条分支）时，当作别处删了，从列表移除，开着的回到列表（桌面上即空草稿）。读历史节点的分支得到 404 不删条目。403 显示"无权访问该会话"。

- 为什么：一条分支可以单独被删，不能因此把整个条目删掉。
- 代码：`useChat.ts` 的 `loadSessionMessages` 中 404 分支调 `chatStore.removeConversation`
- 测试：`useChat.lastConversation.test.ts`「drops an open conversation deleted elsewhere, back to the list」「keeps the entry when only a historical branch it shows is gone」

## 4. 鉴权初始化

### 普通导航有缓存身份就不等网络，只有 401 才算没登录

浏览器直接跳到 `/api/auth/login`。登录请求只用 `return_to` 指定同源返回地址。原链接有查询参数或片段时，当前标签页将它们保存十分钟，返回地址只带路径和一次性标记。跨源或含用户名、密码的返回地址会被丢弃，登录请求不带参数。

设备配对链接是例外。直接打开链接或从登录页返回时，导航都等 `/userinfo` 检查结束。返回时路由初始化先恢复原链接，将配对参数留在内存。守卫只检查是否有待处理的配对，设备页取走一次，确认支持配对后才预览，批准仍需用户操作。

普通导航在本地有上次的用户信息（`authUser`）时立即放行，后台再校验；没有缓存时阻塞到 `/userinfo` 返回。结果按三类处理：401 清身份缓存、跳登录（带 `return_to` 回到原页）；网络或超时失败且有缓存，沿用缓存身份；网络或超时失败且无缓存，标记"待确定"并放行，不跳登录，等后续接口真的返回 401 再跳。`/userinfo` 只对网络和超时重试 2 次、间隔 400ms。401 后用 `accountOwner` 保留缓存归属。同号重登回到原草稿时，输入框和侧栏立即显示原文，无需再刷新。换号清空聊天状态、模型、渠道和电脑列表。登出清缓存并作废在途身份校验。

- 为什么：手机冷启动刚解锁或切网时请求还没出设备就失败，曾被当成掉登录，几乎每次冷启动都重登。首帧等 `/userinfo` 在死连接上最坏要白屏 30 秒。
- `src/shared/lib/loginReturn.ts` 的 `browserLoginPath` 和 `restoreLoginReturn` 负责登录往返。`src/features/auth/composables/useAuth.test.ts` 覆盖无参数登录和配对参数恢复，`src/router/index.test.ts` 覆盖无缓存时的登录目标和配对导航。
- 代码：`src/features/auth/composables/useAuth.ts` 的 `initAuth`；`src/router/index.ts` 的 `beforeEach`；`src/shared/api/auth.ts` 中 userinfo 的 `retryCount`
- 测试：`src/main.test.ts`「restores the composer and draft row on the first page after signing back in」；`src/features/auth/composables/useAuth.test.ts`「网络错误时标记为待确定（不应跳登录）」「有缓存但后台校验 401：清缓存、置未认证并跳登录」「有缓存但后台校验网络失败：沿用缓存身份，不跳登录」；`src/router/index.test.ts`「有缓存身份：/userinfo 未返回时首次导航即完成（首帧不等网络）」

## 5. Service Worker 与构建

### 预缓存只放启动图，`/api/` 与 `/dl/` 跳转不走缓存壳

预缓存只放入口、`ChatLayout` 的静态依赖、它懒加载的面板，以及启动时动态加载的 SW 注册模块；其余 `/assets` 走运行时 CacheFirst 缓存 `lazy-assets`。新增启动关键路由组件要并进 `collectBootAssets` 的根，根的数量对不上时构建直接失败。`navigateFallbackDenylist: [/^\/api\//, /^\/dl\//, /[?&]__reload=/]`，同源服务端整页跳转（`/api/`）、安装包/脚本下载路径（`/dl/`）与带 `__reload` 标记的强制刷新都直连网络，不回退到缓存壳。SW 只在生产构建里注册。

- 为什么：Workbox 串行安装预缓存，懒 chunk 每次部署都换哈希，全量预缓存等于每次部署后几十个串行下载。不排除 `/api/` 和 `/dl/` 的话，SW 会把登录跳转或同源安装包下载拦截成前端壳（下载直接落入前端 404）。漏掉 SW 注册模块，部署后第一次启动会走失效构建自救而不是正常更新。
- 代码：`vite.config.ts` 的 `collectBootAssets`、`BOOT_ROUTE_COMPONENT`、`BOOT_DYNAMIC_CHUNKS`、`preloadBootRoute`、`VitePWA` 的 `workbox` 配置；`src/main.ts` 的 `virtual:pwa-register`
- 测试：无测试（构建期断言，`bun run build` 时生效）

### 新版本只在空闲时刷新

新 SW 接管后，页面在空闲时才刷新：本页有流在显示，还有一次发送没被受理（草稿或会话上的视图发出的那一轮，在等默认电脑的读取或 202），或本标签页的浏览器执行器还在替别的标签页或设备跑模型请求时，先挂起，空闲后刷新一次。没被受理的发送在 202 时交给它分支的流，中间没有空闲的一刻。SW 更新回调里用到的模块全部静态导入。

- 为什么：刷新会切断用户正在读的回复、丢掉还没被受理的那一轮，或中止别处正在跑的请求。新 SW 已清掉旧预缓存，回调里懒加载模块会 404，刷新永远不触发。
- 代码：`src/main.ts` 的 `onNeedReload`；`src/shared/services/serviceWorkerUpdate.ts` 的 `reloadWhenIdle`；`src/features/chat/stores/chatStore.ts` 的 `isStreaming`、`unadmittedSends`；`useChat.ts` 中 `executeStream` 的 `adopt`
- 测试：`src/shared/services/serviceWorkerUpdate.test.ts`「reloads immediately when idle」「keeps the update pending while an executor serves another tab」；`src/features/chat/stores/chatStore.test.ts`「a send not admitted yet counts as streaming」；`src/features/chat/composables/useChat.drafts.test.ts`「counts as streaming from the send to its run’s end, with no idle moment at the 202」

### 失效构建自救：先探测源站，清理设超时，最多刷新两次

`index.html` 内联脚本捕获 `/assets/*.js|css` 加载失败；懒 chunk 失败（`vite:preloadError`、路由组件 chunk 错误）也转交给它。60 秒窗口内第一次失败用同路径 `?__reload=<时间戳>` 跳过 SW 导航缓存壳直连网络刷新（保留 `/chat/*` 前缀避免 iOS 主屏弹出地址栏，并在新页启动前同步清除该参数）；第二次并行注销 SW 与清理 Cache Storage（最多等 1.5 秒兜底，防止 Safari SW 进程卡死导致永远无法刷新）后再刷新；第三次放弃；同一页的多路上报只算一次。设置页底部的手动强制刷新复用同一套 1.5 秒超时清理与 `?__reload` 刷新逻辑。标了 `data-optional` 的资源（Windows 的中文字体样式表）失败不触发：它可有可无，失败时页面照常用下去。刷新前先 `HEAD /index.html?stale-probe=<时间戳>`（no-store，3 秒超时），源站 2xx 才刷新，离线或源站异常时不刷新也不消耗次数；若 3 秒超时且在线、受 SW 控制时连本地 `sw.getRegistrations()` 也卡住超过 800ms，则判为 SW 守护进程死锁，直接触发带 `?__reload` 的刷新脱困。没有 sessionStorage 时不自动刷新。

- 为什么：旧预缓存里的 index.html 引用的入口已被源站删掉时，打包代码根本跑不起来，只有内联脚本能救。Vite 对任何失败的动态 import（即使被 catch）都会派发 `vite:preloadError`，不先探测的话离线会刷新加注销 SW，把离线应用弄没。Safari/WebKit 偶发 SW 线程卡死时，`getRegistrations()`、`unregister()`、`caches.keys()` 和受控页的 `HEAD` 探测都可能无限挂起，必须并行清理、限时兜底并通过 `?__reload` 绕开预缓存壳。
- 代码：`index.html` 的 `<script id="stale-build-recovery">`（`__recoverStaleBuild`、`__forceRefresh`）；`src/shared/lib/staleBuildRecovery.ts` 的 `installStaleBuildRecovery`、`isChunkLoadError`、`forceRefreshToLatest`；`src/components/chat/SettingsList.vue` 的 `forceRefresh`
- 测试：`src/shared/lib/staleBuildRecovery.test.ts`、`src/components/chat/SettingsList.test.ts`

### 主屏 web app 的根盒高度用 `100lvh`

`display-mode: standalone` 下 `html, body` 高 `100lvh`；浏览器标签页里保持 `100%`。顶部 `black-translucent` 状态栏下的系统模糊带保留现状，列表标题不下移。

- 为什么：standalone 视口有满屏和短一截两种状态，`100%` 和 `dvh` 跟着视口自洽，可能一直停在短的那种，底部空出一条。见 [../knowledge/ios.md](../knowledge/ios.md)「视口高度有两种状态，根盒放得进短的那种就一直保持短」。
- 代码：`src/assets/styles/base/base.css` 的 `@media (display-mode: standalone)`
- 测试：无测试（模拟器只能验证到它碰巧落在的那一种状态，要真机读数）
