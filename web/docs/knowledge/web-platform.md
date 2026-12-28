# Web 平台通用（跨引擎）

在 Chromium 和 WebKit 上都成立的 CSS / DOM / JS 行为。它们都写在规范里，但实际用的时候容易忘。只属于某一个引擎的行为见 [webkit.md](webkit.md)、[chrome.md](chrome.md)。

每条的格式：事实 / 后果 / 我们的处理 / 复现与验证 / 观察时间。

## 毛玻璃、阴影与滤镜

### `backdrop-filter` 只糊画在它下面的内容
- 事实：`backdrop-filter` 采样的是这个元素背后已经画好的内容。和它在文档流里并排的兄弟元素不在它背后，糊不到。祖先还会进一步限制它能采样的范围，见 [chrome.md](chrome.md#backdrop-root祖先上的某些属性会限制后代毛玻璃能采样的范围)。
- 后果：底栏写了毛玻璃，看起来却只是半透明色块，因为列表内容根本没有滚到它下面。
- 我们的处理：移动端底栏浮在内容上方（绝对/固定定位），滚动区底部留出 `pb-[calc(env(safe-area-inset-bottom)+var(--mobile-nav-clearance))]`（`--mobile-nav-clearance` 定义在 `src/assets/styles/tokens/design-tokens.css`），让内容能滚到底栏下面。
- 观察：2026-10。

### `box-shadow` 羽化不了元素自身的边缘
- 事实：`box-shadow` 画在盒子外面（或 inset 时画在里面），元素本身的实底边界始终是锐利的。
- 后果：想让一条有底色的顶栏边缘"化开"，加多大的阴影都做不到。
- 我们的处理：曾经的做法是去掉实底，改用 `::before`（`inset: 0; z-index: -1; filter: blur(6px)`）画底色，父元素加 `isolation: isolate`。现在的代码里已经没有这个用法。
- 观察：2026-09。

### `filter: drop-shadow` 按元素的 alpha 轮廓投影，不能简单替代 `box-shadow`
- 事实：`drop-shadow` 以元素实际画出来的 alpha 轮廓作为投影源。半透明填充加 1px 半透明边框的元素，边框会被描成一圈直角实线投到下方，投影还会透过半透明的填充渗出来，让整个元素变深。
- 后果：拿它绕开 WebKit 导出时 box-shadow 的问题（见 [webkit.md](webkit.md#scale--1-栅格化-foreignobject-时第一个-box-shadow-的模糊会丢)），我们的半透明带边框气泡会出现直角硬边，并且整体加深。网上推荐这个修法，是因为他们的元素多数不透明、没有边框。
- 我们的处理：导出时不用 drop-shadow，用"校准气泡 + 裁切"的方案（`src/features/chat/share/exportConversationImage.ts`，`src/components/chat/ChatCard.vue` 的 `chat-share-crop-dummies`）。
- 观察：Mac Safari 真机，2026-06。

## 布局

### 表格自动布局的列宽由所有单元格共同决定
- 事实：`table-layout: auto` 时，列宽由这一列所有单元格的内容共同决定，包括后面才出现的行。
- 后果：流式追加表格行时，新行可能改变列宽，已经显示的行重新折行、高度变化。
- 我们的处理：流式渲染里表格整块出现（`src/components/chat/messageBubble/useSmoothStreamPresentation.ts` 的 `WHOLE_BLOCKS`），不做逐字淡入。
- 观察：2026-10。

### 独立的 `rotate` 属性和 `transform` 写在同一个元素上，作用顺序是固定的
- 事实：CSS 的独立变换属性按 `translate` → `rotate` → `scale` → `transform` 的顺序组合。同一个元素上同时写了 `rotate` 和 `transform` 关键帧，关键帧会在已经旋转过的坐标系里执行。
- 后果：想要"先把斜着的图标转正，再播放关键帧"，写在同一个元素上做不到，动画沿着斜的方向走。
- 我们的处理：拆成两层：内层负责转正，外层播放关键帧。例子：`src/components/chat/ConversationSidebarItem.vue` 的图钉（见 [libraries.md](libraries.md#hugeicons-的-pinicon-本身是-45-斜放的)）。
- 观察：2026-10。

### `@import` 必须写在样式表的最前面
- 事实：按 CSS 规范，`@import` 只能出现在其他规则之前（`@charset`、`@layer` 声明除外）。被挤到后面的 `@import` 会被忽略，并且没有任何报错。
- 后果：我们遇到过：一个样式入口被调整后，`@import` 落到了末尾，拖动排序的插入线样式整个失效。
- 我们的处理：拖动排序的样式改由 `src/shared/composables/useDragReorder.ts` 在 JS 里直接 `import '@/shared/styles/drag-indicators.css'`。改样式入口时，确认 `@import` 仍然在最前面。`src/assets/styles/index.css` 里 `@import` 之间夹着 `@variant`，由 Tailwind 的 import 处理来展开，不属于这种情况。
- 观察：2026-11。

## SVG

### `pathLength=1` 下的 dash 动画：哪怕 dash 只剩 0.0001，圆头也会画出一个点
- 事实：SVG 描边用 `pathLength="1"` 时，`stroke-dasharray` / `stroke-dashoffset` 在 Chromium 和 WebKit 上都能平滑插值。但只要 dash 段长度大于 0（哪怕是 0.0001），配合 `stroke-linecap: round` 仍然会画出一个圆点。
- 后果：用"把 dash 缩到极小"来让描边完全消失，会留下一个点。
- 我们的处理：要完全不显示，就用 opacity 或者不渲染这段路径，不能依赖极小的 dash 值。
- 观察：2026-10。

## JS 与 Web API

### `crypto.randomUUID()` 只在安全上下文里有
- 事实：`crypto.randomUUID` 只在安全上下文（HTTPS 或 localhost）里存在。在纯 HTTP 部署下它是 undefined，调用直接抛错。`crypto.getRandomValues` 在任何上下文都可用。
- 后果：通过 IP 或局域网 HTTP 访问时功能直接报错。在 catch 里再调一次 `randomUUID` 当兜底，会再抛一次。
- 我们的处理：统一用 `src/shared/utils/randomUUID.ts`：有原生的就用原生的，没有就用 `getRandomValues` 生成 v4 UUID。
- 观察：2026-11。

### 可选调用 `fn?.(arg)` 在 fn 不存在时，参数也不会求值
- 事实：按 JS 规范，`config.onX?.(a, sideEffect())` 在 `onX` 为 null 或 undefined 时会整体短路，`sideEffect()` 不会执行。
- 后果：把有副作用的逻辑写在参数里，回调没注册时副作用也一起消失了。我们遇到过送达气泡因此没有插入。
- 我们的处理：有副作用的参数先单独算出来，再传给可选回调。
- 观察：2026-09。

### 每帧重新创建 Web Animation，首帧会停一帧
- 事实：在两帧之间（任务或观察者回调里）创建的 Web Animation，下一帧画的仍然是 `currentTime = 0`。每次都新建动画来改目标位置，每次都会停一帧。我们在 Chromium 和 WebKit 上都观察到了，规范层面的依据：待核实。
- 后果：连续跟随某个目标（例如光标、键盘高度）的动效，变成"冻一下、跳一下"。
- 我们的处理：连续跟随用 rAF 驱动（`src/components/chat/messageBubble/useCursorFollowMotion.ts`）。一次性的位移用合成器上的 WAAPI 关键帧（`src/shared/motion/followLayout.ts`）。
- 观察：2026-11。
