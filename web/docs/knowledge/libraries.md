# 前端库

TanStack Virtual、md-editor-v3、DOMPurify、markdown-it、Vue 3、Tailwind CSS v4、modern-screenshot 这些库的行为里，读文档看不出来、却影响我们实现的部分。版本以 `package.json` 和 `bun.lock` 为准，升级后要复核。

每条的格式：事实 / 后果 / 我们的处理 / 复现与验证 / 观察时间。

## TanStack Virtual

### iOS UA 下，滚动和触摸期间不写滚动补偿，等滚动停下才补
- 事实：`@tanstack/virtual-core` 3.17（`@tanstack/vue-virtual` 3.13.39 依赖的版本）里，`isIOSWebKit()`（UA 含 iPhone/iPod/iPad，或者 `platform === 'MacIntel'` 且有触点）为真，并且处于 `isScrolling`、`_iosTouching`、`_iosJustTouchEnded` 任一状态时，行高变化带来的 scrollTop 补偿只记进 `_iosDeferredAdjustment`，等滚动停下才一次写入。这样做是为了不打断 iOS 的惯性滚动。
- 后果：在文档流式的虚拟列表里往上翻历史时，视口上方新挂载的行从估算高度换成实测高度，产生的误差在整个滚动过程中都不会被补偿，屏幕上的内容跟着跳，停下时再跳一次。实测 Playwright iPhone 13 模拟下 400 条历史上滑跳了 218 次，最大 −1486px；换成桌面 UA 是 0 次。
- 我们的处理：滚动补偿和虚拟化相关的改动必须带 iPhone UA 验证：`e2e/long-conversation.spec.ts` 的 `on an iPhone` 用例（写法见 [testing-tools.md](testing-tools.md#iphone-模拟要带-iphone-ua而且没有-mousewheel)）。
- 观察：virtual-core 3.17.11，2026-10；2026-11 核对源码。

### 平滑滚动时，行会直接挂载到视口里并播放挂载动画
- 事实：慢慢滚动时，新的行在 overscan 区域里就已经挂载、挂载动画也已经播完；快速的平滑滚动（例如"回到底部"）会让行直接挂载在视口里，用户能看到挂载动画。
- 复现与验证：复现"行重新挂载时重播入场动画"这类问题，先滚到很远的地方，再立即点回到底部。
- 观察：2026-10。

## md-editor-v3

### 图标是硬编码的 Lucide SVG，只能在每个 `MdPreview` 上替换
- 事实：md-editor-v3 在 `lib/es/chunks/dom.mjs` 里硬编码了 Lucide 的 SVG 字符串（copy、check、pin、pin-off、collapse-tips），用于代码块的复制按钮和 mermaid 悬停操作。全局 `config()` 不支持 `customIcon`，只能在每个组件上传 `:custom-icon`。传了 `copy` 之后，复制按钮切换到图标模式（`data-is-icon=true`），复制结果写在 `data-tips`（"已复制！"）里，不再改 innerHTML。
- 后果：漏传 `:custom-icon` 的 MdPreview 会显示一套不同风格的图标。构建产物里仍然能 grep 到 `lucide lucide-copy`，那是没用到的默认表，不是漏网。
- 我们的处理：每个 `<MdPreview>` 都传 `:custom-icon="markdownIcons"`（`src/shared/icons/markdownIcons.ts`），见 `MessageBubble.vue`、`ToolCallAgentView.vue`、`ConversationMap.vue`。复制成功的样式用 `[data-tips='已复制！']` 判断（`src/components/chat/messageBubble/styles/md-editor.css`）。
- 观察：md-editor-v3 6.2.1，2026-11 核对。

### `.md-editor` 自带 `width: 100%`，放进按内容收缩的容器会塌成一字一行
- 事实：`.md-editor` 自带 `width: 100%`。把它放进按内容收缩的容器（`items-start/end` 的 flex 子项、`fit-content`、`inline-block`）时，百分比宽度和容器宽度互相依赖，浏览器按 min-content 处理。
- 后果：短消息气泡被压成最小内容宽度，一个字一行。
- 我们的处理：`md-editor.css` 给 `.markdown-content .md-editor` 写 `width: max-content; max-width: 100%`，打破这个循环。
- 观察：2026-10。

### mermaid 的图默认是 `width="100%"`，在按内容取宽的气泡里退回 300px
- 事实：mermaid 11 给每张图的根 svg 写 `width="100%"` 和 `style="max-width: <布局宽度>px"`（`useMaxWidth` 默认开）。百分比宽度让 svg 没有自己的宽度；容器按内容取宽时（上一条的 `width: max-content`），浏览器按替换元素的默认宽度 300px 算。`useMaxWidth` 按图类型分别读，kanban 读的是 `mindmap` 那一项，xychart 写死为开，没法靠配置统一关掉。
- 后果：回复里只有一张图时，比 300px 宽的图都被缩到 300px，字跟着缩小；同一张图下面有长文字时气泡已经撑满，图才按自己的宽度画。
- 我们的处理：交给 md-editor 的 mermaid 代理把根 svg 改成 `width="<布局宽度>"` 加 `max-width: 100%`（`src/shared/lib/mermaidLoader.ts` 的 `atNaturalWidth`），md-editor 缓存的就是改过的 SVG。`e2e/diagram-width.spec.ts` 守着：只有图和图下有长文字时宽度相同，窄于 300px 的图保持原宽。
- 观察：mermaid 11.12.2、md-editor-v3 6.2.1，2026-11。

### 标题按 em 放大，却继承正文的绝对行高
- 事实：md-editor 按 em 放大标题字号，但标题继承的是 `.md-editor-preview` 上的绝对行高（例如 22px）。主题还把 p/li 的行高设成了 1.6。
- 后果：标题一换行，上下两行重叠。
- 我们的处理：`md-editor.css` 给 h1–h6 分别写字号和对应的行高 token（`--text-2xl--line-height` 等），p/li 改回继承容器的行高。改字号时一起改行高。
- 观察：2026-10。

### MdPreview 吞掉 mermaid 的渲染错误，并按源码缓存 SVG
- 事实：只有 MdEditor 接了 `onError`，MdPreview 会吞掉 mermaid 的渲染错误。mermaid 的 SVG 按源码在模块级缓存。切换主题后 md-editor 异步重新渲染。
- 后果：测试里两个用例用同一段图表源码，第二个直接命中缓存，测不到渲染路径。切主题后马上断言，读到的是旧元素。
- 我们的处理：`src/shared/lib/mdEditorProxies.test.ts` 每个用例用唯一的源码；切主题后等旧元素脱离文档再断言。jsdom 的配套 shim 见 [testing-tools.md](testing-tools.md#jsdom)。
- 观察：2026-09～10。

### 图表第一次画出来直接进页面，不经过 `sanitize`
- 事实：`sanitize` 只处理 markdown 渲染出的 HTML。图表在 DOM 提交之后才画：`mermaid.render` 的 svg 交给 `sanitizeMermaid`（默认原样返回）就插进页面，并按源码缓存；之后的渲染把缓存的 svg 拼回 HTML，这时才经过 `sanitize`。mermaid 把样式表编译在 svg 的 id 下，但图表自带的 `%%{init: {"themeCSS": …}}%%` 里的 `@font-face`、`@keyframes`，用 `&` 拼出的 `body:has(&) …`、`& ~ *`，还有 mermaid 自己的两个 `@keyframes`，编译出来都是全局的。
- 后果：不另做过滤时，消息内容从图表画出来到下一次重渲染之间能改写整个应用。实测能给 `#app` 加描边、往 `document.fonts` 注册字体、按内容给的地址请求字体。
- 我们的处理：从 `main.ts` 启动的应用里，所有预览都用 `config()` 里同一个 mermaid 实例画图，`main.ts` 交给 md-editor 的是 `sanitizingMermaid(...)`（`src/shared/lib/markdownSanitizer.ts`），画出的 svg 先经过 `sanitize` 用的同一个过滤再交回 md-editor。新加的 `MdPreview` 不用另传 `sanitizeMermaid`。第一次渲染和之后的渲染标记逐字相同。例外：管理员用的体验回放框架（`experience-frame.html`，入口 `src/experience-frame.ts`）不经过 `main.ts`，没有配置 mermaid 实例，md-editor 在那里从 CDN 注入 mermaid、`sanitizeMermaid` 原样返回，第一次渲染仍不过滤。管不到的一段：mermaid 画图时先把未过滤的样式表插进 md-editor 挂在 body 上的临时容器，画完才移除（实测 45～150ms）。这段时间里整份样式表对整个应用生效：`body:has(&) #app` 这类规则在 Chromium 里被画出 1～2 帧、WebKit 2～4 帧（不过滤时一直留到重渲染），`@keyframes` 名被临时改写，图表文字用到 `themeCSS` 里 `@font-face` 定义的字体时，浏览器会按内容给的地址请求一次。这一步在 mermaid 的 `render` 内部，包在它外面的过滤管不到；要挡住只能不让图表的 directive 设 `themeCSS` 这类样式项（mermaid 的 `secure` 配置），那会改变现有行为。
- 复现与验证：`markdownSanitizer.test.ts` 的 “keeps a diagram's themeCSS from restyling the page on its first render”；交给 md-editor 的实例不包 `sanitizingMermaid`，这个用例就失败。
- 观察：md-editor-v3 6.2.1、mermaid 11.12.2，Chromium 与 Playwright WebKit，2026-11 实测。

### 每次渲染都重建文字的 span
- 事实：md-editor 每次渲染都重新生成预览区的 DOM，文字的 span 是新的元素。
- 后果：挂在这些 span 上的 CSS 动画和内联状态每次都会丢失。WebKit 上用负 `animation-delay` 接续会闪，见 [webkit.md](webkit.md#重建的元素用负-animation-delay-接续-css-动画起点会往回退)。
- 我们的处理：逐字淡入在 rAF 里逐帧写内联 opacity（`useSmoothStreamPresentation.ts`）。
- 观察：2026-11。

## DOMPurify

### SVG 属性白名单曾经缺少 `dominant-baseline`
- 事实：DOMPurify 3.3.1 的 SVG 属性白名单有 `alignment-baseline`、`baseline-shift`、`text-anchor`，没有 `dominant-baseline`。mermaid 的时序、journey、timeline、quadrant、xychart、C4、packet、architecture、treemap 图都写了它。DOMPurify 3.5.2 已将 `dominant-baseline` 加入默认 SVG 属性白名单（上游 `dompurify/src/attrs.ts`）。DOMPurify 放行一个属性时不检查它的值。
- 后果：在未放行的版本中，净化后这些图的文字偏离中线。在默认气泡宽度下，Chromium 里时序图参与者名上移约 4px、xychart 的 x 轴标签约 1.6～6px、quadrant 最多约 9px、architecture 约 3.5px、timeline 约 1.4px；WebKit 里 quadrant、xychart 相近，时序和 timeline 不动。
- 我们的处理：升级到 DOMPurify 3.5.2 后不再需要在 `markdownSanitizer.ts` 里通过 `ADD_ATTR` 额外放行，`markdownSanitizer.test.ts` 的 “keeps the diagram's own stylesheet, its HTML labels and its text baselines” 持续守着该属性不被裁掉。安全靠浏览器而不是净化器：`url(…)`、`central;fill:red`、`var(--x, url(…))` 这类值会原样留下，但浏览器把基线关键字以外的值都算成 `auto`，不发请求，也影响不到别的属性（Chromium、WebKit 实测）。放行后 23 种图表净化前后的首帧逐像素相同（Chromium、WebKit，明暗两种）。
- 观察：DOMPurify 3.3.1 于 2026-11 实测；升级至 DOMPurify 3.5.2 时核对上游 `dompurify/src/attrs.ts` 已默认收录。

## markdown-it

### 流式输出时，最后一行的标记字符会让上面的块变形再复原
- 事实：markdown-it 14 在代码块（fence）还没闭合时，把最后一行的 `` ` `` 或 ``` `` ``` 当成多出来的一行代码，凑齐 ```` ``` ```` 后这一行消失、块高缩回。段落下一行刚打出 `-` 或 `=` 时，上一段先被识别成 setext 二级 / 一级标题，打出 `- item` 后又变回段落。
- 后果：流式输出时代码块和段落高度来回跳，文字闪成标题再变回来。
- 我们的处理：`src/components/chat/messageBubble/holdTrailingMarker.ts` 在一行还没写完时，先不渲染只由标记字符组成的最后一行（`TRAILING_MARKER`）；还没写完的链接先只显示链接文字（`OPEN_LINK`）。
- 观察：2026-10。

## Vue 3

### 带 transition hooks 或指令的组件 vnode 总会更新
- 事实：Vue 3.5 的 `shouldUpdateComponent` 看到组件 vnode 上带着 `transition`（`TransitionGroup` 或类似的 EnterGroup 会通过 `setTransitionHooks` 给直接子节点挂上），或者带着 `dirs`（例如 `v-show`），就直接返回 true，即使 props 完全没变也要更新。另外，`<Transition>` 的 slot 里如果引用了 v-for 的作用域变量，编译器会把它标成动态 slot，父组件每次重渲染时这个 Transition 都会被强制 patch。
- 后果：想通过"把行抽成组件、props 不变就跳过"来减少列表重渲染，结果每一行照样更新。
- 我们的处理：列表项本身保留为元素（承担测量、入场动画、data 属性），内容放进里面的 `src/components/chat/ChatMessageRow.vue`，它只接收纯数据 props，事件用 emits 声明（声明过的 emits 对应的监听器不参与 props 比较）。`ChatMessageRow.vue` 用常量 `FOLDED_STYLE`（`display: none`）代替 `v-show`，避免 vnode 带上 dirs。Transition 不放在列表模板里，放进行组件内部。
- 复现与验证：在 beforeUpdate 里比较新旧 props。dev 构建拆出来的组件耗时会高估固定开销，以生产构建的实测为准。
- 观察：Vue 3.5，2026-10。

### 函数 ref 在子组件自己的 mounted 之前执行
- 事实：组件 ref 由 `setRef` 在 post 队列里设置，排在子组件自己的 mounted 和指令的 mounted 之前。
- 后果：在 `:ref="fn"` 的回调里调用子组件的方法（例如 `setText`），随后会被 v-model 指令在 mounted 时用渲染值（空串）覆盖。
- 我们的处理：用 `useTemplateRef` 加 `watch`，等 ref 有值了再调用，用 `onCleanup` 处理关闭和行卸载两种情况。见 `ChatMessageRow.vue` 里的 `composer`。
- 观察：Vue 3.5，2026-10。

### scoped 样式里的 `@keyframes` 名会加哈希后缀
- 事实：SFC scoped 样式里的 `@keyframes` 名会被加上哈希后缀。`getAnimations()` 返回的 `CSSAnimation.animationName` 也带着后缀。写在自定义属性值里的 keyframe 名不会被改写。
- 后果：JS 里按名字精确匹配，一个动画都找不到，`Promise.all([])` 立即完成，等动画结束才摘掉的 class 当帧就被摘掉，动画完全不播。通过自定义属性引用的 scoped keyframe 静默失效。
- 我们的处理：按前缀匹配，例如 `src/components/chat/ConversationMap.vue` 的 `animationName?.startsWith('map-scope-arrive')`。需要在自定义属性里引用的 keyframes 放进非 scoped 样式。
- 观察：2026-10。

### Vue 的 flush 在 rAF / ResizeObserver 回调之后才执行
- 事实：Vue 的更新以微任务方式执行，排在 rAF 和 ResizeObserver 回调之后。只给回调本身计时，会漏掉它触发的渲染耗时。dev 构建下 devtools 的 `component:updated` 也会把父组件 slot 函数的执行计进去。
- 后果：性能分析低估了 JS 耗时，或者把 slot 调用误当成组件渲染次数。
- 我们的处理：要数真实的渲染次数，就包住 `instance.update` 和 `effect.scheduler` 来计数；耗时以 Chrome CPU profile 为准。
- 观察：2026-10。

### `:inert="false"` 在 jsdom 里会留下属性
- 见 [testing-tools.md](testing-tools.md#jsdom-没有-inert-属性vue-的-inertfalse-会留下-inertfalse)。真实浏览器里没有这个问题，统一写成 `cond || undefined` 两边就一致了。

## Tailwind CSS v4

### `@utility` 里的 `backdrop-filter` 曾经被丢掉不带前缀的那一条
- 事实：Tailwind v4 用 Lightning CSS 编译 `@utility` 的内容时，会把 `backdrop-filter` 和 `-webkit-backdrop-filter` 去重，只留下带前缀的那条，和最终是否压缩无关；普通规则（不在 `@utility` 里）不受影响。Chrome 不认带前缀的写法（见 [chrome.md](chrome.md#chrome-只认不带前缀的-backdrop-filter)），所以生产环境 Chrome 上毛玻璃失效，Safari 和开发模式下都正常。用现在的版本（tailwindcss 4.1.18、lightningcss 1.30.2）写一个只含字面量值的最小用例，两条都保留了，没有复现；当时的具体触发条件（例如值是否用了 `var()`）：待核实。
- 我们的处理：`backdrop-filter` 不写在 `@utility` 里，带前缀和不带前缀两条都写在普通规则里（`src/assets/styles/utilities/workspace-material.css`）。改样式管线后到构建产物里核对：`grep -roE "[^-]backdrop-filter:" dist/assets/*.css`。
- 观察：2026-06 发现，2026-11 复测未复现。

### `space-y-*` 给"除最后一个以外"的子元素加间距
- 事实：v4 的 `space-y-*` 用 `:not(:last-child)` 选中兄弟元素，给它们加下边距。
- 后果：往容器末尾插入一个绝对定位的节点（例如浮层、菜单锚点），原来的最后一个子元素不再是 last-child，多出一段间距，布局跳一下。
- 我们的处理：这类节点插到容器的第一个子节点位置。
- 观察：tailwindcss 4.1，2026-10。

## modern-screenshot

### 冻结计算尺寸，再在 SVG `<img>` 里重新排版
- 事实：modern-screenshot 4.x 把每个节点的计算 width/height 写进克隆，再把克隆放进 SVG foreignObject，在 `<img>` 里重新排版。
- 后果：两次排版的换行结果一旦不同，文字就溢出冻结的盒子。各浏览器的具体诱因见 [chrome.md](chrome.md#截图导出与几何) 和 [webkit.md](webkit.md#截图导出svg-foreignobject)。
- 我们的处理：`src/features/chat/share/exportConversationImage.ts`。
- 观察：2026-10。

## 图标

### Hugeicons 的 `PinIcon` 本身是 45° 斜放的
- 事实：`@hugeicons` 的图钉图标本身斜 45°，针尖在左下角；Lucide 的图钉是竖直的。
- 后果：照着竖直图钉写的"转正再插下去"动画，换图标后终点永远是斜的，旋转中心也不在针上。
- 我们的处理：`src/components/chat/ConversationSidebarItem.vue` 让内层 svg 用 `rotate: -45deg` 绕自己的中心先转正，外层 span 播放 `pin-insert` 关键帧。必须拆成两层，原因见 [web-platform.md](web-platform.md)。换任何有方向的图标之前，先看它的 SVG 几何。
- 观察：2026-10。
