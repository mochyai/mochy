# 输入框

本篇管聊天页底部的输入框：打字与发送、iOS 键盘、图片附件、模型药丸与选择记忆、思考档位控件、发送受阻的表达、草稿时的渠道提示、窄屏工具栏。运行中发送进收件箱、停止和"继续"按钮见 [runs.md](runs.md)；设置页里的思考档位梯见 [settings.md](settings.md)；动效数值见 [../motion.md](../motion.md)。

## 依赖的后端行为

- `GET /models/{id}/route` 预览下一次请求会走哪个渠道。它和真实发送用同一份候选列表，所以只能预测"连不上"（电脑离线、浏览器执行器未连）；网关 503 这类只能在发送后由切换提示告知。后端没有这个接口时前端什么都不显示。
- 图片先上传拿到 `s3Key`，消息里只带它：发送的 `message` 是纯文字的 `{content}`，或带图时的 `{parts}`，图片部分是 `{t:'image', key, mime}`，和历史返回的部分同一种格式。只有没有 key、只有图片数据的历史图重发时才是 `{t:'image', data, mime}`；上传失败的附件留在输入框里等重试，不会发出去。历史里的图片给 `key` 和预览用的签名 URL 或内联数据：预览只用于显示，编辑重发只带 `key`。前后端对拍的样例在 `internal/run/httpapi/testdata/web-messages.json`。
- 出处：路由预览和“消息里只带 key”来自旧后端仓库的前端契约文档第 5 节、第 17 节；发送的消息格式以 `internal/run/httpapi` 和上面的共享样例为准。

## 1. 打字与发送

### 回车发送，输入法组合中的回车不发送

不按 Shift 的 Enter 发送，Shift+Enter 换行；`isComposing`、`keyCode 229` 或 compositionstart/end 维护的标志任一为真时，Enter 只确认候选词。

- 为什么：中文输入法确认候选词也是 Enter，不挡就会把半截拼音发出去。
- 代码：`src/components/chat/ChatInput.vue` 的 `handleKeydown`、`handleCompositionStart`
- 测试：无测试（组合态分支）

### 软键盘的回车键标成"发送"

非编辑态的 textarea 带 `enterkeyhint="send"`；编辑态是 `enter`。不要改成"触屏上回车一律不发送"。

- 为什么：不标的话，iOS 第三方输入法轻点回车和长按换行发出的事件完全一样，长按换行会被当成发送。见 [../knowledge/ios.md](../knowledge/ios.md)「第三方输入法区分"发送"和"换行"要靠 `enterkeyhint="send"`」。
- 代码：`src/components/chat/ChatInput.vue` 模板里的 `:enterkeyhint`
- 测试：`src/components/chat/ChatInput.test.ts`「asks the keyboard for a send key」「keeps a long-press newline in the draft instead of sending」

### 草稿按会话或新会话草稿保存，刷新不丢

输入框按它的键（`composerKey`）存未发送的文字：已有会话用会话 id，新会话用它草稿的 key（只在前端用，见 [navigation.md](navigation.md)）。可以同时开好几份新会话草稿，各有各的字和图。文字存在 sessionStorage，按账号分键；刷新后恢复，发送后清掉；删会话或登出时清掉。有字的新会话草稿本身（key 和它第一次有字的时刻）也存一份，刷新后连同它的字回来；空草稿、还在发送或失败的那一轮、图片不存（和以前的临时行一样）。地图节点，以及编辑、重试、从节点发送在 202 之前，是原会话上的一层视图，输入框就是原会话的（键是原会话 id），视图来去都不搬字：视图的请求在路上时打的字和传的图留在原会话名下，202 时画面换到新分支，这些不跟过去（换到新分支的输入框按切换会话处理）；请求还没发出就被停止时字退回原会话的输入框；请求没等到 202 就结束（被拒、失败、发出后被停）的视图，它用户那一轮的字和图片在视图走时退回那里，不管是先在屏上结束、后被离开，还是先被离开、后在屏外结束，都只退一次（见 [conversation-tree.md](conversation-tree.md)）；地图上 Fork 或重试顶掉它也算离开，退回的那一轮照样排在框里的字前面：Fork 填进的节点原文和图片接在它后面，重试清空输入框后框里只剩它。新会话的第一条消息被受理（202）时，草稿的输入框就是新会话的输入框接着用：输入框在屏上的，框里的字、图和还在上传的图原样留着，只改存到新会话名下，不当成切换会话（不会把图标成「上传已中断，请重试」）；草稿当时不在屏上的，它存着的字、图和待退回的内容移到新会话名下（`moveComposer`）。草稿的 key 之后不再收字。上一版把新会话没发出的字存在 `local_<时间戳>` 名下，打开那个旧地址时字搬进一份新草稿（见 [navigation.md](navigation.md)）。发送被挡住（如配置未就绪）时文字留在框里，恢复后只发一次。撤回的排队消息退回输入框时，排在正在打的字前面。

- 为什么：发送被挡、切会话、刷新都不能让用户丢字。
- 代码：`src/features/chat/composerDraftStorage.ts` 的 `readComposerDrafts` / `clearComposerDrafts`；`src/features/chat/draftStorage.ts`；`src/features/chat/stores/draftStore.ts`；`src/features/chat/stores/chatStore.ts` 的 `moveComposer`（新会话草稿的 202 和上一版 `local_` 地址用）、`restoreToComposer`、`giveBackTurn`；`ChatInput.vue` 的 `composerKey` watch（`drafts.adopted` 那一行）、`restoreQueuedInput` 和 `draft` 事件
- 测试：`src/components/chat/ChatInput.test.ts`「restores an ordinary draft after a page reload and clears it after sending」「retains text and draft on blocked Enter, then sends once after recovery」「puts withdrawn text ahead of what is being typed and saves the draft」「a turn given back as a text is set comes ahead of it, nothing of either lost」「keeps what was typed when a draft becomes its branch」；`src/components/chat/ChatInput.upload.test.ts`「keeps the composer going, an upload in flight included, under the branch alone」；`src/features/chat/stores/draftStore.test.ts`「keep their own unsent text, each listed under it」「one with text is back after a reload; an empty one is not」；`src/features/chat/composables/useChat.drafts.test.ts`「keeps what is typed meanwhile, which moves to the branch」「failing unseen, it goes and gives its user turn back to its source’s composer」「rejected while shown, then left: gone, its user turn back in the source’s composer」；`src/features/chat/composables/useConversationRoute.test.ts`「carries the previous release’s unsent new-conversation text into a draft, in its place」；`src/features/chat/composables/useChat.machineMount.test.ts`「a send from the demo stopped before it goes out gives the screen back to the demo, its text in the demo’s composer」


## 2. iOS 键盘

### 点发送按钮不收键盘

发送按钮上拦的是 `mousedown`（`@mousedown.prevent`），输入框不失焦，键盘留着，和键盘上的"发送"键一致。不能改成拦 `pointerdown`。

- 为什么：收键盘会让视口变化、整页重排，正是发送那一下跳动的来源。iOS 的失焦发生在点按之后合成的 mousedown 上，见 [../knowledge/ios.md](../knowledge/ios.md)「点按钮时输入框在合成的 mousedown 上失焦」。
- 代码：`ChatInput.vue` 发送按钮的 `@mousedown.prevent`
- 测试：`src/components/chat/ChatInput.test.ts`「keeps the input focused, and so the keyboard open, when the send button is tapped」

### 第一次点进输入框不让页面平移

iOS 上一次轻点（未移动超过 10px、500ms 内）在 `touchend` 里取消原生聚焦，同步 `focus({ preventScroll: true })`，并在这一个任务里把 textarea 设成透明，下一个任务还原。

- 为什么：WebKit 第一次弹键盘时会无视 preventScroll 把固定布局的应用平移，并拍一张"露出输入框"的快照；透明的输入框不进这张快照。聚焦必须留在触摸手势里，否则键盘不弹。
- 代码：`ChatInput.vue` 的 `handleTouchStart` / `handleTouchEnd` / `restoreVisibility`
- 测试：`src/components/chat/ChatInput.test.ts`「cancels native tap focus and focuses synchronously without scrolling」「hides the first-focus reveal snapshot and restores the input next task」

### 键盘开合只重排一次，其余靠 transform 跟随

触屏设备上，键盘开合时只改 `#app` 的高度（重排一次），输入框（连同上方的浮动 dock）、贴底的消息和"回到底部"按钮用 transform 从原位置跟到新位置；贴底的读者仍在底部，翻历史的读者停在原来那条消息。会话地图打开时不做。桌面不挂任何监听，交给 CSS。

- 为什么：每帧改整个应用的高度会让长会话每帧重排重绘，手机上掉帧。
- 代码：`src/shared/composables/useVisualViewport.ts` 的 `initVisualViewportFix`、`animateChatResize`；DOM 标记 `data-keyboard-composer` / `data-keyboard-scroll` / `data-keyboard-content` / `data-keyboard-dock` / `data-keyboard-bottom-button`
- 测试：`src/shared/composables/useVisualViewport.test.ts`「relayouts once and moves the composer and pinned messages from where they were」「leaves a history reader at the same message position」「moves a floating dock as one piece with its composer」

### 空会话的问候和水印不随键盘移动

手机上键盘开合时，空会话的标题、副标题和水印按没有键盘时的窗格高度排版，每一帧都不动：键盘把输入框推上来，停在问候下面；水印留在原处，键盘开着时被键盘盖住。键盘开着发出第一条消息，气泡长在问候上方的空白里，不压到标题。

- 为什么：键盘只盖住下半屏，问候不用让位；按可见区域重新居中，标题会正好落在第一条气泡出现的位置。标题按整个窗格的 1/3 放、输入框长高时不动，也是同一个理由。
- 代码：`useVisualViewport.ts` 的 `keyboardInsetStyle`（`--keyboard-inset`，只绑在这两个元素上；写在 `#app` 上，每次键盘开合整个会话都要重算一次样式）；`src/components/chat/emptyScreen/EmptyGreeting.vue`、`EmptyWatermark.vue`；`ChatCard.vue` 滚动视口的 `overflow-clip`（水印越出窗格的部分不会在外层留下可滚范围，iOS 显示光标时会去滚这类范围）
- 测试：`useVisualViewport.test.ts` describe「keyboard inset」全部用例；`e2e/empty-screen-keyboard.spec.ts`「on a phone, the keyboard leaves the greeting and the watermark where they are」

### 键盘打开时文档不能被拖动

`html` 上 `overscroll-behavior-y: none`。

- 为什么：键盘开着时文档有一段可滚范围，列表到底再上滑会拖动整个文档并回弹，`#app` 的视口修正跟不上，整页抖。见 [../knowledge/ios.md](../knowledge/ios.md)「键盘打开时文档有一段可滚范围」。
- 代码：`src/assets/styles/base/base.css` 的 `html { overscroll-behavior-y: none }`
- 测试：无测试（只能在 iOS 模拟器或真机验证）
- 暂缓：键盘上方的浮动表单辅助条盖住发送按钮下半部分，`visualViewport` 不计入它，尚未处理（见 ios.md 同名条目）。多行消息发送后输入框缩高仍会触发每帧重排，未优化。

## 3. 图片附件

### 打开图片选择器期间冻结布局

点上传图片时先 `holdVisualViewport()` 再 `click()` 文件输入；选择器以 `change` 或 `cancel` 结束时释放，并按最新视口补一次。已满 4 张时不打开也不冻结。不要改成"先失焦、等键盘收完再 click"。

- 为什么：iOS 的来源菜单在弹出时就定好锚点，随后收键盘；跟着收键盘重排，输入框落下去，菜单留在半空。延迟 click 会丢掉用户手势。见 [../knowledge/ios.md](../knowledge/ios.md)「原生文件来源菜单打开时就定好锚点，随后收起键盘」。
- 代码：`ChatInput.vue` 的 `openImagePicker` / `settleImagePicker`；`useVisualViewport.ts` 的 `holdVisualViewport`
- 测试：`src/components/chat/ChatInput.test.ts`「holds the layout until the picker ends with %s」「does not hold when no more images fit」；`useVisualViewport.test.ts`「keeps the layout still under a native menu and follows the keyboard once released」
- 暂缓：菜单打开期间输入框停在键盘开着时的高度，下面空出一截，已接受。

### 附件分为图片（最多 4 张）与非图片文件（最多 20 个），独立计数

Agent 模式下，非图片文件附件与文件空间引用独立计数，上限 20 个（`MAX_FILE_ATTACHMENTS`），不受模型参考图上限（0..4 张）或纯文本模型限制影响；图片附件继续严格遵守 `maxImages`（最多 4 张，`MAX_IMAGE_COUNT`）和四种支持格式（PNG、JPEG、WebP、GIF）。文件空间引用通过 `file_id` 直接绑定，无需重新上传，在待发送托盘里以引用高亮样式标明来源为「文件空间」。

PC 与移动端统一提供两个无字圆形图标按钮：本地上传图片（直发图片，移动端直接唤起系统选图），以及合并「上传本地非图片文件 + 浏览/搜索并引用文件空间」的统一入口（PC 端为输入框上方磨砂玻璃弹层，移动端为底部抽屉，无拍照入口）。输入框文本域保持纯文本掌控，不引入 `@` / `/` 弹窗转译魔法；划词引用会以透明的 Markdown `> ` 引用块插入输入框。

### 附件最多 4 张，原图上传，失败留着可重试

粘贴、拖放、选择都能加图，最多 4 张（`MAX_IMAGE_COUNT`），不压缩。剪贴板同时有文字和图片时，文字粘贴仍走原生。上传失败的图留在框里，显示原始报错，可对同一文件重试；切会话、组件重挂后也还在。编辑历史消息时，只有 URL 的旧图先读回原始字节再走同一条上传路径。

- 为什么：失败时把图丢掉会让用户以为发出去了。Chrome 读不了某些剪贴板文件时也只报 "Network Error"，见 [../knowledge/chrome.md](../knowledge/chrome.md)「上传几毫秒就报 Network Error，其实是读不了文件」。
- 代码：`ChatInput.vue` 的 `uploadImage`、`canUploadImages`；`src/features/chat/mappers/sessionMappers.ts` 的 `extractUserAttachments`
- 测试：`src/components/chat/ChatInput.upload.test.ts`「keeps a failed image, shows the original error in ChatNotice, and retries the same file」「retains a failed original and its error across conversation switches and composer remounts」「reads and uploads URL-only history before confirming edits, keeping the original bytes」。选图到冷读复访见 `e2e/live/chat-smoke.live.ts`。

### 附件优先直传，停滞时只切换一次

先申请预签名地址，再用不带应用凭据的 PUT 发原文件。12 秒还没传出字节，或已传了一部分、连续 25 秒没有新增字节，就中止直传，进度归零，交给后端上传一次。只要持续有进展，上传没有总时限。发完后给存储 120 秒确认，空文件直接等确认。进度达到 100% 仍要等成功响应。

没有直传接口、存储网络或跨域错误也能走代理。用户取消、申请参数无效、明确的权限、额度或大小拒绝都直接停止。代理报错就保留原始原因，等用户重试。

- 为什么：预签名 PUT 只写暂存对象，首次使用它的键才提交。即使确认响应丢失，回退后也只使用代理返回的键，原暂存对象由服务端过期回收。云空间批量上传用的是直接写入路径的服务端授权，沿用原有超时策略。
- 代码：`src/shared/composables/useFileUpload.ts`、`src/shared/api/fileUploadApi.ts`、`internal/files/app/keys_ops.go`。
- 测试：`src/shared/api/fileUploadApi.test.ts` 的 `staged attachment fallback`、`src/features/cloud-space/composables/useCloudSpace.test.ts`。

### 只收 PNG、JPEG、WebP、GIF，选的时候就拒

消息能带的图片格式只有这四种，和服务端同一条规则（`internal/files/domain` 的 `imageExt`）。选择、粘贴、拖放都按 `chatImages.ts` 判断：有类型的按类型判断（截掉参数、转小写，和服务端读法一样），没有类型的才看扩展名。别的格式（HEIC、HEIF、BMP、SVG 等）选的时候就提示“只支持 PNG、JPEG、WebP、GIF 图片”，不上传。编辑或撤回恢复带回来的别的格式的图，按同一条规则留在框外并显示同一提示，其余内容照常。iPhone 相册经选择器选图时，系统会按 `accept` 转成 JPEG。

- 为什么：以前这些格式能上传，到发送时才被服务端 400 拒掉，用户看不出是格式的问题。不在浏览器里转码：只有 Safari 能解 HEIC。
- 代码：`src/features/chat/utils/chatImages.ts`；`ChatInput.vue` 的 `addImageFiles`、`handlePaste`、`setText`、`restoreQueuedInput`
- 测试：`src/features/chat/utils/chatImages.test.ts`（和服务端共读 `internal/files/domain/testdata/chat-image-types.json`）；`ChatInput.upload.test.ts`「refuses image types a message may not carry, typed or named」「pastes an untyped image by its name, and refuses one of another type, saying so」「leaves out an edited image of another type, saying so」「offers the picker only the chat image types」

### 已存图片在续签后仍无法加载时，由应用读取当前分支的附件

有链接就先直读。已存的会话附件图片（`attachment:/<节点>/<序号>`）缺少链接或实际加载失败时，同一分支的附件引用合批续签。续签拿不到链接，或重试链接仍打不开时，应用带上当前会话身份，用分支 ID 和 `attachment:/` 引用请求一次 `GET /api/branches/{id}/attachments/content`。取消或明确拒绝访问时停止。没有引用的旧图片仍由用户手动刷新历史。

文件空间图片（`space:/<路径>`）与执行环境图片（焦点环境绝对/相对路径）与会话附件续签彻底解耦：`space:/` 经 `POST /api/cloud-space/resolve-paths` 按路径解析后以路径编码 ID 读取，`file_id` 仅用于引用回输入框；环境图片仅在焦点环境确认在线且已鉴权时生成内容地址，休眠/离线时绝不自动探测或触发唤醒。

缩略图、正文和灯箱共享同一引用的读取结果，灯箱可直接保存这份图片。缩放预览按自身的 `ref` 读取，引用原图才用 `sourceRef`。离开分支或卸载时取消读取并释放临时地址。读取或解码仍失败就等手动刷新。

- 对象存储的链接可能已过期，也可能在用户网络上始终无法访问。应用只把当前引用交给后端校验，避免转发签名地址。
- `src/features/chat/composables/imageRefreshContext.ts` 的 `renew` 和 `fallback` 管续签与回退，`src/components/chat/image/useImageSources.ts` 管显示与手动重试。
- `src/components/chat/image/imageRenewal.test.ts` 的「reading attachment bytes after link failure」覆盖同地址续签、合并读取、保存、手动重试和分支切换。

## 4. 模型药丸与选择记忆

### 回答者只在输入框的模型药丸里，标题只代表会话

Agent/Chat 形态、预设和模型合在一颗药丸里（`ComposerResponder`）：药丸本身是滑块，拖动或按左右方向键切形态，点击开菜单。Agent 菜单列预设和当前预设用的模型，Chat 菜单只列模型。不要拆成两颗并排的药丸，也不要放回标题。拖动以最后一次 move 的位置落定，即使 `lostpointercapture` 先于 `pointerup`。药丸里只有内联 svg，按钮是 `user-select: none`，没有能被原生拖动的东西。

- 为什么：产品决定标题只表示"这是哪个会话"。拖动不落地的来源是 Chrome 拖出捕获元素时捕获先丢，见 [../knowledge/chrome.md](../knowledge/chrome.md)「拖出捕获元素再松手」。
- 代码：`src/components/chat/agent/ComposerResponder.vue`（`endDrag`）
- 测试：`src/components/chat/agent/ComposerResponder.test.ts`「a click opens the menu; a drag switches mode without opening it」「a slide whose capture is lost before the release still lands where the pointer was」

### Chat 模式与已保存 Agent 预设彻底解耦

Chat 只代表"当前模型 + 当前思考档位"，永远不带任何已保存 Agent 预设的人设、工具、技能、记忆和画图模型，也不向已保存预设写入未保存覆盖。聊天输入框不展示、也不选中 `mode: "chat"` 的预设（仅设置页保留兼容）。从已保存预设切入 Chat 时，将该预设当前的模型和思考档位带入临时槽（`temporaryModel` / `temporaryOverride`），但不动该预设的覆盖，也不清掉记住的预设 ID（列表/SSE 刷新时按 `selectedSaved` 校验，存在则保留）；滑回 Agent 时恢复原预设及其未保存覆盖。切回 Agent 仅检查目标草稿模型（有记住预设看预设草稿，否则看临时草稿），目标模型不支持工具时才自动回退并提示，药丸上"切换为 Agent"的提示文案遵循同一规则。Chat 下发送永远走纯 Chat 路径：默认提示词 `trim()` 后为空发 `preset_id: "builtin:chat"`，非空发 `system_prompt`，缓存重建提示的哈希与实际发送严格一致；会话面板（抽屉与平铺）和药丸菜单在 Chat 下都不提供"存为 Agent"，设置入口指向当前模型。在途保存期间若切到 Chat，Chat 的编辑不记入预设的 `inFlightPatches`，新建保存落定也不干扰当前 Chat 状态。

- 为什么：Chat 隐式带着上一个 Agent 预设会悄悄发出预设的 `system_prompt`、导致缓存提示与实际请求分叉，而且在 Chat 里换画图模型会污染原预设的覆盖。
- 代码：`src/features/agent/composables/useAgentSession.ts`（`findSaved`、`selectedSaved`、`activeSaved`、`effectiveInstruction`、`switchMode`、`resume`、`save`、`settings`）；`src/components/chat/sessionPanel/SessionPanel.vue`（`v-if="mode === 'agent'"`）；`src/components/chat/agent/ComposerResponder.vue`（`agentTargetModel` / `agentAutoSwitch`）
- 测试：`src/features/agent/composables/useAgentSession.test.ts`、`src/components/chat/sessionPanel/SessionPanel.test.ts`、`src/components/chat/agent/ComposerResponder.image.test.ts`、`src/components/chat/AgentChatCard.cacheNotice.test.ts`、`e2e/agent-configuration.spec.ts`、`e2e/live/agent-overrides.live.ts`

### 发送受阻的原因叠在药丸上，药丸下面永远不写字

配置加载中：药丸上盖毛玻璃加转圈，打不开也拖不动；加载失败：淡红毛玻璃加重试图标，点它重新加载；状态一解除药丸就能用，毛玻璃淡出时不挡点按和拖动；没有任何可选模型，或所选模型已不在列表：药丸写 `--`。新增发送受阻的原因时，先找能叠在控件上的图标形态，不加文字行，不加常驻横幅。

- 为什么：产品决定。垫在选择器下面的提示文字和压在消息上的横幅都被否掉过。
- 代码：`ComposerResponder.vue` 的 `state` prop 与 `.responder-veil`；`src/components/chat/AgentChatCard.vue` 的 `responderState`
- 测试：`ComposerResponder.test.ts`「loading: a spinner over the pill, which cannot be opened or slid」「failed: a red veil whose retry icon asks to load again」「reads "--" when there is no model to choose at all」；`e2e/agent-configuration.spec.ts`「slow ${dependency}: input survives Enter, settings stay locked, full defaults arrive」（毛玻璃淡出时按药丸）

### 聊天和设置共用工具与技能列表

点击重试和断线重连只重试已失败的配置加载。离开聊天又回来时，两页的请求可能同时在路上。新请求成功后，旧结果不能再覆盖工具和技能。新请求失败时，仍可接收先发请求的成功结果。切换账号或服务地址时清空列表，丢弃切换前的回包。

- 代码：`AgentChatCard.vue` 的 `retryConfiguration`、`useAgentSession.ts` 的 `load`、`src/features/agent/stores/agentStore.ts` 的 `loadRegistry` 和 `reset`
- 测试：`AgentChatCard.reconnect.test.ts`、`agentStore.test.ts`

### 新会话沿用上次在草稿里选的配置

还没发出第一条消息时，切换模式、预设、临时 Agent 模型或修改工具、技能、思考档位，会把选择记在本机的 `lastManualChatSelection`。下次新建沿用这份选择。预设只记改动过的字段，其余跟随服务端。已有分支上的未发送改动只存在本机按分支隔离的草稿存储里，不改新会话的默认选择，也不在发送前写入服务端。旧版只记模型的记录仍可读，旧的画图模型覆盖在读取时清除。

- 代码：`src/features/agent/rememberedSelection.ts`、`src/features/agent/branchDraftStorage.ts`、`src/features/agent/composables/useAgentSession.ts` 的 `persistCurrentSelection` 和 `newSession`
- 测试：`useAgentSession.test.ts`、`useBranchSelectionSync.test.ts`、`e2e/agent-configuration.spec.ts` 的草稿继承和分支刷新用例

### 重开已有会话优先恢复已提交选择，并叠加本机未发送草稿

打开分支时，`GET /api/branches/{id}/agent-selection` 返回该分支最近一次已提交运行的选择（以及在最近一次运行为 Chat 模式时，附带该分支或根分支最近一次已提交 Agent 运行的选择 `inactive_agent`）。若本机存在针对同一账号、同一分支且锚定到同一已提交基线的未发送草稿（`branchDraftStorage.ts`），前端会在已提交选择之上叠加这份本地草稿；若分支已有更新的已提交运行，旧本地草稿自动失效并清理。未发送的输入框切换绝不向服务端发 `PUT`，避免后台 Monitor / 续跑等任务被误点带偏。旧会话缺少选择记录或读取失败时，再按最后一条带模式的可见助手消息恢复。用户已经动过选择器，迟到的初始配置就不能覆盖它。

在已有分支上从 Agent 切到 Chat，本机按服务、账号、分支和已提交基线记住挂起的 Agent 配置（含预设、工具、技能与画图模型覆盖），已提交 Chat 运行后服务端也会经 `inactive_agent` 返回最近一次已提交的 Agent 配置。刷新或重新进入同一分支，Chat 仍保持纯净，切回 Agent 时恢复仍可用的选择；预设的改动只还给原预设，已删除预设或已下架技能自动清理。新会话沿用原有草稿规则。

新会话草稿、编辑或重试的视图、从演示会话发出的那一轮在 202 时变成新分支，是同一个会话接着走，不算打开别的会话：选择器、"动没动过"和开着的保存 Agent 对话框都原样留着，新分支随后到的回复也不再按它的形态改选择器；切换到别的会话才关闭对话框，按上述顺序恢复选择。

- 为什么：标题里的历史和输入框要一致；未发送的输入框改动只属于本机草稿，不能污染服务端后台运行身份；同时不能盖掉用户刚做的选择。
- 代码：`src/components/chat/agent/useCardAgentLifecycle.ts`、`src/features/agent/branchDraftStorage.ts`、`src/features/agent/composables/useBranchSelectionSync.ts`、`useAgentSession.ts` 的 `applyServerWire`、`beginCommit`、`commitAccepted` 和 `resume`
- 测试：`useBranchSelectionSync.test.ts`、`ChatCard.selection.test.ts`、`e2e/agent-configuration.spec.ts`、`e2e/live/agent-overrides.live.ts`

### 思考档位控件只画当前模型自己的档

灯泡按钮的颜色表示档位（不思考、思考中、模型最高档）。拉杆只画当前模型的档，等距排开，最强在最右；档位名就是实际发出的词。没选过等于 `high`；"恢复默认"回到 `high`，模型没有 `high` 就取最近的；存着的档位模型没有时，静默按最近的档显示，不提示。卡片上的灯泡可切到"自动"（交给模型自己决定），拉杆停在原位变暗；在拉杆上选档即退出自动。不支持档位的模型既不能调也没有自动。

- 为什么：档位跟模型官方走，前端只按后端给的能力描述渲染，不按模型名分支。
- 代码：`src/components/chat/agent/ThinkingControl.vue`；`src/features/agent/thinking.ts` 的 `readThinking`、`thinkingWithin`、`defaultThinking`、`AUTO`；档位梯来自模型目录，`src/features/provider/composables/useModelThinking.ts` 的 `ladderOf`（模型自定义梯优先，否则官方梯），与渠道无关
- 测试：`src/components/chat/agent/ThinkingControl.test.ts`「lays the model's own levels evenly end to end, its strongest at the right」「a stored level the model lacks shows as its nearest, with nothing said, and steps from there」「the card’s bulb switches to auto, and back to the level the thumb rests on」

## 5. 草稿时的渠道提示

### 提示只在有草稿时查、只在有草稿时显示

提示放在下一条用户气泡将出现的位置，文案三种：`将使用 X`、`将从 X 切换到 Y`、`X 不可用，当前模型没有可用渠道`，悬停只写跳过的原因。输入框有内容才查，一份草稿只查一次（新会话草稿查的时候不带分支）；随"有草稿"淡入，发送或清空时收起，不按"停止打字"显隐。草稿中换模型，旧结果立刻作废，提示保位等新结果（`checking`）；查询失败时不显示，不猜。用户配过自己的渠道而当前模型没配时显示为默认渠道，一个都没配时不显示。

- 为什么：这是回复下方"已从 X 切换到 Y"在用户侧的对应物。按停止打字显隐会在输入法停顿时闪，也会在用户停下来要看时把它收走。
- 代码：`src/features/provider/composables/useModelRoute.ts` 的 `useModelRoute`；`src/components/chat/AgentChatCard.vue` 的 `hasDraft`、`draftRoute`；`src/components/chat/DraftRouteHint.vue` 的 `describe`
- 测试：`src/features/provider/composables/useModelRoute.test.ts`「asks nothing until a draft starts, then once with this tab’s executor」「a model change under a draft drops the old channel at once and checks the new model」「a failed check shows nothing rather than a guess」「no channels for this model while the user has their own: named the default channel」；`src/components/chat/DraftRouteHint.test.ts`「the first channel is out: says it will switch, as the reply later says it did」

### 发送时用户气泡从提示上的三点展开

提示上方有一枚用户侧的等待三点。发送那一刻，提示交出它占的高度（`handOff`），新的用户行先占住这块高度再从三点展开，列表总高不变、上沿固定往下长；超出才顶起上面的对话。下方的渠道提示文字在原位脱离文档流，位于展开的气泡下方，随 fade 轻落淡出而不影响布局；若这一轮上方同时出现时间分隔（首条消息、跨日或超过五分钟），时间分隔从 0 高度随 layout 弹簧展开并淡入，把正在形变的用户气泡平滑推下去，而不是首帧撑开把气泡顶离三点位置。排队发送（运行中进收件箱）和纯图片发送不从三点展开。

- 为什么：两条不同步的弹簧补位会让上一条气泡先上抬再落下；时间分隔直接以满高度挂载会把首帧的用户气泡向下顶开，切断三点到真实气泡的衔接。
- 代码：`DraftRouteHint.vue` 的 `handOff`；`src/components/chat/useQueuedHandoff.ts` 的 `useDraftHandoff`（`claim` 只认带文字、没有 `inboxId` 的用户轮）；`src/components/chat/ChatCard.vue` 的 `opensFromDots`、`animatesLiveRow`；`ChatMessageRow.vue` 的 `timeEntry`（`useFlowEnterMotion`）；`MessageBubble.vue` 的 `holdRoom`
- 测试：`DraftRouteHint.test.ts`「a send hands over the room the line takes when its dots show: the bubble opens there」；`e2e/draft-bubble-transition.spec.ts`；排队和纯图片不展开：无测试

## 6. 窄屏工具栏

### 工具栏永远一行，只让模型药丸截断

工具栏里的控件和电脑挂载按钮都定宽，只有模型药丸可截断（箭头留在药丸内）。按聊天窗宽度（容器查询，容器是 `.chat-window-core`）分三档收起：窄于 738px 藏快捷键提示；窄于 608px 能力/电脑只留图标和状态灯；窄于 360px 去掉两个小 chip 的箭头。新控件必须定宽并进分档。不要给 `.chat-input-integrated` 加 `container-type`。

- 为什么：整行自然宽约 716px，远超手机可用宽，不分档就折行或互相盖住。`container-type` 会改变 fixed 弹层的包含块。
- 代码：`src/assets/styles/utilities/tool-call.css` 的 `.chat-window-core { container-type }`；`src/components/chat/ChatInput.vue` 的 `@container (max-width: 737px)`；`src/assets/styles/utilities/config-chip.css` 的两档
- 测试：`e2e/composer-toolbar.spec.ts`「one row without overlap at every width」「the hints step out as the chat window narrows; the model pill keeps its chevron」；`e2e/agent-configuration.spec.ts`「a long model name truncates on narrow screens; the chevron stays inside the pill」
