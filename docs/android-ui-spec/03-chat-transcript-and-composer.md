# Mochy Android 15/16+ UI/UX 分册执行规格 03：对话消息流、工具卡、媒体与底部输入区

> 本分册是 `docs/android-ui-spec.md` 总纲下的 **03 号执行规格书**，定义 Android 15/16+（API 35/36）纯原生客户端（Kotlin 2.1+ & Jetpack Compose）聊天详情页的完整主干：空会话首屏、消息流 Chrome 与计划章节 HUD、零描边 IM 气泡与思考/流式恢复/Markdown 渲染、全量 28 类友好工具卡与文件 Diff 合并组、提问卡与挂载审批门、对话图片与全屏灯箱、运行故障/收件箱排队/草稿交接/黏底滚动物理、400ms 长按 `MessageMenu` 与不透明 `ToolSourcePane`、以及底部浮动 Dock 与一体化 `.workspace-raised` 输入区。

---

## 0. 规范口径、硬性红线与 `.kt` 文件切分契约

### 0.1 分类标签与审计口径

- **`WEB-PIXEL-PARITY`（默认强制基线）**：所有容器层级、几何尺寸（`dp`）、字号/行高/字重阶梯（`MochyTypography`）、四档中性墨色（`ink` / `inkSoft` / `ink2` / `ink3`）、OKLCH 派生表面与状态涂色、圆角网格、零描边/135° 高光切边规则、图标语义、中文文案、AG-UI 1.0 流式恢复状态机与全部边界状态，必须与线上 `web/` 保持 1:1 像素级与行为级一致。
  - **严禁**引入 Material 3 `Card`、`ElevatedCard`、`ListItem`、`Switch`、`Slider`、`DropdownMenu`、`ModalBottomSheet` 默认紫/灰调色板、Material `Icons.*`、Roboto 字体或 Material 水波纹色块。
  - **严禁**在 `com.mochy.android.designsystem` 之外手写 `Color(0x...)`、`.sp`、`MaterialTheme` 或 `androidx.compose.material*`（由 `android/scripts/guard/ratchet.sh` 的 `raw_tokens = 0` 硬门禁拦截）。
  - **严禁**在中性文字上叠加 `.alpha(...)` 调淡（仅空屏装饰水印 `tokens.watermark` 6% alpha、禁用态与只读未选中项例外）。
  - **严禁**给静止态消息气泡绘制可见描边（静止边框恒为透明，仅靠 `tokens.bubbleUser` / `tokens.bubbleAssistant` 与 `mochyElevation(MochyElevationLevel.Bubble)` 区分层级），**严禁**给 `.workspace-raised` 输入框外壳施加模糊滤镜（防止截断上方弹出浮层的背景采样）。
- **`ANDROID-NATIVE-R1`（Android 15/16 悬浮磨砂铬层与预测式返回特化）**：仅允许在悬浮玻璃壳层（`BackToBottomButton` 34dp 旋转水滴钮、`MessageMenu` 水平操作条与独立箭头、`ComposerResponderMenu`、`ThinkingControl`、`ImageParamsControl`、`ComposerEnvironmentMenu`）接入 `MochyGlassModifiers`（RenderEffect 实时背景模糊 + 135° `MochySpecularRim` + 降透明实底回退），并在 Layer-3 全屏面板（`ToolSourcePane`、`ImageLightboxOverlay`、内联文本选区/浮层）接入 Android 15/16 `PredictiveBackHandler` 跟手预测式返回。
- **`ANDROID-NATIVE-R2`（Web 无法实现的硬件与 OS 原生能力）**：
  - `TactileEngine`（`VibrationEffect` 语义触感）与 `AmbientSoundEngine`（内存实时合成 PCM、`AudioAttributes.USAGE_ASSISTANCE_SONIFICATION` 零抢占音频焦点）。
  - 原生媒体与文档桥接：Android Photo Picker（`PickMultipleVisualMedia`）、系统相机（`TakePicture`）、SAF 文档选择器（`OpenMultipleDocuments`）、`MediaStore.Images.Media` 免权限相册保存与 `Intent.ACTION_SEND` 原生分享面板。
  - `WindowInsetsAnimationCompat` 跟手下滑交互式收起软键盘（IME）、空会话海报与水印钉死全屏高度零跳动、以及**点击发送按钮强制保持 `FocusRequester` 焦点不断开软键盘**。
- **核查框口径**：本分册共 **41** 个独立功能规格项（`T-01` ~ `T-41`），初始统一为 `- [ ]`，实现并通过单测、Compose UI 测试及门禁后逐项勾选。

### 0.2 全局 11 态矩阵基线

本分册每项规格的 11 态矩阵均继承以下全局基准，条目内仅声明其特定行为：
1. **`loading`**：骨架、局部细环或毛玻璃遮罩，禁止阻塞全屏会话阅读。
2. **`empty`**：零高度折叠或专属空态海报，不残留空边框或空内边距。
3. **`default`**：历史加载/静止态，直接渲染终态，**绝不重播入场动画**。
4. **`streaming` / `active`**：遵循 `DisplaySequencer` 步骤排队、临界阻尼打字机与 `MochyMotion` 四档弹簧。
5. **`error`**：保留已产出正文/工具输入与失败附件，错误就近落入 `RunTroubleRow`、`ToolCallFailureBar` 或 `ChatNotice`。
6. **`disabled`**：交互锁定且 `alpha = 0.4f`（玻璃宿主仅调淡内部子元素，禁止降低玻璃壳自身不透明度导致透底）。
7. **`light-clear`（浅色清透，默认）**：画布 `L = 0.948` 叠暖白→冷白 `40%..100%` 彩度衰减三束窗光。
8. **`light-classic`（浅色经典）**：窗口彩度增益恒为 `1.0`（`graphite` 为 `0`），气泡目标明度与阴影不变。
9. **`dark`（深色）**：纯明度分层（`canvas 0.158` → `plate 0.215@0.72` → `surface 0.246` → `raised 0.294@0.94`），气泡内启用 `withPromotedQuietInk()` 将 `ink3` 自动提档至 `ink2`（对比度 `>= 5.5:1`）。
10. **`reducedMotion`**：读取系统 `Settings.Global.ANIMATOR_DURATION_SCALE == 0f`；关闭缩放、位移、弹跳、火花粒子与翻牌，直接落定终态；运行呼吸光定格 `alpha = 0.6f`，流式光标常亮不闪烁。
11. **`reducedTransparency`**：关闭全部背景模糊与三束窗光；窗格与 `.text-glass` 退回 `tokens.plateSolid`，输入框、浮层、胶囊与滑块退回 `tokens.raisedSolid`（激活态 `tokens.islandActiveSolid`）。

### 0.3 五层代码归属与 `.kt` 文件切分总表（硬约束：`<= 400` 行/文件，`<= 25` 文件/目录）

所有源码严格落位在 `android/app/src/main/java/com/mochy/android/` 下，`features.chat` 禁止导入任何其他 `features.*`（`allowedFeatureEdges = emptySet()`），跨特性共享面板统一置于 `shared.*`：

| 层级与包路径 | 目标 `.kt` 文件清单（每目录文件数 `<= 16`，单文件行数上限 `<= 400`） | 覆盖规格项 |
| --- | --- | --- |
| **L0 `domain.chat`** | `ChatModels.kt`, `BranchModels.kt`, `AGUIEvent.kt`, `AGUIEventCodec.kt`, `AGUIStreamReducer.kt`, `AGUIStreamCustomHandler.kt`, `AGUIStreamToolReducer.kt`, `ConversationLabelRules.kt`, `InboxModels.kt`, `MochyToolNameCatalog.kt`, `MochyToolDescriptorFormatters.kt`, `ToolFileGroupCoalescer.kt`（与地图/受理模型共 17 文件） | `T-03`, `T-06`~`T-08`, `T-12`, `T-17`, `T-18`, `T-26` |
| **L1 `transport.api` & `transport.local`** | `ChatBranchClient.kt`（2 步受理、AG-UI 1.0 `?profile=3&remnant=1` SSE 续流、收件箱、提问心跳/作答、切渠道、附件续签/代理读取）, `LastConversationCache.kt`, `DraftPersistence.kt` | `T-12`, `T-20`~`T-22`, `T-25`~`T-28`, `T-33`, `T-40`, `T-41` |
| **L2 `stores`** | `ChatSessionStore.kt`, `DraftStore.kt`, `AgentCatalogStore.kt`（零 Store 间互相引用，客户端字段全部 `private`） | `T-01`~`T-41` 状态源 |
| **L2.5 `shared.markdown`** | `MochyMarkdownText.kt`, `MochyMarkdownParser.kt`, `MarkdownAstModels.kt`, `MarkdownInlineParser.kt`, `MarkdownInlineSpans.kt`, `MarkdownTableBlock.kt`, `MochyCodeBlockWell.kt`, `UnifiedDiffHighlighter.kt`, `UnifiedDiffView.kt`（9 文件） | `T-09`, `T-11`, `T-17` |
| **L2.5 `shared.media`** | `AttachmentPickers.kt`, `AttachmentContentResolver.kt`, `MediaShareSaver.kt`, `ImageBitmapDecoder.kt`, `ImageLightboxOverlay.kt`, `LightboxZoomablePage.kt`, `PastedImageCache.kt`（7 文件） | `T-24`, `T-34`, `T-41` |
| **L2.5 `shared.workspace`** | `ToolSourcePane.kt`（与 `FilePreviewPane.kt`、`PdfPageViewer.kt` 等共处 `shared.workspace`，共 7 文件） | `T-31` |
| **L3 `features.chat`** | `ChatScreen.kt`, `ChatScreenHelpers.kt`, `ChatScreenHostActions.kt`, `ChatScreenOverlays.kt`, `ChatScreenSlots.kt`, `ChatForkDialog.kt`, `ChatForkHelpers.kt`, `ChatTabletopLayout.kt`（8 文件） | `T-01`, `T-02`, `T-12`, `T-28`~`T-30` |
| **L3 `features.chat.transcript`** | `ChatTranscriptList.kt`, `EmptyChatPoster.kt`, `BackToBottomButton.kt`, `MessageBubbleRow.kt`, `MessageBubbleChrome.kt`（署名/分支切换/长按下沉）, `MessageMenuOverlay.kt`, `TranscriptAuxRows.kt`（时间/压缩/被替代/系统提示）, `TranscriptProjection.kt`, `TranscriptContinuityHelpers.kt`, `TranscriptOverlayState.kt`, `TranscriptScrollBehavior.kt`, `TranscriptScrollMath.kt`, `TodoChapterRow.kt`, `ThinkingBlock.kt`, `StreamCursorOverlay.kt`（含 `StallPillRow`）, `RunTroubleRow.kt`, `ChannelPickerPopup.kt`（17 文件） | `T-01`~`T-14`, `T-25`~`T-30` |
| **L3 `features.chat.tools`** | `FriendlyToolCard.kt`, `FriendlyToolDetails.kt`, `ToolCardPrimitives.kt`（含 `ToolCallFailureBar`、`ToolCallFlipCount`）, `ToolCallFileGroupCard.kt`, `ToolFileGroupHelpers.kt`, `AskUserCard.kt`, `GateApprovalCard.kt`（7 文件；`BackgroundLayersIcon.kt` 归 `designsystem.icons`） | `T-15`~`T-21` |
| **L3 `features.chat.media`** | `ChatImagesGroup.kt`, `ChatImageTile.kt`, `ChatImageGeometry.kt`（3 文件；文件附件行归 `features/chat/transcript/MessageBubbleRow.kt`） | `T-22`, `T-23` |
| **L3 `features.chat.composer`** | `ComposerBar.kt`, `ComposerDockStatusRow.kt`（含 `ContextFootnoteIndicator` + `RunActivityIndicator`）, `ComposerAttachmentStrip.kt`, `ComposerAttachmentCards.kt`, `ComposerAttachMenuSheet.kt`, `ComposerToolbarRow.kt`, `ComposerToolbarControls.kt`, `ComposerResponderMenu.kt`, `ComposerResponderRows.kt`, `ThinkingControlPopup.kt`, `ThinkingLadderTrack.kt`, `ImageParamsSheet.kt`, `ComposerEnvironmentControl.kt`, `ComposerEnvironmentRows.kt`, `QueuedTurnsStrip.kt`, `ComposerOverlayHost.kt`, `ComposerInputHelpers.kt`, `ComposerStateHelpers.kt`（18 文件；`SaveAgentDialog.kt` 归 `features.chat.panel`） | `T-32`~`T-41` |

---

## §1 空会话首屏（Empty Screen）

### `T-01` 抗 IME 跳动空会话问候海报 `EmptyChatPoster` 与历史加载过渡

- [x] **`T-01` 抗 IME 跳动空会话问候海报 `EmptyChatPoster` 与历史加载过渡**
- **Web 基线**：`web/src/components/chat/emptyScreen/EmptyGreeting.vue`、`AgentChatCard.vue`（`#empty-state`）、`web/docs/behavior/composer.md` §2「空会话的问候和水印不随键盘移动」、`web/docs/motion.md` §4「空会话开始对话」。
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R2-08`（钉死无键盘全屏几何，杜绝 Android 软键盘升降引发问候语位移）。
- **目标文件**：`features/chat/transcript/EmptyChatPoster.kt`
- **精确布局与视觉令牌**：
  - **容器与抗 IME 几何**：作为绝对叠层置于 `ChatScreen` Layer 1 之上（不进 `LazyColumn` 文档流，使首条用户气泡与 `DraftRouteHintRow` 从顶栏净空下沿起排），不可命中触控（不挂 `pointerInput`）。布局高度必须取**扣除系统状态栏/导航栏但忽略 `WindowInsets.ime` 的固定全屏视口高 `H_full`**，软键盘弹起时输入框随 `WindowInsets.ime` 上推停在问候语下方，问候语每一帧保持 `0px` 位移。
  - **垂直锚定**：顶边起点 `topBound = headerClear + 24.dp`（沉浸态 `statusBarTop + 52.dp + 24.dp`），底边终点 `bottomBound = H_full / 3f + headerClear + 24.dp`，文字块在该区间内垂直居中（屏高不足时贴 `topBound` 自然向下，不溢出）。
  - **水平内边距**：`COMPACT` 极窄外屏（`<360.dp`）为 `16.dp`；常规 `COMPACT` 为 `24.dp`；`REGULAR_MEDIUM` 为 `32.dp`；`REGULAR_EXPANDED` 按 `max(0.dp, (paneWidth - 1488.dp) / 2f) + 40.dp` 计算，并由 `AdaptiveLayoutMetrics.resolveVerticalHingeAvoidancePadding` 自动避让垂直分隔铰链。
  - **字号与色阶**：
    - 主标题：`MochyTypography.displayPoster(paneWidth)`（`Plus Jakarta Sans` + 系统 `Noto Sans CJK SC`，字重 `500` Medium，字号在 `390.dp -> 32sp` 与 `690.dp -> 44sp` 之间线性插值并两端钳位，行高恒为 `fontSize + 8sp`），颜色 `tokens.ink`。
    - 副标题：顶距 `12.dp`，`MochyTypography.headingRegular`（`16sp / 24sp / 400`），颜色 `tokens.ink2`。
  - **精确中文文案**（实时绑定 `AgentCatalogStore.mode`）：
    - `WorkMode.Agent`：主标题 `有什么想完成的？`；副标题 `直接开始，需要时再调整能力。`
    - `WorkMode.Chat`：主标题 `和当前模型聊聊`；副标题 `只对话，不调用工具。`
    - 历史加载态（`messages.isEmpty() && isLoadingHistory`）：隐藏问候语与水印，全屏居中渲染 `24.dp` 旋转圆弧（`tokens.ink3`，`1.75.dp` 线宽，`semantics { contentDescription = "正在加载会话历史" }`）。
- **状态机与动效曲线**：
  - 首条消息上屏当帧（非等下一帧重组后），问候海报立即启动 `MochyMotion.fade`（`response = 160ms, damping = 1.0f`，沉降 `236ms`）原地 `alpha 1f -> 0f` 淡出，避免首条气泡压在尚未变淡的大字标题上。
  - `reducedMotion` 下首条消息上屏直接卸载，无淡出过渡。

### `T-02` `-12°` 倾斜巨型模式水印 `MochyEmptyWatermark`

- [x] **`T-02` `-12°` 倾斜巨型模式水印 `MochyEmptyWatermark`**
- **Web 基线**：`web/src/components/chat/emptyScreen/EmptyWatermark.vue`、`web/docs/design-system.md` §1（`--watermark`）。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`designsystem/symbols/MochyEmptyWatermark.kt`（被 `features/chat/transcript/EmptyChatPoster.kt` 调用）
- **精确布局与视觉令牌**：
  - **图层位置**：位于消息滚动区 `24.dp` 底部渐隐遮罩**之外**、Layer 2 `ChatBottomDock` **之下**（防止被滚动溶出 mask 提前切淡，而是自然穿入 `.workspace-raised` 输入框背后）；同样忽略 `WindowInsets.ime`，软键盘升起时原地不动并被键盘自然盖住；外层父容器 `Modifier.clipToBounds()` 裁掉右缘出血。
  - **图形与描边缩放**：`mode == WorkMode.Agent` 绘制 `AgentSymbol(state = AgentVisualState.Rest, strokeScale = 0.45f)`；`mode == WorkMode.Chat` 绘制 `MochyConversationIcon(filled = false, strokeScale = 0.45f)`（等效 `24×24` 视口下 `strokeWidth = 0.65`）。
  - **几何尺寸与坐标**：正方形边长 `markSize = min(max(230.dp, min(340.dp, paneWidth * 0.5f)), H_full * 0.4f)`；右缘向屏外出血 `28.dp`（`COMPACT` 档）或对齐 `784.dp` 阅读列外侧 `max(0.dp, (paneWidth - 784.dp) / 2f) - 36.dp`（`REGULAR` 档）；底缘距底 `restingComposerHeight - 40.dp - markSize / 10f`；围绕中心逆时针旋转 `-12f` 度（`graphicsLayer { rotationZ = -12f }`）。
  - **颜色与无障碍**：`tokens.watermark`（`tokens.ink` 叠 `0.06f` alpha，全站唯一带 alpha 的中性墨色）；`clearAndSetSemantics {}` 对 TalkBack 完全隐藏；高对比度模式（系统高对比文字开启）下隐藏水印。

---

## §2 消息流 Chrome 与特殊行（Transcript Chrome & Plan HUD）

### `T-03` 居中时间分隔行 `MessageTimeSeparator`

- [x] **`T-03` 居中时间分隔行 `MessageTimeSeparator`**
- **Web 基线**：`web/src/components/chat/MessageTimeSeparator.vue`、`messageTimeSeparator.ts`、`conversationLabels.ts`、`web/docs/behavior/chat-labels.md`。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`domain/chat/ConversationLabelRules.kt` + `features/chat/transcript/TranscriptAuxRows.kt`, `TranscriptProjection.kt`
- **精确布局与视觉令牌**：
  - 全宽水平居中 `Box(Modifier.fillMaxWidth().padding(vertical = 8.dp))`，无左右装饰横线，文本不可选中。
  - 字体：`MochyTypography.metaMono`（`11sp / 16sp / 400`，`fontFeatureSettings = "tnum"` 等宽数字），颜色 `tokens.ink3`。
  - 本机时区（`ZoneId.systemDefault()`）格式化规则：
    - 当天：`HH:mm`（如 `14:05`）
    - 同年跨日：`M月d日 HH:mm`（如 `5月8日 09:30`）
    - 跨自然年：`yyyy年M月d日 HH:mm`（如 `2025年12月31日 23:59`）
  - **触发不变量**（在 `mergeToolCalls` 合并工具前独立于发言者署名计算）：首条实质内容、跨自然日、或距前一条最后实质内容时间戳（`extra._content_end_at` / `_content_start_at`，回退 `created_at`）**严格大于 300 秒（`> 300_000ms`）**。一旦上屏即锁定，不被前一条气泡迟到的元数据抹除；等待占位气泡无时间戳。
- **偏好与动效绑定**：`PreferencesStore.hideTimestamp == true` 时全局隐藏；实时发送首帧同时产生时间分隔与三点交接气泡时，时间分隔高度从 `0.dp -> naturalHeight` 走 `MochyMotion.layout` 展开并淡入，平滑下推气泡而不切断三点原地展开（历史加载直接静态渲染）。

### `T-04` 上下文压缩分隔线 `CompactionDividerRow` 与 `2600ms` `CompactSymbol`

- [x] **`T-04` 上下文压缩分隔线 `CompactionDividerRow` 与 `2600ms` `CompactSymbol`**
- **Web 基线**：`web/src/components/chat/compaction/CompactionDivider.vue`、`compactionDividerMotion.ts`、`CompactSymbol.vue`、`compactSymbolMotion.ts`、`web/docs/motion.md` §4「历史里的标记」「吃力的减速」。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`designsystem/symbols/CompactSymbol.kt` + `CompactSymbolMotion.kt` + `features/chat/transcript/TranscriptAuxRows.kt`
- **精确布局与视觉令牌**：
  - 外层：`Column(Modifier.fillMaxWidth().padding(bottom = 24.dp), horizontalAlignment = Alignment.CenterHorizontally)`。
  - 分隔主行：`Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp))`：
    - 两侧渐隐细线：`height = 1.dp, weight(1f)`，左线 `Brush.horizontalGradient(listOf(tokens.line.copy(alpha = 0f), tokens.line))`（右端为缩放原点），右线 `Brush.horizontalGradient(listOf(tokens.line, tokens.line.copy(alpha = 0f)))`（左端为缩放原点），**严禁使用 `Color.Transparent`（透明黑）插值**防止浅色画布中段发灰。
    - **`CompactSymbol` 动画规格**：`24×24` 视口渲染为 `13.dp`，包含两侧括号框与内部 4 条水平轨道（初始 `0.7` 截断）；`working == true` 时按 **`2600ms` 周期**执行 Fritsch-Carlson 单调三次样条（速度处处连续、吃力减速但速度不归零）折叠循环；停止时平滑缓回静止态。
    - 中央标签 3 态：
      1. `Compacting`（压缩进行中）：`CompactSymbol(13.dp, working = true)` + `4.dp` + `正在压缩中`（`12sp/20sp` `tokens.ink3`，整行柔和呼吸脉冲）。
      2. `CompletedExpandable`（已完成且含 `compactionSummary`）：胶囊按钮（`CircleShape`，`padding(start = 10.dp, end = 8.dp, top = 2.dp, bottom = 2.dp)`，间距 `4.dp`，按压 `tokens.fill1`、展开态 `tokens.fill2` 且字色升为 `tokens.ink2`），内含 `CompactSymbol(13.dp, working = false)` + `上下文已压缩` + `ChevronRight(12.dp)`（展开时沿 `MochyMotion.layout` 顺时针转 `90°`）。
      3. `CompletedPlain`（已完成无摘要）：纯文本 `CompactSymbol(13.dp, working = false)` + `上下文已压缩`。
  - **可展开摘要面板**：顶距 `8.dp`，最大宽 `672.dp`，最大高 `320.dp`（内部垂直可滚），圆角 `12.dp`，内边距 `12.dp`，底色 `tokens.fill1`，字体 `MochyTypography.codeSmall`（`12sp / 20sp` 等宽 `tokens.ink2`），包裹 `SelectionContainer`。
- **SSE 与交互状态机**：
  - 订阅 `CUSTOM compaction_started` / `compaction_finished` / `compaction_failed` 及历史消息 `compactionSummary`。
  - 直播触发时从 `0.dp` 高度沿 `MochyMotion.layout` 打开并保持黏底锚定，两侧横线由中心向两边画开；取消或失败时反向收起离场；历史加载、虚拟列表回收重挂与分享导出模式一律静态呈现。
  - 点击展开胶囊立即调用 `stickToBottom.detach()`（原地向下展开不顶飞对话）并触发 `tactile.branchSwitchTick()`，展开态按稳定 `rowKey` 保存在会话级 `retainedFoldMap` 中。

### `T-05` 计划章节 HUD `TodoChapterRow`（粘性/可折叠步骤进度）

- [x] **`T-05` 计划章节 HUD `TodoChapterRow`（粘性/可折叠步骤进度）**
- **Web 基线**：`web/src/components/chat/todoChapter/TodoChapterRow.vue`、`useTodoChapterView.ts`、`useChapterFoldMotion.ts`、`web/docs/design-system.md` §7「计划条目 HUD」、`web/docs/motion.md` §4「计划条目切换」。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/chat/transcript/TodoChapterRow.kt`
- **精确布局与视觉令牌**：
  - **虚拟行地位**：由消息流中的 `TodoWrite` / `update_plan` 工具调用与 `todoMeta` 投影为独立 `ChatVirtualRow.Chapter`（位于「更新计划」气泡及该条目下属步骤上方，不篡改底层消息数组）；顶部同样承载 `MessageTimeSeparator`、`CompactionDividerRow` 与 `MessageSenderHeader`。
  - **HUD 触发按钮行**：`Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp))`，`padding(horizontal = 6.dp, vertical = 2.dp)`，圆角 `8.dp`，最大宽同助手气泡列宽。
  - **6 种章节状态与左侧 `14.dp` 图标**：
    1. `InProgress`：匀速旋转 `Loader2(14.dp, tokens.lampRun)` + 背景同心 `6.dp` 半径 `tokens.lampRunGlow` `1.8s` 呼吸光（`0.28f..1.0f`）；标题 `12sp/16sp/500 tokens.inkSoft`。
    2. `Completed`：`AnimatedCheck(14.dp, tokens.okInk)`；亲眼见证完成瞬间（`visualPhase == Completing`）叠加翡翠色无边界柔光扫掠（`MochyMotion.layout` `1.4×` 周期扩散消散）；标题 `12sp/16sp/400 tokens.ink2`。
    3. `Blocked`（组内含待答 `AskUserQuestion` 或挂载审批）：`MessageQuestion(14.dp, tokens.accentInk)` + 标题 `500 tokens.inkSoft` + 尾标 `待你确认`（`12sp/500 tokens.accentInk`），**强制展开且锁定不可收起**。
    4. `Failed`：`AlertCircle(14.dp, tokens.dangerInk)` + 标题 `500 tokens.inkSoft` + 尾标 `失败`（`12sp/500 tokens.dangerInk`）。
    5. `Aborted`（运行被用户停止打断）：`Square(14.dp, tokens.ink3.copy(alpha = 0.6f))` + 尾标 `已中止`（`12sp/400 tokens.ink3`）。
    6. `Cancelled`：`XCircle(14.dp, tokens.ink3)` + 标题 `400 tokens.ink3`。
  - **右侧实时耗时与倾斜脚印步数**：
    - 耗时（仅当已知章节 `startedAt` 时显示；历史缺失开头时隐藏）：`Timer(14.dp, tokens.ink3)` + `2.dp` + `formatRunElapsed`（`4s` / `1m 12s`，`12sp tabular-nums tokens.ink3`），`InProgress` 按秒跳动，切换下一章节时定格。
    - 步数（`stepCount > 0` 时从 `0.dp` 宽沿 `MochyMotion.layout` 平滑展开）：顺时针倾斜 `22°` 并缩至 `0.9f` 的实心 `Footprints(14.dp, tokens.ink3)` + `2.dp` + 步数数字（`12sp tabular-nums tokens.ink3`）。
    - 折叠箭头：`ChevronRight(14.dp, tokens.ink3)`，展开态旋转 `90°`（分享截图态隐藏）。
  - **流光占位与切换编排**：收到新计划条目时在气泡上方撑开蓝色微光胶囊（`lampRun` `22% -> 4%` 扫光）并左→右擦除揭晓标题；上一段章节同时自下而上收拢（保持上层气泡 `zIndex` 与自身 `Bubble` 阴影，绝不额外叠灰黑渐变裁切阴影）；历史打开默认收起（`Blocked` 除外），手动点按才自上而下滑出并触发 `tactile.branchSwitchTick()`。
  - **章节尾栏**：若该章节位于一轮回复末尾，其下方可挂载 `StallPillRow`、`BranchSwitcherRow` 与 `重试` 胶囊按钮（`height = 24.dp`，`RotateCcw 14.dp` + `重试`）。

### `T-06` 被替代半截输出折叠 `SupersededOutputFold` 与跨会话来源跳转

- [x] **`T-06` 被替代半截输出折叠 `SupersededOutputFold` 与跨会话来源跳转**
- **Web 基线**：`web/src/components/chat/ChatMessageRow.vue`、`runContinuation.ts`、`web/docs/behavior/streaming.md` §1「重试时保留旧输出，默认折叠」。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/chat/transcript/MessageBubbleChrome.kt`, `TranscriptAuxRows.kt`, `TranscriptProjection.kt`
- **精确布局与行为规则**：
  - 直播收到 `CUSTOM round_discard`（`preserved == true`）或历史消息含 `extra._superseded == true` 时，保留其正文、思考、图片与工具参数，移出显示排队器，并将连续被替代消息归为一组默认折叠。
  - 仅在每组首条上方渲染切换按钮：`Row(spacedBy(2.dp), Modifier.padding(bottom = 8.dp))`，`ChevronDown(12.dp)` + `已中断的输出`（展开后为 `ChevronUp(12.dp)` + `收起`），`MochyTypography.caption`（`12sp/16sp`）`tokens.ink3`。
  - 展开态完整展示被替代气泡及其独立 `MessageSenderHeader`（**严禁**被替代消息顶替紧随其后的正式回复署名）；其中未拿到结果的工具卡标注 `未执行`（参数流未闭合时标注 `未执行 · 参数未完成`）。
  - 若消息携带非空 `fromSessionId` 且未处于折叠隐藏态，在气泡右下方渲染 `12sp tokens.accentInk` 可点链接 `来自会话 <fromSessionId>`，点击调用 `onOpenBranch(fromSessionId)`。

### `T-07` 系统注入消息提示药丸 `SystemNoticePill` 与未识别隐藏上下文折叠

- [x] **`T-07` 系统注入消息提示药丸 `SystemNoticePill` 与未识别隐藏上下文折叠**
- **Web 基线**：`web/src/components/chat/SystemNoticePill.vue`、`systemNotice.ts`、`web/docs/behavior/tools-and-thinking.md` §6。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/chat/transcript/TranscriptAuxRows.kt`
- **精确布局与文案规则**：
  - 仅作用于 `message.hidden == true` 的系统注入消息。
  - **已识别单 XML 标签包裹消息 → 居中 `SystemNoticePill`**：
    - 外层全宽居中，`padding(bottom = 8.dp)`；胶囊按钮 `CircleShape`，`padding(start = 10.dp, end = 8.dp, top = 2.dp, bottom = 2.dp)`，间距 `4.dp`，常态 `tokens.fill1`、按压/展开 `tokens.fill2`。
    - 文案（`12sp/16sp tokens.ink3`，单行截断）+ 尾端 `Code2(11.dp)`（常态 `tokens.ink3`、展开 `tokens.ink2`）：
      - 后台任务完成 / 失败、后台命令等待输入
      - `Monitor 已触发：<description || monitorId>`
      - `Monitor 已停止（检查连续失败）：<description || monitorId>`
      - `Monitor 已停止（环境已不可用）：<description || monitorId>`
      - 已提醒更新待办、已载入记忆、已附上委派说明
      - 其他被单个顶层标签包裹的隐藏消息统一显示 `系统提示`
    - 点击胶囊（`tactile.branchSwitchTick()`）在下方 `8.dp` 展开原文井（`maxWidth = 640.dp`, `maxHeight = 320.dp` 可滚，圆角 `12.dp`，内边距 `12.dp`，`tokens.fill1`，`12sp/20sp` 等宽 `tokens.ink2`，`SelectionContainer`；折叠时完全移除出无障碍树）。
  - **未识别无标签纯文本隐藏消息**：左对齐最大宽 `95%`（平板 `85%`），默认按 `secondaryLongContentAutoCollapse` 折至 `56.dp` 高度并覆底部 `39.dp` 线性渐隐遮罩，下方附 `12sp tokens.ink3` 切换钮 `后台任务通知`（或 `system context`）/ `收起`。
  - **分组与间距不变量**：`continuesRun == true` 的运行中通知不切断前后助手消息的署名分组与重试归属，但**强制打断紧邻工具气泡的 `4.dp` 窄间距**（恢复 `8.dp` 标准间距）。

### `T-08` 连续发言者署名头 `MessageSenderHeader`

- [x] **`T-08` 连续发言者署名头 `MessageSenderHeader`**
- **Web 基线**：`web/src/components/chat/messageBubble/MessageSenderHeader.vue`、`conversationLabels.ts`、`web/docs/behavior/chat-labels.md`。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/chat/transcript/MessageBubbleChrome.kt`, `TranscriptAuxRows.kt`, `TranscriptProjection.kt`
- **精确布局与判定规则**：
  - 容器：仅助手消息且 `!hideLabel` 时渲染，`Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp), modifier = Modifier.padding(start = 4.dp, bottom = 4.dp))`，不响应消息长按菜单。
  - 组成：`ModelAvatar(size = 20.dp)` + 基线对齐双段文字 `Row(spacedBy(8.dp))`：
    - 主署名：`MochyTypography.bodyMedium`（`14sp / 22sp / 500`），`tokens.inkSoft`，单行截断；Agent 模式显示预设名（回退 `agentName` 或 `Agent`），Chat 模式显示模型目录名。
    - 模型副署名（仅 Agent 模式且存在模型名时显示）：`MochyTypography.caption`（`12sp / 16sp / 400`），`tokens.ink3`，单行截断。
  - **署名出现条件**（与时间分隔完全解耦）：① 会话首条 AI 消息；② 用户可见消息之后；③ Agent 预设或模型身份变化；④ 主 AI 上一轮运行已结束后重新唤醒的新 run。渠道故障切换、单轮重试、SSE 断线续流、`continuesRun` 隐藏通知均不重复打署名。直播新行署名入场为 `translationX(-12.dp -> 0.dp)`（`MochyMotion.layout`）+ `alpha(0f -> 1f)`（`MochyMotion.fade`）。

---

## §3 IM 对话气泡、思考过程、AG-UI 1.0 流式恢复与 Markdown

### `T-09` 极简左竖线思考块 `ThinkingBlock`（计时标签与流式自动收起）

- [x] **`T-09` 极简左竖线思考块 `ThinkingBlock`（计时标签与流式自动收起）**
- **Web 基线**：`web/src/components/chat/MessageBubble.vue`（`reasoning-section`）、`reasoningLabel.ts`、`web/docs/behavior/tools-and-thinking.md` §5。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/chat/transcript/ThinkingBlock.kt`
- **精确布局与行为规则**：
  - **无框极简形态**：位于助手气泡正上方，`padding(start = 4.dp, bottom = 4.dp)`，最大宽 `95%`（平板 `90%`），**无卡片底色、无圆角外框**。
  - **标题行**（`Row(spacedBy(6.dp), verticalAlignment = Alignment.CenterVertically)`）：
    - `MochyThinkingBulbIcon(size = 16.dp, tint = tokens.ink3)`（偏移 `y = -1.dp`，`isThinking` 流式中 `1.8s` 呼吸脉冲）+ 标签文字（`MochyTypography.caption` `12sp/16sp tokens.ink3`）+ `ChevronRight`/`ChevronDown`（`12.dp`, `tokens.ink3`）。
    - **标签文案契约**（读取 `CUSTOM reasoning_duration` 或历史 `extra._reasoning_ms`）：
      - 思考进行中（仅 `PreferencesStore.reasoningShowHeader == true`「带标题」模式显示标题行）：固定写 `思考中`（**不跳秒**）。
      - 思考已结束：有记录时长且 `< 60s` 写 `思考 N 秒`（四舍五入，`< 1s` 按 `1` 秒）；`>= 60s` 写 `思考 M 分 S 秒`；无记录时长写 `思考过程`。
    - **默认简洁模式（`reasoningShowHeader == false`）**：思考流式进行中隐藏顶部标题行；当思考结束且仍处于展开态时，在内容块右下角提供 `22×22.dp`（触控热区 `36×36.dp`）`ChevronUp(14.dp, tokens.ink3)` 收起按钮；收起瞬间顶部 `思考 N 秒` 标题行按相同 `MochyMotion.layout(distance)` 周期同步长出。
  - **正文排版**：左侧绘制 `2.dp` 宽竖线（`tokens.lineStrong.copy(alpha = 0.6f)`，左内缩 `2.dp`），正文左内边距 `12.dp`，采用降一档思考专用 Markdown 样式（正文 `12sp/20sp`、H1–H3 `14sp/600`、H4–H6 `12sp/600`、表格不铺斑马底、代码块无行号，全文字色 `tokens.ink3`）。
  - **展开与 `300ms` 自动折叠状态机**：
    - 流式思考进行中自动展开，跟随 `StreamingTextPacer` 与思考区光标。
    - 若 `PreferencesStore.secondaryLongContentAutoCollapse == true` 且读者未在思考结束前手动点过展开/收起：自然打字落定后等待 `REASONING_FOLD_BEAT_MS = 300ms` 自动沿 `MochyMotion.layout(height)` 收起（仅末尾 `120.dp` 渐隐）；若被后继步骤 `fastForward` 快进，则跳过 `300ms` 立即收起。读者手动操作过的状态跨滚动卸载永久优先。
    - 同一轮先出工具调用、后出正文时，思考内容连同 `reasoningMs` 随消息归并自动迁移至正文行顶部。

### `T-10` 零描边 `12dp/4dp` 尾角 IM 气泡表面、模型用量元数据与紧邻间距

- [x] **`T-10` 零描边 `12dp/4dp` 尾角 IM 气泡表面、模型用量元数据与紧邻间距**
- **Web 基线**：`web/src/components/chat/MessageBubble.vue`、`message-bubble-surface.css`、`conversationLabels.ts`、`web/docs/design-system.md` §7。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/chat/transcript/MessageBubbleRow.kt` + `MessageBubbleChrome.kt`
- **精确几何、色彩与间距规范**：
  - **非对称尾角圆角**：
    - 用户气泡（右对齐）：`RoundedCornerShape(topStart = 12.dp, topEnd = 12.dp, bottomEnd = 4.dp, bottomStart = 12.dp)`，左侧留白 `44.dp`。
    - 助手气泡（左对齐）：`RoundedCornerShape(topStart = 4.dp, topEnd = 12.dp, bottomEnd = 12.dp, bottomStart = 12.dp)`（`4dp` 开口尖角严格位于左上 `topStart`，与 Web `rounded-tl-sm`、iOS `topLeading: 4`、以及 `StallPillRow` 和设置 › 显示页迷你预览卡 `AppearanceAccentPicker.kt` 完全统一），在消息滚动列内（`REGULAR` 档随滚动列居中钳位在最大宽 `784.dp` 内）统一保留 `20.dp` 右侧留白（`padding(end = 20.dp)`）；指针悬停轻显淡底并支持鼠标右键弹出与长按同一套 Mochy 磨砂 `MessageMenu`。
  - **内边距规则**：常规气泡 `padding(horizontal = 16.dp, vertical = 8.dp)`；当气泡处于「单紧凑工具卡（`toolCallCompact && !isMergedToolBubble`）」或「纯同类文件组工具卡且无正文」时，垂直内边距收紧为 `vertical = 1.dp`（展开工具详情时详情底补 `4.dp`，展开审批门按钮时底补 `7.dp`）。
  - **分离工具气泡默认投影（`mergeToolCalls == false`）与合并模式**：
    - `TranscriptProjection.kt` 作为纯表现层投影（不修改存储层消息，对齐 `web/src/features/chat/mappers/sessionMappers.ts` 与 `web/src/features/chat/groupToolCallMessages.ts`），在默认 `mergeToolCalls == false` 时将混合助手消息拆分为独立文本气泡（首出，承载思考块与正文）与逐个独立工具气泡（仅当无前导正文时由首个工具承载思考块；附件、故障条与分支分页器仅挂在源消息最后一个投影行上），并仅将连续同类友好文件工具（`read`/`edit`/`write`）合并为文件组气泡；混合工具保持各自独立紧凑工具气泡（`4.dp` 紧距、隐藏重复署名头），消息菜单/编辑/重试/分支切换仍作用于真实源消息。
    - 当 `PreferencesStore.mergeToolCalls == true` 时，合并连续工具气泡与紧随助手正文为单个合并容器气泡（首帧即稳定启用 `isMergedToolBubble = true`，杜绝第 2 个工具或正文到达时从独立窄卡突变为大气泡）。
  - **表面材质、零描边、外投影内部挖空遮罩与内部 Ink 提档**：
    - 用户气泡底色：`tokens.bubbleUser`（由当前预设强调色经 `tintFromAccent` 派生：浅色染色权重 `0.22 * sqrt(0.142 / C)`、目标明度 `L = 0.927`；深色 `k = 0.30, L = 0.275`；均以 `TINT_ALPHA = 0.30` 合成，`graphite` 保持零彩度）。
    - 助手气泡底色：`tokens.bubbleAssistant`（浅色 `m(0.32, 0.052, 0.45)`，深色 `m(0.92, 0.042, 0.35)`）。
    - **静止态零描边与 `ClipOp.Difference` 内部挖空外投影（`MochyElevation.kt`）**：边框恒透明，完全依靠底色与无色投影 `mochyElevation(MochyElevationLevel.Bubble)`（`!preferences.showShadow` 时投影清零）成型。对所有半透明宿主外投影（`Bubble`、`Elev0`、`Card`、`Contact`、`Thumb`），严禁直接套用未遮罩硬件 `Modifier.shadow` 导致暗影穿透半透明底色形成“内外两层描边”；改由 `drawWithCache` 配合 `clipPath(outlinePath, ClipOp.Difference)` 在形状轮廓**外部**绘制多层平滑衰减外投影，确保气泡与 `inspectorSheet` 卡片内部 **0% 阴影渗入**。
    - **安静文字提档作用域**：气泡内部通过 `CompositionLocalProvider(LocalMochyTokens provides tokens.withPromotedQuietInk())` 将 `ink3` 自动映射为 `ink2`，确保气泡与内嵌工具卡/代码井上的次要元数据对比度 `>= 5.5:1`。
  - **行间距契约**：默认消息行底距 `8.dp`；**仅当**上一行以助手气泡结尾且紧邻下一行直接以工具气泡开头（中间无时间分隔、压缩线、系统提示药丸、新署名、思考块、故障行或末尾图片）时，收紧为 `4.dp`（`isTightlyFollowedByTool`）；气泡与自身附属 `ChatImagesGroup` 间距 `4.dp`；合并气泡内工具区与下方正文间距 `8.dp`。
  - **发送中细环与首字等待三点**：
    - 用户消息 `status == Sending`（Phase A 尚未收到首个 SSE 帧，带 `180ms` 防抖防快网闪烁）：在气泡左外侧 `8.dp` 处（不挤占气泡宽）渲染 `13.dp` 旋转细环（`1.5.dp` 描边，`ink3@0.20f` 轨道 + `ink3@0.55f` 亮弧，`750ms` 周期）。
    - 助手等待首字或排队工具（`isWaitingForFirstToken`）：渲染 `padding(horizontal = 12.dp, vertical = 10.dp)` 最小助手气泡壳 + `StreamWaitingDots`（3 枚 `6.dp` 圆点、`5.dp` 间距波浪明灭）；首字或首个工具揭晓时由**同一气泡壳实例**经 `MochyMotion.stream`（`92ms`）连续扩宽长出，绝不卸载重建；新气泡从尾角（用户 `TransformOrigin(1f, 1f)`，助手 `TransformOrigin(0f, 0f)`）以 `scale 0.4f -> 1f`（`MochyMotion.pop`）+ `alpha 0f -> 1f`（`MochyMotion.fade`）入场。

### `T-11` 原生 Markdown 排版、单归属边框表格、`MochyCodeBlockWell` 与图文拆分

- [x] **`T-11` 原生 Markdown 排版、单归属边框表格、`MochyCodeBlockWell` 与图文拆分**
- **Web 基线**：`web/src/components/chat/messageBubble/styles/md-editor.css`、`AssistantMarkdownSegments.vue`、`useMarkdownAttachments.ts`、`web/docs/design-system.md` §1/§2/§7。
- **分类**：`WEB-PIXEL-PARITY`（纯 Compose AST 渲染，零 WebView）
- **目标文件**：`shared/markdown/MochyMarkdownText.kt`, `MochyMarkdownParser.kt`, `MarkdownTableBlock.kt`, `MochyCodeBlockWell.kt`
- **精确排版与几何规则**：
  - **字级与字重阶梯（基准 `14sp`）**：`H1` `24/32/600`、`H2` `20/28/600`、`H3` `16/24/600`、`H4–H6` `14/22/600`、段落与列表 `14/22/400`（`tokens.ink`）；**行内加粗 `**bold**` 严格取 `FontWeight.SemiBold (600)`**（与 iOS 及 Web 对齐，不拉升至 `700` Bold）；**文件预览紧凑文档字级（`compactDocumentStyle = true`，用于 `FilePreviewPane` 对齐 `prose-sm`）**：`H1 18sp / H2 16sp / H3 14sp / H4+ 13sp`（均为 `600` SemiBold），正文 `14sp / 400`，块间距 `6.dp`；行内代码 `13/20` 等宽（底色 `tokens.fill1`，圆角 `4.dp`，水平内边距 `4.dp`）、链接 `tokens.accentInk`（轻点按用户偏好走 Custom Tabs 或外部浏览器，长按保留原生链接操作而不弹消息菜单）。
  - **引用块（Blockquote）**：左侧绘制外置 `5.dp` 竖条 `tokens.lineStrong`（画在 `tokens.fill1` 引用底色**外侧**不重叠，避免深色下叠色发暗），内边距 `horizontal = 12.dp, vertical = 6.dp`，字色 `tokens.ink2`。
  - **水平分隔线（`<hr>`）**：`1.dp` 高 `tokens.line`。
  - **宽表格与单归属 `0.5.dp` 边框规则（`MarkdownTableBlock`）**：
    - 表格包裹独立 `Modifier.horizontalScroll(rememberScrollState())`，横向宽表在气泡内单独横滑，纵向手势无阻透传外层消息流；流式增长期间列宽保持单调不回缩防抖动。
    - **严禁相邻单元格双边叠加半透明 `tokens.line`**：每条 `0.5.dp` `tokens.line` 分隔线只归唯一所有者绘制——竖线仅由右侧单元格画左缘（第 0 列补最左外缘）；横线仅由表头行（底色 `tokens.fill1`, `12sp/500`）和偶数斑马行（底色 `tokens.fill1.copy(alpha = 0.6f)`）画上下缘（末行补最底外缘），交叉处零重影。
  - **代码凹井（`MochyCodeBlockWell`）**：
    - 沉入 `.tool-code-well`（底色 `tokens.surfaceCode`，明暗模式下均比气泡底深一档，圆角 `8.dp`，**零外描边**）。
    - 井头栏（底边 `0.5.dp tokens.line`，`padding(horizontal = 12.dp, vertical = 6.dp)`）：左侧等宽语言标识（`MochyTypography.metaMono`, `tokens.ink3`，缺省写 `代码`）；右侧 `复制` 按钮（点击触发 `tactile.branchSwitchTick()`，写剪贴板并切为 `Check` + `已复制` `tokens.okInk` 持续 `1500ms`）。
    - 代码体：左侧固定列渲染 `tabular-nums` 行号（`tokens.ink3`，置于 `SelectionContainer` 之外，复制代码绝不混入行号），右侧横向可滚 `12sp/20sp` 等宽语法高亮文本（10 个 `tokens.code*` 语义高亮色）。
  - **顶层 `attachment:/` 图片拆分**：当助手回复 Markdown 顶层出现 `attachment:/...` 图片节点时，按该节点把回复切分为「前段文字气泡 → 裸 `ChatImagesGroup`（间距 `4.dp`）→ 后段文字气泡」序列；普通外链图片留在气泡内按 `240.dp` 方框等比缩入、不放大、不裁切。

### `T-12` AG-UI 1.0 `?profile=3&remnant=1` 流式续接状态机、`DisplaySequencer` 与末尾扣字

- [x] **`T-12` AG-UI 1.0 `?profile=3&remnant=1` 流式续接状态机、`DisplaySequencer` 与末尾扣字**
- **Web 基线**：`web/src/features/chat/api/chatApi.ts`、`useChat.ts`、`displaySequencer.ts`、`useStreamingText.ts`、`holdTrailingMarker.ts`、`web/docs/behavior/streaming.md` §1–§6。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`domain/chat/AGUIStreamReducer.kt`, `AGUIEventCodec.kt`, `transport/api/ChatBranchClient.kt`, `stores/ChatSessionStreaming.kt`, `features/chat/transcript/TranscriptProjection.kt`
- **精确协议契约与状态机**：
  - **两步原生运行受理 + AG-UI 1.0 SSE 订阅**：
    1. **Step 1 幂等受理**：冻结请求体并携带客户端生成的 `key = "run_${UUID}"`：
       - 新建会话树：`POST /api/trees` `{ key, message, client_id?, agent?, mount?, lock_env?, env_policy? }`
       - 已有分支发言：`POST /api/branches/{branchId}/messages` `{ key, message, client_id?, agent?, mount?, reject_busy: true }`
       - 编辑/节点分叉：`POST /api/trees/{treeId}/fork` `{ key, message, client_id?, agent?, mount?, from_no | from_root }`
       - 重新生成：`POST /api/branches/{branchId}/regenerate` `{ key, tree?, at_no?, agent?, mount? }`
       - 断尾续跑：`POST /api/branches/{branchId}/continue` `{ key, agent?, mount?, switch_channel?, channel? }`
       - 手动压缩：`POST /api/branches/{branchId}/compact` `{ key, agent? }`
       - 在收到 `RUN_STARTED` 之前若遇网络错误、超时或 HTTP `502/503/504`，以**完全相同的冻结 JSON 与 `key`** 退避重发（`1s -> 5s`）；收到 `202` 且 `queued == true` 时直接转入收件箱状态。
    2. **Step 2 事件流与残影续流（Remnant Recovery）**：
       - 连接 `GET /api/branches/{branchId}/events?profile=3&remnant=1`（新受理附加 `&run={runId}`；冷启动/进页首次恢复或无游标重连附加 `&from=round`；断线续流携带请求头 `Last-Event-ID: {cursor}`）。
       - 解析器忽略 `: keepalive` 2 秒心跳注释帧；记录精确游标 `{ chunk: sseEventId, applied: countInChunk }`，重连重放同一 `chunk` 时幂等跳过前 `applied` 个已应用事件，**绝不清屏重建已有气泡**。
       - **缺口对账（Gap Reconciliation）**：若 `RUN_STARTED.resumeOffset > requestedOffset` 或 `RUN_STARTED.roundAfter` 不在当前内存消息列表中，立即丢弃本次流事件，强制调 `GET /api/branches/{branchId}/messages` 原地合并已落库轮次，再用 `?profile=3&remnant=1&from=round` 续接当前进行中轮次。
       - **补发保持（`replayHold`）**：发起续流时加锁带令牌的 `replayHold`；当 `RUN_STARTED` 携带 `liveOffset` 时保持隐藏积压直至收到 `CUSTOM replay_end`（无 `liveOffset` 时 `RUN_STARTED` 即释放；流结束/报错/断线亦释放），释放瞬间积压内容直接以终态错峰入场（视口内每行错开 `30ms`、封顶 `150ms`，视口外直接到位，不慢放打字机）。
       - **重连退避与收敛**：收到 `CUSTOM mochy.stream_reset` 立即静默带游标重连；网络异常按 `500ms` 起翻倍退避（封顶 `4000ms`），`ConnectivityManager.NetworkCallback.onAvailable` 触发时立即重试；重连状态仅置 `LocalRunTiming.reconnecting = true`，不污染消息正文；若续流返回 HTTP `404` 或出现其他 `runId`，立即停止重连并从数据库重载收敛。
  - **步骤显示排队器（`DisplaySequencer`）**：
    - 同一 `sourceMessageId` 下按「思考 → 正文 → 并行工具组」排队；后一步仅在前一步完成后揭晓；后继已到数据时前一步触发 `fastForward`（思考 `300ms` 折叠、工具 `260ms` 折叠、正文等待打字排空最多 `TEXT_DRAIN_MS = 1000ms` 后按行 `180ms` 淡入）。
    - 并行工具组须全部定稿才放行下一步；迟到的后台工具结果或元数据仅原地更新不回退队列；用户行/系统提示/错误行豁免排队并令此前未完成步骤立即跳至最新态；停止或失败触发 `snap = true` 全部立定。
    - 模块级 `WeakHashMap` / ID 集记录已展示过的正文与思考对象，`LazyColumn` 滚出重挂或 `202` 草稿转正（`goesOnAs`）**绝不重播入场**；重叠历史请求按 `historyLoadsInFlight` 计数归零才解除基线态。
  - **临界阻尼打字机（`StreamingTextPacer`）与末尾扣字（`HoldTrailingMarker`）**：
    - 打字机目标滞后 `LAG = 150ms`，速度 `0.03..1.0 字/ms`，加速度上限 `1.0 / 270ms`，截止上限 `MAX_LAG_MS = 800ms` 按真实 `SystemClock.uptimeMillis()` 墙钟推进（帧步长钳位 `DT_CAP = 48ms` 仅用于速度积分）。
    - `contentLive == true` 时，`HoldTrailingMarker` 暂扣非首行仅由 `` ` ~ - = ``（允许前导空格与 `>`）组成的末行，以及未闭合 Markdown 链接 `[文本](https://...` 的 URL 部分（先只渲染 `文本`）；光标、行内渐显与 `MochyMarkdownText` 共读同一扣字结果。

### `T-13` 四阶段退出流式光标 `StreamCursorOverlay` 与 `800ms` 停顿三点 `StallPillRow`

- [x] **`T-13` 四阶段退出流式光标 `StreamCursorOverlay` 与 `800ms` 停顿三点 `StallPillRow`**
- **Web 基线**：`web/src/components/chat/messageBubble/useStreamCursor.ts`、`animations.css`、`StallPill.vue`、`useStallIndicator.ts`、`web/docs/motion.md` §4「文字与光标」。
- **分类**：`WEB-PIXEL-PARITY`（748ms 四段拟物退出为锁定编排，禁止简化为单段淡出）
- **目标文件**：`features/chat/transcript/StreamCursorOverlay.kt`（含 `StallPillRow`）
- **精确视觉与关键帧规格**：
  - **`StreamCursorOverlay`**：
    - 基础尺寸：`width = 2.dp, cornerRadius = 1.dp`，高度贴合末字行高（约 `15.dp`），正文色 `tokens.ink`、思考区 `tokens.ink3`；坐标经 `90ms` 临界阻尼弹簧追随末字字形右缘（代码块与表格末尾隐藏）。
    - 5 种运行态：
      1. `Typing`：常亮 `alpha = 1f`。
      2. `IdleBlink`：`1060ms` 循环闪烁（`0..45% alpha 1f` → `60..85% alpha 0f` → `100% alpha 1f`）。
      3. `StalledBreathe`：宽扩至 `3.dp`，颜色切 `tokens.accent` 并叠柔光晕，`1400ms` 循环呼吸（`scaleY 0.85f..1.0f`, `alpha 0.35f..1.0f`）。
      4. `NaturalExit`（自然结束/停止/失败，总时长 **`748ms`** 四段关键帧）：
         - `0..220ms`（`0%..29.41%`）：底边锚定，顶边向下收拢为 `2×2.dp` 圆点；
         - `220..418ms`（`29.41%..55.88%`）：圆点放大至 `scale = 1.35f`；
         - `418..616ms`（`55.88%..82.35%`）：回落至 `scale = 1.0f`；
         - `616..748ms`（`82.35%..100%`）：`scale -> 0f, alpha -> 0f` 收没。
      5. `ToolHandoff`（正文后紧接工具步骤且非停止/失败快照）：仅沿 `MochyMotion.fade`（`236ms`）淡出，后续迟到字符不再唤出光标。
  - **`StallPillRow`（`800ms` 静默间隙三点）**：
    - 触发条件：流连接正常、非等待提问/非重连/非渠道重试/非压缩/非 `replayHold`/非分享预览、末行为非占位助手行且纯正文未在打字、终局纯文字未完结，且**屏幕可见文本/节点连续 `STREAM_STALL_DELAY = 800ms` 无实质增减**（忽略计时器跳秒与视口外虚拟行挂卸）。
    - 外观：末条助手行下方 `8.dp`，`4.dp` 左上尾角 + `12.dp` 其余圆角，`tokens.bubbleAssistant` + `Bubble` 阴影，`padding(horizontal = 12.dp, vertical = 10.dp)`，内嵌 `StreamWaitingDots`。
    - 交接离场：至少展示 `STALL_MIN_SHOW_MS`，期间冻结下方队列推进；当新可见输出到达且独占新行时，新行直接接管三点胶囊壳原地展开（若新行为工具卡，上一行底距沿 `MochyMotion.layout` 由 `8.dp` 收至 `4.dp`）；若并入上方既有气泡，则三点沿 `MochyMotion.layout` 折回高度 `0.dp` 淡出。

### `T-14` 分支切换分页器 `BranchSwitcherRow`（`< 1/2 >`）

- [x] **`T-14` 分支切换分页器 `BranchSwitcherRow`（`< 1/2 >`）**
- **Web 基线**：`web/src/components/chat/messageBubble/AssistantBranchPager.vue`、`turnBranches.ts`。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/chat/transcript/MessageBubbleChrome.kt`（含 `BranchSwitcherRow`）
- **精确布局与交互规则**：
  - 仅在 `branchInfo.total > 1 && !isShareMode` 时显示；助手侧置于轮末气泡左下方（`padding(start = 4.dp, top = 4.dp)`），用户侧置于用户气泡右下方（`padding(end = 4.dp, top = 4.dp)`）。
  - 无背景底壳：`Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(if (isUser) 4.dp else 2.dp))`：
    - 左右圆钮：视觉 `24×24.dp`（通过 `Modifier.minimumInteractiveComponentSize()` 扩充触控热区至 `36×36.dp`），内嵌 `ChevronLeft` / `ChevronRight`（`12.dp`, `tokens.ink2`），按压态底色 `tokens.fill1`（用户侧 `tokens.accentFill1`）；首尾越界或 `isStreaming` 时禁用且 `alpha = 0.35f`。
    - 页码文本：`"${branchInfo.current}/${branchInfo.total}"`，`MochyTypography.caption`（`12sp/16sp`, `tabular-nums`, `tokens.ink2`）。
  - 点击或水平轻扫控件切换目标兄弟 `branchId`，触发 `tactile.branchSwitchTick()` 并调用 `ChatSessionStore.switchBranch(targetBranchId)`。

---

## §4 全量 28 类友好工具卡、文件 Diff 合并组与提问/授权审批

### `T-15` 前台工具发光刻度 `ToolStatusTick`（`2×8dp` 五态原语）

- [x] **`T-15` 前台工具发光刻度 `ToolStatusTick`（`2×8dp` 五态原语）**
- **Web 基线**：`web/src/assets/styles/utilities/tool-call.css`（`.tool-status-tick`）、`ToolCallHeader.vue`。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`designsystem/components/ToolStatusTick.kt`
- **精确几何与五态色彩**：
  - 本体严格 `width = 2.dp, height = 8.dp, cornerRadius = 2.dp`，位于工具表头左导槽；颜色切换沿 `MochyMotion.fade` 过渡：
    1. `Waiting`（待用户回答提问或审批）：`tokens.accent`，静止无光。
    2. `Error`（`getToolCallFailure` 非空或后台任务失败，且不在运行/等待中）：`tokens.lampErr`，静止无光。
    3. `Running`（参数流式中或 `TOOL_CALL_END` 后 `awaitingResult`）：核为满饱和 `tokens.lampRun`，并在独立背景绘制层叠加 `6.dp` 模糊半径 `tokens.lampRunGlow` `1800ms` 呼吸光晕（`alpha 0.25f <-> 1.0f`，核本身不动；`reducedMotion` 下光晕固定 `0.6f`）。
    4. `Aborted`（无结果且整棵会话树无任何活跃运行）：`tokens.ink3.copy(alpha = 0.6f)`，无光。
    5. `Done`：`tokens.ok`，静止无光（注：命令工具非零退出码不算工具调用失败，仍亮 `Done` 绿灯）。

### `T-16` 后台任务三层菱形动画 `BackgroundLayersIcon` 与真实任务状态同步

- [x] **`T-16` 后台任务三层菱形动画 `BackgroundLayersIcon` 与真实任务状态同步**
- **Web 基线**：`web/src/components/chat/toolCall/BackgroundLayersIcon.vue`、`backgroundLayersArtwork.ts`、`BackgroundToolStatus.vue`、`backgroundTasks.ts`、`web/docs/behavior/tools-and-thinking.md` §4。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`designsystem/icons/BackgroundLayersIcon.kt`
- **精确布局与协议绑定**：
  - `14×14.dp` Canvas（`24×24` 视口，`1.5` 圆角描边）绘制三层堆叠菱形；`Running` 态按 `1800ms` 周期循环执行「底层滑出 → 中层下沉 → 顶层降入」并附 `1.5.dp tokens.lampRunGlow` 投影；五态着色同 `T-15`；从前台 `ToolStatusTick` 切入后台图标时执行 `±3.dp` 位移 + `scale(0.8f -> 1f)`（`MochyMotion.pop`）交接。
  - 后台任务 ID 优先读取 `meta.background_task.id`（兼容旧回执 JSON）；每当会话树 activity `version` 推进时拉取 `GET /api/sessions/{sessionId}/tasks`（失败 `3s` 后重试）；列表尚未出现该 ID 前按 `Running` 渲染。
  - 表头右侧挂载独立 `停止` 按钮，点击触发 `tactile.modeToggle()` 并调 `POST /api/sessions/{sessionId}/tasks/{taskId}/cancel`，按钮立即变为禁用态 `停止中`（禁止二次发送）；任务失败时将 `task.failure_reason` 送入 `ToolCallFailureBar`，卡片始终保留原工具友好视图与输入参数，绝不把后台回执 JSON 当正文暴露。

### `T-17` 连续文件 Diff 合并组 `ToolCallFileGroupCard`、`±N` 翻牌计数与内层折叠

- [x] **`T-17` 连续文件 Diff 合并组 `ToolCallFileGroupCard`、`±N` 翻牌计数与内层折叠**
- **Web 基线**：`web/src/components/chat/toolCall/ToolCallFileGroupBubble.vue`、`ToolCallFileDetails.vue`、`ToolCallEditDiff.vue`、`ToolCallFileLines.vue`、`ToolCallFlipCount.vue`、`ToolInnerFold.vue`、`editDiff.ts`、`web/docs/behavior/tools-and-thinking.md` §2。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`domain/chat/ToolFileGroupCoalescer.kt`, `shared/markdown/UnifiedDiffHighlighter.kt`, `features/chat/tools/ToolCallFileGroupCard.kt`, `ToolFileGroupHelpers.kt`, `ToolCardPrimitives.kt`
- **精确合并、Diff 高亮与交互规则**：
  - **连续同类合并（Coalescing）**：同一助手气泡内连续 `>= 2` 个同类 `Read`、`Write` 或 `Edit`（含 `MultiEdit`）调用自动合并为单张 `ToolCallFileGroupCard`：
    - 组表头分别显示 `FileText` + `读取文件`、`FilePlus2` + `写入文件`、`PencilLine` + `编辑文件`（`12.dp` 图标 `tokens.accent` + `12sp/500 tokens.ink`）；组状态刻度遵循「任一失败亮红灯 > 任一运行亮蓝灯 > 全部完成亮绿灯」。
  - **单文件成员行（行距 `4.dp`）**：
    - 左侧：`FileText(12.dp, tokens.ink3)` + `6.dp` + 等宽相对路径 `displayFilePath`（`12sp/16sp` mono `tokens.inkSoft`，单行截断，参数流式到达时按 `180ms` 字符渐显）；若该文件可在当前工作区/文件空间/附件中定位，展开区右上提供 `在预览中打开` 快捷动作直达 `FilePreviewPane`（长按任意文件行则精确定位该调用打开 `ToolSourcePane`）。
    - 右侧指标：
      - `Read`：`offset:N` / `limit:N` 胶囊芯片（`11sp` mono `tokens.ink3`, `tokens.fill1` 底，`4.dp` 圆角）；若读取的是图片，直接在行下展示 `ChatImagesGroup` 缩略图（收起态亦可见；同轮前序工具已展示过的重复图折叠为单行文字说明，展开后全显）。
      - `Write`：`+N`（`tokens.okInk`）。
      - `Edit` / `MultiEdit`：`+N`（`tokens.okInk`）与 `−N`（`tokens.dangerInk`）并排（间距 `4.dp`）。
      - **机械计分板翻牌（`ToolCallFlipCount`）**：所有 `+N` / `−N` 变更行数必须采用 `FLIP_DURATION_MS = 300ms` 分段机械翻牌（翻完一拍停稳再翻下一拍，严禁改成连续滚动数字，`tabular-nums`）。
  - **原位展开详情（`ToolCallFileDetails` + `UnifiedDiffHighlighter`）**：
    - 展开容器底色透明（`tokens.surfaceTool`），代码区沉入 `.tool-code-well`（`tokens.surfaceCode`，圆角 `8.dp`）。
    - **Unified Diff 渲染（`Edit` / `MultiEdit`）**：`EditDiffEngine` 先裁掉首尾完全相同的上下文行，仅在每个变更块首尾各保留 `1` 行中性上下文；删除行铺 `tokens.dangerSoft` 底 + `−` 号 `tokens.dangerInk`，新增行铺 `tokens.okSoft` 底 + `+` 号 `tokens.okInk`；当成对替换块为 `1..4` 行时，进一步叠加**行内字符级差异高亮**（`tokens.codeDeletionBg` / `tokens.codeAdditionBg`）；超过 `4` 行的上下文或大块默认通过 `ToolInnerFold` 单按钮折叠，多个 hunk 共用同一条 `MochyMotion.layout` 弹簧同步开合。
    - **行号代码视图（`Read` / `Write`）**：左侧等宽行号 + 右侧代码；超过 `3` 行或 `300` 字符时经 `ToolInnerFold` 折至 `2.75` 行光学高度（切穿第 3 行并做底边渐隐）；**`Write` 专属 `pin = Bottom` 贴底折叠**（渐隐遮罩置于顶部、展开钮置于右上角），确保流式写文件时始终露出正在生长的末尾代码！
  - **内外层折叠不变量与超长转存提示**：
    - 外层工具卡随流自动展开（入场 `220ms` 落定后触发，后继到达时 `260ms` 自动收起）或读者手动重开外层时，**绝不自动展开内层 `ToolInnerFold`**；外层收起后再次打开前，内层复位为折叠；`LazyColumn` 虚拟化回收重挂期间保留每个文件独立的手动展开态。
    - 超长输出落盘转存时：收起态表头尾部挂 `4.dp` 圆角徽章 `已转存`（`tokens.fill1`/`tokens.ink3`）或 `转存失败`（`tokens.warnSoft`/`tokens.warnInk`），展开后隐藏表头徽章并在 `.tool-details` 底部展示 `ToolOutputNotice`（落盘路径与环境名）。

### `T-18` 全量 28 类友好工具卡目录（`MochyToolNameCatalog` + `FriendlyToolCard`）

- [x] **`T-18` 全量 28 类友好工具卡目录（`MochyToolNameCatalog` + `FriendlyToolCard`）**
- **Web 基线**：`web/src/components/chat/toolCall/toolCallFriendly.ts` 及 `environmentTools/`、`sessionTools/`、`monitorTools/`、`fileTransfer/`、`grepTool/`、`webSearch/`、`image/` 全部子视图，`web/docs/behavior/tools-and-thinking.md` §3–§4。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`domain/chat/MochyToolNameCatalog.kt`（L0 纯函数规范名映射，供聊天工具卡与 Android 16 Live Updates 通知共享）+ `domain/chat/MochyToolDescriptorFormatters.kt` + `features/chat/tools/FriendlyToolCard.kt`, `FriendlyToolDetails.kt`
- **通用表头几何与解析铁律**：
  - 表头单行 `minHeight = 24.dp`，左栏 `weight(1f)` + 右栏 `wrapContentWidth()`，间距 `10.dp`，透明底无内框：
    - 左栏：`ToolStatusTick`（或 `BackgroundLayersIcon`）+ `12.dp` 图标（`tokens.accent`）+ 中文动作名（`12sp/16sp/500 tokens.ink`，不截断）+ 目标参数摘要（`12sp/16sp/400 tokens.inkSoft` 或 `tokens.ink2`，单行尾部截断，流式参数走 `180ms` 渐显）+ 可选范围芯片（`文件空间` / `会话附件`）或步数/计数标签（`11sp tabular-nums`）。
    - 右栏：`已中止` / `未执行` / `未执行 · 参数未完成`（`11sp` mono `tokens.ink3`）+ 头部常驻动作钮（如 `打开子会话` `ArrowUpRight`，`24.dp` 视觉 / `36.dp` 热区，收起态必须可直接点击）+ 折叠箭头 `ChevronRight(12.dp)`（展开转 `90°`；无详情体且无错误的纯单行卡隐藏箭头）。
  - **工具名归一化与结果解析铁律**：
    - `normalizeToolName(raw) = raw.trim().replace("\\s+".toRegex(), "").lowercase()`（同时剥离 `-` / `_` 别名匹配）。
    - 流式 `arguments` 允许用宽容 partial-JSON 补全括号提取预览字段；但 **`result` 与转存 `preview` 必须整段严格 JSON 解析**——凡不能整段解析为合法 JSON 的一律原样作纯文本处理（防止以 `[Skip](...)` 或 `42-` 开头的网页/Grep 文本被误解析成空数组或数字而掉回原始 JSON 卡）。
    - **`settled` 失败保卡规则**：`Read`、`Grep`、`WebFetch`、`WebSearch`、环境类、云端文件对象/目录、`activate_skill`、`Monitor`、`TaskStop` 在收到 `{"error":"..."}`（或挂载审批驳回纯文本）时，**必须保留各自友好卡片表头与输入摘要**，错误信息仅在下方 `ToolCallFailureBar` 出现一次（例如失败的 `Grep` 严禁显示「找到 0 个文件」）。
- **全量 28 类（覆盖 38+ 工具名与历史别名）友好卡片规格总表**：

| # | 规范工具名与全部兼容别名 | 中文动词标题 | `12dp` 图标 | 表头目标摘要与右侧徽章 | 展开态 `.tool-details` 精确渲染契约 |
| --- | --- | --- | --- | --- | --- |
| 1 | `TodoWrite`, `update_plan` | `更新计划` | `ListChecks` | — | 逐项渲染 `completed`（绿勾）/ `in_progress`（蓝圈）/ `pending`（空心圈）+ 步骤文本；同步驱动 `T-05` `TodoChapterRow` |
| 2 | `exec_command`, `bash` | `运行命令` | `Terminal` | `description` 非空优先，否则 `command` | `.tool-code-well` 命令块 + 工作目录/环境自动创建说明 + 逐字匹配后端英文契约头（`Wall time`、退出码或运行中、`Original token count`、全文保存路径、`Output:`）后的终端输出（超长走 `ToolInnerFold`；非零退出码表头保持绿灯） |
| 3 | `write_stdin`, `writestdin` | `向后台命令输入` / `查看后台命令输出` / `停止后台命令` | `Keyboard`（停止用 `Square`） | 会话 `shortId`（前 8 位） | 可视化输入井（换行画 `⏎`、控制字节转 `^C` caret 记法，超长走 `ToolInnerFold`）+ 同 #2 英文头解析输出 |
| 4 | `Read`, `read_file`, `readfile` | `读取文件` | `FileText` | 文件名 + `offset:N` / `limit:N` | 见 `T-17` 行号代码井（`>3` 行折叠）或图片直接渲染 `ChatImagesGroup` + `在预览中打开` |
| 5 | `Write`, `write_file`, `writefile` | `写入文件` | `FilePlus2` | 文件名 + `+N` 翻牌 | 见 `T-17` `pin = Bottom` 贴底行号代码井，流式持续露出最新末尾行 |
| 6 | `Edit`, `MultiEdit`, `multi_edit` | `编辑文件` | `PencilLine` | 相对路径 + `+N` / `−N` 翻牌 | 见 `T-17` 首尾裁剪 Unified Diff + `1..4` 行字符级高亮 + 多块同步弹簧折叠 |
| 7 | `Grep` | `搜索内容` | `Search` | `pattern` | 按 `output_mode` 逐字解析后端文本契约：`files`（`Found N file(s)` / `No files found`）、`content`（`文件:行号:文` 匹配、`文件-行号-文` 上下文、`--` 分隔，单文件取 `args.path`）、`count`（`路径:次数` + `Found T total occurrence(s) across F file(s).`）；剔除分页、`…N bytes omitted…` 半行与 `Environment auto-created:` 尾注；超长走 `ToolInnerFold` |
| 8 | `Glob` | `查找文件` | `FolderSearch` | `pattern` | 匹配文件路径列表 + 总文件数（空结果写 `没有找到匹配文件`） |
| 9 | `LS`, `list_dir`, `list_files`, `list_directory` | `列出目录` | `FolderTree` | `path` | 按树形前缀（`├──`/`└──` 或 2 空格缩进）渲染目录/文件图标与层级 + 条目汇总 |
| 10 | `cloud_tree` | `查看云端文件` | `FolderTree` | `path`（默认 `/cloud`） | 解析 `space:/`（兼容 `cloud:/`）树形行、文件大小 `(size)`、`... N more lines` 截断说明与 `N files, X total` 汇总 |
| 11 | `WebFetch`, `web_fetch`, `fetch_url` | `访问网页` | `Globe` | `url` | 站点 favicon（`webFetchMeta` 优先）+ 标题 + 域名 + 抓取正文摘录（失败保留 URL 与卡片） |
| 12 | `WebSearch`, `web_search`, `search_web` | `搜索网页` | `Search` | `query` + 尾部结果数（折叠时附 `· +M`） | 允许/屏蔽域名芯片 + 链接列表（无 `Links:` 行或 `No links found.` 显示 `没有找到结果`；`> 4` 条时默认折至 **4 条完整行 + 第 5 条上半截** 且仅挂载前 5 条 favicon，点底部 `展开 / 收起` 看全量并消隐 `· +M`） |
| 13 | `cloud_pull`, `cloud_push`, `copy` | `拉取云端文件` / `推送到云端` / `复制文件` | `CloudDownload` / `CloudUpload` / `Copy` | `source`（复制写 `source → target`）+ 范围徽章（`文件空间`/`会话附件`）+ 直播 `N%` | 新增/更新/未变/失败四项计数 + 文件路径清单 + 自动建沙箱提示 |
| 14 | `move` | `移动文件` / `移动目录` | `ArrowRight` | `source → target` + 范围徽章 | 覆盖标记与移动文件计数 |
| 15 | `delete`, `delete_file` | `删除文件` / `删除目录` | `Trash2` | `displayPath` + 范围徽章 + `N 个文件` | 纯单行表头（无 `.tool-details`） |
| 16 | `get_download_url`, `file_download_link` | `生成下载链接` | `Link` | `path` + 范围徽章 | 仅对安全 `http(s)://` 或应用相对 `/api/` 渲染可点链接、主机名与有效倒计时/永久标签 |
| 17 | `get_object_info`, `file_info` | `查看云端文件信息` / `查看文件信息` | `Cloud` | `path` + 范围徽章 | 文件体积、MIME 类型、`mod_time`、`file_id` |
| 18 | `delete_object` | `删除云端文件` | `Trash2` | `path` + 范围徽章 | 纯单行表头（无 `.tool-details`） |
| 19 | `use_environment`, `environment(switch\|create)` | `切换环境` / `新建临时环境` | `id` 以 `m-` 开头用 `Laptop`，否则 `Server` | 已配对电脑名（未回包前按 `m-` 前缀查本地设备表）或环境名 | 目标环境名称、系统架构/镜像名、工作目录、在线状态；挂载受控时在同卡下方衔接 `T-21` `GateApprovalCard` |
| 20 | `query_environments`, `environment(list)` | `查看环境` | `Layers` | `environmentId` 或 `全部会话` | 环境清单列表，高亮当前焦点 `currentId` 及各环境运行/在线态 |
| 21 | `preview` | `预览` | `Globe` | `title` 或 `:port` | 表头下方常驻渲染预览入口卡片（收起态亦可见），点击签发 `open-ticket` 并在 Custom Tabs 打开 |
| 22 | `activate_skill` | `启用技能` | `Zap` | `name` | 带资源包技能展示技能目录与附属文件列表；纯指令技能为单行无详情体 |
| 23 | `TaskStop` | `停止后台任务` | `Square` | 停 Monitor 写 `Monitor · 已取消` 或 `Monitor · 已结束（<原因>）`；停后台任务写 `<tool> · <状态>`；未回包写 `shortId` | 会话命令停止时复用命令输出尾块；其余纯单行 |
| 24 | `AskUserQuestion`, `ask_user_question` | `向你提问` | `MessageQuestion` | 单题时内联显示题干 | 见 `T-20` `AskUserCard`（待答期强制展开并隐藏折叠箭头） |
| 25 | `Agent` | `session_id` 非空写 `发消息`，否则 `子 Agent` | `AgentSymbol(12.dp)` | `description` + 运行中 `第 N+1 步`（前台取 `tool_progress.round`，转后台取任务 `rounds`；非正常结束显 `达到步数上限`/`已取消` 琥珀标或 `出错` 红标；后续唤醒显 `子代理继续运行中` / `本轮结束时仍有后台工作`）+ 表头右侧 `打开子会话`（仅同树匹配 `origin.spawned_by_tool_call_id` 或续接 `session_id` 出现后渲染） | 两块默认折叠的 `ToolInnerFold`：`任务说明`（发消息为 `消息内容`）与最终 `<result>` Markdown 回复 |
| 26 | `ListSessions`, `ReadSession`, `SendMessage` | `列出会话` / `读取会话` / `发送消息` | `LayoutList` / `BookOpenText` / `MessageSquare` | `N 个会话` / `会话名 · N 轮` / `@目标 · 已排队` | `ListSessions` 左对齐会话名 + 右侧静态直立图钉；`ReadSession` 用 `AgentSymbol`/用户图标 + `:` 渲染对话摘录；`SendMessage` 无摘要直接显正文（`>3` 行/`300` 字内层折叠），有摘要时摘要常显、正文默认折叠 |
| 27 | `Monitor`, `MonitorList`, `MonitorOutput` | `创建 Monitor` / `查看 Monitor` / `查看 Monitor 输出` | `Eye` | `Monitor`: 说明 + 节拍（`每 10 分钟` / `· 一次` / 汉字日期 `定时 12月5日 09:00` 防数字粘连；失败未建成时不写节拍）；`MonitorList`: `N 个`；`MonitorOutput`: `字节 from–to` | `Monitor`: 任务、检查命令（超长内层折叠）、首次检查/定时、到期时间；`MonitorList`: 逐行说明 + 状态 + 已触发次数 + 末次错误；`MonitorOutput`: 轮转说明 + 输出井 |
| 28 | `generate_image` | `生成图片` | `Image` | 模型名或提示词摘要 | 表头下常驻展示 `ChatImagesGroup`（含生成骨架与解码落图）；展开详情展示原始提示词、改写提示词、比例/分辨率参数与参考图缩略图 |
| — | **未识别工具 / 非契约结果降级** | 原始 `tool.name` | `Wrench` | 简短键值摘要 | `ToolCallRawDetails`：沉入 `.tool-code-well` 的输入/输出块（超长内层折叠）；**表头绝不放 `</>` 按钮**，无损原文统一经长按消息菜单「工具原文」打开 `ToolSourcePane` |

### `T-19` 统一原位工具错误条 `ToolCallFailureBar`

- [x] **`T-19` 统一原位工具错误条 `ToolCallFailureBar`**
- **Web 基线**：`web/src/components/chat/toolCall/toolFailure/ToolCallFailureBar.vue`、`web/docs/behavior/tools-and-thinking.md` §1。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/chat/tools/ToolCardPrimitives.kt`（含 `ToolCallFailureBar`）
- **精确布局与单实例不变量**：
  - 错误提取优先级：`backgroundTask?.failureReason` → `(toolCall.status == Error) ? toolCall.error` → `extractToolResultError(parsedResult)`（即 `{"error":"..."}`）。
  - 挂载在表头下方、`.tool-details` **之外**（同一组件实例原位切换形态，严禁在收起态与展开态各挂一个 `liveRegion` 造成双份残影）：
    - **外层收起态**：`padding(top = 6.dp)`，圆角 `8.dp`，底色 `tokens.dangerSoft`，内边距 `horizontal = 10.dp, vertical = 4.dp`，`Row(spacedBy(6.dp))`：`AlertCircle(12.dp, tokens.dangerInk)` + 单行尾部截断文本（`11sp/16sp` mono `tokens.dangerInk`, `maxLines = 1`）。
    - **外层展开态（或 `ToolSourcePane` `framed = true`）**：`padding(top = 8.dp)`，圆角 `8.dp`（`framed` 为 `12.dp`），内边距 `horizontal = 10.dp, vertical = 6.dp`，`AlertCircle(14.dp, tokens.dangerInk)` + 完整多行可换行可复制文本（`12sp/18sp` mono `tokens.dangerInk`）。
  - 无详情体的纯报错卡片不挂载空 `.tool-details`，点击表头直接切换本错误条的单行/多行形态并触发 `tactile.branchSwitchTick()`。

### `T-20` 模型交互提问卡 `AskUserCard`（单选/多选/自由输入/在场租约与只读终态）

- [x] **`T-20` 模型交互提问卡 `AskUserCard`（单选/多选/自由输入/在场租约与只读终态）**
- **Web 基线**：`web/src/components/chat/toolCall/ToolCallAskUserView.vue`、`AskUserCountdown.vue`、`useAskUserCard.ts`、`useAskUserPresence.ts`、`web/docs/behavior/runs.md` §6。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/chat/tools/AskUserCard.kt`
- **精确布局、心跳协议与状态矩阵**：
  - **待答强制展开**：`status == Pending` 期间强制展开卡片并隐藏表头折叠箭头（结算后保持展开以便阅读结果）；首次到达前台时触发 `tactile.questionNudge()`（`115ms` 双脉冲轻推）；`Cancelled` / `Superseded` 终态整体 `alpha = 0.7f`。
  - **服务端截止与无人查看倒计时条**：
    - 在场判定（`watching`）：App 处于前台 `Lifecycle.State.RESUMED`、当前正显示该 `branchId`、且最近 `ASK_USER_IDLE_MS = 60_000ms` 内有触控/键盘交互；在场时每 `ASK_USER_HEARTBEAT_MS = 10_000ms` 向 `POST /api/questions/{questionId}/presence` 发送 `{ client, seq: ++seq, watching: true, engaged }`，切后台、满 60s 空闲或卸载时立即发 `watching: false`。
    - 倒计时条**仅在 `pending && !watching && !engaged`**（无人查看且未开始作答）时显现：文案 `无人查看，到时将不作答继续` + `Ns`（`11sp` mono `tabular-nums`）+ `3.dp` 进度条；剩余 `<= 15s` 切为 `tokens.warn` / `tokens.warnInk`。**倒计时归零绝不自动提交答案**，仅切文案为 `无人作答，正在跳过…`，静候服务端 `TOOL_CALL_RESULT` 裁决。
  - **题目与选项几何（题间 `12.dp`）**：
    - 题头：可选分类芯片（`11sp tokens.accent`, `tokens.accentFill1` 底，`4.dp` 圆角，`padding(6.dp, 2.dp)`）+ 题干（`14sp/22sp/500 tokens.ink`）+ 多选题尾注 `可多选`（`11sp tokens.ink3`）。
    - 预设选项行（间距 `4.dp`）：圆角 `8.dp`，内边距 `8.dp`，未选底色 `tokens.fill1`，选中底色 `tokens.accentFill1` + `1.dp tokens.accent.copy(alpha = 0.45f)` 内描边；左侧 `12.dp` 单选圆环 / 多选 `3.dp` 圆角方框（选中实心 `tokens.accent`）；右侧选项标题 `12sp/500 tokens.ink` + 说明 `11sp/20sp tokens.ink3`；单选选中项若带 `preview` 代码片段，在下方展开 `maxHeight = 240.dp` 等宽预览井。
    - **自定义自由输入项（「其他」）**：内嵌圆角 `8.dp`、`tokens.field` 底色的 `BasicTextField`（占位 `其他，输入你的回答`，上限 `2000` 字，`12sp tokens.ink`）；输入非空自动勾选「其他」（单选下互斥取消预设项）；全部题目已答时按软键盘提交或物理 `Enter`（非 IME 组合态 `composition == null`）直接触发提交；只读终态下仅当用户曾填写「其他」时展示该行。
  - **提交、草稿恢复与 5 种终态**：
    - 右下 `提交` 按钮（圆角 `8.dp`，`padding(horizontal = 12.dp, vertical = 6.dp)`，`12sp/500`，`tokens.accent` 底 + `tokens.onAccent` 字，未答完禁用 `alpha = 0.45f`）：点击触发 `tactile.sendLanding()`，持久化未确认作答至本地恢复表后幂等重试 `POST /api/questions/{questionId}/answer` `{ selections: [{ labels, other? }] }`（HTTP `404/409` 视为已由服务端结算，按流/历史收敛并清理恢复记录）。
    - 结算文案：`Answered` → `已回答`（高亮已选项，未选项 `alpha = 0.6f`）；`TimedOut` → `无人作答，模型已自行判断继续`（**严禁替用户勾选任何默认项**）；`Cancelled` → `已取消`；`Superseded` → `你发送了新消息，此问题已关闭`；提交失败 → 红字 `提交失败，请重试`。

### `T-21` 挂载与工具权限审批卡 `GateApprovalCard`

- [x] **`T-21` 挂载与工具权限审批卡 `GateApprovalCard`**
- **Web 基线**：`web/src/components/chat/toolCall/ToolCallGateView.vue`、`useToolGateReveal.ts`、`web/docs/behavior/runs.md` §6。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/chat/tools/GateApprovalCard.kt`
- **精确安全文案、按钮序与折叠终态**：
  - 紧贴受控工具卡（如 `切换环境` 挂载个人电脑）下方，共处同一气泡表面，顶部分隔 `1.dp tokens.line`（`padding(top = 8.dp, bottom = 12.dp)`）。
  - **待审批展开态**：
    - 顶行：`ShieldQuestion(14.dp, tokens.accent)` + `(prompt.header ?: "需要你的确认")`（`12sp/500 tokens.ink2`）+ `系统确认` 徽章（`11sp`, `tokens.accentFill1`/`tokens.accent`, `4.dp` 圆角）。
    - 主问题：顶距 `12.dp`，`14sp/22sp/500 tokens.ink`（**100% 取自服务端下发的 `prompt.question`，严禁读取模型工具参数伪造提示**）；可选 `prompt.detail`（顶距 `4.dp`, `12sp/20sp tokens.ink3`）。
    - 底部决策栏（顶距 `16.dp`）：左侧显示离场倒计时 `无人查看，到时将默认「<defaultLabel>」`（在场心跳同 `T-20`）；右侧操作按钮组（间距 `8.dp`，每钮 `minWidth = 72.dp, height = 36.dp` 扩 `44.dp` 热区，圆角 `8.dp`，`12sp/500`）——保守默认项（拒绝/取消）固定在左（`tokens.surface` 底 + `1.dp tokens.line` 描边 + `tokens.ink`），唯一授权批准项在右（`tokens.accent` 底 + `tokens.onAccent`）；点击发 `POST /api/questions/{questionId}/answer` `{ verdict: { approve: true, scope: "session" } }`（或 `{ approve: false }`）并触发 `tactile.sendLanding()`。
  - **结算原地单行折叠态**：审批落定后沿 `MochyMotion.layout` 收起分隔线与按钮区，原地化为单行结论：`ShieldCheck(14.dp, tokens.okInk)` + `已允许`（或 `ShieldX(14.dp, tokens.ink3)` + `已拒绝` / `超时驳回` / `已取消` / `你发送了新消息，此问题已关闭`，`12sp tokens.ink2`）。

---

## §5 对话图片与全屏暗底灯箱（Chat Images & Full-Screen Lightbox）

### `T-22` 对话图片容器 `ChatImagesGroup`（`240dp` 方框、极长/全景裁切、后台解码与代理续签回退）

- [x] **`T-22` 对话图片容器 `ChatImagesGroup`（`240dp` 方框、极长/全景裁切、后台解码与代理续签回退）**
- **Web 基线**：`web/src/components/chat/image/ChatImages.vue`、`imageShape.ts`、`useImageSources.ts`、`liveImagePreload.ts`、`web/docs/design-system.md` §7、`web/docs/behavior/composer.md` §3、`web/docs/behavior/scroll.md` §1。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/chat/media/ChatImagesGroup.kt`, `ChatImageTile.kt`, `ChatImageGeometry.kt`, `features/chat/transcript/MessageBubbleRow.kt`
- **精确尺寸、裁切与加载回退链**：
  - **排版位置不变量**：助手图片条紧跟自身正文气泡（间距 `4.dp`），**永远位于 `RunTroubleRow` 与报错行上方**；用户图片位于自身文字气泡上方（间距 `4.dp`），右对齐；同一消息的多张图片纵向排列（间距 `8.dp`，**严禁裁成 2×2 或九宫格正方形网格**，仅 `1/2/3` 张时纵向完整按各自比例展示，`> 3` 张时启用 `T-23` 倾斜叠摞）。
  - **单图方框与不放大规则**：
    - 最大边界方框 `boxSize = min(240.dp, availableColumnWidth * 0.80f)`（窄列或旁站「叠起」按钮时按剩余宽度等比缩小让位，绝不溢出）。
    - 原图按真实宽高比等比缩入 `boxSize × boxSize`，**比方框小的图保持原像素尺寸绝不放大**；若宽高均 `< 48.dp`，居中置于 `48×48.dp` `tokens.fill1` 最小可点框内。
    - **极端长宽比 `2.5:1` 裁切**：宽高比 `> 2.5f` 按 `2.5 : 1` 居中横向裁切（`ContentScale.Crop`, `Alignment.Center`），右下角 `8.dp` 处贴暗底白字角标 `全景`；高宽比 `> 2.5f` 按 `1 : 2.5` 顶部对齐纵向裁切（`Alignment.TopCenter`），右下角贴 `长图` 角标（角标样式：`mediaScrim` `rgba(0,0,0,0.62)` 底、`4.dp` 圆角、`padding(horizontal = 8.dp)`、`11sp` 纯白字）；`numbered && count >= 2` 时左上角 `8.dp` 贴序号标 `1..N`（`10sp/600 tabular-nums`）。
    - 外框：`RoundedCornerShape(12.dp)`，`1.dp tokens.edge` 描边，底色 `tokens.fill1`。
  - **流式到达后台预解码（`LiveImagePreloader`）**：
    - `generate_image` 生成期间先按 `generatingParams.aspectRatio` 渲染 `1..4` 个圆角 `12.dp` 骨架框（居中 `Image 20.dp tokens.ink3@0.6f`）。
    - 直播流中到达的图片先在 IO 线程拉取完整字节并经 `BitmapFactory.decodeByteArray` 解出真实宽高后再挂载替换占位（无占位的纯多模态图片最多等待 `1500ms` 超时后边下边显）；图片区高度仅由单一布局弹簧 `MochyMotion.layout` 原地展开并做底缘纵向裁剪，绝不向下刺穿底部输入框玻璃层。
  - **签名续签与鉴权代理回退链**：
    1. 优先直连已有签名 `url`。
    2. 链接缺失或 HTTP `401/403/404` 加载失败时，按同一 `branchId` 将 `attachment:/...` 引用以 `64` 个为上限合批请求 `POST /api/branches/{branchId}/attachments/resolve` `{ refs }` 续签。
    3. 若续签无可用直链或直链仍不可达（如对象存储内网隔离），立即携带当前会话身份请求一次 `GET /api/branches/{branchId}/attachments/content?ref={attachmentUri}` 读取原始字节，并在缩略图、正文与 `ImageLightboxOverlay` 间共享内存/磁盘缓存（离开分支时取消在途请求并释放临时缓存）。
  - **特殊与异常态**：`deleted == true` 显示 `minHeight = 48.dp` 占位条 `FileQuestion(16.dp)` + `[附件已删除]`；最终失败显示 `图片加载失败` + `刷新` 按钮；部分成图或历史大图过滤时在组底显示 `AlertCircle(14.dp, tokens.warnInk)` + `实际生成 X / Y 张` 或 `本轮有 N 张历史图片因大小限制未发送给模型`。非图片会话文件由 `MessageFileAttachments` 渲染图标 + 文件名 + 大小芯片，点击进 `FilePreviewPane`。

### `T-23` `> 3` 张图片倾斜三卡扇形叠摞与单弹簧同步展开

- [x] **`T-23` `> 3` 张图片倾斜三卡扇形叠摞与单弹簧同步展开**
- **Web 基线**：`web/src/components/chat/image/ChatImages.vue`、`useImageFoldMotion.ts`、`imageFold.ts`（`FOLD_AFTER = 3`）、`web/docs/motion.md` §4「多张图叠起和展开」。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/chat/media/ChatImagesGroup.kt`
- **精确叠摞几何与弹簧插值**：
  - **启用与默认态**：当单条消息图片数 `> 3` 且全部图片已解码落位时启用；最新一轮（从最新可见用户消息起算）默认展开，历史更早轮次默认叠起；用户手动点过「叠起 / 展开」后以手动状态为准（跨 `LazyColumn` 回收保留）。
  - **旁侧切换钮**：助手图置于**第 1 张图右侧**（间距 `12.dp`），用户图置于**第 1 张图左侧**，垂直方向与**第 1 张图底缘齐平**（从骨架阶段 `totalSlots > 3` 起即预留按钮列宽，防止落图瞬间首图横向跳缩）；视觉高 `24.dp`（触控区向上扩至 `44.dp`，不向下扩以免挡第 2 张图），圆角 `8.dp`，`tokens.fill1` 底，`12sp tokens.ink2`，文案 `叠起` / `展开`。
  - **三卡扇形叠摞坐标（同一组图片节点连续插值，非两套替换节点）**：
    - `index == 0`（最上层）：保持原单张尺寸，偏移 `(0.dp, 0.dp)`，旋转 `0f°`，角标叠显 `N 张`（随 `unfold` 增大淡出）；
    - `index == 1`（中垫层）：叠起态偏移 `(-4.dp, +6.dp)`，旋转 `-4f°`；
    - `index == 2`（底垫层）：叠起态偏移 `(+10.dp, +4.dp)`，旋转 `+6f°`；
    - `index >= 3`：叠起态藏于底层 `alpha = 0f`（禁用命中），随展开同步淡入。
  - **单一高度弹簧驱动**：整块总高度走标准 **`MochyMotion.layout`**（`response = 260ms, damping = 1.0f`，**不按距离放大周期**，4 张图约 `430ms` 落定），由实时高度线性换算 `unfold in 0f..1f` 同步驱动每张图的位移、倾角、透明度与旁侧按钮位置；中途再次点击携带当前速度平滑折返；点击展开瞬间调用 `stickToBottom.detach()`，使图片在原地向下摊开而不把上方对话顶走。

### `T-24` 全屏暗底灯箱 `ImageLightboxOverlay`（双指缩放、`MediaStore` 保存、系统分享与引作参考图）

- [x] **`T-24` 全屏暗底灯箱 `ImageLightboxOverlay`（双指缩放、`MediaStore` 保存、系统分享与引作参考图）**
- **Web 基线**：`web/src/components/chat/image/ImageLightbox.vue`、`useImageReference.ts`。
- **分类**：`ANDROID-NATIVE-R2-07`（视觉文案 100% 对齐 Web，手势、无权限 `MediaStore` 存相册与 `Intent.ACTION_SEND` 采用 Android 15/16 原生实现）
- **目标文件**：`shared/media/ImageLightboxOverlay.kt`, `LightboxZoomablePage.kt`, `MediaShareSaver.kt`
- **精确布局、手势与系统桥接**：
  - **Layer 3 全屏暗色作用域**：铺满全屏（穿透状态栏与手势条），强制绑定深色媒体色板，`mediaScrim`（`rgba(0,0,0,0.70)`）+ `10.dp` 背景模糊（`reducedTransparency` 退回纯深炭实底），挂载 `PredictiveBackHandler` 支持边缘侧滑缩小关闭。
  - **顶栏（`padding(horizontal = 16.dp, vertical = 12.dp)` + `statusBarsPadding()`）**：
    - 左侧来源说明（`12sp/500` 白字单行）：`tool_read` 或含 `sourceRef` 写 `视觉缩放预览（≤2000px / 512KB）`；`composer` 写 `待发送图片`；`user` 写 `原始附图`；助手图写 `原图 · <modelName> · <params>`（无模型名写 `完整原图`）；多图时次行显示 `"${index + 1} / ${items.size}"`（`11sp tabular-nums` 暗色 `ink3`）。
    - 右侧：`44×44.dp` 关闭圆钮（`X 18.dp`）与原生分享圆钮（`Share2 18.dp`，通过 `FileProvider` + `Intent.ACTION_SEND` 拉起 Android 系统分享面板）。
  - **中央交互舞台（`ZoomableImageCanvas`）**：
    - `1x` 下 `HorizontalPager` 左右滑页（附左右 `44.dp` 翻页圆钮，切换触发 `tactile.branchSwitchTick()`）+ 垂直下拉跟手缩放背景透明度松手关闭；
    - 支持双击在 `1x` 与 `2.5x` 间弹簧切换、双指捏合 `1x..5x` 连续缩放及放大态惯性平移（边界碰撞后自动把边缘横向滑动交还给 `HorizontalPager`）。
  - **底栏（`padding(horizontal = 16.dp, vertical = 12.dp)` + `navigationBarsPadding()`）**：
    - **`保存`** 胶囊钮（高 `36.dp` 扩 `44.dp` 热区，`Download 15.dp` + `保存`）：优先复用已下载字节，通过 `ContentResolver.insert(MediaStore.Images.Media.EXTERNAL_CONTENT_URI, ContentValues(... RELATIVE_PATH = "Pictures/Mochy", IS_PENDING = 1 -> 0))` 免运行时存储权限直接写入系统相册，触发 `tactile.sendLanding()` 并在下方显示 `2400ms` 状态字 `已保存到相册`（失败显示 `保存失败，请重试`）。
    - **`引作参考图`** 主胶囊钮（`source != Composer` 时显示，实心浅底深字 `primaryButtonBg`/`primaryButtonFg`，`Quote 15.dp` + `引作参考图`）：点击将 `quotableRef`（缩放预览取原图 `sourceRef`，其余取 `ref`）推入当前 `ComposerBar` 附件条、关闭灯箱并自动调用 `composerFocusRequester.requestFocus()`（若附件已删除或未入库则禁用并提示原因）。

---

## §6 运行故障、收件箱排队、草稿路由交接与黏底滚动物理

### `T-25` 回复下方单行故障与切渠道控件（`RunTroubleRow` + `ChannelPickerPopup`）

- [x] **`T-25` 回复下方单行故障与切渠道控件（`RunTroubleRow` + `ChannelPickerPopup`）**
- **Web 基线**：`web/src/components/chat/RunTrouble.vue`、`ChannelPicker.vue`、`TroubleAttempts.vue`、`web/docs/behavior/runs.md` §3。
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R1`（`ChannelPickerPopup` 采用 `.workspace-popover` 磨砂浮层）
- **目标文件**：`features/chat/transcript/RunTroubleRow.kt`, `ChannelPickerPopup.kt`
- **精确布局、文案与动作契约**：
  - 紧贴助手气泡（及图片条）下方 `4.dp`（左偏移 `4.dp`，最大宽 `95%`），**无卡片外框、不触发消息长按菜单**。
  - 状态标题行（`12sp tokens.ink3`，活跃重试态轻微呼吸，可点 `ChevronRight 12.dp` 展开历次尝试详情 `TroubleAttempts`）：
    - `电脑连接中断，等待重连` / `电脑已重连，正在重试`
    - `等待首字响应较慢（已超过 Ns）` / `等待首字响应较慢`
    - `请求失败，重试中 k/N · Ns`（每 `250ms` 刷新 `tabular-nums` 倒计时） + 最新 1 条 `12sp tokens.dangerInk` 报错
    - `已从 X 切换到 Y`（可带 `（首字较慢）` / `（首字超时）`） / `N 次重试后恢复` / `电脑连接中断后已恢复`
    - `X 请求失败` / `当前模型所有渠道请求失败，本轮已停止` / `请求失败，本轮已停止`
  - **可操作胶囊行**（仅当该行属于当前页面可干预的活跃运行或分支末尾已停止运行 `actionable == true` 时显示；高 `24.dp` 扩 `36.dp` 热区，`12sp`）：
    - 活跃重试中：`立即切换至下一渠道` + `指定渠道 ⌄` → 调 `POST /api/branches/{branchId}/switch-channel` `{ to?, from }`。
    - `channel_failed` 停止：`切换至下一渠道`（主实底）+ `重试当前渠道` + `指定渠道 ⌄` → 调 `POST /api/branches/{branchId}/continue` `{ switch_channel: true, channel? }`。
    - 全部渠道失败或其他停止：`继续`（主实底）+ `渠道设置`（直跳设置 › 渠道分区）。
  - **`ChannelPickerPopup`**：宽 `224.dp`、圆角 `12.dp` `.workspace-popover`，拉取 `GET /api/models/{modelId}/route` 展示全部绑定渠道及右侧状态（`当前` / 不可用原因禁用 / `刚失败` `tokens.dangerInk` 允许重选）。

### `T-26` 运行中收件箱排队条 `QueuedTurnsStrip`（立即发送、延后送达、撤回回填编辑）

- [x] **`T-26` 运行中收件箱排队条 `QueuedTurnsStrip`（立即发送、延后送达、撤回回填编辑）**
- **Web 基线**：`web/src/components/chat/QueuedTurns.vue`、`sessionInbox.ts`、`useQueuedHandoff.ts`、`web/docs/behavior/runs.md` §7。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`domain/chat/InboxModels.kt`, `features/chat/composer/QueuedTurnsStrip.kt`
- **精确排队协议与控制矩阵**：
  - **位置与样式**：置于滚动消息列表尾部、`DraftRouteHintRow` 之前，底色 `tokens.fill1` 通栏贴边；顶置 `1.dp` 虚线（`tokens.ink3@0.35f`）+ `还没发出 · 运行中排队`（`12sp tokens.ink2`）。
  - **单条排队消息**：右对齐，`48×48.dp` 降饱和图片缩略图（`alpha = 0.7f`）+ `12dp/4dp` 用户尾角半透气泡（`tokens.surface@0.6f`, `14sp tokens.ink2`，最多 6 行）+ 配置差异摘要（若排队项冻结的模型/模式与当前输入框不同，`11sp tokens.ink3`）+ 右下方控制行：
    - 左侧状态字：`下一步送达` / `本轮结束后发送` / `立即发送中` / `发送中` / `撤回中` / `发送状态待确认`；
    - 右侧 4 枚 `28×28.dp`（扩 `40.dp` 热区）圆形动作钮：
      1. **重试确认（`RefreshCw`）**：仅网络失败 `Uncertain` 时显示，携带**同一个幂等 `submission_id`（`key = "inbox_${UUID}"`）** 重发 `POST /api/branches/{branchId}/messages` `{ key, queue: true, deliver, message, agent? }`。
      2. **立即发送（`Zap`）**：调用 `PATCH /api/inbox/{itemId}/delivery` `{ "deliver": "now" }`（将正在执行的前台工具转后台并立即把该消息送入下一轮模型调用；纯画图运行中禁用），触发 `tactile.sendLanding()`。
      3. **本轮结束后发送（`ListEnd`）**：在 `"run_end"`（高亮 `tokens.accentFill1`）与 `"next_call"` 间切换 `PATCH /api/inbox/{itemId}/delivery`，触发 `tactile.branchSwitchTick()`。
      4. **撤回并回填编辑（`ArrowDownToLine`）**：调用 `DELETE /api/inbox/{itemId}`，撤回成功后将该条文字与图片**插到当前输入框正在输入草稿的最前面**（`restoreQueuedInput`）并保持输入框可立即修改重发！
  - **离线收敛保护**：重连后快照报 `delivered` 但消息历史尚未刷出对应用户气泡前，保留原占位外观并仅禁用操作钮，待历史加载落位后无缝交接，绝不闪烁消失再弹出。

### `T-27` 草稿渠道路由预览 `DraftRouteHintRow` 与发送三点原地展开交接

- [x] **`T-27` 草稿渠道路由预览 `DraftRouteHintRow` 与发送三点原地展开交接**
- **Web 基线**：`web/src/components/chat/DraftRouteHint.vue`、`useModelRoute.ts`、`useQueuedHandoff.ts`、`web/docs/behavior/composer.md` §5。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`domain/session/ChannelModels.kt`（`formatDraftRouteHint`）, `features/chat/composer/ComposerResponderMenu.kt`
- **精确查询时机、文案与交接动效**：
  - 仅在输入框由空变为有草稿内容且用户配过自有渠道时请求 1 次 `GET /api/models/{modelId}/route`（草稿期间切换模型立即废除旧结果并保位重查；请求失败静默不显示）。
  - 渲染于消息列表最末尾（右对齐）：上方为用户气泡色三点等待胶囊（`12dp/4dp` 右下尾角，`tokens.bubbleUser` + `Bubble` 阴影，以 `scale 0.4f -> 1f` `MochyMotion.pop` 弹出），下方 `4.dp` 为 `12sp tokens.ink3` 路由说明（延迟 `80ms` 上浮淡入）：
    - `将使用 <via>` / `将沿用 <via>（缓存期内）` / `将从 <firstSkipped> 切换到 <via>` / `<firstSkipped> 不可用，当前模型没有可用渠道`（轻点可查看跳过原因）。
  - **发送原地交接（`handOff`）**：非排队的带文字普通发送触发瞬间，新用户消息行继承该提示行占用的高度，新用户气泡直接从这枚三点胶囊原地扩宽长高，旧渠道说明文字在底层向下轻落 `6.dp` 按 `MochyMotion.fade` 消散，上方历史气泡零抖动。

### `T-28` 黏底滚动状态机 `StickToBottomState`、虚拟列表上方偏移暂扣、`24dp` 溶出遮罩与 `WindowInsetsAnimationCompat` 跟手收键盘

- [x] **`T-28` 黏底滚动状态机 `StickToBottomState`、虚拟列表上方偏移暂扣、`24dp` 溶出遮罩与 `WindowInsetsAnimationCompat` 跟手收键盘**
- **Web 基线**：`web/src/components/chat/messageBubble/useStickToBottom.ts`、`useHeldScrollOffset.ts`、`useUpwardHistoryPagination.ts`、`web/docs/behavior/scroll.md` §1–§3。
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R2-08`
- **目标文件**：`features/chat/transcript/TranscriptScrollBehavior.kt`, `TranscriptScrollMath.kt`, `ChatTranscriptList.kt`, `shared/navigation/ImeInsetsModifiers.kt`
- **精确状态机与滚动/IME 物理契约**：
  - **用户真实输入门控**：仅当 `NestedScrollConnection` 捕获到 `NestedScrollSource.UserInput`（真实手指拖拽移动，静止按住与点击气泡不算）时才允许改变跟随状态；工具卡折叠/展开或图片测量引起的被动布局钳位**绝不脱离跟随，也绝不把停在近底阅读的用户静默吸回底部**。
  - **脱离与重吸附阈值**：
    - 用户手势向上推（看历史）**立即脱离跟随**（哪怕距底不足阈值也脱离）。
    - 用户向下滑至距底 `<= REATTACH_SLACK (48.dp)` 或触底，或点击 `BackToBottomButton` / 切换会话，才重新进入黏底跟随；近底判定阈值 `COMPACT` `400.dp`、`REGULAR` `220.dp`。
    - **只跟长高、不跟缩短**：生成增长时逐帧平滑贴底（滞后不超过末行下方 `followRoom = 24.dp`）；思考或工具块收起变矮时保持下方视口静止；屏幕末尾存在等待三点或 `StallPillRow` 时暂停追随动画防三点跳动。
  - **惯性中断与多帧落底稳定（`forceToBottom`）**：若点击回底或打开会话时 `LazyListState` 仍在惯性滑行（fling），先调用 `scroll { }` 零位移抢占终止残余惯性速度，再滚至底端并在随后最多 `SETTLE_MAX_FRAMES = 8` 帧内容排版增高期间持续锚定底部（中途检测到新的用户上滑立即中止）。
  - **虚拟化常驻钉选与上方尺寸暂扣**：
    - `LazyColumn` 始终保活钉选：末尾行、正在播放入场或打字机的行、含待答 `AskUserCard`/`GateApprovalCard` 的行、正在编辑的行；按消息 ID 缓存实测像素高度防止历史重同步长度跳变。
    - 读者正在触摸或惯性滚动期间，视口上方行的高度变化先暂扣在顶部 `heldSpacer` 补偿量中，待手势与惯性彻底空闲（idle）后一次性合并写回滚动偏移；首屏内容不足以滚动且仍有更早历史时，自动向前请求 `GET /api/branches/{branchId}/messages?before={no}` 直至可滚或取尽。
  - **视口净空、`24dp` 底部线性溶出遮罩与半开桌面姿态**：`contentPadding` 顶部为 `statusBarTop + 58.dp`、底部为 `bottomExtraClearance`，左右按统一测量顺序（先施加外侧水平边距与垂直遮挡铰链避让留白，再将可用内容列宽度上限钳位在 `784.dp` 并居中）排布；**Flip 水平 `HALF_OPENED` 半开桌面姿态（`isTabletopHalfOpened == true`）聊天上下分屏已全面落地并与 iOS 达成完整对等**——在单一稳定 `Column` 内将消息流置于折痕上半屏（净可用高 `>= 140.dp`）、中间保留物理折痕净空（零厚折痕上下各补 `6.dp`）、底部 `ComposerBar` 落于扣除底部安全区与实时 IME 后的折痕下半屏（净可用高 `>= 148.dp`），当空间收紧（如软键盘弹起导致下半屏不足）不满足双屏阈值时统一平滑回退为单列布局且绝不卸载重挂滚动位置、草稿或输入焦点，同时配合已落地的 `EmptyChatPoster` 与 `MessageMenuOverlay` 折痕避让；在 `LazyColumn` 图层上通过 `Modifier.graphicsLayer(compositingStrategy = CompositingStrategy.Offscreen).drawWithContent` 叠加底部 `24.dp` 高 `BlendMode.DstIn` 线性遮罩（`alpha 1f -> 0f`），使滚入底部 Dock 上沿的消息柔和消融。
  - **`WindowInsetsAnimationCompat` 跟手下滑交互式收起 IME**：在 `ChatTranscriptList` 的 `NestedScrollConnection` 中对接 `WindowInsetsControllerCompat.controlWindowInsetsAnimation(WindowInsetsCompat.Type.ime(), ...)`——当软键盘开启且用户在消息列表向下拖拽时，键盘逐帧 1:1 跟随手指位移平滑下沉（松手按速度投射自动完成收起或弹回），提供与原生系统短信一致的 120Hz 跟手收键盘体验。

### `T-29` 回到底部 `45°` 旋转水滴悬浮钮 `BackToBottomButton`

- [x] **`T-29` 回到底部 `45°` 旋转水滴悬浮钮 `BackToBottomButton`**
- **Web 基线**：`web/src/components/chat/BackToBottomButton.vue`、`web/docs/behavior/scroll.md` §2。
- **分类**：`ANDROID-NATIVE-R1-03`
- **目标文件**：`features/chat/transcript/BackToBottomButton.kt`
- **精确几何形变与四态优先级**：
  - 锚定于滚动视口右下角（右距 `8.dp`，底部 Dock 上方 `6.dp`），仅在 `!arrivedBottom && !isShareMode` 时以 `translationY(8.dp -> 0.dp) + alpha`（`MochyMotion.fade`）显现；外层触控热区 `44×48.dp`（在 `PointerEventPass.Main` 抬手即触发，惯性滚动中百发百中不丢点）。
  - 本体 `34×34.dp` 顺时针旋转 `45°`（内部符号反向 `-45°` 摆正），采用灵动胶囊磨砂玻璃 + `0.5.dp tokens.edge` + `mochyElevation(Elev1)`：
    - `Idle`：四角半径均为 `17.dp`（正圆），下内边距 `0.dp`，内部 `ChevronDown(16.dp, tokens.ink2)`。
    - 非 `Idle`：旋转前右下角半径沿 `MochyMotion.layout` 收尖为 `4.dp`（朝下水滴针尖），整体上抬 `7.dp`。
  - **严格四态优先级（高 → 低）**：
    1. **`Waiting`**（存在待答提问/审批）：叠 `tokens.accentFill1`，前景 `tokens.accent`，图标 `MessageQuestion(16.dp)`，无障碍描述 `等待你回应，回到底部`。
    2. **`Completed`**（读者离开底部期间本轮自然完成）：叠 `tokens.okSoft`，前景 `tokens.okInk`，`2.5.dp` 圆头对勾（`320ms` 路径绘出动画），描述 `已完成，回到底部`。
    3. **`Count(n)`**（新增未读气泡 `n > 0`）：叠 `tokens.runSoft`，前景 `tokens.runInk`，内嵌 `ToolCallFlipCount` 等宽翻牌数字（`> 99` 显示 `99+`），描述 `${n} 个新气泡，回到底部`。
    4. **`Idle`**：中性磨砂玻璃，描述 `回到底部`。

---

## §7 触控长按 `MessageMenu` 与全屏不透明 `ToolSourcePane`

### `T-30` `400ms` 长按 `4%` 下沉编排与磨砂水平菜单 `MessageMenuOverlay`

- [x] **`T-30` `400ms` 长按 `4%` 下沉编排与磨砂水平菜单 `MessageMenuOverlay`**
- **Web 基线**：`web/src/components/chat/messageMenu/MessageMenu.vue`、`sink.ts`、`placement.ts`、`useMessageMenuTrigger.ts`、`web/docs/motion.md` §4「按压下沉」「消息菜单」。
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R1-04`
- **目标文件**：`features/chat/transcript/MessageBubbleChrome.kt`（`messageLongPressSinkDetector`）, `MessageMenuOverlay.kt`
- **精确物理编排与全量动作集**：
  - **`400ms` 按压下沉物理（`MessageSinkModifier`）**：
    - 仅挂载于气泡内容表面（正文、工具卡、对话图片；排除署名头、时间戳与 `RunTroubleRow`）。轻点与起手滚动期间气泡**纹丝不动**。
    - 手指按下位移 `<= 10.dp` 且持续满 **`LONG_PRESS_MS = 400ms`** 的那一帧：
      1. 以触点在气泡内的归一化坐标为 `TransformOrigin`，计算目标缩放比 `sinkScale = max(0.96f, 1f - 8.dp.toPx() / max(widthPx, heightPx, 1f))`（长边最多缩 `8.dp`、幅度封顶 `4%`）。
      2. 气泡沿最硬弹簧 **`MochyMotion.stream`（`92ms`）** 下沉至 `sinkScale`，阴影由 `Bubble` 压实为 `Contact`，同步触发 **`tactile.contextMenuLift()`**，**且 `MessageMenuOverlay` 在同一帧弹出**。
      3. 手指保持按住期间持续维持下沉；手指抬起或手势取消时沿 **`MochyMotion.layout`（临界阻尼零过冲）** 回弹至 `1.0f`。
  - **磨砂玻璃水平条与独立同级箭头（`MessageMenuOverlay`）**：
    - 锚定于触点上方 `24.dp`（顶部安全区 + `16.dp` 放不下时翻至触点下方 `24.dp`），水平居中于触点并钳位在屏边 `16.dp` 安全区内；随背后流式位移实时追踪，锚定行滚出视口时自动收起。
    - 面板壳：`.workspace-popover`（`0.74/0.80` + `20.dp` 背景模糊 + 135° `MochySpecularRim(.Popover)` + `Elev2`），圆角 `14.dp`，内边距 `4.dp`，单行（超宽时分两排宫格）排布 `52×48.dp` 圆角 `10.dp` 动作砖（上 `18.dp` 图标 + `4.dp` + 下 `11sp/14sp/500 tokens.ink` 文案，按下 `tokens.fill2`）。
    - 指向箭头：`12×6.dp` 等腰三角形，**作为与面板同级的兄弟层绘制**并独立套用 `.workspace-popover` 材质（避免面板 `alpha` 动画把箭头变成子 backdrop root），以箭头尖为 `TransformOrigin` 驱动面板 `scale 0.6f -> 1.0f`（`MochyMotion.pop`）+ `alpha`（`MochyMotion.fade`）长出；关闭为瞬时卸载（同原生菜单）。
  - **全量菜单动作与显隐条件**（点选任一项触发 `tactile.branchSwitchTick()`）：
    1. **`复制`**（`Copy`）：消息含非空文本时显示，整段写入 `ClipboardManager` 并弹顶栏提示 `已复制`。
    2. **`选择文本`**（`TextSelect`）：含非空文本时紧随其后；关闭菜单并在该气泡原地激活原生自由文本选区（选词复制后点外部退出选区态）。
    3. **`引用`**（`Quote`）：含文本或可引用图片时显示；将选中文本片段（`> ...` 引用前缀）或图片 `quotedRef` 注入底部 `ComposerBar` 并聚焦输入框。
    4. **`工具原文`**（`Code2`）：触点命中特定单工具卡/文件组行/整组或气泡内含 `toolCalls` 时显示；在 Layer 3 打开 `T-31` `ToolSourcePane` 并定位到命中调用。
    5. **`编辑`**（`Pencil`）：非隐藏用户消息且 `!sendDisabled` 时显示，将原文与原图载入编辑分叉态（确认后经 `POST /api/trees/{treeId}/fork` 创建新分支）。
    6. **`重试`**（`RotateCcw`）：助手消息且所在轮次已定稿、`!sendDisabled` 时显示，重新生成该轮回复。
    7. **`从此分叉`**（`GitBranch`）：已持久化节点且 `!sendDisabled` 时显示，锚定该节点开启新分叉视图准备下一条发言。
    8. **`多选`**（`CheckSquare`）：进入多选长图分享模式并预勾选本条消息（对接分册 02 `ChatShareExport`）。
    9. **`删除`**（`Trash2`, `tokens.dangerInk`）：仅本地发送失败尚未落库的临时轮次显示，移除该失败占位并将文字附件退回输入框。

### `T-31` 全屏不透明工具原文查看器 `ToolSourcePane`

- [x] **`T-31` 全屏不透明工具原文查看器 `ToolSourcePane`**
- **Web 基线**：`web/src/components/tool-source/ToolSourcePane.vue`、`ToolSourceCall.vue`、`sourceLayout.ts`、`ToolSourceLegend.vue`、`web/docs/behavior/tools-and-thinking.md` §2。
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R1`（支持 `PredictiveBackHandler` 侧滑退回）
- **目标文件**：`shared/workspace/ToolSourcePane.kt`
- **精确布局与无损原文契约**：
  - **覆层不透明底板 vs 停靠二层同心卡片（`.inspector-sheet--inset`）**：`COMPACT` 与 `REGULAR_MEDIUM` 档（或详情板宽 `< 760.dp`）全屏覆盖（含状态栏与导航栏内边距），底色强制 `tokens.plateSolid`（**完全关闭背景模糊**，严防背后聊天气泡透出干扰 JSON/代码阅读），挂载 `PredictiveBackHandler` 侧滑返回；`REGULAR_EXPANDED` 且详情板宽 `≥ 760.dp` 时停靠于 `20.dp` 外板右侧的 **`.inspector-sheet--inset` 二层同心抬起卡片**（`12.dp` 圆角 `MochyRadius.Lg` = `20 - 8`，边距 `start = 4.dp, top = 8.dp, end = 8.dp, bottom = 8.dp`，表面 `tokens.inspectorSheet`、降透明 `tokens.raisedSolid`，阴影 `Elev0`，零竖向分割线），此时 `isDocked = true` 下 `ToolSourcePane` 保持 `Color.Transparent` 背板、关闭 `PredictiveBackHandler` 缩放、页头不放左侧 `←` 返回箭头而保留右侧 `✕` 关闭按钮；打开时自动收起软键盘。
  - **48dp 顶栏**：左 `工具原文`（`16sp/24sp/500 tokens.ink`）+ 多调用时 `"${index + 1} / ${calls.size}"`（`12sp tabular-nums tokens.ink3`）；右两枚 `44×44.dp` 圆钮：`Info`（展开/收起 `ToolSourceLegendCard` 显示约定说明）与 `X`（关闭）。
  - **多调用标签栏**（`calls.size > 1` 时横向滚动）：每枚标签 `minHeight = 36.dp`、圆角 `8.dp`：`StatusLamp(6.dp)` + 序号 + 等宽工具名（`maxWidth = 160.dp`）；选中态 `tokens.fill2` + `Elev0` + `500` 字重。
  - **单调用双凹井视图（`ToolSourceCallView`）**：
    - 顶部展示可选中等宽 `call.name`（`14sp/500`）、右侧状态灯与文字、次行 `call.id`（`11sp` mono `tokens.ink3`），有错时挂 `ToolCallFailureBar(expanded = true, framed = true)`。
    - **`输入` 与 `输出` 两座 `.tool-code-well`**（圆角 `12.dp`, `tokens.surfaceCode`，间距 `16.dp`）：
      - 井头：左 `输入` / `输出` + 格式芯片（`JSON` / `JSON · 空格` / `Read` / `文本` / 琥珀色 `已重编码`）+ 流式进行中 `接收中` 徽章；右 `复制` 钮（**严格复制未经任何美化修饰的原始字节字符串**）。
      - 井体（`ToolSourceLayoutEngine`）：屏幕上每个可见字符均忠实对应原文——仅对规范转义的多行 JSON 字符串值在行下展开为 `tokens.surfaceSubtle` 嵌套解码代码块（逆变换恒等于 `JSON.stringify`）；零宽字符与控制字符以不可选中的 `tokens.warnSoft`/`tokens.warnInk` 胶囊徽章标示；直接订阅 `ChatSessionStore` 实时 `ToolCallState`，流式增长时原地追加且**绝不自动抢跳滚动条**。

---

## §8 底部浮动 Dock 与一体化 `.workspace-raised` 输入区（Composer）

### `T-32` `32dp` 无框状态行：`ContextFootnote` 与 `RunActivity`

- [x] **`T-32` `32dp` 无框状态行：`ContextFootnote` 与 `RunActivity`**
- **Web 基线**：`web/src/components/chat/ContextFootnote.vue`、`RunActivity.vue`、`usage.ts`、`web/docs/behavior/runs.md` §5。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/chat/composer/ComposerBar.kt`, `features/chat/composer/ComposerDockStatusRow.kt`
- **精确几何与状态语义**：
  - 高 `32.dp`，水平内边距 `18.dp`，不拦截背后滚动手势，**静止态完全无框透明**（移除整行 `.textGlass()` 灰雾涂抹底色；仅 `MochyTheme.reducedTransparency == true` 时为用量与状态内容绘制 `tokens.plateSolid` 胶囊托底）。
  - **左对齐 `ContextFootnote`（位于最左侧，紧接右侧 `RunActivityIndicator(Modifier.weight(1f))`）**（最近一轮 `input + output` 含思考 token，同轮拆多条只计 1 次；无数据时不渲染，纯展示不可点）：
    - `12×12.dp` 圆环进度（线宽 `1.75.dp`，底轨 `tokens.lineStrong`，无窗口上限时画虚线环；进度弧常态为**中性 `tokens.ink3`**，绝不用亮紫 `tokens.accent`，仅占比 `>= 80%` 或达压缩线时弧与数字升为 `tokens.warn` / `tokens.warnInk`）+ `4.dp` 间距 + 紧凑已用 token 数（如 `21.1k`，不拼 `/ 200k`；完整 `"上下文已用 21.1k / 200k（11%）"` 保留在 `contentDescription` 中）；有缓存命中率时以 `12.dp` 间距并排 `Database(12.dp)` + `4.dp` + 命中百分比（如 `78%`），全部采用 `MochyTypography.meta`（`11sp` 无衬线等宽数字 `tabularNums = true`）。
  - **右侧 `RunActivity`**：
    - `20×20.dp` 符号槽：压缩中渲染 `CompactSymbol(19.dp, working = true)`，其余渲染 `AgentSymbol(19.dp)`（按会话 `scope` 隔离，切会话绝不误播上一会话的 `^^` 完成或 `><` 失败表情；用户主动停止归 `Rest` 静止态）。
    - 状态短语优先级：`后台任务仍在运行` > `本轮运行失败` / `本轮已停止` / `本轮运行已中断` > 渠道 `retryHint` > `正在等待你的回复`（固定文案无省略号，计时照走）> `<actorName> 正在 <verb>...`（运行中 `3400ms` 微幅呼吸；流断线重连时仅将 `<verb>` 换为 `重连`，绝不把重连渲染成 Agent 报错）+ 右侧 `12sp/500 tabular-nums tokens.ink3` 秒表。

### `T-33` `.workspace-raised` 一体化 `ComposerBar`（无模糊抬起层、自增高 `BasicTextField` 与草稿迁移）

- [x] **`T-33` `.workspace-raised` 一体化 `ComposerBar`（无模糊抬起层、自增高 `BasicTextField` 与草稿迁移）**
- **Web 基线**：`web/src/components/chat/ChatInput.vue`、`composerDraftStorage.ts`、`web/docs/design-system.md` §5、`web/docs/behavior/composer.md` §1。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/chat/composer/ComposerBar.kt`, `transport/local/DraftPersistence.kt`, `stores/DraftStore.kt`
- **精确材质、焦点环与草稿契约**：
  - **外壳几何、单层工具栏铁律与严禁模糊铁律**：水平外边距在 `COMPACT` 与 `REGULAR` 下统一为 **`12.dp`**（外层内容在 `REGULAR` 档居中限宽 `784.dp`，极窄外屏 `<360.dp` 收紧为 **`6.dp`**，遇垂直遮挡铰链时叠加铰链避让留白），底距随 `WindowInsets.ime.union(WindowInsets.navigationBars)` + `8.dp`（受限键盘视口收紧至 `4.dp`），圆角 `16.dp`，内边距 `start = 16.dp, top = 10.dp, end = 12.dp, bottom = 6.dp`（工具栏高 `40.dp`）；底色 `tokens.raised`（`0.94f` 不透明度，**严禁挂载任何 `RenderEffect` 背景模糊**，确保其上方弹出的 `ComposerResponderMenu` / `ThinkingControlPopup` / `ComposerEnvironmentControl` 能直接采样并模糊背后的消息流！），投影 `mochyElevation(Elev1)`。**工具栏单层控件与排布顺序**：所有外层 `40–48.dp` 触控热区包装 `Box` 静止态必须完全透明（严禁叠加外层灰底或双层按压反馈），静止底色与按压高亮只单层绘在内层 `28.dp` / `32.dp` 视觉形体上；从左至右固定顺序为：`1. 凹槽滑动回答者药丸` → `2. 28.dp 圆形思考钮`（或画图参数胶囊）→ `3. 单层环境芯片`（Agent 模式）→ `4. 无框静默附件图标钮` → `5. 最右 32.dp 圆形主动作钮`。
  - **135° 切边与整卡聚焦环**：失焦态绘制 `1.dp` `MochySpecularRim(MochyRimStyle.Raised)`；当内部 `BasicTextField` 获焦时，切边隐去（`alpha -> 0f`），整张 `ComposerBar` 外壳切换为 `1.dp tokens.mark` 内描边 + `3.dp tokens.fill1` 外光晕（沿 `MochyMotion.fade` 过渡，内部文本框自身不画第二圈框）。
  - **自增高 `BasicTextField` 与键盘组合态**：
    - `minHeight = 30.dp`，`maxHeight = 160.dp`（短横屏收紧至 `96.dp` / 3 行，受限键盘视口收紧至 `64.dp` / 2 行），高度随行数增减沿 `MochyMotion.layout` 连续弯曲追随；字体 `MochyTypography.body`（`14sp/22sp tokens.ink`），光标色 `tokens.accent`，占位符 `tokens.ink3`（纯生图模型动态显示 `描述你想生成的图片`，常规显示 `输入消息`）。
    - 软键盘动作键：常规输入与编辑分叉态统一设为 `KeyboardOptions(imeAction = ImeAction.Send)`（`onKeyboardAction` 在 `canSubmit && !hasActiveComposition` 时提交发送/确认编辑，其余情况回落默认行为）；外接物理键盘下，`Ctrl/Meta + Enter`（**必须同时满足 `textFieldState.composition == null`**，严防中文拼音/候选词组合态误发）触发发送，`Shift + Enter` 换行；`Ctrl/Meta + .` 停止运行，`Esc` 逐级关闭弹层、工作区覆盖层或停靠检查器。
  - **编辑分叉顶栏与草稿零丢失迁移**：
    - 编辑历史消息时在框顶展开 `Pencil(13.dp)` + `正在编辑消息并创建新分支` + 原文单行摘要 + `X` 取消钮。
    - 草稿按 `(serverId, userSub, composerKey)` 持久化至 `DraftPersistence`；新会话草稿首条消息收到服务端 `202` 采纳并分配正式 `branchId` 时，经 `DraftStore.clearSubmittedDraftIfUnchanged` / `DraftSlotCoordinator`（底层调用 `DraftPersistence.adoptDraft(scope, fromBranchKey, toBranchId)`）将用户期间继续敲入的文字与正在上传的附件**原地无缝过户至新 `branchId`**，绝不中断在途上传；撤回或发送失败退回的内容一律插在当前正在输入文字的前方。

### `T-34` 待发送附件条 `ComposerAttachmentStrip`（图片/SAF 文档/文件空间引用、重排与扇形进度）

- [x] **`T-34` 待发送附件条 `ComposerAttachmentStrip`（图片/SAF 文档/文件空间引用、重排与扇形进度）**
- **Web 基线**：`web/src/components/chat/image/ComposerImageTray.vue`、`useComposerAttachments.ts`。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/chat/composer/ComposerAttachmentStrip.kt`
- **精确卡片几何与状态覆盖**：
  - 横向可滚动 `Row(spacedBy(8.dp))`（进出高度走 `MochyMotion.layout`），图片上限 `MAX_IMAGE_COUNT = 4`：
    - **图片卡**：`64×64.dp`（编辑态 `54×54.dp`），圆角 `12.dp`，`1.dp tokens.lineStrong` 描边（引用图混 `tokens.accent` + `tokens.accentFill1` 底），`Thumb` 接触阴影；四角常驻触控角标：左上序号 `1..4`（`>=2` 张时）、左下引用标 `Quote(12.dp)`（引用图）、右上移除 `X(12.dp)`、右下左右换位 `< >` 双连胶囊（`>=2` 张时）。
    - **文档与文件空间 `@space` 引用卡**（Agent 模式）：`widthIn(min = 144.dp, max = 220.dp), height = 64.dp`，圆角 `12.dp`，`tokens.fill1` 底（`space:/` 引用带 `Cloud` 角标与 `tokens.accentFill1` 底），左 `18.dp` 类型图标，右双行文件名（`12sp/500 tokens.ink`）+ 大小或 `文件空间` 路径副行（`11sp tabular-nums tokens.ink3`）+ 右上移除 `X`。
    - **上传扇形表盘与原位重试**：上传中缩略图加 `4.dp` 模糊并覆 `mediaScrim` + 居中 `24.dp` 圆形扇区填充表盘（`drawArc` 实时绘 `0°..360°` 进度）；上传失败保留原文件不丢弃，卡片居中叠显 `RefreshCw(14.dp)` + `重试`（点击原文件重试，上方 `ChatNotice` 展示具体错误文案），存在在途上传或未解决失败项时锁定发送钮。

### `T-35` 凹槽滑动回答者药丸 `ComposerResponderPill`（Agent/Chat 滑块与受阻盖层）

- [x] **`T-35` 凹槽滑动回答者药丸 `ComposerResponderPill`（Agent/Chat 滑块与受阻盖层）**
- **Web 基线**：`web/src/components/chat/agent/ComposerResponder.vue`、`useAgentSession.ts`、`useBranchSelectionSync.ts`、`web/docs/behavior/composer.md` §4。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/chat/composer/ComposerToolbarControls.kt`（`ComposerResponderTriggerPill`）
- **精确凹槽几何、手势与状态解耦规则**：
  - **凹槽与磨砂滑块**：外层触控包装完全透明零双重灰底；外层胶囊凹槽 `.glassTrack(CircleShape)`（`padding = 2.dp`），两端露出 `22×28.dp` 切换热区（左 `AgentSymbol 14.dp`，右 `MochyConversationIcon 13.dp`）；内部 `28.dp` 高 `.glassThumb(CircleShape)` 磨砂滑块（Agent 位 `offsetX = 0.dp`，Chat 位 `offsetX = +22.dp`）：支持水平拖拽越过 `14.dp` 松手切模式（或点另一侧露出图标切模式，触发 `tactile.modeToggle()` + `400ms` 目标模式图标双层扩散闪光），位移 `< 5.dp` 轻点则打开 `T-36` 菜单。
  - **药丸内容（窄屏唯一可截断项）**：`ModelAvatar(20.dp)` + 回答者名称（`12sp/500 tokens.inkSoft`，无可用模型写 `--`，未选写 `选择模型`）；在工具栏中按 `Modifier.weight(1f, fill = false).widthIn(min = 72.dp)` 自适应工具栏剩余宽度，空间不足时名称单行省略截断，极窄工具栏下隐藏右侧 `ChevronUp(12.dp)` 箭头以优先保证名称可读 + Agent 未保存覆盖点（`5.dp` 实心圆 `tokens.accent`）。
  - **受阻毛玻璃盖层（药丸下方严禁放任何提示文字行）**：配置首次加载且无缓存目录时整颗药丸覆毛玻璃 + `14.dp` 转圈并锁定点击拖拽；加载失败覆 `tokens.dangerSoft` 淡红毛玻璃 + `RotateCcw(14.dp, tokens.dangerInk)` 点击重试。
  - **Chat 与已保存 Agent 彻底解耦 + 分支选择记忆**：切入 Chat 仅复制当前模型与思考档位至临时槽，绝不携带预设 `system_prompt`、工具、技能或记忆，也不污染预设覆盖；滑回 Agent 恢复原预设及未保存草稿（若模型不支持工具则自动切回首个兼容模型并弹顶栏提示）。新会话草稿记忆至本机 `lastManualChatSelection`；打开已有分支优先读 `GET /api/branches/{branchId}/agent-selection`（含 `inactive_agent`）并叠加本机按分支锚定基线存储的未发送草稿（未发送切换**绝不向服务端发 `PUT`**）。

### `T-36` 回答者弹出菜单 `ComposerResponderMenu`（18 家厂商 SVG 徽标、搜索、渠道健康与双模下钻）

- [x] **`T-36` 回答者弹出菜单 `ComposerResponderMenu`（18 家厂商 SVG 徽标、搜索、渠道健康与双模下钻）**
- **Web 基线**：`web/src/components/chat/agent/ComposerResponderMenu.vue`、`BrandMark.vue`、`ModelAvatar.vue`。
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R1-04`
- **目标文件**：`features/chat/composer/ComposerResponderMenu.kt`, `SaveAgentDialog.kt`
- **精确布局、品牌图形与渠道健康指示**：
  - 浮于回答者药丸正上方 `12.dp`（距屏边 `>= 14.dp`），宽 `min(264.dp, screenWidth - 28.dp)`，圆角 `16.dp`，第 3 档 `.workspace-popover` 磨砂玻璃 + 135° 切边 + `Elev2`，开合走 `MochyMotion.layout`。
  - **全量 18 家厂商 SVG 矢量徽标与渠道健康度**：
    - 每行左侧渲染 `20.dp` `ModelAvatar`（底层调用 `designsystem.brands.BrandMark` 精确绘制全部 18 家 AI 厂商矢量路径，浅色白底纸 / 深色 `#303030` 炭底纸与提亮渐变色标，未知厂商回退 OKLCH 确定性首字母圆标）；
    - 当可选模型或预设数 `> 8` 时顶部展开紧凑 `MochySurfaceInput` 搜索过滤框（支持名称与模型 ID 即时检索）；
    - 每行右侧检验渠道健康度（`sendProblem`）：若模型绑定的渠道全部离线/缺 Key/未启用，行尾显示 `AlertCircle(13.dp, tokens.warnInk)` 及简短不可用原因（如 `电脑离线` / `无可用渠道`），当前选中项铺 `tokens.accentFill1` 底 + `tokens.accentInk` 字 + `Check(12.dp)`。
  - **Chat 模式**：同时存在对话与画图模型时，顶部置入支持**同向水平拖拽与点击**的 `对话 N | 画图 M` 凹槽玻璃分段条（记录本次打开最大高度作 `minHeight` 防切页抖动）。
  - **Agent 模式**：一级页列出「临时 Agent」与全部已保存 Agent 预设，底部固定 `使用模型` 下钻条（点击横向 `±24.dp` `MochyMotion.layout` 滑入二级模型页，仅列 `supportsAgentTools` 模型）；页脚提供 `保存为具名 Agent` / `保存当前修改` / `另存为新 Agent`（唤起 `SaveAgentDialog`）、`恢复默认配置`（有未保存修改时）与 `管理 Agent / 管理模型`（直达设置对应详情页）。

### `T-37` 画图参数浮层 `ImageParamsControlPopup`

- [x] **`T-37` 画图参数浮层 `ImageParamsControlPopup`**
- **Web 基线**：`web/src/components/chat/image/ImageParamsControl.vue`、`imageCapabilities.ts`。
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R1-04`
- **目标文件**：`features/chat/composer/ImageParamsSheet.kt`
- **精确布局与响应式分档**：仅当前模型具备 `imageCapabilities` 时显示在工具栏思考位；高 `28.dp` 胶囊（`SlidersHorizontal 14.dp`，激活非自动参数时切 `tokens.accentFill1`/`tokens.accentInk`；窗宽 `< 608.dp` 多项简写为 `N 项`，`< 360.dp` 收为 `28.dp` 纯图标圆钮 + 右上 `6.dp` 主题色圆点）；点击在上方 `12.dp` 弹出 `280.dp` 宽 `.workspace-popover` 面板，按模型能力动态展示 `比例`、`分辨率`、`数量`、`画质`、`背景` 流式胶囊组（每组首项 `自动`）及右上重置圆钮，点选触发 `tactile.branchSwitchTick()`。

### `T-38` & `T-39` 思考档位拉杆 `ThinkingControlPopup` 与 24 粒子火花尾迹 `ThinkingSparks`

- [x] **`T-38` 思考能量火花粒子画布 `ThinkingSparks`（Compose `Canvas` 24 粒子径向柔光）**
- [x] **`T-39` 思考档位灯泡与模型专属档位梯浮层 `ThinkingControlPopup`**
- **Web 基线**：`web/src/components/chat/agent/ThinkingControl.vue`、`ThinkingSparks.vue`、`sparkField.ts`、`thinking.ts`、`web/docs/behavior/composer.md` §4。
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R1-04`
- **目标文件**：`designsystem/symbols/ThinkingSparks.kt`, `features/chat/composer/ThinkingControlPopup.kt`
- **精确色彩、粒子物理与档位吸附规则**：
  - **独立恒定思考色板**：不随 9 种预设主题色变化——普通思考轨为天蓝 `tokens.thinking` / `tokens.thinkingInk`，最高档切入整轨极光深蓝→紫渐变（`thinkingUltraFrom -> thinkingUltraMid -> thinkingUltraTo`）；工具栏触发钮严格为 **`28×28.dp` 正圆形（`CircleShape`，严禁 `8.dp` 圆角方形）** 置于透明 `40.dp` 触控热区内（零外层灰框），内嵌三态 `MochyThinkingBulbIcon(16.dp)`（`Off` 斜杠灰底 `tokens.fill1`、`Normal` 天蓝 12% 底、`Auto` 右下手绘 `A` 天蓝底、最高档极光紫 14% 底）。
  - **`ThinkingSparks` 粒子引擎**：裁剪在 `28.dp` 高已填充滑轨胶囊内部，仅当 `isSupported && !isAuto && !isOff` 且 `!reducedMotion` 时通过 `withInfiniteAnimationFrameMillis` 驱动最多 `24` 颗纯白径向渐变火花（数量 `6..24` 与向左飘移速度 `60..180 dp/s` 随归一化位置 `place` 线性增强）；切 `off`/`auto` 后待存量粒子飘尽立即停止帧循环（静态 `0%` CPU 占用）。
  - **`256dp` 浮层卡片（`ThinkingControlPopup`）**：
    - 三列顶栏：左 `28.dp` `Auto` 自动思考切换圆钮（激活时滑轨降为 `0.18f` 半透且拇指停在原位）；中显示当前实际下发的等宽档位词（如 `low`/`medium`/`high`/`xhigh`/`auto`，刚拉至最高档时副行展示 `2.4s` `使用额度消耗更快`，`auto` 时写 `由 <模型名> 自行决定`）；右 `28.dp` 恢复默认钮（回到 `high` 或模型最近档）。
    - `28.dp` 凹槽滑轨（`mochySunkTrack`）：**严格只按当前模型目录 `ladderOf` 返回的真实档位等距排布 `4.dp` 刻度点**（最右最强，绝不按模型名硬编码）；`24.dp` 纯白圆球拇指沿 `MochyMotion.pop` 吸附，每跨越一档或切换 `auto` 触发刚性棘轮触感 **`tactile.thinkingDetent()`**；旧存档位当前模型没有时静默吸附至最近标准档，不弹错误。

### `T-40` 执行环境选择器 `ComposerEnvironmentControl`（电脑挂载、沙箱焦点与环境锁定）

- [x] **`T-40` 执行环境选择器 `ComposerEnvironmentControl`（电脑挂载、沙箱焦点与环境锁定）**
- **Web 基线**：`web/src/assets/styles/utilities/config-chip.css`、`SessionPanel.vue`、`SessionPanelSections.vue`（`machine`）、`conversationMount.ts`、`machineApi.ts`、`web/docs/behavior/composer.md` §6。
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R1-04`
- **目标文件**：`features/chat/composer/ComposerEnvironmentControl.kt`
- **精确窄屏三档几何与挂载/焦点切换协议**：
  - **显示条件与窄屏三档定宽规则**：在 `WorkMode.Agent` 下且 `(CapabilitiesStore.machinesEnabled || CapabilitiesStore.sandboxes.isNotEmpty())` 时显示于工具栏（位于思考/画图控件右侧、附件按钮左侧），严格遵循 Web 窄屏单行不折行分档（`config-chip.css`）：
    - 芯片为单层 `28.dp` 高圆角 `8.dp`（`MochyRadius.Md`）形体，置于完全透明的 `40.dp` 触控热区内（零外层灰框），底色静止 `tokens.fill1`、锁定或展开态 `tokens.accentFill1`：左导图标（挂载电脑用 `Laptop 14.dp`，虚拟工作区/独立沙箱用 `Server 14.dp`，已锁定时附 `Lock 11.dp tokens.accentInk`）+ 状态灯 `StatusLamp`（电脑在线 `StatusLampState.Ok` / 离线 `StatusLampState.Offline`）；
    - 聊天窗容器宽 `>= 608.dp`（不按设备类型判断）：显示完整焦点环境名（如 `MacBook Pro` / `工作区` / `独立沙箱` + 多挂载计数 `· N`）+ 右侧 `ChevronUp 12.dp`；
    - `360.dp <= 聊天窗容器宽 < 608.dp`（主流手机竖屏或较窄分栏）：隐藏环境名称文字，**仅保留定宽「环境图标 + 在线状态灯（或多挂载数字）+ 下拉小箭头」**，把横向空间全让给左侧回答者药丸；
    - `聊天窗容器宽 < 360.dp`（极窄折叠外屏/显示放大）：进一步隐去右侧小箭头，仅留定宽图标 + 状态灯芯片。
  - **弹出环境菜单（`.workspace-popover`，宽 `272.dp`，圆角 `16.dp`）**：
    1. **当前已挂载与焦点组**：列出当前会话已挂载的个人电脑（带 `StatusLamp` 在线/离线与 `DeviceOsTag`）及云端工作区/独立沙箱；点击在线条目切换当前执行焦点（已有分支调 `PUT /api/branches/{branchId}/environment/focus` `{ kind: "machine"|"sandbox", machine_id?, world_id? }`；新会话草稿调 `PUT /api/environment/default` `{ machine_id }`），可移除条目右侧带卸载 `X` 钮（`DELETE /api/branches/{branchId}/environment/mounts/{id}` 或 `/world-mounts/{worldId}`）。
    2. **可挂载环境组**：列出账号下尚未挂载到本分支的已配对电脑与常驻虚拟工作区，点击调用 `POST /api/branches/{branchId}/environment/mounts` `{ machine_id? | world_id? }` 即时挂载（遇到 `403 isolated_boundary_refused` 提示 `隔离环境不支持挂载个人电脑`）。
    3. **环境锁定开关行**：左 `Lock(14.dp)` + `锁定环境`（副行 `已锁定 · 文件空间只读` / `禁止切换至未挂载电脑或常驻环境`）+ 右 `MochySwitch(size = Small)`（新会话设草稿 `lockEnv = true, envPolicy = "isolated"`；已有分支即时调 `PUT /api/branches/{branchId}/environment/lock` `{ locked }`）。
    4. **页脚快捷入口**：`pairing == true` 时提供 `+ 配对新电脑…`（唤起 `PairingSheet`）与 `管理环境`（跳转「环境」主标签），所有状态与右上角 `SessionPanel` 共享单一 `EnvironmentsStore` 真相源。

### `T-41` 原生多源附件选择器、形态变换主按钮与**点击发送强制保活软键盘焦点**

- [x] **`T-41` 原生多源附件选择器、形态变换主按钮与点击发送强制保活软键盘焦点**
- **Web 基线**：`web/src/components/chat/ChatInput.vue`、`useFileUpload.ts`、`chatImages.ts`、`web/docs/behavior/composer.md` §1–§3、`web/docs/behavior/runs.md` §2–§3。
- **分类**：`ANDROID-NATIVE-R2-07` + `ANDROID-NATIVE-R2-08`
- **目标文件**：`shared/media/AttachmentPickers.kt`, `features/chat/composer/ComposerBar.kt`
- **精确多源上传、三态主钮与焦点保活硬约束**：
  - **多源附件菜单与直传回退契约**：
    - 工具栏附件按钮位于环境芯片之后，为**无框静默 `28×28.dp` 圆角 `8.dp` 图标钮**（置于透明 `40.dp` 触控热区内，静止态 `Color.Transparent` 零灰底，仅按压/悬停浮显 `tokens.fill1`，图标 `16.dp` `ImagePlus`/`Plus` `tokens.ink2`）：满 4 张、模型 `maxImages == 0`（非 Agent 文档模式）或运行中时置 `alpha = 0.4f` 禁用。
    - 点击展开 `.workspace-popover` 来源选单：
      1. `照片图库`：调用 Android 原生 `ActivityResultContracts.PickMultipleVisualMedia(maxItems = remainingSlots)`（免存储权限）；
      2. `拍照`：调用 `ActivityResultContracts.TakePicture()` 写入 `FileProvider` 临时 `image/jpeg` URI；
      3. `选择文件`（仅 `WorkMode.Agent` 显示）：调用 SAF `ActivityResultContracts.OpenMultipleDocuments()` 支持代码、PDF、CSV、压缩包、音频等任意文档；
      4. `从文件空间引用…`（仅 `DeploymentCapabilities.showCloudSpaceTab && WorkMode.AGENT` 显示）：打开轻量文件空间选择器插入 `space:/...` 引用。
    - **格式准入与预签名直传**：非 Agent 任意文件模式下**严格只接收 `image/png`、`image/jpeg`、`image/webp`、`image/gif`**（先验 `ContentResolver.getType(uri)`，缺失再验扩展名），其余格式（含未转码原始 HEIC/BMP/SVG）选入当场拒收并在 `ChatNotice` 提示 `只支持 PNG、JPEG、WebP、GIF 图片`。原图不压缩，优先申请预签名 URL 无凭据 `PUT` 直传；若 **12 秒未发出首字节** 或 **连续 25 秒无新增字节进展**，立即中止直传、进度归零并**仅回退一次**后端代理上传（`120s` 存储确认上限）。
  - **三态互斥主动作按钮（工具栏最右端，单层 `32×32.dp` 正圆 `CircleShape` 置于透明 `44×44.dp` 触控热区内，切换走 `MochyMotion.fade`）**：
    1. **停止态**（`canStop && !hasContent`）：底色 `tokens.danger`，居中 `11×11.dp`（圆角 `2.5.dp`）实心方块 `tokens.onDanger`；停止请求发出后置 `alpha = 0.6f` 防止重复发取消，触发 `tactile.modeToggle()`（未收到 `RUN_STARTED` 调 `POST /api/runs/stop` `{ key: runId }`，已启动调 `POST /api/branches/{branchId}/cancel`）。
    2. **继续态**（`!canStop && canContinue && !hasContent`，整树空闲且末条可见消息非完整纯文字助手回复）：底色 `tokens.ok`，居中 `Play(14.dp, tokens.onOk)`；点击触发 `tactile.sendLanding()` 并发起 `continue = true`（空输入框按物理键盘 `Enter` **绝不触发继续**）。
    3. **发送 / 排队 / 确认编辑态**（其余所有情况）：可发时底色 `tokens.accent`（按下 `tokens.accentHover`）+ 前景 `tokens.onAccent`（常规/排队画 Phosphor `paper-plane-tilt` **`MochySendIcon(16.dp)`**，运行中 `contentDescription = "加入队列"`；编辑态画 `Check(16.dp)`）；不可发时底色 `tokens.fill2` + 图标 `tokens.ink3`。
  - **发送强制保活软键盘焦点（NON-NEGOTIABLE，`ANDROID-NATIVE-R2-08`）**：
    - 发送按钮必须声明 `Modifier.focusProperties { canFocus = false }` 使其点击绝不从 `BasicTextField` 抢夺输入焦点。
    - `onSendClick()` 回调中**严禁调用 `focusManager.clearFocus()` 或 `softwareKeyboardController?.hide()`**；若发送前 `isInputFocused == true`，清空草稿重置 `TextFieldValue("")` 的同一帧保持 `composerFocusRequester` 处于活跃聚焦态，使 Android 软键盘在连续多轮发送期间全程常驻零收起、零重弹、零视口跳动，并同步触发 `tactile.sendLanding()` + `ambientSound.playSendPop()`。

---

## §9 分册 03 规格核查汇总

| 章节 | 模块范围 | 规格项编号 | 合计项数 | 核心 Android 15/16 原生与 Web 对齐锚点 |
| --- | --- | --- | ---: | --- |
| **§1** | 空会话首屏 | `T-01` ~ `T-02` | **2** | 忽略 `WindowInsets.ime` 钉死全屏 `H_full` 零跳动问候海报、`-12°` `0.06` alpha 巨型模式水印 |
| **§2** | 消息流 Chrome 与计划章节 HUD | `T-03` ~ `T-08` | **6** | `>300s` 居中时间分隔、`2600ms` Fritsch-Carlson `CompactSymbol` 与压缩摘要展开、粘性/可折叠 `TodoChapterRow`、`round_discard` 折叠、系统提示药丸、连续署名头 |
| **§3** | 气泡、思考、流式恢复与 Markdown | `T-09` ~ `T-14` | **6** | `2dp` 竖线思考块、`12dp/4dp`（助手左上 `topStart`）零描边气泡 + `ClipOp.Difference` 外影遮罩 + 默认分离工具气泡（`mergeToolCalls == false`）+ `withPromotedQuietInk()`、Markdown `**bold**` 严格 `600` SemiBold 与 `prose-sm` 预览档、单归属 `0.5dp` 边框表格、AG-UI 1.0 `?profile=3&remnant=1` 游标续流与缺口对账、`DisplaySequencer`、`748ms` 四段光标退出、`800ms` `StallPill`、`< 1/2 >` 分支切换器 |
| **§4** | 28 类友好工具卡、Diff 组与提问审批 | `T-15` ~ `T-21` | **7** | `2×8dp` P3 呼吸刻度、后台任务三层菱形、连续文件合并组 + `±N` `300ms` 翻牌 + Unified Diff 行内字符高亮 + `Write` 贴底折叠、全量 28 类中文工具卡、`settled` 失败保卡、`AskUserCard` `10s` 在场心跳、`GateApprovalCard` |
| **§5** | 对话图片与全屏灯箱 | `T-22` ~ `T-24` | **3** | `240dp` 方框 + `2.5:1` 长图/全景裁切 + 后台预解码、`>3` 张倾斜三卡叠摞单弹簧展开、全屏暗底双指缩放灯箱 + 免权限 `MediaStore` 保存 + `Intent.ACTION_SEND` 分享 + `引作参考图` |
| **§6** | 故障、排队、草稿交接与滚动物理 | `T-25` ~ `T-29` | **5** | 单行 `RunTroubleRow` + `ChannelPickerPopup`、收件箱排队（立即发送/延后/撤回回填编辑）、`DraftRouteHint` 三点原地展开、`StickToBottomState` + `WindowInsetsAnimationCompat` 120Hz 跟手下滑收键盘、`45°` 旋转水滴回底钮 |
| **§7** | 长按 `MessageMenu` 与 `ToolSourcePane` | `T-30` ~ `T-31` | **2** | `400ms` `4%` 按压下沉（`MochyMotion.stream`）+ 磨砂水平菜单与同级独立箭头、全屏不透明 `plateSolid` / 宽屏 `.inspector-sheet--inset` 二层同心卡片无损工具原文查看器 |
| **§8** | 底部 Dock 与 `.workspace-raised` 输入区 | `T-32` ~ `T-41` | **10** | `32dp` 左对齐无框中性环 `ContextFootnote`（`21.1k  78%`）与状态行、`0.94` 无模糊 `.workspace-raised` 单层工具栏（凹槽回答者药丸 / `28dp` 圆形思考钮 / 单层环境芯片 / 无框静默附件钮 / `32dp` 圆形主钮）、18 厂商 SVG 回答者菜单、`ThinkingSparks` 24 粒子画布、PhotoPicker/Camera/SAF 多源直传回退、**点击发送 `canFocus = false` 强制保留 `FocusRequester` 软键盘常开** |
| **总计** | | | **41** | 全部目标文件满足 `<= 400` 行/文件、`<= 25` 文件/目录、`allowedFeatureEdges = []`、`raw_tokens = 0` |
