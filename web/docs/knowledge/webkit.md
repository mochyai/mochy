# WebKit（Safari，iOS 与 macOS）

WebKit 在渲染、动画、合成上和 Chromium 不同的地方。iOS 特有的输入和滚动行为见 [ios.md](ios.md)。最后一节列出 Playwright 内置 WebKit 和真实 Safari 的差异。

每条的格式：事实 / 后果 / 我们的处理 / 复现与验证 / 观察时间。

## 侧滑返回快照

### 快照在 pushState 时拍，拍的是已经提交的帧，不是最新的 DOM
- 事实：每次 `pushState` 时，WebKit 会给当前历史项拍一张 render server 快照（`WebBackForwardList::addItem` → `recordAutomaticNavigationSnapshot`）。拍到的是 render server 当时已有的帧，不是最新的 DOM。图层提交是从 WebContent 异步发出的，可能比 pushState 消息晚到。
- 后果：侧滑返回时先显示的是这张快照。"先把返回后的样子画出来再 push"的做法不可靠：等 2–6 个 rAF 或 50–100ms 都会偶发失败。快照和真实页面不一致，快照一撤掉画面就会跳一下。
- 我们的处理：返回时只能让画面和离开时那一帧对上，没法提前更新快照。系统返回不重播转场，真实页面直接落到最终状态（`src/shared/composables/useNativeTraversal.ts`，`src/layout/ChatLayout.vue` 的 `mobile-native-back`）。
- 观察：读 WebKit 源码，加 iOS 27 模拟器实测，2026-10。

### 第一次提交帧之前 push，快照是纯白
- 事实：页面在"视觉非空"或 load 完成之前，WebKit 冻结图层树（`LayerTreeFreezeReason::PageTransition`），这时 push 拍到的是一张全白的 IOSurface。没有可用快照时，侧滑层的背景是 `whiteColor`。只有 canvas 背景色不算视觉非空。等待期间插入的 `<link rel=stylesheet>`（例如 Vite 为懒加载路由预加载的 CSS）会让 WebKit 一直挂起布局到样式表加载完成，这时拍到的也是白屏。
- 后果：冷启动时改写历史（把列表垫在下面再 push 会话），之后侧滑回列表，先看到一屏白，列表画出来后才替换掉。
- 我们的处理：`src/router/restoreLastConversation.ts` 在路由启动前改写历史，不等首帧，接受这一屏白。原因是主屏 web app 在有内容或 load 完成之前一帧都不画，真机上等首帧要拖到 0.7–1.8s 才进入会话。曾经的做法是 push 前等 3 个 rAF，实测可以消除白屏（等 2 个 rAF 仍有约一半概率是白的）。
- 复现与验证：需要一个自建的 WKWebView 宿主触发真实侧滑，抓 `SwipeSnapshot` 图层，方法见 [testing-tools.md](testing-tools.md#ios-模拟器与-xcuitest)。
- 观察：iOS 27 模拟器，2026-10。

### 快照什么时候撤掉：三个条件同时满足，否则等满 3 秒
- 事实：同一文档内的返回，快照要等 `RenderTreeSizeThreshold`（当前渲染树达到离开时记录的 `rendererCount` 的 50% 以上）、`RepaintAfterNavigation`、`ScrollPositionRestoration` 三个条件都满足才撤掉，模拟器上约 560–730ms；有任何一个不满足就等 3 秒看门狗。快照显示期间 rAF 被冻结，触摸会落到快照下面的真实页面上。离屏但仍然渲染着的内容计入渲染树；`content-visibility` 跳过的内容仍然有 renderer，也算在内；只有 `display:none` 不算。
- 后果：先打开一个长会话、再打开一个短会话，从短会话侧滑返回时，渲染树阈值达不到（离开时的计数包含了长会话保留下来的卡片），所以总要等满 3 秒。这期间点击没有反应，等快照撤掉后一下子全部响应。
- 我们的处理：没有专门处理。把停放的内容设成 `display:none` 能把等待降到约 730ms，但重新进入长会话会慢一倍，所以没有采用。
- 复现与验证：`xcrun simctl spawn <udid> log stream --level debug --predicate 'category == "ViewGestures"'` 可以看到是哪个撤除条件没有满足。
- 观察：iOS 27 模拟器，2026-10。

## 动画与合成

### 带点的 `linear()` 缓动不走合成器
- 事实：WebKit（USE(CA) 路径）的 `KeyframeEffect::canBeAccelerated` 遇到带点的 `linear(...)` 缓动返回 false，`steps()` 也一样。这类 transform/opacity 动画只能在主线程上跑。WebKit 主干新的 threaded animations 路径没有这个限制，但哪个 iOS 版本开始带上：待核实。
- 后果：主线程忙的时候动画冻结在中间某个位置，主线程空出来后直接跳到后面。页面滑动、入场动画会出现明显卡顿。
- 我们的处理：`src/shared/motion/tokens.ts` 里 `--motion-pop/layout/fade/stream` 用拟合弹簧曲线的 `cubic-bezier`（与采样得到的 `linear()` 弹簧相差 2.7% 以内）。`--motion-flow-*` 只用在跟随 JS 行高变化的表面上，仍然是 `linear()`。`src/shared/motion/followLayout.ts` 把弹簧采样成关键帧，每段用普通的 `linear`，不用带点的 `linear()`。
- 复现与验证：两个方块分别用 `linear()` 弹簧和 `cubic-bezier` 做 transform 滑动，滑动中让主线程忙等 1 秒，用 `simctl io recordVideo` 录屏后逐帧对比。`linear()` 那个 6/6 次冻结，`cubic-bezier` 那个一直平滑。
- 观察：读 WebKit 源码，加 iOS 27 模拟器实测，2026-10。

### opacity 在合成线程跑、clip-path 在主线程跑，两者会差一帧
- 事实：WebKit 上 opacity 动画由合成线程推进，clip-path 动画在主线程推进，两者可能差一帧。
- 后果：循环动画在接缝处（最后一帧回到第一帧）会闪一下。切换模式时，如果起始偏移不是在同一帧写入，也会闪一帧。
- 我们的处理：`src/components/chat/ConversationMapLiveWriting.vue` 的 `map-box-*` 关键帧让循环首尾的取值相同，并且 opacity 和 clip 的变化时刻错开（例如 0.5%），两个属性从不在同一时刻变化。
- 复现与验证：暂停动画，在同一时刻 t 读 opacity，在 t±17ms 读 clip，交叉检查接缝处会不会同时露出。
- 观察：2026-10。

### 重建的元素用负 `animation-delay` 接续 CSS 动画，起点会往回退
- 事实：元素被删除重建后，用负的 `animation-delay` 想从原来的进度继续，WebKit 下新元素的起点会落在比原来更早的位置；Chromium 不会。md-editor 每次渲染都会重建文字的 span。
- 后果：流式输出时，正在淡入的字反复变暗再变亮，看起来在闪。
- 我们的处理：`src/components/chat/messageBubble/useSmoothStreamPresentation.ts` 不用 CSS 动画，在 rAF 里逐帧写内联 `opacity`（`fadeOpacity` 按字的"年龄"计算），span 重建后仍按同一个年龄计算。
- 观察：2026-11。

### Safari 不支持 CSS `d` 属性
- 事实：WebKit 不认 CSS 的 `d` 属性（`CSS.supports('d', 'path("M0 0")')` 返回 false），没法用 CSS transition 或关键帧给 SVG 路径做形变动画。Chromium 支持。
- 后果：在 Chrome 上调好的路径形变动画，到 Safari 上直接跳到终态。
- 我们的处理：代码里没有对 `d` 做动画，轮廓的形变用 transform 组合实现（位移、旋转、反向补偿）。
- 复现与验证：在 Playwright WebKit 里执行 `CSS.supports('d', 'path("M0 0")')`，返回 false。
- 观察：Playwright WebKit 26.4，2026-11。

## 截图导出（SVG foreignObject）

### scale > 1 栅格化 foreignObject 时，第一个 box-shadow 的模糊会丢
- 事实：WebKit 以大于 1 的倍数栅格化 foreignObject SVG（例如 modern-screenshot 的 `domToCanvas`）时，绘制顺序上第一个 box-shadow 的模糊会丢失，留下一圈偏深的硬边。headless Playwright WebKit 复现不出来。
- 后果：Safari 导出的分享图里，第一条消息气泡的阴影发黑、发硬。
- 我们的处理：`src/features/chat/share/exportConversationImage.ts` 先画一个真实的校准气泡来"吃掉"这个问题，再把它裁掉，可见的消息保留原生阴影。不能改用 `filter: drop-shadow` 绕开，原因见 [web-platform.md](web-platform.md)。
- 复现与验证：只能在真实 Safari 上验证。
- 观察：真实 Safari 控制变量排查，2026-10。

### 带 filter 的图层超过约 1600 万像素时整张空白
- 事实：WebKit 里带 `filter` 的图层（例如导出卡片上的 drop-shadow）面积超过约 16M 像素时，整张图画成空白。
- 后果：用 Chrome 的做法（克隆根节点按倍数 zoom 放大）导出，Safari 会得到一张空白图。
- 我们的处理：`exportConversationImage.ts` 只对 Chrome（UA 包含 `Chrome`）使用 zoom；WebKit 仍然生成 CSS 尺寸的 SVG，再在 canvas 里放大。
- 观察：2026-10。

## 其他

### Safari 26 及以前没有 `overflow-anchor`
- 事实：Safari 26 及以前不支持 `overflow-anchor`，视口上方的内容长高时浏览器不会帮你保持阅读位置。Playwright 自带的 WebKit（26.4）里 `CSS.supports('overflow-anchor', 'auto')` 返回 true，正式版 Safari 从哪个版本开始支持：待核实。
- 后果：只看 scroll 事件，无法区分"布局把 scrollTop 钳住了"和"用户往上滑了"。黏底逻辑在 Safari 上更容易误判成用户上滑，从而脱离底部。
- 我们的处理：`src/components/chat/messageBubble/useStickToBottom.ts` 不靠浏览器的滚动锚定，也不从 scroll 事件推断意图。只有真实输入（wheel、touchmove、导航键、在滚动容器本身上 pointerdown）才打开"用户手势"窗口。
- 观察：2026-10。

### macOS Safari 拒绝 `http://` 加裸公网 IP
- 事实：macOS 26 上的 Safari 拒绝打开 `http://<公网 IP>:<端口>/`，任何端口都一样。换成解析到同一个 IP 的域名就能打开。Chrome 没有这个限制。
- 后果：用 IP 地址发出去的临时预览链接，Safari 用户打不开。
- 我们的处理：临时预览地址用 `http://<ip>.nip.io:<端口>/` 这种把 IP 编进域名的形式。
- 观察：Safari（macOS 26），2026-10。

### oklch 颜色渐变到 `transparent`，中段发灰
- 事实：渐变里有 `oklch()` 色标时，WebKit 把它到 `transparent` 的一段当成向“透明黑”插值，中段变灰。例如 `oklch(1 0 0 / 0.88) → transparent` 的中段是 #b6b6b8，Chromium 是 #f4f4f6。终点换成同一颜色的零透明度（`oklch(1 0 0 / 0)`）后两个引擎一致。`rgb()`、`hsl()` 这类旧写法的色标没有这个问题。
- 后果：大面积的渐隐（窗光、分隔线两端的淡出）在 WebKit 上发灰，把上面的玻璃和文字一起拖暗，浅色下明显。
- 我们的处理：渐隐的终点写成同一颜色的零透明度副本 `oklch(from var(--x) l c h / 0)`，不写 `transparent`。在 `src/assets/styles/base/base.css` 的 body 窗光和 `src/components/chat/compaction/CompactionDivider.vue` 的 `--cd-line-clear`。
- 复现与验证：只放一个 body 渐变的最小页面，两个引擎各截一张图比像素。
- 观察：Playwright 内置 WebKit 2287，2026-11。正式版 Safari 和 macOS 桌面应用里的表现：待核实。

## Playwright 内置 WebKit 与真实 Safari 的差异

- 不画 `backdrop-filter`。毛玻璃效果不能拿它判断 Safari 上的表现，会误判成"Safari 上毛玻璃失效"。验证要用 iOS 模拟器里的 Safari 或真机，方法见 [testing-tools.md](testing-tools.md#playwright)。
- 复现不出上面 foreignObject 阴影丢模糊的问题。
- 帧调度和真机不同。有些流式时序问题（同一帧里到达多个更新）在 390px 宽的 Playwright WebKit 上能稳定复现，在 Chromium 上反而复现不出来。所以排查这类问题时 WebKit 值得先试一下，但不能代替真机。
- `CSS.supports` 的结果（例如 `overflow-anchor`）不一定和同版本号的正式版 Safari 一致。
- 观察：Playwright 1.58–1.60，2026-10～11。
