# Mochy iOS UI/UX 分册执行规格 03：对话消息流、工具卡、媒体与底部输入区

> 本分册是 `docs/ios-ui-spec.md` 第 4 节索引下的 **03 号执行规格书**，覆盖 iOS 26+ 原生客户端聊天页的完整主干：空会话首屏、消息流 Chrome 与特殊行、气泡/思考/流式/Markdown、全量 20+ 友好工具卡与审批提问、对话图片与全屏灯箱、运行故障/排队/草稿交接/滚动物理、触控长按 `MessageMenu` 与不透明 `ToolSourcePane`、以及底部浮动 Dock 与一体化输入框。
>
> **审计基线**：基于 `feat/ios-app-v1`（提交 `c719d1ea`）已合并的 `ios/` 代码与当前仓库 `web/` 源码及 `web/docs/behavior/` 行为契约逐项交叉核查。

---

## 0. 规范口径与审计总览

### 0.1 分类与勾选口径

- **`WEB-PIXEL-PARITY`（默认强制）**：容器结构、尺寸（pt）、圆角、间距、材质分层、描边/零描边规则、字号字重、ink 阶梯、图标语义、中文文案、交互边界与全部状态必须与 `web/` 像素级一致。严禁使用系统默认 `Form`、`.insetGrouped` `List`、Apple 灰色分组卡片、股票风格 `.contextMenu` 替代自定义水平消息条。
- **`IOS-NATIVE-R1`（iOS 26 HIG Liquid Glass 外壳特化）**：仅允许在悬浮玻璃外壳层（如 `BackToBottomButton` 34pt 水滴图钉、`MessageMenu` / `ComposerResponderMenu` / `ThinkingControl` / `ImageParamsControl` 浮层材质）接入 `.glassEffect(.regular.interactive(), ...)`，同时保留 Mochy 精确几何与亮边/低透明退化规则。
- **`IOS-NATIVE-R2`（硬件与 OS 原生能力）**：仅用于 Web 无法做到的系统能力：Core Haptics（`TactileEngine`）、`.ambient` 微音效（`AmbientSoundEngine`）、原生相机 / `PhotosPicker` / `UIDocumentPickerViewController` / 相册保存与 `UIActivityViewController`、交互式拖动收键盘（`.scrollDismissesKeyboard(.interactively)`）以及点击发送保持键盘开启。
- **复选框口径**：`- [x]` 仅在当前 `ios/` 代码已 **100% 像素级、行为级完整实现** 时勾选；存在任何视觉、交互、状态、偏好或接口差距一律标 `- [ ]` 并逐条列出精确差距与涉及的 Swift 文件。

### 0.2 全局共享视觉与状态基线（各条目状态矩阵共用基准）

所有清单条目的 11 态矩阵均继承以下全局材质规则（具体差异在各条内显式覆写）：
- **`light-clear`（浅色清透，默认）**：画布 `L=0.948` 叠暖白→冷白 40%–100% 彩度衰减窗光；气泡 `--bubble-assistant` / `--bubble-user` 零描边 + `shadow-bubble`；`.workspace-raised` 为 94% 不透明无模糊层。
- **`light-classic`（浅色经典）**：窗口彩度系数恒为 100%，气泡目标明度与光影渐变与 `light-clear` 相同。
- **`dark`（深色）**：不用描边，仅靠明度阶梯（canvas `0.158` → plate `0.215` → card `0.246` → raised `0.294`）；`--bubble-assistant` 明度差 `0.042`；气泡内部 `--ink-3` 自动升档至 `--ink-2` 以保证可读对比度。
- **`reducedMotion`（减少动态效果）**：取消缩放、弹跳、粒子、呼吸光与高度弹簧，直接落定终态；运行光/工具刻度光晕固定 `opacity: 0.6`；流式光标保持常亮不闪烁。
- **`reducedTransparency`（降低透明度）**：关闭全部 `backdrop-filter` / `.glassEffect` 与窗光；窗格及 `.text-glass` 退回 `--plate-solid`，输入框、浮层、胶囊与滑块退回 `--raised-solid`，胶囊激活态退回 `--island-active-solid`。

### 0.3 实现总表（共 40 项：`[x] 40` / `[ ] 0`）

| 章节 | 范围 | 总项数 | 已完成 `[x]` | 待补齐 `[ ]` | 涉及 iOS 目录 |
| --- | --- | ---: | ---: | ---: | --- |
| §1 | 空会话首屏 | 2 | 2 | 0 | `ios/App/Features/Chat/EmptyChatPosterView.swift`, `ChatView.swift` |
| §2 | 消息流 Chrome 与特殊行 | 6 | 6 | 0 | `MessageTranscriptChrome.swift`, `MessageRowView.swift`, `ChatTranscriptScrollView.swift` |
| §3 | 气泡、思考、流式与 Markdown | 6 | 6 | 0 | `ThinkingCardView.swift`, `MessageRowView.swift`, `MarkdownBlocks.swift`, `MarkdownTextView.swift` |
| §4 | 全量 20+ 工具卡、文件组与审批/提问 | 7 | 7 | 0 | `StatusLampView.swift`, `ToolCallCardView.swift`, `FriendlyToolFormatter.swift`, `AskUserCardView.swift`, `MochyToolNameCatalog.swift` |
| §5 | 对话图片与全屏灯箱 | 3 | 3 | 0 | `MessageAttachmentsView.swift`, `ios/App/Shared/Media/**` |
| §6 | 故障、排队、草稿交接与滚动物理 | 5 | 5 | 0 | `RunTroubleView.swift`, `InboxQueueStripView.swift`, `DraftRouteHintView.swift`, `ChatTranscriptScrollView.swift`, `BackToBottomButtonView.swift` |
| §7 | 长按 `MessageMenu` 与 `ToolSourcePane` | 2 | 2 | 0 | `MessageRowView.swift`, `ToolSourcePaneView.swift` |
| §8 | 底部浮动 Dock 与一体化输入框 | 9 | 9 | 0 | `ComposerBarView.swift`, `ResponderSheetView.swift`, `ios/App/Features/Chat/Composer/**` |
| **合计** | | **40** | **40** | **0** | |

---

## §1 空会话首屏（Empty Screen）

### `T-01` 键盘不变形空态问候语 `EmptyGreeting` 与历史加载过渡

- [x] **`T-01` 键盘不变形空态问候语 `EmptyGreeting` 与历史加载过渡** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/emptyScreen/EmptyGreeting.vue`、`web/src/components/chat/AgentChatCard.vue`（`#empty-state`）、`web/src/components/chat/ChatCard.vue`（`.chat-empty-leave-active`）、`web/docs/behavior/composer.md` §2「空会话的问候和水印不随键盘移动」、`web/docs/motion.md` §4「空会话开始对话」。
- **分类**：`WEB-PIXEL-PARITY`（空屏布局、文案与键盘不变形几何必须与 Web 一致，避免键盘收起/展开时标题与首条气泡重叠）。
- **精确布局与视觉规则**：
  - 容器：绝对叠层覆盖于滚动视口之上（不占文档流，使首条用户气泡与 `DraftRouteHint` 从顶部开始），`allowsHitTesting(false)`，必须对软键盘施加 `.ignoresSafeArea(.keyboard)`，始终按**无键盘时的完整视口高度 `H_full`** 计算坐标。
  - 垂直定位：顶部留白 `headerClear + 24pt`（沉浸态 `safeAreaTop + 52 + 24`），底部截止线为 `H_full / 3 + headerClear + 24pt`，内部文字块 `Spacer` 上下居中（使块中心位于整屏上 1/3 处；高度不足时自然贴顶不溢出）。
  - 水平内边距：`width <= 480pt` 时 `24pt`；`Compact` 档且 `width > 480pt` 时 `32pt`；`Regular Medium / Expanded` 档按 `max(32pt, (width - 1488pt) / 2 + 40pt)` 计算并遇垂直折痕时动态限制标题最大宽。
  - 字体与色阶：
    - 主标题：`Plus Jakarta Sans` + `PingFang SC`，字重 `500`（Medium），字号随窗宽线性插值 `32pt @ 390pt` → `44pt @ 690pt`（超出钳位），行高 `fontSize + 8pt`，前景色 `tokens.ink`。
    - 副标题：与主标题垂直间距 `12pt`（`mt-3`），`16pt / 24pt / 400`（`MochyFont.custom(size: 16, weight: .regular)`），前景色 `tokens.ink2`。
  - 文案（按 `ResponderStore.mode` 切换）：
    - Agent 模式：主标题 `有什么想完成的？`；副标题 `直接开始，需要时再调整能力。`
    - Chat 模式：主标题 `和当前模型聊聊`；副标题 `只对话，不调用工具。`
    - 历史加载中（`messages.isEmpty && isLoadingHistory`）：居中 `24×24pt` 旋转指示器（`tokens.ink3`），无障碍标签 `正在加载会话历史`，不显示问候语与水印。
- **API / SSE 与显示偏好绑定**：
  - 绑定 `ResponderStore.mode`（切换 Agent/Chat 实时更新文案）；`ChatSessionStore.messages.isEmpty`、`ChatSessionStore.isLoadingHistory`。
  - 无独立显示偏好开关。
- **全量状态矩阵**：
  - `loading`：居中 24pt spinner（`ink3`），隐藏问候与水印。
  - `empty`：展示对应模式问候语 + 水印；键盘弹起后输入框上推停在问候下方，问候零位移。
  - `default`：有消息时移除；首条消息发出当帧原地执行 `fade`（236ms）淡出，避免气泡压在未淡出标题上。
  - `streaming`：与 `default` 同（已离场）。
  - `error`：若发送失败回退空会话，重新淡入问候语。
  - `disabled`：配置加载受阻时问候语仍按当前模式静态展示。
  - `light-clear` / `light-classic` / `dark`：`ink` 与 `ink2` 随当前预设 OKLCH 调色板自动切换。
  - `reducedMotion`：首条消息发送时立即移除，不做淡出动画；模式切换文案直接替换。
  - `reducedTransparency`：无玻璃层，行为不变，文字对比度满足 WCAG AA。
- **手势、弹簧与触觉**：不可交互（`allowsHitTesting(false)`），无手势与触觉；离开动效为 `MochyMotion.fade`（160ms response / 1.0 damping，沉降 236ms）。

### `T-02` `-12°` 倾斜模式水印 `MochyEmptyWatermarkView` 与底部裁切

- [x] **`T-02` `-12°` 倾斜模式水印 `MochyEmptyWatermarkView` 与底部裁切** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/emptyScreen/EmptyWatermark.vue`、`web/src/components/chat/AgentChatCard.vue`（`#empty-watermark`）、`web/docs/design-system.md` §1（`--watermark`）。
- **分类**：`WEB-PIXEL-PARITY`（装饰水印的尺寸比例、角度、细描边与穿入输入框底部的构图是 Mochy 空屏标志性视觉）。
- **精确布局与视觉规则**：
  - 图形：`mode == .agent` 渲染 `AgentSymbolView(state: .rest, strokeScale: 0.45)`；`mode == .chat` 渲染 `MochyConversationIcon(filled: false, strokeScale: 0.45)`（填充部分保持填充，描边按原宽约 0.45 倍绘制，等效 24px 坐标系 `stroke-width: 0.65`）。
  - 尺寸：`markSize = min(max(230, min(340, paneWidth * 0.5)), H_full * 0.4)`，1:1 正方形。
  - 定位：放置在滚动视口外、浮动 Dock 之下（避免被滚动区底部 24pt 渐隐遮罩提前切淡，而是由输入框层压住其下沿）；`.ignoresSafeArea(.keyboard)`；右缘在 `Compact` 档位超出右侧边界 `28pt`，在 `Regular` 档位对齐居中 `784pt` 阅读列右缘外侧；底缘 `composerHeight - 40 - markSize / 10`；旋转 `-12°`（顺时针为正，即逆时针 12°）；外层视口 `clipped()` 防止撑出横向滚动。
  - 颜色：`tokens.watermark`（`ink` 叠 6% 不透明度，纯装饰不参与文字不加 alpha 规则）。
- **API / SSE 与显示偏好绑定**：绑定 `ResponderStore.mode`、`ChatSessionStore.messages.isEmpty && !isLoadingHistory`、`composerHeight` 几何测量。
- **全量状态矩阵**：
  - `loading`：隐藏。
  - `empty`：静态显示，键盘弹起时不动并被键盘自然遮盖。
  - `default` / `streaming`：首条消息进入当帧 `fade`（236ms）淡出后移除。
  - `error` / `disabled`：空会话下保持静态显示。
  - `light-clear` / `light-classic` / `dark`：`tokens.watermark`（各自模式 `ink` 6%）。
  - `reducedMotion`：首条消息进入直接移除，无淡出；模式切换无过渡。
  - `reducedTransparency`：仍保持 6% 极淡装饰；系统开启 `accessibilityDifferentiateWithoutColor` 或高对比度（相当于 `forced-colors`）时隐藏水印。
- **手势、弹簧与触觉**：`allowsHitTesting(false)`、`accessibilityHidden(true)`；无手势与触觉。

---

## §2 消息流 Chrome 与特殊行（Transcript Chrome & Special Rows）

### `T-03` 居中时间分隔 `MessageTimeSeparator`

- [x] **`T-03` 居中时间分隔 `MessageTimeSeparator`** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/MessageTimeSeparator.vue`、`web/src/components/chat/messageTimeSeparator.ts`、`web/src/features/chat/utils/conversationLabels.ts`、`web/docs/behavior/chat-labels.md`。
- **分类**：`WEB-PIXEL-PARITY`（IM 居中时间戳是核心对话节奏锚点，时间判定规则跨三端一致）。
- **精确布局与视觉规则**：
  - 容器：全宽水平居中，无两侧横线，`padding(.vertical, 8)`，不可选中文本。
  - 文字：`MochyFont.metaMono`（11pt / 16pt / 400 等宽）、`.monospacedDigit()`、颜色 `tokens.ink3`。
  - 格式化规则（按用户本机时区）：
    - 当天：`HH:mm`（如 `14:05`）
    - 同年非当天：`M月d日 HH:mm`（如 `5月8日 09:30`）
    - 跨年：`yyyy年M月d日 HH:mm`（如 `2025年12月31日 23:59`）
  - 展示判定（独立于发言者署名，且在工具卡合并前判定）：首条实质内容、跨自然日、或距上一段最后实质内容**严格超过 300 秒（`> 300s`）** 任一满足即显示；已出现的时间分隔不被前条气泡迟到更新抹除；占位无内容时间。
- **API / SSE 与显示偏好绑定**：
  - 绑定消息服务端内容时间字段（历史 `extra._content_start_at` / `_content_end_at`，回退 `created_at`；SSE 流事件内容时间戳）。
  - 绑定偏好 `PreferenceStore.hideTimestamp`（为 `true` 时全局隐藏）。
- **全量状态矩阵**：
  - `loading` / `empty`：不渲染。
  - `default`：历史加载直接静态呈现。
  - `streaming`：实时新气泡触发新时间分隔时，高度 `0 → natural` 沿 `MochyMotion.layout` 展开并淡入，平滑下推气泡。
  - `error` / `disabled`：按时间戳照常显示。
  - `light-clear` / `light-classic` / `dark`：`tokens.ink3`（无背景底色）。
  - `reducedMotion`：直接出现，不做高度展开。
  - `reducedTransparency`：无玻璃层，行为一致。
- **手势、弹簧与触觉**：无交互、无触觉；实时展开走 `MochyMotion.layout`（260ms, damping 1.0）。

### `T-04` 上下文压缩分隔线 `CompactionDivider` + `CompactSymbol`

- [x] **`T-04` 上下文压缩分隔线 `CompactionDivider` + `CompactSymbol`** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/compaction/CompactionDivider.vue`、`web/src/components/chat/compaction/compactionDividerMotion.ts`、`web/src/components/chat/CompactSymbol.vue`、`web/src/components/chat/compactSymbolMotion.ts`、`web/docs/motion.md` §4「历史里的标记」「吃力的减速」。
- **分类**：`WEB-PIXEL-PARITY`（上下文压缩边界与可展开摘要面板是长对话核心语义）。
- **精确布局与视觉规则**：
  - 外层容器：`padding(.bottom, 24)`（`pb-6`），水平居中行 `HStack(spacing: 12)`，字体 `12pt / 20pt / 400`（`MochyFont.caption`），颜色 `tokens.ink3`。
  - 两侧渐变细线：高度 `1pt`，弹性撑满两侧；左线 `tokens.line.zeroAlpha → tokens.line`（`transform-origin: right`），右线 `tokens.line → tokens.line.zeroAlpha`（`transform-origin: left`），**严禁向 `.clear`（透明黑）插值**以免中段发灰。
  - 中央标签（3 种形态）：
    1. **压缩中**（`state == .compacting`）：`CompactSymbolView(size: 13, working: true)` + `4pt` + `正在压缩中`，整行轻微脉冲（`animate-pulse`，`reducedMotion` 关闭）。
    2. **已完成且有摘要**（`expandable`）：胶囊按钮 `Capsule()`，`padding(.vertical, 2)`、`padding(.leading, 10)`、`padding(.trailing, 8)`，`gap: 4pt`，含 `CompactSymbolView(size: 13, working: false)` + `上下文已压缩` + `ChevronRight`（`12×12pt`，展开时沿 `layout` 弹簧顺时针旋转 `90°`）。悬停/按压底色 `tokens.fill1`，展开态底色 `tokens.fill2`、字色升为 `tokens.ink2`。
    3. **已完成无摘要**：纯文本行 `CompactSymbolView(size: 13)` + `上下文已压缩`（无展开按钮）。
  - 展开摘要面板（仅 `expandable`）：顶部间距 `8pt`，居中最大宽 `672pt`（`max-w-2xl`），最大高 `320pt` 内部可滚，`padding: 12pt`，圆角 `12pt`（`rounded-xl`），底色 `tokens.fill1`，字体 `MochyFont.codeSmall`（12pt / 20pt mono），前景色 `tokens.ink2`，支持文本选择（`.textSelection(.enabled)`）。
- **API / SSE 与显示偏好绑定**：
  - 绑定压缩 SSE 事件（`CUSTOM compaction_started` / `compaction_finished` / `compaction_failed`）及历史消息的 `compactionSummary` 字段。
  - 点击展开时调用 `detachFromBottom()` 脱离贴底，并通过 `retainedState` 按 `rowKey` 记住展开状态。
- **全量状态矩阵**：
  - `loading` / `empty`：不渲染。
  - `default`：历史与回放释放时静态显示终态，默认收起。
  - `streaming`（直播触发压缩）：先按 `layout` 弹簧从 `0` 高度打开（同步保底锚定），标签淡入，两侧细线从中心向两端画开；若压缩取消/失败，待定分隔线反向收起离场。
  - `error`：压缩失败时收起待定分隔线并由顶部 notice 提示。
  - `disabled`：分享截图模式下不可展开/收起。
  - `light-clear` / `light-classic` / `dark`：`tokens.line` 叠加在任意背景均拉开一档明度；`tokens.fill1`/`fill2` 随模式派生。
  - `reducedMotion`：压缩中不脉冲、`CompactSymbol` 保持静止、展开/收起无过渡动画。
  - `reducedTransparency`：无玻璃层，行为一致。
- **手势、弹簧与触觉**：点击胶囊切换展开并触发 `TactileEngine.branchSwitchTick()`；展开动画走 `MochyMotion.layout`；`CompactSymbol` 压缩中遵循单调三次样条吃力减速循环。

### `T-05` 计划条目 HUD `TodoChapterRow`

- [x] **`T-05` 计划条目 HUD `TodoChapterRow`** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/todoChapter/TodoChapterRow.vue`、`web/src/components/chat/todoChapter/useTodoChapterView.ts`、`web/src/components/chat/todoChapter/useChapterFoldMotion.ts`、`web/docs/design-system.md` §7「计划条目 HUD」、`web/docs/motion.md` §4「计划条目切换」。
- **分类**：`WEB-PIXEL-PARITY`（计划章节 HUD 的状态图标、计时、步数与折叠体验是 Agent 长任务可读性的核心设计）。
- **精确布局与视觉规则**：
  - 位置：作为独立虚拟行（`ChatVirtualRow.chapter`）位于「更新计划」及该条目所属消息组上方；顶部复用 `RowTopChrome`（时间分隔/压缩分隔）与 `MessageSenderHeader`。
  - 触发行按钮：`HStack(spacing: 6)`，`padding(.horizontal, 6)`、`padding(.vertical, 2)`，圆角 `8pt`，高度自适应单行（`16pt` 行高），宽限同助手气泡最大宽度。
  - 左侧状态图标（`14×14pt`）：
    - `in_progress`：`Loader2` 旋转（`tokens.lampRun`）+ 同尺寸 `6pt` `tokens.lampRunGlow` `1.8s` 呼吸光晕（`0.28 ↔ 1.0`）。
    - `completed`：`AnimatedCheck`（`tokens.okInk`）；刚完成（`visualPhase == .completing`）时叠加无边界翡翠光晕扩散（`todo-chapter-pulse-bloom` + `todo-chapter-pulse-sweep` 沿 `layout × 1.35~1.5` 扫过）。
    - `blocked`：`MessageQuestion`（`tokens.accentInk`）+ 尾部标签 `待你确认`（`12pt medium tokens.accentInk`），强制展开不可收起。
    - `failed`：`AlertCircle`（`tokens.dangerInk`）+ 尾部标签 `失败`（`12pt medium tokens.dangerInk`）。
    - `aborted`：`Square`（`tokens.ink3` 60%）+ 尾部标签 `已中止`（`12pt tokens.ink3`）。
    - `cancelled`：`XCircle`（`tokens.ink3`）。
  - 标题文案：`12pt / 16pt` 单行截断；`in_progress`/`blocked`/`failed` 用 `500` 字重 + `tokens.inkSoft`；`cancelled` 用 `400` + `tokens.ink3`；其余用 `400` + `tokens.ink2`。
  - 耗时指标（历史缺少 `startedAt` 时隐藏）：`Timer`（`14×14pt`）+ `2pt` + `formatRunElapsed`（`4s` / `1m 12s`，`12pt tabular-nums tokens.ink3`），执行中每秒刷新，切换条目定格。
  - 步数指标（`stepCount > 0` 时从 0 宽沿 `layout` 弹簧滑入展开）：右倾 `22°` 缩至 `0.9x` 的实心 `Footprints`（`14×14pt`, `strokeWidth: 0.6`）+ `2pt` + 步数数字（`12pt tabular-nums tokens.ink3`）。
  - 尾端折叠箭头：`ChevronRight`（`14×14pt`, `tokens.ink3`），展开时顺时针旋转 `90°`（分享导出时隐藏）。
  - 新条目入场态（`placeholder` / `revealing`）：无边框蓝色流光胶囊占位条（`--lamp-run` 22%→4% 渐变 + 内部扫光），揭晓时内容从左向右 `clip-path` 擦除露出。
  - 章节尾部控件：下方可挂 `StallPill`，以及当本章节处于轮末时挂 `AssistantBranchPager` + `重试` 胶囊钮（`24pt` 高、`RotateCcw 14pt` + `重试`）。
- **API / SSE 与显示偏好绑定**：
  - 由消息序列中的 `TodoWrite` 工具调用及 `todoMeta` 投影生成章节；切换条目时上一段自下而上收拢、完成后亮绿光；仅手动点击展开时自上而下滑出；历史加载默认收起（`blocked` 含待答提问时强制展开）。
- **全量状态矩阵**：
  - `loading` / `empty`：不渲染。
  - `default`：历史章节直接展示终态，收起态不显示成员气泡。
  - `streaming`：当前 `in_progress` 条目自动展开、实时跳秒、步数随工具/正文增加平滑滑出。
  - `error`：显示 `failed` 红标 `失败`，可展开查看失败详情。
  - `disabled`：分享模式或 `forceExpanded`（待答提问）时锁定展开不可点击。
  - `light-clear` / `light-classic` / `dark`：`lampRun` / `okInk` / `dangerInk` / `accentInk` 随主题派生。
  - `reducedMotion`：隐藏完成翡翠光晕与流光占位，呼吸光晕固定 `opacity: 0.6`，折放直接切换无动画。
  - `reducedTransparency`：无玻璃材质，行为一致。
- **手势、弹簧与触觉**：点击整行切换章节展开/收起，触发 `TactileEngine.branchSwitchTick()`；展开/收起走 `MochyMotion.layout`，被折起的上层气泡保持较高层级与自身阴影不裁切。

### `T-06` 被替代输出折叠 `Superseded` 与 `fromSessionId` 来源链接

- [x] **`T-06` 被替代输出折叠 `Superseded` 与 `fromSessionId` 来源链接** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/ChatMessageRow.vue`（`headsSuperseded`、`superseded-toggle`、`fromSessionId`）、`web/src/features/chat/utils/runContinuation.ts`、`web/docs/behavior/streaming.md` §1「重试时保留旧输出，默认折叠」、`web/docs/behavior/chat-labels.md`。
- **分类**：`WEB-PIXEL-PARITY`（重试/继续产生的半截输出必须默认折叠且保留独立署名边界，防止污染主对话流）。
- **精确布局与视觉规则**：
  - 折叠触发按钮（仅连续 `superseded` 片段的首条显示）：`HStack(spacing: 2)`，`marginBottom: 8pt`（`mb-2`），字体 `MochyFont.caption`（12pt / 16pt），颜色 `tokens.ink3`，前导 `12×12pt` `ChevronDown`（折叠态）或 `ChevronUp`（展开态），文案分别为 `已中断的输出` / `收起`。
  - 折叠态：该连续组内全部 `superseded` 消息气泡隐藏；展开态：按原样渲染气泡及其独立 `MessageSenderHeader`（其署名**不可**替后面紧跟的当前回复署名）；其中未执行工具标注 `未执行` 或 `未执行 · 参数未完成`。
  - 跨会话消息来源链接（当 `message.fromSessionId` 非空且未折叠）：右对齐 `12pt tokens.accentInk` 链接文字 `来自会话 <fromSessionId>`，点击跳转对应会话。
- **API / SSE 与显示偏好绑定**：
  - 直播触发：`CUSTOM round_discard` 且 `preserved == true` 时立即保留半截输出并默认折叠为 `已中断的输出`，旧消息移出显示排队器；历史恢复读取消息 `extra._superseded`。
- **全量状态矩阵**：
  - `loading` / `empty`：不渲染。
  - `default` / `streaming`：默认折叠（`folded = true`），新尝试另起气泡；点击切换展开/收起并记住本会话内手动状态。
  - `error` / `disabled`：照常可展开查看被替代内容。
  - `light-clear` / `light-classic` / `dark`：`tokens.ink3` / `tokens.accentInk` 随主题切换。
  - `reducedMotion` / `reducedTransparency`：直接切换显隐，无玻璃依赖。
- **手势、弹簧与触觉**：点击切换按钮触发 `TactileEngine.branchSwitchTick()`；点击 `fromSessionId` 导航至目标分支。

### `T-07` 系统注入消息提示药丸 `SystemNoticePill` 与未识别隐藏上下文折叠

- [x] **`T-07` 系统注入消息提示药丸 `SystemNoticePill` 与未识别隐藏上下文折叠** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/SystemNoticePill.vue`、`web/src/features/chat/utils/systemNotice.ts`、`web/src/components/chat/MessageBubble.vue`（`isHidden`）、`web/docs/behavior/tools-and-thinking.md` §6。
- **分类**：`WEB-PIXEL-PARITY`（居中提示药丸 + 按需展开原文是 IM 语义下系统事件与模型注入上下文的标准呈现）。
- **精确布局与视觉规则**：
  - 识别的系统通知药丸（`SystemNoticePill`）：
    - 外层居中全宽，`marginBottom: 8pt`。
    - 药丸按钮：胶囊圆角（`Capsule`），`padding: top 2pt, right 8pt, bottom 2pt, left 10pt`，`gap: 4pt`，底色 `tokens.fill1`（按压/展开态升为 `tokens.fill2`），文字 `12pt / 16pt` 单行截断 `tokens.ink3`，尾部 `Code2`（`11×11pt`，常态 `tokens.ink3`，展开态升为 `tokens.ink2`）。
    - 文案规则：后台任务完成/失败、后台命令可能在等输入、`Monitor 已触发：<说明>`、`Monitor 已停止（检查连续失败）：<说明>`、`Monitor 已停止（环境已不可用）：<说明>`（说明为空回退 Monitor id）、已提醒更新待办、已载入记忆、已附上委派说明；其余被单个 XML 标签整体包裹的统一写 `系统提示`。
    - 展开原文区：顶部间距 `8pt`，居中最大宽 `640pt`，最大高 `320pt` 可滚动，`padding: 12pt`，圆角 `12pt`，底色 `tokens.fill1`，字体 `12pt / 20pt mono`，前景色 `tokens.ink2`，保留原文换行且任意字符可折行，支持文本选择；收起时不可交互/跳过辅助焦点。
  - 未识别纯文本隐藏消息：最大宽 `95%`（Regular 阅读列内 `85%`），收起高 `56pt`（`3.5rem`）且底部 `39pt`（`2.45rem`）透明渐隐遮罩，下方 `12pt tokens.ink3` 切换行（`ChevronDown 12pt` + `后台任务通知` / `system context`，展开后 `ChevronUp 12pt` + `收起`）。
  - 分组规则：插在运行中的通知（`continuesRun == true`）保留前后助手署名连续性，**但打断紧邻工具的 4pt 窄间距**（恢复为 8pt 正常间距）；唤醒已结束主 AI 的通知开启新发言并允许新署名。
- **API / SSE 与显示偏好绑定**：绑定 `message.hidden`、`message.continuesRun`、`message.notice`；未识别隐藏块初始折叠受 `secondaryLongContentAutoCollapse` 控制；展开态按行键持久化于当前会话 `retainedState`。
- **全量状态矩阵**：
  - `loading` / `empty`：不渲染。
  - `default` / `streaming`：默认收起原文，点击丝滑展开；直播插入与历史重载分组一致。
  - `error` / `disabled`：正常可读可展开。
  - `light-clear` / `light-classic` / `dark`：`tokens.fill1`/`fill2` 与 `tokens.ink3`/`ink2` 随模式派生。
  - `reducedMotion`：折叠区立即切换无弹簧。
  - `reducedTransparency`：纯中性填充无玻璃，表现一致。
- **手势、弹簧与触觉**：点击药丸切换展开并触发 `TactileEngine.branchSwitchTick()`；折叠高度走 `MochyMotion.layout`。

### `T-08` 连续发言者署名头 `MessageSenderHeader`

- [x] **`T-08` 连续发言者署名头 `MessageSenderHeader`** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/messageBubble/MessageSenderHeader.vue`、`web/src/features/chat/utils/conversationLabels.ts`、`web/docs/behavior/chat-labels.md`。
- **分类**：`WEB-PIXEL-PARITY`（IM 对话署名归属规则跨端一致，确保多模型/多 Agent 协作与重启 run 清晰可辨）。
- **精确布局与视觉规则**：
  - 容器：`HStack(alignment: .center, spacing: 8)`，`padding(.leading, 4)`、`padding(.bottom, 4)`（`mb-1 ml-1`），仅助手消息且 `!hideLabel` 时显示。
  - 头像：`ModelAvatarView(size: .message)`（`20×20pt`，`shrink-0`，静态 `.rest`）。
  - 名称与副标题：`HStack(alignment: .firstTextBaseline, spacing: 8)`：
    - 主名：`MochyFont.bodyMedium`（14pt / 22pt / 500），颜色 `tokens.inkSoft`，单行截断；Agent 模式显示预设名（查不到回退 `agent_name` 或 `Agent`），Chat 模式显示模型目录名。
    - 副标题（仅 Agent 模式且有模型名时显示）：`MochyFont.caption`（12pt / 16pt / 400），颜色 `tokens.ink3`，单行截断，显示所选模型目录名。
  - 显示判定（与时间分隔完全独立）：首次 AI 内容、用户发言之后、Agent 或模型身份变化、或主 AI 执行结束后重新启动（新 run）显示；同一执行内正文/思考/工具共用署名；时间分隔、跨日、渠道切换、重试、网络重连、执行接管不触发新署名；被替代输出不替当前回复署名。
- **API / SSE 与显示偏好绑定**：读取 `ResponderStore.models`、`ResponderStore.presets`、消息 `mode`/`agent`/`agent_name`/`model`/`selected_model`/`runId`。
- **全量状态矩阵**：
  - `loading` / `empty`：不渲染。
  - `default`：历史静态渲染。
  - `streaming`：新行带 `animate == true` 时执行 `translateX(-12pt) → 0`（`layout`）+ `opacity 0 → 1`（`fade`）。
  - `error` / `disabled`：首句即报错的行仍保留独立署名头。
  - `light-clear` / `light-classic` / `dark`：`inkSoft` 与 `ink3` 随模式派生。
  - `reducedMotion`：禁用入场滑移与淡入。
  - `reducedTransparency`：无玻璃层，行为一致。
- **手势、弹簧与触觉**：不可点击，不响应长按菜单（带 `data-message-chrome` 语义）；入场走 `MochyMotion.layout` + `MochyMotion.fade`。

---

## §3 气泡、思考过程、流式输出与 Markdown（Bubbles, Reasoning, Streaming & Markdown）

### `T-09` 思考过程折叠区 `ThinkingCardView`

- [x] **`T-09` 思考过程折叠区 `ThinkingCardView`** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/MessageBubble.vue`（`reasoning-section`）、`web/src/components/chat/messageBubble/reasoningLabel.ts`、`web/docs/behavior/tools-and-thinking.md` §5、`web/docs/design-system.md` §2。
- **分类**：`WEB-PIXEL-PARITY`（极简无框 2pt 竖线思考区是 Mochy 区别于重卡片竞品的关键视觉特征）。
- **精确布局与视觉规则**：
  - 外层：无背景框、无圆角边框，位于助手气泡上方，`padding(.leading, 4)`、`marginBottom: 4pt`，最大宽度 `95%`（Regular 阅读列内 `90%`）。
  - 标题行（`HStack(spacing: 6)`）：`MochyThinkingBulbIcon(size: 16)`（`offset(y: -1)`，`tokens.ink3`，流式中 1.8s 脉冲）+ `MochyFont.caption`（12pt，`tokens.ink3`）+ `ChevronRight`（收起）/ `ChevronDown`（展开，`12×12pt`，`tokens.ink3`）。
    - 文案规则：带标题态思考中写 `思考中`（不跳秒）；结束后 `<60s` 写 `思考 N 秒`（四舍五入，`<1s` 按 `1` 秒），`>=60s` 写 `思考 M 分 S 秒`，无时长写 `思考过程`。
    - 简洁模式（`reasoningShowHeader == false`，默认）：思考进行中不显示标题行；展开且思考结束时，在右下外侧（`left: 100% + 6pt`, `bottom: 4pt`，移动端避免超屏可贴内容右下角）显示 `22×22pt`（触控区扩至 `36×36pt`）`ChevronUp`（`14×14pt`，`tokens.ink3` 70% 不透明）收起钮；收起时标题行按同等 `layoutDuration` 同步长出。
  - 内容区：左侧 `2pt` 竖线（`tokens.lineStrong.opacity(0.6)`，左偏移 `2pt`），内容左内边距 `12pt`，字体降级 Markdown（正文 `12pt / 20pt`，H1–H3 `14pt / 600`，H4–H6 `12pt / 600`，表格不铺斑马底），前景色 `tokens.ink3`，支持选择。
  - 折叠策略：若 `secondaryLongContentAutoCollapse == true` 且读者未在结束前手动操作过，思考打字机落定后等待 `REASONING_FOLD_BEAT_MS = 300ms` 自动沿 `layout` 弹簧收起（被快进跳过的思考直接收起不等待）；读者手动选择永远优先。
- **API / SSE 与显示偏好绑定**：
  - 绑定 `REASONING_MESSAGE_CONTENT`、`CUSTOM reasoning_duration`（历史 `extra._reasoning_ms`）。
  - 绑定偏好 `PreferenceStore.reasoningShowHeader`、`PreferenceStore.secondaryLongContentAutoCollapse`。
- **全量状态矩阵**：
  - `loading` / `empty`：无思考内容时不挂载。
  - `default`：历史消息按 `secondaryLongContentAutoCollapse` 决定默认折叠与否（默认折叠），不播入场。
  - `streaming`：流式自动展开，实时跟打字机与静音光标；结束 300ms 后自动折叠。
  - `error` / `disabled`：流出错/停止时强制收尾，保留已产出思考文本，不再脉冲。
  - `light-clear` / `light-classic` / `dark`：`tokens.ink3` 与 `tokens.lineStrong` 自动适配。
  - `reducedMotion`：关闭灯泡脉冲与高度弹簧，直接展开/收起。
  - `reducedTransparency`：无玻璃层，行为一致。
- **手势、弹簧与触觉**：点击标题行或悬浮收起钮切换展开，触发 `TactileEngine.branchSwitchTick()`；折叠时长按当前高度 `layoutDuration(height)` 走 `MochyMotion.layout`（折叠淡出仅作用于末 `120pt`）。

### `T-10` 零描边 `12pt/4pt` 尾角用户/助手气泡表面与紧邻间距规则

- [x] **`T-10` 零描边 `12pt/4pt` 尾角用户/助手气泡表面与紧邻间距规则** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/MessageBubble.vue`、`web/src/assets/styles/utilities/message-bubble-surface.css`、`web/src/components/chat/messageBubble/styles/animations.css`、`web/src/features/chat/utils/conversationLabels.ts`（`isTightlyFollowedByTool`）、`web/docs/design-system.md` §7、`web/docs/behavior/tools-and-thinking.md` §5。
- **分类**：`WEB-PIXEL-PARITY`（零描边软影气泡、尾角、内部 ink 升档与紧邻工具间距共同决定整页呼吸感）。
- **精确布局与视觉规则**：
  - 气泡几何：
    - 通用基础：水平内边距 `16pt`、垂直内边距 `8pt`（`px-4 py-2`）；当气泡为「单紧凑工具」或「纯文件组工具且无正文」时，垂直内边距切为 `1pt`（`.tool-bubble`），若展开工具详情则详情区补 `paddingBottom: 4pt`，展开 Gate 按钮区补 `paddingBottom: 7pt`。
    - 尾角圆角：用户气泡 `UnevenRoundedRectangle(topLeading: 12, bottomLeading: 12, bottomTrailing: 4, topTrailing: 12, style: .continuous)`；助手气泡 `topLeading: 4, bottomLeading: 12, bottomTrailing: 12, topTrailing: 12`。
    - 宽度上限：用户气泡左侧保留 `>= 44pt` 留白；助手气泡在消息滚动列内（`Regular` 档随滚动列居中钳位在最大宽 `784pt` 内）统一保留 `20pt` 右侧留白（`padding(.trailing, 20)`）。
    - 表面与阴影：**静止态绝对零描边**（`--bubble-*-border: transparent`），底色 `tokens.bubbleUser`（用户：随 9 预设强调色按 `0.22 × √(0.142/C)` 染色，石墨无彩）或 `tokens.bubbleAssistant`（助手：浅色近白玻璃、深色较 plate 亮 `0.042`），阴影 `.mochyElevation(.bubble)`（开启 `noShadow` 偏好时清零）。
    - 气泡内 ink 覆写：在气泡容器内将 `tokens.ink3` 映射为 `tokens.ink2`，确保气泡和内部工具卡元信息在带底色表面上保持 `>= 5.5:1` 对比度。
  - 气泡间距与**分离工具气泡默认投影（`mergeToolCalls == false`）**：
    - 表现层消息投影（不修改存储层 `chat.messages`，对齐 `web/src/features/chat/mappers/sessionMappers.ts` 与 `web/src/features/chat/groupToolCallMessages.ts`）在默认 `mergeToolCalls == false` 时，将含工具调用的混合助手回复拆分为独立的文本气泡（首出，承载思考块与正文）与逐个工具气泡（仅当无前导正文时由首个工具承载思考块；`attachments`、`trouble`、`errorText` 与 `siblings` 分支分页器仅挂在该源消息最后一个投影气泡上），并仅合并连续同类友好文件工具（`read`/`edit`/`write`）为文件组气泡；混合工具各自保持独立紧凑工具气泡（垂直内边距 `1pt`、隐藏重复署名头），长按菜单、编辑、重试与分支切换仍绑定真实 `sourceMessage`。开启 `mergeToolCalls == true` 时，才合并连续工具气泡与紧随助手正文为单个合并容器气泡（首帧即稳定启用合并容器布局，避免中途从单卡跳成大气泡）。
    - 正常行间 `8pt`（`mb-2`）；严格满足 `isTightlyFollowedByTool` 时为 `4pt`（`mb-1`）；合并气泡内工具列表与下方正文之间 `8pt`（无正文为 `0`）；图片条与自身文字气泡之间 `4pt`。
  - Phase A `sending-spinner`：当用户消息 `status == .sending` 且超过防抖阈值（防快连接闪烁）时，在用户气泡左侧外槽（`right: 100% + 8pt`, `bottom: 6pt`，不挤压气泡宽）显示 `13×13pt` 细环（`1.5pt` 描边，`ink3` 20% 轨道 + 55% 亮弧，0.75s 匀速旋转；`reducedMotion` 保持静止亮弧）。
  - 等待首字态（`waiting-state`）：助手气泡以最小药丸尺寸（`padding: 10pt 12pt`）呈现 `StreamWaitingDotsView`（3 枚 `6×6pt` 圆点 `5pt` 间距波浪明灭），收到首字或首个工具卡时由**同一个气泡壳**通过 `stream` 弹簧无缝形变展开，不销毁重建。
- **API / SSE 与显示偏好绑定**：
  - 绑定 `PreferenceStore.mergeToolCalls`（默认 `false` 走表现层分离工具气泡投影，开启 `true` 切入合并容器气泡）、`PreferenceStore.toolCallCompact`、`PreferenceStore.noShadow`。
  - 历史重载后按模块级已展示集合（`shownBodyIds`）避免虚拟化/复用重播入场动画。
- **全量状态矩阵**：
  - `loading`：等待首字时呈现 `waiting-state` 三点小药丸；用户消息发往服务端确认前呈 `sending-spinner`。
  - `empty`：不渲染。
  - `default`：历史气泡静态呈现，不播 pop。
  - `streaming`：新气泡自尾角 `scale(0.4) → 1.0`（`MochyMotion.pop`）+ `opacity 0 → 1`（`MochyMotion.fade`）长出；批量释放行（回放结束）视口内每行错开 `30ms`（上限 `150ms`），视口外直接到位。
  - `error`：已产出文字与工具照常留在气泡内，报错挂下方 `RunTrouble`，不把气泡涂红。
  - `disabled`：分享预览模式隐藏操作并切入导出主题色板。
  - `light-clear` / `light-classic` / `dark`：`bubbleUser` / `bubbleAssistant` / `elevBubble` 按调色板派生。
  - `reducedMotion`：禁用 pop、错开、旋转与壳宽弹簧；`sending-spinner` 静态亮弧。
  - `reducedTransparency`：气泡底色退回不透明等亮色，阴影不变。
- **手势、弹簧与触觉**：长按 400ms 触发 `T-30` 气泡下沉与水平 `MessageMenu`（见 §7）；入场走 `MochyMotion.pop`（300ms / 0.78）与 `MochyMotion.fade`（160ms / 1.0），流式壳宽走 `MochyMotion.stream`（92ms / 1.0）。

### `T-11` Markdown 块级与行内渲染（含代码井、单归属边框表格与图文拆分）

- [x] **`T-11` Markdown 块级与行内渲染（含代码井、单归属边框表格与图文拆分）** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/messageBubble/styles/md-editor.css`、`web/src/components/chat/messageBubble/AssistantMarkdownSegments.vue`、`web/src/components/chat/messageBubble/useMarkdownAttachments.ts`、`web/docs/design-system.md` §1/§2/§7。
- **分类**：`WEB-PIXEL-PARITY`（排版字级、引用 5pt 外置条、表格单归属边框、代码井与图文拆分是阅读体验基石）。
- **精确布局与视觉规则**：
  - 字号与字重阶梯（正文基准 14pt）：
    - `H1`: `24pt / 32pt / 600`（`display2XL`）
    - `H2`: `20pt / 28pt / 600`（`displayXL`）
    - `H3`: `16pt / 24pt / 600`
    - `H4–H6`: `14pt / 22pt / 600`
    - 正文 `p` / `li`: `14pt / 22pt / 400`（`MochyFont.body`，`lineSpacing: 4`）；**行内加粗 `**bold**` 严格取 `600`（`.semibold`）**——`MarkdownTextView.swift` 与 `MarkdownSubcomponents.swift` 表格单元格对 `.stronglyEmphasized`（非代码）run 显式赋 `.semibold` 字体并清除其 `inlinePresentationIntent` 的 `.stronglyEmphasized` 标记，防止 SwiftUI 自动抬升为 `700`（`.bold`）。
    - **文件预览紧凑文档字级（`isDocumentPreviewStyle == true`，用于 `FilePreviewBodyView.swift` 对齐 `FilePreviewBody.vue` `prose-sm`）**：`H1 18pt / H2 16pt / H3 14pt / H4+ 13pt`（均为 `600` `.semibold`），正文 `14pt / 400`，块间距收紧至 `7pt`，标题上留白收紧（`H1/H2 4pt`、`H3+ 2pt`）。
    - 行内代码：光学等大 `13pt / 20pt mono`（`MochyFont.code`），底色 `tokens.fill1`，圆角 `4pt`，水平内边距 `4pt`。
    - 链接：前景色 `tokens.accentInk`（保证 `>= 4.65:1`）。
  - 引用块（Blockquote）：外置左侧 `5pt` 竖线（`tokens.lineStrong`，画在底色之外，避免半透明竖线叠加引用底色在深色下发灰融合），内容底色 `tokens.fill1`，内边距 `12pt × 6pt`，字色 `tokens.ink2`。
  - 分隔线（`<hr>`）：`1pt` 高，`tokens.line`。
  - 表格（Table）：气泡内独立横向滚动，竖向滑动继续滚动外层对话；**每条 0.5pt `tokens.line` 边框只由单一单元格绘制**（竖线归右侧单元格、首列补左边；横线归表头和偶数斑马行、末行补底边），严禁双边叠加导致交叉发深；表头 `tokens.fill1` + `12pt 500`，斑马行 `tokens.fill1.opacity(0.6)`，普通行透明。
  - 代码块（Fenced Code）：沉入 `.tool-code-well`（底色 `tokens.surfaceCode`，两种模式下均比气泡低一档，圆角 `8pt`，**零外描边**）；顶部头栏左显示语言名（`MochyFont.metaMono`, `tokens.ink3`，空则显示 `代码`），右放 `复制` 钮（点击变为 `已复制` + `Check` 图标 `tokens.okInk` 持续 1.5s），下接 `0.5pt tokens.line` 分隔线；正文左侧等宽行号列（`tokens.ink3`，`tabular-nums`，不可随代码复制），代码区可横滑 `12pt / 20pt mono` 语法高亮。
  - 顶层附件图片拆分：当回复 Markdown 包含顶层 `attachment:/` 图片时，以图片为界拆分为交替的文字气泡与裸图片条（`ChatImages`），普通外链图仍留在气泡内按 240pt 框等比缩放不放大且不截取。
- **API / SSE 与显示偏好绑定**：读取消息 `content`、附件 URL 映射；代码块行号默认开启，思考区 Markdown 强制关闭行号与斑马底。
- **全量状态矩阵**：
  - `loading` / `empty`：无内容时不占位（流式空正文仅显光标或等待三点）。
  - `default`：静态完整渲染。
  - `streaming`：配合 `holdTrailingMarker` 增量更新，表格列宽在流式中保持单调不抖动，代码块末尾不强行贴放光标避免错位。
  - `error`：图片加载失败在段尾显示 `图片加载失败，点击重试` 按钮。
  - `disabled`：分享导出态隐藏代码复制钮，展开整表排版。
  - `light-clear` / `light-classic` / `dark`：`surfaceCode` / `line` / `lineStrong` / `accentInk` 随调色板切换。
  - `reducedMotion` / `reducedTransparency`：复制反馈立即切换，无玻璃依赖。
- **手势、弹簧与触觉**：代码复制触发 `TactileEngine.branchSwitchTick()`；表格横滑不阻断外层消息流竖滑；链接轻点用系统浏览打开，长按链接呼出原生链接预览而非消息菜单。

### `T-12` 流式显示排队器 `DisplaySequencer`、临界阻尼打字机与末尾扣字 `holdTrailingMarker`

- [x] **`T-12` 流式显示排队器 `DisplaySequencer`、临界阻尼打字机与末尾扣字 `holdTrailingMarker`** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/messageBubble/displaySequencer.ts`、`web/src/features/chat/utils/displaySteps.ts`、`web/src/components/chat/messageBubble/useStreamingText.ts`、`web/src/components/chat/messageBubble/holdTrailingMarker.ts`、`web/docs/behavior/streaming.md` §1–§2、`web/docs/motion.md` §4。
- **分类**：`WEB-PIXEL-PARITY`（显示排队与末尾扣字是消除流式闪跳与乱序的底层算法契约）。
- **精确算法与行为规则**：
  - **步骤排队器（DisplaySequencer）**：
    - 每轮回复按 `sourceMessageId` 拆分为有序步骤：思考 → 正文 → 一组连续并行工具。步骤身份按 `sourceMessageId`（重复时退回源对象稳定 key）绑定，流内临时 ID 替换成服务端 ID 或 DB 重同步时不重排。
    - 后继步骤仅在前一步完成后才揭晓；若前一步已定稿且后继数据已到，前一步触发 `fastForward`（思考 `300ms` 收起、工具 `260ms` 收起、正文最多再打 `TEXT_DRAIN_MS = 1000ms` 后按行 `180ms` 淡入收尾）。
    - 轮到时「已定稿且已有后继」的步骤直接以完成态瞬间展开，不占入场时间。
    - 并行工具组全部定稿才算该步定稿；定稿后迟到的后台结果或元数据仅原地更新，不回退阶段。
    - 豁免行（用户消息、系统提示、错误行）、历史基线、切换会话立即放行；停止/失败快照（`snap`）使所有队列步骤立刻跳至终态。
    - 续流补发保持（`replayHold`）：从发起续流到收到 `CUSTOM replay_end`（或流结束/出错/断线）期间暂扣积压，撤销时整批以终态错峰入场（`30ms` 间隔，封顶 `150ms`），不慢放打字机。
  - **临界阻尼打字机（StreamingTextPacer）**：
    - 目标滞后 `LAG = 150ms`，速度范围 `0.03 – 1.0 字/ms`，加速度上限 `MAX_ACCEL = 1.0 / 270ms`，倒计时 `MAX_LAG_MS = 800ms` 严格按**真实墙钟时间**计算（帧间隔钳位 `DT_CAP = 48ms` 仅用于速度积分），保证文字到达后约 `0.8s` 内追平显示完。
    - 新放出的未定稿文字走打字机，已定稿（落地或快进）的残余文字走 `180ms` 行内淡入。
  - **末尾变形扣字（`holdTrailingMarker`）**：
    - 仅流式（`contentLive == true`）启用；非首行且整行仅由 `` ` ~ - = `` 构成（允许缩进与 `>` 引用前缀）的末行暂扣不交渲染；未闭合的 Markdown 链接 `[文本](https://...` 仅展示其链接文字、暂扣未打完的 URL 目标。
    - 光标定位、文字淡入与 Markdown 渲染必须共用同一个被扣住的 `displayContent`。
- **API / SSE 与显示偏好绑定**：
  - 绑定 SSE `RUN_STARTED`（`liveOffset` / `resumeOffset` / `roundAfter`）、`TEXT_MESSAGE_CONTENT`/`END`、`REASONING_MESSAGE_CONTENT`/`END`、`TOOL_CALL_START`/`ARGS`/`END`/`RESULT`、`CUSTOM replay_end` / `round_discard`。
  - 绑定 `PreferenceStore.autoExpandStreamingTools`、`PreferenceStore.secondaryLongContentAutoCollapse`。
- **全量状态矩阵**：
  - `loading` / `empty`：队列空闲。
  - `default`（历史/切换会话）：`baseline = true`，直接渲染全部终态不排队。
  - `streaming`：实时排队 + 打字机追随 + 末尾扣字。
  - `error` / 停止：`snap = true`，所有挂起步骤立即快进定稿。
  - `disabled` / 分享态：直接终态。
  - `light-clear` / `light-classic` / `dark`：纯逻辑层，视觉由下游组件承接。
  - `reducedMotion`：跳过 `180ms` 行内渐显，步骤直接步进不播放收尾缩放；仍保留队列顺序与末尾扣字防闪跳。
  - `reducedTransparency`：无影响。
- **手势、弹簧与触觉**：无手势与触觉；新行「读起来已打开」节奏 `ENTER_MS = 220ms`。

### `T-13` 流式光标 `StreamCursor`（4 阶段退出）与 `800ms` 停顿三点 `StallPill`

- [x] **`T-13` 流式光标 `StreamCursor`（4 阶段退出）与 `800ms` 停顿三点 `StallPill`** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/messageBubble/useStreamCursor.ts`、`web/src/components/chat/messageBubble/styles/animations.css`、`web/src/components/chat/messageBubble/StallPill.vue`、`web/src/components/chat/useStallIndicator.ts`、`web/docs/behavior/streaming.md` §2–§3、`web/docs/motion.md` §4。
- **分类**：`WEB-PIXEL-PARITY`（748ms 四段光标收尾与 800ms 停顿三点是已定下的核心动效编排，文档明确禁改为单段压扁）。
- **精确布局与视觉规则**：
  - **`StreamCursor`**：
    - 常规宽 `2pt`、圆角 `1pt`，高与当前行字高匹配（约 `15pt`），颜色正文用 `tokens.ink`、思考区用 `tokens.ink3`。
    - 打字中（`isTyping`）：常亮不闪。
    - 停顿等待（静止）：`1.06s` 柔和明灭（`0–45% opacity 1` → `60–85% opacity 0` → `100% opacity 1`）。
    - 上游停滞（`isStalled`）：加宽至 `3pt`，浅色用 `tokens.accent` + `0 0 6pt` 柔光，深色提亮至 `hsl(245 95% 72%)` 叠 `4pt` 近白内晕 + `9pt` 品牌色外晕，`1.4s` 循环缩放 `scaleY(0.85 ↔ 1.0)` + `opacity(0.35 ↔ 1.0)`。
    - 自然收尾（`isExiting`，总长 `748ms`）：
      1. `0% → 29.41%`（220ms）：底沿锚定，顶沿裁切收成 `2×2pt` 圆点（`scale 1`）；
      2. `29.41% → 55.88%`（198ms）：圆点放大至 `scale 1.35`；
      3. `55.88% → 82.35%`（198ms）：回落至 `scale 1.0`；
      4. `82.35% → 100%`（132ms）：`scale 0`、`opacity 0` 消失。
    - 交接工具（`isHandingOff`，非停止/失败快照）：仅 `opacity 1 → 0`（`MochyMotion.fade` 236ms），之后迟到字符不再重现光标。
    - 位置追踪：用 `90ms` 临界阻尼跟随末字坐标；代码块或表格末尾不显示。
  - **`StallPill`**：
    - 外观：位于末条助手行下方 `marginTop: 8pt`，左上尾角 `4pt`、其余 `12pt` 圆角，零描边，底色 `tokens.bubbleAssistant`，阴影 `.mochyElevation(.bubble)`，内边距 `10pt 12pt`，内置 `StreamWaitingDotsView`。
    - 触发条件（常开无开关）：流已连接、未处于等待提问/重连/渠道重试提示/压缩/补发保持/历史加载/分享预览/纯画图运行，末行为助手且非占位、非正在打字纯正文、非已说完全文无工具的终局回复，且**可见输出静止达 `STREAM_STALL_DELAY = 800ms`**（忽略属性变化、计划计时刷新、虚拟化挂卸与三点自身）。
    - 离场与交接：至少展示 `STALL_MIN_SHOW_MS`（期间冻结新输出更新），随后仅当屏幕出现真正可见输出才离场——若新回复自成一行，该行直接从三点壳原地展开（三点无退场动画，若接替的是工具行，上一行下边距沿 `layout` 弹簧由 `8pt` 收窄到 `4pt`）；否则三点沿 `layout` 弹簧 `height → 0, translateY(-4pt), scale(0.6), opacity 0` 折回上方气泡。
- **API / SSE 与显示偏好绑定**：依赖流连接态 `streamConnected`、`contentStreamEnded`、`isThinking`、可见输出变更计数器；常开无设置开关。
- **全量状态矩阵**：
  - `loading` / `empty` / `default`：均不显示。
  - `streaming`：按上述 5 态光标 + 800ms 停顿三点流转。
  - `error` / 停止：光标按完整 748ms 收尾（非交接），`StallPill` 立即移除。
  - `disabled` / 分享态：强制隐藏。
  - `light-clear` / `light-classic` / `dark`：光标暗色停滞双层辉光，三点气泡随 `bubbleAssistant`。
  - `reducedMotion`：光标常亮不闪不呼吸（停滞仍保留颜色与静态柔光），`StallPill` 直接显隐不做缩放与折回。
  - `reducedTransparency`：`StallPill` 气泡使用不透明等亮底色。
- **手势、弹簧与触觉**：不可交互、无触觉；`StallPill` 入场 `scale(0.85 → 1)`（`pop`）+ `fade`，非交接退场走 `layout`。

### `T-14` 分支切换器 `AssistantBranchPager` 与用户侧分支切换

- [x] **`T-14` 分支切换器 `AssistantBranchPager` 与用户侧分支切换** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/messageBubble/AssistantBranchPager.vue`、`web/src/components/chat/MessageBubble.vue`（用户与助手分支分页器）、`web/src/features/chat/utils/turnBranches.ts`。
- **分类**：`WEB-PIXEL-PARITY`（分支树切换控件在助手与用户气泡下均需轻量透明呈现，不抢正文视觉）。
- **精确布局与视觉规则**：
  - 触发条件：`branchInfo.total > 1` 且非分享模式。
  - 位置：助手气泡位于气泡左下（`ml-1 mt-1` 距左 `4pt`、距上 `4pt`，当轮末出现时按 `flowEnter` 裁剪展开）；用户气泡位于气泡右下（`mr-1 mt-1`）。
  - 结构：`HStack(spacing: 2)`（助手）/ `HStack(spacing: 4)`（用户），无外层填充胶囊：
    - 左右箭头钮：`24×24pt` 圆形（触控区扩展至 `36×36pt`），内嵌 `12×12pt` `ChevronLeft` / `ChevronRight`，前景色 `tokens.ink2`，按压背景 `tokens.fill1`（助手）/ `tokens.accentFill1`（用户）；首项/末项或 `isStreaming` 时禁用且 `opacity: 0.35`。
    - 计数文案：`"\(current)/\(total)"`，`MochyFont.caption`（12pt），`.monospacedDigit()`，颜色 `tokens.ink2`。
- **API / SSE 与显示偏好绑定**：绑定 `ChatMessageItem.siblings`（由 `turnBranches` 计算）；点击调用 `ChatSessionStore.switchBranch(to: targetBranchId)`。
- **全量状态矩阵**：
  - `loading` / `empty`：不渲染。
  - `default`：正常可点；支持在控件上左右滑动切换相邻分支（保留 iOS 便捷手势）。
  - `streaming`：禁用（`opacity: 0.35`），防止生成中断切分支冲突。
  - `error`：允许切换到其他兄弟分支。
  - `disabled` / 分享态：隐藏（`data-share-ui="true"`）。
  - `light-clear` / `light-classic` / `dark`：`ink2`、`fill1`/`accentFill1` 随主题切换。
  - `reducedMotion` / `reducedTransparency`：无动效与玻璃依赖。
- **手势、弹簧与触觉**：轻点或左右滑动切换分支，触发 `TactileEngine.branchSwitchTick()`。

---

## §4 全量 20+ 友好工具卡、文件组与审批/提问（All 20+ Friendly Tool Cards & Approval/Q&A）

### `T-15` 前台工具状态刻度 `ToolStatusTick`（`2×8pt` 发光刻度原语）

- [x] **`T-15` 前台工具状态刻度 `ToolStatusTick`（`2×8pt` 发光刻度原语）** — 已 100% 像素级实现

- **现状审计**：`ios/App/DesignSystem/Components/StatusLampView.swift` 中的 `ToolStatusTickView` 已 100% 像素级实现：`2×8pt`、`cornerRadius: 2` 竖条，5 态色值完全对齐（`running: tokens.lampRun` Display-P3 蓝 + `lampRunGlow` `1.8s` 呼吸 `0.25 ↔ 1.0`、`done: tokens.ok`、`error: tokens.lampErr`、`aborted: tokens.ink3` `opacity 0.6`、`waiting: tokens.accent` 静止），支持 `MochyMotion.fade` 切换过渡与 `reduceMotion` 下呼吸光固定 `0.6`。
- **Web 参考**：`web/src/assets/styles/utilities/tool-call.css`（`.tool-status-tick`、`tool-tick-glow`）、`web/src/components/chat/toolCall/ToolCallHeader.vue`、`web/docs/design-system.md` §1。
- **分类**：`WEB-PIXEL-PARITY`（全站唯一发光状态指示体系）。
- **精确布局与视觉规则**：宽 `2pt`、高 `8pt`、圆角 `2pt`；位于工具头左侧槽位（对应 Web `left: -10px, top: 8px`）；静止态无光晕；仅 `running` 在独立光晕层绘制 `0 0 6pt tokens.lampRunGlow` 呼吸光，刻度本体不动。
- **API / SSE 与显示偏好绑定**：由 `toolCallIndicatorStatus` 驱动（`waiting > error(含 getToolCallFailure) > running(含 awaitingResult) > done`，无结果且整树无活跃运行显示 `aborted`）。
- **全量状态矩阵**：覆盖 `loading/running`（蓝核+1.8s 呼吸光）、`default/done`（绿核无光）、`error`（红核无光）、`aborted/disabled`（`ink3` 60%）、`waiting`（主题色静止）、`light-clear`/`light-classic`/`dark`（Display-P3 满饱和，深色光晕 0.60 / 浅色 0.35）、`reducedMotion`（光晕固定 `0.6`）、`reducedTransparency`（不受影响）。
- **手势、弹簧与触觉**：纯视觉指示，无手势与触觉；状态切换颜色过渡走 `MochyMotion.fade`。

### `T-16` 后台任务三层循环图标 `BackgroundLayersIcon` 与后台任务状态追踪

- [x] **`T-16` 后台任务三层循环图标 `BackgroundLayersIcon` 与后台任务状态追踪** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/toolCall/BackgroundLayersIcon.vue`、`web/src/shared/icons/backgroundLayersArtwork.ts`、`web/src/components/chat/toolCall/BackgroundToolStatus.vue`、`web/src/features/chat/composables/backgroundTasks.ts`、`web/docs/behavior/tools-and-thinking.md` §4。
- **分类**：`WEB-PIXEL-PARITY`（后台任务必须读取任务真实状态并在表头给出独立停止控制，不能误读受理回执）。
- **精确布局与视觉规则**：
  - 图标：`14×14pt`、`24×24` 坐标系、`strokeWidth: 1.5` 圆头圆角描边，绘制三层堆叠菱形；运行中按 `1800ms` 周期做底层滑出、中层下沉、顶层降入的循环动画，附 `drop-shadow(0 0 1.5pt tokens.lampRunGlow)`；颜色映射：`running` `tokens.lampRun`、`done` `tokens.ok`、`error` `tokens.dangerInk`、`aborted` `tokens.ink3` 60%（无光）、`waiting` `tokens.accent`（无光）。
  - 切换动效：前台 `ToolStatusTick` 与后台 `BackgroundLayersIcon` 切换时，旧者 `translateY(3pt) scale(0.8) opacity 0`，新者 `translateY(-3pt) scale(0.8) → 0, 1`（`pop` + `fade`）。
  - 后台状态与停止操作（`BackgroundToolStatus`）：挂在工具表头右侧；任务运行中提供「停止」按钮，点后立即显示 `停止中` 并禁用二次点击；卡片仍保留原工具视图与输入，不展示原始任务 ID 或受理回执 JSON；若任务失败，直接在工具卡 `ToolCallFailureBar` 显示 `task.failure_reason`。
- **API / SSE 与显示偏好绑定**：
  - 任务 ID 优先取 `meta.background_task.id`（旧数据兼容解析回执 JSON）。
  - 仅在会话树 activity `version` 变化等事件后调用 `GET /api/sessions/{id}/tasks`（失败 3s 重试）；任务未入列表前按 `running` 处理；停止调 `POST /api/sessions/{id}/tasks/{taskId}/cancel`。
- **全量状态矩阵**：
  - `loading`（任务刚转后台未入列表）：显示蓝色动画三层图标。
  - `empty`：非后台工具不渲染。
  - `default`（任务完成）：静止绿色三层图标。
  - `streaming`（任务运行中）：1.8s 循环动画 + 停止按钮。
  - `error`：红色静止三层图标 + `ToolCallFailureBar` 展示 `failure_reason`。
  - `disabled`（已请求停止）：按钮置灰显示 `停止中`。
  - `light-clear` / `light-classic` / `dark`：`lampRun` / `ok` / `dangerInk` / `ink3` 随模式派生。
  - `reducedMotion`：停止 1.8s 几何循环，保持静态三层图标与静默过渡。
  - `reducedTransparency`：无玻璃层，行为一致。
- **手势、弹簧与触觉**：点击表头停止按钮触发 `TactileEngine.modeToggle()`。

### `T-17` 文件组工具卡 `ToolCallFileGroupBubble`、翻牌计数与可展开 `ToolCallFileDetails`

- [x] **`T-17` 文件组工具卡 `ToolCallFileGroupBubble`、翻牌计数与可展开 `ToolCallFileDetails`** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/toolCall/ToolCallFileGroupBubble.vue`、`ToolCallFileDetails.vue`、`ToolCallEditView.vue`、`ToolCallReadFileView.vue`、`ToolCallWriteFileView.vue`、`ToolCallEditDiff.vue`、`ToolCallFileLines.vue`、`ToolCallFlipCount.vue`、`ToolOutputNotice.vue`、`toolFold/ToolInnerFold.vue`、`web/docs/behavior/tools-and-thinking.md` §1–§2、`web/docs/motion.md` §4。
- **分类**：`WEB-PIXEL-PARITY`（连续文件操作分组、行内 `+N/-N` 翻牌与原位内层折叠是代码 Agent 场景核心阅读体验）。
- **精确布局与视觉规则**：
  - **分组规则**（`groupToolCalls`）：同一助手气泡内连续 `>=2` 个同类 `read` / `write` / `edit` 工具自动合并为一个 `ToolCallFileGroupBubble`（表头：`读取文件` / `写入文件` / `编辑文件` + 对应 12pt 图标 `FileText` / `FilePlus2` / `PencilLine`）；组状态红灯优先（任一成员失败则组亮红灯），其次运行中蓝灯，全成绿灯。
  - **组内单文件行**（`variant="row"`，行间 `mt-1` `4pt`）：
    - 左：`FileText`（`12×12pt`, `tokens.ink3`）+ `6pt` + 等宽路径 `displayFilePath`（`12pt / 16pt mono`, `tokens.inkSoft`，单行截断，流式参数走 `ToolStreamText` 180ms 渐显）。
    - 右：Read 显示胶囊过滤标（`offset:N` / `limit:N`，`11pt mono tokens.ink3`, `tokens.fill1`）；Write 显示 `+N`（`okInk`）；Edit 显示 `+N`（`okInk`）与 `-N`（`dangerInk`）并排 `4pt` 间距，均用 **`ToolCallFlipCount`** 机械翻牌（每段 `FLIP_DURATION_MS = 300ms`，翻完停顿一拍再翻下一段）。
    - Read 图片结果：在文件行下直接渲染 `ToolCallImages` 缩略图（即使收起也展示；同轮前面工具已展示的重复图收起态跳过并以单行注明，展开后全量显示）。
  - **原位展开文件详情 `ToolCallFileDetails`**（躺在透明 `--surface-tool` 回复表面上，内部代码沉入 `.tool-code-well` `tokens.surfaceCode` 圆角 `8pt`）：
    - **Edit Diff**（`ToolCallEditDiff`）：按行裁剪首尾相同上下文、各保留 1 行中性上下文；新增行底 `tokens.okSoft` / `+` 号 `tokens.okInk`，删除行底 `tokens.dangerSoft` / `−` 号 `tokens.dangerInk`；1–4 行成对改动叠加行内字符级高亮；超过 4 行默认经 `ToolInnerFold` 单按钮折叠，支持多 hunk 同步弹簧展开。
    - **Read / Write 行视图**（`ToolCallFileLines`）：左侧等宽行号 + 代码文本；超过 3 行或 300 字符经 `ToolInnerFold` 折至 `2.75` 行光学高度（切穿第 3 行暗示下方有内容），被裁切边缘渐隐。
    - **Write 专属贴底折叠**（`pin="bottom"`）：顶部渐隐遮罩，展开按钮置于右上角，流式写入时始终露出正在生长的文件末尾。
  - **内层折叠重置规则**：外层随流自动展开或读者重开外层时，**绝不展开内层**；外层下一次重新打开前，内层自动复位为折叠（除非偏好为始终展开且未被手动折上）；行在滚动回收重挂时保留每个文件的独立展开态。
  - **超长输出转存徽章与提示**：
    - 收起态表头末尾显示轻量圆角 `4pt` 徽章（`11pt medium`, `padding: 2pt 6pt`）：成功转存写 `已转存`（`tokens.fill1` + `tokens.ink3`），失败写 `转存失败`（`tokens.warnSoft` + `tokens.warnInk`）；展开后表头徽章隐藏以避免重复。
    - 展开态 `.tool-details` 内部末尾显示 `ToolOutputNotice`（转存文件路径、环境信息或失败说明）。
- **API / SSE 与显示偏好绑定**：
  - 绑定 `PreferenceStore.autoExpandStreamingTools`（仅控制正在流式末尾卡的自动展开；卡片入场 `220ms` 落定前不自动展开；读者手动重开后自动逻辑不再覆写）、`PreferenceStore.secondaryLongContentAutoCollapse`（控制内层长内容默认折起）。
  - 绑定 `meta.toolOutput`（`path` / `environment_id` / `preview` / `error`）。
- **全量状态矩阵**：
  - `loading` / `empty`：无路径参数时显示占位 `正在读取文件路径...` / `正在写入文件路径...` / `正在编辑文件...` / `正在解析编辑内容...`。
  - `default`（历史打开）：所有工具卡全部收起，直接呈现终态，支持点表头在原位展开查看详情。
  - `streaming`：若开启自动展开，末尾工具自动打开详情、Write 贴底露出新行、翻牌计数跳动；后继到达时 `260ms` 沿 `layout` 弹簧收起。
  - `error`：保留文件头与路径，红灯 + 唯一 `ToolCallFailureBar`，不渲染空 `.tool-details`。
  - `disabled`：自动展开进行中屏蔽表头手动折叠点击；分享导出态自动展开内层文件/搜索折叠并隐藏开关。
  - `light-clear` / `light-classic` / `dark`：`surfaceCode`、`okSoft`/`okInk`、`dangerSoft`/`dangerInk`、`warnSoft`/`warnInk` 随主题派生。
  - `reducedMotion`：翻牌计数直接切数字，内层/外层折叠无弹簧过渡，无 180ms 行内渐显。
  - `reducedTransparency`：无玻璃层，行为一致。
- **手势、弹簧与触觉**：点击表头原位展开/收起触发 `TactileEngine.branchSwitchTick()`；点击内层「展开/收起」按钮同上；展开动画走 `MochyMotion.layout`（收尾 `TOOL_DETAILS_DURATION = 260ms`）；不触发 hover 悬停浮框（iOS 触屏直接原位展开即预览）。

### `T-18` 全量 26+ 友好工具卡渲染体系（含 `Agent` 子会话与未识别原始卡）

- [x] **`T-18` 全量 26+ 友好工具卡渲染体系（含 `Agent` 子会话与未识别原始卡）** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/toolCall/ToolCallBubble.vue`、`toolCallFriendly.ts`、`environmentTools/environmentToolView.ts`、`environmentTools/previewToolView.ts`、`sessionTools/sessionToolView.ts`、`sessionTools/ToolCallSessionDetails.vue`、`monitorTools/monitorToolView.ts`、`monitorTools/ToolCallMonitorDetails.vue`、`fileTransfer/fileTransferToolView.ts`、`grepTool/grepToolView.ts`、`image/imageToolView.ts`、`ToolCallRawView.vue`、`web/docs/behavior/tools-and-thinking.md` §3–§4。
- **分类**：`WEB-PIXEL-PARITY`（所有工具卡片的中文命名、图标、表头信息密度与详情结构必须与 Web 逐一对应）。
- **通用表头几何与规范（所有工具卡共用）**：
  - 行高 `minHeight: 24pt`，左右两栏 `grid-template-columns: minmax(0, 1fr) auto`，间距 `10pt`；底色透明（`--surface-tool`），绝不另画嵌套卡片框。
  - 左区：`ToolStatusTick`（或 `BackgroundLayersIcon`）+ `12×12pt` 语义图标（`tokens.accent`）+ 友好显示名（`12pt medium tokens.ink`，不截断）+ 联排查询/路径/说明（`12pt regular tokens.ink2`，单行截断，流式走 `ToolStreamText`）+ 可选范围徽章（`文件空间` / `会话附件`）或进度/步数/数量标签（`11pt tabular-nums`）。
  - 右区：中止/未执行文字（`已中止` / `未执行` / `未执行 · 参数未完成`，`11pt mono tokens.ink3`）+ 可选头部操作钮（如 `打开子会话` `ArrowUpRight`，`24×24pt` 圆角 `8pt`）+ 折叠箭头钮（`24×24pt` `ChevronRight 12pt`，展开旋转 `90°`；历史态头部按钮始终可见不藏进详情）。
  - 工具名匹配规则：`name.trim().replace(/\s+/g, '').toLowerCase()` 后查表；结果整体先尝试完整 `JSON.parse`，非完整 JSON 原样作为文本（禁止用 partial-json 解析结果，参数流才允许 partial-json 补全）；`settled` 类工具遇到 `{error}` 时仍保留自身友好卡头与输入，错误由下方 `ToolCallFailureBar` 展示一次。
- **全量 26+ 友好工具卡规格矩阵**：

| # | 规范工具名（含别名） | 中文显示名 | 12pt 图标 | 表头内联摘要 / 徽章 | 展开态 `.tool-details` 核心规格 |
| --- | --- | --- | --- | --- | --- |
| 1 | `TodoWrite` / `update_plan` | `更新计划` | `ListChecks` | — | 任务列表（`completed` 绿勾 / `in_progress` 蓝圈 / `pending` 空圈）+ 文字；同时驱动 `T-05` `TodoChapterRow` |
| 2 | `exec_command` / `bash` | `运行命令` | `Terminal` | `description` 优先，否则 `command` | `.tool-code-well` 命令区 + 退出码/耗时/自动建环境说明 + 精确解析固定英文头（`Wall time` / 退出码 / `Original token count` / 保存路径 / `Output:`）的输出区（超长走 `ToolInnerFold`；非零退出码表头仍亮绿灯） |
| 3 | `write_stdin` | `向后台命令输入` / `查看后台命令输出` / `停止后台命令` | `Keyboard`（停止用 `Square`） | `shortId`（会话前 8 位） | 可视化输入（换行标 `⏎`、控制符 caret 记法，超长走 `ToolInnerFold`）+ 同命令结果头解析输出 |
| 4 | `Read` / `read_file` | `读取文件` | `FileText` | 文件名 + `offset:N`/`limit:N` 胶囊 | 见 `T-17` `ToolCallFileDetails`；读图片直接展示 `ToolCallImages` |
| 5 | `Write` / `write_file` | `写入文件` | `FilePlus2` | 文件名 + `+N` 翻牌 | 见 `T-17` `ToolCallFileDetails`（`ToolInnerFold` `pin="bottom"` 贴底） |
| 6 | `Edit` / `MultiEdit` | `编辑文件` | `PencilLine` | 路径 + `+N` / `-N` 翻牌 | 见 `T-17` `ToolCallEditDiff`（裁剪 diff + 行内高亮 + 多块同步折叠） |
| 7 | `Grep` | `搜索内容` | `Search` | `pattern` | 逐模式解析 `files` / `content`（`文件:行号:文` 匹配、`文件-行号-文` 上下文、`--` 分组）/ `count`；过滤分页/截断/自动建沙箱/省略行；超长走 `ToolInnerFold`；失败不写「0 个文件」 |
| 8 | `Glob` | `查找文件` | `FolderSearch` | `pattern` | 匹配路径列表 + 文件计数 / 空态提示 |
| 9 | `LS` / `list_dir` / `list_files` | `列出目录` | `FolderTree` | `path` | 缩进目录树（目录/文件区分）+ 汇总计数 |
| 10 | `cloud_tree` | `查看云端文件` | `FolderTree` | `path` | 解析 `space:/`（兼容 `cloud:/`）树形行与 `N files, X total` 汇总 |
| 11 | `WebFetch` / `fetch_url` | `访问网页` | `Globe` | `url` | 站点 favicon（`webFetchMeta` 优先）+ 网页标题 + 主机名 + 正文摘录（失败保留 URL 与卡） |
| 12 | `WebSearch` / `search_web` | `搜索网页` | `Search` | `query` | 允许/屏蔽域名提示 + 结果列表（默认折至 **4 条 + 第 5 条上半截**，摘要标 `· +M`，点「展开/收起」看全部；无 `Links:` 或 `No links found.` 显示 `没有找到结果`） |
| 13 | `cloud_pull` / `cloud_push` / `copy` | `拉取云端文件` / `推送到云端` / `复制文件` | `CloudDownload` / `CloudUpload` / `Copy` | `source`（copy 写 `source → target`）+ 范围徽章 + 运行中 `N%` 进度 | 新增/更新/未变/失败计数 + 文件清单 + 自动创建环境提示 |
| 14 | `move` | `移动文件` / `移动目录` | `ArrowRight` | `source → target` + 范围徽章 | 覆盖标记、移动文件数详情 |
| 15 | `delete` / `delete_file` | `删除文件` / `删除目录` | `Trash2` | `displayPath` + 范围徽章 + `N 个文件`（目录或多项） | 无正文详情（纯单行表头） |
| 16 | `get_download_url` / `file_download_link` | `生成下载链接` | `Link` | `path` + 范围徽章 | 仅渲染安全 `http(s)` 或 `/api` 链接、主机名与过期倒计时（或永久标记） |
| 17 | `get_object_info` / `file_info` | `查看云端文件信息` / `查看文件信息` | `Cloud` | `path` + 范围徽章 | 文件大小、MIME、`mod_time`、`file_id` |
| 18 | `delete_object` | `删除云端文件` | `Trash2` | `path` + 范围徽章 | 纯单行表头（无正文详情） |
| 19 | `use_environment` / `environment(switch\|create)` | `切换环境` / `新建临时环境` | `Laptop`（`m-` 开头或用户电脑）/ `Server`（容器） | 电脑名（未回包前按 `m-` 查已配对电脑名）或环境 ID | 环境名称、平台（`os/arch` 或镜像名）、工作目录、在线/挂载状态；支持下方挂载审批 `ToolCallGateView` |
| 20 | `query_environments` / `environment(list)` | `查看环境` | `Layers` | `environmentId` 或 `全部会话` | 环境列表，高亮当前活跃环境 `currentId`，显示各环境状态 |
| 21 | `preview` | `预览`（按 `previewToolView` 规则） | `Globe` | `title` 或 `:port` | 内联预览卡片链接 `ToolCallPreviewView`（即使收起也在表头下展示） |
| 22 | `activate_skill` | `启用技能` | `Zap` | `name` | 若为带资源包的技能展示目录与资源文件列表；纯指令技能无展开体 |
| 23 | `TaskStop` | `停止后台任务` | `Square` | 停 Monitor 写 `Monitor · 已取消` / `Monitor · 已结束（<原因>）`；停任务写 `<tool> · <状态>`；未回包写 `shortId` | 停止会话命令时退化为会话停卡；其余纯单行 |
| 24 | `AskUserQuestion` | `向你提问` | `MessageQuestion` | 单题时显示题目文字 | 见 `T-20` `ToolCallAskUserView`（待答强制展开） |
| 25 | `Agent` | 非空 `session_id` 写 `发消息`，否则 `子 Agent` | `AgentSymbol(12)` | `description` + 步数徽章 `第 N+1 步`（非正常结束写 `达到步数上限`/`已取消` 暖底或 `出错` 红底）+ 后续运行文 `子代理继续运行中` / `本轮结束时仍有后台工作` + 表头右侧 `打开子会话`（`ArrowUpRight`） | 内层默认折叠两项：`任务说明`（发消息时为 `消息内容`）与 `<result>` 最终结果；点 `打开子会话` 仅在同树匹配 `origin.spawned_by_tool_call_id` 或续接 `session_id` 后出现并跳至子分支 |
| 26 | `ListSessions` / `ReadSession` / `SendMessage` | `列出会话` / `读取会话` / `发送消息` | `LayoutList` / `BookOpenText` / `MessageSquare` | `ListSessions`: `N 个会话`；`ReadSession`: 会话名 + `N 轮`；`SendMessage`: `@目标` + `已排队` | `ListSessions` 左对齐会话名+右侧静态图钉；`ReadSession` Agent/用户图标+冒号摘录；`SendMessage` 无摘要隐藏摘要行直接显正文（超 3 行/300 字走内层折叠），有摘要正文默认折叠 |
| 27 | `Monitor` / `MonitorList` / `MonitorOutput` | `创建 Monitor` / `查看 Monitor` / `查看 Monitor 输出` | `Eye` | `Monitor`: 说明 + 节拍（`每 10 分钟` / `· 一次` / `定时 12月5日 09:00` 汉字日期防粘连）；`MonitorList`: `N 个`；`MonitorOutput`: `字节 from–to` | `Monitor`: 任务、检查命令（长走内层折叠）、首次/定时、到期；`MonitorList`: 逐行说明+状态+已触发次数+末错；`MonitorOutput`: 轮转提示+输出 |
| 28 | `generate_image` | `生成图片` | `Image` | `modelName` 或 `prompt` | 表头下直接展示 `ChatImages`（含生成骨架与落图）；展开 `.tool-details` 显示提示词、改写提示词、参数与参考图 |
| — | **未识别 / 格式降级工具** | 原始工具名 | 默认工具图标 | 内联简短参数 | `ToolCallRawView`：沉入 `.tool-code-well` 的原始输入/输出（超长走内层折叠）；不再在卡片表头提供 `</>` 切换钮，忠实原文由消息菜单「工具原文」打开 `ToolSourcePane` |

- **API / SSE 与显示偏好绑定**：
  - 绑定 `TOOL_CALL_START` / `ARGS` / `END` / `RESULT`、`CUSTOM tool_progress`（仅更新未出结果的调用，转后台后停用）、`CUSTOM tool_result_metadata` / `TOOL_CALL_RESULT.metadata["mochy.display"]` / 历史 `extra._display`（三端共用 `displayMeta` 统一解析）。
  - 绑定 `PreferenceStore.autoExpandStreamingTools`、`PreferenceStore.secondaryLongContentAutoCollapse`、`PreferenceStore.toolCallCompact`。
- **全量状态矩阵**：
  - `loading`（参数流式中）：`argsStreaming == true`，表头查询词与详情区走 `ToolStreamText` 180ms 渐显，不闪原始 JSON。
  - `empty`：未识别或无正文详情时不渲染空 `.tool-details`。
  - `default`（历史）：全收起，点击表头原位展开；`打开子会话` 与 `preview` 链接在收起态仍可直接点击。
  - `streaming`：自动展开末尾工具；后继到达时收起。
  - `error`：`settled` 工具保留友好卡 + 下方 `ToolCallFailureBar`；红灯覆盖绿灯。
  - `disabled`：自动展开中禁用手动折叠；分享导出态自动展开新增内层折叠。
  - `light-clear` / `light-classic` / `dark`：所有徽章与代码井按调色板自适应。
  - `reducedMotion` / `reducedTransparency`：关闭展开弹簧与 180ms 文字渐显，无玻璃材质依赖。
- **手势、弹簧与触觉**：点击表头原位切换详情并触发 `TactileEngine.branchSwitchTick()`；点击 `打开子会话` 触发 `TactileEngine.modeToggle()` 并压入子会话路由；展开/收起走 `MochyMotion.layout`。

### `T-19` 统一工具失败条 `ToolCallFailureBar`

- [x] **`T-19` 统一工具失败条 `ToolCallFailureBar`** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/toolCall/toolFailure/ToolCallFailureBar.vue`、`web/src/components/chat/toolCall/ToolCallBubble.vue`、`web/src/components/chat/toolCall/ToolCallFileGroupBubble.vue`、`web/docs/behavior/tools-and-thinking.md` §1。
- **分类**：`WEB-PIXEL-PARITY`（收起一眼读到错误摘要、点开原位看全且无重影，命令卡同样不豁免）。
- **精确布局与视觉规则**：
  - 位置：挂在表头之下、`.tool-details` 之外（收起态 `mt-1.5` `6pt`，展开态 `mt-2` `8pt`）。
  - 颜色：底色 `tokens.dangerSoft`，文字与图标 `tokens.dangerInk`，无外边框。
  - 两种原位形态（同一视图实例切换，禁双实例重叠）：
    - 收起态：`HStack(alignment: .center, spacing: 6)`，`padding: 4pt 10pt`，圆角 `8pt`，`AlertCircle` `12×12pt`，文字 `11pt / 16pt mono`，`lineLimit(1)` 尾部截断。
    - 展开态（或 `framed` 在 `ToolSourcePane`）：`HStack(alignment: .top, spacing: 8)`，`padding: 6pt 10pt`（`framed`: `8pt 12pt` 圆角 `12pt`），`AlertCircle` `14×14pt`（`mt-0.5`），文字 `12pt mono` 完整多行换行（`whitespace-pre-wrap`），可选择。
  - 纯错误且无正文详情的卡片不挂载空 `.tool-details`，点击表头直接切换此错误条的收起/展开态。
- **API / SSE 与显示偏好绑定**：错误源优先级 `backgroundTask.failure_reason` → `toolCall.status == .error ? toolCall.error` → `JSON.parse(toolCall.result).error`（`getToolCallFailure`）。
- **全量状态矩阵**：覆盖 `default`（收起单行）/ 展开（完整多行）/ `streaming`（运行中不亮红灯不显失败条）/ `error`（红灯+失败条）/ 全部明暗主题 / `reducedMotion`（切换无动画）/ `reducedTransparency`（纯色底无影响）。
- **手势、弹簧与触觉**：点击所在工具卡表头展开/收起，触发 `TactileEngine.branchSwitchTick()`。

### `T-20` 模型提问卡 `ToolCallAskUserView`（多题、其他输入、在场心跳与倒计时）

- [x] **`T-20` 模型提问卡 `ToolCallAskUserView`（多题、其他输入、在场心跳与倒计时）** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/toolCall/ToolCallAskUserView.vue`、`web/src/components/chat/toolCall/AskUserCountdown.vue`、`web/src/features/chat/composables/useAskUserCard.ts`、`useAskUserPresence.ts`、`useAskUserCountdown.ts`、`web/docs/behavior/runs.md` §6。
- **分类**：`WEB-PIXEL-PARITY`（服务端截止仲裁、在场租约与离线恢复属于跨端运行协议）。
- **精确布局与视觉规则**：
  - 容器：强制展开且隐藏外层工具卡折叠按钮（直到问题结算后仍保持展开让结论可见），顶部内边距 `8pt`，题间 `12pt`；`cancelled` / `superseded` 终态整体 `opacity: 0.7`。
  - 倒计时条（仅 `pending && !engaged` 即无人看且未开始作答时显示；到 0 **绝不自动提交**，切为 `无人作答，正在跳过…` 等服务端 `TOOL_CALL_RESULT`）：文案 `无人查看，到时将不作答继续` + 剩余秒数 `Ns`（`11pt mono tabular-nums`）+ `3pt` 进度条；`<=15s` 进入 `warn` 警示态（`tokens.warn` / `tokens.warnInk`）。
  - 题头：`HStack(spacing: 8)`：可选 `header` 徽章（`11pt tokens.accent`, `tokens.accentFill1`, 圆角 `4pt`, `padding: 2pt 6pt`）+ 题干（`14pt medium tokens.ink`）+ 多选题尾部 `可多选`（`11pt tokens.ink3`）。
  - 选项列表（`gap: 4pt`）：
    - 选项行：圆角 `8pt`、`padding: 8pt`，底色 `tokens.fill1`；选中态 `tokens.accentFill1` + `1pt` 内环 `tokens.accent.opacity(0.45)`；只读态未选中项 `opacity: 0.6`。
    - 标记：`12×12pt`，单选圆形 / 多选圆角 `3pt` 方框，未选 `1.5pt tokens.ink3.opacity(0.5)` 描边，选中实心 `tokens.accent` + `2pt` 内环。
    - 文案：选项名 `12pt medium tokens.ink`，可选说明 `11pt / 20pt tokens.ink3`。
  - 「其他」选项行：`padding: 4pt 8pt`；交互态内嵌圆角 `8pt` 输入框（`placeholder: "其他，输入你的回答"`，`maxlength: 2000`，`12pt tokens.ink`，底色 `tokens.field`），输入自动勾选「其他」（单选下自动清除其他勾选）；结算只读态仅当填了其他时显示 `其他` + 已填文案。
  - 选项 `preview`（仅单选选中项带 `preview` 时）：`mt-2` `8pt`，`maxHeight: 240pt` 可滚，`padding: 8pt`，圆角 `8pt`，底色 `tokens.fill1`，`12pt / 20pt mono`。
  - 底部提交行：右对齐按钮 `提交`（圆角 `8pt`、`padding: 4pt 12pt`、`12pt medium`、`tokens.accent` + `tokens.onAccent`，未全部作答时禁用 `opacity: 0.45`）；提交失败下方显示 `提交失败，请重试`（`12pt tokens.dangerInk`）。
  - 结算状态文案：`answered` `已回答`、`timed_out` `无人作答，模型已自行判断继续`（且**不选中任何选项**、不标默认）、`cancelled` `已取消`、`superseded` `你发送了新消息，此问题已关闭`、`awaiting` `正在提交…`。
- **API / SSE 与显示偏好绑定**：
  - 打开会话拉取待答列表 `GET /api/branches/{id}/questions`；在场心跳每 `10s` 上报 `POST /api/questions/{id}/presence`（应用切后台或 60s 无触控交互切换 away，卸载/结算报离场）；提交 `POST /api/questions/{id}/answer`；接收 SSE `TOOL_CALL_RESULT` 与 `tool_result_metadata` 收敛并清理本地未确认恢复草稿。
- **全量状态矩阵**：覆盖 `loading/awaiting`、`empty`（无题目不渲染）、`default/answered`（高亮服务端答案只读）、`streaming/pending`（强制展开+倒计时/交互）、`error`（提交失败保留草稿可重试）、`disabled/timed_out/cancelled/superseded`、全部明暗主题、`reducedMotion`（选项选中切换无过渡）、`reducedTransparency`（纯色底无影响）。
- **手势、弹簧与触觉**：点选项触发 `TactileEngine.branchSwitchTick()`；点提交触发 `TactileEngine.sendLanding()`；新提问到达触发 `TactileEngine.questionNudge()`；状态行与倒计时切换走 `MochyMotion.layout`。

### `T-21` 服务端授权/挂载审批门 `ToolCallGateView`

- [x] **`T-21` 服务端授权/挂载审批门 `ToolCallGateView`** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/toolCall/ToolCallGateView.vue`、`web/src/components/chat/toolCall/useToolGateReveal.ts`、`web/docs/behavior/tools-and-thinking.md` §1–§2、`web/docs/behavior/runs.md` §6。
- **分类**：`WEB-PIXEL-PARITY`（服务端写死文案、默认保守选项位置与动态选项排序涉及安全防误触设计）。
- **精确布局与视觉规则**：
  - 位置：紧跟所在工具卡自身视图（如 `切换环境`）之下，共享同一个气泡/工具壳表面，不另起卡片。
  - 待定展开态：
    - 顶部 `1pt` 分隔线（`tokens.line`，`margin: 8pt 0 12pt`）。
    - 头部行（`HStack(spacing: 8)`）：`ShieldQuestion`（`14×14pt`, `tokens.accent`）+ `prompt.header || "需要你的确认"`（`12pt medium tokens.ink2`）+ `系统确认` 徽章（`11pt`, `tokens.accentFill1` + `tokens.accent`, 圆角 `4pt`, `padding: 2pt 6pt`）。
    - 问题主文：`mt-3` `12pt`，`14pt / 22pt / 500` `tokens.ink`（**完全来自服务端 `prompt.question`，绝不读模型参数**）。
    - 细节说明（可选 `prompt.detail`）：`pt-1` `4pt`，`12pt / 20pt` `tokens.ink3`。
    - 底部操作行（`pt-4` `16pt`）：左侧放置离场倒计时（`无人查看，到时将默认「X」`）或状态文案；右侧按钮组（`gap: 8pt`），每钮 `minWidth: 72pt`, `height: 32pt`, 圆角 `8pt`, `padding: 0 16pt`, `12pt medium`——默认项在最左（底色 `tokens.surface`, `1pt tokens.line` 描边, 字色 `tokens.ink`）；唯一替代项在右（底色 `tokens.accent`, 字色 `tokens.onAccent`）；多个替代项时全用次要样式不偏袒。
  - 结算折叠态：隐藏分隔线与正文按钮区，**原地折成单行**：`ShieldCheck`（允许）/ `ShieldX`（默认/驳回/超时/取消）+ `已<选择>` / `超时驳回` / `已取消` / `你发送了新消息，此问题已关闭`（`12pt tokens.ink2`）。
- **API / SSE 与显示偏好绑定**：共用 `useAskUserCard` 协议（在场心跳 + 答案提交）；审批通过或驳回后 `use_environment` 纯文本结果仍保留环境切换卡，由本组件承载结论。
- **全量状态矩阵**：覆盖 `pending`（展开决策）、`awaiting`（禁用未选钮 `0.45`，已点钮保持 `1.0` + `正在提交…`）、`expiring`（`无人作答，正在默认「X」…`）、`answered`（折成单行绿/红盾）、`timed_out`（红盾 `超时驳回`）、`error`（`提交失败，请重试`）、`light-clear`/`light-classic`/`dark`、`reducedMotion`（折起无弹簧）、`reducedTransparency`（纯色无影响）。
- **手势、弹簧与触觉**：点击决策按钮触发 `TactileEngine.sendLanding()`；展开/折起走 `MochyMotion.layout`。

---

## §5 对话图片与全屏灯箱（Chat Images & Lightbox）

### `T-22` 对话图片容器 `ChatImages`（240pt 框、极端比例裁切、状态与刷新回退）

- [x] **`T-22` 对话图片容器 `ChatImages`（240pt 框、极端比例裁切、状态与刷新回退）** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/image/ChatImages.vue`、`web/src/components/chat/image/imageShape.ts`、`useImageSources.ts`、`liveImagePreload.ts`、`MessageFileAttachments.vue`、`web/docs/design-system.md` §7、`web/docs/behavior/composer.md` §3、`web/docs/behavior/scroll.md` §1。
- **分类**：`WEB-PIXEL-PARITY`（图片尺寸框、极长/全景裁切、解码落位与代理回退链是跨端图文一致性核心）。
- **精确布局与视觉规则**：
  - 位置：助手回复的图片条紧跟正文气泡（`4pt` 间距），**永远在 `RunTrouble` 与报错上方**；用户图片位于用户文字气泡上方（`4pt` 间距），右对齐。
  - 单图尺寸与裁切：
    - 最大方框边长 `--chat-image-box = min(240pt, columnWidth * 0.80)`；宽不够时自动缩小让位不溢出。
    - 按原始比例等比缩小放入方框，**绝不放大**；若原图宽高均 `<48pt`，保持原像素尺寸居中于 `48×48pt` 容器（底色 `tokens.fill1`）。
    - 长宽比 `> 2.5`（全景）按 `2.5:1` 居中裁切（`aspectRatio(2.5)`, `.scaledToFill()`, 居中），右下角标 `全景`；高宽比 `> 2.5`（长图）按 `1:2.5` 顶部对齐裁切（`.top`），右下角标 `长图`。
    - 容器样式：圆角 `12pt`（`rounded-lg`），描边 `1pt tokens.edge`，底色 `tokens.fill1`。
  - 角标规范（全部暗底媒体色板 `media-theme-dark`）：
    - 裁切标（`长图`/`全景`）：右下 `8pt` 偏移，`padding: 0 8pt`，圆角 `4pt`，底色 `mediaScrim`（`rgba(0,0,0,0.62)`），`11pt` 白色字。
    - 序号标（`numbered && count >= 2`）：左上 `8pt` 偏移，`minWidth: 20pt`，`padding: 2pt 4pt`，圆角 `4pt`，底色 `mediaScrim`，`10pt / 600 tabular-nums` 白色字。
    - 触屏不显示悬停「引用」胶囊（由灯箱「引作参考图」进入）。
  - 生成中骨架与解码落位：
    - `expectGenerating` 时按 `generatingParams.aspect_ratio` 渲染 `n`（1..4）个同比例圆角 `12pt` 骨架格，居中 `20pt` `Image` 图标（`tokens.ink3` 60%）。
    - 流式到达的新图在后台预下载并解码拿到真实尺寸后再替换占位（多模态无占位最多等 `1500ms`）；替换或新增槽位高度沿 `layout` 弹簧在原地展开，纵向裁剪不越过底部输入区。
  - 特殊状态与提示：
    - **已删除**（`deleted == true`）：`minHeight: 48pt`，`padding: 8pt 12pt`，`FileQuestion 16pt` + `[附件已删除]`（`12pt tokens.ink3`）+ 可选截断文件名。
    - **加载失败/过期**：居中列布局，`Image 20pt` + `图片加载失败`（`12pt tokens.ink2`）+ `刷新` 钮（`RefreshCw 12pt`，刷新中旋转并写 `刷新中…`）。
    - **部分失败 / 超大提示**：图片列表下方 `4pt` 处显示 `AlertCircle 14pt`（`tokens.warnInk`）+ `实际生成 X / Y 张` 或 `本轮有 N 张历史图片因大小限制未发送给模型`（`12pt tokens.ink2`）。
  - 非图片文件附件（`MessageFileAttachments`）：文件图标 + 文件名 + 大小芯片，点击下载/系统快速预览（`QLPreviewController`）。
- **API / SSE 与显示偏好绑定**：
  - 链接加载失败先合批续签签名 URL，若续签仍失败或无链接，带上登录态请求 `GET /api/branches/{id}/attachments/content?ref=attachment:/...`（缩略图、正文、灯箱共享缓存，切分支取消并释放内存）。
  - 绑定 `RUN_STARTED.imageParams`、`message.imageGen`。
- **全量状态矩阵**：覆盖 `loading`（骨架/48pt 预占位）、`empty`（无图且无提示不挂载）、`default`（懒加载）、`streaming`（后台解码后原地弹簧展开）、`error`（过期刷新钮 / 部分失败提示）、`disabled`（`[附件已删除]`）、`light-clear`/`light-classic`/`dark`（角标恒暗底白字）、`reducedMotion`（无高度弹簧与淡入）、`reducedTransparency`（角标底色不透明化）。
- **手势、弹簧与触觉**：点击单图打开 `T-24` 灯箱；长按图片仍冒泡归属所在消息以呼出 `T-30` `MessageMenu`；高度变化走 `MochyMotion.layout`。

### `T-23` `>3` 张倾斜 3 卡叠摞与同步弹簧展开/叠起

- [x] **`T-23` `>3` 张倾斜 3 卡叠摞与同步弹簧展开/叠起** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/image/ChatImages.vue`（`.chat-images.can-fold` / `.is-folded`）、`web/src/components/chat/image/useImageFoldMotion.ts`、`web/src/components/chat/image/imageFold.ts`（`FOLD_AFTER = 3`）、`web/docs/design-system.md` §7、`web/docs/motion.md` §4「多张图叠起和展开」。
- **分类**：`WEB-PIXEL-PARITY`（3 张以上自然叠成倾斜一摞，既不裁切宫格又不刷屏）。
- **精确布局与视觉规则**：
  - 触发条件：`items.count > 3` 且全部图片已落地（无骨架与待解码项）。
  - 默认折叠策略：最新一轮（以用户消息起算，run 中途通知不另起一轮）默认展开；更早轮次默认叠起；读者手动点过「叠起」或「展开」的以手动为准（`retainedState` 跨滚动回收保留）。
  - 切换按钮位置与几何：
    - 助手图放在**第一张右侧**（`columnGap: 12pt`），用户图镜像放在**第一张左侧**；垂直方向严格对齐**第一张图片的下沿**（`alignSelf: .bottom`）；宽不足时先缩小第一张图片，绝不挤压切换按钮。
    - 按钮视觉：`minWidth: 40pt`, `height: 24pt`（触屏点击区向上扩展 `20pt` 达 `44pt` 高度，向下不扩展以免压到第二张宽图），`padding: 0 8pt`，圆角 `8pt`，底色 `tokens.fill1`（按压 `tokens.fill2`），`12pt tokens.ink2`，文案展开态 `叠起`、叠起态 `展开`。
    - 预留占位：从生成阶段 `totalSlots > 3` 起即预留按钮列宽（隐藏不可见），图全部落地后显现，防止落图时图片横向突变缩小。
  - 倾斜 3 卡叠摞几何（同一组图片视图插值移动，非独立替身）：
    - `index == 0`（`depth 0`）：最顶层，保持原单张尺寸，位移 `(0, 0)`，旋转 `0°`；右下角（或未与裁切标重叠处）显示数量徽章 `N 张`（`mediaScrim` 暗底白字 `11pt`），随展开渐隐。
    - `index == 1`（`depth 1`）：垫第二层，位移 `(-4pt, +6pt)`，旋转 `-4°`。
    - `index == 2`（`depth 2`）：垫第三层，位移 `(+10pt, +4pt)`，旋转 `+6°`。
    - `index >= 3`：叠起态藏于底层（`opacity: 0`, `allowsHitTesting(false)`），展开时随进度淡入。
  - 展开/叠起动效（`useImageFoldMotion`）：
    - 唯一驱动量是整块高度沿标准 **`MochyMotion.layout`**（**不按距离拉长**，4 张图约 `0.43s` 停稳）；`unfold ∈ [0, 1]` 由当前高度线性换算，每张图位置、倾角、隐藏图透明度、`N 张` 徽章与旁侧按钮位置均与 `unfold` 严格同步；叠摞阴影在移动开始按 `fade` 淡入、摊开落定后淡出；中途再次点击从当前位置与速度无缝折返。
    - 贴底处理：读者点击叠摞或「展开」时**立即脱离贴底**（`detachFromBottom()`），使图片从原地向下展开，不把上方对话顶走。
- **API / SSE 与显示偏好绑定**：纯前端布局状态，按 `rowKey` 持久化于 `retainedState`。
- **全量状态矩阵**：覆盖 `loading`（骨架占位预留按钮槽）、`default`（历史非末轮默认叠起直接终态）、`streaming`（新轮开始触发前轮自动叠起动效）、`error`（含失败图仍参与叠摞）、`disabled`（分享导出态隐藏切换钮）、`light-clear`/`light-classic`/`dark`、`reducedMotion`（直接跳至叠起/展开终态）、`reducedTransparency`（无影响）。
- **手势、弹簧与触觉**：点「叠起」/「展开」钮或叠起态直接点整摞图片切换展开，触发 `TactileEngine.branchSwitchTick()`；叠起态长按图片摞仍透传触发 `MessageMenu`。

### `T-24` 全屏暗底灯箱 `ImageLightbox`（缩放、保存与引作参考图）

- [x] **`T-24` 全屏暗底灯箱 `ImageLightbox`（缩放、保存与引作参考图）** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/image/ImageLightbox.vue`、`web/src/features/chat/composables/useImageReference.ts`、`web/docs/behavior/composer.md` §3。
- **分类**：`IOS-NATIVE-R2`（视觉与文案 100% 对齐 Web，手势缩放/拖曳关闭/写入系统相册与 `UIActivityViewController` 采用 iOS 原生体验）。
- **精确布局与视觉规则**：
  - 全屏遮罩（Layer 3，覆盖安全区）：暗底媒体色板（`media-theme-dark`），底色 `mediaScrim` + `blur(10pt) saturate(1.55)`（`reduceTransparency` 退回不透明深炭底）。
  - 顶栏（`padding: 12pt 16pt` + `safeAreaTop`）：
    - 左：来源摘要（`12pt medium` 白色单行截断）：
      - 规则：`tool_read` 或带 `sourceRef` 写 `视觉缩放预览（≤2000px / 512KB）`；`composer` 写 `待发送图片`；`user` 写 `原始附图`；助手图写 `原图 · <模型名> · <参数>`（无模型时写 `完整原图`）；加载失败态省略「原图」只留已知模型与参数。
      - 多图副行：`"\(currentIndex + 1) / \(items.count)"`（`11pt tabular-nums`, 暗色 `ink3`）。
    - 右：`44×44pt` 圆形关闭钮（`X 18pt`，暗色 `fill1` 底）。
  - 中央舞台（弹性占满剩余高度，`padding: 8pt 16pt`）：
    - 图片：`scaledToFit`，圆角 `6pt`，支持原生双击 2× 缩放、双指捏合缩放（1×–5×）、放大后拖拽平移、1× 下左右滑动切图与下拉松手关闭；多图时左右居中浮放 `44×44pt` 圆形翻页钮（`mediaScrim` 底，`ChevronLeft`/`ChevronRight 20pt`）。
    - 已删除态：`FileQuestion 28pt` + `[附件已删除]`（圆角 `12pt`, `padding: 24pt`, `fill1` 暗底）。
    - 失效态：`Image 28pt` + `图片加载失败` + 胶囊钮 `刷新图片`（`RefreshCw 14pt`，刷新中 `刷新中…`）。
  - 底栏（`padding: 12pt 16pt` + `safeAreaBottom`）：
    - 居中按钮行（`gap: 8pt`），每钮高 `36pt`（触控区 `44pt`）、胶囊圆角、`padding: 0 16pt`、`12pt medium`：
      - **`保存`**：`Download 15pt` + `保存`（暗色 `fill1` 底，加载失败或保存中禁用 `opacity: 0.4`）；优先复用已缓存/代理字节，调用 `PHPhotoLibrary` 写入相册（或打开 `UIActivityViewController` 系统分享面板），反馈 `已保存到相册` / `已打开系统保存面板` / `保存失败，请重试`。
      - **`引作参考图`**（`source != .composer` 时显示）：`Quote 15pt` + `引作参考图`（主按钮实心白底深字 `--btn-primary-bg`/`--btn-primary-fg`，非品牌色）；不可引用时禁用（已删除提示 `附件已删除，无法引用`，未入对话存储提示 `这张图片没有保存在对话里，无法引用`）；点击后将 `quotedRef` 推入当前输入框附件托盘、关闭灯箱并聚焦输入框。
    - 状态反馈行（按钮下方 `8pt`，`12pt` 暗色 `ink2`，2400ms 自动清除）。
- **API / SSE 与显示偏好绑定**：与 `ChatImages` 共享 `useImageSources` 续签及 `/api/branches/{id}/attachments/content` 代理字节缓存；`引作参考图` 读取 `quotableAttachmentRef`（缩放预览取 `sourceRef`，其余取 `ref`）。
- **全量状态矩阵**：覆盖 `loading`（预取中/渐显）、`default`、`error`（刷新图片）、`disabled`（已删除/不可引用）、全主题恒定暗底媒体色板、`reducedMotion`（淡入淡出无缩放弹跳）、`reducedTransparency`（不透明暗底）。
- **手势、弹簧与触觉**：双指捏合、双击缩放、左右分页、下拉关闭；点击「保存」与「引作参考图」触发 `TactileEngine.sendLanding()`；翻页触发 `TactileEngine.branchSwitchTick()`。

---

## §6 运行故障、排队、草稿交接与滚动物理（Run Status, Queue, Draft Handoff & Scroll）

### `T-25` 运行故障行 `RunTrouble` 与浮动选单 `ChannelPicker`

- [x] **`T-25` 运行故障行 `RunTrouble` 与浮动选单 `ChannelPicker`** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/RunTrouble.vue`、`web/src/components/chat/ChannelPicker.vue`、`web/src/components/chat/TroubleAttempts.vue`、`web/docs/behavior/runs.md` §3。
- **分类**：`WEB-PIXEL-PARITY`（`ChannelPicker` 浮层采用 `IOS-NATIVE-R1` 玻璃外壳，其余行内布局与文案 100% 对齐 Web）。
- **精确布局与视觉规则**：
  - 位置：默认在助手气泡（及图片条）下方 `4pt`（`ml-1 mt-1`, 最大宽 `95%`），`above == true` 时位于气泡上方；不画系统卡片框，**不响应消息长按菜单**。
  - 状态标题行（`12pt tokens.ink3`，活跃态脉冲，短语切换原位交叉淡入淡出）：
    - 电脑断连等待：`电脑连接中断，等待重连`；电脑重连重试：`电脑已重连，正在重试`
    - 首字慢：`等待首字响应较慢（已超过 Ns）` / `等待首字响应较慢`
    - 重试中：`请求失败，重试中 k/N` + 尾部实时倒计时 ` · Ns`（`tabular-nums`，每 250ms 刷新）
    - 已切换：`已从 X 切换到 Y`（可带 `（首字较慢）` / `（首字超时）`）
    - 已恢复：`N 次重试后恢复` / `电脑连接中断后已恢复`
    - 已停止：`X 请求失败`（`channel_failed`）/ `当前模型所有渠道请求失败，本轮已停止`（`all_channels_failed`）/ `请求失败，本轮已停止`
    - 展开箭头（仅在 `count > 1` 或已恢复/已切换且 `count > 0` 时显示）：`ChevronRight 12pt`，展开旋转 `90°`。
  - 报错详情（`TroubleAttempts`）：收起态在 `retrying`/`stopped` 下显示最新 1 条 `12pt tokens.dangerInk` 错误；展开态显示全部尝试（含渠道名与错误）。
  - 操作按钮行（仅当 `actionable == true`，即当前页面可操作的活跃运行或分支末条已停止运行且可继续时才渲染；高 `24pt` 胶囊，`padding: 0 10pt`，`12pt`，主钮实底 `tokens.ink`/`tokens.canvas`，次钮 `tokens.fill1`/`tokens.ink`，`gap: 6pt`）：
    - 活跃重试且可切渠道：`立即切换至下一渠道`（次钮）+ `指定渠道 ⌄`
    - `channel_failed` 停止：`切换至下一渠道`（主钮）+ `重试当前渠道`（次钮）+ `指定渠道 ⌄`
    - 其他停止：`继续`（主钮）+ `渠道设置`（次钮）
  - **`ChannelPicker` 浮层**：宽 `224pt`，圆角 `12pt`，`.workspace-popover` 玻璃材质；加载中 `正在读取渠道…`；空态 `这个模型没有可选的渠道`；候选行显示渠道名（可点 `tokens.ink`，不可点 `tokens.ink2`）+ 右侧状态注记（`当前` / 不可用原因 `tokens.ink2`、`刚失败` `tokens.dangerInk`）；当前与不可用行禁用，刚失败行允许再次点选。
- **API / SSE 与显示偏好绑定**：
  - 加载候选渠道调 `GET /api/models/{id}/route`；运行中切渠道调 `POST /api/branches/{id}/switch-channel`（带 `{to, from}`）；停止后续跑调 `continueRun(switchChannel: true, channel)`。
  - `RUN_ERROR` 仅留本页内存，历史重载若末条仍在屏上则保留，不带入其他分支；刷新后由列表推送 `stop` 字段恢复停止行。
- **全量状态矩阵**：覆盖 `loading`（渠道列表读取中）、`empty`（无故障不渲染）、`default`（历史旧运行隐藏操作按钮）、`streaming`（活跃重试脉冲+倒计时+可切渠道）、`error`/`stopped`（主钮凸显）、`disabled`（分享模式且关闭「重试信息」时隐藏重试/切换行，保留终局停止行）、全主题、`reducedMotion`（禁用脉冲与 50ms 错峰下落）、`reducedTransparency`（`ChannelPicker` 退回 `--raised-solid`）。
- **手势、弹簧与触觉**：点动作胶囊或选中渠道触发 `TactileEngine.modeToggle()`；展开/收起走 `MochyMotion.layout`。

### `T-26` 运行中排队区 `QueuedTurns`

- [x] **`T-26` 运行中排队区 `QueuedTurns`** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/QueuedTurns.vue`、`web/src/components/chat/useQueuedHandoff.ts`、`web/docs/behavior/runs.md` §7。
- **分类**：`WEB-PIXEL-PARITY`（排队区位于滚动流尾部可让长排队自然滚动，不遮挡正在生成的回复）。
- **精确布局与视觉规则**：
  - 位置：滚动区 `contentRef` 内、所有消息行之后、`DraftRouteHint` 之前；左右负边距贴满滚动区边缘，底色 `tokens.fill1` 向下延伸覆盖滚动区底部留白。
  - 顶部分界：`1pt` 虚线（`tokens.ink3.opacity(0.35)`）+ `pt-2` `8pt` + 标签 `还没发出 · 运行中排队`（`12pt tokens.ink2`）；若有 `inboxError`，下方 `8pt` 显示报错文案 + 下划线 `刷新状态` 按钮。
  - 排队项（右对齐，宽同用户气泡）：
    - 图片缩略图（若有）：右对齐换行排布 `48×48pt` 圆角 `8pt`，整体 `opacity: 0.7`、`saturation(0.6)`，小图不放大。
    - 文字气泡：用户尾角（`12pt/4pt`），`padding: 8pt 16pt`，底色 `tokens.surface.opacity(0.6)`，`14pt tokens.ink2`，最多 6 行截断；非 `queued`/`delivered` 状态 `opacity: 0.6`。
    - 单条错误（若有）：`12pt tokens.dangerInk`；冻结配置摘要（若与当前输入框不同）：`11pt tokens.ink3` 单行截断。
    - 控制行（右对齐 `gap: 4pt`）：左侧状态文案（`发送状态待确认` / `撤回中` / `发送中` / `立即发送中` / `本轮结束后发送` / `下一步送达`），右侧最多 4 枚 `28×28pt` 圆形图标钮（`14pt` 图标，禁用态 `opacity: 0.4`）：
      1. `RefreshCw`（仅 `uncertain` 显）：确认并按同 `submission_id` 重试；
      2. `Zap`（`立即发送`，生图孤立项或纯画图运行中禁用）：工具转后台立即送达（请求中转 `Loader2`）；
      3. `ListEnd`（`本轮结束后发送`，`deliver == "run_end"` 时底色高亮 `tokens.accentFill1`，孤立项禁用）；
      4. `ArrowDownToLine`（`撤回`，非 `queued` 禁用，撤回中转 `Loader2`）。
- **API / SSE 与显示偏好绑定**：
  - 绑定 `POST /api/branches/{branchId}/messages`（`queue: true` 与幂等 `key` 入队，4xx 非 408 退回输入框，网络类标 `uncertain`）、`GET /api/branches/{branchId}/inbox`、`PATCH /api/inbox/{itemId}/delivery`（改 `deliver: "now" | "run_end" | "next_call"`）、`DELETE /api/inbox/{itemId}`（撤回退回输入框排在正在输入的字前面），与 `ChatAPIClient`（`ChatAPIClient.swift` / `ChatAPIClient+InboxAndQuestions.swift`）一致。
  - 联网后快照报 `delivered` 但消息流尚未重载出该条时，保留占位并禁用按钮，待历史重载无缝交接。
- **全量状态矩阵**：覆盖 `loading/sending`、`empty`（高度折为 0 并淡出底色）、`default/queued`、`streaming`（运行中接收排队）、`error`（单条错误或队列错误条）、`disabled`（已送达等待历史收敛/生图孤立项禁用立即发送）、全主题、`reducedMotion`（取消气泡上升、飞落输入框与高度弹簧）、`reducedTransparency`（纯色底无影响）。
- **手势、弹簧与触觉**：立即发送触发 `TactileEngine.sendLanding()`；切换延后/撤回触发 `TactileEngine.branchSwitchTick()`；入场 `scale(0.85) translateY(16pt) → 0` 走 `layout` + `fade`。

### `T-27` 草稿渠道预览 `DraftRouteHint` 与三点原地展开交接

- [x] **`T-27` 草稿渠道预览 `DraftRouteHint` 与三点原地展开交接** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/DraftRouteHint.vue`、`web/src/features/provider/composables/useModelRoute.ts`、`web/src/components/chat/useQueuedHandoff.ts`、`web/docs/behavior/composer.md` §5。
- **分类**：`WEB-PIXEL-PARITY`（发送前预览路由 + 发送时气泡从三点无缝长出是标志性微交互）。
- **精确布局与视觉规则**：
  - 位置：仅出现在消息流尾部（紧跟末条消息或空屏顶部，绝不出现在输入框上方），右对齐，最大宽同用户气泡。
  - 组成：上方为用户色等待三点胶囊（`padding: 10pt 12pt`，`12pt/4pt` 右下尾角，`tokens.bubbleUser` + `.mochyElevation(.bubble)`，从右下尾角 `scale(0.4) → 1` `pop` 入场）；下方 `4pt` 为右对齐渠道文案（`12pt tokens.ink3`，延后 `80ms` 随 `translateY(6pt → 0)` 淡入）。
  - 4 种精确文案：
    - 无可用渠道：`<firstSkipped> 不可用，当前模型没有可用渠道`
    - 发生跳过切换：`将从 <firstSkipped> 切换到 <via>`
    - 命中缓存：`将沿用 <via>（缓存期内）`
    - 常规直连：`将使用 <via>`
  - 发送交接（`handOff`）：仅带文字且非排队的普通发送触发——记录提示区高度交与新用户行（`holdRoom`），同帧收起提示区高度，新用户气泡从三点壳原地展开；旧提示文案定格在原坐标的后台层，沿 `fade` 下落 `6pt` 淡出。
- **API / SSE 与显示偏好绑定**：仅在输入框由空变为有草稿时查 1 次 `GET /api/models/{id}/route`（新会话不带 branch）；切换模型立刻作废旧结果并置 `checking = true`；接口失败或无自有渠道不显示不猜测。
- **全量状态矩阵**：覆盖 `loading/checking`（保位仅留三点隐藏旧字）、`empty`（无草稿折为 0 高度且暂停三点动画）、`default`（显示三点与渠道名）、`streaming`（运行中排队发送不触发三点展开）、`error`（查询失败静默隐藏）、`disabled`（分享模式隐藏）、全主题、`reducedMotion`（直接显隐，发送无三点形变与后台淡出）、`reducedTransparency`（气泡退回不透明色）。
- **手势、弹簧与触觉**：不可点击（可点按/长按弹出跳过原因提示 `describeSkipped`）；三点入场 `MochyMotion.pop`，文案入场延迟 `80ms` 走 `layout` + `fade`，离场走 `fade`。

### `T-28` 贴底滚动物理 `StickToBottom`、24pt 底部渐隐与交互式键盘收起

- [x] **`T-28` 贴底滚动物理 `StickToBottom`、24pt 底部渐隐与交互式键盘收起** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/messageBubble/useStickToBottom.ts`、`web/src/components/chat/useHeldScrollOffset.ts`、`web/src/features/chat/composables/useUpwardHistoryPagination.ts`、`web/docs/behavior/scroll.md` §1 & §3。
- **分类**：`IOS-NATIVE-R2`（底层复用 `UIScrollView` 真实手势/惯性回调与 `.scrollDismissesKeyboard(.interactively)`，上层严格遵循 Web 贴底状态机契约）。
- **精确物理与行为规则**：
  - **用户意图判定**：只认真实触控拖拽（`pan` 移动，静止按住不算，轻点消息不算），绝不从布局/内容重算引发的 `contentOffset` 变化反推用户意图。
  - **脱离与重新吸附**：
    - 手指向上推（查看更早历史）**立即脱离**跟随，即使在近底阈值内也算脱离。
    - 脱离后保持脱离，直到用户手动下滑至距底 `<= REATTACH_SLACK (48pt)` 或触底，或点击 `BackToBottomButton` / 切换会话才重新吸附；判断近底阈值 `Compact` 档位 `400pt`、`Regular` 档位 `220pt`。
    - 点开多图叠摞或展开压缩摘要时主动调用 `detachFromBottom()`。
  - **只跟长高、不跟缩短**：内容增长且处于贴底跟随态时平滑跟到底（落后不超过末行下方 `followRoom = 24pt`）；思考/工具折叠变矮时不拉动视口；底部存在 `StreamWaitingDots` 或 `StallPill` 时暂停跟随动画以免三点跳动。
  - **显式回底停惯性与帧稳定**：执行 `forceToBottom` / `smoothToBottom` 前若处于触控惯性减速中（`isDecelerating`），必须先中断原生惯性再滚到底，并在后续几帧 `contentSize` 增长期间保持贴底（用户再次上滑立即中止）。
  - **自动向前补齐历史**：仍有更早消息但当前 `contentSize.height <= bounds.height` 无法滚动时，自动向前请求上一页直至可滚动或历史取尽（按合并前首条消息 ID 判断进展，失败不自动循环重试）；顶栏下方居中显示 `16×16pt` `Loader2`（`正在加载更早消息`）。
  - **视口渐隐与留白**：顶部 `paddingTop = headerClear`（58pt），底部 `paddingBottom = 26pt`，底缘施加 `24pt` 垂直线性渐隐遮罩（`black → clear`），使滚动消息在进入浮动 Dock 前柔和消融；交互式向下拖拽平滑收起键盘。
- **API / SSE 与显示偏好绑定**：绑定历史向前分页接口 `GET /api/branches/{id}/messages?before=...`、已读回执 `useConversationReadReceipt`（仅在到达底部且非加载/非阻塞时上报）。
- **全量状态矩阵**：覆盖 `loading`（首屏加载不闪回底钮）、`empty`（不滚）、`default`（打开/切换会话瞬间落底）、`streaming`（只跟长高不跟缩短）、`error`（历史分页失败停止不重试）、`disabled`（会话地图或分享态暂停跟底）、全主题、`reducedMotion`（回底与跟随直接到位无动画）、`reducedTransparency`（渐隐遮罩仍保留或平滑退化）。
- **手势、弹簧与触觉**：原生惯性滚动 + `.scrollDismissesKeyboard(.interactively)`；无额外触觉。

### `T-29` 回到底部悬浮水滴按钮 `BackToBottomButton`

- [x] **`T-29` 回到底部悬浮水滴按钮 `BackToBottomButton`** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/BackToBottomButton.vue`、`web/docs/behavior/scroll.md` §2。
- **分类**：`IOS-NATIVE-R1`（采用 iOS 26 `.glassEffect(.regular.interactive())` 灵动玻璃材质，同时严格保持 `45°` 水滴形变几何、语义色与状态优先级）。
- **精确布局与视觉规则**：
  - 位置：锚定在滚动视口右下角（`trailing: 8pt`, 浮动 Dock 上方 `8pt`），`zIndex: 100`；仅在 `!arrivedBottom && !showSharePreview` 时以 `opacity + translateY(8pt → 0)` 淡入，会话刚打开落在底部时**绝不闪烁出现**。
  - 尺寸与形变：外层触控热区 `44×48pt`；视觉表面 `34×34pt`（Web `32px`），顺时针旋转 `45°`（内部图标反向旋转 `-45°` 保持摆正）：
    - `idle`：正圆（四角半径 `17pt`），`paddingBottom: 0`，无底色叠加，图标 `ChevronDown 16pt`（`tokens.ink2`）。
    - 非 `idle`：右下角半径收成 `4pt` 形成朝下水滴尖，整颗上抬 `paddingBottom: 7pt`（沿 `layout` 弹簧变形）。
  - 4 态优先级与配色（严格从高到低）：
    1. **`waiting`**（有待答提问）：叠加 `tokens.accentFill1`，前景 `tokens.accent`，图标 `MessageQuestion 16pt`，无障碍标签 `等待你回应，回到底部`。
    2. **`completed`**（滚走期间本轮正常结束）：叠加 `tokens.okSoft`，前景 `tokens.okInk`，`2.5pt` 圆角描边对勾（`320ms` 路径绘制动画），标签 `已完成，回到底部`。
    3. **`count`**（滚走期间新增未读气泡 `N > 0`）：叠加 `tokens.runSoft`，前景 `tokens.runInk`，双向 `ToolCallFlipCount`（封顶 `99` + 超过时 `+` 宽平滑展开），标签 `N 个新气泡，回到底部`。
    4. **`idle`**：中性玻璃，标签 `回到底部`。
  - 描边与阴影：`0.5pt tokens.edge` + `.mochyElevation(.elev1)`。
- **API / SSE 与显示偏好绑定**：绑定 `arrivedBottom`、`newBubbleCount`、`unseenCompletion`、`awaitingUser`。
- **全量状态矩阵**：覆盖 `idle`/`count`/`completed`/`waiting`、`loading`/`empty`（隐藏）、`disabled`/分享态（隐藏）、`light-clear`/`light-classic`/`dark`、`reducedMotion`（禁水滴过渡、禁对勾描边与翻牌、符号直接切换）、`reducedTransparency`（玻璃退回 `--raised-solid` 叠对应语义软色）。
- **手势、弹簧与触觉**：在滚动惯性期间轻点必须立即响应（先断惯性再滚底），触发 `TactileEngine.branchSwitchTick()`；形变走 `MochyMotion.layout`，符号切换 `scale(0.8) + translateY(±4pt) + opacity` 走 `MochyMotion.fade`。

---

## §7 触控长按 `MessageMenu` 与不透明 `ToolSourcePane`

### `T-30` 触控长按 `MessageMenu`（`400ms` 下沉 `4%` + 水平玻璃条 + `12×6pt` 箭头）

- [x] **`T-30` 触控长按 `MessageMenu`（`400ms` 下沉 `4%` + 水平玻璃条 + `12×6pt` 箭头）** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/messageMenu/MessageMenu.vue`、`sink.ts`、`placement.ts`、`useMessageMenuTrigger.ts`、`web/docs/design-system.md` §7–§8、`web/docs/motion.md` §4「消息菜单」「按压下沉」。
- **分类**：`IOS-NATIVE-R1`（面板与独立箭头采用 iOS 26 浮层玻璃材质，全部几何、400ms 长按、`4%` 下沉物理与水平条编排 100% 对齐 Web）。
- **精确布局与视觉规则**：
  - **长按判定与按压下沉（`sink.ts`）**：
    - 仅在气泡表面（含文字、工具卡、图片，不含 `RunTrouble`、`MessageSenderHeader`、时间戳）响应长按；气泡默认禁止系统长按选字，**仅链接 `a[href]` 保留系统原生长按预览**。
    - 按住不动满 `LONG_PRESS_MS = 400ms`（移动超过 `10pt` 或被滚动接管则取消）的那一刻：
      - 气泡以手指坐标（钳位在气泡边界内）为 `transformOrigin` 计算缩放 `scale = max(0.96, 1 - 8 / max(width, height, 1))`。
      - 走 **`MochyMotion.stream`**（92ms 最硬一档，下一帧即感知）沉下去，阴影同时由 `.bubble` 降至 `.contact`；**菜单同帧弹出**。
      - 手指未松开前保持下沉；松手或滚动取消时走 **`MochyMotion.layout`**（临界阻尼无过冲）回弹至 `1.0`。
  - **水平工具条定位与几何（`placement.ts`）**：
    - 优先摆在手指上方 `FINGER_CLEARANCE = 24pt` 处（上方不足安全区 + `MENU_GUTTER = 16pt` 时翻至下方 `24pt`），水平以手指为中心并钳位在视口安全区内缩 `16pt` 之间。
    - 面板容器：`.workspace-popover`（第 3 档 `74% / 80%` 20px 磨砂玻璃 + 135° 亮边 + `.elev2`），`padding: 4pt`，圆角 `14pt`，水平排列 `HStack(spacing: 2)`。
    - 单个动作钮：`width: 52pt`, `height: 48pt`，圆角 `10pt`（同心内圆角 `14 - 4`），竖排居中 `gap: 4pt`：`18×18pt` 图标 + `11pt / 14pt / 500` 文案（`tokens.ink`），按下底色 `tokens.fill2`。
    - **独立玻璃指向箭头**：宽 `12pt`、高 `6pt` 三角形（`above` 朝下贴面板底沿，`below` 朝上贴面板顶沿），水平对准手指 `arrowX`（距面板左右端至少 `ARROW_INSET = 20pt`）；作为与面板同级的独立视图，共享 `--popover-glass` 与 `blur(20pt)`（防止面板透明度动画截断箭头模糊）。
  - **菜单项全量顺序与显示条件**：
    1. `复制`（`Copy`）：消息有非空正文时显示，写入剪贴板并触发顶部提示。
    2. `选择文本`（`TextSelect`）：触控专属，凡有 `复制` 时紧随其后；关闭菜单后就地开启该气泡的原生文本选区。
    3. `工具原文`（`Code2`）：命中具体单卡/组内文件行/整组或气泡内含工具调用时显示，插在复制/选择之后、编辑/重试之前；关闭菜单后打开 `T-31` `ToolSourcePane`。
    4. `重试`（`RotateCcw`）：助手消息且其所在轮次允许重试（非流式中末轮、非禁发）时显示，作用于该回复轮的末条消息。
    5. `编辑`（`Pencil`）：用户消息且非隐藏、非禁发时显示，进入编辑分叉态。
    6. `多选`（`CheckSquare`）：常驻，进入多选截图分享预览并默认勾选当前消息。
  - **滚动跟随与关闭**：若背后流式回复推进使锚定行位移，面板与箭头同偏移跟随；锚定行离开视口或卸载时自动关闭；点遮罩空白处直接关闭且吞掉穿透点击；关闭为立即消失（无退场延迟，同原生菜单）。
- **API / SSE 与显示偏好绑定**：菜单打开期间若运行结束使 `重试` 变为可用，实时刷新条目并重算位置。
- **全量状态矩阵**：覆盖 `default` / `streaming`（随流跟随）/ `disabled`（分享模式与地图覆盖时禁用）/ `light-clear` / `light-classic` / `dark` / `reducedMotion`（取消气泡缩放与菜单 `0.6→1` pop，仅淡入）/ `reducedTransparency`（面板与箭头均退回 `--raised-solid` 关模糊）。
- **手势、弹簧与触觉**：满 400ms 触发 `TactileEngine.contextMenuLift()`；面板以箭头尖为原点 `scale(0.6 → 1)` 走 `MochyMotion.pop` + `fade`，箭头同步 `fade`；点中动作项触发 `TactileEngine.branchSwitchTick()`。

### `T-31` 全屏不透明工具原文查看器 `ToolSourcePane`

- [x] **`T-31` 全屏不透明工具原文查看器 `ToolSourcePane`** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/tool-source/ToolSourcePane.vue`、`ToolSourceCall.vue`、`ToolSourceText.vue`、`ToolSourceJsonRows.vue`、`ToolSourceLegend.vue`、`sourceLayout.ts`、`web/docs/behavior/tools-and-thinking.md` §2。
- **分类**：`WEB-PIXEL-PARITY`（忠实原文、多调用标签与不透明全屏防止代码阅读时透字串行）。
- **精确布局与视觉规则**：
  - 容器（Layer 3 移动端全屏层 / `Regular Expanded` 右侧第三栏 `.inspector-sheet--inset` 停靠卡片）：`Compact` 与 `Regular Medium` 档位（或避让铰链后的实测详情板宽度 `< 760pt` 时）铺满全屏/抽屉覆层（含安全区内边距），底色强制**完全不透明 `tokens.plateSolid`**（**禁用模糊**，杜绝底部输入框/消息透出）；满足 **`tier == Regular Expanded`（`regular && width >= 1024pt && height >= 480pt`）且避让铰链后的实测详情板宽度 `>= 760pt`** 时，在 `20pt` 外层工作区玻璃主板内部右侧以 **二层同心抬起卡片（`.inspector-sheet--inset`）** 停靠（宽 `360–440pt`，取详情板宽度 `42%` 夹紧；`12pt` 连续圆角 = `20 - 8`，外层内边距 `top/trailing/bottom = 8pt, leading = 4pt`，卡片表面 `tokens.inspectorSheet`、降透明退回 `tokens.raisedSolid`，阴影 `.mochyElevation(.elev0)`，零描边且移除竖向 `1pt` 细分割线）；停靠态（`isDocked == true`）下 `ToolSourcePaneView` 保持透明背板（不再叠加 `MochyWindowCanvas()` 或不透明 `tokens.plateSolid`）并保留右上 `✕` 关闭按钮；容器收窄至 `< 760pt` 时无缝退回全屏/抽屉覆层，支持 `Esc` 关闭。
  - 顶栏（高 `48pt`，底边 `0.5pt tokens.line`，`pl-4 pr-2`）：
    - 左：标题 `工具原文`（`16pt / 24pt / 500`, `tokens.ink`）+ 多调用时 `i / N`（`12pt tabular-nums tokens.ink3`）。
    - 右：两枚 `44×44pt` 圆形透明图标钮（`Info 20pt` 切换显示约定图例，展开时底色 `tokens.fill2`；`X 20pt` 关闭）。
  - 折叠图例（`ToolSourceLegend`，固定在滚动区上方）：说明解码多行块、不可见字符标示与「复制写入精确原文」约定。
  - 多调用标签条（`calls.count > 1`，横向滚动隐藏滚动条，底边 `0.5pt tokens.line`，`padding: 8pt 16pt`, `gap: 4pt`）：
    - 每标签 `minHeight: 36pt`、`padding: 0 8pt`、圆角 `8pt`、`12pt mono`：`ms-lamp` 状态灯 + 序号（`tokens.ink3 tabular-nums`）+ 工具名（`maxWidth: 160pt` 截断）；选中态底色 `tokens.fill2`、`500` 字重、`tokens.ink` + `.elev0`。
  - 主滚动区（`ToolSourceCall`，`padding: 16pt`）：
    - 身份区：工具名（`14pt medium mono tokens.ink`，可选中）+ 右侧状态灯与状态字；下方 `call.id`（`11pt mono tokens.ink3`，可选中）。
    - 调用错误条（`call.error` 非空）：`ToolCallFailureBar(expanded: true, framed: true)`。
    - 「输入」与「输出」两块 `.tool-code-well`（圆角 `12pt`，底色 `tokens.surfaceCode`，块间 `16pt`）：
      - 井头（底边 `0.5pt tokens.line`，`padding: 8pt 12pt`）：左显示 `输入` / `输出`（`12pt medium tokens.ink`）+ 格式芯片（`JSON` / `JSON · 空格` / `Read` / `文本` / 警示 `已重编码`）+ 流式时 `接收中` 徽章；右放 `复制` 按钮（高 `36pt` 触控，`Copy` → `Check 已复制` 绿字 / `AlertCircle 复制失败` 红字 1.5s，**写入严格未修饰原文**）。
      - 井体：按 `sourceLayout` 渲染——规范转义的多行 JSON 字符串在行下展开为 `--surface-subtle` 嵌套解码块（其逆变换恒等于 `JSON.stringify`）；不可见/控制字符以 `--warn-soft`/`--warn-ink` 不可复制标记展示；空字符串显示 `（空）`；等待结果显示蓝灯 `等待结果…` / 等待提问 `等待回应…` / 无参数 `没有收到参数` / 未执行 `调用未执行` / 无结果 `没有结果`。
      - 输出井下方按需挂 `ToolOutputNotice(framed: true)`。
    - 模型可见图片区（`imageCount > 0`）：同样式 `.tool-code-well`，头栏 `图片` + `N 张` 芯片，内部渲染 `ToolCallImages`。
- **API / SSE 与显示偏好绑定**：由 `MessageMenu` 的「工具原文」打开（按长按命中的 `toolTargets` 精确定位单卡/文件行/整组，无具体命中则取整条气泡内全部调用）；直接订阅 store 中对应的实时 `ToolCallItem` 对象，流式增长原地更新且**绝不自动滚动**破坏阅读位置。
- **全量状态矩阵**：覆盖 `loading/running`（`接收中`、`等待结果…` 实时更新）、`empty`（`未找到对应的工具调用`）、`default`、`streaming`、`error`（`call.error` 框）、`disabled`、`light-clear`/`light-classic`/`dark`（均不透明 `plateSolid`）、`reducedMotion`（图例折放与开关无动画）、`reducedTransparency`（本就不透明，完全一致）。
- **手势、弹簧与触觉**：打开时自动收起键盘；点击切换标签、展开图例或复制原文触发 `TactileEngine.branchSwitchTick()`；支持屏幕左边缘右滑关闭。

---

## §8 底部浮动 Dock 与一体化输入框（Floating Bottom Dock & Integrated Composer）

### `T-32` 顶部 32pt 无框羽化状态行：`ContextFootnote` 与 `RunActivity`

- [x] **`T-32` 顶部 32pt 无框羽化状态行：`ContextFootnote` 与 `RunActivity`** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/ContextFootnote.vue`、`web/src/components/chat/RunActivity.vue`、`useRunActivity.ts`、`web/docs/behavior/runs.md` §5、`web/docs/design-system.md` §5（第 1 档 `.text-glass`）。
- **分类**：`WEB-PIXEL-PARITY`（Dock 上方 32pt 无框羽化信息条与输入框组成完整视觉锚点）。
- **精确布局与视觉规则**：
  - 行容器：高 `32pt`，`HStack(alignment: .center, spacing: 8)`，水平内边距 `18–20pt`，`allowsHitTesting(false)`（不阻挡背后消息滚动），压在消息流底缘上方；文字包裹在 `.text-glass` 无框羽化层内。
  - **左：`ContextFootnote`**（`ios/App/Features/Chat/Composer/ContextFootnoteView.swift`，无 `contextTokens` 时不渲染，纯展示不可点）：
    - 静止态**无框透明**（不绘制可见灰色胶囊背景；仅 `reduceTransparency == true` 时补绘 `Capsule().fill(tokens.plateSolid)`）。
    - 环与文字间距 `4pt`，用量项与缓存命中项间距 `12pt`；字体使用 **`MochyFont.meta.monospacedDigit()`**（`11pt` 无衬线等宽数字，非等宽字体），颜色 `tokens.ink3`（`>=80%` 或达压缩线时用量项升为 `tokens.warnInk`）。
    - 上下文环：`12×12pt`（半径 `4.75pt`，线宽 `1.75pt`），底轨 `tokens.lineStrong`，弧线从 `-90°` 顺时针绘制（常态中性 `tokens.ink3`、警示 `tokens.warn`，沿 `layout` 弹簧平滑推进）；无窗口上限时底轨改虚线 `dash: [2, 2]`。
    - 文案展示紧凑已用 token 数（如 `19.6k`，不以百分比取代，完整 `"上下文已用 19.6k / 200k（10%）"` 保留在 `accessibilityText` 中）；存在缓存命中率时并排 `Database`（`12×12pt`, `strokeWidth: 1.75`）+ `4pt` + `formatPercent(cacheRate)`（如 `78%`）。
  - **右：`RunActivity`**：
    - 符号槽：`20×20pt` 居中 `19pt` `CompactSymbolView`（压缩中）或 `AgentSymbolView`（按 `scope` 重置，避免切会话误播上个会话的完成表情）；两者切换走 `opacity`（`fade`）+ `scale(0.7 ↔ 1)`（`pop`）。
    - 状态符号语义：`waiting`（待答提问）> `working`（运行中）> `done`/`failed`/`rest`（仅亲眼看到从 `working`/`waiting` 结束才播完成/失败表情；用户停止归 `rest` 不算失败）。
    - 文案优先级：`后台任务仍在运行` > `本轮运行失败` / `本轮已停止` / `本轮运行已中断` > `retryHint` > `正在等待你的回复`（固定无 Agent 名无省略号，计时照走）> `<actorName> 正在 <verb>...`（运行中 `3.4s` 呼吸：`ink3` `scale 0.99` ↔ `ink2` `scale 1.012`）；**绝不在 Agent 状态文案里写「重连」**（重连时仅把运行动词改为 `重连`）。
    - 右侧计时：`marginLeft: 6pt`，`12pt / 500 tabular-nums` `tokens.ink3`（比左侧 `ink2` 静一档）；当展示 `notice` 结局文案时，计时宽度沿 `layout` 弹簧收至 `0` 并淡出。
- **API / SSE 与显示偏好绑定**：
  - 上下文用量 = 最近一轮 `input + output`（含思考），同一轮拆多行只计一次，实时与历史读数严格一致；`>=80%` 或达压缩阈值触发警示。
  - 绑定 `LocalRunTiming`、`activity.latest_run.status`、`backgroundTasks.running`、`pendingQuestions`、`compacting`。
- **全量状态矩阵**：覆盖 `loading`（隐藏）、`empty`（无用量且未运行则整行不占位）、`default`（显示用量与必要结局）、`streaming`（呼吸动词+跳秒）、`error`（失败表情+`本轮运行失败`）、`disabled`（地图/历史加载时隐藏 `RunActivity`）、`light-clear`/`light-classic`/`dark`、`reducedMotion`（禁呼吸、符号切换与宽度弹簧）、`reducedTransparency`（`.text-glass` 退回 `--plate-solid`）。
- **手势、弹簧与触觉**：不可交互，无触觉；符号切换走 `pop`+`fade`，文案与计时宽度变动走单条 `MochyMotion.layout` 弹簧。

### `T-33` `.workspace-raised` 一体化 `ComposerBar`（无模糊抬起层、自增高输入与编辑分叉态）

- [x] **`T-33` `.workspace-raised` 一体化 `ComposerBar`（无模糊抬起层、自增高输入与编辑分叉态）** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/ChatInput.vue`、`web/src/components/chat/ChatMessageRow.vue`（`editing`）、`web/docs/behavior/composer.md` §1–§2、`web/docs/design-system.md` §5（`.workspace-raised`）。
- **分类**：`WEB-PIXEL-PARITY`（输入框材质无模糊是防止遮断上方菜单 backdrop root 的硬性架构约束；草稿与编辑契约三端一致）。
- **精确布局与视觉规则**：
  - 外壳（`.workspace-raised`）：水平外边距统一为 `12pt`（`Compact` 与 `Regular` 一致，外层容器在 `Regular` 档按 `adaptiveMetrics.chatReadingMaxWidth` `784pt` 居中；半开桌面姿态已由 `ChatViewHelpers.resolveTabletopLayout` 落地水平折痕上下分屏（双端阈值与降级规则完全统一）：上半屏消息流净可用高 `>= 140pt`、下半屏输入框扣除底部安全区与实时键盘后净可用高 `>= 148pt` 且跨过 `creaseGap`（零厚折痕上下各补 `6pt`），当键盘弹出等导致空间收紧不满足双屏阈值时统一平滑回退为单列布局且不卸载重挂滚动、草稿或输入状态；同时空会话海报、长按菜单、会话地图与服务器连接页均已避让折痕），底距 `max(6pt, safeAreaBottom)`，圆角 `16pt`（`rounded-xl`），内边距 `top 12pt, right 12pt, bottom 8pt, left 16pt`；底色 `tokens.raised`（`94%` 不透明，**严禁施加任何模糊滤镜**）；阴影 `.mochyElevation(.elev1)`；外接键盘支持 `⌘Return` 发送、`⌘.` 停止运行、`Esc` 收起浮层。
  - 亮边与聚焦环：失焦时画 135° 亮边 `MochyRimStyle.raised`；输入框获焦时亮边隐去（`opacity: 0`），切换为整卡 `1pt` 内环 `tokens.mark` + `3pt` 外晕 `tokens.fill1`（不给内层输入控件再套第二圈聚焦环）。
  - 内部纵排结构（`gap: 8pt`）：
    1. **编辑分叉横幅**（进入编辑模式时展开于最顶）：左 `Pencil 13pt` + `正在编辑消息并创建新分支`（`12pt tokens.ink2`）+ 原文 1 行摘录，右 `X` 取消钮（`取消编辑`）；或原位气泡替换编辑框（带 `取消编辑 X` 与 `确认编辑 Check`）。
    2. 退回图片保留提示（`pendingRestoredImages > 0`）：`还有 N 张退回的图片已保留，发送当前内容后继续恢复。`（`12pt tokens.ink2`）。
    3. 图片/文件错误提示条（`ChatNotice`，`dangerSoft`/`dangerInk` 可关闭）。
    4. 待发送附件托盘 `ComposerImageTray`（见 `T-34`）。
    5. 多行输入区：透明底无内边框，`minHeight: 30pt`、`maxHeight: 160pt`（`lineLimit(1...8)` 内部滚动），字体 `14pt / 22pt`（`MochyFont.body`），文字 `tokens.ink`，占位符 `tokens.ink3`（按模型能力动态切换如 `输入消息` / `描述你想生成的图片`），采用原生多行 `TextField(..., axis: .vertical)`（普通与编辑态均保持原生换行回车行为，发送经发送钮或 `⌘Return` 触发）。
    6. 工具栏与主动作行（永远单行不折行，仅模型药丸可截断，见 `T-35`–`T-40`）。
- **API / SSE 与显示偏好绑定**：
  - 草稿按账号 + `composerKey`（分支 ID 或新会话草稿 key）持久化本地；新会话首条获 202 采纳时原地迁移草稿文字与在途上传附件至新分支键，不中断上传；发送成功清草稿；登出/删会话清草稿。
- **全量状态矩阵**：覆盖 `loading`（配置未就绪仅遮盖回答者药丸，输入框仍可提前打字留存）、`empty`、`default`、`streaming`（占位/提示保持可输入，发送自动入队）、`error`（发送被拒文字与附件不丢）、`disabled`（`sendDisabled` 时禁发送但可打字）、`light-clear`/`light-classic`/`dark`、`reducedMotion`（输入高度变化与聚焦环直接切换）、`reducedTransparency`（底色退回 `--raised-solid`）。
- **手势、弹簧与触觉**：聚焦环切换走 `MochyMotion.fade`；托盘/提示行显隐与高度增长走 `MochyMotion.layout`；硬件键盘按 `⌘.` 触发 `TactileEngine.modeToggle()` 并停止运行。

### `T-34` 待发送附件托盘 `ComposerImageTray`

- [x] **`T-34` 待发送附件托盘 `ComposerImageTray`** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/image/ComposerImageTray.vue`、`useComposerAttachments.ts`、`web/docs/behavior/composer.md` §3。
- **分类**：`WEB-PIXEL-PARITY`（托盘卡片尺寸、引用标识、序号重排与扇形上传进度是图生图与多图编排的关键交互）。
- **精确布局与视觉规则**：
  - 列表：横向排布 `gap: 8pt`（可横滑或自动换行），最多 4 张（`MAX_IMAGE_COUNT = 4`）。
  - 图片卡片：`64×64pt`（编辑态 `54×54pt`），圆角 `12pt`（编辑态 `8pt`），边框 `1pt tokens.lineStrong`（引用图混色 `tokens.accent` 52%），底色 `tokens.fill1`（引用图 `tokens.accentFill1`），阴影 `.mochyElevation(.thumb)`；图片 `.scaledToFill()` 铺满，上传中叠 `blur(radius: 4)`。
  - 文件卡片（Agent 模式非图附件）：`minWidth: 144pt, maxWidth: 220pt`, `height: 64pt`（编辑态 `54pt`），`padding: 0 24pt 0 12pt`，`gap: 8pt`，左侧 `18pt` `FileText`（文本/PDF/JSON）或 `File` 图标（`tokens.ink2`），右侧文件名（`12pt medium tokens.ink`）+ 体积（`11pt tabular-nums tokens.ink3`）。
  - 四角覆盖控件（触屏常显，无需 hover）：
    - 左上（`4pt, 4pt`，`count >= 2`）：序号标 `minWidth: 16pt, height: 16pt`，圆角 `4pt`，`mediaScrim` 底，`10pt / 600` 白字。
    - 左下（`4pt, 4pt`，引用图）：`16×16pt` 圆角 `4pt`，`tokens.accent` 底 + `tokens.onAccent` `Quote 12pt`。
    - 右上（`4pt, 4pt`）：移除钮 `16×16pt`（扩触控区），圆角 `12pt`，`mediaScrim` 底 + 白色 `X 12pt`（按下变 `tokens.danger`）。
    - 右下（`4pt, 4pt`，`count >= 2`）：重排双连胶囊（圆角 `4pt`，左右各 `14×16pt`，`ChevronLeft`/`ChevronRight 12pt`，按下变 `tokens.accent`）。
  - 上传状态覆盖层（铺满卡片，`mediaScrim` 暗底）：
    - 上传中：`24×24pt` 圆形表盘（`2pt` 描边、`2pt` 内缩，内部 `conic-gradient` 扇形填充当前百分比；未知进度 25% 扇区 `1.2s` 旋转）。
    - 失败（可重试）：居中 `RefreshCw 14pt` + `重试`（`11pt` 白色），点击按同一文件重试；原始报错显示在上方 `ChatNotice`。
- **API / SSE 与显示偏好绑定**：图片只上传拿到 `s3Key` 后随消息发 `{t:'image', key, mime}`；引用图带 `quotedRef` 不重复上传；上传中或有未解决失败附件时锁定发送按钮；切会话后失败附件与报错保留不丢。
- **全量状态矩阵**：覆盖 `loading/uploading`（模糊+扇形时钟）、`empty`（托盘折为 0）、`default`（就绪可预览/重排/移除）、`error`（保留原图+重试覆盖层）、`disabled`、`light-clear`/`light-classic`/`dark`、`reducedMotion`（禁时钟旋转与按钮淡显）、`reducedTransparency`（不透明覆盖底）。
- **手势、弹簧与触觉**：点图开灯箱、点重排/移除触发 `TactileEngine.branchSwitchTick()`、点重试触发 `TactileEngine.modeToggle()`；托盘进出走 `MochyMotion.layout`。

### `T-35` 凹槽滑动回答者药丸 `ComposerResponder`

- [x] **`T-35` 凹槽滑动回答者药丸 `ComposerResponder`** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/agent/ComposerResponder.vue`、`web/docs/behavior/composer.md` §4、`web/docs/design-system.md` §5（`.glass-thumb`）& §7。
- **分类**：`WEB-PIXEL-PARITY`（一颗可滑动的磨砂玻璃药丸整合 Agent/Chat 模式与回答者，下方永不放提示文字）。
- **精确布局与视觉规则**：
  - 外层凹槽（`.responder-track`）：胶囊形，`padding: top 2pt, right 24pt, bottom 2pt, left 2pt`，底色 `tokens.track`，内凹影 `.mochySunkTrack()`。
  - 凹槽两端暴露图标（`22×28pt` 胶囊钮，颜色 `tokens.ink3`，当前侧隐藏不可点、另一侧 `opacity: 1` 可直接点击切模式）：左 `AgentSymbol(14)`（提示 `切换为 Agent`，若目标模型不支持工具附 `（将自动切回兼容模型）`），右 `MochyConversationIcon(13)`（`切换为 Chat`）。
  - 磨砂玻璃滑块（`.responder-thumb-wrap.glass-thumb`）：高 `28pt`，Agent 位偏移 `0pt`，Chat 位偏移 `+22pt`（沿 `layout` 弹簧滑动，拖动中无过渡直跟手指，拖动超过 `14pt` 松手切换模式，未拖超过 `5pt` 轻点打开菜单）；内边距 `leading 4pt, trailing 6pt`，`gap: 6pt`，最大宽按实测 `composerWidth` 分档（`composerWidth <= 480pt` 时 `150pt`，`> 480pt` 时 `220pt`）。
    - 头像：`ModelAvatarView(size: .message)`（`20×20pt`）；无选中模型时为 `20×20pt` 圆形 `tokens.fill1` + 模式图标（`tokens.ink3`）。
    - 标签：`12pt / 500`, `tracking: 0.025em`，有模型 `tokens.inkSoft`，无模型 `tokens.ink2`（有可选模型未选写 `选择模型`，无可用模型或模型已下架写 `--`），**工具栏窄屏时唯一允许截断的控件，箭头永远留在药丸内**。
    - 未保存点：仅 `mode == .agent && modified` 显示 `5×5pt` 实心圆（`tokens.accent`）。
    - 箭头：`ChevronUp 14pt`（`tokens.ink3`，关闭态 `180°`）。
  - 模式切换过场盖层（`mode-transition-glass`）：拖动时 `opacity` 线性跟随 `dragProgress`，松手或点侧图标触发 `400ms` 玻璃闪烁 + 居中 `16pt` 目标模式图标 `0.7 → 1.0 (22%) → 1.2 (48%) → 3.8 (100%)` 锐/柔双层缩放爆散淡出（`reducedMotion` 退化为 `160ms` 纯淡出）。
  - 受阻毛玻璃盖层（`.responder-veil`，绝对铺满整颗药丸，**药丸下方永不加提示文字或常驻横幅**）：
    - `loading`：半透模糊底（`blur(3pt)`）+ 居中 `14pt` 旋转转圈（`tokens.ink2`），底层禁用不可点不可拖。
    - `failed`：叠 `tokens.dangerSoft` 淡红毛玻璃 + 居中 `RotateCcw 14pt`（`tokens.dangerInk`），点击仅重试失败的配置加载。
    - 盖层淡出瞬间即解除 `allowsHitTesting` 拦截，让用户立即可点可拖。
- **API / SSE 与显示偏好绑定**：
  - Chat 与已保存 Agent 预设彻底解耦（切入 Chat 仅带模型与思考至临时槽，不动预设覆盖也不清记住的预设 ID，不展示 `mode: "chat"` 预设；切回 Agent 恢复原预设及未保存覆盖，若目标模型不支持工具自动回退兼容模型并弹顶栏提示）。
  - 新会话沿用本机 `lastManualChatSelection`；打开已有分支优先读 `GET /api/branches/{id}/agent-selection` 并叠加本机未发送分支草稿（未发送切换绝不 `PUT` 服务端）。
- **全量状态矩阵**：覆盖 `loading`（毛玻璃转圈）、`empty`（`--` 或 `选择模型`）、`default`、`streaming`（允许预切换下次发送的回答者）、`error`（淡红毛玻璃重试）、`disabled`（盖层下禁用底层）、`light-clear`/`light-classic`/`dark`、`reducedMotion`（禁用 400ms 图标爆散与宽度弹簧）、`reducedTransparency`（盖层退回 90% 不透明、`glass-thumb` 退回 `--raised-solid`）。
- **手势、弹簧与触觉**：水平拖曳切模式与点按侧图标触发 `TactileEngine.modeToggle()`；轻点药丸开菜单同上；滑块位移与宽度变化走 `MochyMotion.layout`。

### `T-36` 回答者弹出菜单 `ComposerResponderMenu`（可拖动 `对话 | 画图` 药丸 & Agent 模型下钻）

- [x] **`T-36` 回答者弹出菜单 `ComposerResponderMenu`（可拖动 `对话 | 画图` 药丸 & Agent 模型下钻）** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/agent/ComposerResponderMenu.vue`、`web/docs/behavior/composer.md` §4。
- **分类**：`IOS-NATIVE-R1`（采用 iOS 26 悬浮 `.workspace-popover` 玻璃材质；内部双页、可拖分段药丸与下钻交互 100% `WEB-PIXEL-PARITY`）。
- **精确布局与视觉规则**：
  - 容器：悬浮于回答者药丸正上方 `12pt`（左对齐，窄屏自动钳位距屏边 `14pt`），`Compact` 宽 `256pt`（小屏自适应 `min(256, screenWidth - 28)`）、`Regular` 宽 **`340pt`**，圆角 `16pt`（`rounded-xl`），最大高 Chat 模式 `48%` 屏高 / Agent 模式 `65%` 屏高，`.workspace-popover` 玻璃 + 135° 亮边 + `.elev2`。
  - **Chat 模式视图**：
    - 当同时存在对话模型与画图模型时，顶部（`padding: 8pt 8pt 4pt`）显示凹槽分段药丸（`glass-seg-track`：`padding: 2pt`、`tokens.track` + 内凹影；内部 `50%` 宽 `.glass-thumb` 滑块支持**同向水平拖拽**超过 `min(20pt, 25%)` 或轻点切换）：
      - 左页签：`MessageSquare 12pt` + `对话` + 数量（`10pt tabular-nums`）
      - 右页签：`Image 12pt` + `画图` + 数量（`10pt tabular-nums`）
      - 视口记录本次打开观测到的最大高度作为 `minHeight`，切到较短列表时顶部药丸不动。
    - 列表区（`padding: 4pt`, `gap: 2pt`）：每行圆角 `8pt`, `padding: 6pt 12pt`，`ModelAvatarView(.message)` + 模型名（`12pt medium`，选中 `tokens.accentInk` + `tokens.accentFill1` 底 + 右侧 `Check 12pt`，未选 `tokens.ink`）。
  - **Agent 模式视图**：
    - **存在已保存预设（`instances.count > 1`）**：
      - 一级页（`Agent`）：滚动列表展示临时与各已保存预设（头像 + 名称 + `10pt tokens.ink3` 状态行，选中 `accentFill1`/`accentInk`）；列表下方以 `1pt tokens.edge` 固定底条 `使用模型`（右侧当前模型头像+名 + `ChevronRight 14pt`），点击向左滑入二级页（`translateX(24pt → 0)` `layout` 弹簧）。
      - 二级页（模型下钻）：顶栏左 `ArrowLeft 13pt` + 当前预设名（点击返回一级页，`translateX(-24pt → 0)`），右 `使用模型`；下方仅列出支持工具调用的 `agentModels`。
    - **尚无已保存预设**：顶栏 `使用模型` / `临时 Agent 使用`，下方提示 `还没有保存的 Agent。先用，合适了再保存。`（`10pt / 20pt tokens.ink3`），直接列出 `agentModels`。
  - **底部页脚**（`mx-2`, `border-t tokens.edge`, `py-1.5`）：
    - Agent 模式一级页（或纯临时态）：`Bookmark 14pt` + 动态文案（临时写 `保存为具名 Agent`，已修改写 `保存当前修改`，未修改写 `另存为新 Agent`）；当 `modified || isTemporary` 时增显 `RotateCcw 14pt` + `恢复默认配置` / `恢复已保存配置`（`tokens.ink2`）。
    - 所有模式末尾：`Settings 14pt` + `settingsLabel`（打开当前预设或模型对应设置页）。多条页脚按钮时左对齐于头像列，仅单条时居中。
- **API / SSE 与显示偏好绑定**：点击保存唤起 `SaveAgentDialog`；选择预设/模型即时更新 `ResponderStore` 与本机草稿，切换模型立刻刷新草稿路由预览。
- **全量状态矩阵**：覆盖 `loading`（由外层药丸盖层阻断打不开）、`empty`（无预设提示 / 无模型空表）、`default`、`streaming`（允许预选下一轮）、`error`、`disabled`、`light-clear`/`light-classic`/`dark`、`reducedMotion`（取消分页滑入与分段滑块过渡）、`reducedTransparency`（浮层退回 `--raised-solid`）。
- **手势、弹簧与触觉**：拖动/轻点 `对话 | 画图` 药丸与进入/返回模型下钻页触发 `TactileEngine.modeToggle()`；选中列表项触发 `TactileEngine.branchSwitchTick()`；弹层进出与子页滑移走 `MochyMotion.layout`。

### `T-37` 画图参数控件 `ImageParamsControl`

- [x] **`T-37` 画图参数控件 `ImageParamsControl`** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/image/ImageParamsControl.vue`、`web/src/shared/models/imageCapabilities.ts`。
- **分类**：`IOS-NATIVE-R1`（弹出面板采用 iOS 26 `.workspace-popover` 玻璃材质；三档响应式按钮、参数组与交互 100% `WEB-PIXEL-PARITY`）。
- **精确布局与视觉规则**：
  - 显示条件：仅当当前选中模型为画图模型且存在 `imageCapabilities` 时显示在思考按钮位（与 `ThinkingControl` 互斥打开）。
  - 触发按钮：高 `28pt` 胶囊（`padding: 0 8pt`, `gap: 4pt`），图标 `SlidersHorizontal 14pt`；常态底色 `tokens.fill1`、文字 `tokens.ink2`；已设任一非自动参数时切换为 `tokens.accentFill1` + `tokens.accentInk`。
    - 三档窄屏自适应：宽屏显 `summaryText || "画图参数"`（`maxWidth: 168pt`）；`<608pt`（标准手机）仅设 1 项显该项、多项显 `N 项`（`maxWidth: 96pt`）；`<360pt` 极窄屏收为 `28×28pt` 纯图标圆钮，已激活时右上角点亮 `6×6pt` `tokens.accent` 圆点。
  - 弹出浮层（`Compact` 宽 `280pt`，最大宽 `screenWidth - 28pt`；`Regular` 宽 **`360pt`**；居中浮于按钮上方 `12pt`，圆角 `12pt`，`padding: 12pt`，`.workspace-popover` 材质）：
    - 顶栏：左标题 `画图参数`（`12pt medium tokens.ink`）+ 副标题模型名（`11pt tokens.ink3`）；右 `28×28pt` 圆形重置钮（`RotateCcw 14pt`，全自动时禁用 `opacity: 0.35`）。
    - 参数单选组（仅展示模型支持的组，纵排 `gap: 12pt`，最大高 `50%` 屏高可滚）：`比例`（`aspect_ratio`）、`分辨率`（`resolution`）、`数量`（`n`，显示 `1 张`..`max 张`）、`画质`（`quality`）、`背景`（`background`，按中文标签映射）。
    - 每组头部 `11pt tokens.ink3`，下方流式换行胶囊（`gap: 4pt`，圆角 `8pt`，`padding: 4pt 8pt`，`12pt`）：首项恒为 `自动`，选中态 `tokens.accentFill1` + `tokens.accentInk` `500` 字重，未选 `tokens.fill1` + `tokens.inkSoft`。
- **API / SSE 与显示偏好绑定**：绑定 `ResponderStore.currentImageParams`，随发送请求下发给画图模型；切换模式或模型自动关闭浮层。
- **全量状态矩阵**：覆盖 `empty`（不支持任何参数不显示）、`default`（全自动）、`active`（高亮激活态）、`disabled`（配置未就绪 fieldset 禁用）、`light-clear`/`light-classic`/`dark`、`reducedMotion`（开关无动画）、`reducedTransparency`（浮层退回 `--raised-solid`）。
- **手势、弹簧与触觉**：点选参数项与重置触发 `TactileEngine.branchSwitchTick()`；开合浮层走 `MochyMotion.pop` + `fade`。

### `T-38` 思考火花尾迹引擎 `ThinkingSparksView`

- [x] **`T-38` 思考火花尾迹引擎 `ThinkingSparksView`** — 已 100% 像素级实现

- **现状审计**：`ios/App/Features/Chat/Composer/ThinkingSparksView.swift` 已 100% 像素级实现：`Canvas` + `TimelineView(.animation(paused: ...))` 模拟最多 `24` 枚白色径向渐变粒子（`stops: 1.0@0, 0.9@0.30, 0.25@0.45, 0@1.0`），粒子数 `6..24` 与向左飘速 `60..180 pt/s` 随滑块位置 `place` 线性增强，`fadeIn: 0.15s`，开启 `reduceMotion` 时完全零渲染，`allowsHitTesting(false)`。
- **Web 参考**：`web/src/components/chat/agent/ThinkingSparks.vue`、`sparkField.ts`。
- **分类**：`WEB-PIXEL-PARITY`（思考强度滑块的拟物能量视觉反馈）。
- **精确布局与视觉规则**：铺满滑块蓝色/极光紫填充轨道内部（高 `28pt` 随填充胶囊裁切），从拇指中心 `origin = 14 + place * (width - 28)` 向左发射。
- **API / SSE 与显示偏好绑定**：仅在 `isSupported && !isAuto && !isOff` 时 `active == true`；关闭后现有粒子飘尽即自动暂停 `TimelineView` 零耗电。
- **全量状态矩阵**：覆盖 `default/active`（动态火花）、`off/auto/disabled`（停止发射并自然消散后暂停渲染）、全主题（纯白径向微粒叠于蓝/紫轨）、`reducedMotion`（彻底不挂载）、`reducedTransparency`（不受影响）。
- **手势、弹簧与触觉**：纯视觉装饰，无手势与触觉。

### `T-39` 思考档位按钮与拉杆浮层 `ThinkingControl`

- [x] **`T-39` 思考档位按钮与拉杆浮层 `ThinkingControl`** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/agent/ThinkingControl.vue`、`web/src/features/agent/thinking.ts`、`web/docs/behavior/composer.md` §4「思考档位控件只画当前模型自己的档」。
- **分类**：`IOS-NATIVE-R1`（弹出卡片采用 iOS 26 `.workspace-popover` 浮层材质，几何与交互规则 100% `WEB-PIXEL-PARITY`）。
- **精确布局与视觉规则**：
  - 触发钮：`28×28pt` 圆形（触控区 `40×40pt`），内嵌 `MochyThinkingBulbIcon(size: 16)`：
    - 关闭/不支持：`LightbulbOff`（无档位用 `Lightbulb`），前景 `tokens.ink2`，底色 `tokens.fill1`；
    - 思考中/自动：`Lightbulb` 或 `LightbulbAuto`，前景 `tokens.thinkingInk`，底色 `tokens.thinking` 12%；
    - 模型最高档（`place == 1`）：前景 `tokens.thinkingUltraInk`，底色 `tokens.thinkingUltraMid` 14%。
  - 浮层卡片：`Compact` 宽 `256pt`（最大 `screenWidth - 28pt`）、`Regular` 宽 **`340pt`**，圆角 `12pt`，`padding: 12pt`，居中浮于灯泡上方 `12pt`（左右距屏边至少 `14pt`），`.workspace-popover` 材质（设置页内联版用平铺 `tokens.fill1` 无描边）。
  - 3 列顶栏（`28pt | 1fr | 28pt`, `mb-3` `12pt`）：
    - 左：`28×28pt` 圆形自动思考开关按钮（激活 `isAuto` 时底色 `tokens.thinking` 14%），在 `auto` 与拇指所停档位间切换。
    - 中：主标题等宽字 `14pt medium`（实际发出的档位词或 `auto`；最高档用 `thinkingInk → thinkingUltraInk` 水平渐变字）；副标题 `11pt tokens.ink2` 单行截断（刚拉到 `max` 时展示 2.4s `使用额度消耗更快`，`auto` 时写 `由 <模型名> 自行决定`，其余写模型名或 `--`）。
    - 右：`28×28pt` 圆形重置钮（`RotateCcw 14pt`，已处默认档 `high` 或最近档时禁用 `opacity: 0.35`）。
  - `28pt` 凹槽滑块（**下方不另加文字行**）：
    - 等距排布当前模型自己的档位点（`4×4pt` 圆点 `ink3` 45%，最强在最右），不按模型名硬编码分支。
    - 填充条：左侧起点宽 `28 + place * (width - 28)`，天蓝 `tokens.thinking`，最高档淡入整轨宽度极光紫渐变（`thinkingUltraFrom → Mid(70%) → To`），内嵌 `ThinkingSparksView`；`off` 态 `opacity: 0`；`auto` 态 `opacity: 0.18`（拇指停原位变暗至 `0.55`）。
    - 拇指：`24×24pt` 纯白圆球，`0.5pt tokens.line` + `.contact` 阴影，位置沿 `MochyMotion.pop` 吸附。
    - 不支持思考的模型（inline 模式）：轨道 `opacity: 0.45` 降饱和，下方显示 `当前模型不支持调整思考`（`11pt tokens.ink2`）。
- **API / SSE 与显示偏好绑定**：档位梯来自模型目录 `ladderOf`（自定义梯优先于官方梯），与渠道无关；历史存值模型不具备时静默映射最近档不弹窗提示；在轨道拖动/点击任一档位自动退出 `auto`。
- **全量状态矩阵**：覆盖 `empty/unsupported`、`default`（默认 `high` 或最近档）、`auto`、`off`、`top/max`（极光紫+额度提示）、`disabled`、`light-clear`/`light-classic`/`dark`（`--thinking*` 恒为天蓝/极光紫不随 9 预设色相变）、`reducedMotion`（禁 `pop` 滑移与火花）、`reducedTransparency`（浮层退回 `--raised-solid`）。
- **手势、弹簧与触觉**：拖动或轻点轨道每一档吸附触发 `TactileEngine.thinkingDetent()`；切自动/重置同上；拇指与填充走 `MochyMotion.pop`。

### `T-40` 原生多源上传（拍照/相册/文件）与形态变换 `Send / Stop / Continue` 主按钮

- [x] **`T-40` 原生多源上传（拍照/相册/文件）与形态变换 `Send / Stop / Continue` 主按钮** — 已实现并合入 `feat/ios-app-v1`

- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/ChatInput.vue`、`web/src/components/chat/AgentChatCard.vue`（`composerImage`）、`web/docs/behavior/composer.md` §2–§3、`web/docs/behavior/runs.md` §2–§3。
- **分类**：`IOS-NATIVE-R2`（原生相机、`PhotosPicker`、`UIDocumentPickerViewController` 与发送保键盘属于 iOS 硬件/OS 原生能力；格式校验、直传回退策略、按钮形态与色值 100% `WEB-PIXEL-PARITY`）。
- **精确布局与视觉规则**：
  - **附件上传触发钮**（工具栏内，回答者药丸与思考/画图参数钮之后）：
    - `28×28pt` 圆角 `8pt`（触控区扩至 `40×40pt`），图标 `ImagePlus 16pt`（`tokens.ink2`），常态 `tokens.fill1`；满 4 张或当前模型 `maxImages == 0` 且非 Agent 任意文件、或运行中时禁用（透明底、`opacity: 0.4`）。
    - 点击呈现来源动作菜单：Chat 模式提供 `照片图库`（`PhotosPicker` 过滤图片）、`拍照`（`UIImagePickerController.sourceType = .camera`）；Agent 模式追加 `选取文件`（`UIDocumentPickerViewController`，任意文件）。
    - 校验与上传：非 Agent 模式仅收 `PNG / JPEG / WebP / GIF`（先看 MIME 去参数转小写，无 MIME 看扩展名），拒收即时在 `ChatNotice` 显示 `只支持 PNG、JPEG、WebP、GIF 图片`；原图直传预签名 PUT（不压缩，12s 无首字节或连续 25s 无新增字节停滞时中止并仅回退一次 multipart 代理；120s 确认超时；用户取消或 4xx 明确拒绝直接停）。
  - **形态变换主动作按钮**（工具栏最右端，视觉 `32×32pt` 圆角 `8pt`，外扩触控热区 `44×44pt`，3 态互斥）：
    1. **停止态**（`canStop && !hasContent`）：底色 `tokens.danger`，居中 `11×11pt` 圆角 `2.5pt` 实心方块（`tokens.onDanger`）；请求停止中禁用 `opacity: 0.6`（不重发取消）。
    2. **继续态**（`!canStop && canContinue && !hasContent`）：底色 `tokens.ok`，居中 `Play 14pt`（`tokens.onOk`）；仅在整树空闲、末条可见消息非完整纯文字助手回复且输入框为空时出现；硬件键盘空框按 Enter **不触发**继续。
    3. **发送 / 排队态**（其余所有情况，含编辑态 `Check 16pt`）：
       - 启用条件：`(requireText ? hasText : hasContent) && !sendDisabled && !hasAttachmentErrors && !isUploadingAny`。
       - 启用样式：底色 `tokens.accent`（按下 `tokens.accentHover`），居中 `MochySendIcon(size: 16)`（Phosphor `paper-plane-tilt`，前景色 `tokens.onAccent`）；运行中发送无障碍标签切换为 `加入队列`。
       - 禁用样式：底色 `tokens.fill2`，图标 `tokens.ink3`。
    - **点击发送保持键盘开启**：点击发送按钮后必须保持输入框焦点（`isFieldFocused = true`），**绝不收起软键盘**，消除发送瞬间的视口跳动重排。
- **API / SSE 与显示偏好绑定**：
  - 上传：`POST /api/files/presign-upload` → 无凭据 `PUT` → `POST /api/files/commit`，停滞回退 `POST /api/files/upload`。
  - 发送：`POST /api/branches`（新树）/ `POST /api/branches/{id}/runs`（普通发送）/ `POST /api/branches/{id}/inbox`（运行中排队）；继续发 `{continue: true, messages: []}`；停止按分支或 `runId` 取消。
- **全量状态矩阵**：覆盖 `loading/uploading`（发送钮灰底禁用直到全部附件就绪）、`empty`（发送钮灰底禁用；若 `canStop` 显红停；若 `canContinue` 显绿续）、`default`、`streaming`（空框红停，打字/加图立刻变强调色排队发送钮）、`error`（上传失败禁发且保留附件可重试）、`disabled`、`light-clear`/`light-classic`/`dark`、`reducedMotion`（按钮形态切变直接切换无缩放）、`reducedTransparency`（纯色实底无影响）。
- **手势、弹簧与触觉**：
  - 点击发送 / 排队 / 继续：触发 `TactileEngine.sendLanding()` + `AmbientSoundEngine.playSendPop()`，同时保持键盘开启。
  - 点击停止：触发 `TactileEngine.modeToggle()`。
  - 按钮形态切换走 `MochyMotion.fade`。
