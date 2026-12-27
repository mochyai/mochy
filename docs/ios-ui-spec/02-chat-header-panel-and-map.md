# 02 — 聊天悬浮顶栏、会话面板与会话地图 UI/UX 规范与审计清单

> 适用代码基线：iOS 分支 `feat/ios-app-v1`（合并提交 `c719d1ea`）与同仓库 `web/` 线上基线。  
> 本册覆盖对话页最上层全部空间与控制面：顶部 `44pt` 悬浮 Liquid Glass 标题岛、`SubagentParentLink`、`ChatHeaderNotice`、`SessionCapsule` 四态、`SessionPanel` 双形态（`tiles` 控制中心与 `drawer` 抽屉/页）及全部子区、`SaveAgentDialog`、`截图分享` 多选导出、以及 `ConversationMap` 2D 交互式分支树与缩略图。

## 分类口径与通用 12 态基线

- **`WEB-PIXEL-PARITY`**：默认准则。所有信息架构、布局、几何、色彩、图标语义、文案与状态机必须与 `web/` 一致。
- **`IOS-NATIVE-R1`**：iOS 26 HIG Liquid Glass 悬浮外框（顶部 `44pt` 标题岛与按钮岛、`SessionPanel` 控制中心浮层玻璃壳、地图悬浮控件条与缩略图玻璃壳）。
- **`IOS-NATIVE-R2`**：Web 无法实现的原生能力（1 行理由），如调用系统 `UIActivityViewController` / 相册写入完成截图分享导出、原生 120Hz `Canvas`/`CADisplayLink` 2D 地图惯性滑行与双指捏合缩放、Core Haptics 触觉反馈。
- **通用 5 项环境态**：`light-clear`、`light-classic`、`dark`、`reducedMotion`、`reducedTransparency` 同第 01 册定义；特别地，**严禁对玻璃宿主本身设 `opacity < 1`**（会导致模糊组失效透出未模糊正文，禁用态只降内部子元素透明度至 `0.45`）。
- **三档视口口径**：沿用总纲 §1.3——`Compact` 为 `!regular || width < 560pt || height < 480pt`（短屏横屏 `height < 480pt` 强留 Compact），`Regular Medium / Expanded` 为 `regular && width >= 560pt && height >= 480pt`（详情主板 `MochyWorkspacePlate` 采用对称 `8pt` 外边距与 `20pt` 同心圆角）。

---

## §1 顶部 `44pt` 悬浮 Liquid Glass 标题岛与通知（Floating Header Islands & Notices）

### `HDR-01` 左侧标题岛（会话胶囊 & 草稿独立返回岛）

- [x] **`HDR-01` 左侧标题岛（会话胶囊 & 草稿独立返回岛）** — 已 100% 对齐当前 `ios/` 基线
- **Web 参考**：`web/src/components/chat/ChatCard.vue`（`.chat-header-title-shell`、`.chat-island-back`、`.chat-title-text`）
- **iOS 现状文件**：`ios/App/Features/Chat/ChatHeaderIslandsView.swift`、`ios/App/Features/Chat/ChatView.swift`
- **分类**：`IOS-NATIVE-R1`（iOS 26 `GlassEffectContainer` + `.glassEffect(.regular.interactive(), in: .capsule/.circle)` 承载 Web 悬浮标题岛）
- **现状核查**：已 100% 实现。
  - 容器：浮于对话滚动区上方（`ZStack` / `.overlay(alignment: .top)`），距安全区顶 `8pt`，左右边距 `12pt`，消息区顶部留空 `58pt`（`44 + 8 + 6`）并可自然滚入标题岛玻璃背后。
  - 有会话态（`hasConversation == true`）：`height: 44pt` 胶囊（`.glassEffect(.regular.interactive(), in: .capsule)` + `.mochyCapsuleSpecularRim(style: .island)`）：
    - 左侧 `44×44pt` 返回按钮：`chevron.left`（`17pt Semibold`, `tokens.ink2`），`accessibilityLabel("返回对话列表")`，`accessibilityIdentifier("chat.backButton")`。
    - 标题组合（`HStack(spacing: 8)`，右内边距 `16pt`）：`28×28pt` `ModelAvatarView(size: .title)`（运行中 `.working` + 蓝环）+ 标题文本（`MochyFont.bodyMedium` `14pt/22pt Medium`，`tokens.ink`，`lineLimit(1)`，`offset(y: -0.5)` 光学居中对齐 28pt 头像，右侧 `88%→100%` 线性透明渐隐遮罩）。无标题时显示 `"新对话"`。
  - 新草稿态（`hasConversation == false`）：独立 `44×44pt` 圆形返回岛（`.glassEffect(.regular.interactive(), in: .circle)` + `.mochyCapsuleSpecularRim(style: .island)`），不显示标题胶囊。
- **API / Store 绑定**：标题取自 `ConversationListStore` 对应条目 `title`（空则 `"新对话"`）；头像取自 `responders` → 最后一条可见助手消息 → 当前选中应答者。
- **全状态矩阵**：`empty/draft`（仅圆形返回岛）、`default`（完整标题胶囊）、`streaming/busy`（头像显示运行态）、`reducedTransparency`（退化为不透明 `raisedSolid` + 1pt 边框）、通用 5 态。
- **手势 / 动画 / 触觉**：点击返回退出当前会话（对齐 `NAV-08`）。

---

### `HDR-02` 右侧动作岛组（父会话 / 会话地图 / 会话胶囊 / 分享退出）

- [x] **`HDR-02` 右侧动作岛组（父会话 / 会话地图 / 会话胶囊 / 分享退出）** — 已落地（`ChatHeaderIslandsView.swift`、`Header/SubagentParentLinkView.swift`、`Header/SessionCapsuleView.swift`）
- **Web 参考**：`web/src/components/chat/AgentChatCard.vue`（`#header-actions`）、`web/src/components/chat/ChatCard.vue`、`web/src/assets/styles/utilities/button.css`（`.header-island-btn`）
- **iOS 现状文件**：`ios/App/Features/Chat/ChatHeaderIslandsView.swift`
- **分类**：`IOS-NATIVE-R1`（`GlassEffectContainer(spacing: 8)` 内悬浮 `44pt` 玻璃岛组，按钮种类与可见条件严格遵循 `WEB-PIXEL-PARITY`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **精确视觉规格**：
  - 容器：`HStack(spacing: 8)` 位于 `GlassEffectContainer(spacing: 8)` 右侧。
  - 所有 `.header-island-btn` 统一规格：`minWidth: 44pt`、`height: 44pt`、纯图标按钮 `44×44pt`（`Circle()`）、带字胶囊水平内边距 `14pt`、`gap: 8pt`、`12pt Medium`、`tokens.ink2`。
  - 激活/展开态（`aria-expanded="true"` 或 `.is-active`）：文字与图标切为 `tokens.accentInk`，背景叠加 `tokens.islandActive`（降低透明度时 `tokens.islandActiveSolid`）。
  - 禁用态：仅将内部子元素设 `opacity(0.45)`，严禁对玻璃背景层设 opacity。
  - 会话地图按钮：仅当 `conversationId != nil && (!messages.isEmpty || !tree.nodes.isEmpty)` 时显示；正常显示 `16×16pt` `MapPinned`（加载中 `16pt` `Loader2` 旋转）；地图开启时在 Regular 宽容器（详情板宽 `>= 600pt`）显示 `"返回对话"`，窄容器（`< 600pt`）收拢为 `44×44pt` 圆形仅图标且呈激活强调态。
- **API / Store 绑定**：`conversation.origin?.parentBranchId`、`mapOpen` / `mapLoading`、`panelOpen`、`showSharePreview`。
- **全状态矩阵**：`default`、`selected/active`（激活态强调色底）、`loading`（地图按钮转圈且禁连点）、`disabled`（仅前景 `0.45`）、通用 5 态。
- **手势 / 动画 / 触觉**：各按钮点击触发 `tactile.modeToggle()`。

---

### `HDR-03` 子会话返回父会话按钮（`SubagentParentLink`）

- [x] **`HDR-03` 子会话返回父会话按钮（`SubagentParentLink`）** — 已落地（`Header/SubagentParentLinkView.swift`、`Header/ChatEntryViewBanner.swift`）
- **Web 参考**：`web/src/components/chat/SubagentParentLink.vue`
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`IOS-NATIVE-R1`（`44pt` Liquid Glass 岛按钮；显示条件与文案解析严格 `WEB-PIXEL-PARITY`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **目标规范**：
  - 可见条件：`conversation?.origin?.parentBranchId` 非空。
  - 文案解析：`subagentStarter(conversation, conversations)` 若非空则用父会话标题或 `spawnedByAgentName`，否则回落 `"父会话"`；无障碍标签 `"返回父会话：\(label)"`。
  - 尺寸与响应式（仅按当前详情容器宽度判定，不按设备类型分支）：
    - 窄容器（`< 600pt`）：遵循 `.header-island-btn-collapse`，收拢为 `44×44pt` 圆形玻璃岛，仅显示 `16×16pt` `ArrowLeft`（`arrow.left`）。
    - 宽容器（`>= 600pt`）：胶囊 `height: 44pt`、`maxWidth: 256pt`、`padding(.horizontal, 14)`，`ArrowLeft` + 截断 `label`。
  - 点击行为：导航切换打开 `parentBranchId` 对应的会话。
- **API / Store 绑定**：`BranchOrigin.parentBranchId`、`AppContainer.openBranch(parentId)`。
- **全状态矩阵**：`empty`（非子会话不渲染）、`default`（`ink2`）、通用 5 态。
- **手势 / 动画 / 触觉**：点击触发 `tactile.branchSwitchTick()`。

---

### `HDR-04` 顶部浮动语义通知胶囊（`ChatHeaderNotice` + 优先级状态机）

- [x] **`HDR-04` 顶部浮动语义通知胶囊（`ChatHeaderNotice` + 优先级状态机）** — 已落地（`Header/ChatHeaderNoticeView.swift`）
- **Web 参考**：`web/src/components/chat/notice/ChatHeaderNotice.vue`、`web/src/components/chat/ChatNotice.vue`、`web/src/components/chat/notice/useChatHeaderBanner.ts`、`web/src/components/chat/AgentChatCard.vue`（`headerNotice`、`cacheRebuildNotice`、`lockUnavailableNotice`）
- **iOS 现状文件**：`ios/App/Features/Chat/Header/ChatHeaderNoticeView.swift`（`ChatHeaderNoticeView`）、`ios/App/Features/Chat/ChatHeaderIslandsView.swift`
- **分类**：`IOS-NATIVE-R1`（悬浮玻璃胶囊壳；语义配色、优先级队列与全部触发源严格 `WEB-PIXEL-PARITY`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **精确视觉规格**：
  - 位置：标题岛正下方 `8pt`，居中，`maxWidth: containerWidth - 32pt`，`Capsule()`，`padding(.vertical, 6)` + `padding(.horizontal, 16)`，`HStack(spacing: 8)`，图标 `16×16pt`，文字 `12pt/20pt Medium`，单行截断。
  - 背景：`--notice-glass` 叠加语义 `--*-soft`（约 30–32% 合成透明度）+ 135° 顶部高光细边（`.mochyCapsuleSpecularRim(style: .notice)`，右下归零）+ `.mochyElevation(.notice)`。
  - 入场/退场：`MochyMotion.fade`（`160ms`），透明度 `0 ↔ 1` 叠加垂直位移 `-4pt ↔ 0`。
- **API / Store 绑定**：`NWPathMonitor`、运行重连与停止回执状态、消息复制结果、`AgentChatCard` 指令哈希比对。
- **全状态矩阵**：覆盖 4 种 `kind` × `light-clear`/`light-classic`/`dark`（所有 `-ink` 在混合底上 `>= 4.5:1`）× `reducedMotion`（仅淡入无位移）× `reducedTransparency`（底色换 `raisedSolid` + 语义 `-soft`）。
- **手势 / 动画 / 触觉**：`allowsHitTesting(false)` 不阻挡消息滚动；错误提示可配 `tactile.runEnded(succeeded: false)`。

---

## §2 会话胶囊 `SessionCapsule` 四态规范

### `CAP-01` `SessionCapsule` 4 种核心视觉状态

- [x] **`CAP-01` `SessionCapsule` 4 种核心视觉状态** — 已落地（`Header/SessionCapsuleView.swift`）
- **Web 参考**：`web/src/components/chat/sessionPanel/SessionCapsule.vue`、`web/src/components/chat/sessionPanel/conversationMount.ts`
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`IOS-NATIVE-R1`（`44pt` Liquid Glass 胶囊外框；四态状态机、图标、状态灯与文案严格 `WEB-PIXEL-PARITY`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **目标规范（4 种精确状态）**：
  - **前置数据**：打开会话即调 `machines.showMount(conversationId)` 读取设备列表与本分支环境状态（`GET /api/branches/{id}/environment`）。仅当 `machines.choosesMount == true`（存在多于一个可选工作环境）时才将 `mounted` 视为需展示。
  - **状态 1 — 静默默认态**（`!isLocked && mounted == nil && runningCount == 0`）：
    - `44×44pt` 圆形玻璃岛，居中 `20×20pt` `PanelRight`（`sidebar.right`），前景色 `tokens.ink2`（面板打开时切为 `tokens.accentInk` + `tokens.islandActive`）。
  - **状态 2 — 电脑挂载态**（`!isLocked && mounted != nil`）：
    - 胶囊高 `44pt`，水平内边距 `14pt`，`gap: 6pt`：`16×16pt` `Laptop`（`laptopcomputer`）+ `6×6pt` 状态灯（在线 `StatusLampView(.ok)`；离线空心 `1.5pt tokens.ink3` 环 `.off`）。
  - **状态 3 — 环境锁定态**（`isLocked == true`）：
    - 胶囊高 `44pt`，水平内边距 `14pt`，`gap: 6pt`：`15×15pt` `Lock`（`lock`）+ `focusName`（`12pt Medium`，不换行，如 `"独立沙箱"` / `"工作区"` / 设备名）。
    - **配色强制切换为强调态**：前景 `tokens.accentInk`，玻璃底色 `--island-active`（降低透明度时 `--island-active-solid`），无论面板是否打开都保持锁定提示感。
  - **状态 4 — 运行中计数叠加态**（`runningCount > 0`，可单独出现或叠加在状态 2/3 右侧）：
    - 若左侧已有 `isLocked` 或 `mounted`，插入 `1×14pt` 竖分割线（`tokens.line`）。
    - 右侧 `HStack(spacing: 5)`：`6×6pt` 蓝色呼吸运行灯（`StatusLampView(.running)` 带蓝晕）+ `"\(runningCount)"`（`12pt Medium`，`monospacedDigit`）。
  - 无障碍标签自动拼接：`"会话面板"` +（锁定 `"，已锁定环境 · \(focusName)"` / 挂载 `"，已挂载 \(name)\(online ? "" : "（离线）")"`）+（运行 `running > 0` `"，\(running) 个运行中"`）。
- **API / Store 绑定**：`GET /api/branches/{id}/environment`、`GET /api/environment/default`、`GET /api/machines`、`useSessionResources.running.count`。
- **全状态矩阵**：4 种核心状态 × 面板开/闭（`aria-expanded`）× 通用 5 态；`reducedMotion` 下运行蓝灯静止不呼吸。
- **手势 / 动画 / 触觉**：点击切换 `panelOpen.toggle()` 并触发 `tactile.modeToggle()`。

---

## §3 会话面板 `SessionPanel` 双布局与 9 大子区

### `PNL-01` `SessionPanel` 双布局容器（`tiles` 控制中心浮层 & `drawer` 抽屉/页）

- [x] **`PNL-01` `SessionPanel` 双布局容器（`tiles` 控制中心浮层 & `drawer` 抽屉/页）** — 已落地（`SessionPanel/SessionPanelView.swift`、`SessionPanelTilesView.swift`、`SessionPanelDrawerView.swift`）
- **Web 参考**：`web/src/components/chat/sessionPanel/SessionPanel.vue`、`web/src/components/chat/sessionPanel/sessionPanel.css`
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`IOS-NATIVE-R1`（`tiles` 浮层使用 Liquid Glass `popoverGlass` 壳；`drawer` 手机端为原生全屏右推页/大尺寸 Sheet；全部内部布局、下钻与动效遵循 `WEB-PIXEL-PARITY`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **目标规范（双布局由 `preferenceStore.sessionPanelLayout` 驱动，默认 `.tiles`）**：
  - **形态 A：`tiles` 控制中心浮层（默认）**：
    - 位置与尺寸：锚定在 `SessionCapsule` 下方 `8pt`（`top = headerClear + 8pt`），Compact 窄容器左右距屏边各 `8pt`（`width = containerWidth - 16pt`），Regular / 宽容器固定 `width: 340pt` 靠右 `12pt`；`cornerRadius: 16pt`，内边距 `10pt`，背景 `tokens.popoverGlass`（Liquid Glass + 135° 高光边 + `.mochyElevation(.elev2)`），点浮层外空白区域或按 `Escape` 关闭。
    - 顶层网格（`2` 列等宽，`gap: 8pt`）：
      - 半宽磁贴（6 个，按顺序 3 行 × 2 列）：`环境 (machine)`、`锁定环境 (lock)`、`能力 (tools)`、`Skills (skills)`、`截图 (share)`、`Monitor (monitor)`。
      - 全宽磁贴（3 个，各占 `2` 列 `tile-wide`）：`运行中 (running)`、`上下文 (usage)`、`文件 (files)`。
      - Chat 模式下网格下方显示 `11pt ink3` 说明：`"Chat 模式只对话，环境、能力和 Skills 不生效。"`。
      - 底部链接栏（右对齐，`gap: 16pt`，`padding: 10pt 4pt 2pt`）：Agent 模式显 `"存为 Agent"`，常显 `manageLabel`（`"管理 Agent"` 或 `"管理模型"`），`12pt tokens.ink2`。
    - 下钻子页（点击任一非 `lock`/非 `share` 磁贴）：
      - 顶栏 `height: 40pt`，`HStack(spacing: 4)`：`36×36pt` 圆形返回按钮（`ArrowLeft` `16pt`）+ 子页标题（`16pt/24pt Medium`，`tokens.ink`）。标题映射：`machine -> "环境与电脑"`、`tools -> "能力"`、`imageModel -> "默认画图模型"`、`skills -> "Skills"`、`running -> "运行中"`、`files -> "文件"`、`monitor -> "Monitor"`、`usage -> "用量"`。
      - 内容区 `maxHeight: min(screenHeight * 0.6, 480pt)` 可竖向滚动；支持二级下钻（`tools → imageModel`），返回逐级退回。
      - 动效：进页水平滑入 `+32pt → 0`（旧页 `0 → -32pt`），退页反向 `-32pt → 0`，容器高度由 `MochyMotion.layout` 平滑跟随；整体弹窗入场 `scale(0.96) + translateY(-4pt) → 1`（`MochyMotion.pop`）。
  - **形态 B：`drawer` 抽屉页**：
    - Compact 窄容器：全屏从右侧滑入覆盖会话（`translate3d(100% -> 0)`，`MochyMotion.layout`，适配顶部与底部安全区，`MochyWindowCanvas` 铺底）；Regular 宽容器可作右侧 `340pt` 侧栏。
    - 顶栏：`height: 48pt`，左侧 `"会话"`（`16pt Medium`），右侧 `36×36pt` 圆形关闭 `X`（`18pt`）。
    - 主体滚动区：
      - 2×2 快捷磁贴网格：`环境`、`锁定环境`、`能力`、`Skills`；点击 `环境`/`能力`/`Skills` 在网格正下方内联展开圆角 `12pt` `fill1` 详情箱（`Collapse` 展开，切换磁贴内容淡入交叉并平滑过渡高度；`imageModel` 在箱内显示带 `28×28pt` 返回键的二级头）。
      - 依次平铺 4 个大区（每区标题 `11pt Medium ink2` + `tabular-nums` 计数 `ink3`，顶距 `20pt` 底距 `6pt`）：`运行中`、`文件`、`Monitor`、`用量`。
    - 固定底栏（顶边 `1pt tokens.edge`，`padding: 8pt`，`gap: 4pt`）：均分 3 个 `height: 36pt` 圆角 `10pt` 按钮：`Share2` `"截图分享"`、Agent 模式 `Bookmark` `"存为 Agent"`、`Settings` `manageLabel`。
  - 打开刷新：每次 `open` 变为 `true` 时并发刷新 `machines.load()`、`machines.loadDefault()`、`capabilities.load()`、`machines.loadMount(conversationId)`、`sessionFiles.refresh()`、`monitors.refresh()`、`backgroundTasks(?agents=1)`。
- **API / Store 绑定**：`preferenceStore.sessionPanelLayout`；关闭浮层自动重置 `page = nil`。
- **全状态矩阵**：覆盖 `tiles`/`drawer` × 顶层/一级/二级下钻 × `chat`/`agent` 模式 × 通用 5 态。
- **手势 / 动画 / 触觉**：磁贴点击/下钻触发 `tactile.branchSwitchTick()`；锁切换触发 `tactile.modeToggle()`。

---

### `PNL-02` 通用控制磁贴 `SessionTile`

- [x] **`PNL-02` 通用控制磁贴 `SessionTile`** — 已落地（`SessionPanel/SessionTileView.swift`）
- **Web 参考**：`web/src/components/chat/sessionPanel/SessionTile.vue`、`web/src/components/chat/sessionPanel/sessionPanel.css`
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **精确视觉规格**：
  - 容器：`HStack(spacing: 8)`，`padding: 10pt`，`cornerRadius: 12pt`，默认背景 `tokens.fill1`，按压/内联选中（`selected == true`）抬升为 `tokens.fill2`（纯平无描边无外环）。
  - 左侧图标圆：`28×28pt` `Circle()`，图标 `16×16pt`：
    - 关闭态：背景 `tokens.surface.opacity(0.6)`，图标 `tokens.ink3`。
    - 点亮态（`on == true`）：背景 `tokens.accentFill1`，图标 `tokens.accentInk`。
    - 锁定开启覆写态（`is-toggle-on`）：整卡背景 `tokens.accentFill1`（按压 `tokens.accentFill2`），图标圆实心 `tokens.accent` + 图标 `tokens.onAccent`，值文字 `tokens.accentInk`。
  - 右侧两行文字（`VStack(alignment: .leading, spacing: 2)`）：
    - 标签：`11pt Regular`，`tokens.ink2`。
    - 值：`HStack(spacing: 5)`：可选 `6pt` 状态灯（`.ok`/`.off`/`.run`）+ 值文字（`12pt Medium`，`tokens.ink`，单行尾部截断，状态灯不裁切以保留呼吸光晕）。
  - 遮罩禁用态（`note != nil`，如单环境时的 `"仅本机"` / `"仅一台设备"` / `"仅工作区"` / `"没有设备"`）：
    - 整卡不降 opacity（保持 `1.0`），图标轻模糊 `blur(1.5pt)`，值文字模糊 `blur(3pt)` + `opacity(0.6)` 垫底，正上方叠放清晰 `note`（`12pt Medium ink2`），按钮置 `disabled` 不可点开。
  - Chat 模式禁用态（`disabled == true && note == nil`）：整卡 `opacity(0.45)` 不可交互。
- **8 枚磁贴值文案规则**：
  - `machine`（`Laptop`）：标签 `"环境"`，值 `focusLabel`（挂载数 `> 1` 时追加 `" · \(mountedCount)"`），灯随焦点电脑在线/离线。
  - `lock`（`Lock`）：标签 `"锁定环境"`，值 `envLocked ? "已锁定 · 只读" : "未锁定"`。
  - `tools`（`SlidersHorizontal`）：标签 `"能力"`，值 `"\(draft.tools.count) 项已开"`。
  - `skills`（`Layers`）：标签 `"Skills"`，值 `count > 0 ? "\(count) 个已开" : "未开启"`。
  - `running`（`Activity`）：标签 `"运行中"`，值 `running.isEmpty ? "无" : (running.count == 1 ? first.title : "\(first.title) 等 \(count) 个")`，运行中带蓝灯 `.run`。
  - `monitor`（`Eye`）：标签 `"Monitor"`，值 `active.isEmpty ? "无" : "\(active.count) 个运行中"`（半宽磁贴只写个数不写说明），运行中带蓝灯 `.run`。
  - `usage`（`BarChart3`）：标签 `"上下文"`，值 无数据 `"—"` / 无窗口 `formatTokens(context)` / 有占比 `"\(formatTokens(context)) · \(formatPercent(share))"`。
  - `files`（`Folder`）：标签 `"文件"`，值 `activeFileCount > 0 ? "\(activeFileCount) 个" : "无"`。
  - `share`（`Share2`，仅 `tiles` 布局）：标签 `"截图"`，值 `"分享对话"`，`disabled = !canShare`。
- **全状态矩阵**：`default`、`on`、`selected`、`is-toggle-on`、`veiled`、`disabled`、通用 5 态。

---

### `PNL-03` 环境与电脑区（`machine`）

- [x] **`PNL-03` 环境与电脑区（`machine`）** — 已落地（`SessionPanel/SessionPanelEnvironmentSection.swift`、`SessionPanelController+Environments.swift`）
- **Web 参考**：`web/src/components/chat/sessionPanel/SessionPanelSections.vue`（`section === 'machine'`）、`web/src/components/chat/sessionPanel/conversationMount.ts`、`web/src/features/machines/api/machineApi.ts`
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **目标规范**：
  - 锁定说明横幅（仅 `envLocked == true` 显示）：圆角 `10pt`、`tokens.fill1`、`padding: 8×10pt`、`Lock` `14pt tokens.accentInk` + 文案 `"已锁定环境：Agent 仅可在已挂载环境间切换或新建临时沙箱，不可申请外部环境，文件空间只读；你仍可在此手动挂载或移除。"`（`11pt ink2`）。
  - 分组 1「本会话已挂载」（右侧带 `tabular-nums` 数量）：
    - 无挂载显示 `"暂未挂载环境，可从下方添加。"`（`11pt ink3`）。
    - 每行采用 `row--split`（最小高 `44pt`，圆角 `10pt`，焦点行底色 `tokens.accentFill1`）：
      - 左侧点击热区（`minHeight: 40pt`）：电脑行显示 `6pt` 在线/离线状态灯，虚拟工作区/基础沙箱显示 `14pt Server`；主标题为设备/工作区名（`12pt Medium`），副标题非焦点为 `"本机"` / `"在线 · darwin/arm64"` / `"临时环境"` / `"云端虚拟环境"`，焦点行加前缀 `"当前焦点 · "` 并右侧显示 `14pt Check`（`tokens.accentInk`）。离线电脑禁用切焦点（`opacity: 0.5`）。
      - 右侧移除按钮（`removable == true`）：`32×28pt` 胶囊按钮（`fill1`，悬停/按压转 `dangerSoft` + `dangerInk`），`12pt X`，`aria-label="移除 <name>"`。
  - 分组分隔线（`1pt tokens.line`，水平边距 `10pt`）+ 分组 2「可添加到本会话」（当有未挂载的本机、已配对电脑或持久化云端工作区时显示）：
    - 每行静态展示 `Server`/`Laptop` `14pt` + 名称与副标题 + 右侧胶囊按钮 `"+ 挂载"`（`height: 28pt`，`accentFill1` + `accentInk`，离线设备禁用 `opacity: 0.35`）。
  - 错误提示（`mountError` 非空时 `12pt dangerInk`）+ 底部提示（新会话：`"新会话的选择会保存为默认电脑，以后的新会话也会挂上它。"`；已有会话：`"在已挂载环境间点击即可切换焦点；移出后 Agent 立即失去访问权。"`）。
- **API / Store 绑定**：
  - 读取：`GET /api/branches/{id}/environment`、`GET /api/environment/default`、`GET /api/machines`、`GET /api/containers`（有沙箱时）。
  - 新会话默认电脑：`PUT /api/environment/default` `{ "machine_id": "<id>" }`（`""` 清空）。
  - 挂载：`POST /api/branches/{id}/environment/mounts` `{ "machine_id": "..." }` 或 `{ "world_id": "..." }`。
  - 移除：`DELETE /api/branches/{id}/environment/mounts/{machineId}` 或 `DELETE /api/branches/{id}/environment/world-mounts/{worldId}`。
  - 切焦点：`PUT /api/branches/{id}/environment/focus` `{ "kind": "machine", "machine_id": "..." }` / `{ "kind": "sandbox", "world_id": "..." }` / `{ "kind": "none" }`。
- **全状态矩阵**：`loading/busy`（操作在途整区 `aria-busy` 禁用所有按钮防并发竞态）、`empty`、`default`、`selected/active`（焦点行 `accentFill1`）、`error`（红字内联错误）、`disabled`（离线设备不可聚焦/挂载）、通用 5 态。
- **手势 / 动画 / 触觉**：切换焦点/挂载/移除成功触发 `tactile.branchSwitchTick()`。

---

### `PNL-04` 锁定环境开关磁贴（`lock`）

- [x] **`PNL-04` 锁定环境开关磁贴（`lock`）** — 已落地（`SessionPanel/SessionPanelController+Environments.swift`、`SessionPanelView.swift`）
- **Web 参考**：`web/src/components/chat/sessionPanel/SessionPanel.vue`（`handleToggleLock`、`lockUnavailableNotice`）、`web/src/features/machines/api/machineApi.ts`（`putBranchEnvLock`）
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **目标规范**：
  - 可用条件：`mode != .chat`，且（已有会话恒可切换，或新会话满足 `!capabilities.sandboxes.isEmpty || envLocked`）。
  - 无沙箱提示条：当预设设置了 `envPolicy == .isolated`、当前是新会话、能力已加载且 `capabilities.sandboxes.isEmpty` 时，在面板顶部展示圆角 `10pt` `fill1` 提示 `"默认锁定环境需要沙箱部署"`（同时同步至 `HDR-04` 顶栏 warning 胶囊）。
  - 交互行为：
    - 新会话：仅切换本地 `draftEnvLocked`，首条消息调用 `POST /api/trees` 时携带 `{ env_policy: "isolated", lock_env: true }`（显式解锁则传 `{ lock_env: false }`），且锁定态不附带物理电脑 `mount`。
    - 已有会话：立即调用 `PUT /api/branches/{id}/environment/lock` `{ "locked": true|false }`，请求期间置 `lockBusy = true` 禁连点。
- **API / Store 绑定**：`PUT /api/branches/{id}/environment/lock`。
- **全状态矩阵**：`default`（未锁定）、`selected/active`（锁定态整块变强调色 `is-toggle-on`）、`busy`（禁用）、`disabled`（Chat 模式或无沙箱新会话）、通用 5 态。
- **手势 / 动画 / 触觉**：切换锁定触发 `tactile.modeToggle()`。

---

### `PNL-05` 能力开关区（`tools`）与三级下钻「默认画图模型」（`imageModel`）

- [x] **`PNL-05` 能力开关区（`tools`）与三级下钻「默认画图模型」（`imageModel`）** — 已落地（`SessionPanel/SessionPanelCapabilitiesSection.swift`）
- **Web 参考**：`web/src/components/chat/sessionPanel/SessionPanelSections.vue`（`section === 'tools'` & `'imageModel'`）、`web/src/features/agent/api/agentApi.ts`（`GET /api/tools`）
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **目标规范**：
  - **一级 `tools` 列表**：
    - 每行 `minHeight: 44pt`、`padding: 8×10pt`、`cornerRadius: 10pt`，整行点击与右侧 `MochySwitchView(size: .sm)`（`28×16pt`，严禁使用原生 `UISwitch`）均可切换开关。
    - 图标映射（`16×16pt`, `tokens.ink3`）：`agent -> AgentSymbol`、`web -> Globe2`、`s3 -> FileText`、`image -> Image`、其他（如代码/终端）`-> Code2`。
    - 说明展开：若 `tool.description` 非空，标题旁放 `20×20pt` 圆形 `Info`（`13pt`）按钮，点击仅手风琴式展开当前一条（`openInfoId`），在下方展示 `padding: 0 10 6 36pt` 的 `11pt ink3` 说明文字。
    - 画图能力副入口：当 `tool.id == "image"` 且已开启时，标题下方展示子链接按钮 `"全局默认 · \(defaultImageModelName)"` + `12pt ChevronRight`，点击下钻至 `imageModel` 视图。
  - **二级 `imageModel` 列表**（`role="menu"` 单选）：
    - 顶部提示：`"全局默认，所有 Agent 共用；留空则自动选用首个可用模型。"`（`11pt ink3`）。
    - 首项 `"自动"`（`20×20pt` `fill2` 圆底 + `13pt Image` 图标，副标题 `"自动选用首个可用的画图模型"`，选中时底色 `accentFill1` + 右侧 `14pt Check` `accentInk`）。
    - 其余项：过滤出所有 `outputsImage == true` 的目录模型，展示 `20pt ModelAvatar` + 模型名 + 若不可用显示 `11pt AlertCircle` + `warnInk` 原因。
    - 空态：`"还没有可用的画图模型，请先在模型设置中启用。"`。
    - 保存失败内联红字：`"保存默认画图模型失败，请重试"`。
- **API / Store 绑定**：工具列表 `GET /api/tools`；画图模型切换写入 `PATCH /api/preferences` `{ "default_image_model": "<id>" }`（`""` 为自动），写入在途禁连点。
- **全状态矩阵**：`default`、`selected/active`（单选行 `accentFill1`；开关行底色保持透明由 `MochySwitchView` 表达）、`busy`、`empty`、`error`、通用 5 态。
- **手势 / 动画 / 触觉**：开关切换触发 `tactile.modeToggle()`；选择模型触发 `tactile.branchSwitchTick()`。

---

### `PNL-06` Skills 开关区（`skills`）

- [x] **`PNL-06` Skills 开关区（`skills`）** — 已落地（`SessionPanel/SessionPanelCapabilitiesSection.swift`）
- **Web 参考**：`web/src/components/chat/sessionPanel/SessionPanelSections.vue`（`section === 'skills'`）、`web/src/features/agent/api/agentApi.ts`（`GET /api/skills`）
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **目标规范**：
  - 数据源：`GET /api/skills`，过滤掉 `disable_model_invocation == true` 的项。
  - 空态：`"还没有可用的 Skill。"`（`11pt ink3`）。
  - 列表项：`minHeight: 44pt`、`padding: 8×10pt`、`cornerRadius: 10pt`，左侧 `VStack(spacing: 3)` 展示 `skill.name`（`12pt Medium ink`）+ `skill.description`（`11pt Regular ink2`，单行截断），右侧 `MochySwitchView(size: .sm)`（`28×16pt`）。
- **API / Store 绑定**：修改当前会话草稿 `draft.skills`，发送时随 `agent.skills` 传给后端。
- **全状态矩阵**：`empty`、`default`、开关 on/off、通用 5 态。
- **手势 / 动画 / 触觉**：切换开关触发 `tactile.modeToggle()`。

---

### `PNL-07` 运行中后台任务与子 Agent 区（`running`）

- [x] **`PNL-07` 运行中后台任务与子 Agent 区（`running`）** — 已落地（`SessionPanel/SessionPanelResourcesSection.swift`、`SessionPanelController+Resources.swift`）
- **Web 参考**：`web/src/components/chat/sessionPanel/SessionPanelSections.vue`、`useSessionResources.ts`、`sessionResources.ts`、`web/src/features/chat/composables/backgroundTasks.ts`、`web/docs/behavior/sessions.md` §6
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **目标规范**：
  - 数据聚合：
    - 面板打开时拉取 `GET /api/trees/{treeId}/tasks?agents=1`（返回 `{ tasks: BackgroundTask[], agents: TaskAgent[] }`）；树活动版本前进、App 回前台或网络恢复时刷新，失败 `3s` 后重试，面板关闭停止。
    - 后台任务按 `task_id` 去重、子 Agent 按其运行分支 `subagentBranchId`（通过同树内匹配 `origin.spawned_by_tool_call_id` 或 `agents` 列表补齐）去重，最新在前；地图选中历史节点时只汇总选中路径上的调用。
  - 列表渲染：
    - 空态：`"没有运行中的后台任务或子 Agent。"`（`11pt ink3`）。
    - 运行中行（`minHeight: 44pt`）：左侧 `28×28pt` 圆角 `8pt` 图标块（`tokens.runSoft` 底 + `tokens.runInk` 图标：`TerminalSquare` / `AgentSymbol` `14pt`）+ 标题与副标题（停止中显示 `"正在停止…"`，失败显示 `"停止失败，请重试"`）+ 右侧操作胶囊（高 `28pt`, `minWidth: 32pt`, 圆角 `14pt`, `fill1`）：
      - 若有 `sessionId`：`"打开"` 按钮（关闭面板并跳转到该子会话）。
      - 若有 `taskId` 或 `sessionId`：停止按钮（`12pt Square`，停止中为 `12pt Loader2` 旋转并禁用防二次点击）。
    - 已结束折叠区（`ended.count > 0`）：展开按钮 `"已结束 \(ended.count)"` + `12pt ChevronDown`（展开转 `180°`）；内行整行 `opacity: 0.6`、图标块降为 `fill1` + `ink3`，仅保留 `"打开"` 按钮。
  - 停止路由规则：有 `taskId` 走 `POST /api/trees/{treeId}/tasks/{taskId}/cancel`；纯前台子分支走 `POST /api/branches/{sessionId}/cancel`（有 `activeId` 时附 `?active_id=<activeId>`）。
- **API / Store 绑定**：`GET /api/trees/{treeId}/tasks?agents=1`、`POST /api/trees/{treeId}/tasks/{id}/cancel`、`POST /api/branches/{id}/cancel`。
- **全状态矩阵**：`empty`、`default`（运行中 + 可折叠已结束）、`busy`（停止中禁用按钮）、`error`（`"停止失败，请重试"`）、通用 5 态。
- **手势 / 动画 / 触觉**：点停止触发 `tactile.modeToggle()`；展开折叠触发 `tactile.branchSwitchTick()`。

---

### `PNL-08` 会话文件区（`files` / `SessionFilesSection`）

- [x] **`PNL-08` 会话文件区（`files` / `SessionFilesSection`）** — 已落地（`SessionPanel/SessionPanelResourcesSection.swift`、`SessionPanelModels.swift`）
- **Web 参考**：`web/src/components/chat/sessionPanel/SessionFilesSection.vue`、`web/src/components/chat/sessionPanel/sessionFiles.ts`、`web/src/features/chat/api/branchFilesApi.ts`
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **目标规范**：
  - 请求：`GET /api/branches/{branchId}/files`（`404`/`405` 视为空列表 `[]`）；面板打开时读取，消息数变化时自动刷新，面板关闭取消在途请求。
  - 状态展示：
    - 加载中（列表为空）：`14pt` 旋转器 + `"正在加载文件…"`（`12pt ink3`）。
    - 加载失败（列表为空）：红字错误信息（默认 `"文件列表加载失败"`）+ 胶囊按钮 `RefreshCw 12pt` + `"重试"`。
    - 空态：`"本会话还没有相关文件。"`（`11pt ink3`）。
  - 文件行（`minHeight: 44pt`, `padding: 8×10pt`, `cornerRadius: 10pt`）：
    - 图标（`15pt`, `tokens.ink3`）：已删 `FileQuestion`、图片 `Image`、Markdown `FileText`、文本/代码 `Code2`、其他 `File`。
    - 标题：正常 `file.name`；已删除 `"[附件已删除] \(file.name)"`（整行 `opacity: 0.6` 且禁用）。
    - 副标题（`11pt ink2`）：已删为 `"\(来源) · 已删除"`；正常为 `"[上传|交付|引用] · [Uploads|文件空间|会话附件] · [大小]"`。
  - 点击行为：关闭面板并唤起全屏 `FilePreviewPane`（若存在 `path`/`fileId` 且开启云空间则走云空间源，否则走分支附件 `GET /api/branches/{id}/attachments/content?ref=...`）。
- **API / Store 绑定**：`GET /api/branches/{branchId}/files`、`FilePreviewStore.open(...)`。
- **全状态矩阵**：`loading`、`error`、`empty`、`default`、`disabled`（已删除文件）、通用 5 态。
- **手势 / 动画 / 触觉**：点击文件触发 `tactile.branchSwitchTick()`。

---

### `PNL-09` Monitor 定时巡检区（`monitor`）

- [x] **`PNL-09` Monitor 定时巡检区（`monitor`）** — 已落地（`SessionPanel/SessionPanelResourcesSection.swift`、`SessionPanelController+Resources.swift`）
- **Web 参考**：`web/src/components/chat/sessionPanel/SessionPanelSections.vue`、`sessionMonitors.ts`、`web/src/features/chat/composables/monitors.ts`、`web/docs/behavior/sessions.md` §6
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **目标规范**：
  - 请求策略（零后台浪费）：**仅当会话面板打开时**拉取 `GET /api/trees/{treeId}/monitors`（覆盖整棵根树含子 Agent 创建的 Monitor）；树活动版本变化、App 回前台、网络恢复时刷新；失败 `3s` 重试；面板关闭立即停止计时器与请求。
  - 客户端时钟推进：面板开启期间每 `30s` 更新 `now` 重算下一次触发文案；对于间隔型 Monitor 若 `next_at <= now`，按 `next_at + k × interval_ms` 推进到第一个晚于 `now` 且不晚于 `expires_at` 的时刻，已过期或定时型到点则显示 `"检查中"`；cron 型在最早到期时刻后 `+2s` 自动重拉一次列表。
  - 列表渲染：
    - 空态：`"没有运行中的 Monitor。"`。
    - 活跃行：`28×28pt` 图标块（`runSoft` + `runInk` `14pt Eye`）+ 4 行文字栈：
      1. 标题：`description` 非空取说明，空则取 `id`（`12pt Medium ink`）。
      2. 节拍与下次：`schedule`（如 `"每 10 分钟 · 下次 14:32"`、`"定时 12月5日 09:00"`）。
      3. 详情：`stopping ? "正在取消…" : (cancelFailed ? "取消失败，请重试" : "[带检查命令|无检查命令] · 已触发 N 次")`（流式 Monitor 省略检查命令字样；失败标 `dangerInk`）。
      4. 可选最后错误：`last_error`（`11pt dangerInk`）。
      - 右侧取消按钮：`32×28pt` 胶囊（`12pt Square` / 取消中 `12pt Loader2` 旋转并禁用）。
    - 已结束折叠区（`"已结束 \(count)"`）：行 `opacity: 0.6`，`schedule` 展示结束原因 + 节拍，8 种状态中文映射严格对齐：
      - `done -> "已完成"`、`expired -> "已过期"`、`cancelled -> "已取消"`、`check_failing -> "检查连续失败"`、`environment_gone -> "环境已不可用"`、`exited -> "命令已退出"`、`branch_deleted -> "对话已删除"`、`failed -> "失败"`。
- **API / Store 绑定**：`GET /api/trees/{treeId}/monitors`、`POST /api/trees/{treeId}/monitors/{id}/cancel`。
- **全状态矩阵**：`empty`、`default`、`busy`（取消中）、`error`（`"取消失败，请重试"` 直到下次刷新成功撤除）、通用 5 态。
- **手势 / 动画 / 触觉**：取消触发 `tactile.modeToggle()`。

---

### `PNL-10` 用量统计与手动压缩上下文（`UsageDetails`）

- [x] **`PNL-10` 用量统计与手动压缩上下文（`UsageDetails`）** — 已落地（`SessionPanel/UsageDetailsView.swift`、`SessionPanelModels.swift`）
- **Web 参考**：`web/src/components/chat/UsageDetails.vue`、`web/src/components/chat/AgentChatCard.vue`（`canCompact`、`compactContext`）、`web/docs/behavior/sessions.md` §6
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **目标规范**：
  - 路径统计口径：输入/输出/缓存/调用次数包含分叉点前的父路径（尾页 `usage_before` + 当前可见消息 + 实时用量），排除兄弟分支；地图选点仅汇总截至选中节点路径；上下文圆环/进度条取最近一次模型调用的上下文读数。
  - 空态（`usage == nil`）：`"还没有用量数据。"`（`11pt ink3`）。
  - 上下文头行：`HStack` 两端对齐：左 `"上下文"`（`12pt inkSoft`），右 `"\(formatTokens(context)) / \(formatTokens(limit)) · \(formatPercent(share))"`（`12pt Medium ink`，`tabular-nums`，`/ limit` 用 `400 ink2`）。
  - 进度条（有 `share` 时）：高 `4pt`、全圆角、底槽 `tokens.fill2`、前景填充默认 `tokens.ink3`、警戒态（`usage.warn == true`）转 `tokens.warn`，宽度以 `MochyMotion.layout` 动画过渡。
  - 辅助说明：
    - `usage.warn`：`"接近上限，超出时会压缩较早的对话。"`（`11pt warnInk`）。
    - 存在自动压缩阈值 `< window`：`"模型窗口 \(W) · 达到 \(T) 时自动压缩"`（`11pt ink2`）。
    - 无窗口登记：`"这个模型没有登记上下文窗口，可在模型管理里填写。"`（`11pt ink2`）。
  - 4 列统计网格（`grid-cols-4`, `gap: 12pt`, `marginTop: 12pt`）：标签 `11pt ink2`，数值 `12pt Medium ink tabular-nums`：
    1. `缓存命中`（`cacheRate` 或 `"—"`）
    2. `输入`（`formatTokens(input)`）
    3. `输出`（`formatTokens(output)`）
    4. `模型调用`（`"\(rounds) 次"`）
  - 手动压缩区（仅真实会话 `conversationId != nil` 显示，顶距 `12pt` + `1pt tokens.line` 顶分隔线）：
    - 全宽按钮（高 `>= 36pt` 手机端 / Web `32pt`，圆角 `8pt`，`1pt tokens.line`，填充 `fill1`，按压 `fill2`，`12pt Medium ink`）：图标 `Layers 14pt`（压缩中 `Loader2` 旋转），文案 `"压缩上下文"` / `"正在压缩上下文…"`。
    - 禁用条件：`!canCompact || compacting`（正在运行/流式、纯画图模型、或上次压缩点后无已完成的非隐藏助手回复），禁用 `opacity: 0.45`。
    - 与输入框直接发送 `/compact`（无附件）完全同源；非法时机在顶栏 `HDR-04` 弹对应错误提示（`"新对话暂无可压缩的上下文"` / `"当前正在回复中，请稍后再压缩上下文"` / `"当前图片生成模型不支持上下文压缩"` / `"当前没有可压缩的历史对话"`）。
- **API / Store 绑定**：`POST /api/branches/{branchId}/compact`，Body `{ "key": "<runKey>", "agent"?: <WireAgentSelection> }` → 202 接 SSE 流，收到 `STEP_STARTED/FINISHED { stepName: "context_compaction" }` 与 `ACTIVITY_SNAPSHOT(context_compaction)`。
- **全状态矩阵**：`empty`、`default`、`warn`、`busy`（压缩中）、`disabled`、通用 5 态。
- **手势 / 动画 / 触觉**：点击压缩触发 `tactile.modeToggle()` 并收起会话面板。

---

### `PNL-11` 面板底部三大动作：`SaveAgentDialog`、`截图分享` 多选导出与 `管理 Agent/模型`

- [x] **`PNL-11` 面板底部三大动作：`SaveAgentDialog`、`截图分享` 多选导出与 `管理 Agent/模型`** — 已落地（`SessionPanel/SaveAgentDialogView.swift`、`Share/ChatShareBarView.swift`、`Share/ChatShareRenderer.swift`）
- **Web 参考**：`web/src/components/chat/agent/SaveAgentDialog.vue`、`web/src/features/agent/api/agentApi.ts`、`web/src/components/chat/ChatCard.vue`（`chat-share-*`）、`web/src/features/chat/share/useSharePreview.ts`
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`WEB-PIXEL-PARITY` + `IOS-NATIVE-R2`（理由：截图导出落地阶段调用 iOS 原生 `ImageRenderer` + `UIActivityViewController` / `UIPasteboard` / 相册保存，替代浏览器 Blob 下载）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **目标规范**：
  1. **`SaveAgentDialog`（「存为 Agent」）**：
     - 模态居中浮层（宽 `min(400pt, screenWidth - 32pt)`，圆角 `16pt`，内边距 `23pt`，背景 `tokens.raised`，遮罩 `dialog-backdrop` 浅色 `0.22`/深色 `0.45`）。
     - 标题：未保存预设 `"给这个 Agent 起个名字"`；已保存预设 `"保存 Agent"`；右上 `X` 关闭（保存中禁用关闭）。
     - 副标题：新建 `"保存当前模型、思考选项与能力配置，下次可以直接选用。"`；更新 `"未保存修改会继续保留，保存后将写回预设并同步到其他设备；提示词与描述请在设置页编辑。"`；另存 `"以当前配置另存为新的 Agent，不会改动原预设；提示词与描述请在设置页编辑。"`。
     - 名称输入框：`surface-input`，最大 `40` 字，placeholder `"例如：我的资料助手"`。
     - 配置摘要框（圆角 `9pt`，`1pt tokens.edge`，`fill1`，内边距 `13pt`）：模型头像 + 模型名 + 右对齐思考档位摘要 + 已启工具名称（`" · "` 连接，空则 `"未启用工具"`）+ 指令预览。
     - 若基于已保存预设：单选组 `"更新当前 Agent"` / `"另存为新 Agent"`。
     - 按钮栏：`"取消"`（`fill1`）+ 主按钮（`accent` + `onAccent`）：`"保存中…"` / `"保存修改"` / `"保存 Agent"`；禁用条件：空名、保存中、更新模式无改动、或目标已被删除（红字 `"该 Agent 已被删除，无法更新；可改为「另存为新 Agent」。"`）。
     - API：新建 `POST /api/agents` `{ spec }`；更新 `PATCH /api/agents/{id}` `{ version, ...overrides }`；处理 `409 conflict`（`"Agent 已被其他操作修改，请刷新后重试"`）、`409 name_taken`（`"已有同名 Agent"`）、`404`/`preset_not_found`（`"该 Agent 已被删除，无法更新。"`）。
  2. **`截图分享`（多选消息长图导出）**：
     - 入口：会话面板 `"截图分享"`（默认全选当前可见行）或消息长按菜单 `"多选"`（仅选中触发该菜单的那一条）。
     - 预览态变形：隐藏底部输入框与返回底部按钮，消息卡片整体微缩 `scale(0.985)`（`220ms ease`）带 `12pt` 圆角与 `elev1` 浮于 `muted` 衬底上；每条消息/章节左侧出现 `32×32pt` 勾选框（`ShareCheckMark`）；顶栏右侧出现高亮激活的退出按钮（`Share2`）。
     - 底部控制条（`share-shellbar`，`180ms` 上移 `6pt` 淡入）：
       - 选项组：`"全选"` / `"取消全选"`；若有重试过程则出现 `"重试信息"` 复选开关；主题分段 `"白天"`（`Sun`）/ `"夜间"`（`Moon`）（初始跟随当前系统深浅色，可独立切换预览和导出主题）。
       - 状态栏：`"已选择 M / N 条"`（生成中追加 `" · 当前会使用已经显示的内容"`）、`"正在生成 JPG..."`、`"JPG 已复制到剪贴板"`、`"已打开系统保存面板"` 或红字错误。
       - 导出按钮（高 `36pt`，圆角 `8pt`）：`"复制 JPG"`（写入 `UIPasteboard.general.image`）+ 主按钮 `"保存 / 分享 JPG"`（离屏渲染含标题药丸 + 选中气泡的长图，通过 iOS `UIActivityViewController` 分享或直存相册）。
  3. **`管理 Agent` / `管理模型`**：
     - 关闭会话面板，按当前会话模式与选中项自动切至「设置」Tab 并深链打开对应设置子页（Agent 模式且选了预设 → 该 Agent 详情页；否则 → Agent 列表或当前模型详情页）。
- **全状态矩阵**：`default`、`loading/saving/rendering`、`error`（409/404/导出失败）、`disabled`、`light`/`dark` 导出预览独立切换、通用 5 态。
- **手势 / 动画 / 触觉**：勾选消息、切主题触发 `tactile.branchSwitchTick()`；保存成功/复制导出成功触发 `tactile.runEnded(succeeded: true)`。

---

## §4 会话地图 `ConversationMap` 2D 交互式分支树

### `MAP-01` 地图入口、按需加载与实时消息树同步

- [x] **`MAP-01` 地图入口、按需加载与实时消息树同步** — 已落地（`Map/ConversationMapController+Sync.swift`）
- **Web 参考**：`web/src/components/chat/AgentChatCard.vue`（`toggleMap`）、`web/src/features/chat/composables/useConversationMapSync.ts`、`web/docs/behavior/conversation-tree.md` §4
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **目标规范**：
  - 打开条件：有真实 `conversationId` 且有消息或树节点；**运行中允许随时打开**。
  - 首次加载：发 `GET /api/trees/{treeOrBranchId}/messages` 获取整棵树扁平消息并去重（按 `no`），按钮期间显示 `16pt` 旋转器且禁连点；首次失败弹出顶栏错误胶囊 `"地图加载失败，点击重试"`，不强行打开空白画布。
  - 打开后的实时同步：
    - 监听同树任一分支的 `activity.version` 变化：立即投影更新运行中占位节点，并在 **`80ms`** 防抖窗口内合并发一次 `GET /api/trees/{tree}/messages`（严格单飞，请求期间又有新版本则结束后补发一次）。
    - 当任意分支处于 `running` 或活动流离线时，开启 **`5s` 定时轮询** `GET /api/activity/list?tree={treeId}`（仅查本树）；App 退后台立即暂停定时器，回前台/网络恢复/活动流重连后立即核对一次。
    - 同步失败不清空已绘地图：按 `1s → 2s → 4s → ... → 30s` 指数退避重试，恢复成功后重置为 `1s`。
  - 隔离与清理：地图打开时底层聊天正文区置 `interactionBlocked = true`（不响应点击和滚动），输入框隐藏；关闭地图立即取消所有在途请求和定时器。
- **API / Store 绑定**：`GET /api/trees/{treeId}/messages`、`GET /api/activity/list?tree={treeId}`。
- **全状态矩阵**：`loading`（按钮旋转）、`error`（首次失败顶栏报错；打开后失败保留画面退避重试）、`streaming/busy`（实时刷新占位与文字）、`default`、通用 5 态。

---

### `MAP-02` 2D 地图视口点阵、防透点遮罩与三次贝塞尔曲线

- [x] **`MAP-02` 2D 地图视口点阵、防透点遮罩与三次贝塞尔曲线** — 已落地（`Map/ConversationMapCanvas.swift`、`Map/ConversationMapGeometry.swift`）
- **Web 参考**：`web/src/components/chat/ConversationMap.vue`（`.map-grid`、`gridMaskId`、`.map-edges`、`edgePath`、`createBranchFill`）
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`IOS-NATIVE-R2`（理由：使用 SwiftUI `Canvas` / Core Animation 实现 120Hz 原生点阵绘制、遮罩与曲线，所有视觉参数 100% 遵循 `WEB-PIXEL-PARITY`）
- **目标规范**：
  - 背景材质：全屏透明叠在会话画布之上（不覆盖 `MochyWindowCanvas` 的三束光），层级 `zIndex: 35`。
  - 点阵网格：步距 `20×20pt` 随相机 `(camera.x, camera.y, camera.zoom)` 同步变换，圆点半径 `0.8pt`，填充 `muted-foreground` `alpha: 0.20`。
  - **节点轮廓挖空遮罩**：点阵必须在每个可见节点（含堆叠卡片外轮廓 `stackShapes.outline`）下方挖空，使半透明消息气泡内部绝不透出网格圆点；卡片悬停/选中抬升 `lift` 时，遮罩与连线锚点必须同步使用 `visualRect`（`y - lift * progress`）防止漏点或脱线。
  - 树布局算法（`layoutConversationMap`）：
    - 稳定后序遍历分配叶子泳道，总览模式泳道宽 `290pt`，详情模式泳道宽 `238pt`，基础层高 `104pt`（工作卡下方额外留 `144pt`，堆叠卡下方额外留 `layers * 5pt`）。
    - **拉直当前活跃路径**：将 `activePath` 上所有祖先节点的 `x` 对齐至 `focusX` 并平移使活跃路径居中于 `x = 0`，绝不跨活跃路径调换兄弟顺序。
  - 三次贝塞尔连线（`M(x1,y1) C(x1, midY) (x2, midY) (x2,y2)`，`x1,y1` 取父卡底中点并叠加堆叠层偏移，`x2,y2` 取子卡顶中点）：
    - 普通分支线：`strokeWidth: 1.5pt`，色值 `muted-foreground` `alpha: 0.22`。
    - 选中预览路径（`previewPath`）：`strokeWidth: 1.5pt`，虚线 `dash: [4, 4]`，色值 `accent` `alpha: 0.50`（隐藏底部灰线）。
    - 当前活跃路径（`edgeCoverage > 0`）：`strokeWidth: 2.5pt`，实线，色值 `accent` `alpha: 0.80`，支持 `pathLength` 渐进生长动画。
    - 新到达节点连线：从父节点经 `260ms`（`SPRINGS.layout.response`）绘出，延迟 `200ms` 后节点卡片从顶边中点 `scale(0.6) → 1` 弹出（`MochyMotion.pop`）。
- **全状态矩阵**：覆盖 `default`、活跃路径高亮、预览虚线路径、实时到达动画、`reducedMotion`（禁生长与弹出动画）、通用 5 态。

---

### `MAP-03` 双层级节点卡片：总览工作卡（`244pt`）与详情消息节点（`180pt`）

- [x] **`MAP-03` 双层级节点卡片：总览工作卡（`244pt`）与详情消息节点（`180pt`）** — 已落地（`Map/ConversationMapNodeCardView.swift`）
- **Web 参考**：`web/src/components/chat/ConversationMap.vue`（`nodeWidth`、`nodeHeight`、`.map-node`、`.map-node.is-work`）、`web/src/features/chat/utils/conversationWorkGroups.ts`
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`WEB-PIXEL-PARITY`
- **目标规范**：
  - **层级 1 — 会话总览（Overview，默认进入）**：
    - `conversationWorkGroups` 自动将两条用户消息之间的整轮 AI 回复（含多轮工具与思考）聚合成一张工作卡，不依赖后端 `phase` 字段。
    - 用户节点尺寸：宽 `180pt`，高 `max(56 / zoom, 64) * zoom`。
    - 工作卡尺寸：宽 **`244pt`**，高 `max(136 / zoom, 152) * zoom`，圆角 **`16pt`**（底左角仍为 `6pt` 助手尾巴），内边距 `12×15pt`，垂直分布 `gap: 8pt`：
      - 顶栏（`12pt`）：左侧状态标签：`running`（`12pt Loader2` 旋转 + `"进行中"`，`accent`）/ `done`（`12pt Check` + `"已完成"`，`hsl(155 38% 44%)` / `okInk`）/ `error`（`5pt` 圆点 + `"有异常记录"`，`hsl(28 74% 51%)` / `warnInk`）；右侧若 `branchCount > 0` 显示 `12pt GitBranch` + 数量（`ink2`）。
      - 摘要预览区：`maxHeight: 54pt`，最多 3 行（`12pt/18pt`），过渡期间用纯文本截断，静止 `180ms` 后按 2 张/50ms 分批水合精简 Markdown 预览。
      - 底栏（顶分隔线 `1pt tokens.edge`，顶距 `8pt`，`12pt ink2`）：左侧 `"\(messageCount) 条消息"`（有工具追加 `" · \(toolCount) 次工具"`），右侧 `14pt ArrowUpRight`。
  - **层级 2 — 工作详情（Work Detail，双击或再点工作卡进入）**：
    - 展开该轮工作卡内的真实消息树节点（保留工具折叠堆叠、中间文字、图片、失败工具与真实分叉点）。
    - 消息节点尺寸：宽 **`180pt`**，高 `max(56 / zoom, 64) * zoom`，圆角 **`14pt`**，尾巴角 **`6pt`**（用户消息右下角 `6pt` + `bubbleUser`；助手消息左下角 `6pt` + `bubbleAssistant`），内边距 `8×10pt`。
  - 阴影与抬升：
    - 静止：`elev0`；悬停（指针设备）：`elev1` + 上抬 `2pt`；选中：`elev2` + 上抬 `4pt`（`260ms ease-out` 缓动）；选中并悬停附加 `0 0 18pt 2pt accent/0.30` 柔和辉光。
- **全状态矩阵**：`default`、`selected/active`（上抬 `4pt` + `elev2`）、`streaming/busy`、`error`、Markdown 水合前/后、通用 5 态。

---

### `MAP-04` 连续工具堆叠卡片（Stacked Tool Cards）

- [x] **`MAP-04` 连续工具堆叠卡片（Stacked Tool Cards）** — 已落地（`Map/ConversationMapGeometry.swift`、`Map/ConversationMapNodeCardView.swift`）
- **Web 参考**：`web/src/features/chat/utils/conversationStackShape.ts`、`web/src/features/chat/utils/collapseConversationTools.ts`、`web/src/components/chat/ConversationMap.vue`（`.map-stack-surface`）
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **目标规范**：
  - 合并规则：工作详情视图中连续的纯工具调用节点收成一叠（有后续 AI 正文则归入该正文卡，否则留汇总卡）；**保留失败的工具、带图片的回复、中间正文与实际分叉点不合并**。收拢纯属视觉表现，不改变聊天正文与分叉锚点。
  - 几何绘制（`conversationStackShape`）：
    - 后置层数：`count = min(3, max(0, stackLayers))`，每层步距 `STACK_STEP = 2.5pt` 向**左下角**偏移（第 `i` 层原点 `(-i * 2.5pt, +i * 2.5pt)`，最大偏移 `7.5pt`）。
    - **单一外轮廓填充（防半透明叠加变暗）**：所有层合并为同一条同向绕序联合路径 `outline`，一次性填充（`bubble-fill` 透明度提高 `+0.20` 封顶 `1.0`），确保窄边清晰可见而不产生双层叠加灰带。
    - 接缝描边（`seams`）：仅绘制前景完整边与各后置层露出的外弧段，使用左下 `0%` → 右上 `42%` 渐隐至 `0` 的 `1pt` 线性渐变（`muted-foreground` `0.09 → 0`），使右上边界完全干净不显双线。
    - 阴影落在最底层后置卡上（`translate(-offset, +offset)`），前景卡自身无外阴影。
    - 若某子节点从堆叠中某个中间工具分叉，连线起点自动沿 `parentLayer * STACK_STEP` 锚定到对应后置层底边。
- **全状态矩阵**：1/2/3+ 层堆叠 × `default`/`selected` × 通用 5 态。

---

### `MAP-05` 实时写作节点（`ConversationMapLiveWriting`）与终态保留规则

- [x] **`MAP-05` 实时写作节点（`ConversationMapLiveWriting`）与终态保留规则** — 已落地（`Map/ConversationMapLiveWritingView.swift`、`Map/ConversationMapController+Sync.swift`）
- **Web 参考**：`web/src/components/chat/ConversationMapLiveWriting.vue`、`web/src/components/chat/ConversationMapPointer.vue`、`web/src/components/chat/ConversationMap.vue`（`liveText`、`leavingPointers`、`ghostLayer`）、`web/docs/behavior/conversation-tree.md` §4
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`WEB-PIXEL-PARITY`
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **目标规范**：
  - 占位挂载：运行中的分支在末尾挂 `live:<sessionId>:<runId>` 占位节点（重试分支首条回复未落库前挂在 `path_end` 下）；每个运行中分支最多一个，刷新不跳位。
  - **模式 A — 本端持有流式文字（`liveText(sessionId)` 非空）**：
    - 卡片内显示最新尾部 `160` 字符（底部对齐，顶部 `0% → 40%` 垂直透明遮罩渐隐旧字），新到达文本片段以 `420ms` 从 `opacity: 0, blur(4pt)` 清晰浮现为正文。
    - 书写指针 `ConversationMapPointer`：`16×16pt` 强调色实心圆角箭头（尖端在 `(0, 0)`）+ 右下方 `(12, 11)` 处 `30×15pt` 胶囊标签（内嵌 2 枚 `3.5pt` 白点），尖端经 `MochyMotion.layout` 弹簧平滑跟踪末字右下角，移动时箭头以 `900ms` 周期做 `-7°/+5°/-4°/+6°` 轻微摇摆，静止 `500ms` 后回正。
  - **模式 B — 远端运行或首 token 到达前（`liveText` 为空）**：
    - 显示 3 条 `6pt` 高（行距 `14pt`）骨架条，宽度依次为 `100%` / `82%` / `56%`（圆角 `3pt`，`muted-foreground / 0.24`）。
    - `3600ms` 循环动画：指针依次拉出每行的 `1.5pt accent` 框选矩形（圆角 `5pt`），骨架条在框内去模糊显现后框消失，3 行完成后淡出重置。
  - **接管与退场无缝衔接**：
    - 当服务端落库真实回复（按 `final_message_id` 匹配）接管占位卡时：镜头不动、选中态无缝移交真实节点、旧占位内容冻结为 ghost 原地 `160ms` 淡出同时新内容淡入，书写指针在末位置 `scale(1 -> 0.3)` + 淡出退场。
    - **终态保留铁律**：运行结束后占位保留 **`LIVE_END_HOLD_MS = 3000ms`** 显示终态头（`succeeded -> "已完成"`、`failed -> "失败"`、`cancelled/interrupted -> "已终止"`），**仅限当前地图亲眼见过其处于 `running` 状态的运行**（从变成终态那一刻起算）；打开一个早已失败的历史会话绝不凭空闪现终态占位！切换会话清空 `seenRunning`。
- **API / Store 绑定**：`ChatSessionStore` 本地流式文本、`ConversationListStore` 活动状态、`seenRunning` / `runEndedAt`。
- **全状态矩阵**：`streaming`（有字/无字骨架）、`ended-hold`（3s 终态）、`reducedMotion`（无模糊与摇摆，骨架静止全显，指针停在第三行尾）、通用 5 态。

---

### `MAP-06` 叶子分支名标签与节点侧边快捷动作（`Fork` / `重试` / `阅读本轮回复`）

- [x] **`MAP-06` 叶子分支名标签与节点侧边快捷动作（`Fork` / `重试` / `阅读本轮回复`）** — 已落地（`Map/ConversationMapNodeCardView.swift`、`Map/ConversationMapView.swift`）
- **Web 参考**：`web/src/components/chat/ConversationMap.vue`（`.map-branch-name`、`.map-node-actions`）、`web/src/features/chat/utils/conversationMapActions.ts`
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`WEB-PIXEL-PARITY`（移动端补充：无 hover，选中节点时常显动作按钮并将触控热区扩大至 `36×36pt`）
- **目标规范**：
  - 叶子分支名（`isLeaf(node.id) && node.branchName` 非空）：位于卡片正下方 `8pt` 水平居中，`12pt` 单行不换行，默认 `tokens.ink2`，当前活跃分支使用 `tokens.accent`。
  - 节点右侧动作按钮（位于卡片右缘 `left: 100%`，用户节点顶对齐、助手/工作节点底对齐；视觉 `22×22pt` 圆角 `6pt`，iOS 触控热区扩至 `36×36pt`，`tokens.ink3`，按压态 `accentFill1` + `accent`）：
    1. **总览工作卡**（`node.work != nil`）：图标 `FileText 12pt`，标签 `"阅读本轮回复"`；点击关闭地图并直接跳至该轮最终消息 `work.finalId` 对应分支。
    2. **用户消息节点**：图标自定义 `13×13pt` 分叉箭头 SVG，标签 `"修改后另开一枝 (Fork)"`；点击关闭地图，加载该消息父节点之前的路径视图（`EntryView`），并将原消息文本与图片附件回填至底部输入框，下次发送成为兄弟分支。
    3. **助手消息节点（非工作卡）**：图标 `RotateCcw 12pt`，标签 `"重试"`（`retryDisabled` 时禁用）；点击关闭地图，收起后复用会话页同一个重试处理器从该轮用户消息重新生成，旧回答作为兄弟分支完整保留。
  - 可见规则：指针悬停或任意设备**选中该节点**时显示（地图开合动画 `busy` 期间隐藏）。
- **API / Store 绑定**：复用 `ChatSessionStore` 的 `selectMapTarget`、`regenerateMessage` 与 `setComposerText`。
- **全状态矩阵**：`default`（未选中隐藏）、`selected/active`（显示动作按钮）、`busy`（隐藏）、`disabled`（不可发时禁用助手重试）、通用 5 态。
- **手势 / 动画 / 触觉**：点击动作按钮触发 `tactile.modeToggle()`。

---

### `MAP-07` 面包屑导航、缩放控制条与缩略图 `ConversationMinimap`

- [x] **`MAP-07` 面包屑导航、缩放控制条与缩略图 `ConversationMinimap`** — 已落地（`Map/ConversationMapView.swift`、`Map/ConversationMinimapView.swift`）
- **Web 参考**：`web/src/components/chat/ConversationMap.vue`（`.map-breadcrumb`、`.map-controls`、`.map-help`）、`web/src/components/chat/ConversationMinimap.vue`
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`IOS-NATIVE-R1`（返回总览按钮、缩放控制条与缩略图采用 Liquid Glass 浮层壳；几何尺寸与信息完全 `WEB-PIXEL-PARITY`）
- **目标规范**：
  1. **顶部面包屑**（`top: headerClear + 10pt` 对应 Web `62px`，窄容器左右边距 `16pt` / Regular 宽容器 `24pt`，`gap: 10pt`，`12pt ink2`）：
     - 总览态：`14pt Layers` + `"会话总览"` + 计数 `"\(assistantWorkCount) 轮工作"`（`12pt ink3`）。
     - 工作详情态：可点击玻璃岛按钮 `ArrowLeft 14pt` + `"会话总览"`（圆角 `8pt`，`padding: 6×8pt`，`aria-label="返回会话总览"`）+ `12pt ChevronRight ink3` + `scopeTitle`（该轮入口用户消息纯文本截断，`maxWidth: 440pt`）。
  2. **左下角缩放控件条**（`.map-controls`）：
     - 定位：`left: 16pt`, `bottom: max(16pt, safeAreaBottom + 8pt)`，玻璃浮层（圆角 `10pt`，内边距 `3pt`，`HStack(spacing: 0)`）。
     - 3 个 `34×34pt` 圆角 `8pt` 按钮（图标 `16pt`）：
       - `Minus`（`"缩小地图"`：`zoomBy(0.85, animate: true)`）
       - `Scan`（`"居中当前分支"`：`recenter()` 弹簧适应全树）
       - `Plus`（`"放大地图"`：`zoomBy(1.18, animate: true)`）
     - 连续快速点击须基于弹簧目标 `cameraMotion.target` 累乘而非当前帧位置，防止滞后。
  3. **右下角缩略图 `ConversationMinimap`**：
     - 定位与尺寸：窄容器（`< 600pt`）宽 **`144pt` × 高 `96pt`**，`right: 12pt`, `bottom: max(12pt, safeAreaBottom + 8pt)`；宽容器（`>= 600pt`）宽 **`180pt` × 高 `120pt`**，`right: 16pt`, `bottom: 16pt`。圆角 `12pt`，`1pt tokens.line`，玻璃底板 + `elev0`。
     - 绘制内容（逻辑 `viewBox 0 0 180 120` 等比投影）：`8×8pt` 点阵（`r=0.55pt` 同样挖空节点轮廓）+ 连线（普通 `0.8pt` / 预览虚线 `2 2` / 当前高亮 `1.2pt`）+ 节点小块（含堆叠轮廓；助手节点用 `muted-foreground / 0.18` 保证微缩清晰度）+ 当前视口框（圆角 `3pt`，填充 `accent/0.04`，描边 `1pt accent/0.40`）。
     - 交互：单击缩略图任意处使主相机按 `MochyMotion.layout` 弹簧平移对准该点；按住拖动实时以 `MochyMotion.stream` 紧跟手指移动主视口；地图开合动画 `busy` 时隐藏。
  4. **操作提示文案**（仅宽容器 `>= 600pt` 显示，窄容器 `< 600pt` 隐藏）：位于缩略图左侧，总览态 `"单击选中 · 再次点击工作卡片查看过程"`，详情态 `"单击选中 · 再次点击阅读原消息 · Esc 返回总览"`（`12pt ink3`）。
- **全状态矩阵**：`default`、`busy`（控件禁用、缩略图隐藏）、`scope == overview` vs `detail`、通用 5 态。
- **手势 / 动画 / 触觉**：点缩放/居中/返回总览触发 `tactile.branchSwitchTick()`。

---

### `MAP-08` 2D 相机物理手势、缩放范围与点击跳转/离开隔离规则

- [x] **`MAP-08` 2D 相机物理手势、缩放范围与点击跳转/离开隔离规则** — 已落地（`Map/ConversationMapController.swift`、`Map/ConversationMapView.swift`、`Header/ChatEntryViewBanner.swift`）
- **Web 参考**：`web/src/components/chat/ConversationMap.vue`（`startDrag`/`moveDrag`/`endDrag`/`fit`/`select`/`enterWork`/`leaveWork`/`close`）、`web/src/features/chat/utils/conversationMapCameraMotion.ts`、`web/docs/behavior/conversation-tree.md` §3–4
- **iOS 实现状态**：已在 `ios/` 落地并接入对应视图与 Store。
- **分类**：`IOS-NATIVE-R2`（理由：原生多点触控单指平移 + 双指捏合以两指中心为锚点缩放 + 120Hz `CADisplayLink` 惯性滑行；物理常数与导航状态机严格 `WEB-PIXEL-PARITY`）
- **目标规范**：
  - **相机数学与边界**：
    - 缩放范围严格限定 **`0.6x – 1.7x`**。
    - 初始 `fit()`：自动居中全树（`x = 0`, `y = 118pt`，缩放 `clamp(0.6, 1.0, min((W - 90) / (2*extent + cardW), (H - 190) / totalH))`，留出两侧动作按钮边距）。
    - 单指拖动（移动 `>= 4pt` 锁定为拖拽并抑制误点卡片）：任意节点卡片上直接起手也可平移画布（按钮工具栏除外）。
    - 双指捏合缩放：围绕两指几何中点 `(anchorX, anchorY)` 同心缩放；任一手指先抬起时自动 `rebaseGesture` 使剩余单指平滑继续拖拽不跳变。
    - 惯性滑行（Coast）：抬手前取最近 `100ms` 速度样本（若静止超过 `50ms` 则不滑行），以 `UIScrollView` 同款衰减常数 **`GLIDE_DECAY = 0.998 / ms`** 自由滑行直至剩余距离 `< 0.5pt`；滑行中任意点按立即刹车停止且不误选节点。
  - **节点点击与双态导航**：
    - 第 1 次轻点未选中节点：选中该节点（上抬 `4pt`、`elev2`、路径变为 `previewPath` 紫色虚线、触发 `tactile.branchSwitchTick()`），不立即关闭地图。
    - 再次轻点已选中节点：
      - 若在总览态点中工作卡 → **下钻进入工作详情**（保存总览相机/选中/覆盖度快照到 `overviewView`，详情卡片与连线向上 `8pt` 淡入到达 `map-scope-arrive`，自动选中 `work.finalId`）；点「会话总览」返回时精确恢复 `overviewView` 相机与选中态。
      - 若点中叶子/分支末端节点 → 关闭地图，直接打开该分支条目（`switch-branch`）。
      - 若点中中间历史节点 → 关闭地图，在原会话上叠加只读路径视图 **`EntryView`**（显示截至该节点路径，不改写原会话 `sessionId`、消息列表与指令哈希；原会话若在运行照常显示且可停；下次发送从此节点 `POST /api/trees/{tree}/fork` 另开新枝，收到 `202` 才创建新列表行并跳转）。
  - **离开地图节点自动回原分支**：
    - 停在历史节点 `EntryView` 上（未发出新消息）时，一旦切走（回列表、开别的会话、点原会话自身行、在地图点回原分支末尾），立即撤掉 `EntryView` 恢复原会话完整分支（按需重读历史，正在流式时不重读）。
  - **硬件键盘与系统返回**：按 `Escape`（或手势返回）在详情态先退回总览，总览态关闭地图回到会话。
- **API / Store 绑定**：`ChatSessionStore` `EntryView` 隔离状态、`POST /api/trees/{tree}/fork`。
- **全状态矩阵**：`default`、`dragging`（暂停 Markdown 预览水合，松手 `450ms` 后恢复）、`gliding`、`zooming`、`scopeChanging`、`reducedMotion`（禁惯性滑行与弹簧，直接落点）、通用 5 态。
- **手势 / 动画 / 触觉**：选中节点/切换层级触发 `tactile.branchSwitchTick()`；跳回分支/Fork 触发 `tactile.modeToggle()`。

---

## §5 本章现状盘点汇总表

| 编号 | 模块 | 分类 | 状态 | 一句话现状 / 缺口 |
|---|---|---|---|---|
| `HDR-01` | 左侧 `44pt` Liquid Glass 标题岛 & 草稿返回岛 | `IOS-NATIVE-R1` | `[x]` | 胶囊/圆岛、28pt 头像、光学居中与渐隐遮罩已完整落地 |
| `HDR-02` | 右侧动作岛组（父会话/地图/胶囊/分享退出） | `IOS-NATIVE-R1` | `[x]` | 已在 `ChatHeaderIslandsView.swift` 对齐 Web 4 动作岛与 Liquid Glass 壳 |
| `HDR-03` | `SubagentParentLink` 返回父会话按钮 | `IOS-NATIVE-R1` | `[x]` | 已落地 `Header/SubagentParentLinkView.swift`（手机圆岛 / iPad 胶囊） |
| `HDR-04` | `ChatHeaderNotice` 4 语义通知胶囊与 3 级优先级 | `IOS-NATIVE-R1` | `[x]` | 已落地 `Header/ChatHeaderNoticeView.swift` 4 语义与 3 级优先级仲裁 |
| `CAP-01` | `SessionCapsule` 4 种核心视觉状态 | `IOS-NATIVE-R1` | `[x]` | 已落地 `Header/SessionCapsuleView.swift` 四态与无障碍标签 |
| `PNL-01` | `SessionPanel` 双形态容器（`tiles` & `drawer`） | `IOS-NATIVE-R1` | `[x]` | 已落地 `SessionPanelView`/`TilesView`/`DrawerView` 双形态动态切换 |
| `PNL-02` | `SessionTile` 磁贴（含点亮/锁定/模糊遮罩/禁用） | `WEB-PIXEL-PARITY` | `[x]` | 已落地 `SessionPanel/SessionTileView.swift` 全状态 |
| `PNL-03` | 环境与电脑区（挂载/移除/切焦点） | `WEB-PIXEL-PARITY` | `[x]` | 已落地 `SessionPanelEnvironmentSection.swift` 与挂载/移除/切焦点 |
| `PNL-04` | 锁定环境开关磁贴与无沙箱提示 | `WEB-PIXEL-PARITY` | `[x]` | 已落地 `SessionPanelController+Environments.swift` 锁定切换与提示 |
| `PNL-05` | 能力开关区与三级下钻「默认画图模型」 | `WEB-PIXEL-PARITY` | `[x]` | 已落地 `SessionPanelCapabilitiesSection.swift`（`MochySwitch` + 三级画图模型） |
| `PNL-06` | Skills 开关区 | `WEB-PIXEL-PARITY` | `[x]` | 已落地 `SessionPanelCapabilitiesSection.swift` Skills 列表与开关 |
| `PNL-07` | 运行中后台任务与子 Agent 区（含停止与折叠已结束） | `WEB-PIXEL-PARITY` | `[x]` | 已落地 `SessionPanelResourcesSection.swift` 运行中与折叠已结束 |
| `PNL-08` | 会话文件区（`SessionFilesSection`） | `WEB-PIXEL-PARITY` | `[x]` | 已落地 `SessionPanelResourcesSection.swift` 文件加载/重试/预览钩子 |
| `PNL-09` | Monitor 定时巡检区（含 30s 推进与 8 种结束原因） | `WEB-PIXEL-PARITY` | `[x]` | 已落地 `SessionPanelResourcesSection.swift` 30s 时钟推进与取消 |
| `PNL-10` | `UsageDetails` 用量统计与 `压缩上下文` | `WEB-PIXEL-PARITY` | `[x]` | 已落地 `SessionPanel/UsageDetailsView.swift` 与手动压缩 |
| `PNL-11` | `SaveAgentDialog`、`截图分享` 多选导出与 `管理 Agent/模型` | `WEB-PIXEL-PARITY` / `IOS-NATIVE-R2` | `[x]` | 已落地 `SaveAgentDialogView`、`ChatShareBarView`/`Renderer` 与设置深链钩子 |
| `MAP-01` | 地图入口、按需加载与实时树同步 | `WEB-PIXEL-PARITY` | `[x]` | 已落地 `ConversationMapController+Sync.swift` 80ms 单飞防抖与 5s 轮询 |
| `MAP-02` | 2D 点阵遮罩挖空与三次贝塞尔曲线 | `IOS-NATIVE-R2` | `[x]` | 已落地 `ConversationMapCanvas.swift` 点阵挖空与三态贝塞尔边 |
| `MAP-03` | 总览工作卡（`244pt`）与详情消息节点（`180pt`） | `WEB-PIXEL-PARITY` | `[x]` | 已落地 `ConversationMapNodeCardView.swift` 双层级卡片 |
| `MAP-04` | 连续工具堆叠卡片（最多 3 层 `2.5pt` 偏移） | `WEB-PIXEL-PARITY` | `[x]` | 已落地 `ConversationMapGeometry.stackPaths` 联合轮廓与渐隐接缝 |
| `MAP-05` | 实时写作节点（文字/骨架/指针）与 3s 终态保留 | `WEB-PIXEL-PARITY` | `[x]` | 已落地 `ConversationMapLiveWritingView.swift` 与严格 3s 终态保留 |
| `MAP-06` | 叶子分支名与 `Fork`/`重试`/`阅读本轮回复` 快捷动作 | `WEB-PIXEL-PARITY` | `[x]` | 已落地 `ConversationMapNodeCardView.swift` 叶子名与选中侧边动作 |
| `MAP-07` | 面包屑、缩放控件条（`[-/Scan/+]`）与 `ConversationMinimap` | `IOS-NATIVE-R1` | `[x]` | 已落地 `ConversationMapView.swift` 与 `ConversationMinimapView.swift` |
| `MAP-08` | 2D 相机物理（`0.998` 滑行/捏合缩放）与 `EntryView` 跳转隔离 | `IOS-NATIVE-R2` | `[x]` | 已落地 `ConversationMapController.swift` 惯性滑行、捏合与 `EntryView` |

**合计**：共 **24** 项，已完成 **`[x]` = 24** 项，待补齐 **`[ ]` = 0** 项。
