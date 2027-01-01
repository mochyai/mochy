# Chrome（Chromium）

Chrome 特有或 Chrome 率先实现的行为，主要涉及指针事件、毛玻璃合成和截图导出。无头 Chromium 和真实 Chrome 的差异见 [testing-tools.md](testing-tools.md#playwright)。

每条的格式：事实 / 后果 / 我们的处理 / 复现与验证 / 观察时间。

## 指针事件

### 拖出捕获元素再松手：Chrome 常常先发 `lostpointercapture`，再发 `pointerup`
- 事实：元素调用 `setPointerCapture` 后，把指针拖出这个元素、在旁边的元素上松手。Chrome 上常见的顺序是先 `lostpointercapture`，再 `pointerup`，而且这个 pointerup 派发给了指针下面的那个元素，不是捕获元素（5 次里有 4 次是这样，即使已经 prevent 了 dragstart）。Safari 每次都先在捕获元素上派发 `pointerup`，约 7ms 后才派发 `lostpointercapture`，后者的 `clientX` 是 0。
- 后果：只在 pointerup 里收尾的拖动不会结束，滑块停在半路。
- 我们的处理：`pointerup` 和 `lostpointercapture` 挂同一个收尾函数，用 `pointerStart === null` 去重；落点取最后一次 `pointermove` 记下的坐标，不读收尾事件自己的坐标；`pointerup` 不能删，因为在 Safari 的那 7ms 里可能还有 move 事件进来。例子：`src/components/chat/agent/ComposerResponder.vue` 的 `endDrag`，`ThinkingControl.vue`、`ThinkingLadderField.vue`、`ConversationMap.vue` 也是这么写的。
- 复现与验证：要真人手动拖。注入一个捕获阶段的探针，用 sendBeacon 把每次手势的事件顺序报回来。真人第一次拖就能抓到；靠推理或无头 fuzz 很难发现。注意：两次手势间隔很短时，探针要在下一次 pointerdown 时先结算上一次，否则会误报。
- 观察：Mac Chrome 144 / Safari 26.6，2026-10。

### 捕获先丢失时，捕获元素收不到 click
- 事实：走上一条"捕获先丢"的路径时，捕获元素收不到 click。
- 后果：用来"拖过之后吞掉这次 click"的 `dragged` 标志没被消费，留到了下一次，结果吞掉了下一次正常点击，包括键盘打开菜单。
- 我们的处理：只有指针触发的 click（`event.detail >= 1`）才看这个标志；键盘 Enter/Space 触发的 click 是 `detail === 0`，总是生效。例子：`ComposerResponder.vue` 的 `clickThumb`。
- 观察：2026-10。

## 毛玻璃与合成

### Backdrop Root：祖先上的某些属性会限制后代毛玻璃能采样的范围
- 事实：Chrome 实现了 Filter Effects Level 2 的 Backdrop Root。一个元素的 `backdrop-filter` 只能采样到离它最近的 backdrop root 祖先画出来的内容。会让祖先成为 backdrop root 的属性有：`backdrop-filter`、`filter`、`opacity < 1`、`mask`、`clip-path`、`mix-blend-mode`。`transform` 和 `isolation` 不会。Safari 是否实现了同样的规则：待核实。
- 后果：弹层本身有毛玻璃，但它背后的会话文字清清楚楚透了出来。原因是输入框带了 backdrop-filter，弹层只能糊到输入框自己画的内容。调弹层的透明度解决不了。
- 我们的处理：`src/assets/styles/utilities/workspace-material.css` 里，raised 层（composer）用近乎不透明的底色，不带 blur，避免它成为里面弹层的 backdrop root。`e2e/composer-popover-glass.spec.ts` 从弹层逐级往上检查祖先，确认最近的 backdrop root 包含了消息区域。
- 复现与验证：遇到"毛玻璃弹层背后的字很清楚"，从弹层开始逐级往上查祖先有没有上面那些属性。
- 观察：2026-10。

### 真实 Chrome 下，带 backdrop-filter 的子层不会被祖先的圆角裁掉
- 事实：真实 Chrome（GPU 合成）下，带 `backdrop-filter` 的子层不会被祖先的 `border-radius + overflow:hidden` 裁成圆角，角落露出直角。无头 Chromium 和 Playwright WebKit 都画不出这个现象。
- 后果：卡片里的玻璃条两个角变尖。
- 我们的处理：给贴近卡片外沿的玻璃层自己也写上卡片的内圆角（聊天页顶栏后来改为内缩的 `.workspace-island` 独立圆角胶囊后，自带圆角不再触及外框）。不用 `clip-path` 来裁，因为它会把卡片的阴影一起裁掉。
- 复现与验证：Playwright project 配 `{ channel: 'chrome', headless: false, deviceScaleFactor: 2 }`，深色主题（曾经的通栏顶栏需把 localStorage 的 `eino_flow_ui:v1:header_fade` 设成 `false` 才会打开顶栏玻璃；现悬浮胶囊常驻毛玻璃且已移除顶部淡出）。
- 观察：2026-10。

### Chrome 只认不带前缀的 `backdrop-filter`
- 事实：现在的 Chrome 只认 `backdrop-filter`，不认 `-webkit-backdrop-filter`。WebKit 两种都认。
- 后果：构建工具如果把不带前缀的那条声明丢掉了，Chrome 上毛玻璃失效（只剩半透明），Safari 和开发模式下却都正常，很难察觉。我们遇到的就是 Tailwind v4 的 `@utility` 编译，见 [libraries.md](libraries.md#tailwind-css-v4)。
- 我们的处理：写 backdrop-filter 时两条都写，并且到构建产物里确认不带前缀的那条还在。
- 观察：2026-06。

## 截图导出与几何

### 节点设了 `zoom` 后，两类几何读数的单位不一样
- 事实：对设了 `zoom` 的节点，Chrome 的 `getBoundingClientRect` 返回放大后的值，`getComputedStyle` 和 `offsetWidth` 返回 CSS px。
- 后果：两类读数混在一起用，尺寸会差一个 zoom 倍数。
- 我们的处理：`src/features/chat/share/exportConversationImage.ts` 在加 zoom 之前，先把节点的 CSS 宽度钉住。
- 观察：Mac Chrome 144，2026-10。

### SVG `<img>` 里的小字号 emoji 比页面里宽，换倍数排版也不严格线性
- 事实：真实 Chrome 里，SVG `<img>` 中字号小于 24px 的 emoji，字宽比页面里大（14px 时页面上 14、`<img>` 里 18；24px 及以上一致）。无头模式复现不出来。另外，在 1x 下量尺寸、在 4x 下排版时字宽并不严格线性：一行中文正好填满时，1x 下超出的 1/64px 被 LayoutUnit 吸收，4x 下变成 1/16px，就会折行，无头 Chromium 也能复现这一点。
- 后果：modern-screenshot 把每个节点的计算宽高冻结进克隆，再在 SVG `<img>` 里重新排版。两次排版的换行结果一旦不同，文字就会溢出冻结的盒子，压到下一条消息上。
- 我们的处理：`exportConversationImage.ts` 在 Chrome 下给克隆根节点和页面上的原节点都设同样的 `zoom`，让冻结的尺寸和克隆来自同一套排版，捕获完再还原。
- 复现与验证：把 `XMLSerializer.serializeToString` 生成的 SVG 存下来，当作 iframe 文档载入，查找 `scrollHeight > clientHeight` 的 li/p/td。emoji 这类只在 `<img>` 里出现的问题，要直接看导出的图片。
- 观察：Mac Chrome 144（1470×712@2x），2026-10。

## 文件读取

### 上传几毫秒就报 Network Error，其实是读不了文件
- 事实：从 iPhone 复制、在 Mac 上粘贴（通用剪贴板）时，Mac 剪贴板里只有一个 `public.file-url`，指向受保护的 Group Container 目录，没有图片字节。Chrome 能拿到 `File.size`，但读取时报 `NotReadableError`，上传请求报 `net::ERR_ACCESS_DENIED`，axios 只显示 "Network Error"。Chrome 读文件的权限跟着启动它的进程走：从 Dock 启动的读不了，从终端用 Playwright 拉起来的却能读。
- 后果：容易当成网络问题去查。判断依据是：直传和兜底上传都在 2–4ms 内失败，这么快不可能是网络。
- 我们的处理：代码里没有专门识别这种情况。
- 复现与验证：要在用户自己的 Chrome 上验证（用终端拉起的 Chrome 复现不了）。通过 CDP 连上这个 Chrome，用 `DOM.setFileInputFiles` 给一个临时 input 塞入文件，再调用 `arrayBuffer()` 看能不能读出来。
- 观察：Mac Chrome，2026-10。

## 布局

### `width: fit-content` 祖先内，带百分比的 `max-width: min(<px>, 100%)` 在计算固有最大宽度时会被 Blink 忽略
- 事实：Chrome 144 / Windows WebView2（Blink）在 `ComputeMinMaxSizes` 阶段，只要后代的 `max-width` 含百分比（如 `max-width: min(268px, 100%)`），就会把整条 `max-width` 视为 `none`，不再用 `268px` 截断其 `max-content` 贡献；Safari / macOS WKWebView（WebKit）则会把循环百分比按无穷大化简为 `268px`。
- 后果：当文件卡片内有 `white-space: nowrap`（`.truncate`）的长文件名时，外层 `width: fit-content` 的消息菜单表面 `.images-container` 会被撑到未折行文本的完整宽度，随后布局阶段卡片自己被压回 `268px`，导致挂在表面右侧的 `⋮` 菜单按钮与卡片之间出现一大段空档。
- 我们的处理：`src/components/chat/image/MessageFileAttachments.vue` 的 `.chat-file-card` 去掉 `width: fit-content`，改用不含百分比的 `max-width: 268px` 与 `min-width: min(204px, 80cqw)`，并给 `.chat-file-list > li` 加 `max-width: 100%` 以在窄列下收缩。
- 复现与验证：`e2e/message-menu.spec.ts` 中对长/短文件名生成文件卡片的 `message-menu-handle` 间距断言。
- 观察：Mac Chrome 144 / Windows WebView2（Blink）对照 macOS WKWebView（WebKit），2027-01。
