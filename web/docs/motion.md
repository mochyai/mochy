# 动效

这篇讲 Mochy 前端的动效：原则、motion token 与原语、已经定下的编排意图清单，以及改动效的流程。视觉规则另见 [design-system.md](./design-system.md)。

所有数值都以代码为准，文中给出的是代码位置。这篇和代码对不上时，改这篇文档。

## 1. 原则

**一切动效都是阻尼弹簧。** 跟随弹簧运动的东西从开始到静止，位置和速度都是连续的。没有哪一段停下来再重新起步：全速下看起来像顿挫，放慢了反而看不出来。过冲是运动越过目标后继续往回摆，每摆一次更小，不是另起一个动作。模型和公式在 `src/shared/motion/spring.ts` 的文件头。

**可打断，并且带着速度续上。** 动画进行中目标变了（内容继续长、用户又点了一下、键盘又动了），就从屏幕上当前画到的位置、以当前速度弯向新目标，不跳回起点，也不从零速度重来。JS 驱动的动效都遵守这一条（`springAnimate.ts`、`springValue.ts`、`followLayout.ts` 的注释）。

**已定的编排意图要保持。** 编排是设计决定，包括关键帧、时长、阶段、缓动、换行行为、错开节奏。"优化动效"只指改实现：驱动方式、渲染路径、性能、消除抖动、代码清晰。

- 改实现：直接做，交付时说明看起来没有变化。
- 改编排：先问，并附上前后对比演示（见第 5 节）。任何可感知的差异都算改编排。
- 为什么：把光标 748ms 的四段退出"优化"成 280ms 的单段压扁，被否决了，理由是"已经完全不是原来的意思"。
- 段与段之间的停顿或步进感，先判断是不是拟物的意图（比如计分板翻牌），拿不准就问，不要默认把它当成 bug 去抹平。

**每个动效都要处理 `prefers-reduced-motion`。** 通常的做法是直接到终态、不缩放、光标常亮。检查：`grep -rn "prefers-reduced-motion" src` 能看到各处的分支；JS 驱动的原语（`MotionList`、`useFollowHeight`、`useFlowEnterMotion`）内部会读 `matchMedia`。

**优先只动 transform 和 opacity**，尽量让合成器跑。只有在 WebKit 上，拟合出来的三次曲线才能走合成器（`linear()` 走主线程），所以 CSS/WAAPI 默认用拟合曲线（第 2 节）。

## 2. Motion token

唯一的来源是 `src/shared/motion/tokens.ts` 的 `SPRINGS`：

| 名 | response (ms) | damping | 沉降时长 | 用途 |
| --- | --- | --- | --- | --- |
| `pop` | 300 | 0.78 | 397ms | 表面从它来的地方出现（气泡从尾角长出、排队的消息落位）。过冲一次，约为行程的 2%，看不到第二次摆动 |
| `layout` | 260 | 1 | 383ms | 空间和尺寸（行展开/收起、气泡壳变尺寸）。临界阻尼，从不过冲，周围的东西不会跟着弹 |
| `fade` | 160 | 1 | 236ms | 透明度，以及伴随其他动作的小位移 |
| `stream` | 92 | 1 | 136ms | 流式中文字气泡的壳。文字按壳的目标宽度排版、被壳裁住，所以壳必须跟得上它要露出的内容；等待三点的形变和之后的流式运动共用这一条，前者能无缝交给后者。长按认出那一刻气泡的下沉也用它：要跟手，取最硬的一档 |

`response` 是无阻尼时的摆动周期，`damping` 是阻尼比。沉降时长由 `springDuration` 算出（离静止 0.1% 以内），会写进生成的 CSS。

**CSS 里怎么用。** `src/assets/styles/tokens/motion.css` 是由 `bun scripts/gen-motion.ts` 生成的，不要手改。`spring.test.ts` 会逐字节比对这个文件。

- `--motion-{pop,layout,fade,stream}`：拟合的 `cubic-bezier`，和采样出来的 `linear()` 弹簧误差在 2.7% 以内。配合 `--motion-*-duration` 使用。
- `--motion-flow-{pop,layout,fade}`：采样的 `linear()` 曲线，只给"和 JS 驱动的行高耦合"的入场用（比如消息表面的入场）。不支持 `linear()` 的浏览器退回 `@supports not` 里的三次曲线。
- Tailwind：`ease-pop` / `ease-layout` / `ease-fade`，配合 `duration-(--motion-layout-duration)` 这类写法（`design-tokens.css` 的 `@theme`）。
- JS：`MOTION[name].spring / .duration / .easing`，以及 `FLOW_EASING`。

**layout 的时长随距离变长。** 位移超过 `LAYOUT_REACH = 80px` 时，周期乘以 √(距离/80)，这样一个高块折叠或展开时，拉动对话的加速度峰值不会超过 80px 时的水平。距离最多算到一屏（`window.innerHeight`），超出的部分靠提速补上。JS 用 `layoutSpring(distance)`，CSS/WAAPI 用 `layoutDuration(distance)`。

**规则：组件里不写死缓动和时长。** 时长和曲线只从 motion token 取，不写 `cubic-bezier(...)`、`transition: all 0.3s` 这类字面量。为什么：只有一个来源才能保持统一，散落的字面量正是不统一的来源。

- 现状偏离：大约 18 个非测试文件里还有 `cubic-bezier(` 字面量（`grep -rlE "cubic-bezier\(" src | grep -v test`），比如 `.ui-switch` 的 `200ms ease`。改到时换成 token。不过要注意，换曲线会改变观感，属于改编排，先问。
- 例外：`agentSymbolMotion.ts` 有自己的关键帧和曲线，它是 AgentSymbol 动效唯一的来源（见第 4 节）。

## 3. 原语

都在 `src/shared/motion/`（JS 驱动）和 `src/shared/ui/`（Vue 容器）。写新动效前先看这里有没有现成的。

| 原语 | 做什么 | 什么时候用 |
| --- | --- | --- |
| `spring.ts` | `springProgress` / `springVelocity` 解析解；`followCritically` 是一步精确的临界阻尼追随；`springDuration`；`springEasing` 把弹簧采样成 `linear()` | 自己写逐帧追随时（打字机、光标、黏底都用 `followCritically`） |
| `springAnimate.ts` 的 `springDriver` | 一组像素长度（width、height、marginTop…）用 rAF 驱动在弹簧上运动；改目标时从上一帧已绘制的状态带速度续上 | **会被连续改目标的尺寸/布局动效。** 不用 WAAPI：在两帧之间创建的 Web Animation，下一帧仍然画 `currentTime = 0`，目标一直在变就会每次停一帧 |
| `springValue.ts` | 单个像素值的弹簧，可以接手别处产生的位置和速度（手指松开时的速度）；临界阻尼时会把初速压到不越过目标 | 拖动、滑动松手后的落定：侧栏宽度（`ChatLayout.vue`、`ChatSidebar.vue`）、会话行左滑（`SwipeConversationRow.vue`） |
| `sharedSpring.ts` | 一个元素上同一组长度共用一条弹簧，有 owner 机制：`to` / `claim` / `takeOver` / `release` | 多个机制会写同一组长度时。**任何写气泡壳宽度的动效都必须是 `shellSpring(bubble, 'width')` 的 owner**（`useToolBubbleWidthMotion.ts`）：自己驱动就 `claim`，用别的方式写就 `takeOver`，`onLost` 时停，停时 `release`。未登记的写入会被别的动效当成原始宽度钉住，inline width 会永久残留 |
| `followLayout.ts` | 布局一步到位以后，把元素画在原处，再用 WAAPI transform（采样成 `linear` 缓动的关键帧）在合成器上带回新位置 | 键盘开合（`useVisualViewport.ts`）、消息行展开（`ChatCard.vue`）。每个元素只有一个 follower，第二次移动会从当前画到的位置弯过去。被跟随的元素自身不能带 `rotate`、`scale`：CSS 把 `transform` 排在它们之后，倾斜的元素会沿倾斜的轴走（-12° 时竖直位移约五分之一偏到侧面），倾斜和缩放放到子元素上；自身的 `translate` 只是和跟随的位移相加，不受影响 |
| `Collapse.vue` | 展开/收起：grid rows `0fr ⇄ 1fr`，走 layout 弹簧，边走边裁；关闭时内容是 inert 的。有 `lazy`、`hold`、`reveal` 三个选项 | 表单、详情的折叠 |
| `MotionList.vue` | keyed 列表：离开的行立刻退出文档流、原地淡出；移动的行从屏幕上的位置滑到新位置；新行升起入场，同批错开 50ms，最多 5 档；列表自身高度跟随 | 设置页、设备等列表 |
| `useFollowHeight.ts` | 盒子跟随唯一子元素的高度，走 layout 弹簧；`opens` 时挂载即收起、从 0 打开 | 内容会换的容器；回复中到达的图片区 |
| `useFlowEnterMotion.ts` | 聊天新行的开行：走 layout 弹簧，内容边长边弯 | 消息列表里的行 |

实现上的几条硬规则：

- 尺寸动画的起点用 ResizeObserver 记下的上次绘制尺寸（如 `paintedToolWidths`），不要在 patch 之后的 hook 里读当前尺寸当起点。为什么：hook 在 patch 之后才跑，读到的已经是新值，会出现单帧跳。
- 用 grid-rows `0fr ↔ 1fr` 做出现/消失时，间距补偿放在 `::after` 里，不放在 padding 上。为什么：0fr 的轨道会被 padding 撑住，收尾时跳一下。
- 写了 inline style 之后，如果要用字符串比较来判断"是不是还是自己写的值"，存浏览器回读的值，不存自己拼的字符串。为什么：浏览器会对小数 px 四舍五入，`===` 永远不相等，hold 就永远释放不掉。这类逻辑要在真实浏览器里验证。
- 不要给消息行加 `contain: paint`，它会裁掉入场的 pop、阴影和聚焦环。
- 判断"这条要不要播入场"，不要用永久挂在消息对象上的标志位。用模块级的 WeakSet 记录已经展示过的正文（`useMessageBubbleEffects.ts` 的 `recordShownBody`）。为什么：列表虚拟化卸载后重新挂载时，标志位会让入场重播。

## 4. 已定的编排意图

下面每一条都是已经定下的编排。改其中任何一条都属于"改编排"，要先问。格式是：意图一句话，然后是代码位置。数值以代码里的常量为准。

### 流式展示的总编排

- **一条流按步骤排队展示。** 除了并行工具和后台工具，后一个组件的数据一到，前一个就用收尾动画快进到完成态，下一个从出现动画接上流的最新状态。轮到时已经定稿、并且已有后继的步骤，直接以完成态出现，不占出现时间。完整规则见 `docs/design/stream-display-sequencing.md`；实现在 `src/components/chat/messageBubble/displaySequencer.ts`。
- **一个步骤的节奏**：新行"读起来已打开"是 `ENTER_MS = 220`（`useFlowEnterMotion.ts`）；工具自动展开后的收尾折叠是 `TOOL_DETAILS_DURATION = 260`（`useToolDetailsMotion.ts`）；被快进的思考折叠是 `REASONING_COLLAPSE_MS = 300`（`useFlowEnterMotion.ts`）；被快进的正文，剩余部分按行淡入，用 `STREAM_REVEAL_DURATION = 180`（`useSmoothStreamPresentation.ts`）；被截断的文本步骤最多再打 `TEXT_DRAIN_MS = 1000`（`displaySequencer.ts`）。
- **同一刻出现的多行自上而下错开**：视口内每行晚 `BATCH_STAGGER_MS = 30`，最多 `BATCH_STAGGER_CAP_MS = 150`；视口外的行直接出现（`batchEntrance.ts`）。从三点接手的那一行原地形变，不参与错开。
- **只有已经确定终态的文字才按行淡入**（气泡落地时已有的字、被快进后一次放出的字），还没结束的段落走打字机。

### 文字与光标

- **打字机用临界阻尼弹簧追着到达位置走**：滞后 `LAG = 150`ms，速度 `MIN_SPEED`–`MAX_SPEED` = 0.03–1 字/ms，加速度上限 `MAX_ACCEL` = 满速 / `ACCEL_MS`(270)；`MAX_LAG_MS = 800` 只作为速度下限，而且同样受加速度约束。倒计时用没有钳过的墙钟时间，钳过的 `DT_CAP = 48` 只给速度累加器用（`useStreamingText.ts`）。
- **流式中的文字按壳的目标宽度排版**，不让正文跟着壳宽重排（不要给内容加 `max-width: 100%` 这类跟壳走的约束）。壳的宽度走 `stream` 弹簧（`useTextBubbleMotion.ts`），等待三点到首字的交接用同一条弹簧（`useAssistantHandoff.ts`）。
- **流式显示的文本扣住会来回变形的末尾**：只由 `` ` ~ - = `` 组成的末行，以及网址还没打完的 Markdown 链接，先不交给渲染（`holdTrailingMarker.ts`）。光标、淡入、MdPreview 共用同一个被扣住的值。为什么：从源头上不让块先变形再缩回。
- **流式光标**（`messageBubble/styles/animations.css` 的 `.stream-cursor`，以及 `useStreamCursor.ts`）：
  - 静止时闪烁（`cursor-blink`，1.06s），打字时常亮。
  - 停顿时变成主题色并缓慢呼吸（`cursor-stall-breathe`，1.4s）。
  - 自然结束时播 `CURSOR_EXIT_DURATION = 748`ms 的四段退出：收成点 → 点放大到 1.35 → 回到 1 → 缩没。
  - 正文后面紧接着工具时（被交接），不播 748ms 的收尾，而是用 `--motion-fade` 淡出；之后迟到的文字也不让光标再出现。
  - 减少动效时光标常亮，不闪也不呼吸。
  - 光标追字形的位置用 `STREAM_CURSOR_MOVE_DURATION = 90` 的临界阻尼（`useCursorFollowMotion.ts`）。
- **停顿提示**：消息流连着、列表 DOM `STREAM_STALL_DELAY = 800`ms 没有输出变化时，在最后一个 assistant 气泡后面显示三点。判断"静止"看的是 DOM，不看数据，属性变化和移动不算输出（`useStallIndicator.ts`、`useStreamCursor.ts`）。

### 出现与列表

- **消息表面从尾角长出**：`scale(0.4)` 起，走 `--motion-flow-pop`（过冲约 2% 后落定），透明度走更快的 `--motion-flow-fade`。用户气泡的 `transform-origin` 是 `bottom right`，AI 气泡和工具卡是 `top left`。看 `messageBubble/styles/text-entry.css` 和 `animations.css` 的 `.ai-bubble-animate`。
- **行展开时，内容长高会弯曲当前的运动**，带着速度去追新高度（`useFlowEnterMotion.ts`）。折叠时只淡出最后 `FOLD_FADE_PX = 120`px（块矮于 120px 时取它自己的高度）。
- **黏底只跟着长高，不跟着缩短**：文字长高时逐帧用临界阻尼跟随；内容里有等待三点时不跟随，以免它跟着每一行跳动。用户意图只认真实输入（wheel、touchmove、导航键、滚动条上的 pointerdown），不从 scroll 事件推断；读者点开一摞图也算离开底部（`detachFromBottomKey`），一摞从原地往下展开，不被推上去。下滑到离底部 `REATTACH_SLACK = 48`px 以内就重新吸附（`useStickToBottom.ts`）。
- **列表进出场**（`MotionList.vue`）：离开的行原地淡出，后面的行在同一帧开始上移；新行错开 50ms，最多 5 档。
- **空会话开始对话**：第一条消息的气泡照常从尾角长出；问候和水印在同一帧原地淡出，走 fade（`ChatCard.vue` 的 `.chat-empty-leave-active`）。这里用 CSS animation，不用 transition：transition 要等两帧后加上 leave-to 才开始，这期间气泡长在还没变淡的标题上。减少动效时直接移除。键盘开合时问候和水印不动，只有 dock 跟随，见 [behavior/composer.md](behavior/composer.md)「空会话的问候和水印不随键盘移动」。测试：`e2e/empty-screen-keyboard.spec.ts`。
- **计划条目切换**：更新计划照常出字，收到新条目后在原气泡上方撑开 HUD、亮蓝光。上一段同时自下而上收拢，完成后亮绿光。新消息照常入场，只有手动展开才自上而下滑出。收放时上面的气泡层级更高，保留自身阴影，行间留白不裁切内容。历史、分享和减少动效时直接显示最终状态。
- **历史里的标记**（如压缩分割线）只在直播时入场：分割线按 layout 弹簧从 0 打开高度并淡入，同时逐帧保持黏底锚定（黏底且溢出时上推更早气泡、非黏底或未溢出时下推下方气泡），标签再淡入、两侧线由中心向两边画出；压缩取消或失败时待定分割线收起离场；刷新、回放释放、虚拟化重挂和分享模式静态显示，减少动效时不播（`compaction/compactionDividerMotion.ts`、`useFlowEnterMotion.ts` 的 `pin` 选项、`ChatMessageRow.vue`）。

### 文件导航

- 文件空间目录树只有选中底色移动，文字和图标留在原位。连续切换从当前底色位置接续。打开或关闭预览引起的侧栏收放走已有布局弹簧，手动拖拽直接跟手。
- 文件空间切换目录时，表头保持静止。表头下方的内容进入子目录时从右侧轻移入场，回到祖先目录时从左侧入场。文件空间和环境文件页都在目录数据到达时用 `MotionList` 错峰显示条目。相同目录刷新保留同一条目的位置。
- 面包屑保留共同的父路径。进入子目录时路径向右展开，新段从右侧滑入。退回上级时，多出的路径段脱离布局，向右滑出并淡去。路径宽度与长路径的横向滚动共用布局弹簧，复制按钮紧跟末端，连续折返时从当前位置带着速度转向。开启减少动态效果时直接到位。

### 单个组件

- **多张图叠起和展开**：一摞就是这些图本身，展开和叠起是同一组元素在两种布局之间移动。整块的高度是唯一走弹簧的长度，用的是 layout 弹簧本身，不按距离拉长：负责人判断拉长后太慢（4 张图约 1.35s 才停稳，改后约 0.43s）。代价是它推着下方内容走时，起步的加速度最高约为 80px 位移时的 d/80 倍。张开程度 `--unfold` 由高度换算，每张图按它在一摞里的位置和列表里的位置之间插值，垫底两张的斜度随之摆正，藏在下面的图跟着淡入，「N 张」随之淡出、淡入，第一张旁边的切换按钮也跟着一起滑过去，所以各部分和高度同步；只有一摞的阴影不跟高度走，动起来时按 fade 淡入，摊开落定后淡出。时钟在换布局的那一帧画出来之后才起步；动到一半再点，从屏幕上当前的位置和速度折返。只播读者自己点的，和读者看着开始的新一轮带来的自动叠起；不在屏幕上、历史加载、减少动效时直接到终态；动的过程中图片或窗口尺寸变了，也直接到终态（`useImageFoldMotion.ts`，样式在 `ChatImages.vue`）。
- **运行中的工具灯呼吸**：`tool-tick-glow`，1.8s，灯核不动，只有柔光层透明度 0.25↔1（`tool-call.css`）；减少动效时柔光固定 0.6。调用结束时，柔光停在当时那一帧，再缓缓熄灭；刻度自己的透明度变化（比如转成已中止）也缓过去（`ToolCallHeader.vue`）。
- **+N/−N 翻牌**：每段 `FLIP_DURATION_MS = 300`，翻完停一下再翻下一段，不改成连续滚动。这是机械计分板的拟物意图（`ToolCallFlipCount.vue`）。
- **消息菜单**：从光标或箭头尖以 `scale 0.6 → 1` 的 pop 长出，透明度走 fade；关闭是立即的，和原生菜单一样（`MessageMenu.vue`）。
- **弹窗与移动端底部抽屉**：遮罩在同级兄弟层上按 `--motion-fade` 淡入淡出，面板本身不跟遮罩变淡；移动端（`<768px`）从屏底按 `--motion-layout` 整体上滑入场、下滑退场，顶部横条与非交互标题区支持跟手下拉，松手按 `springValue`（`layout`）与 `PROJECTION_MS` 速度投射回弹或顺势滑出；桌面端面板与遮罩同步按 `--motion-fade` 淡入淡出（`BaseDialog.vue`）。
- **工具内层折叠**：长文件面板、搜索结果、Grep、stdin 输入、无摘要 SendMessage 正文通过 `ToolInnerFold.vue` + `useHeightFold.ts` 走 layout 弹簧（Edit 成对折叠同样经 `useHeightFold.ts` 多目标模式同步走一条 `springDriver`），收起时只对被裁切的那半行渐隐，且额外列表行直到弹簧落定才卸载，避免中途跳变。其中 `Write` 面板通过 `pin="bottom"` 贴底对齐并使用顶部渐隐遮罩（展开按钮位于右上角），流式写入时始终露出正在生长的末尾。
- **工具流式出字**：流式传入的工具参数（卡片头部查询词、文件 `Write`/`Edit`、命令/stdin 输入、待办、提问、会话消息、Monitor、子 Agent、生图提示词、搜索/访问摘要及原始视图）共用聊天流的临界阻尼弹簧节奏与 `STREAM_REVEAL_DURATION = 180`ms 行内字符渐显（`useToolStreamText.ts`、`ToolStreamText.vue`）；已定稿前缀保持纯文本节点，避免整行重建与闪动；命令与 stdin 输出采用 `pace: false` 同步更新文字并对新追加内容做行内渐显。
- **按压下沉**：只有长按才下沉，轻点和从气泡上起手的滚动都不动它。按住满 `LONG_PRESS_MS = 400` 的那一刻，气泡走 stream 弹簧（最硬的一档，下一帧就看得到）沉下去，菜单同时弹出；手指不离开就一直沉着，抬起或被浏览器接管去滚动时回弹。以手指点为原点缩放，长边最多 8px、不超过 4%（`SINK_DEPTH`、`SINK_SCALE_MIN`，在 `sink.ts`）。回弹走 layout 弹簧，不用 pop，回到原位、不过冲。电脑上右键或 ⋮ 打开菜单时保持下沉，直到菜单关闭（`MessageMenu.vue`）。为什么：按下就开始沉的话，每次轻点、每次滚动起手气泡都会抖一下，误触明显。
- **会话行左滑**：开合按"位置 + 速度 × 99ms"投射判定，即 iOS 的 0.99/ms 减速（`PROJECTION_MS`，`SwipeConversationRow.vue`）。
- **AgentSymbol**：关键帧只在 `src/shared/ui/agentSymbolMotion.ts` 里改，外部预览页只作设计参考。只动 transform，减少动效时保持静态。换眼一律藏在眨眼里。状态切换顺序是：缓回 `MOTION_SETTLE_MS = 260` → 旧图标拧进螺母 `SWAP_OUT_MS = 140` → 新图标描出 `SWAP_IN_MS = 220`。
- **吃力的减速**：需要"吃力感"的循环用速度连续的单调三次样条（Fritsch-Carlson），减速但不停下，不用分段缓动（`compactSymbolMotion.ts`）。为什么：每段末尾速度归零会顿挫。
- **会话地图的写字指针**：以尖端为轴，只晃箭头（`ROCK` 关键帧，900ms 一轮），两点药丸不动（`ConversationMapPointer.vue`）。

## 5. 改动效的流程

1. **先分清是改实现还是改编排**（第 1 节）。只改实现的，交付时说明观感不变，以及靠什么验证了观感不变。
2. **改编排要先问**，并附上逐项对比：一个页签只差一项，包含改前和改后。在审查中被归为编排类的条目，交给需求方决定。
3. **演示靠录数据回放，不录视频。** 录下数据和动作，用真实组件实时回放（可以 0.1× 慢放、逐帧）。实验室在 `src/features/experience/lab/`，校验脚本是 `scripts/verify-motion-lab.mjs`。不要做一个能自己发会话的 live 页面去代替演示。
4. **每项动效问题都要有曲线佐证**：说明它为什么顿、为什么跳，要有位置或速度随时间的数据，不靠"看起来"。
5. **偶发的抖动先用探针复现**，找到"哪一帧让块变了"，再判断类型：瞬态语法（例如未闭合的 fence）在显示文本层扣住；布局算法本身不单调（例如表格列宽重分）在壳层持有最大值。不要在布局层或滚动层兜底（不加宽高动画，不改黏底）。
6. 改了 `tokens.ts` 要重新生成 `motion.css`（`bun scripts/gen-motion.ts`），然后跑 `spring.test.ts`。

## 6. 已知的平台限制

动效相关的浏览器和系统行为统一记录在 `docs/knowledge/` 里，这里只列出代码已经依赖的那几类，细节去看对应文档：

- WebKit：`linear()` 缓动带多个点时在主线程跑，主线程一卡动画就停（所以 CSS 默认用拟合的三次曲线，`followLayout` 采样成关键帧）；侧滑返回的快照时机；带 filter 的层的尺寸上限。见 [docs/knowledge/webkit.md](./knowledge/webkit.md)。
- iOS：键盘开合期间页面帧被延后、惯性滚动中写 `scrollTop`、惯性中点击被吞、standalone 模式的视口高度。见 [docs/knowledge/ios.md](./knowledge/ios.md)。
- Chrome：`lostpointercapture` 先于 `pointerup` 触发、backdrop 不按祖先圆角裁切等。见 [docs/knowledge/chrome.md](./knowledge/chrome.md)。

通用的一条：两帧之间创建的 Web Animation 在下一帧仍然画 `currentTime = 0`。这就是会被持续改目标的动效要用 `springDriver`、不用 WAAPI 的原因（`springAnimate.ts` 文件头）。

## 7. 写完一个动效前的自检

- 时长和曲线是不是都来自 `MOTION` / `--motion-*`，没有新增 `cubic-bezier(` 或裸的 ms 字面量？
- 目标会不会在动画进行中变？会的话，用的是 `springDriver` / `springValue` / `sharedSpring`，而不是 WAAPI 或 CSS transition？
- 中途改目标、反转（展开到一半又收起）时，是不是从屏幕上当前的位置和速度续上？
- 这组长度是不是还有别的机制在写？有的话，有没有通过 `sharedSpring` 登记 owner？
- 尺寸动画的起点是不是"上次绘制"的值，而不是 patch 之后读到的新值？
- `prefers-reduced-motion` 下是不是直接到终态，并且没有遗留 inline style？
- 刷新页面、加载历史、虚拟化重新挂载时，会不会重播一次入场？
- 动的是不是 transform / opacity？如果动了布局属性，有没有用 `followLayout` 或 `layoutSpring(distance)` 控制大位移的观感？
- 有没有改到第 4 节列出的任何一条编排？改到了就先问。
