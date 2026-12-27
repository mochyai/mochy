# 02 — 聊天悬浮顶栏、会话面板、长图分享与会话地图 UI/UX 执行规范

> 继承总纲：[docs/android-ui-spec.md](../android-ui-spec.md)（`WEB-PIXEL-PARITY` 默认基线、禁用 Material 3 组件/图标/Roboto/水波纹、四层 Z 轴栈与五层单向代码架构 `com.mochy.android.*`）。  
> 本分册完整定义对话详情页上方控制面与全屏空间覆盖层：Layer-2 顶部 `44.dp` 悬浮磨砂玻璃岛、`SubagentParentLink`、`ChatHeaderNotice`、`SessionCapsule` 四态状态机、`SessionPanel` 双形态（`tiles` 控制中心浮层与 `drawer` 抽屉页）全部 9 大子区与 `SaveAgentDialog`、多选 `ChatShareExport` 分块安全离屏长图渲染与原生分享/存图、2D 交互式 `ConversationMap`（含 L0 纯函数布局引擎、节点挖空点阵、三态贝塞尔边、双层级卡片、工具堆叠、流式书写指针与 `0.998/ms` 惯性相机），以及 Layer-3 LIFO 全屏工作区覆盖栈。

## 分类口径与玻璃宿主不变量

- **`WEB-PIXEL-PARITY`**：默认准则。所有信息架构、布局尺寸、OKLCH 令牌、图标语义、中文文案与业务状态机必须与 `web/` 逐项对齐。
- **`ANDROID-NATIVE-R1`**：Android 15/16 实时磨砂玻璃外框（顶部 `44.dp` 悬浮标题岛与动作岛、`SessionPanel` `tiles` 浮层、会话地图控件条与缩略图玻璃壳）及 `PredictiveBackHandler` 逐层返回编排。
- **`ANDROID-NATIVE-R2`**：Web 无法实现的原生能力（分块安全离屏长图 JPEG 渲染 + `Intent.ACTION_SEND` / `MediaStore` / `ClipboardManager` 桥接、120Hz 原生多点触控 Compose `Canvas` 2D 会话地图、`TactileEngine` 触感反馈）。
- **玻璃宿主透明度铁律**：所有承载 `MochyGlassModifiers`（`islandGlass` / `popoverGlass` / `plateGlass`）的容器自身 alpha 必须恒为 `1.0f`；禁用态仅将**内部子图标与文字**设为 `Modifier.alpha(0.45f)`，淡入淡出律动仅在专用图层或降级参数上插值，防止父级 `< 1f` alpha 破坏背景模糊采样导致背后文字清晰刺穿。

---

## §1 Layer-2 顶部 `44.dp` 悬浮磨砂玻璃岛与通知胶囊

### `HDR-01` 左侧标题胶囊岛（会话态 & 新草稿圆形返回岛）

- [x] **`HDR-01` 左侧标题胶囊岛（会话态 & 新草稿圆形返回岛）**
- **Web 参考**：`web/src/components/chat/ChatCard.vue`（`.chat-header-title-shell`、`.chat-island-back`、`.chat-title-text`）
- **目标 `.kt` 文件**：`android/app/src/main/java/com/mochy/android/features/chat/header/ChatHeaderIslands.kt`
- **分类**：`ANDROID-NATIVE-R1`（`ANDROID-NATIVE-R1-02`）
- **精确几何与材质规格**：
  - 顶栏行容器：浮在 `ChatTranscriptList` 之上（`Layer 2`），顶距 `WindowInsets.statusBars + 8.dp`（卡片非沉浸模式 `immersiveChat == false` 时顶距 `12.dp`），左右内边距 `12.dp`，高度 `44.dp`，左右两簇间保留至少 `8.dp` 弹性间距；消息滚动区顶部留白 `statusBars + 58.dp`（`44 + 8 + 6`），向上滚过的气泡在标题岛玻璃下方实时柔和模糊。
  - **形态 A — 已有会话（`hasConversation == true`，含叠加在原会话上的 `EntryView`）**：
    - 外壳：高 **`44.dp`**，最大宽为行剩余宽度，`RoundedCornerShape(percent = 50)`，`MochyGlassModifiers.islandGlass`（`tokens.island` 浅 `0.42f` / 深 `0.48f` + `10.dp` 模糊 + `1.70x / 1.55x` 饱和度）+ 135° `MochySpecularRim.Standard` + `MochyElevation.Elev0`（降透明模式退回 `tokens.raisedSolid`）。
    - 左侧返回/侧栏切换热区：`COMPACT` 档为 `44×44.dp` 返回圆区（居中 `ChevronLeft`，`contentDescription = "返回对话列表"`，`testTag = "chat.backButton"`）；`REGULAR` 档（`width ≥ 600dp && height ≥ 480dp`）隐藏返回箭头，仅在主列已收起或需要手动折叠时渲染 `44×44.dp` `MochyIconName.PanelLeft` 切换钮（快捷键 `Ctrl/Meta+Shift+S`），无水波纹按压态局部 `tokens.fill1` 圆底。
    - 右侧标题区（`Row(spacedBy = 8.dp, verticalAlignment = CenterVertically)`，右内距 `16.dp`）：
      - `28×28.dp` `ModelAvatar(size = AvatarSize.Title)`（应答者解析优先级：本会话 `responders` → 最后一条可见助手消息模型 → 当前输入框选中应答者；运行中叠加 `.Working` 姿态与 `0.85s` 锥形蓝环）。
      - 单行标题文字（`MochyTypography.bodyMedium` `14.sp/22.sp Medium`，`tokens.ink`，空标题回退 `"新对话"`，光学垂直微调 `offset(y = (-0.5).dp)`）：**严禁使用 `TextOverflow.Ellipsis` 省略号**；当文本实测宽度超出可用槽宽时，开启 `softWrap = false` 并在内层文本节点挂载 `graphicsLayer { compositingStrategy = CompositingStrategy.Offscreen }` + `drawWithContent` 绘制水平 `88% → 100%`（`Color.Black → Color.Transparent`，`BlendMode.DstIn`）尾部线性渐隐遮罩。
  - **形态 B — 新会话草稿（`hasConversation == false`）**：
    - 不渲染标题胶囊，收缩为一枚独立 **`44×44.dp` `CircleShape` 圆形返回玻璃岛**（`islandGlass` + 135° 切边 + `Elev0`），居中 `ChevronLeft`。

---

### `HDR-02` 右侧悬浮动作岛簇（父会话 / 会话地图 / 会话胶囊 / 分享退出）

- [x] **`HDR-02` 右侧悬浮动作岛簇（父会话 / 会话地图 / 会话胶囊 / 分享退出）**
- **Web 参考**：`web/src/components/chat/AgentChatCard.vue`、`web/src/assets/styles/utilities/button.css`（`.header-island-btn`）
- **目标 `.kt` 文件**：`android/app/src/main/java/com/mochy/android/features/chat/header/ChatHeaderIslands.kt`
- **分类**：`ANDROID-NATIVE-R1`（`ANDROID-NATIVE-R1-02`）
- **精确规格**：
  - 容器：`Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically)`。
  - 统一动作岛规格（对齐 `.header-island-btn`）：高度固定 **`44.dp`**，最小宽 `44.dp`；纯图标态为 `44×44.dp` `CircleShape`；带文字态为 `RoundedCornerShape(percent = 50)`、水平内边距 `14.dp`、图标与文字间距 `8.dp`、`MochyTypography.captionMedium`（`12.sp Medium`）；常态前景 `tokens.ink2`、底 `tokens.island`；激活/展开态（`isActive == true`）前景切 `tokens.accentInk`、底切 `tokens.islandActive`（降透明模式 `tokens.islandActiveSolid`）。
  - 4 枚条件性动作岛（自左向右）：
    1. `SubagentParentLink`（见 `HDR-03`，仅子任务会话显示）。
    2. **会话地图岛**：仅当 `branchId != null && (messages.isNotEmpty() || mapNodes.isNotEmpty())` 且未处于分享预览态时显示；常态 `MochyHugeicon(MochyIconName.MapPinned, 16.dp)`（首次加载树期间切换 `16.dp` 匀速旋转 `Loader2` 且禁连点）；地图已打开时呈激活态 `isActive = true`，当顶栏局部容器宽度 `maxWidth >= 600.dp`（`isWideViewport`）时展开为带字胶囊 `"返回对话"`，`< 600.dp` 时保持 `44×44.dp` 圆形激活岛。
    3. `SessionCapsule`（见 `CAP-01`，分享预览或会话地图打开时隐藏）。
    4. **退出分享预览岛**：仅在 `isSharePreviewActive == true` 时显示，`44×44.dp` 激活态圆岛，居中 `MochyHugeicon(MochyIconName.Share2, 16.dp, tokens.accentInk)`，`contentDescription = "退出截图分享"`。
- **触觉反馈**：点击任一动作岛触发 `TactileEngine.modeToggle()`。

---

### `HDR-03` 子会话返回父会话按钮（`SubagentParentLink`）与历史节点横幅（`ChatEntryViewBanner`）

- [x] **`HDR-03` 子会话返回父会话按钮（`SubagentParentLink`）与历史节点横幅（`ChatEntryViewBanner`）**
- **Web 参考**：`web/src/components/chat/SubagentParentLink.vue`、`web/docs/behavior/conversation-tree.md` §3–4
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/features/chat/header/SubagentParentLink.kt`（含 `ChatEntryViewBanner`）
- **分类**：`ANDROID-NATIVE-R1` / `WEB-PIXEL-PARITY`
- **精确规格**：
  - **`SubagentParentLink`**：当 `conversation?.origin?.parentBranchId != null` 时渲染；标签解析优先取父会话标题 → `spawnedByAgentName` → `"父会话"`；按顶栏局部容器宽度 `maxWidth >= 600.dp`（`isWideViewport`）切换形态——`< 600.dp` 收圆为 `44×44.dp` 图标岛（`MochyHugeicon(MochyIconName.ArrowLeft, 16.dp)`），`>= 600.dp` 展开为 `maxWidth = 256.dp` 带字胶囊；无障碍标签 `"返回父会话：$label"`；点击直接打开 `parentBranchId` 并触发 `TactileEngine.branchSwitchTick()`。
  - **`ChatEntryViewBanner`**：当用户在会话地图点选了非末尾的中间历史节点、当前正文区正叠加只读路径视图 `EntryView`（尚未发出新分叉消息）时，在顶栏下方提供轻量玻璃胶囊提示 `"正在浏览历史节点 · 发送消息将从此分叉"` + 右侧 `"回到当前末尾"` 快捷动作（点击调用 `ChatSessionStore.leaveEntryView()` 恢复原分支完整消息流）。

---

### `HDR-04` 顶部浮动语义通知胶囊（`ChatHeaderNotice` + 三级优先级仲裁机）

- [x] **`HDR-04` 顶部浮动语义通知胶囊（`ChatHeaderNotice` + 三级优先级仲裁机）**
- **Web 参考**：`web/src/components/chat/notice/ChatHeaderNotice.vue`、`useChatHeaderBanner.ts`、`web/docs/design-system.md` §5
- **目标 `.kt` 文件**：`android/app/src/main/java/com/mochy/android/features/chat/header/ChatHeaderNotice.kt`
- **分类**：`ANDROID-NATIVE-R1`（`ANDROID-NATIVE-R1-02`）
- **精确材质、几何与优先级状态机**：
  - 定位与尺寸：位于顶栏岛正下方 `8.dp` 水平居中，`widthIn(max = containerWidth - 32.dp)`，高度 `32.dp` 级，`RoundedCornerShape(percent = 50)`，内边距 `horizontal = 16.dp, vertical = 6.dp`，内部 `Row(spacedBy = 8.dp)`：`16×16.dp` 语义图标 + 单行文本（`MochyTypography.captionMedium` `12.sp/20.sp Medium`）。
  - 双层通透叠底材质（防发闷乳白）：底层 `tokens.noticeGlass`（`paneRgb` 浅 `0.22f` / 深 `0.20f` + `10.dp` 模糊）叠加顶层语义柔色 `*Soft`（合成总透度约 `30%–32%`），外缘绘制**仅覆盖左上受光侧、`48%` 处归零**的 `MochySpecularRim.Notice`（阴影侧与下缘零白边），投影 `MochyElevation.Notice`。
  - 4 种语义色调：
    - `Danger`（底 `+ dangerSoft`，字/图标 `dangerInk`）：离线 `"当前设备未连接网络"`（`WifiOff`）、停止/压缩/地图加载失败提示；
    - `Warn`（底 `+ warnSoft`，字/图标 `warnInk`）：`"默认锁定环境需要沙箱部署"`、中途修改指令导致提示词缓存重建提示；
    - `Ok`（底 `+ okSoft`，字/图标 `okInk`）：`"已复制"`（`MochyAnimatedCheckIcon`）；
    - `Neutral`（底 `island`，字/图标 `ink2`）：一般状态提示。
  - **三级优先级仲裁**：`Level 1` 瞬态操作反馈（如 `"已复制"` / `"压缩失败..."`，展示 `2400ms` 自动消退）> `Level 2` 设备离线（`ConnectivityManager` 无可用网络时常驻，恢复即撤）> `Level 3` 会话级持久提醒（无沙箱锁定提示、缓存重建提示；注意当历史节点 `EntryView` 覆盖在原分支上时暂时隐藏原分支的缓存重建提示，离开 `EntryView` 恢复）。
  - 进出场动效：`MochyMotion.fade`（`160ms`），`alpha 0f ↔ 1f` 配合 `translationY -4.dp ↔ 0.dp`（降动效仅变 alpha）。

---

## §2 会话胶囊 `SessionCapsule` 四态规范

### `CAP-01` `SessionCapsule` 四种核心视觉状态与组合规则

- [x] **`CAP-01` `SessionCapsule` 四种核心视觉状态与组合规则**
- **Web 参考**：`web/src/components/chat/sessionPanel/SessionCapsule.vue`、`conversationMount.ts`
- **目标 `.kt` 文件**：`android/app/src/main/java/com/mochy/android/features/chat/header/SessionCapsule.kt`
- **分类**：`ANDROID-NATIVE-R1`（`ANDROID-NATIVE-R1-02`）
- **4 种精确状态（高度恒为 `44.dp`，打开会话时自动拉取 `GET /api/branches/{id}/environment` 与设备列表）**：
  1. **状态 1 — 静默默认态**（`!isLocked && visibleMount == null && runningCount == 0`）：
     - `44×44.dp` `CircleShape` 磨砂玻璃岛，居中 `MochyHugeicon(MochyIconName.PanelRight, size = 20.dp, tint = if (panelOpen) tokens.accentInk else tokens.ink2)`，面板打开时底切 `tokens.islandActive`。
  2. **状态 2 — 电脑挂载态**（`!isLocked && visibleMount != null`，仅当可选执行环境 `> 1` 即 `choosesMount == true` 时展示）：
     - 胶囊水平内距 `14.dp`，`Row(spacedBy = 6.dp)`：`MochyHugeicon(MochyIconName.Laptop, 16.dp, tokens.ink2)` + `StatusLamp(state = if (visibleMount.online) StatusLampState.Ok else StatusLampState.Offline, size = StatusLampSize.Regular)`。
  3. **状态 3 — 环境锁定态**（`isLocked == true`）：
     - 胶囊水平内距 `14.dp`，`Row(spacedBy = 6.dp)`：`MochyHugeicon(MochyIconName.Lock, 15.dp, tokens.accentInk)` + 焦点环境名 `focusName`（`MochyTypography.captionMedium`，`tokens.accentInk`，如 `"独立沙箱"` / `"工作区"` / 设备名）。
     - **强制强调底色**：不论会话面板是否打开，底色恒保持 `tokens.islandActive`（降透明 `tokens.islandActiveSolid`），持续传达沙箱隔离锁定状态。
  4. **状态 4 — 运行中资源计数叠加态**（`runningCount > 0`，指后台任务 + 运行中子 Agent 总数）：
     - 若左侧已处于状态 2 或状态 3，中间插入 `1.dp × 14.dp` `tokens.line` 竖向分隔线；若左侧为状态 1，则直接展开为运行胶囊。
     - 右侧 `Row(spacedBy = 5.dp)`：`StatusLamp(state = StatusLampState.Run, size = StatusLampSize.Regular)`（带 `1.8s` 蓝光呼吸）+ `"$runningCount"`（`MochyTypography.captionMedium`，`tnum 1`）。
  - 无障碍拼装：自动组合 `"会话面板"` + 锁定/挂载在线状态 + `"，$runningCount 个运行中"`。

---

## §3 双形态会话面板 `SessionPanel`（`tiles` & `drawer`）与 9 大子区

### `PNL-01` 双形态容器（`tiles` 控制中心浮层 & `drawer` 全屏/侧栏抽屉）

- [x] **`PNL-01` 双形态容器（`tiles` 控制中心浮层 & `drawer` 全屏/侧栏抽屉）**
- **Web 参考**：`web/src/components/chat/sessionPanel/SessionPanel.vue`、`sessionPanel.css`
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/features/chat/panel/SessionPanelSheet.kt`
  - `android/app/src/main/java/com/mochy/android/features/chat/panel/SessionPanelChrome.kt`
  - `android/app/src/main/java/com/mochy/android/designsystem/components/MochySheetScaffold.kt`
  - `android/app/src/main/java/com/mochy/android/stores/SessionPanelStore.kt`
- **分类**：`ANDROID-NATIVE-R1`
- **精确双形态规格（由 `PreferencesStore.sessionPanelLayout` 驱动，默认 `Tiles`）**：
  - **形态 A — `Tiles` 控制中心磁贴底抽屉（默认）**：
    - 几何与材质：统一由 `MochySheetScaffold` 承载为底部居中浮起抽屉（左右与底部安全区外缩 `8.dp`，圆角 `20.dp` `MochyRadius.Xxl`，最大宽度 **`520.dp`**，内容区内边距 `horizontal = 14.dp, vertical = 8.dp`），采用 `MochyGlassModifiers.popoverGlass`（`20.dp` 模糊）+ 135° 切边 + `MochyElevation.Elev2`；内置 `rememberTabletopPanePlacement` 水平折痕避让；点击遮罩层、下拉拖拽或触发预测式返回/`Esc` 即关闭。
    - 顶层网格（2 列等宽，`gap = 8.dp`）：
      - 前 3 行 × 2 列半宽磁贴（6 枚）：`环境 (machine)`、`锁定环境 (lock)`、`能力 (tools)`、`Skills (skills)`、`截图 (share)`、`Monitor (monitor)`；
      - 后 3 行全宽磁贴（3 枚，跨 2 列）：`运行中 (running)`、`上下文 (usage)`、`文件 (files)`；
      - Chat 模式下网格下方展示 `MochyTypography.meta` `tokens.ink3` 提示：`"Chat 模式只对话，环境、能力和 Skills 不生效。"`；
      - 底部右对齐链接行（`spacedBy = 16.dp`，`padding(top = 10.dp, start = 4.dp, end = 4.dp, bottom = 2.dp)`）：Agent 模式下显示 `"存为 Agent"`，常显 `manageLabel`（`"管理 Agent"` 或 `"管理模型"`）。
    - 下钻子页与弹簧跟高：点击任一非 `lock` / 非 `share` 磁贴进入一级子页（`tools` 内点默认画图模型进二级 `imageModel`）；子页顶栏高 `40.dp`（左 `36×36.dp` 返回圆钮 `ArrowLeft 16.dp` + 标题 `MochyTypography.heading` `16.sp Medium`），内容区可滚动；外层容器高度经 `animateContentSize(MochyMotion.layoutSpec)` 平滑跟随。
  - **形态 B — `Drawer` 抽屉页**：
    - `COMPACT` 档走 `MochySheetScaffold` 底部居中抽屉（最大宽度 **`560.dp`**，圆角 `20.dp`，外缩 `8.dp`，内置水平折痕避让）；`REGULAR` 档走 `SessionPanelSideDrawerHost`（`SessionPanelChrome.kt`）右侧滑入悬浮侧抽屉（最大宽度 **`360.dp`**，`8.dp` 外边距，`20.dp` `MochyRadius.Xxl` 圆角，`popoverGlass` + `Elev2`），**已落地**基于 `rememberTabletopPanePlacement`（`minLowerPaneDp = 180f`）的水平铰链/折痕避让。
    - 顶栏高 `48.dp`（左 `"会话"` `16.sp Medium`，右 `36×36.dp` 关闭 `X 18.dp`）；滚动主体顶部为 `2×2` 快捷磁贴（`环境`、`锁定环境`、`能力`、`Skills`），点选在正下方手风琴展开圆角 `12.dp` `fill1` 详情箱；其下依次平铺 `运行中`、`文件`、`Monitor`、`用量` 四大分区（分区头 `11.sp Medium ink2` + `tnum` 计数 `ink3`）；固定底栏（顶边 `1.dp tokens.edge`，内距 `8.dp`）均分 3 枚高 `36.dp` 圆角 `10.dp` 按钮：`"截图分享"`、Agent 模式 `"存为 Agent"`、`manageLabel`。
  - **打开即刷新**：每次 `open == true` 时并发刷新设备与默认挂载、分支环境、服务端能力、会话文件（`GET /api/branches/{id}/files`）、根树后台任务与子 Agent（`GET /api/trees/{tree}/tasks?agents=1`）及根树 Monitor（`GET /api/trees/{tree}/monitors`）。

---

### `PNL-02` 控制磁贴 `SessionTile` 五态视觉与 9 枚磁贴文案

- [x] **`PNL-02` 控制磁贴 `SessionTile` 五态视觉与 9 枚磁贴文案**
- **Web 参考**：`web/src/components/chat/sessionPanel/SessionTile.vue`
- **目标 `.kt` 文件**：`android/app/src/main/java/com/mochy/android/features/chat/panel/SessionPanelTilesContent.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **精确视觉规格**：
  - 外盒：`Row(spacedBy = 8.dp, verticalAlignment = CenterVertically)`，内边距 `10.dp`，圆角 `12.dp`，常态背景 `tokens.fill1`，按压或抽屉内联展开选中（`selected == true`）升为 `tokens.fill2`（纯平无描边）。
  - 左侧 `28×28.dp` `CircleShape` 图标圆（图标 `16×16.dp`）与五态配色：
    1. **常态关闭（`on == false`）**：圆底 `tokens.surface.copy(alpha = 0.60f)`，图标 `tokens.ink3`。
    2. **点亮态（`on == true`）**：圆底 `tokens.accentFill1`，图标 `tokens.accentInk`。
    3. **锁定开启覆写态（`isToggleOn == true`，专用于 `锁定环境` 开启时）**：整张磁贴底色 `tokens.accentFill1`（按压 `tokens.accentFill2`），图标圆实心 `tokens.accent` + 图标 `tokens.onAccent`，值文字 `tokens.accentInk`。
    4. **单环境模糊遮罩态（`note != null`，如 `"仅本机"` / `"仅一台设备"` / `"仅工作区"` / `"没有设备"`）**：整卡不降 alpha，底层图标施加 `1.5.dp` 模糊、底层值文字施加 `3.dp` 模糊 + `0.60f` alpha，正上方居中叠放清晰 `note`（`MochyTypography.captionMedium`，`tokens.ink2`），点击禁用。
    5. **Chat 模式禁用态（`disabled == true && note == null`）**：整卡内部 `alpha(0.45f)`，不可点击。
  - 右侧双行文本：上行标签 `MochyTypography.meta`（`11.sp`，`tokens.ink2`）；下行 `Row(spacedBy = 5.dp)` 可选 `6.dp StatusLamp` + 单行截断值文字 `MochyTypography.captionMedium`（`12.sp Medium`，`tokens.ink`）。
  - 9 枚磁贴值文案严格遵循：
    - `环境`（`Laptop`）：`focusLabel`（挂载数 `> 1` 追加 `" · $mountedCount"`）；
    - `锁定环境`（`Lock`）：`if (envLocked) "已锁定 · 只读" else "未锁定"`；
    - `能力`（`SlidersHorizontal`）：`"${draft.tools.size} 项已开"`；
    - `Skills`（`Layers`）：`if (count > 0) "$count 个已开" else "未开启"`；
    - `截图`（`Share2`，仅 `Tiles` 网格）：`"分享对话"`；
    - `Monitor`（`Eye`）：`if (activeCount > 0) "$activeCount 个运行中" else "无"`（半宽磁贴只写个数不写长说明，运行中配 `.Run` 蓝灯）；
    - `运行中`（`Activity`，全宽）：`无` / 单项 `first.title` / 多项 `"${first.title} 等 $count 个"`（运行中配 `.Run` 蓝灯）；
    - `上下文`（`BarChart3`，全宽）：无数据 `"—"` / 无窗口 `formatTokens(context)` / 有窗口 `"${formatTokens(context)} · ${formatPercent(share)}"`；
    - `文件`（`Folder`，全宽）：`if (activeFileCount > 0) "$activeFileCount 个" else "无"`。

---

### `PNL-03` 环境与电脑挂载区（`machine`）与 `PNL-04` 锁定环境开关（`lock`）

- [x] **`PNL-03` 环境与电脑挂载区（`machine`）**
- [x] **`PNL-04` 锁定环境开关磁贴与无沙箱提示（`lock`）**
- **Web 参考**：`SessionPanelSections.vue`（`section === 'machine'`）、`conversationMount.ts`
- **目标 `.kt` 文件**：`android/app/src/main/java/com/mochy/android/features/chat/panel/SessionEnvironmentSection.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **精确交互与接口契约**：
  - **锁定说明横幅**（`envLocked == true` 时在顶部渲染）：圆角 `10.dp`，`tokens.fill1`，内距 `horizontal = 10.dp, vertical = 8.dp`，`Lock 14.dp tokens.accentInk` + `"已锁定环境：Agent 仅可在已挂载环境间切换或新建临时沙箱，不可申请外部环境，文件空间只读；你仍可在此手动挂载或移除。"`（`11.sp ink2`）。
  - **分组 1「本会话已挂载」**：空态显示 `"暂未挂载环境，可从下方添加。"`；每行最小高 `44.dp`、圆角 `10.dp`（当前焦点行底 `tokens.accentFill1` + 右侧 `Check 14.dp tokens.accentInk` + 副标题前缀 `"当前焦点 · "`）；左侧点击切换焦点（`PUT /api/branches/{id}/environment/focus`，离线电脑禁用切焦点 `alpha = 0.50f`）；右侧可移除项提供 `32×28.dp` `X` 胶囊按钮（`DELETE /api/branches/{id}/environment/mounts/{machineId}` 或 `/world-mounts/{worldId}`）。注意：处于分叉 `EntryView` 覆盖态时，面板展示并操作原会话的挂载配置，分叉发送那一刻继承当时原会话的环境选择。
  - **分组 2「可添加到本会话」**：列出未挂载的已配对电脑与持久化云端工作区，右侧 `"+ 挂载"` 胶囊按钮（高 `28.dp`，`accentFill1` + `accentInk`，调用 `POST /api/branches/{id}/environment/mounts`；新会话草稿则调用 `PUT /api/environment/default` 保存默认电脑）。所有挂载/切焦点操作在途时整区禁用连点防并发竞态，报错在底部显示 `12.sp dangerInk`。
  - **`lock` 锁定开关**：新会话草稿切换本地 `draftEnvLocked`（首条消息建树传 `env_policy: "isolated", lock_env: true`）；已有会话调用 `PUT /api/branches/{id}/environment/lock` `{ "locked": Boolean }`。当预设要求默认锁定但服务端 `capabilities.sandboxes.isEmpty()` 时，在面板顶部及 `HDR-04` 显示 `"默认锁定环境需要沙箱部署"`。

---

### `PNL-05` 能力开关区（`tools`）与二级下钻「默认画图模型」（`imageModel`）及 `PNL-06` Skills 区

- [x] **`PNL-05` 能力开关区（`tools`）与二级下钻「默认画图模型」（`imageModel`）**
- [x] **`PNL-06` Skills 开关区（`skills`）**
- **Web 参考**：`SessionPanelSections.vue`（`tools` / `imageModel` / `skills`）
- **目标 `.kt` 文件**：`android/app/src/main/java/com/mochy/android/features/chat/panel/SessionCapabilitiesSection.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **精确规格**：
  - **`tools` 列表（`GET /api/tools`）**：每行 `minHeight = 44.dp`、圆角 `10.dp`、整行 `Role.Switch` 可点，右侧挂载只读 **`MochySwitch(size = MochySwitchSize.Small)`（`28×16.dp`，严禁 Material `Switch`）**；左侧 `16.dp` 图标映射 `agent -> AgentSymbol`、`web -> Globe2`、`s3 -> FileText`、`image -> Image`、其余 `-> Code2`；描述非空时标题旁提供 `20×20.dp` `Info` 图标钮手风琴式单条展开说明；当 `tool.id == "image"` 开启时，标题下方露出副入口 `"全局默认 · $defaultImageModelName"` + `ChevronRight 12.dp`，点击下钻至 `imageModel`。
  - **`imageModel` 二级单选页**：顶部说明 `"全局默认，所有 Agent 共用；留空则自动选用首个可用模型。"`；首项 `"自动"`（副标题 `"自动选用首个可用的画图模型"`），其后列出所有 `outputsImage == true` 的启用模型（`20.dp ModelAvatar` + 名称 + 渠道异常告警），选中行底 `tokens.accentFill1` + 右侧 `Check 14.dp`；点选调用 `PUT / PATCH /api/v1/preferences` 更新 `default_image_model`，失败显示红字 `"保存默认画图模型失败，请重试"`。
  - **`skills` 列表（`GET /api/skills`，过滤掉 `disable_model_invocation == true`）**：空态 `"还没有可用的 Skill。"`；每行展示 `skill.name`（`12.sp Medium ink`）+ 单行截断 `skill.description`（`11.sp ink2`）+ 右侧 `MochySwitch(Small)`，变更即时写入当前会话 `draft.skills`。

---

### `PNL-07` 运行中资源区（`running`）、`PNL-08` 会话文件区（`files`）与 `PNL-09` Monitor 巡检区

- [x] **`PNL-07` 运行中后台任务与子 Agent 区（`running`，含分途径停止与折叠已结束）**
- [x] **`PNL-08` 会话文件区（`files`，联动 Layer-3 `FilePreviewPane`）**
- [x] **`PNL-09` Monitor 定时巡检区（`monitor`，仅开面板拉取 + `30s` 节拍推演 + 8 态结束原因）**
- **Web 参考**：`web/docs/behavior/sessions.md` §6、`sessionResources.ts`、`SessionFilesSection.vue`、`sessionMonitors.ts`、`monitorSchedule.ts`
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/domain/session/MonitorSchedule.kt`
  - `android/app/src/main/java/com/mochy/android/features/chat/panel/SessionPanelSections.kt`
  - `android/app/src/main/java/com/mochy/android/features/chat/panel/SessionPanelTaskFileSections.kt`
  - `android/app/src/main/java/com/mochy/android/features/chat/panel/SessionPanelMonitorSection.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **精确业务与接口规格**：
  1. **`running`（后台任务与子 Agent）**：
     - 聚合当前分支已加载工具调用与 `GET /api/trees/{treeId}/tasks?agents=1`（兼容 `/api/v1/sessions/{id}/tasks`）：后台任务按 `task_id` 去重，子 Agent 按其运行分支 `subagentBranchId`（同树内匹配 `origin.spawned_by_tool_call_id` 或 `agents` 列表补齐）去重，最新在前；地图历史节点 `EntryView` 下仅汇总截至选中节点的路径。
     - 空态：`"没有运行中的后台任务或子 Agent。"`；运行中行左侧 `28×28.dp` 圆角 `8.dp` 蓝底块（`runSoft` + `runInk` `TerminalSquare` 或 `AgentSymbol`），右侧提供 `"打开"` 胶囊（关闭面板跳至子会话分支）与停止胶囊（`Square 12.dp`，停止中切 `Loader2` 旋转并禁二次点击，失败副标题报 `"停止失败，请重试"`）：有 `taskId` 调 `POST /api/trees/{treeId}/tasks/{taskId}/cancel`，纯前台子分支调 `POST /api/branches/{subBranchId}/cancel?active_id=...`；已结束项收进可折叠 `"已结束 $count"`（行 `alpha = 0.60f`，仅留 `"打开"`）。
  2. **`files`（本会话相关文件）**：
     - 面板打开及消息数变化时请求 `GET /api/branches/{branchId}/files`（`404/405` 视为空列表）；覆盖加载中（`"正在加载文件…"`）、失败（`"文件列表加载失败"` + `"重试"` 胶囊）、空态（`"本会话还没有相关文件。"`）。
     - 每行按类型展示 `15.dp` 图标（已删 `FileQuestion` / 图片 `Image` / Markdown `FileText` / 代码 `Code2` / 其他 `File`）、文件名（`deleted == true` 前缀 `"[附件已删除] "` 且 `alpha = 0.60f` 禁用）与副标题 `"[上传|交付|引用] · [Uploads|文件空间|会话附件] · [大小]"`；点击关闭面板并将文件推入 Layer-3 `FilePreviewPane`。
  3. **`monitor`（根树定时巡检）**：
     - **零后台轮询浪费**：仅在面板处于打开态时请求 `GET /api/trees/{treeId}/monitors`（覆盖整棵根树含子 Agent 创建的 Monitor）；树 `activity.version` 前进、回前台或网络恢复时重拉，面板关闭立即停止所有计时器。
     - **L0 `MonitorSchedule.kt` 客户端节拍推演**：面板打开期间每 **`30,000ms`** 以当前时刻重算一次显示文案；安静的一拍后端不推事件，若间隔型 `nextAt <= nowMs`，按 `nextAt + k * intervalMs` 推至第一个 `> nowMs` 且 `<= expiresAt` 的时刻（若 `expiresAt` 已过或定时型已过点，统一显示 `"检查中"`）。
     - 空态 `"没有运行中的 Monitor。"`；活跃行展示说明（空则取 `id`）、节拍与下次时间（如 `"每 10 分钟 · 下次 14:32"`）、`"[带检查命令|无检查命令] · 已触发 N 次"`、可选 `lastError`（`dangerInk`）及右侧取消胶囊（`POST /api/trees/{treeId}/monitors/{id}/cancel`，失败报 `"取消失败，请重试"` 直至下次列表刷新）；已结束项折叠在 `"已结束 $count"` 下，8 种终态中文映射严格为：`done -> "已完成"`、`expired -> "已过期"`、`cancelled -> "已取消"`、`check_failing -> "检查连续失败"`、`environment_gone -> "环境已不可用"`、`exited -> "命令已退出"`、`branch_deleted -> "对话已删除"`、`failed -> "失败"`。

---

### `PNL-10` 路径用量统计与手动压缩上下文（`UsageDetailsSection`）及 `PNL-11` `SaveAgentDialog`

- [x] **`PNL-10` 路径用量统计与手动压缩上下文（`UsageDetailsSection`）**
- [x] **`PNL-11` `SaveAgentDialog`（「存为 Agent」）与「管理 Agent / 管理模型」深链**
- **Web 参考**：`web/src/components/chat/UsageDetails.vue`、`SaveAgentDialog.vue`、`web/docs/behavior/sessions.md` §6
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/features/chat/panel/UsageDetailsSection.kt`
  - `android/app/src/main/java/com/mochy/android/features/chat/panel/SaveAgentDialog.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **精确规格**：
  1. **`UsageDetailsSection`**：
     - 统计范围：累加分叉点前父路径 `usage_before` + 当前可见消息 + 流式实时 token（排除兄弟分支；地图 `EntryView` 仅汇总截至选中节点）；上下文进度条读最近一次模型调用的上下文长度。
     - 空态 `"还没有用量数据。"`；有数据时渲染顶行 `"上下文"` + `"${formatTokens(context)} / ${formatTokens(limit)} · ${formatPercent(share)}"`、`4.dp` 高圆角进度条（底 `fill2`，常态 `ink3`，警戒 `usage.warn` 切 `tokens.warn` 并提示 `"接近上限，超出时会压缩较早的对话。"`）、以及 **4 列等宽网格**（`缓存命中`、`输入`、`输出`、`模型调用 "$rounds 次"`）。
     - 手动压缩按钮（真实会话底部分隔线下方）：全宽 `36.dp` 高圆角 `8.dp` 按钮（`1.dp tokens.line` + `fill1`，图标 `Layers 14.dp` / 压缩中 `Loader2`），文案 `"压缩上下文"` / `"正在压缩上下文…"`；流式中、纯生图模型或无新助手回复时禁用（`alpha = 0.45f`）；点击收起面板并调用 `POST /api/branches/{branchId}/compact` 接入 AG-UI 流渲染 `CompactSymbol` 分割线。
  2. **`SaveAgentDialog` 与设置跳转**：
     - 居中高遮蔽模态框（宽 `min(400.dp, screenWidth - 32.dp)`，圆角 `16.dp`，内距 `23.dp`，底 `tokens.raised` `0.94f` 无模糊，同级遮罩 `dialogBackdrop`）；支持新建预设（`POST /api/agents`）与基于已有预设的 `"更新当前 Agent"`（`PATCH /api/agents/{id}` 带乐观锁 `version`）或 `"另存为新 Agent"` 单选切换；名称上限 `40` 字，内含配置摘要卡（头像 + 模型名 + 思考档位 + 已开工具 + 指令摘要），精确映射 `409 conflict`、`409 name_taken` 与 `404 preset_not_found` 中文报错。
     - 点击 `"管理 Agent"` / `"管理模型"`：关闭会话面板，切至底栏 `Settings` Tab 并直接推入对应 Agent 详情页或模型详情页。

---

## §4 多选对话长图分享导出（`ChatShareExport`）

### `SHR-01` 多选分享预览态变形与流式自动勾选

- [x] **`SHR-01` 多选分享预览态变形与流式自动勾选**
- **Web 参考**：`web/src/features/chat/share/useSharePreview.ts`、`ChatCard.vue`
- **目标 `.kt` 文件**：`android/app/src/main/java/com/mochy/android/features/chat/share/ChatShareSelectionBar.kt`、`android/app/src/main/java/com/mochy/android/features/chat/ChatScreenOverlays.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **精确规则**：
  - 两个入口：从 `SessionPanel` 点 `"截图分享"` 默认**全选**当前全部可见消息行；从单条消息长按菜单 `MessageMenu` 点 `"多选"` 打开预览且**仅勾选该条消息**。初始导出主题跟随当前界面的 `Light` / `Dark`。
  - 预览态界面变形：隐藏底部 `ComposerBar` 与 `BackToBottomButton`；顶栏右侧切为高亮激活的退出分享圆岛（`HDR-02`）；消息流舞台背景衬以 `tokens.muted` 画框，内部对话卡片整体平滑微缩 `scale(0.985f)`（圆角 `12.dp` + `MochyElevation.Elev1`），每条消息/计划章节行左侧滑出 `32×32.dp` 勾选热区（渲染 `MochyCheckSquareIcon` + 选中态 `tokens.accent` 实心勾）。
  - 流式增量勾选守恒：分享预览开着期间若有新流式行到达，**仅新到达的行自动加入选中集合**；用户已手动取消勾选的既有行在流式更新中保持未勾选。

---

### `SHR-02` 底部悬浮分享控制条（`ChatShareControlBar`）

- [x] **`SHR-02` 底部悬浮分享控制条（`ChatShareControlBar`）**
- **Web 参考**：`useSharePreview.ts`、`useShareImageExport.ts`
- **目标 `.kt` 文件**：`android/app/src/main/java/com/mochy/android/features/chat/share/ChatShareSelectionBar.kt`、`android/app/src/main/java/com/mochy/android/features/chat/share/ChatShareExportSheet.kt`、`android/app/src/main/java/com/mochy/android/features/chat/ChatScreenOverlays.kt`
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R2`
- **精确布局与文案状态机**：
  - 容器：贴近 `WindowInsets.navigationBars + 8.dp` 水平内缩 `12.dp` 的圆角 `16.dp` `popoverGlass` 悬浮控制栏（`180ms` 上移 `6.dp` 淡入）。
  - 上排控制项：
    - `"全选"` / `"取消全选"` 切换胶囊；
    - 条件性 `"重试信息"` 开关胶囊（仅当消息列表中存在非 `stopped` 的渠道重试/切换记录时出现，默认关闭，开启后导出图中包含重试轨迹行）；
    - 独立导出主题分段 `MochyPillToggle`：`"白天"`（`MochyIconName.Sun`）与 `"夜间"`（`MochyIconName.Moon`），切换即时刷新预览区的 `MochyTokens` 明暗作用域而不改动全局应用主题。
  - 中排实时状态行（`MochyTypography.caption`，`tokens.ink2` / 错误 `tokens.dangerInk`）：
    - 常态：`"已选择 $selectedCount / $totalCount 条"`（若会话正在流式输出，追加 `" · 当前会使用已经显示的内容"`）；
    - 零选：`"请至少选择一条消息"`（禁用下方导出按钮）；
    - 生成中：`"正在生成 JPG..."`；
    - 完成态：`"JPG 已复制到剪贴板"` / `"已保存到系统相册"` / `"已打开系统分享面板"`；
    - 失败态：`"生成 JPG 失败，请稍后重试"`。
  - 下排动作按钮（高 `38.dp`，圆角 `8.dp`）：`"复制 JPG"`（`Quiet`）、`"保存相册"`（`Quiet`）、`"分享 JPG"`（`Primary`）。

---

### `SHR-03` 分块防纹理溢出离屏长图渲染器与原生剪贴板/相册/分享桥接

- [x] **`SHR-03` 分块防纹理溢出离屏长图渲染器与原生剪贴板/相册/分享桥接**
- **Web 参考**：`useShareImageExport.ts`、`web/docs/design-system.md` §2 & §7
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/features/chat/share/ChatShareLongImageRenderer.kt`
  - `android/app/src/main/java/com/mochy/android/shared/media/MediaShareSaver.kt`
- **分类**：`ANDROID-NATIVE-R2`（`ANDROID-NATIVE-R2-05` & `R2-07`）
- **精确渲染与系统导出规范**：
  1. **同源气泡规则与独立主题作用域**：离屏组合树包裹在显式派生的 `derivePalette(currentPreset, scheme = shareExportTheme, lightStyle)`（同步继承 `showShadow`）中，顶部绘制会话标题与应答者头部信息，选中片段首条消息提供时间锚点、首条 AI 回复提供模型署名，宽表格展开为完整表格排版，包裹在 `tokens.muted` 外衬垫与 `tokens.canvas` 卡片底上（**严禁另写一套简陋截图模板**）。
  2. **条带分块光栅化（彻底杜绝 `GL_MAX_TEXTURE_SIZE` 崩溃）**：
     - 导出目标逻辑宽固定为当前聊天列宽（高分屏按 `density = 3.0f` 输出至最大 `1440px` 物理宽；超长选区总像素高若超过 `24,000px` 自动等比下调采样倍率以控制内存峰值 `< 128 MiB`）。
     - 按每块 `TILE_HEIGHT_PX = 2048` 的水平条带平移 `android.graphics.Canvas(finalSoftwareBitmap)`（`Bitmap.Config.ARGB_8888`）分段绘制离屏视图树，永不创建超过硬件纹理上限的 GPU 帧缓冲；绘制完毕在 `Dispatchers.IO` 以 **`Bitmap.CompressFormat.JPEG`、`quality = 95`** 编码输出 `mochy-share-<yyyyMMdd-HHmmss>.jpg`。
  3. **三路原生输出（`MediaShareSaver.kt`，零存储权限弹窗）**：
     - `复制 JPG`：写入 `cacheDir/shares/`，经应用私有 `FileProvider` 生成临时授权 `content://` URI，调用 `ClipboardManager.setPrimaryClip(ClipData.newUri(contentResolver, "Mochy Share", uri))`；
     - `保存相册`：通过 `ContentResolver.insert(MediaStore.Images.Media.EXTERNAL_CONTENT_URI, ContentValues)`（`RELATIVE_PATH = "Pictures/Mochy"`, `MIME_TYPE = "image/jpeg"`, `IS_PENDING = 1 -> 0`）直接落入系统相册；
     - `分享 JPG`：构造 `Intent(Intent.ACTION_SEND)`（`type = "image/jpeg"`, `EXTRA_STREAM = uri`, `FLAG_GRANT_READ_URI_PERMISSION`）拉起 `Intent.createChooser` 原生系统分享面板。

---

## §5 2D 交互式会话地图 `ConversationMap` 与 Layer-3 工作区栈

### `MAP-01` 地图按需加载、`80ms` 单飞树同步与指数退避

- [x] **`MAP-01` 地图按需加载、`80ms` 单飞树同步与指数退避**
- **Web 参考**：`web/src/features/chat/composables/useConversationMapSync.ts`、`web/docs/behavior/conversation-tree.md` §4
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/transport/api/ConversationTreeClient.kt`
  - `android/app/src/main/java/com/mochy/android/stores/ConversationMapStore.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **精确同步状态机**：
  - 首次点开地图按钮（允许在流式生成中随时打开）：请求 `GET /api/trees/{treeOrBranchId}/messages`（兼容 `/api/v1/sessions/{id}/tree`）拉取整棵树扁平消息并按序号去重；加载中顶栏地图岛转圈禁连点；若首次请求失败，不打开空白地图，在 `HDR-04` 弹出 `"地图加载失败，请稍后重试"`。
  - 地图处于打开态时：
    - 监听同树任一分支 `activity.version` 前进：立即更新运行占位节点，并在 **`80ms` 防抖窗口**内合并发起单飞树消息刷新（在途期间又有新版本到达则请求结束后补发一次）。
    - 当同树任一分支处于 `running` 或活动流离线时，启动 **`5,000ms` 前台定时核对** `GET /api/activity/list?tree={treeId}`；Activity 退后台（`ON_STOP`）立即暂停定时器，回前台或网络恢复立即核对一次。
    - 打开后同步失败保留已绘地图画面，按 `1s → 2s → 4s → 8s → 16s → 30s`（封顶 `30s`）指数退避重试，成功后重置为 `1s`。
  - 隔离与销毁：地图开启期间底层对话消息区阻断滚动与点击并隐藏 `ComposerBar`；关闭地图立即取消所有在途树请求与定时器。

---

### `MAP-02` L0 `ConversationMapLayoutEngine`、挖空防透点阵与三态三次贝塞尔连线

- [x] **`MAP-02` L0 `ConversationMapLayoutEngine`、挖空防透点阵与三态三次贝塞尔连线**
- **Web 参考**：`web/src/features/chat/utils/conversationMapLayout.ts`、`ConversationMap.vue`
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/domain/chat/ConversationMapLayoutEngine.kt`
  - `android/app/src/main/java/com/mochy/android/features/chat/map/ConversationMapCanvas.kt`
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R2`（`ANDROID-NATIVE-R2-07`）
- **精确数学与绘制规范**：
  1. **L0 纯函数树布局（`ConversationMapLayoutEngine.layout(nodes, activeId)`，零 Android 依赖，纯单测覆盖）**：
     - 同一父节点的子节点按 `(orderTimestamp ?: message.timestamp)` 稳定升序排列，保持创建先后泳道。
     - **迭代式后序遍历（防深树栈溢出）**：总览态泳道步距 `laneWidth = 290f`（`dp`），工作详情态 `laneWidth = 238f`；叶子节点依次分配 `x = lane++ * laneWidth`，父节点居中于首末子节点 `(first.x + last.x) / 2f`。
     - 纵向层高：基础层距 `104f`；若某层含总览工作卡（`node.work != null`），下一层额外加 `144f`；若含连续工具堆叠卡（`stackLayers = min(3, stack.size - 1)`），下一层额外加 `stackLayers * 5f`。
     - **活跃主干拉直（Active Spine Straightening）**：沿 `parentId` 回溯 `activeId` 的完整祖先链 `activePath`，读取 `focusX = positions[activeId].x`，将 `activePath` 上所有节点的 `x` 对齐为 `focusX`，最后全图所有节点 `x -= focusX` 使当前活跃主干笔直居中于 `x = 0f`（绝不跨越主干调换左右兄弟子树顺序）。
  2. **节点轮廓挖空点阵（`ConversationMapCanvas.kt`）**：
     - 地图背景透明，直接透出底层 `Layer 0` `MochyWindowCanvas` 三束光。
     - 点阵步距 `20×20.dp` 随相机 `(camera.x, camera.y, camera.zoom)` 同步缩放平移，圆点半径 `0.8.dp`，色值 `tokens.ink3.copy(alpha = 0.20f)`。
     - **防透点遮罩铁律**：将当前视口内所有可见节点卡片（含工具堆叠联合外轮廓 `stackOutlinePath`，且计入选中上抬位移 `visualY = y - liftDp * liftProgress`）合并为一条遮罩 `Path`，通过 `clipPath(cutoutPath, ClipOp.Difference)` 裁剪画布后再绘点阵，确保半透明气泡内部 100% 干净绝不透出网格圆点。
  3. **三态三次贝塞尔连线**：
     - 起点 `(x1, y1)` 为父卡底边中点（若从堆叠中间层分叉则叠加 `(-parentLayer * 2.5.dp, +parentLayer * 2.5.dp)`），终点 `(x2, y2)` 为子卡顶边中点，`midY = (y1 + y2) / 2f`，路径 `cubicTo(x1, midY, x2, midY, x2, y2)`：
       - 普通分支边：线宽 `1.5.dp`，实线，`tokens.ink3.copy(alpha = 0.22f)`；
       - 选中预览路径（`previewPath`）：线宽 `1.5.dp`，虚线 `PathEffect.dashPathEffect(floatArrayOf(4.dp, 4.dp))`，`tokens.accent.copy(alpha = 0.50f)`（替换同段普通灰边）；
       - 当前活跃主干（`activePath`）：线宽 `2.5.dp`，实线，`tokens.accent.copy(alpha = 0.80f)`。
     - 实时新节点到达动效：父子连线先用 `260ms`（`MochyMotion.layout` 周期）渐进绘出，延迟 `200ms` 后新卡片以顶边中点为原点从 `scale(0.60f) → 1.0f` 按 `MochyMotion.pop` 弹出。

---

### `MAP-03` 双层级节点卡片（`244.dp` 总览工作卡 & `180.dp` 详情消息卡）与 `MAP-04` 工具堆叠卡

- [x] **`MAP-03` 双层级节点卡片：总览工作卡（`244.dp`）与详情消息节点（`180.dp`）**
- [x] **`MAP-04` 连续纯工具调用堆叠卡片（最多 3 层左下 `2.5.dp` 联合轮廓）**
- **Web 参考**：`ConversationMap.vue`、`conversationWorkGroups.ts`、`collapseConversationTools.ts`、`conversationStackShape.ts`
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/features/chat/map/ConversationMapNodeDrawing.kt`
  - `android/app/src/main/java/com/mochy/android/features/chat/map/ConversationMapDetailSheet.kt`
  - `android/app/src/main/java/com/mochy/android/features/chat/map/ConversationMapGeometry.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **精确卡片与堆叠几何**：
  1. **层级 1 — 会话总览（默认，无需后端 `phase` 字段自动将两条用户消息之间的整轮 AI 思考+工具+正文聚合成工作卡）**：
     - 用户节点：宽 **`180.dp`**，基准最小高 `max(56.dp / zoom, 64.dp)`，圆角 `14.dp`（右下尾角 `6.dp`），底色 `tokens.bubbleUser`。
     - 工作卡（`node.work != null`）：宽 **`244.dp`**，基准最小高 `max(136.dp / zoom, 152.dp)`，圆角 **`16.dp`**（左下尾角 `6.dp`），底色 `tokens.bubbleAssistant`，内边距 `horizontal = 15.dp, vertical = 12.dp`，三段布局：
       - 顶栏（`12.sp`）：左侧状态（`running`: `12.dp Loader2` + `"进行中"` `tokens.accentInk`；`done`: `12.dp Check` + `"已完成"` `tokens.okInk`；`error`: `5.dp` 圆点 + `"有异常记录"` `tokens.warnInk`），右侧当内部 `branchCount > 0` 时显示 `GitBranch 12.dp` + 分叉数；
       - 摘要区：最多 3 行（`12.sp/18.sp`，`maxHeight = 54.dp`），相机拖拽/缩放期间渲染轻量纯文本去语法摘要，镜头静止 `180ms` 后按每 `50ms` 2 张卡片分批水合富文本样式防掉帧；
       - 底栏（顶边 `1.dp tokens.edge`，顶内距 `8.dp`，`12.sp tokens.ink2`）：左 `"${work.messageCount} 条消息"`（有工具追加 `" · ${work.toolCount} 次工具"`），右 `ArrowUpRight 14.dp`。
  2. **层级 2 — 工作详情（双击或二次轻点已选中的工作卡进入）**：
     - 展开该轮内部消息树节点，所有节点宽 **`180.dp`**，圆角 `14.dp`（用户右下尾角 `6.dp` / 助手左下尾角 `6.dp`），内边距 `horizontal = 10.dp, vertical = 8.dp`。
     - 选中抬升：静止 `MochyElevation.Elev0`；选中态平滑上抬 **`4.dp`** + `MochyElevation.Elev2` + 柔和主题色外晕。
  3. **连续纯工具堆叠几何（`ConversationMapGeometry.kt`）**：
     - 仅在工作详情态将连续纯工具调用节点合并为一叠（**失败的工具、含图回复、中间文字与真实分叉点严禁折叠隐藏**）。
     - 堆叠后置层数 `layers = min(3, stack.size - 1)`，每层向左下偏移 **`STACK_STEP = 2.5.dp`**（第 `i` 层偏移 `(-2.5.dp * i, +2.5.dp * i)`）。
     - **单路径联合填充防重影**：用 `Path.op(..., PathOp.Union)` 将前景卡与全部后置层合并为单一外轮廓一次性填充（填充 alpha 提升 `+0.20f` 封顶 `1.0f`），绝不逐层叠画半透明矩形产生深色重叠灰带；仅沿露出的左下外弧段绘制从左下 `0.09f` 向右上 `42%` 处渐隐归零的 `1.dp` 接缝细线。

---

### `MAP-05` 实时流式写作节点、摇摆书写指针与 `3000ms` 亲眼运行终态保留铁律

- [x] **`MAP-05` 实时流式写作节点、摇摆书写指针与 `3000ms` 亲眼运行终态保留铁律**
- **Web 参考**：`ConversationMapLiveWriting.vue`、`ConversationMapPointer.vue`、`web/docs/motion.md` §4、`conversation-tree.md` §4
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/features/chat/map/ConversationMapNodeDrawing.kt`
  - `android/app/src/main/java/com/mochy/android/features/chat/map/ConversationMapCanvas.kt`
- **分类**：`WEB-PIXEL-PARITY`
- **精确动效与终态铁律**：
  - 运行中分支末尾挂载稳定占位节点 `live:<sessionId>:<runId>`（重试分支首条回复落库前挂在 `path_end` 节点下）：
    - **模式 A（本客户端持有该分支实时流式文本 `liveText` 非空）**：卡片内底部对齐展示最新尾部 `160` 字符（顶部 `0% → 40%` 渐隐旧行），新片段以 `420ms` 去模糊淡入；右下末字处跟随绘制 `ConversationMapPointer`（尖端在 `(0, 0)` 的 `16×16.dp` 强调色圆角箭头 + 右下 `(12.dp, 11.dp)` 处 `30×15.dp` 双白点药丸标签，仅箭头以尖端为轴按 **`900ms` 周期**做 `-7° / +5° / -4° / +6°` 摇摆，药丸静止不晃）。
    - **模式 B（其他设备发起的远端运行或首 token 到达前）**：绘制 `100% / 82% / 56%` 三条 `6.dp` 高圆角骨架条，指针按 **`3600ms` 循环**依次框选显现每一行。
  - **落库无缝接管**：真实消息（匹配 `final_message_id`）到达替换占位卡时，相机不动、选中态自动移交真实节点、旧占位画面冻结 `160ms` 原地交叉淡出、书写指针缩至 `scale(0.3f)` 淡出。
  - **`LIVE_END_HOLD_MS = 3000L` 亲眼终态铁律**：运行结束时占位卡保留 `3000ms` 显示终态标签（`已完成` / `失败` / `已终止`），**严格仅限本次打开的地图实例亲眼见过该 `runId` 处于 `running` 状态的运行**（从变为终态那一刻计时）；打开一个几天前早已失败的历史会话，**绝对禁止**凭空闪现 `3s` 终态占位卡！切换会话时清空 `seenRunningRunIds`。

---

### `MAP-06` 叶子分支名与侧边快捷动作、`MAP-07` 面包屑/缩放条/缩略图与 `MAP-08` 2D 惯性相机 & `EntryView` 隔离

- [x] **`MAP-06` 叶子分支名标签与选中节点侧边快捷动作（`阅读本轮回复` / `Fork` / `重试`）**
- [x] **`MAP-07` 顶部面包屑、左下缩放控制条（`[- / Scan / +]`）与右下缩略图 `ConversationMinimap`**
- [x] **`MAP-08` 2D 多点触控惯性相机（`0.6x–1.7x` 双指中心缩放 + `0.998/ms` 滑行）与 `EntryView` 路径隔离**
- **Web 参考**：`ConversationMap.vue`、`ConversationMinimap.vue`、`conversationMapCameraMotion.ts`、`conversation-tree.md` §3–4
- **目标 `.kt` 文件**：
  - `android/app/src/main/java/com/mochy/android/features/chat/map/ConversationMapOverlay.kt`
  - `android/app/src/main/java/com/mochy/android/features/chat/map/ConversationMinimap.kt`
  - `android/app/src/main/java/com/mochy/android/features/chat/map/ConversationMapCameraState.kt`
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R1` / `R2`
- **精确规格**：
  1. **叶子分支名与侧边动作（`MAP-06`）**：
     - 叶子节点卡片正下方 `8.dp` 居中渲染单行 `branchName`（`12.sp`，当前活跃分支 `tokens.accentInk`，其余 `tokens.ink2`）。
     - 节点被选中时，在其右缘外侧露出 `36×36.dp` 触控热区（内含 `22×22.dp` 圆角 `6.dp` 动作块，按压 `accentFill1` + `accentInk`）：总览工作卡为 `FileText` `"阅读本轮回复"`（直跳 `work.finalId` 所在分支）；用户节点为 `GitFork` `"修改后另开一枝"`（关闭地图，在父节点处挂载 `EntryView` 并将该条用户原文与图片回填至 `ComposerBar`）；助手节点为 `RotateCcw` `"重试"`（生成受阻时禁用；关闭地图后复用会话页重试处理器从该轮用户消息重跑，旧回答保留为兄弟枝）。
  2. **面包屑、缩放条与 `ConversationMinimap`（`MAP-07`）**：
     - 顶部面包屑（`top = statusBars + 62.dp`，左距 `16.dp`）：总览态显示 `Layers 14.dp` + `"会话总览"` + `"$workCount 轮工作"`（`tokens.ink3`）；工作详情态左侧变为可点磨砂胶囊 `ArrowLeft 14.dp` + `"会话总览"` + `ChevronRight 12.dp` + 截断 `scopeTitle`。
     - 左下磨砂缩放条（`left = 16.dp, bottom = navigationBars + 16.dp`，圆角 `10.dp`，内距 `3.dp`，`popoverGlass`）：3 枚 `34×34.dp` 按钮 `Minus`（`× 0.85f`）、`Scan`（`recenter()` 自适应居中全树）、`Plus`（`× 1.18f`），连续快点基于弹簧目标值 `targetZoom` 累乘防滞后。
     - 右下磨砂缩略图 `ConversationMinimap`（`COMPACT` 档宽 **`144.dp × 96.dp`**，`REGULAR` 档宽 **`180.dp × 120.dp`**，圆角 `12.dp`，`1.dp tokens.line` + `popoverGlass`）：等比投影全树微缩点阵（同样挖空节点）、连线、节点色块与当前视口高亮框（描边 `1.dp accent @ 0.40f`，填充 `accent @ 0.04f`）；轻点任意位置使主相机按 `MochyMotion.layout` 弹簧对准该处，按住拖拽按 `MochyMotion.stream` 实时跟手平移主视口。
  3. **2D 多点触控相机物理与双拍跳转隔离（`MAP-08`）**：
     - `awaitEachGesture` 手势引擎：缩放区间严格钳制在 **`0.60f .. 1.70f`**；单指位移 `>= 4.dp` 锁定平移（在卡片表面起手同样顺滑拖动地图，不误触点击）；双指捏合围绕两指实时几何中心 `(centroidX, centroidY)` 同心缩放，任一指提前抬起时无缝重定单指基准点零跳变；松手前采样最近 `100ms` 轨迹速度（停顿 `> 50ms` 不滑行），在 `withFrameNanos` 上按 **`GLIDE_DECAY = 0.998f / ms`** 惯性滑行至剩余位移 `< 0.5.dp`，滑行中任意手指按下立即刹停且不误选卡片。
     - **双拍导航与 `EntryView` 非破坏隔离**：
       - 第 1 次轻点未选中节点：仅选中该节点（上抬 `4.dp` + 紫色虚线 `previewPath` + `TactileEngine.branchSwitchTick()`），不关地图；
       - 第 2 次轻点已选中节点：总览工作卡 → 保存总览相机快照并下钻进工作详情；叶子末端节点 → 关闭地图直接切换至该分支条目；中间历史节点 → 关闭地图，在当前会话上盖一层只读 **`EntryView`**（仅展示截至该节点的历史路径，**不篡改原会话 `branchId`、规范消息列表与指令哈希**，原会话若在后台流式生成照常运行且可停止；一旦从此节点发送消息，收到服务端 `202` 才建出新分支条目并 push 新路由；若未发送任何消息便离开或再点原会话行，`EntryView` 立即撤除并按需重读原分支完整历史）。

---

### `WKS-01` Layer-3 LIFO 工作区覆盖栈与 `REGULAR_EXPANDED` 停靠检查器

- [x] **`WKS-01` Layer-3 LIFO 工作区覆盖栈与 `REGULAR_EXPANDED` 停靠检查器（文件预览 / 工具原文）**
- **Web 参考**：`web/docs/behavior/navigation.md` §2（`useHistoryLayer('workspace', ...)`、`useWorkspaceSlot.ts`）
- **目标 `.kt` 文件**：`android/app/src/main/java/com/mochy/android/shared/workspace/WorkspaceOverlayEntry.kt`
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R1` / `R2-11`
- **精确入栈出栈与停靠契约**：
  - `FilePreviewPane`（来自会话面板文件区、工具卡文件路径、聊天附件或文件空间）与 `ToolSourcePane`（来自消息菜单「工具原文」或工具卡原始 JSON 入口）按打开先后压入同一个 LIFO `workspaceOverlays: WorkspaceOverlayStack`（`EnvironmentTerminalTabBody` 当前承载于「环境」目的地内，全屏多标签终端纳入 `WorkspaceOverlayEntry` 列为后续规划）。
  - **三档呈现模式**：满足 **`tier == REGULAR_EXPANDED`（`width ≥ 1024dp && height ≥ 480dp`）且避让铰链后的实测详情板宽 `≥ 760.dp`** 时，**`Messages`、`CloudSpace` 与 `Environments` 三个目的地栈顶的 `FilePreviewPane`（以及 `Messages` 上的 `ToolSourcePane`）均以 `.inspector-sheet--inset` 二层同心抬起卡片停靠在同一块避让铰链后的 `20.dp` 详情玻璃主板右侧**（卡片净宽 `360–440.dp`，按详情板 `42%` 钳位，外槽位含 `+12.dp` 水平留白，`12.dp` 圆角 = `20 - 8`，边距 `start = 4.dp, top/end/bottom = 8.dp`，表面 `tokens.inspectorSheet`，阴影 `Elev0`，零竖向直分割线，不另套第二块外板）；拖拽缩放窗口导致避让铰链后的实测详情板不足 `760.dp` 或处于 `COMPACT` / `REGULAR_MEDIUM` 档时，无缝退回 Layer-3 全屏/抽屉覆层（不丢预览文件与滚动位置）。
  - 覆盖层态下每个面板占满区域并内缩 `statusBarsPadding()`、`navigationBarsPadding()` 与 `captionBar`/`displayCutout` 安全区，顶部配备 `52.dp` `MochyPageHeader`（含关闭/返回按钮）；多次压栈时（如连续打开多层 `FilePreviewPane` / `ToolSourcePane`），触发系统侧滑 `PredictiveBackHandler`、`Esc` 或点顶栏关闭仅弹出栈顶面板露出下一层，直至栈空才恢复底层会话或列表（`ToolSourcePane` 内直接联动打开已保存内容的回调列为后续规划）。

---

## §6 本册可审计交付汇总表（28 项）

| 编号 | 模块与职责 | 分类 | 目标文件（`com.mochy.android.*`） | 核销状态 |
| --- | --- | --- | --- | --- |
| `HDR-01` | 左侧 `44.dp` 悬浮磨砂标题胶囊（`88%→100%` 渐隐遮罩）& 草稿圆形返回岛 | `ANDROID-NATIVE-R1` | `features/chat/header/ChatHeaderIslands.kt` | `[ ]` |
| `HDR-02` | 右侧 `44.dp` 悬浮动作岛簇（父会话/地图/胶囊/分享退出）及子元素禁用透明度规则 | `ANDROID-NATIVE-R1` | `features/chat/header/ChatHeaderIslands.kt` | `[ ]` |
| `HDR-03` | `SubagentParentLink` 父会话跳转岛与 `ChatEntryViewBanner` 历史节点提示 | `ANDROID-NATIVE-R1` | `features/chat/header/SubagentParentLink.kt` | `[ ]` |
| `HDR-04` | `ChatHeaderNotice` 4 色语义通知胶囊、`48%` 左上定向高光与 3 级优先级仲裁 | `ANDROID-NATIVE-R1` | `features/chat/header/ChatHeaderNotice.kt` | `[ ]` |
| `CAP-01` | `SessionCapsule` 4 种核心视觉状态（静默/挂载灯/锁定强调底/运行蓝灯计数） | `ANDROID-NATIVE-R1` | `features/chat/header/SessionCapsule.kt` | `[ ]` |
| `PNL-01` | `SessionPanel` 双形态容器（`tiles` 控制中心浮层 & `drawer` 抽屉页） | `ANDROID-NATIVE-R1` | `features/chat/panel/{SessionPanelSheet,SessionPanelChrome,SessionPanelTilesContent}.kt` | `[ ]` |
| `PNL-02` | `SessionTile` 五态磁贴（常态/点亮/锁定覆写/单环境模糊遮罩/Chat 禁用） | `WEB-PIXEL-PARITY` | `features/chat/panel/SessionPanelTilesContent.kt` | `[ ]` |
| `PNL-03` | 环境与电脑挂载区（已挂载焦点切换、移除、添加挂载与默认电脑） | `WEB-PIXEL-PARITY` | `features/chat/panel/SessionEnvironmentSection.kt` | `[ ]` |
| `PNL-04` | 锁定环境开关磁贴与无沙箱部署提示 | `WEB-PIXEL-PARITY` | `features/chat/panel/SessionEnvironmentSection.kt` | `[ ]` |
| `PNL-05` | 能力开关区（`28×16.dp` `MochySwitch`）与二级下钻「默认画图模型」 | `WEB-PIXEL-PARITY` | `features/chat/panel/SessionCapabilitiesSection.kt` | `[ ]` |
| `PNL-06` | Skills 开关区（过滤 `disable_model_invocation`） | `WEB-PIXEL-PARITY` | `features/chat/panel/SessionCapabilitiesSection.kt` | `[ ]` |
| `PNL-07` | 运行中后台任务与子 Agent 区（分途径停止与折叠 `"已结束 N"`） | `WEB-PIXEL-PARITY` | `features/chat/panel/{SessionPanelSections,SessionPanelTaskFileSections}.kt` | `[ ]` |
| `PNL-08` | 会话文件区（`GET /api/branches/{id}/files` 联动 `FilePreviewPane`） | `WEB-PIXEL-PARITY` | `features/chat/panel/SessionPanelTaskFileSections.kt` | `[ ]` |
| `PNL-09` | Monitor 定时巡检区（仅开面板拉取、`30s` 节拍推演与 8 态结束原因） | `WEB-PIXEL-PARITY` | `domain/session/MonitorSchedule.kt`、`features/chat/panel/SessionPanelMonitorSection.kt` | `[ ]` |
| `PNL-10` | `UsageDetailsSection` 路径用量统计、4 列网格与手动 `/compact` 压缩 | `WEB-PIXEL-PARITY` | `features/chat/panel/UsageDetailsSection.kt` | `[ ]` |
| `PNL-11` | `SaveAgentDialog`（新建/更新/另存与 409/404 映射）及设置深链跳转 | `WEB-PIXEL-PARITY` | `features/chat/panel/SaveAgentDialog.kt` | `[ ]` |
| `SHR-01` | 多选分享预览态（`scale(0.985f)` 画框、`32.dp` 复选框与流式自动勾选守恒） | `WEB-PIXEL-PARITY` | `features/chat/share/ChatShareSelectionBar.kt`、`features/chat/ChatScreenOverlays.kt` | `[ ]` |
| `SHR-02` | 底部悬浮分享控制条（全选/重试信息/白天夜间独立主题/实时状态行） | `WEB-PIXEL-PARITY` | `features/chat/share/{ChatShareSelectionBar,ChatShareExportSheet}.kt`、`features/chat/ChatScreenOverlays.kt` | `[ ]` |
| `SHR-03` | `2048px` 条带分块防纹理溢出长图渲染与剪贴板/相册/系统分享桥接 | `ANDROID-NATIVE-R2` | `features/chat/share/ChatShareLongImageRenderer.kt`、`shared/media/MediaShareSaver.kt` | `[ ]` |
| `MAP-01` | 地图按需加载、`80ms` 单飞树同步、`5s` 前台核对与 `1s..30s` 指数退避 | `WEB-PIXEL-PARITY` | `transport/api/ConversationTreeClient.kt`、`stores/ConversationMapStore.kt` | `[ ]` |
| `MAP-02` | L0 `ConversationMapLayoutEngine` 主干拉直、挖空防透点阵与三态贝塞尔边 | `ANDROID-NATIVE-R2` | `domain/chat/ConversationMapLayoutEngine.kt`、`features/chat/map/ConversationMapCanvas.kt` | `[ ]` |
| `MAP-03` | 双层级卡片：`244.dp` 总览工作卡（分批富文本水合）与 `180.dp` 详情消息卡 | `WEB-PIXEL-PARITY` | `features/chat/map/{ConversationMapNodeDrawing,ConversationMapDetailSheet}.kt` | `[ ]` |
| `MAP-04` | 连续纯工具堆叠卡片（最多 3 层左下 `2.5.dp` `PathOp.Union` 单轮廓填充） | `WEB-PIXEL-PARITY` | `features/chat/map/ConversationMapGeometry.kt` | `[ ]` |
| `MAP-05` | 流式写作占位、`900ms` 摇摆书写指针、骨架循环与 `3000ms` 亲眼终态铁律 | `WEB-PIXEL-PARITY` | `features/chat/map/{ConversationMapNodeDrawing,ConversationMapCanvas}.kt` | `[ ]` |
| `MAP-06` | 叶子分支名标签与选中侧边快捷动作（`阅读本轮回复` / `Fork` / `重试`） | `WEB-PIXEL-PARITY` | `features/chat/map/{ConversationMapNodeDrawing,ConversationMapDetailSheet}.kt` | `[ ]` |
| `MAP-07` | 顶部面包屑、左下缩放条（`[-/Scan/+]` 目标累乘）与 `ConversationMinimap` | `ANDROID-NATIVE-R1` | `features/chat/map/{ConversationMapOverlay,ConversationMinimap}.kt` | `[ ]` |
| `MAP-08` | 2D 多点触控惯性相机（`0.6x–1.7x` 双指中心缩放 + `0.998/ms` 滑行）与 `EntryView` | `ANDROID-NATIVE-R2` | `features/chat/map/ConversationMapCameraState.kt` | `[ ]` |
| `WKS-01` | Layer-3 LIFO 工作区覆盖栈与停靠检查器（文件预览/工具原文逐层弹出） | `WEB-PIXEL-PARITY` | `shared/workspace/WorkspaceOverlayEntry.kt` | `[ ]` |
