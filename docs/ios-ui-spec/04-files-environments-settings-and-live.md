# Mochy iOS UI/UX 规格与审计清单：文件空间、环境、设置与实时活动

> **范围**：`文件空间`（Cloud Space）与 `FilePreviewPane`、`环境`（Environments + 已配对电脑 + 终端 + 预览入口）、`设置`（Web 全部 9 个分区 + 显式 iOS 专属设置项）、`MochyRunLiveActivity`（灵动岛、锁屏/待机横幅与 `LiveActivityCoordinator`）。
> **审计基线**：对应仓库 `web/` 实现与 `ios/` 当前代码（合并提交 `feat/ios-app-v1`）。
> **执行原则**：本文档面向直接按条实现 SwiftUI 代码的工程执行者，所有尺寸（pt）、间距、圆角、填充色令牌、描边/镜面高光、阴影层级、字体、图标、中文文案、HTTP/WebSocket 契约、状态矩阵、手势、弹簧与触感均为硬性规范。

---

## 0. 全局铁律与公共原语基线

### 0.1 绝对禁止项
1. **严禁使用系统默认 `.insetGrouped` `List` 或 `Form`**。所有分组列表必须采用扁平玻璃/画布直铺范式：底层 `MochyWindowCanvas()` + 顶栏 `MochyPageHeader` + `ScrollView` + `MochySettingsGroup`（12pt `tokens.ink3` 标题、行间 `2pt` 间距、无外框、无行间分割线）+ `MochyFlatRowButtonStyle`（静态透明，按下/选中为 `tokens.fill2`，选中附 `mochyElevation(.elev0)`）。
2. **严禁手写硬编码十六进制色值**（终端内 xterm 默认前景色/选区色除外，仍须经令牌层封装）。所有表面、文字、状态、品牌色均由 `MochyTokens`（OKLCH 衍生）提供。
3. **严禁在 `ios/` 中用 `UIAlertController` 或系统原生 alert 替代应用内确认弹窗**；所有破坏性/未保存离开确认必须使用统一的 `MochyConfirmDialog`（对应 `web/src/components/settings/ui/ConfirmDialog.vue`），采用 `MochyWorkspacePlate(cornerRadius: 20)` + `MochyButtonStyle(.quiet)` / `MochyButtonStyle(.dangerSolid)`。
4. **严禁缺失 `light-classic` 浅色风格**：当前 `ios/App/DesignSystem/Core/MochyPalette.swift` 仅实现了 `clear`（清透）增益公式，必须在 `PreferencesStore` 增加 `lightStyle: LightStyle`（`.clear` / `.classic`，默认 `.clear`），`classic` 下 `lightGain = preset.isNeutral ? 0 : 1.0`（对齐 `web/src/shared/theme/palette.ts` `windowColors()`）。

### 0.2 分类标签定义
- `WEB-PIXEL-PARITY`：布局层级、控件形态、文案、状态与接口行为与 Web 移动端/桌面端一比一对齐。
- `IOS-NATIVE-R1`：必须遵循 iOS 平台规范或原生硬件能力（如 Liquid Glass TabView、UIDocumentPicker、PhotosPicker、QuickLook/PDFKit、SFSafariViewController、原生 ANSI 终端渲染器与键盘辅助栏、ActivityKit、APNs），同时保持 Mochy 视觉令牌与业务规则一致。
- `IOS-NATIVE-R2`：仅 iOS 客户端存在的增强功能（多服务器切换、触感反馈开关、环境微音效开关、APNs 推送权限与状态卡片、后台 Live Activity 协调）。

### 0.3 弹簧、触感与基础令牌速查
- **弹簧（`MochyMotion`）**：`pop`（`response: 0.30, dampingFraction: 0.78`）、`layout`（`0.26, 1.0`）、`fade`（`0.16, 1.0`）、`stream`（`0.092, 1.0`）。`accessibilityReduceMotion == true` 时所有位移动画退化为无位移淡入/瞬切。
- **触感（`TactileEngine`）**：`branchSwitchTick()`（选择轻击，用于切换目录/标签/分段）、`modeToggle()`（轻击 0.65，用于开关/按钮/打开弹窗）、`thinkingDetent()`（刚性 0.55，用于档位刻度/甜点磁吸）、`contextMenuLift()`（中击 0.50，用于长按菜单/拖拽起手）、`swipeThresholdSnap()`（中击 0.65，用于左滑阈值/确认提交）、`runEnded(succeeded:)`（成功/警告通知震动）。
- **材质降级**：`accessibilityReduceTransparency == true` 时，`MochyWindowCanvas` 退化为纯色 `tokens.canvas`，所有玻璃板（`MochyWorkspacePlate` / `popoverGlass`）退化为不透明 `tokens.plateSolid` / `tokens.raisedSolid` 并保留 `1pt` 边框 `tokens.lineStrong`。
- **顶层导航变更说明**：三档自适应壳统一承载 4 个能力门控一级目的页：`消息`（`bubble.left.and.bubble.right`）、`文件空间`（`folder`）、`环境`（`server.rack`）、`设置`（`gearshape`）。`Compact` 档位（`!regular || width < 560pt || height < 480pt`，短屏横屏 `height < 480pt` 强留 Compact）使用底部 Liquid Glass `TabView`；`Regular Medium / Expanded` 档位（`regular && width >= 560pt && height >= 480pt`）采用 **Scheme A Regular Liquid Glass 导航胶囊**（彻底移除桌面式左侧竖向导航轨；主列可见或 `<700pt` 覆层抽屉展开时，主列顶部与详情顶栏 `y = 8pt` 齐平放置 `44pt` 分段胶囊 `消息`/`空间`/`环境`/`设置` + `PanelLeft` 折叠按钮并去除主列冗余页标题；主列折叠或覆层收起时，详情顶栏左上内联呈现 `~84×44pt` 紧凑导航胶囊）+ **全部 4 个 Regular 目的地均支持按标签页独立折叠的主列**（`256/284/308pt`，`<700pt` 倾向覆层，支持 `⌘⇧S` 与胶囊开关切换）+ 刻意采用显式 `RoundedRectangle(cornerRadius: 20, style: .continuous)` 与对称 `8pt` 外壳边距的 `MochyWorkspacePlate` 详情主板（经 `mochyRegularBottomSafeInset` 从容器底部安全区扣除该 `8pt` 外边距并在内部滚动内容与页脚预留剩余安全区，保持 `20pt`/`20dp` 跨端设计令牌一致并在 iPadOS 26/27 约 `28pt` 窗口圆角与缩放弧内实现 `28 - 8 = 20pt` 同心贴合）；当 `tier == Regular Expanded` 且避让铰链后的实测详情板宽 `>= 760pt` 时，`Messages`、`CloudSpace` 与 `Environments` 均在 `20pt` 详情玻璃主板右侧以 **`.inspector-sheet--inset` 二层同心抬起卡片**停靠 `FilePreview`（及 `Messages` 上的 `ToolSource`）（`12pt` 连续圆角 = `20 - 8`，内边距 `top/trailing/bottom = 8pt, leading = 4pt`，表面 `tokens.inspectorSheet`、降透明 `tokens.raisedSolid`，阴影 `.mochyElevation(.elev0)`，零竖向分割线，托管预览/工具原文保持透明背板与右上 `✕` 关闭钮），低于 `760pt` 时退回全屏/抽屉覆层。

---

## 1. 文件空间（Cloud Space）与 `FilePreviewPane`

> **实现状态**：本节功能已全部在 `ios/` 落地并接入对应 Store 与原生交互。

---

### - [x] CS-01：文件空间主目录树与快捷入口（`FileSpaceMasterTree` + `FileSpaceTreeBranch`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/cloud-space/FileSpaceMasterTree.vue`、`web/src/components/cloud-space/FileSpaceTreeBranch.vue`、`web/src/components/cloud-space/fileSpaceState.ts`
- **分类**：`WEB-PIXEL-PARITY`（三段式目录树、隐藏文件切换与记忆/技能固定快捷入口完全复用 Web 信息架构）
- **布局与视觉规范**：
  - 容器：`Compact` 档位下 `MochyWindowCanvas()` 全屏铺底 + `MochyPageHeader("文件空间")`（高度 `52pt`，水平内边距 `16pt`，标题 `MochyFont.pageTitle` 18pt/500 `tokens.ink`）；`Regular` 档位（`adaptiveMetrics.isRegularShell`）主列顶部已由 Scheme A `44pt` 分段导航胶囊展示 `"空间"`，省略冗余的 `MochyPageHeader("文件空间")`（主列折叠时由详情顶栏 `FileSpaceToolbar` 左上内联呈现 `~84×44pt` 折叠导航胶囊）。
  - 主列表：`ScrollView` 内 `VStack(spacing: 20)`，水平内边距 `8pt`，底部留白 `16pt`（避开底部 Tab Bar 与底部开关条）。
  - **分组 1（位置）**：分组头左侧 `位置`（`MochyFont.caption` 12pt `tokens.ink3`），右侧 `space:/`（`MochyFont.metaMono` 11pt `tokens.ink3`），内边距 `0 10 6 10pt`。
    - 首行固定「主目录」：最小高度 `44pt`，水平内边距 `10pt`，圆角 `6pt`（`.continuous`），图标 `house`（`17pt` `tokens.ink3`），文案 `主目录`（`MochyFont.body` 14pt `tokens.ink`），右侧 `/`（`MochyFont.metaMono` 11pt `tokens.ink3`）。
    - 子目录递归行（`FileSpaceTreeBranch`）：左侧展开按钮 `44×44pt` 点击区（居中 `13pt` `chevron.down`，收起态旋转 `-90°`，展开态 `0°`）；无已知子目录时占位 `20pt` 宽；目录图标映射：`Documents`→`doc.text`、`Pictures`→`photo`、`Projects`→`chevron.left.forwardslash.chevron.right`、`Downloads`→`arrow.down.circle`、`Uploads`→`arrow.up.circle`、`memories`→`book`、`skills`→`bolt`、其他→`folder`（顶层 `17pt`，子层 `15pt`，`tokens.ink3`）。
    - 目录排序规则（`sortSpaceEntries`）：根目录非隐藏目录严格按 `Documents, Pictures, Projects, Downloads, Uploads` 优先，其余按 `zh-CN` 字典序；目录先于文件；`.` 开头隐藏项排后。
    - 子树缩进：左侧 `16pt` 外边距 + `10pt` 内边距，左缘 `1pt` 纵向渐隐细线（`transparent 0% -> tokens.line 18%..82% -> transparent 100%`）。
  - **分组 2（记忆与技能）**：始终显示（不受「显示隐藏文件」开关影响）。分组头左侧 `记忆与技能`，右侧 `/.agents`（`metaMono`）。
    - 固定两行（每行最小高 `44pt`，间距 `2pt`，圆角 `6pt`）：
      1. `记忆`：图标 `book`（选中态 `tokens.accentInk`，默认 `tokens.ink2`），点击导航至 `.agents/memories`。
      2. `技能`：图标 `bolt`（选中态 `tokens.accentInk`，默认 `tokens.ink2`），点击导航至 `.agents/skills`。
  - **分组 3（隐藏目录）**：仅在 `showHidden == true` 且存在 `.` 开头根目录时渲染；分组头左侧 `隐藏目录`，右侧 `dot-prefix`（`metaMono`）；目录文字使用 `MochyFont.codeSmall`（12pt 等宽）+ `tokens.ink2`。
  - **底部固定脚栏（显示隐藏文件）**：顶部 `1pt` 横向渐隐细线（`left: 8pt, right: 8pt`），整行可点击（最小高 `44pt`，水平内边距 `10pt`，圆角 `6pt`），左侧文案 `显示隐藏文件`（`MochyFont.caption` 12pt `tokens.ink2`），右侧 `MochySwitchView`（紧凑 `36×20pt` 轨道 / `16pt` 滑块，实际命中区 `44×44pt`）；外接键盘支持 `⌘⇧.` 快捷键切换。
  - **选中态**：`tokens.fill2` 背景 + `mochyElevation(.elev0)`，跨行切换时使用 `matchedGeometryEffect(id: "cloud-tree-slip")` 做流畅滑片过渡。
- **API 与 Store 绑定**：
  - `GET /api/cloud-space/files?path={dir}&limit=100&offset={n}`（响应 `{ files: CloudFile[], total, limit, offset, current_path }`），按页（`limit=100`，最多 50 页）拉取目录子节点，通过 `directoryGenerations` 递增代数防竞态乱序。
  - 绑定新 `CloudSpaceStore`：`rootFolders`、`expandedPaths`、`childrenByPath`、`showHidden`（跨目录树与详情页共享）、`treeRevision`（新建/移动/删除后递增并刷新根与所有展开目录）。
- **完整状态矩阵**：
  - `loading`：根目录首次加载且为空时，位置列表下方居中展示 `16pt` `ProgressView().tint(tokens.ink3)`，`padding(.vertical, 24)`。
  - `empty`：根目录无子文件夹时仍保留「主目录」行与「记忆与技能」分组，不展示报错。
  - `default`：展开箭头 `-90°`，行背景透明，文字 `tokens.ink`。
  - `active`：当前路径对应行呈现 `tokens.fill2` + `elev0`，「记忆/技能」图标切换为 `tokens.accentInk`；深层导航自动展开所有祖先路径并按需拉取。
  - `busy`：单目录子项加载期间保持旧树不闪烁，防止视觉跳动。
  - `error`：目录树瞬时拉取失败静默保留上次树缓存（与 Web 一致），下拉刷新可重试。
  - `disabled`：无网络且无缓存时，行保持可点但点击后由详情页展示错态与重试。
  - `light-clear`：`MochyWindowCanvas` 柔彩微光 + 选中行 `fill2`。
  - `light-classic`：`MochyWindowCanvas` 100% 饱和增益底色，行无外框保持清透层次。
  - `dark`：深炭画布，选中行 `fill2`（OKLCH L=0.85 alpha 0.09）+ 细微 `elev0`。
  - `reducedMotion`：禁用 `matchedGeometryEffect` 滑片位移与箭头旋转动画，瞬切选中与展开态。
  - `reducedTransparency`：`MochyWindowCanvas` 退化为纯色 `tokens.canvas`。
- **手势、动画与触感**：
  - 点击任意目录行：`Compact` 档位下 `NavigationStack` 推入 `FileSpaceDetailView(path:)` + `tactile.branchSwitchTick()`；`Regular` 档位直接切换详情主板并驱动 `MochyMotion.layout` 滑片。
  - 点击展开箭头：以 `MochyMotion.layout` 旋转箭头 `0°/-90°` 并平滑展开子树 + `tactile.branchSwitchTick()`。
  - 切换「显示隐藏文件」：`MochyMotion.pop` 驱动开关 + `tactile.modeToggle()`。

---

### - [x] CS-02：文件空间目录详情、面包屑工具栏与上传进度条（`FileSpaceDetailView` + `FileSpaceToolbar`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/cloud-space/FileSpaceDetailView.vue`、`web/src/components/cloud-space/FileSpaceToolbar.vue`、`web/src/features/cloud-space/api/cloudSpaceApi.ts`、`web/src/features/cloud-space/composables/useFolderUpload.ts`
- **分类**：`IOS-NATIVE-R1`（桌面拖放上传在 iOS 上映射为 `UIDocumentPickerViewController` 文件选择器 + `PhotosPicker` 相册选择，支持多选并复用 `upload-plan` + `commit` 分批上传管道）
- **布局与视觉规范**：
  - 顶栏工具条（`FileSpaceToolbar`）：最小高度 `44pt`，水平内边距 `12pt`，底部间距 `6pt`。
    - 左侧：`44×44pt` 圆形返回按钮（`chevron.left` `20pt` `tokens.ink2`）+ 可横向滚动面包屑（首段 `~` + `/ seg` 逐段按钮，每段最小触控 `44×44pt`，末段 `MochyFont.captionMedium` `tokens.ink`，其余 `MochyFont.caption` `tokens.ink2`）+ 复制路径按钮 `44×44pt`（`doc.on.doc` `12pt` `tokens.ink3`，复制后 `1.8s` 变为 `checkmark` `tokens.okInk`）。
    - 状态徽章：若在 `.agents/memories` 或 `.agents/skills` 下显示 `MochyBadgeView("记忆"/"技能", tone: .accent)`；若在隐藏路径下显示 `MochyBadgeView("隐藏", tone: .neutral)`。
    - 右侧操作钮：3 枚 `44×44pt` 圆形幽灵按钮（按压态 `tokens.fill2`）：搜索展开钮（`magnifyingglass` `18pt`）、新建文件夹（`folder.badge.plus` `18pt`）、上传（`square.and.arrow.up` / `arrow.up.circle` `18pt`，弹出原生 `Menu`：「选择文件」/「选择照片与视频」）。
  - 搜索栏：点击搜索钮或下拉显现，采用 `MochySurfaceInputWell`（高 `40pt`，圆角 `8pt`，`magnifyingglass` `13pt` 左侧内嵌）；占位文案随目录变化：记忆目录 `搜索记忆…`、技能目录 `搜索技能…`、其他 `筛选文件…`；输入防抖 `260ms`。
  - **上传进度条**：`isUploading == true` 时显示于工具栏下方，圆角 `8pt`，背景 `tokens.fill1`，内边距 `12pt × 8pt`。首行左侧 `正在上传 {done}/{total}`（12pt `tokens.ink`），右侧 `{pct}%`（12pt `tokens.ink2` 等宽数字）；下方 `4pt` 高进度轨（`Capsule` `tokens.fill2` 底 + `tokens.accent` 填充条）。
  - **操作错条**：`actionError` 非空时显示圆角 `8pt`、`tokens.dangerSoft` 背景、`tokens.dangerInk` 12pt 文案，内边距 `12pt × 6pt`。
  - **列表区**：仅非纯会话文件夹目录展示列头（名称 / 大小 / 修改时间，容器宽 `< 440pt` 隐藏修改时间，`< 340pt` 隐藏大小；iPhone 竖屏默认展示名称 + 大小 + `···` 菜单）。
  - **底部状态栏**：高 `32pt`，左侧文案：搜索态 `匹配 {n} 项`，普通态 `共 {n} 项`（若 `hiddenCount > 0` 追加 ` · {hiddenCount} 项隐藏`），`MochyFont.meta` `tokens.ink3`。当 `total > pageSize`（100）时右侧显示翻页控制（`44×44pt` 上一页/下一页按钮 + `{page}/{totalPages}` `tabular-nums`）。
- **API 与 Store 绑定**：
  - 列表：`GET /api/cloud-space/files?q={query}&limit=100&offset={offset}&path={normPath}`。
  - 上传计划（批量 ≤ 1000）：`POST /api/cloud-space/upload-plan` 请求 `{ path, files: [{ rel, size, md5?, sha256?, content_type? }] }`，响应 `{ files: [{ rel, status: "upload"|"unchanged"|"rejected", object_id, upload_url, headers, mode }], expires_in }`；对 `status == "upload"` 项直传 `upload_url`（或回退 `POST /api/cloud-space/files` multipart `file` + `path`），全部完成后调用 `POST /api/cloud-space/commit` 提交 `{ object_ids: string[] }`。
  - 上传完成后重新加载当前目录并递增 `treeRevision`。
- **完整状态矩阵**：
  - `loading`：首次加载且无条目时居中 `20pt` `ProgressView().tint(tokens.ink3)`，`padding(.vertical, 48)`。
  - `empty`：居中 `folder` `24pt` `tokens.ink3` + `当前目录为空`（搜索态为 `没有匹配的文件`）`MochyFont.body` `tokens.ink2`。
  - `default`：扁平列表行间距 `2pt`，每行最小高 `48pt`（iPhone 触控标准）。
  - `active`：打开预览的条目行高亮 `tokens.fill2` + `elev0`。
  - `busy`：上传进行中显示进度条；新建/移动/删除期间按钮禁用并显示 `ProgressView`。
  - `error`：列表加载失败且无数据时居中 `exclamationmark.circle` `24pt` `tokens.dangerInk` + 错误文案 + `MochyButtonStyle(.quiet, size: .sm)`「重试」按钮。
  - `disabled`：翻页首尾页按钮 `opacity(0.4)` 且不可点。
  - `light-clear` / `light-classic`：`Compact` 档位全屏直铺 `MochyWindowCanvas`（`fullBleed`）；`Regular` 档位右侧详情包在 `MochyWorkspacePlate(cornerRadius: 20)` 内。
  - `dark`：深炭画布或深色玻璃板，进度轨 `tokens.fill2` 与高亮 `tokens.accent` 高对比清晰可辨。
  - `reducedMotion`：进入子目录/返回上级目录取消 `±12pt` 水平滑入动画，改为无位移切换。
  - `reducedTransparency`：`Regular` 档位详情板退化为 `tokens.plateSolid` + `1pt` `tokens.lineStrong`。
- **手势、动画与触感**：
  - 进入子目录列表内容以 `MochyMotion.layout` 从 `+12pt` 滑入，返回上级从 `-12pt` 滑入（匹配 `enter-directory`）。
  - 支持标准下拉刷新（`.refreshable`）与 iOS 边缘右滑返回（`InteractivePopGestureEnabler`）。
  - 复制路径成功触发 `tactile.branchSwitchTick()`；上传完成触发 `tactile.runEnded(succeeded: failed == 0)`。

---

### - [x] CS-03：文件空间条目行与行内操作菜单（`FileSpaceEntryRow`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/cloud-space/FileSpaceEntryRow.vue`、`web/src/components/cloud-space/useUploadTitle.ts`
- **分类**：`WEB-PIXEL-PARITY`（图标语义、会话上传目录双行展示、7 项菜单动作与顺序完全对齐 Web）
- **布局与视觉规范**：
  - 行容器：最小高 `44pt`，水平内边距 `10pt`，垂直内边距 `6pt`，圆角 `6pt`（`.continuous`），`MochyFlatRowButtonStyle(isSelected: selected, cornerRadius: 6)`。`.` 开头隐藏项整体 `opacity(0.8)`（按下/聚焦 `1.0`）。
  - 图标（`17pt`）：目录 `Uploads`→`arrow.up.circle`、普通目录→`folder`（均 `tokens.accentInk`）；图片→`photo`（`tokens.okInk`）；Markdown→`doc.text`（`tokens.ink2`）；代码/文本→`chevron.left.forwardslash.chevron.right`（`tokens.runInk`）；其他→`doc`（`tokens.ink2`）。
  - 名称列：
    - 若条目含 `session_tree` 且解析出不同于 `entry.name` 的 `sessionTitle`：双行布局——主标题 `sessionTitle`（`MochyFont.body` 14pt `tokens.ink`，单行省略）；副标题若 `entry.name` 为 UUID 则等宽 `MochyFont.metaMono` 11pt `tokens.ink3` 中间省略保留末 8 位，否则单行省略。此类「会话目录行」隐藏大小与修改时间列。
    - 普通条目：单行名称（隐藏文件用 `MochyFont.code` 13pt 等宽 + `MochyBadgeView("隐藏", tone: .neutral)`）。
  - 大小列（宽度 `72pt` 右对齐）：目录显示 `—`，文件按 `B / KB / MB / GB`（1 位小数）以 `MochyFont.codeSmall.monospacedDigit()` `tokens.ink3` 展示。
  - 修改时间列（宽屏 `88pt`）：`M月d日` 格式 `MochyFont.caption` `tokens.ink3`。
  - 右侧菜单钮：`44×44pt` 点击区，`ellipsis`（竖向 `15pt` `tokens.ink3`），弹出原生 `Menu`（同步支持整行长按 `.contextMenu`）：
    1. `打开目录`（目录） / `预览`（文件）
    2. `下载`（仅文件，`arrow.down.circle`）
    3. `复制真实路径`（`doc.on.doc`，复制 `space:/...`）
    4. `引用到当前对话`（仅文件，`bubble.left`，切换至聊天并将 `space:/...` 注入输入框）
    5. `重命名`（`pencil`）
    6. `移动到…`（`folder`）
    7. 分割线 + `删除`（`trash`，`.destructive` 角色 `tokens.dangerInk`）
- **API 与 Store 绑定**：
  - 下载：`GET /api/cloud-space/files/{id}/download-url` 获取 `{ url, expires_in, mode }`，优先直连下载后弹出 `UIActivityViewController` 导出到「文件」App 或保存图片。
  - 引用到当前对话：写入 `AppContainer` 待引用文件队列，切至 `AppDockTab.chat` 并在输入框插入 `space:/{path}` 引用。
- **完整状态矩阵**：
  - `loading`：条目随父列表骨架/加载态统一显示，单行下载时行右侧菜单图标替换为 `ProgressView().controlSize(.small)`。
  - `empty`：由父级 `FileSpaceDetailView` 空态接管。
  - `default`：透明底，图标按类型着色，文字 `tokens.ink`。
  - `active`：当前正在预览的文件行显示 `tokens.fill2` + `mochyElevation(.elev0)`。
  - `busy`：下载或删除进行中该行禁用重复触发。
  - `error`：单行下载失败透传至父页 `actionError` 红条。
  - `disabled`：无预览能力的文件仍可点击打开 `FilePreviewPane` 的「暂不支持在线预览此文件」下载页。
  - `light-clear` / `light-classic` / `dark`：完全遵循 `tokens` 语义色与 `fill2` 选中面。
  - `reducedMotion`：行入场/按压过渡无缩放抖动。
  - `reducedTransparency`：菜单浮层由系统高对比不透明材质渲染。
- **手势、动画与触感**：
  - 单击目录进入下级、单击文件打开预览 + `tactile.branchSwitchTick()`；长按行触发系统上下文菜单 + `tactile.contextMenuLift()`。

---

### - [x] CS-04：文件空间弹窗与删除影响安全校验（`FileSpaceModals`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/cloud-space/FileSpaceModals.vue`、`web/src/components/cloud-space/useFileSpaceActions.ts`、`web/src/features/cloud-space/api/cloudSpaceApi.ts`
- **分类**：`WEB-PIXEL-PARITY`（新建/移动快捷目录/删除影响预检与 409 `delete_impact_changed` 漂移保护为核心安全契约，必须逐字一致）
- **布局与视觉规范**：
  - 统一承载于 `MochyWorkspacePlate(cornerRadius: 20)` 模态卡片（居中浮层最大宽 `360pt`，左右外边距 `20pt`，内边距 `20pt 20pt 20pt 16pt`，垂直间距 `16pt`）。
  - **弹窗 1：新建文件夹**：标题 `新建文件夹`（`MochyFont.heading` 16pt/500）；`MochySurfaceInputWell` 输入框（占位 `输入文件夹名称`，上限 `128` 字，自动聚焦）；按钮组 `取消`（`.quiet`）+ `创建`/`创建中…`（`.primary`，空串禁用）。
  - **弹窗 2：重命名 / 移动到**：
    - 标题：`重命名「{name}」` 或 `移动到「{name}」`。
    - 输入框（上限 `256` 字）：重命名占位 `输入新名称`（禁止含 `/`），移动占位 `输入目标路径，如 Documents/report.md`，预填 `name` 或去首尾斜杠后的 `path`。
    - 仅 `move` 模式在输入框下方展示 4 枚快捷目录胶囊按钮：`Documents/`、`Pictures/`、`Projects/`、`Downloads/`（圆角 `6pt`，`tokens.fill1` 背景，内边距 `8×4pt`，`MochyFont.meta` `tokens.ink2`），点击填入 `{dir}/{entry.name}`。
    - 内联错条：`moveError` 以 `MochyFont.caption` `tokens.dangerInk` 显示。
    - 按钮：`取消`（`.quiet`）+ `保存`/`移动`（`.primary`，目标路径未变化或非法时禁用）。
  - **弹窗 3：删除确认（带 `/delete-impact` 影响预检）**：
    - 标题：`删除文件夹「{name}」？` 或 `删除文件「{name}」？`。
    - 预检加载态：横向 `14pt` `ProgressView` + `正在检查会话引用…`（12pt `tokens.ink3`），期间主按钮禁用。
    - 影响文案（严格匹配 Web）：
      - 当 `impact.total_refs > 0` 且为目录：`该目录内有 {affected_files} 个文件被历史会话引用（共 {total_refs} 处引用），删除后这些对话将无法再查看，仍要删除？`
      - 当 `impact.total_refs > 0` 且为文件：`有 {session_count} 个会话引用了此文件，删除后这些对话将无法再查看，仍要删除？`（若 `total_refs > session_count` 追加 `共 {total_refs} 处引用。`）
      - 无引用时：目录显示 `将删除该文件夹及其中的全部内容，无法恢复。`，文件显示 `删除后无法恢复。`
    - 同内容副本提示（`sibling_copies > 0`）：圆角 `6pt` `tokens.fill1` 提示条 `另有 {sibling_copies} 份副本使用相同内容，删除此项不会影响其他副本。`。
    - **漂移提示（`409 delete_impact_changed`）**：圆角 `6pt` `tokens.warnSoft` 底 + `tokens.warnInk` 12pt 文案 `引用状态已更新，请核对上方提示后重新确认删除。`，同时刷新 `deleteImpact` 并保持弹窗打开等待用户二次确认。
    - 按钮：`取消`（`.quiet`）+ 主按钮 `MochyButtonStyle(.dangerSolid)`（有引用时文案为 `仍要删除`，否则 `删除`）。
- **API 与 Store 绑定**：
  - 新建：`POST /api/cloud-space/folders` `{ path }`。
  - 重命名/移动：文件 `POST /api/cloud-space/entries/{id}/move` `{ dest_path }`；目录 `POST /api/cloud-space/folders/{id}/move` `{ dest_path }`。
  - 预检：`GET /api/cloud-space/{folders|entries}/{id}/delete-impact` → `DeleteImpact { affected_files, session_count, total_refs, sibling_copies, impact_token }`。
  - 删除：`DELETE /api/cloud-space/{folders|entries}/{id}?force={true?}&impact_token={token?}`；遇到 HTTP `409` 且 body 含 `impact`（或 `error == "delete_impact_changed"`）时提取新 `DeleteImpact` 并置 `impactDrifted = true`，不关闭弹窗。
- **完整状态矩阵**：
  - `loading`：删除预检期间显示「正在检查会话引用…」并禁用删除钮。
  - `empty`：输入框空白时主按钮禁用。
  - `default`：弹窗平滑弹入并自动聚焦文本输入。
  - `active`：聚焦输入框 `MochySurfaceInputWell(isFocused: true)` 升至 `tokens.field` + `1.5pt` `tokens.mark` 边框。
  - `busy`：提交中按钮显示 `ProgressView` 并阻止遮罩点击关闭。
  - `error`：API 报错以 `tokens.dangerInk` 显示在按钮上方；`409` 漂移以 `tokens.warnSoft` 显示。
  - `disabled`：无改动、空输入或预检加载中禁用确认按钮。
  - `light-clear` / `light-classic` / `dark`：`MochyWorkspacePlate` 自动切换亮/暗镜面高光与 `elev1` 阴影。
  - `reducedMotion`：弹窗仅做淡入淡出，取消 `0.96 -> 1.0` 弹簧缩放。
  - `reducedTransparency`：弹窗底板切换为 `tokens.plateSolid` + `1pt` `tokens.lineStrong`。
- **手势、动画与触感**：
  - 弹窗以 `MochyMotion.pop` 弹入，非提交中点击背景遮罩可关闭。
  - 删除确认触发 `tactile.swipeThresholdSnap()`，成功或漂移报错触发 `tactile.runEnded(succeeded:)`。

---

### - [x] CS-05：跨会话文件引用条（`FileSpaceReferencesBar`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/cloud-space/FileSpaceReferencesBar.vue`、`web/src/features/cloud-space/api/cloudSpaceApi.ts`
- **分类**：`WEB-PIXEL-PARITY`（嵌入文件预览底部，展示当前文件被哪些会话引用并支持直跳）
- **布局与视觉规范**：
  - 条件渲染：仅当 `loading || !references.isEmpty` 时渲染于预览正文与底栏之间；顶部 `1pt` 渐隐细线（`left: 16pt, right: 16pt`），内边距 `16pt × 8pt`。
  - 标题行：`bubble.left` `12pt` + `被 {references.count} 处会话引用`（`MochyFont.meta` 11pt `tokens.ink3`）+ 加载中 `12pt` `ProgressView`。
  - 引用胶囊流式换行（`FlowLayout`，间距 `6pt`）：每枚胶囊圆角 `6pt`、`tokens.fill1` 底（按压 `tokens.fill2`）、内边距 `8pt × 6pt`（最小高 `32pt`，建议扩充点击热区至 `40pt`）、最大宽 `208pt`，文字 `{ref.title || "未命名会话"}`（`MochyFont.caption` `tokens.inkSoft`，单行省略）+ 右侧 `arrow.up.right` `12pt` `tokens.ink3`。
- **API 与 Store 绑定**：
  - `GET /api/cloud-space/entries/{id}/references` → `FileReference[] { tree_id, branch_id, title, node_id, created_at }`。
  - 点击胶囊调用 `container.openBranch(ref.branch_id)` 关闭预览并跳转目标会话。
- **完整状态矩阵**：
  - `loading`：显示标题行与旋转指示器。
  - `empty`：非加载且引用数为 0 时完全不占位（高度 0）。
  - `default`：展示可点击会话胶囊列表。
  - `active`：按压胶囊切换至 `tokens.fill2` 与 `tokens.ink`。
  - `busy`：切换文件时立即取消旧请求并清空旧列表避免串台。
  - `error`：引用读取失败静默隐藏条栏，不阻断文件预览主功能。
  - `disabled`：无禁用态。
  - `light-clear` / `light-classic` / `dark` / `reducedMotion` / `reducedTransparency`：遵循 `tokens.fill1/ink3/line` 令牌，渐隐线在 `reducedTransparency` 下改为实线 `tokens.line`。
- **手势、动画与触感**：
  - 点击引用胶囊触发 `tactile.branchSwitchTick()` 并以 `MochyMotion.layout` 切至对应会话。

---

### - [x] CS-06：统一文件预览面板（`FilePreviewPane` + `FilePreviewBody` + `SharedFileInspector`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/file-preview/FilePreviewPane.vue`、`web/src/components/cloud-space/FilePreviewBody.vue`、`web/src/components/cloud-space/SharedFileInspector.vue`、`web/src/features/file-preview/api/filePreviewApi.ts`、`web/src/features/file-preview/stores/filePreviewStore.ts`
- **分类**：`IOS-NATIVE-R1`（文本/代码/Markdown/图片/PDF 五类渲染与顶底工具栏 1:1 对齐 Web，iPhone 采用全屏沉浸 Sheet / NavigationPush，PDF 使用原生 `PDFKit` `PDFView` 替代 `<iframe>`，下载走系统分享/保存）
- **布局与视觉规范**：
  - 容器：`Compact` 与 `Regular Medium` 档位（或避让铰链后的实测详情板宽 `< 760pt` 时）退回全屏/抽屉覆层呈现（`MochyWindowCanvas` 或不透明 `tokens.plateSolid` + 顶部安全区避让）；满足 **`tier == Regular Expanded`（`regular && width >= 1024pt && height >= 480pt`）且避让铰链后的实测详情板宽 `>= 760pt`** 时，**`Messages`、`CloudSpace` 与 `Environments` 三个目的地均在 `20pt` 避让铰链后的详情玻璃主板（`MochyWorkspacePlate`）右侧以 `.inspector-sheet--inset` 二层同心抬起卡片停靠 `FilePreview`（以及 `Messages` 上的 `ToolSource`）**（宽 `360–440pt`，取详情板宽度 `42%` 夹紧；`12pt` 连续圆角 = `20 - 8`，外层边距 `top/trailing/bottom = 8pt, leading = 4pt`，表面 `tokens.inspectorSheet`、降透明 `tokens.raisedSolid`，阴影 `.mochyElevation(.elev0)`，零描边零竖向分割线；停靠态 `isDocked == true` 下 `FilePreviewPaneView` 保持透明背板不再自绘 `MochyWindowCanvas()` / `tokens.plateSolid`，保留右上 `✕` 关闭钮），窗口收窄至 `< 760pt` 时无缝退回全屏/抽屉覆层；下载/分享走统一 popover 安全的 `MochyActivityShareSheet`。
  - **顶栏（高 `48pt`，底缘 `1pt` 渐隐细线 `18pt` 内缩）**：
    - 左侧：`file.name`（`MochyFont.bodyMedium` 14pt `tokens.ink` 单行省略）+ 副标题 `{sourceLabel} · {size}[ · {ENCODING}]`（`sourceLabel`：`cloud-space`→`文件空间`、`attachment`→`会话附件`、`container`→`工作区`，`MochyFont.meta` 11pt `tokens.ink3`）。
    - 右侧操作钮（iPhone 上每枚 `44×44pt` 圆形按钮，`tokens.ink2`；激活态 `tokens.accentFill1` + `tokens.accentInk`）：
      1. 额外操作插槽（文件空间内为「引用」按钮 `bubble.left` + `引用`）。
      2. 自动换行切换（仅 `text` 类型，`text.word.spacing` / `arrow.turn.down.left`）。
      3. 复制内容（`text` 或 `markdown` 且有文本时显示，`doc.on.doc`，复制后 `1.5s` 变为 `checkmark` `tokens.okInk`）。
      4. 下载/导出（`arrow.down.circle`）。
      5. 关闭预览（`xmark`）。
  - **正文区（`FilePreviewBody`）**：
    - `text`：双列等宽代码视图（`MochyFont.code` 13pt / 行高 `20pt`）：左侧 `44pt` 右对齐行号列（`tokens.ink3` `monospacedDigit` 不可选）+ 右侧代码正文（`tokens.inkSoft`，按 `wrapText` 控制横向滚动或自动换行，支持长按选字复制）。
    - `markdown`：复用 `MarkdownTextView(isDocumentPreviewStyle: true)` 安全渲染（禁用外部危险资源/脚本，内边距 `20pt × 16pt`），采用对齐 Web `prose-sm` 的紧凑文档标题字级（`H1 18 / H2 16 / H3 14 / H4+ 13pt`，字重 `600` SemiBold，`7pt` 块间距），且行内 `**bold**` 严格为 `600`（SemiBold）。
    - `image`：居中自适应缩放图片视图（支持双指缩放 `1x–5x` 与双击复位，圆角 `8pt`）。
    - `pdf`：原生 `PDFKit.PDFView`（自动适应宽度、连续垂直滚动、支持双指缩放与原生选字）。
    - `unsupported` / `!previewable`：居中 `doc.questionmark` `32pt` `tokens.ink3` + `暂不支持在线预览此文件`（14pt/500 `tokens.ink`）+ `MochyButtonStyle(.primary, size: .sm)`「下载文件」。
  - **分片加载尾条**（当 `hasMore || isTruncated || (isLoading && !text.isEmpty)`）：内边距 `16pt × 6pt`，左侧 `{loadedBytes} / {totalBytes}`（`metaMono` `tokens.ink3`），右侧若 `isTruncated`（≥ 2MB）显示 `已达预览上限`，否则显示 `MochyButtonStyle(.quiet, size: .sm)`「加载更多」/「加载中…」。
  - **底栏**（内边距 `16pt 4pt 8pt 16pt` + 底部安全区）：左侧可点路径（`metaMono` `tokens.ink3`，点击复制后 `1.5s` 显示 `checkmark` + `已复制路径`）；右侧（当从聊天打开时）`在文件空间中打开` / `在环境中打开`（`MochyFont.meta` `tokens.accentInk`）。
- **API 与 Store 绑定**：
  - 三源内容端点：
    - `cloud-space`：先查 `GET /api/cloud-space/files/{id}/download-url`（缓存 `expiresAt - 30s`），`mode == "direct"` 且合法 URL 时直连带 `Range: bytes={start}-{end}`；失败自动失效缓存并回退 `GET /api/cloud-space/files/{id}/content`。
    - `container`：`GET /api/environments/{containerId}/files/content?path={path}`（下载附加 `&download=1`）。
    - `attachment`：`GET /api/branches/{branchId}/attachments/content?ref={ref}`（PDF 附加 `&inline=1`）。
  - 文本分片常量：`TEXT_CHUNK_BYTES = 256 KB`、`MAX_TEXT_BYTES = 2 MB`、`MAX_BINARY_PREVIEW_BYTES = 50 MB`（容器二进制超 50MB 报 `preview_too_large`）。
  - 文本编码探测：UTF-8（允许尾部残缺多字节）优先，回退 UTF-16/GB18030，解码失败报 `unsupported_text_encoding`。
- **完整状态矩阵**：
  - `loading`：无内容时居中 `20pt` `ProgressView`；追加分片时尾条按钮显示「加载中…」。
  - `empty`：0 字节文本文件正常显示空画布（编码标注 `UTF-8`），不报错。
  - `default`：按 `previewKind` 渲染对应视图。
  - `active`：开启 `wrapText` 时换行按钮呈现 `tokens.accentFill1` + `tokens.accentInk`。
  - `busy`：下载中按钮禁用并显示微型 `ProgressView`；切换文件时 `requestVersion += 1` 中止旧请求。
  - `error`：居中 `exclamationmark.circle` `28pt` `tokens.dangerInk` + `无法预览` + 服务端错误文案 + 「重试」按钮；下载错条显示在顶栏下方 `tokens.dangerSoft` 横条。
  - `disabled`：加载更多进行中禁用该按钮。
  - `light-clear` / `light-classic` / `dark`：代码行号与正文在深浅模式下均满足 ≥4.5:1 对比度；PDF 背景贴合 `tokens.canvas`。
  - `reducedMotion`：切文件跳过 `opacity 0.45 -> 1` 过渡动画。
  - `reducedTransparency`：检查器与操作条采用 `tokens.plateSolid`。
- **手势、动画与触感**：
  - 切换文件 `180ms` `MochyMotion.fade` 轻柔淡入；图片支持捏合缩放与双击还原。
  - 切换换行/复制/下载触发 `tactile.branchSwitchTick()` 或 `tactile.modeToggle()`。

---

## 2. 环境（Environments）、已配对电脑、终端与预览入口

> **实现状态**：本节功能已全部在 `ios/` 落地并接入对应 Store 与原生交互。

---

### - [x] ENV-01：环境主列表与三段式状态聚合（`EnvironmentsMasterList` + `EnvironmentMasterRow`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/environments/EnvironmentsMasterList.vue`、`web/src/components/environments/EnvironmentMasterRow.vue`、`web/src/components/environments/envDisplay.ts`
- **分类**：`WEB-PIXEL-PARITY`（三分组顺序、默认选中策略、状态灯与倒计时文案完全对齐 Web）
- **布局与视觉规范**：
  - 容器：`Compact` 档位 `MochyWindowCanvas()` + `MochyPageHeader("环境")`（`52pt` 高，右侧可放刷新按钮）；`Regular` 档位（`adaptiveMetrics.isRegularShell`）由主列顶部 Scheme A `44pt` 分段导航胶囊展示 `"环境"`，省略冗余的 `MochyPageHeader("环境")`（刷新按钮保留在首分组顶行右侧）。
  - 列表：`ScrollView` + `VStack(alignment: .leading, spacing: 20)`，水平内边距 `8pt`，底部安全区避让。
  - **分组 1：我的电脑**（仅当 `computers.count > 0` 时显示；顺序：`host` 置顶，后跟其余已配对电脑，按 id 去重）：
    - 分组标题 `我的电脑`（`MochyFont.caption` 12pt `tokens.ink3`，`padding(.horizontal, 10)`，`padding(.bottom, 6)`）。
    - `EnvironmentMasterRow`：最小高 `44pt`，内边距 `10pt × 8pt`，圆角 `6pt`，左侧 `20×20pt` 图标 `laptopcomputer`（`18pt` `tokens.ink3`），右侧双行：首行名称（`name || hostname`，`MochyFont.body` 14pt `tokens.ink`）+ 可选徽章（本机→`MochyBadgeView("本机", tone: .neutral)`；非本机且为默认→`MochyBadgeView("默认", tone: .neutral)`）；次行 `StatusLampView(kind: online ? .ok : .idle, size: 6)` + `DeviceOsTagView(os:arch:)`。
    - 组末行（`canPair == true`）：`+ 添加设备`（高 `44pt`，`plus` `15pt` + `添加设备` `MochyFont.captionMedium` `tokens.accentInk`）。
  - **分组 2：虚拟环境**（当 `capabilities.sandboxes.count > 0 || workspaces.count > 0` 显示）：
    - 分组标题 `虚拟环境`。
    - **0-VM 空邀请卡**：当 `workspaces.isEmpty` 时渲染虚线圆角按钮（圆角 `6pt`，`1pt` 虚线描边 `tokens.lineStrong`，最小高 `44pt`，内边距 `10pt`），左侧 `20×20pt` `plus`（`tokens.accentInk`）+ `新建工作区`（`MochyFont.bodyMedium` `tokens.ink`）。
    - **已有常驻工作区列表**：每行图标 `server.rack`（`18pt`），名称 `environmentDisplayName(env)`（无名且默认显示 `工作区`，否则 `工作区 · {id前6位}`），仅当 `workspaces.count > 1 && env.is_default` 显示 `默认` 芯片；次行 `StatusLampView` + `environmentStatus(env, nowMs).text`（规则：运行中有 `active_holds` → `.running` 蓝灯呼吸 + 占用原因如 `对话运行中、终端会话`；运行中空闲 → `.ok` 绿灯 + `运行中 · Xm 后休眠`；休眠 → `.warn` 琥珀灯 + `已休眠`）。
  - **分组 3：临时环境 (N)**（仅 `ephemerals.count > 0` 显示，默认折叠）：
    - 顶部 `1pt` 渐隐细线（`left: 8pt, right: 8pt`）。
    - 折叠头按钮：最小高 `44pt`，`chevron.right`（`14pt`，展开旋转 `90°`）+ `临时环境 ({N})`（`MochyFont.caption` `tokens.ink3`）。
    - 展开子行：名称 `临时沙箱 · {source_title}`，休眠时副文案追加 ` · Xm 后清理` / ` · 即将清理`。若当前选中 ID 属于临时环境则自动展开。
  - **底部固定添加入口**：当 `computers.isEmpty && canPair` 时，在列表底部以 `tokens.line` 顶线固定展示 `+ 添加设备` 按钮。
- **API 与 Store 绑定**：
  - 依赖能力探测：`GET /api/capabilities` 确认 `machinesEnabled`、`sandboxes`、`sandboxTiers`、`sandboxProfiles`、`previewMode`。
  - 并发加载：`GET /api/machines`、`GET /api/machines/host`、`GET /api/environment/default`、`GET /api/environments`。
  - 定时器：视图可见期间每 `15s` 刷新 `GET /api/environments`；每 `30s` 刷新 `nowMs` 重算休眠/清理倒计时。
  - 新建 `EnvironmentsStore`（合并管理 `containers`、按 `lifecycle` 切分 `persistentWorkspaces` 与 `ephemeralSandboxes`、`busyOps`、`envErrors`、`previewsByEnv`）。
- **完整状态矩阵**：
  - `loading`：首次加载且无任何电脑与工作区时居中 `18pt` `ProgressView`。
  - `empty`：无电脑且无沙箱支持时仅展示空提示或底部「添加设备」。
  - `default`：列表按三段平铺。
  - `active`：当前选中项（`Regular` 档位分栏）背景 `tokens.fill2` + `elev0`；默认选中优先级：`workspaces[0] -> host -> machines[0] -> VIRTUAL_EMPTY_ID -> ephemerals[0]`。
  - `busy`：后台 15s 轮询静默刷新，不触发全屏转圈。
  - `error`：列表拉取错误以 `tokens.dangerSoft` 横条展示并允许下拉重试。
  - `disabled`：`pairing == false` 时隐藏所有「添加设备」入口。
  - `light-clear` / `light-classic` / `dark`：严格使用 `StatusLampView` 广色域 P3 指示灯与 `tokens` 令牌。
  - `reducedMotion`：临时环境折叠与运行中蓝灯呼吸均遵循 `reduceMotion`（静态 `0.6` 光晕、无滑动）。
  - `reducedTransparency`：画布纯色 `tokens.canvas`。
- **手势、动画与触感**：
  - 点击行推入 `EnvironmentDetailView` + `tactile.branchSwitchTick()`；展开/收起「临时环境」以 `MochyMotion.layout` 动画 + `tactile.branchSwitchTick()`；支持 `.refreshable` 下拉刷新。

---

### - [x] ENV-02：三步配对电脑弹窗（`PairDeviceModal` — `ABCD-EFGH` 与 Deep Link）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/environments/PairDeviceModal.vue`、`web/src/features/machines/api/machineApi.ts`
- **分类**：`WEB-PIXEL-PARITY`（三步流程、8 位码自动连字符格式化、主机指纹核对与 3s×60 次轮询完全对齐 Web）
- **布局与视觉规范**：
  - 容器：`MochyWorkspacePlate(cornerRadius: 20)` 弹窗/Sheet，内边距 `20pt`，顶部标题 `添加设备`（`MochyFont.heading`）+ 右上 `44×44pt` 关闭按钮（`xmark` `16pt`）。
  - **Step 1（`code` — 安装命令 + 手动配对码）**：
    - 说明：`在要添加的电脑上打开{PowerShell|终端}运行：`（`MochyFont.caption` `tokens.ink2`）。
    - 命令块：圆角 `8pt` `tokens.fill1`，左侧可横滚等宽命令（`MochyFont.codeSmall` `tokens.ink`）：
      - macOS/Linux：`curl -fsSL {dl}/install.sh | sh -s -- --server {server} --download-url {dl}`
      - Windows：`& ([scriptblock]::Create((irm {dl}/install.ps1))) -Server {server} -DownloadUrl {dl}`
      - 右侧 `44×44pt` 复制按钮（`doc.on.doc`，复制后 `2s` 显示 `checkmark` `tokens.okInk`）。
    - 底部切换行：`运行后自动打开浏览器确认页，已安装则直接运行 mochy。` + 右侧链接按钮 `Windows` / `macOS / Linux`（`tokens.accentInk`）。
    - 配对码表单：标签 `浏览器没有打开？在下方输入终端显示的配对码：`，`MochySurfaceInputWell` 输入框（占位 `XXXX-XXXX`，等宽大写 `tracking(1.5)`，禁用自动纠错，上限 `12` 字，自动剥离非字母数字并在满 8 位时规范化为 `ABCD-EFGH`）+ 右侧 `MochyButtonStyle(.primary)`「下一步」。
  - **Step 2（`preview` — 核对设备信息与命名）**：
    - 提示：`核对与终端一致后确认添加。`；若经 `?pair=` 链接进入，额外醒目提示 `仅在你刚刚于该电脑运行了 mochy 时确认。确认后，挂载该设备的会话可在此电脑执行命令。`；若服务端无沙箱且为首台设备，追加提示 `当前服务端无沙箱，Agent 将默认在这台电脑上执行命令。`
    - 信息卡片（圆角 `8pt` `tokens.fill1`，内边距 `12pt`，双列 `Grid`）：`主机名`（等宽）、`系统架构`（`macOS (arm64)` 等）、`设备指纹`（等宽折行）。
    - 命名表单：标签 `设备名称（可选）` + `MochySurfaceInputWell`（占位为 `hostname`，上限 `64` 字）。
    - 按钮组：`上一步`（`.quiet`）+ `确认添加`（`.primary`）。
  - **Step 3（`waiting` — 等待 CLI 确认并轮询）**：
    - 左侧 `18pt` `ProgressView().tint(tokens.accentInk)` + 右侧文案：链接进入为 `正在连接…` / `连接后设备会自动出现在列表中。`；手动配对码为 `请在电脑终端输入 y 确认配对` / `确认后设备会自动出现在列表中。`
  - 底部错误条：`store.pairError` 以 `MochyFont.caption` `tokens.dangerInk` 展示。
- **API 与 Store 绑定**：
  - `GET /api/machines/install` → `{ download_url }`。
  - `GET /api/machines/pair/{ABCD-EFGH}` 或 `GET /api/machines/pair?token={token}` → `PairPreview { hostname, os, arch, fingerprint }`。
  - `POST /api/machines/pair/confirm` `{ code?, token?, name }` → `PairConfirmResponse`。
  - 轮询：`PAIR_POLL_MS = 3000ms`，最多 `PAIR_POLL_MAX = 60` 次调用 `GET /api/machines`，一旦检测到不在 `knownIds` 中的新设备立即停止轮询、刷新 `GET /api/environment/default`、关闭弹窗并选中新设备。
  - 关闭弹窗递增 `openGeneration` 立即中止所有在途请求与轮询，清除内存 `pendingPairToken`。
- **完整状态矩阵**：
  - `loading`：安装地址拉取中显示 `14pt` `ProgressView` + `读取安装命令…`；`waiting` 步显示旋转指示器。
  - `empty`：配对码为空时「下一步」禁用。
  - `default`：停在 `code` 步（或带有效 `initialToken` 直接进入 `preview` 步）。
  - `active`：聚焦配对码/名称输入框显示 `1.5pt` `tokens.mark` 边框。
  - `busy`：调用预览或确认接口期间按钮显示 `ProgressView` 并禁用。
  - `error`：读取安装命令失败保留手动输入配对码可用；配对码过期/错误展示服务端错误文案。
  - `disabled`：`pairing == false` 时自动重置并关闭弹窗。
  - `light-clear` / `light-classic` / `dark` / `reducedMotion` / `reducedTransparency`：遵循 `MochyWorkspacePlate` 规范，步骤切换使用 `MochyMotion.layout`（`reduceMotion` 下无高度弹簧仅淡切）。
- **手势、动画与触感**：
  - 复制安装命令触发 `tactile.branchSwitchTick()`；步骤切换 `MochyMotion.layout` + `tactile.modeToggle()`；新设备配对成功出现触发 `tactile.runEnded(succeeded: true)`。

---

### - [x] ENV-03：环境详情框架、0-VM 引导态与电脑详情头部（`EnvironmentDetailView` + `ComputerDetailSection`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/environments/EnvironmentDetailView.vue`、`web/src/components/environments/ComputerDetailSection.vue`
- **分类**：`WEB-PIXEL-PARITY`（三类目标统一详情壳、电脑头部信息与 `文件 | 终端 | 预览入口` 分段切换一致）
- **布局与视觉规范**：
  - 容器：`Compact` 档位（`!regular || width < 560pt || height < 480pt`）全屏直铺 `MochyWindowCanvas()`（含顶部安全区 `max(16pt, safeTop)`）；`Regular` 档位（`regular && width >= 560pt && height >= 480pt`）左侧环境主列顶部承接 Scheme A `44pt` 分段导航胶囊并支持按标签页独立折叠（经 `⌘⇧S` 与胶囊开关切换；主列折叠时由详情顶栏左上内联呈现 `~84×44pt` 折叠导航胶囊），右侧采用 `RoundedRectangle(cornerRadius: 20, style: .continuous)` 与对称 `8pt` 外壳边距的 `MochyWorkspacePlate`（经 `mochyRegularBottomSafeInset` 从容器底部安全区扣除该 `8pt` 外边距并在内部滚动内容与页脚预留剩余安全区）；在 `Regular Expanded` 且避让铰链后的实测详情板宽 `>= 760pt` 时，环境文件预览（`FilePreview`）在 `20pt` 详情玻璃主板右侧以 `.inspector-sheet--inset` 二层同心抬起卡片停靠（`12pt` 圆角、`top/trailing/bottom = 8pt, leading = 4pt`、`tokens.inspectorSheet`、`elev0`、无竖向分割线，托管预览透明背板 + 右上 `✕` 关闭），`< 760pt` 时退回全屏/抽屉覆层。
  - **0-VM 空引导态**（`target.kind == .virtualEmpty`）：
    - 左上角返回按钮（`44×44pt` `chevron.left`）。
    - 居中卡片：最大宽 `360pt`，圆角 `12pt`，`tokens.fill1` 底，内边距 `28pt × 32pt`，`VStack(spacing: 16)`：图标容器 `48×48pt` 圆角 `12pt` `tokens.accentFill1` + `server.rack` `22pt` `tokens.accentInk`；标题 `还没有工作区`（`MochyFont.pageTitle`）；主按钮 `MochyButtonStyle(.primary, size: .lg)` `plus` + `创建工作区`（仅 `sandboxesEnabled` 显示）；失败报错红字。
  - **电脑详情头部（`ComputerDetailSection`）**：
    - 内边距 `horizontal: 16pt, bottom: 14pt`。
    - 左侧：返回钮 + 标题行（`machine.name || hostname` `MochyFont.pageTitle` + 若 `isHost` 显示 `本机` 芯片 + `DeviceOsTagView` + `StatusLampView` + `在线/离线` + 若 `!isHost && isDefault` 显示 `MochyBadgeView("默认电脑", tone: .accent)`）；次行（非空时）`{hostname} · {最后在线 X 分钟前}`（`MochyFont.caption` `tokens.ink2`）。
    - 右侧（仅 `!isHost` 显示）：`44×44pt` `ellipsis` 按钮（`tokens.fill1` 底，圆角 `6pt`），弹出菜单含：`设为默认电脑`（非默认时显示）、`重命名`（`pencil`）、`断开并解绑`（`trash`，`.destructive`）。
  - **视图分段栏**：内边距 `horizontal: 16pt, bottom: 10pt`，左对齐紧凑 `PillToggleView`：`文件`、`终端`；当 `!isComputer || activeEnv?.machine_preview == true` 时追加第 3 项 `预览入口`（有未过期预览时为 `预览入口 ({N})`）。
  - **电脑离线占位**：当 `isComputer && !isRunning` 时，分段下方居中展示 `电脑已离线，连接后可使用文件和终端。`（`MochyFont.body` `tokens.ink2`）。
- **API 与 Store 绑定**：
  - 一键创建首个工作区：`POST /api/environments` `{ confirm_additional_persistent: false }`。
  - 设为默认电脑：`PUT /api/environment/default` `{ machine_id }`。
  - 电脑重命名：`PATCH /api/machines/{id}` `{ name }`；解绑：`DELETE /api/machines/{id}`。
  - 记住每个 `envId` 上次选中的 `WorkTab`（`files`/`terminal`/`previews`）。
- **完整状态矩阵**：
  - `loading`：电脑已选但 `activeEnv` 尚未返回时居中显示 `正在获取设备状态…`。
  - `empty`：无目标或 0-VM 时显示一键创建卡片。
  - `default`：头部 + `PillToggleView` + 对应 Tab 内容。
  - `active`：当前 Tab 滑块落在 `tokens.raisedSolid` + `elev0`。
  - `busy`：创建工作区时主按钮旋转并禁用；环境操作进行中传递 `busy` 至子 Tab。
  - `error`：顶部操作报错以 `tokens.dangerSoft` 横条（`horizontal: 16pt`, `cornerRadius: 8`）展示。
  - `disabled`：本机隐藏操作菜单。
  - `light-clear` / `light-classic` / `dark` / `reducedMotion` / `reducedTransparency`：遵循全局令牌规范。
- **手势、动画与触感**：
  - 切换 `PillToggleView` 触发 `MochyMotion.layout` + `tactile.branchSwitchTick()`；创建首个工作区成功触发 `tactile.runEnded(succeeded: true)`。

---

### - [x] ENV-04：工作区与临时沙箱顶栏及溢出菜单（`WorkspaceHeaderBar`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/environments/WorkspaceHeaderBar.vue`、`web/src/features/container-inspector/api/containerApi.ts`
- **分类**：`WEB-PIXEL-PARITY`（常驻与临时环境的差异化主操作与 `409 world_busy` 保护必须完全一致）
- **布局与视觉规范**：
  - 内边距 `horizontal: 16pt, bottom: 12pt`，左侧返回钮 + 名称行（`MochyFont.pageTitle` + 可选 `默认` 芯片 / `临时环境` 芯片 + `StatusLampView` + 状态文案）；次行规格摘要（如 `2 核 CPU · 4 GiB 内存`，`MochyFont.caption` `tokens.ink2`）。
  - **临时环境右侧操作**：
    - 若 `sourceBranchId` 非空：`MochyButtonStyle(.quiet)` 按钮 `bubble.left`（手机紧凑仅图标或短文案 `所属对话`，`accessibilityLabel("回到所属对话")`），点击调用 `container.openBranch(sourceBranchId)`。
    - 销毁按钮：`MochyButtonStyle(.danger)` `trash` + `立刻销毁`。
  - **常驻工作区右侧操作**：
    - 主操作按钮：`MochyButtonStyle(.primary)`，运行中显示 `moon` + `休眠`，休眠态显示 `play.fill` + `唤醒`，`busy` 时替换图标为 `ProgressView`。
    - 溢出按钮：`44×44pt` `ellipsis`（`tokens.fill1`，圆角 `6pt`），菜单项严格顺序：
      1. `重命名`（`pencil`）
      2. `配置与规格…`（`slider.horizontal.3`，仅当存在多档 `available_tiers` 或多 `sandboxProfiles` 时显示）
      3. `启动脚本设置…`（`terminal`）
      4. `新建另一个工作区…`（`plus`）
      5. 分割线 + `销毁环境…`（`trash`，`.destructive`）
- **API 与 Store 绑定**：
  - 休眠：`POST /api/environments/{id}/sleep`；唤醒：`POST /api/environments/{id}/wake`。
  - `409 world_busy` 解析：提取 `{ error: "world_busy", message, active_holds: string[] }`，格式化占用原因（`run`→`对话运行中`、`bg_exec`→`后台命令`、`monitor_stream`→`流式监控`、`monitor_clock`→`定时监控`、`terminal`→`终端会话`、`preview_ws`→`预览连接`、`io`→`文件/网络传输`）显示在详情页错误条中，不改变本地状态。
- **完整状态矩阵**：
  - `loading` / `busy`：休眠/唤醒请求中禁用主按钮与销毁按钮并展示旋转指示器。
  - `empty`：无规格字段时不渲染次行，不留多余空隙。
  - `default`：休眠态主按钮为「唤醒」，运行态为「休眠」。
  - `active`：存在 `active_holds` 时蓝灯呼吸并列出活跃占用项。
  - `error`：`409 world_busy` 或其他失败原因展示于顶栏下方 `tokens.dangerSoft` 横条。
  - `disabled`：`busy` 期间禁用生命周期切换按钮。
  - `light-clear` / `light-classic` / `dark` / `reducedMotion` / `reducedTransparency`：遵循 `MochyButtonStyle` 与 `StatusLampView` 令牌。
- **手势、动画与触感**：
  - 点击休眠/唤醒触发 `tactile.modeToggle()`，操作完成触发 `tactile.runEnded(succeeded:)`。

---

### - [x] ENV-05：环境文件浏览标签页（`EnvironmentFilesTab`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/environments/EnvironmentFilesTab.vue`、`web/src/features/container-inspector/api/containerApi.ts`
- **分类**：`IOS-NATIVE-R1`（复用 `FilePreviewPane` 预览与系统 `UIDocumentPicker` 单文件上传，其余视觉与游标分页 1:1 对齐 Web）
- **布局与视觉规范**：
  - **休眠态**（`!isRunning`）：居中 `44×44pt` 圆角 `12pt` `tokens.fill1` 图标盒（`moon` `20pt` `tokens.ink2`）+ `环境已休眠`（14pt/500 `tokens.ink`）+ `MochyButtonStyle(.primary)` `play.fill` + `唤醒并浏览文件`。
  - **运行态工具栏**（高 `40pt`）：
    - 左侧横向面包屑：根 `/` + 各级路径按钮 + `复制当前路径` 图标钮（`doc.on.doc`，复制后 `1.8s` 显示 `checkmark` `tokens.okInk`）。
    - 右侧：筛选输入框（展开或宽屏 `128pt` 宽，`筛选文件…`）+ `上传` 按钮（高 `40pt` `tokens.fill1` 圆角 `6pt`）+ `刷新` 按钮（`40×40pt` `arrow.clockwise`，加载中旋转）。
  - 上传中横条（`tokens.fill1` 圆角 `8pt`）：`ProgressView` + `正在上传 {fileName}…`；错条 `tokens.dangerSoft`。
  - 列表行：与 `CS-03` 相同列宽与响应规则；每行上下文菜单 3 项：`打开目录`/`预览`、`复制路径`、`下载`（仅文件）。
  - 列表底部：若 `next_cursor` 非空显示 `MochyButtonStyle(.quiet, size: .sm)`「加载更多」；若 `truncated == true` 且无游标显示 `列表已截断`；底栏计数 `共 {n} 项` / `匹配 {n} 项`。
- **API 与 Store 绑定**：
  - 目录列表：`GET /api/environments/{targetId}/files?path={dir}&limit=100&cursor={cursor?}` → `ContainerFileListResponse { current_path, parent_path, entries, next_cursor, truncated }`；初始目录 `envRootPath(env)`（配对电脑取 `work_dir` 或 `/`；临时沙箱默认 `/tmp/work`；常驻工作区默认 `/workspace`）。
  - 单文件上传：`POST /api/environments/{targetId}/files`（`multipart/form-data` 字段 `file`，超时 `120s`），上传后重刷当前目录。
  - 文件预览与下载：委托 `CS-06`（`source: .container`, `containerId: targetId`）。
- **完整状态矩阵**：
  - `loading`：目录首次加载居中 `20pt` `ProgressView`；分页追加时「加载更多」显示「加载中…」。
  - `empty`：居中 `folder` `24pt` + `当前目录为空`（或 `没有匹配的文件`）。
  - `default`：目录优先、按 `zh-CN` 排序显示。
  - `active`：正在预览的文件行高亮 `tokens.fill2` + `elev0`。
  - `busy`：上传或唤醒期间禁用重复提交。
  - `error`：列表或上传错误展示 `tokens.dangerSoft` 横条。
  - `disabled`：环境切换或休眠瞬间立即清空旧目录并关闭预览。
  - `light-clear` / `light-classic` / `dark` / `reducedMotion` / `reducedTransparency`：遵循全局设计令牌。
- **手势、动画与触感**：
  - 点选目录/文件触发 `tactile.branchSwitchTick()`；支持 `.refreshable` 下拉刷新与行长按菜单 `tactile.contextMenuLift()`。

---

### - [x] ENV-06：环境交互式终端与聊天内终端面板（`EnvironmentTerminalTab` + `ContainerTerminalPane`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/environments/EnvironmentTerminalTab.vue`、`web/src/components/container-terminal/ContainerTerminalPane.vue`、`web/src/components/container-terminal/ContainerTerminalView.vue`、`web/src/features/container-terminal/api/terminalApi.ts`
- **分类**：`IOS-NATIVE-R1`（桌面使用 `xterm.js`，iOS 采用纯 Swift 原生 ANSI 终端渲染器 `EnvironmentTerminalTabView` + `TerminalANSIParser` 与 `TerminalSessionRegistry` 保活会话周期，并配备终端快捷辅助键栏 `Esc / Tab / Ctrl+C / Ctrl+D / ↑ / ↓ / ← / → / 粘贴` 与键盘工具栏，WebSocket 协议帧 100% 对齐）
- **布局与视觉规范**：
  - **休眠态**（`!isRunning`）：居中 `44×44pt` `moon` 图标盒 + `{displayName}当前已休眠`；常驻工作区附 `唤醒后即可连接交互终端。` + `立即唤醒并连接终端` 主按钮；临时沙箱附 `回到所属对话` 按钮。
  - **运行态终端深色凹井（`EnvironmentTerminalTabView`）**：
    - 外边距：`padding(top: 4, leading: 12, bottom: max(12, safeBottom), trailing: 12)`。
    - 凹井容器：圆角 `12pt`（`.continuous`），背景深炭黑 `tokens.terminal`（OKLCH 约 `#0f1117`），无边框，内阴影 `inset 0 1 2 black 0.28`。
    - **顶栏（高 `38pt`，内边距 `16pt 12pt`，底缘 `1pt` 白色 `0.08` 渐隐细线）**：左侧 `StatusLampView`（connecting→`.warn`、ready→`.ok`、exited→`.idle`、error/disconnected→`.error`）+ `shell`（`metaMono` 白 44%）+ `{promptPath}`（`metaMono` 白 84% 单行省略）；右侧 `44×36pt` 重连按钮（`arrow.clockwise` `14pt` 白 60%）。
    - **错条**：`errorText` 以 `tokens.dangerSoft` + `tokens.dangerInk` 贴在顶栏下方并附内联「重试」按钮。
    - **原生 ANSI 终端画布（`TerminalANSIParser` + `LazyVStack` `AttributedString` 行渲染）**：纯 Swift 增量解析器将下发字节流（含跨分片 UTF-8 多字节、`\r`、`\u{08}`、`\t` 与标准 16/256/24-bit TrueColor SGR 转义序列）解析为 `TerminalStyledLine` 并在 `tokens.terminal` 深炭底上渲染，使用等宽字体 `MochyFont.mono` 默认 `13pt`（支持双指捏合缩放 `10–18pt` 与原生 `.textSelection(.enabled)` 及 `.scrollDismissesKeyboard(.interactively)`），有界滚回缓冲上限 `2000` 行，显式剥离危险 OSC `0/2/8/52` 转义序列。
    - **快捷辅助条与底部命令栏（`TerminalAccessoryStripView` + `TerminalPromptInputBarView` + `TerminalKeyboardAccessoryBar`）**：画布下方提供横向快捷条（`Esc`、`Tab`、`Ctrl+C`、`Ctrl+D`、`↑`、`↓`、`←`、`→`、`粘贴`）及 `❯` 命令行输入栏与右侧 `{statusMeta}`（`UTF-8 · connected` / `UTF-8 · exit 0`）；拉起系统键盘时于 `.toolbar(placement: .keyboard)` 呈现对应 `TerminalKeyboardAccessoryBar` 与「完成」收键按钮。
  - **聊天内终端面板（`ContainerTerminalPane`）**：作为聊天页 Sheet 弹出时，顶栏 `48pt` 展示 `terminal` 图标盒 + 标题 + 连接状态灯 + 重试/关闭钮；当存在 >1 个聊天终端 Tab 时展示 `40pt` 可横滚 Tab 条（每 Tab 宽 `112–176pt` 含状态灯、等宽标签与关闭钮）。
- **WebSocket 协议与 `TerminalSessionRegistry` 保活生命周期**：
  - 预检：`GET /api/environments/{containerId}` 校验 `state == "running"`。
  - 建立连接：`URLSessionWebSocketTask` 连接 `wss://{origin}/api/environments/{containerId}/terminal?cols={cols}&rows={rows}`（`cols` 夹紧 `[2, 500]`，`rows` 夹紧 `[1, 300]`），携带认证 Header 与子协议 `Sec-WebSocket-Protocol: terminal.v1`。
  - **上行帧**：用户输入 UTF-8 字节以 **Binary Frame** 发送（单块上限 `64 KB`）；窗口尺寸变更以 **Text Frame** 发送 JSON `{"type":"resize","cols":80,"rows":24}`（尺寸变化防抖 `40ms`）。
  - **下行帧**：Binary Frame 直接写入 `TerminalSessionController` 输出缓冲流并喂入 `TerminalANSIParser`；Text Frame 解析 JSON `TerminalServerEvent`：`{"type":"ready"}` → 置 `ready` 并立即发一次 `resize`；`{"type":"exit","exitCode":N}` → 置 `exited` 并输出 `[Process exited with code N]`；`{"type":"error","message":"..."}` → 置 `error` 显示提示。
  - **保活与释放规则（`TerminalSessionRegistry`）**：活跃的 `TerminalSessionController` 与连接/预检 `Task` 由组合根持有的 `TerminalSessionRegistry` 统一托管（经 SwiftUI `@Environment` 注入），**在切换主标签页、切换环境子页签、`Compact ↔ Regular` 布局切档重挂以及 Compact 档返回环境列表页期间均保持存活不中断**——再次进入同一运行中环境且认证作用域 `(server.id, user.sub)` 不变时，直接复用已有活跃会话、回放缓冲输出（`makeOutputStream(replayBuffered: true)`，仅在原先处于跟随最新输出态时滚底）并在网格尺寸变化时补发 `resize`；**仅在**显式点击重连（`forceReconnect`）、切换到其他环境、目标容器休眠/停止、环境销毁/电脑解绑，或退出登录/切换服务器与账号作用域变更（由 `watchScope` 观测）时，以 Close Code `1000` 关闭 WebSocket 并释放会话。
- **完整状态矩阵**：
  - `loading` / `connecting`：顶栏琥珀灯 + 画布居中 `ProgressView` + `连接终端…`，底栏 `UTF-8 · connecting`。
  - `empty`：休眠态显示唤醒引导。
  - `default` / `active`（`ready`）：顶栏绿灯，`UTF-8 · connected`，光标闪烁，可键盘输入与滚屏。
  - `busy`：唤醒期间主按钮旋转禁用。
  - `error` / `disconnected`：红灯 + 错误横条（如 `连接已断开，点击重连启动新终端`），点击右上刷新按钮发起新 `generation` 重连。
  - `disabled`：进程退出（`exited`）后灰灯提示退出码，需点重连开启新 shell。
  - `light-clear` / `light-classic` / `dark`：终端凹井在浅色与深色主题下**始终保持深炭底色**（与 Web `--terminal` 一致），浅色主题下与外层画布形成清晰层次。
  - `reducedMotion`：关闭光标闪烁与呼吸灯动画。
  - `reducedTransparency`：键盘辅助条采用不透明 `tokens.plateSolid`。
- **手势、动画与触感**：
  - 单击终端或底栏拉起键盘；双指捏合缩放字号；点击快捷辅助键触发 `tactile.branchSwitchTick()`；连接成功/异常断开触发 `tactile.runEnded(succeeded:)`。

---

### - [x] ENV-07：环境端口预览入口标签页（`EnvironmentPreviewsTab`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/environments/EnvironmentPreviewsTab.vue`、`web/src/features/container-inspector/api/containerApi.ts`
- **分类**：`IOS-NATIVE-R1`（签发 `open-ticket` 后通过 `SFSafariViewController` 在应用内安全打开隔离代理 URL，列表卡片与表单对齐 Web）
- **布局与视觉规范**：
  - 容器：`ScrollView` 内边距 `16pt`，顶部右对齐 `+ 暴露端口` 按钮（`MochyButtonStyle(.quiet)`，当 `!previewAvailable` 时禁用）。
  - **折叠新建表单**（`showForm && previewAvailable` 时以 `MochyMotion.layout` 展开）：圆角 `12pt` `tokens.fill1` 卡片，内边距 `16pt`，纵向 3 栏 `MochySurfaceInputWell`：`端口号`（数字键盘 `1–65535`）、`/`（路径，必须 `/` 开头）、`标题（可选）`；底部左侧校验错误（`请输入有效端口（1–65535）` / `路径需以 / 开头`），右侧 `取消`（`.ghost`）+ `创建`（`.primary`）。
  - **预览卡片列表**（间距 `8pt`）：
    - 有效项：圆角 `8pt`、`tokens.fill1` 底、内边距 `16pt × 12pt`；已过期项：透明底 + `1pt` `tokens.line` 描边 + `opacity(0.7)`。
    - 信息区：`StatusLampView(.ok/.idle)` + 标题（`grant.title || "端口 :\(grant.port)"`，`MochyFont.bodyMedium`）+ 端口芯片 `:{port}{path != "/" ? path : ""}`（`metaMono` `MochyBadgeView`）+ 剩余时间（`剩余 X 分钟` / `剩余 X 小时 Y 分` / `已过期` 芯片，每 `30s` 刷新）。
    - 操作组（单行右对齐或自动折行，按钮高 `40pt`）：`打开预览`（`.quiet` + `arrow.up.right`，过期禁用）、`复制`（`.ghost` + `doc.on.doc`，复制成功 `2s` 变 `已复制` `tokens.okInk`，过期隐藏）、`停止`（`.ghostDanger` + `trash`）。
- **API 与 Store 绑定**：
  - 列表：`GET /api/environments/{targetId}/previews`（电脑目标追加 `?target_kind=local_host`）→ `PreviewGrant[]`。
  - 创建：`POST /api/environments/{targetId}/previews` `{ target_kind: "sandbox"|"local_host", port, initial_path, title? }`。
  - 签发打开票据：`POST /api/environments/previews/{previewId}/open-ticket` → `{ url, expires_at }`；打开使用 `SFSafariViewController(url:)`，复制则写入 `UIPasteboard.general.string`。
  - 停止：`DELETE /api/environments/previews/{previewId}`。
- **完整状态矩阵**：
  - `loading`：首次加载居中 `20pt` `ProgressView`。
  - `empty`：居中 `40×40pt` `globe` 图标盒 + `暂无预览入口`（未启用代理时显示 `当前部署未启用预览代理`）。
  - `default`：有效与过期卡片分区清晰。
  - `active`：展开新建表单，`暴露端口` 按钮可二次点击收起。
  - `busy`：创建/签发打开票据/撤销时对应按钮显示 `ProgressView` 并防重复点击。
  - `error`：列表或动作报错显示在卡片上方 `tokens.dangerSoft` 横条。
  - `disabled`：`!previewAvailable` 禁用「暴露端口」；过期项禁用「打开预览」。
  - `light-clear` / `light-classic` / `dark` / `reducedMotion` / `reducedTransparency`：遵循 `MochyButtonStyle` 与全局令牌。
- **手势、动画与触感**：
  - 表单展开收起 `MochyMotion.layout` + `tactile.modeToggle()`；复制/打开触发 `tactile.branchSwitchTick()`；停止触发 `tactile.swipeThresholdSnap()`。

---

### - [x] ENV-08：环境管理五类模态框（`EnvironmentModals`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/environments/EnvironmentModals.vue`、`web/src/features/container-inspector/api/containerApi.ts`
- **分类**：`WEB-PIXEL-PARITY`（含常驻工作区强制勾选二次确认与规格/启动脚本字段映射）
- **布局与视觉规范**：
  - 统一 `MochyWorkspacePlate(cornerRadius: 20)` 居中模态卡片（最大宽 `360pt`，内边距 `20pt`，间距 `16pt`）。
  - **1. 重命名**：标题 `重命名设备` / `重命名环境`，`MochySurfaceInputWell`（上限 `64` 字），`取消` + `保存`/`保存中…`。
  - **2. 配置与规格 / 启动脚本设置**：
    - `spec` 模式：多档时显示 `规格档位`（`capability_tier` 菜单选择器）、多配置时显示 `资源配置`（`profile`：`default`→`默认规格`、`heavy`→`高性能规格`），加多行等宽输入框 `启动命令（唤醒时执行）`（占位 `例如：~/.mochy/on-start.sh`，3 行高）。
    - `startup` 模式：仅展示 `启动命令（唤醒时执行）`。按钮 `取消` + `应用`。
  - **3. 新建工作区**：标题 `新建工作区`，名称可选输入（占位自动递增 `工作区` / `工作区 2` / `工作区 3`）+ 可选规格档位与资源配置，`取消` + `创建工作区`。
  - **4. 销毁环境确认**：标题 `销毁「{name}」？`；常驻工作区说明 `永久删除此工作区及其磁盘数据，无法恢复。` 并强制展示自定义复选框行（最小高 `44pt`，`18×18pt` 圆角 `4pt` `.ms-check` + `确认永久销毁此工作区`，未勾选禁用主钮）；临时环境说明 `立刻销毁此临时环境及其数据，无法恢复。` 无需勾选。主钮 `MochyButtonStyle(.dangerSolid)`「销毁」/「销毁中…」。
  - **5. 解绑电脑确认**：标题 `解绑「{name}」？`，文案 `解绑后该设备立即断开，需重新配对才能使用。`，主钮 `.dangerSolid`「确认解绑」/「解绑中…」。
- **API 与 Store 绑定**：
  - 重命名：`PATCH /api/machines/{id}` 或 `PATCH /api/environments/{id}` `{ name }`。
  - 升级规格/启动命令：`PATCH /api/environments/{id}/spec` `{ capability_tier?, profile?, startup_cmd }`。
  - 新建额外工作区：`POST /api/environments` `{ name?, capability_tier?, profile?, confirm_additional_persistent: true }`。
  - 销毁：`DELETE /api/environments/{id}?confirm=true`；解绑：`DELETE /api/machines/{id}`；完成后自动切到下一个可用环境。
- **完整状态矩阵**：
  - `loading` / `busy`：提交期间按钮禁用并显示进行中文案，禁止点击背景关闭。
  - `empty`：重命名空串或未勾选常驻销毁复选框时禁用提交钮。
  - `default` / `active`：打开时预填现有值。
  - `error`：失败错误透传至 `EnvironmentDetailView` 顶部错误条并保持弹窗可重试或关闭。
  - `disabled`：提交中或校验不通过时主按钮置灰禁用。
  - `light-clear` / `light-classic` / `dark` / `reducedMotion` / `reducedTransparency`：遵循 `MochyWorkspacePlate` 规则。
- **手势、动画与触感**：
  - 复选框勾选触发 `MochyMotion.pop` 对勾弹出 + `tactile.modeToggle()`；销毁/解绑确认触发 `tactile.swipeThresholdSnap()`。

---

## 3. 设置（Web 全部 9 大分区 + 显式 iOS 专属设置项）

> **实现状态**：本节功能已全部在 `ios/` 落地并接入对应 Store 与原生交互。

---

### - [x] SET-00：设置主从导航框架与公共编辑原语（`SettingsList` + `SettingsPanel` + `SettingsPages` + `SaveBar` + `ConfirmDialog` + `StoreSyncOverlay`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/docs/behavior/settings.md` §1–2、`web/src/components/chat/SettingsList.vue`、`web/src/components/chat/SettingsView.vue`、`web/src/components/chat/SettingsPanel.vue`、`web/src/components/settings/SettingsPages.vue`、`web/src/components/settings/ui/SaveBar.vue`、`web/src/components/settings/ui/ConfirmDialog.vue`、`web/src/components/settings/ui/settings.css`
- **分类**：`WEB-PIXEL-PARITY`（扁平无框分组、即时生效开关 vs 浮动 `SaveBar` 提交文本草稿、离开确认与 `StoreSyncOverlay` 位置规则完全对齐 Web）
- **布局与视觉规范**：
  - **主列表（`SettingsList`）**：`MochyWindowCanvas()` + `MochyPageHeader("设置")` + `ScrollView`（最大内容宽 `672pt` 居中，水平内边距 `12pt`，项间距 `8pt`）。
    - 顶部账户行（见 `SET-01`），后接分区导航行（每行最小高 `52pt`，圆角 `6pt`，内边距 `12pt`，左侧 `20pt` 图标 `tokens.ink3` + 标题 `MochyFont.body` + 右侧可选告警文字 `tokens.warnInk` 如渠道「余额用尽」+ `chevron.right` `16pt` `tokens.ink3`）：
      1. `功能`（`slider.horizontal.3`）
      2. `显示`（`paintpalette`）
      3. `渠道`（`server.rack`，任一官方渠道余额用尽时右侧显示 `余额用尽` `tokens.warnInk`）
      4. `模型`（`shippingbox`）
      5. `Agent`（`AgentSymbolView(size: 20)`）
      6. `网页搜索`（`globe`）
      7. `我的设备`（`desktopcomputer`，同步可由设置进入）
      8. `用量统计`（`chart.bar`，**仅 `user.isAdmin == true` 显示**）
      9. 下方紧接 iOS 专属平铺分组：`已连接服务器`、`触感与声音`、`推送通知`（见 `SET-IOS-01~03`），以及底部版本页脚（见 `SET-IOS-04`）。
  - **底部浮动保存条（`MochySaveBar`）**：
    - 粘性浮于页面底部安全区上方 `16pt`，最大宽 `480pt`，水平外边距 `16pt`，圆角 `16pt`（`radius-xl`），`popoverGlass` 材质 + `mochySpecularRim(.popover)` + `mochyElevation(.elev2)`，内边距 `6pt 6pt 6pt 16pt`。
    - 左侧提示文字（默认 `有未保存的修改` `tokens.ink2`，错误时 `tokens.dangerInk`，单行省略）+ 右侧 `放弃`/`取消`（`.ghost`）+ `保存`/`添加`（`.primary`）。
    - 仅文本/草稿字段改动出现；开关、勾选、拖拽排序立即提交不经过 `SaveBar`。
  - **统一应用内确认弹窗（`MochyConfirmDialog`）**：`MochyWorkspacePlate(cornerRadius: 20)`，最大宽 `360pt`，标题 `MochyFont.heading` + 说明 `MochyFont.body` `tokens.ink2` + 底部按钮组 `取消`（`.quiet`）+ 确认（破坏性 `.dangerSolid`，常规 `.primary`）。未保存离开固定文案：`放弃未保存的修改？`。
  - **同步遮罩（`StoreSyncOverlay`）**：仅覆盖设置详情内容区（`top` 从 `52pt` 标题栏下方起算，永不覆盖聊天页），轻度模糊 + `ProgressView`，防止同步期间编辑被覆盖。
  - **新建行高亮（`justCreated`）**：新建渠道/模型/Agent 回到列表后滚动至视野，行底色以 `tokens.mark.opacity(0.14)` 保持 `600ms` 后在 `900ms` 内淡至透明（总 `1.5s`，仅一次）。
  - **拖拽排序手柄**：行左侧 `36×44pt` 触控区（`line.3.horizontal` / `grip` `14pt` `tokens.ink2` `opacity(0.7)`），支持长按/拖动排序；搜索过滤时隐藏手柄并禁止排序。
- **API 与 Store 绑定**：
  - 路由支持从聊天直达设置：Agent 模式打开当前已保存 Agent 详情页，否则打开当前模型详情页，找不到则打开模型列表。
  - 接入 `/api/activity/stream` 的 `pref-changed` 事件按主题重载服务端偏好；App 回到前台刷新偏好并同步本机时区 `GET/PUT /api/user/time-zone`。
- **完整状态矩阵**：
  - `loading`：同步期间显示 `StoreSyncOverlay`（位于 `52pt` 标题栏之下）。
  - `empty`：各子分区自行渲染空态与 `.ms-action-add` 引导行。
  - `default`：`Compact` 档位（`!regular || width < 560pt || height < 480pt`）单列主从推入；`Regular` 档位（`regular && width >= 560pt && height >= 480pt`）左侧 `SettingsList` 主列顶部由 Scheme A `44pt` 分段导航胶囊承接导航并省略冗余的 `MochyPageHeader("设置")`，支持按标签页独立折叠（`<760pt` 宽 `256pt`、`<1100pt` 宽 `284pt`、`>=1100pt` 宽 `308pt`；`<700pt` 倾向覆层，支持 `⌘⇧S` 与胶囊开关切换；主列折叠时详情顶栏左上内联呈现 `~84×44pt` 折叠导航胶囊）+ 右侧使用 `RoundedRectangle(cornerRadius: 20, style: .continuous)` 与对称 `8pt` 外壳边距的 `MochyWorkspacePlate` 详情主板（经 `mochyRegularBottomSafeInset` 从容器底部安全区扣除该 `8pt` 外边距并在内部滚动内容与页脚预留剩余安全区；结构化设置详情表单在详情板内统一居中限宽 `672pt`；空路由默认展示 `selectedSettingsSection`，折叠/展开切换时无损保留分区与子路由）。
  - `active`：选中分区在左侧高亮 `tokens.fill2` + `elev0`。
  - `busy`：`SaveBar` 提交期间禁用保存按钮并显示状态。
  - `error`：`SaveBar` 左侧红色报错，Store 不吞错且本地保持原样。
  - `disabled`：校验阻塞时 `SaveBar` 主按钮置灰且左侧显示具体阻塞原因。
  - `light-clear` / `light-classic` / `dark`：iPhone 推入页背景用实色 `tokens.canvas` 避免转场透底。
  - `reducedMotion`：取消 `SaveBar` `translateY(16pt) scale(0.96)` 与页面侧滑，改用 `MochyMotion.fade`；`justCreated` 高亮改为 `1.5s` 后一步消失。
  - `reducedTransparency`：`SaveBar` 与 `ConfirmDialog` 退化为 `tokens.raisedSolid` + `1pt` `tokens.lineStrong`。
- **手势、动画与触感**：
  - `SaveBar` 出场 `MochyMotion.pop`，退场 `MochyMotion.fade`；导航推入/右滑返回 `MochyMotion.layout` + `tactile.branchSwitchTick()`；存在未保存修改时拦截返回按钮与边缘手势弹出 `MochyConfirmDialog`。

---

### - [x] SET-01：设置分区 1 — 账户（`account`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/SettingsList.vue`、`web/src/components/chat/SettingsPanel.vue`（`section === 'account'`）、`web/src/shared/api/auth.ts`
- **分类**：`IOS-NATIVE-R1`（复用 `PhotosPicker` 选择头像并转为 JPEG/PNG/WebP/GIF 上传，UI 布局与校验规则完全对齐 Web）
- **布局与视觉规范**：
  - 主列表头部行：`40×40pt` 圆形头像（加载网络图失败回退 `tokens.accentFill1` + 首字母 `16pt/600` `tokens.accentInk`）+ 姓名（`MochyFont.body`）+ 可选 `管理员` 徽章 + 邮箱/服务器副标题（`MochyFont.caption` `tokens.ink2`）+ 右侧 `chevron.right`。
  - 账户详情页：垂直居中布局（顶部内边距 `32pt`，元素间距 `12pt`）：
    - `64×64pt` 可点击圆形头像（边缘 `0.5pt` `tokens.edge`，右下角或覆层半透明相机提示 `camera.fill`，上传中叠加 `20pt` 白色 `ProgressView`）。
    - 上传错字（4s 自动清除）：`仅支持 PNG、JPEG、GIF、WebP 格式` / `文件大小不能超过 5MB` / `上传失败，请重试`（12pt `tokens.dangerInk`）。
    - 用户名（`MochyFont.bodyMedium`）+ 邮箱（`MochyFont.caption` `tokens.ink2`）。
    - `退出登录` 按钮（距上 `16pt`，最大宽 `320pt` 全宽，`MochyButtonStyle(.danger, size: .lg, fullWidth: true)` + `rectangle.portrait.and.arrow.right` `14pt`）+ 底部提示 `退出后将清除本机保存的当前服务器令牌，可随时重新登录。`。
- **API 与 Store 绑定**：
  - 获取身份：`GET /api/auth/userinfo`；头像地址：`GET /api/user/{encode(sub)}/avatar?v={avatarVersion}`。
  - 上传头像：`POST /api/user/avatar`（`multipart/form-data` 字段 `file`，校验 MIME ∈ `{png, jpeg, gif, webp}` 且 `size <= 5MB`），成功后递增 `avatarVersion` 刷新缓存。
  - 退出登录：注销推送设备 `DELETE /api/push/devices/{deviceId}` → 结束 Live Activity → `POST /api/auth/logout`（或清除本地 Keychain Token）。
- **完整状态矩阵**：
  - `loading`：鉴权加载中居中 `24pt` `ProgressView`。
  - `empty`：未登录态显示 `未登录` + `登录` 按钮；单租户未开鉴权显示 `64×64pt` `person` 圆标 + `本地用户` / `多用户认证未启用`。
  - `default` / `active`：显示头像、姓名、邮箱、退出按钮。
  - `busy`：上传头像或登出期间禁用按钮并显示 `ProgressView`。
  - `error`：上传校验或网络失败显示红字 4 秒后自动淡出。
  - `disabled`：本地用户态无点击进入与登出操作。
  - `light-clear` / `light-classic` / `dark` / `reducedMotion` / `reducedTransparency`：遵循全局令牌。
- **手势、动画与触感**：
  - 点击头像弹 `PhotosPicker` + `tactile.modeToggle()`；上传成功触发 `tactile.runEnded(succeeded: true)`；退出登录弹 `MochyConfirmDialog` 后执行。

---

### - [x] SET-02：设置分区 2 — 功能与渠道路由策略（`features` + `FeaturesRoutingPage`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/settings/features/FeaturesPage.vue`、`web/src/components/settings/features/FeaturesRoutingPage.vue`、`web/src/components/settings/{MemoryModelSetting,TitleModelSetting,ImageModelSetting,RoutingPolicySection,RoutingDurationField}.vue`、`web/src/shared/api/preferencesApi.ts`、`web/src/features/provider/api/providerApi.ts`
- **分类**：`WEB-PIXEL-PARITY`（全部开关即时保存、关联模型行禁用时**原地淡化不移除防跳动**、路由时长校验规则完全对齐 Web）
- **布局与视觉规范**：
  - **一级页 `功能`（4 个 `MochySettingsGroup`，组间距 `28pt`）**：
    1. **智能与能力**：
       - `Agent 记忆`：副标题 `跨对话记住你的偏好与重要上下文。` + `MochySwitchView`。
       - `记忆模型`：右侧当前模型名（空值显示 `默认`）+ `chevron.right`，点击弹 `ModelPickerSheet`（首项 `默认（{defaultName}）` 或 `默认（跟随对话模型）`）。当 `memoryEnabled == false` 时**原地保留**、标题与副标题切换为 `tokens.ink3`「开启记忆后可选」且按钮禁用；若所选模型不可发显示 `tokens.warnInk` 警告；若存在 `memoryRetryAt` 显示 `记忆整理暂停中，将于 HH:mm 自动重试`。
       - `会话标题总结`：副标题 `首轮对话自动生成标题，后续随话题演进自动更新。` + `MochySwitchView`。
       - `标题总结模型`：关闭时原地淡化显示 `开启会话标题总结后可选`；开启时弹窗过滤 `outputsText` 模型，首项 `默认（跟随对话模型）`。
       - `默认画图模型`：副标题 `Agent 画图时默认使用的模型；留空则自动选用首个可用模型。`，右侧显示模型名或 `自动`，弹窗过滤 `outputsImage` 模型，首项 `自动`（副文案 `自动选用首个可用的画图模型`）。
    2. **渠道与路由**：
       - 单行入口 `渠道切换与路由策略`，副标题 `失败切换方式、缓存粘性与首字超时默认策略`，右侧值 `{manualChannelSwitch ? "手动切换" : "自动切换"}` + `chevron.right`，点击推入 `FeaturesRoutingPage`。
    3. **本设备**：
       - `系统通知`：复用 iOS APNs 系统通知状态与申请流（见 `SET-IOS-03`），与 Web 浏览器权限模型原生适配。
       - `外部链接`：`PillToggleView`（`应用内打开 (SFSafari)` / `系统 Safari`，对齐 Web `新标签页` / `当前页` 语义）。
    4. **隐私与诊断**：
       - `参与体验改进计划`：副标题 `开启后，将长期保存会话的模型请求、响应和聊天流原文，用于问题分析与体验改进。` + `MochySwitchView`。
  - **二级页 `渠道切换与路由策略`（`FeaturesRoutingPage`）**：
    - **失败切换组**：`渠道切换`（副标题 `请求失败先在当前渠道重试，重试用完后换下一个渠道。`）+ `PillToggleView`（`自动` / `手动`）。
    - `1pt` `tokens.line` 分隔线 + **路由与首字响应策略（`RoutingPolicySection`）**：副标题 `作为全部渠道的默认值，也可在单个渠道详情页单独覆盖。`
      - `缓存粘性窗口`（`stickyTtlSec`，预设芯片 + 自定义秒/分输入 + 「应用」按钮，边界校验 `ROUTING_POLICY_BOUNDS`）。
      - `慢首字响应阈值`（`slowTtftSec`，预设芯片 + 自定义秒输入，0 为关闭）。
      - `慢首字处理方式`：`PillToggleView`（`提示手动切换` / `自动切换`）；当 `slowTtftSec == 0` 或 `manualChannelSwitch == true` 时**原地淡化禁用**并显示原因文案（`已关闭慢首字响应检测，当前不生效。` / `全局「渠道切换」为手动模式，慢首字时仅提示手动切换，不会自动切换。`）。
      - `首字超时红线`（`firstFrameTimeoutSec`，非关闭时须严格大于 `slowTtftSec`，否则红字提示并拒绝提交）。
- **API 与 Store 绑定**：
  - `GET/PUT /api/memory/settings` `{ enabled?, model? }` → `{ enabled, model, default_model, retry_at }`。
  - `GET/PUT /api/model/settings` `{ manual_channel_switch?, default_image_model?, title_summary_enabled?, title_summary_model? }`。
  - `GET/PUT /api/experience/consent` `{ enabled }`。
  - `GET/PUT /api/routing-policy` `{ sticky_ttl_sec?, slow_ttft_sec?, slow_ttft_auto?, first_frame_timeout_sec? }`。
- **完整状态矩阵**：
  - `loading`：首次拉取未确认前禁用开关或显示 `StoreSyncOverlay`，绝不凭空伪造默认值（尤其是体验改进同意开关）。
  - `empty`：目录为空时不显示模型不可用误报。
  - `default` / `active`：开关/分段变更立即发 PUT，服务端确认后更新状态。
  - `busy`：单模型选择器串行防乱序（`saving` 期间置 `aria-busy`/禁用）。
  - `error`：失败不吞错，页底显示 `设置保存失败，请重试` / `路由策略保存失败，请重试`，本地值回退原值。
  - `disabled`：依赖开关关闭时关联子行**原地淡化禁用（veiled）**，通过重叠高度占位保证布局 0 抖动。
  - `light-clear` / `light-classic` / `dark` / `reducedMotion` / `reducedTransparency`：遵循 `MochySettingsGroup`、`MochySwitchView` 与 `PillToggleView` 规范。
- **手势、动画与触感**：
  - 开关/分段切换触发 `tactile.modeToggle()`；进入路由二级页 `MochyMotion.layout` + `tactile.branchSwitchTick()`。

---

### - [x] SET-03：设置分区 3 — 显示（`display` — 3 组 17 项本地偏好）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/docs/behavior/settings.md` §2、`web/src/components/chat/SettingsPanel.vue`（`section === 'display'`）、`web/src/shared/theme/palette.ts`
- **分类**：`WEB-PIXEL-PARITY`（全部 3 组 17 项显示偏好及其默认值、标签文案与单选/开关控件形态与 Web 对齐；宽屏专用项如「会话面板样式」按当前容器宽度生效）
- **布局与视觉规范**：
  - 3 个 `MochySettingsGroup`（组间距 `28pt`，每行最小高 `48pt`，无 hover/点击外框；窄屏 `< 420pt` 下带多段 `PillToggleView` 的行自动纵向堆叠为「标题在上、分段在下，间距 `8pt`」，开关行保持左右同行）：
  - **分组 1：外观**：
    1. `主题`：`PillToggleView`（`sun.max` `浅色` / `moon` `深色` / `desktopcomputer` `跟随系统`）。
    2. `主题色`：9 枚 OKLCH 圆形色点（`violet` 紫、`indigo` 靛蓝、`steel` 钢蓝、`pine` 松绿、`champagne` 香槟金、`rose` 绯红、`berry` 莓红、`iris` 鸢尾、`graphite` 石墨）。每枚触控区 `36×36pt`（Web `32px` 放大适配手指），内部 `20×20pt` 实心圆（色值取当前明暗模式下 `tokens.accent`，内描边 `1pt` `tokens.line`），选中外环 `2pt` `tokens.ink`。
    3. `浅色风格`：`PillToggleView`（`清透` 默认 / `经典`）；切主题色时保留，深色模式外观不变。
    4. `界面阴影`：`MochySwitchView`（关闭时所有 `mochyElevation` 阴影强度归零）。
    5. `移动端样式`：`PillToggleView`（`沉浸` 默认 / `卡片`）。
    6. `会话列表`（副文案 `紧凑模式下，每项仅显示一行`）：`PillToggleView`（`标准` / `紧凑`）。
    7. `子任务会话`（副文案 `由 Agent 启动的会话是否出现在会话列表`）：`PillToggleView`（`显示` / `隐藏`）。
    8. `运行状态样式`（副文案 `会话运行时使用头像光圈或普通转圈提示`）：`PillToggleView`（`光圈` / `普通转圈`）。
    9. ~~`右侧悬停会话`（`conversationPeek`）~~：**iOS 显式省略**（见总纲 §2 `IOS-NATIVE-R2-09`：由原生 UIKit 交互式边缘侧滑返回 `IOS-NATIVE-R2-01` 取代）。
    10. `会话面板样式`（副文案 `右上角会话面板以侧栏或磁贴浮层打开`）：`PillToggleView`（`侧栏` / `磁贴`）。
    11. ~~`文件预览样式`（`fileInspectorStyle`）~~：**iOS 显式省略**（见总纲 §2 `IOS-NATIVE-R2-09`：由三档自适应外壳自动调度，满足 `tier == Regular Expanded` 且避让铰链后的实测详情板宽 `>= 760pt` 时，在 `Messages`、`CloudSpace` 与 `Environments` 统一以 `.inspector-sheet--inset` 二层同心抬起卡片停靠在 `20pt` 详情玻璃主板右侧（`12pt` 连续圆角、`top/trailing/bottom = 8pt, leading = 4pt`、`tokens.inspectorSheet`、`elev0`、无竖向分割线），其余宽度退回全屏/抽屉 `FilePreviewPaneView`）。
  - **分组 2：消息阅读**：
    12. `次要长内容`（副文案 `控制思考过程等辅助内容的展开方式`）：`PillToggleView`（`始终展开` / `自动折叠`）。
    13. `思考标题`：`PillToggleView`（`简洁` / `带标题`）。
    14. `消息时间`：`MochySwitchView`（对应 `!hideTimestamp`）。
  - **分组 3：工具调用**：
    15. `工具调用样式`：`PillToggleView`（`简洁` / `经典`）。
    16. `合并工具调用`（副文案 `连续调用以一组摘要展示`）：`MochySwitchView`。
    17. `流式工具自动展开`（副文案 `展开末尾连续运行中的工具，各自完成或出现其他消息后自动收起`）：`MochySwitchView`。
- **API 与 Store 绑定**：
  - 全部为本机持久化偏好，写入 `PreferencesStore`（`UserDefaults`），同时同步 `accentPreset` 至 App Group `UserDefaults(suiteName:)` 供 `MochyRunLiveActivity` 小组件即时读取。无网络请求。
- **完整状态矩阵**：
  - `loading` / `empty` / `busy` / `error`：本地同步状态，无网络加载或错误态，即时生效。
  - `default` / `active`：所有偏好实时广播到聊天、列表、预览与主题引擎。
  - `disabled`：无禁用项（深色模式下切换 `浅色风格` 仍可修改并持久化，切回浅色立即生效）。
  - `light-clear`：`lightGain = 0.4 + 0.6 * ((1 - warmth)/2)^2`，柔和微彩画布。
  - `light-classic`：`lightGain = 1.0`（石墨为 0），高辨识经典主题色画布。
  - `dark`：暗色色阶，9 枚色点即时重算为暗色高可读 `accent` 色值。
  - `reducedMotion`：切换主题/色点/分段禁用过渡动画。
  - `reducedTransparency`：画布即时切纯色。
- **手势、动画与触感**：
  - 每次切换触发 `tactile.branchSwitchTick()`（色点/分段）或 `tactile.modeToggle()`（开关）；色点切换外环 `MochyMotion.pop`。

---

### - [x] SET-04：设置分区 4 — 渠道（`ChannelsPage` + `ChannelPresetPicker` + `ChannelNewPage` + `ChannelDetailPage` + `ChannelModelsPage` + `BindingSheet`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/docs/behavior/settings.md` §3、`web/src/components/settings/channels/{ChannelsPage,ChannelPresetPicker,ChannelNewPage,ChannelDetailPage,ChannelModelsPage,BindingSheet,ChannelForm,ChannelRoutingSection,ChannelModelList,OwnModelsSheet}.vue`、`web/src/features/provider/api/providerApi.ts`
- **分类**：`WEB-PIXEL-PARITY`（两步新建显式探测与陈旧结果失效、高置信匹配不自动建模型、`官方`/`服务端配置` 徽章规则、单渠道路由覆盖、余额查询与拖拽排序 100% 对齐）
- **布局与视觉规范**：
  - **4A. 渠道列表页（`ChannelsPage`）**：
    - 顶栏右侧 `+ 添加渠道` 按钮（`.quiet`）。引导文案：`请求按以下顺序尝试渠道；当前渠道不可用（如电脑离线、余额用尽）时依次改用下一个。单个模型可在模型设置中单独排序。`
    - 超过 8 个渠道显示搜索框 `搜索渠道`（过滤时隐藏拖拽手柄）。
    - **已启用 · 按顺序尝试**分组：每行最小高 `56pt`，左起：拖拽手柄 + `32×32pt` 圆角 `8pt` `ChannelAvatar`（浅色带 `0.5pt` `brand-paper-edge`）+ 主列（名称 + 服务端标签或匹配官方地址时的 `官方` `MochyBadgeView`；副行可点击告警 `RowWarn` `{N} 个未关联` + `StatusLampView` + `{host} · {N} 个模型 · {格式}[ · 发送位置]`，阻塞时显示 `{原因} · 将被跳过` `tokens.warnInk`）+ 可用余额（等宽数字 `tokens.inkSoft`，低额 `tokens.warnInk`）+ `MochySwitchView`（服务端官方渠道留空占位保持列对齐）+ `chevron.right`。
    - 无自有渠道时显示空引导 `还没有自有渠道。添加一个渠道，粘贴它的 API Key 就能用。` + `.ms-action-add`「+ 添加渠道」。
    - **未启用**分组：行头像 `opacity(0.5)`、标题降一阶 `tokens.ink2`，开关关闭态。
    - 底部危险操作：`MochyButtonStyle(.danger, size: .lg)`「重置渠道」+ 说明 `删除你添加的所有渠道及其 API Key，服务端配置的渠道不受影响。`，经 `MochyConfirmDialog` 确认。
  - **4B. 预设选择页（`ChannelPresetPicker`）**：
    - 引导 `选你拿到 Key 的地方，地址和格式会自动填好。`
    - 3 组固定 2 列 `LazyVGrid` 网格（间距 `8pt`，卡片最小高 `60pt`、圆角 `12pt`、`tokens.fill1`）：`中转与聚合`（3 骨架）、`国内厂商`（5 骨架）、`海外厂商`（4 骨架）；已添加过的预设右下角显示 `已添加`（10pt）。
    - 底部单行 `其他服务`（`自己填写地址和接口格式`）。
  - **4C. 新建渠道两步页（`ChannelNewPage`）**：
    - 顶部步骤条：`1 填写连接` — `24pt` 横线 — `2 选择模型`，两步随时可点击互切；未激活步按状态显 `checkmark`（`done`）或 `exclamationmark.circle`（`problem`）。
    - Step 1：预设渠道顶置 `48×48pt` 渠道名片 + 「换一个」，首屏直接输入 API Key（支持掩码输入防密码管理器误填、识别 Key 前缀提示「这个 Key 看起来是 {name} 的」并一键切换），地址与格式折叠为一行摘要「查看或修改」。通过显式探测按钮调用后端 `POST /api/channels/probe` 执行连通性与远端模型探测，并在编辑 Base URL、接口格式、发送位置或 API Key 时立即失效陈旧探测结果与自动勾选状态（防止旧配置探测结果污染当前草稿），实时展示探测状态行（验证成功/Key 被拒/网络不可达可切换「改为从我的电脑发送」）与已自动勾选摘要条（如 `已勾选你模型里的 3 个：... · 调整`）。
    - Step 2：仅渲染渠道返回的模型 ID 与当前已勾 ID；读不到时清晰说明原因 + 「重试」/「回到第 1 步」；底部提供固定次要入口「从我的模型中选择」（`OwnModelsSheet`）。`auth == "invalid"` 时不自动勾选任何模型；用户手动勾选/取消后不再覆盖。
    - 底部 `MochySaveBar`：预设渠道 Step 1 直接显示「添加」（缺 Key 时禁用提示 `粘贴 API Key 后可添加`）；自定义渠道 Step 1 为「下一步」、Step 2 为「添加」。
  - **4D. 渠道详情页（`ChannelDetailPage`）**：
    - **服务端官方渠道（只读）**：`48×48pt` 头像 + 提示 `由本站提供，不可编辑或删除；可在渠道列表中调整顺序。` + 余额卡片（若非空，`BalanceCard`）+ 模型列表（已登记模型可点跳模型详情）。
    - **自有渠道**：`48×48pt` 头像 + 名称 + `官方` 徽章 + 状态行 + 启用开关；预设外部链接行（`获取 Key ↗ · 控制台 ↗ · 文档 ↗`）；余额卡片（带刷新按钮与「N 分钟前更新」）；模型绑定组（行点击打开 `BindingSheet`，顶右「添加或移除」跳 `ChannelModelsPage`）；`ChannelForm`（名称、Base URL、Key、多选接口格式、各格式 `EndpointEditor` 请求地址预览含 Gemini `{model}`/`{method}` 与 `alt=sse`、发送位置 服务器/本机电脑、`ChannelRoutingSection` 折叠覆盖 4 项路由策略）；`兼容` 组（`图片内联发送` 开关即时生效）；底部 `删除渠道` 危险按钮。草稿变更唤醒底部 `MochySaveBar`。
  - **4E. 渠道模型多选页（`ChannelModelsPage`）**：勾选/取消即刻调用绑定/解绑接口生效。
  - **4F. 模型绑定面板（`BindingSheet`）**：Sheet 顶部 `48×48pt` 模型头像 + 可就地点击编辑的渠道内 ID + 状态副标题（`关联 X` / `新建模型 X` / `未关联模型` 警告条）；中部 `ModelChoice` 搜索列表（含「新建模型」选项，不自动创建）；多格式渠道底部提供 `PillToggleView` 选择接口格式；底栏左 `从渠道移除`（`.ghostDanger` + 二次确认），右 `取消` + `保存`（`.primary`）。
- **API 与 Store 绑定**：
  - `GET /api/channels`、`POST /api/channels`、`PATCH /api/channels/{id}`（带乐观锁 `version`）、`DELETE /api/channels/{id}?version={v}`、`POST /api/channels/reorder` `{ ids }`、`POST /api/channels/reset`、`GET /api/channels/official`、`GET /api/channels/presets`、`GET /api/request-formats`。
  - 探测与余额：`POST /api/channels/probe`、`GET /api/channels/{id}/balance`、`POST /api/models/match` `{ upstream }`。
  - 绑定：`POST /api/channels/{id}/unlinked`、`DELETE /api/channels/{id}/unlinked`、`POST /api/catalog/{model}/bind`、`POST /api/catalog/{model}/unbind`、`PUT /api/channels/{id}/binding`（原子替换绑定与格式）。
- **完整状态矩阵**：
  - `loading`：预设网格显示 3/5/4 呼吸骨架屏；模型列表加载显示转圈；余额卡片内联骨架。
  - `empty`：无自有渠道显示「添加渠道」引导；无绑定模型显示「选择此渠道提供的模型」。
  - `default` / `active`：开关即时生效；编辑文字字段唤醒 `SaveBar`；新建返回触发 `justCreated` 高亮。
  - `busy`：单行开关 `switching` 集合锁防双击；探测期间旧请求丢弃（Abort/代数校验）。
  - `error`：读不到远端列表绝不用本地模型凑数，显示具体 `unreadReason` + 重试；API 报错原样展示并保留旧数据。
  - `disabled`：电脑离线时跳过远端探测并提示「你的电脑不在线，连上后会自动读取」；Key 被拒时不自动勾选。
  - `light-clear` / `light-classic` / `dark` / `reducedMotion` / `reducedTransparency`：骨架屏在 `reducedMotion` 下静止不闪烁。
- **手势、动画与触感**：
  - 拖拽排序起手 `tactile.contextMenuLift()`，跨过中线换位触发 `tactile.thinkingDetent()`；开关与复选框 `tactile.modeToggle()`。

---

### - [x] SET-05：设置分区 5 — 模型（`ModelsPage` + `ModelDetailPage` + `ModelCardHeader` + `ModelRoutes` + `ModelCompactionSection` + `ThinkingLadderField` + `ModelAdvancedSection`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/docs/behavior/settings.md` §4、`web/src/components/settings/models/{ModelsPage,ModelDetailPage,ModelCardHeader,ModelRoutes,ModelCompactionSection,ReferenceSpecSheet,ContextWindowField,ThinkingLadderField,ModelAdvancedSection}.vue`、`web/src/features/provider/api/modelApi.ts`
- **分类**：`WEB-PIXEL-PARITY`（模型名片、单独排序、甜点压缩凹槽滑条 ±3% 磁吸与思考档位梯 2–10 档槽位交互均属核心特色体验，1:1 复刻）
- **布局与视觉规范**：
  - **5A. 模型列表页（`ModelsPage`）**：
    - 顶栏右侧 `+ 添加模型`。同时存在对话与画图模型时显示 `对话 {N}` / `画图 {N}` 分段 Tab（搜索时置灰禁用 Tab 并跨类搜索）。超过 8 个模型展示搜索框 `搜索模型`。
    - 模型行（最小高 `56pt`）：拖拽手柄 + `36×36pt` 圆形 `ModelAvatarView` + 主列（模型名 + 副行：若不可发显示 `exclamationmark.circle` + `sendProblem` `tokens.warnInk`，否则展示可发送渠道摘要）+ 右侧芯片（非画图模型显示上下文窗口如 `200K`，搜索态画图模型显示 `画图`）+ `chevron.right`。
    - 底部危险操作：`重置模型列表`（经 `MochyConfirmDialog` 明确列出将被删除的未绑渠道自建模型名称）。
  - **5B. 模型名片（`ModelCardHeader`）**：
    - 负空间圆角 `12pt` 卡片（`tokens.fill1`，内边距 `16pt`，底边距 `28pt`）：左侧 `48×48pt` 圆形头像 + 右侧名称（`MochyFont.heading`）、只读 ID 芯片（`metaMono`，新建态为芯片内联输入框）、简介（`MochyFont.caption` `tokens.ink2`）+ 右上叠层动作区（`编辑` ⇄ `取消 保存` 原地淡切无宽度抖动）。已登记模型点击名称/简介/编辑就地进入编辑态，保存立即发 `PATCH`，不走底部 `SaveBar`。
  - **5C. 渠道优先级组（`ModelRoutes`）**：
    - 有效路由 >1 条时，组头展示 `已单独排序` 徽章（仅自定义时）+ `PillToggleView`（`跟随全局` / `单独排序`）+ 「添加到渠道」链接。
    - `跟随全局`：左侧只读等宽序号 `1, 2, ...`（`20pt` 宽），标题柔和 `tokens.ink2`。
    - `单独排序`：左侧显示拖拽手柄，行按 `40ms` 交错入场（最多前 6 行），拖拽松手立即提交。
    - 未启用渠道的绑定行接续其后（灰化 `ms-row-dim` + 右侧启用开关）。
  - **5D. 上下文与压缩组（`ModelCompactionSection`，非纯生图模型显示）**：
    - 非内置 ID 时显示「参照规格」选择按钮（弹出 `ReferenceSpecSheet` 套用内置窗口、甜点线与官方思考梯）。
    - 新建未知模型且未选参照规格时，前置展示必填「上下文窗口」（支持「从已选渠道探测填充」）。
    - `压缩阈值`：`PillToggleView`（`推荐甜点` / `跑满窗口` / `自定义`）。
    - `自定义` 模式以 `MochyMotion.layout` 展开凹槽滑条卡（圆角 `12pt` `tokens.fill1` 内边距 `12pt`）：
      - 顶行：左侧可点击精确数值输入（如 `160K` + 铅笔图标，点击切换 `96pt` 等宽输入框），右侧 `推荐甜点` 品牌徽章（吸附时弹出）+ `{pct}% / {window}`。
      - 滑轨：`28pt` 高全圆角 `mochySunkTrack()` 凹槽 + `tokens.accentFill2` 填充条 + `4×4pt` 甜点刻度点（吸附时放大 `1.35×` 变 `tokens.mark`）+ `24×24pt` `mochyGlassThumb()` 玻璃滑块。拖动落在甜点 `±3%` 内自动磁吸！
      - 底部标尺：左最小值、中间可点一键吸附按钮 `甜点 {sweetTokens}`、右最大值。
  - **5E. 高级折叠组（`ModelAdvancedSection`）**：
    - 顶部 `1pt` `tokens.line` 分隔线，折叠按钮行（`chevron.right` 展开转 `90°` + `高级` + 收起态 3 枚摘要芯片：窗口/思考档数/补充指令，自定义项转为 `.accent` 品牌徽章）+ 展开且存在可恢复项时右侧显示 `恢复默认`。
    - 展开内容（左缩进 `20pt`，间距 `20pt`）：非前置时的上下文窗口字段 + **思考档位梯（`ThinkingLadderField`）** + 补充指令多行框（`以 developer 角色追加给该模型`，空时提供「填入官方优化模板」，非空提供「清空」）。
  - **5F. 思考档位梯编辑器（`ThinkingLadderField`）**：
    - 组头显示 `默认配置`（`levels == null`）或 `自定义` 芯片，右侧链接：`恢复默认`、`添加 off`、`添加一档`（限制 `2–10` 档）。
    - 卡片（圆角 `12pt` `tokens.fill1` 内边距 `12pt`）：顶栏显示当前选中档的序号圆标、左移/就地改名/右移按钮、副标题（校验错红字 / `固定于最左侧 · 按模型家族的方式关闭思考` / `第 N 档 · 作为思考强度原样发送`）与删除钮（≤2 档禁用）。
    - 槽轨：`28pt` 高 `mochySunkTrack()` 凹槽，均匀排布 `14pt` 凸起圆钉（`tokens.raisedSolid` + `elev-contact`；`off` 为空心圈固定最左不可拖不可改名；选中态 `18pt` 双环；拖动中 `22pt` + `elev2`；非法项红环），钉下展示等宽档名（小写字母/数字/`-`/`_`，禁止保留词 `auto`）。
- **API 与 Store 绑定**：
  - `GET /api/models`、`GET /api/models/presets`、`POST /api/catalog`、`PATCH /api/catalog/{id}`（含 `version`、`priority`、`compaction_mode`、`compaction_threshold`、`reference_model`、`instructions`、`thinking_levels`）、`DELETE /api/catalog/{id}?version={v}`（删模型后重拉 `/api/channels` 刷新未关联计数）、`POST /api/catalog/reorder` `{ ids }`、`POST /api/catalog/reset`。
  - 探测窗口上限：经 `POST /api/channels/probe` 回填 `context_window` 与静默 `max_output`。
- **完整状态矩阵**：
  - `loading`：同步中显示 `StoreSyncOverlay`；探测窗口中按钮显示转圈。
  - `empty`：无思考档位显示 `暂无可选档位，聊天中不显示思考选项。` + 「自定义档位」按钮。
  - `default` / `active`：名片编辑与渠道排序立即保存；压缩/参照/窗口/档位/补充指令走 `SaveBar`。
  - `busy`：保存/探测/删除期间禁用对应按钮。
  - `error`：ID 冲突、窗口非法、自定义阈值越界或档位非法时标红并在 `SaveBar` 阻塞提交。
  - `disabled`：纯生图模型隐藏「上下文与压缩」组及窗口/补充指令字段；档位 ≤2 禁用删除，≥10 禁用添加。
  - `light-clear` / `light-classic` / `dark` / `reducedMotion` / `reducedTransparency`：凹槽滑条与档位圆钉在深浅模式下均使用 `mochySunkTrack` + `mochyGlassThumb`。
- **手势、动画与触感**：
  - 压缩滑条吸附甜点瞬间触发 `tactile.thinkingDetent()`；档位圆钉拖动跨越槽位换位触发 `tactile.thinkingDetent()`；高级区折叠使用 `MochyMotion.layout`。

---

### - [x] SET-06：设置分区 6 — Agent（`AgentsPage` + `AgentDetailPage` + `ModelPickerSheet`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/docs/behavior/settings.md` §4、`web/src/components/settings/agents/{AgentsPage,AgentDetailPage,ModelPickerSheet}.vue`、`web/src/features/agent/api/agentApi.ts`
- **分类**：`WEB-PIXEL-PARITY`（模型必填预填 `firstUsableModel`、记忆分区与默认锁定环境原地遮罩锁定、`409 conflict`/`name_taken` 乐观锁完全一致）
- **布局与视觉规范**：
  - **6A. Agent 列表页（`AgentsPage`）**：
    - 顶栏右侧 `+ 添加 Agent`。引导：`已保存的 Agent 按此顺序显示在聊天的选择菜单中；也可在聊天中调整配置后「保存为 Agent」。`
    - 超过 8 个显示 `搜索 Agent` 输入框；行（最小高 `56pt`）：拖拽手柄 + `36×36pt` `AgentAvatar`（带右下角 Agent 标志）+ 名称 + 副行（模型失效/无可用渠道时显示可点击 `RowWarn` 直跳 `<id>/model` 选择模型，否则显示 `{模型名} · {思考档} · {N} 个工具`）+ `chevron.right`。
    - 空列表显示 `.ms-action-add`「+ 添加 Agent」。
  - **6B. Agent 详情/新建页（`AgentDetailPage`）**：
    - 顶部名片：`48×48pt` `AgentAvatar` + 实时预览名称（空时 `新 Agent`）+ 实时配置摘要行（含技能计数）。
    - **基本组**：`名称`（必填，重名行内红字提示）+ `描述`（占位 `简要说明用途`，注 `主 Agent 分派子任务时据此选择。`）。
    - **模型组**（组头右侧「模型设置」跳模型详情）：选模型行（点击弹 `ModelPickerSheet`，过滤 `supportsAgentTools`；新建预填 `firstUsableModel`）+ 思考档位行（复用聊天 `ThinkingControl` 滑条组件，无档位显示 `该模型无可选思考档位。`）。
    - **系统提示词组**：组头右侧实时等宽字数 `{count} 字`，8 行高 `MochySurfaceInputWell`（最小高 `176pt`）。
    - **工具组**：组头 `工具 · 已选 {chosen}/{total}` + 右侧 `全选`/`全不选`，2 列自适应多选网格（`.ms-check` `18×18pt` + 等宽工具组名）。若存在旧版 `image_model`，展示 `tokens.fill1` 提示条 + 「改用全局默认」清除钮。
    - **技能组**：组头 `技能 · 已选 {chosen}/{total}`，多选行展示等宽技能名 + 描述。
    - **记忆分区组（原地遮罩）**：组头 `记忆分区 · 已选 {chosen}/{total}`，已删除但原勾选的分区灰显标注 `已不存在（取消勾选即可移除）`。当 `mode == "chat"`、部署未开记忆或用户关闭记忆时，整组**原地灰化锁定（不移除、不清空已存选项）**并显示原因说明。
    - **执行环境组（原地遮罩）**：`默认锁定环境` 开关（`envPolicy == "isolated"`），副文案 `新会话开局使用独立沙箱并开启环境锁定：不可申请或切换至未挂载的电脑或常驻虚拟环境（可新建临时沙箱），文件空间仅可读不可写。`；`chat` 模式或无沙箱部署时原地灰化锁定。
    - 底部（编辑态）：`删除 Agent` 危险按钮（`MochyConfirmDialog` 二次确认）+ 底部 `MochySaveBar`（编辑态全字段由 `SaveBar` 提交，新建态「取消」直接返回不弹确认）。
- **API 与 Store 绑定**：
  - `GET /api/agents`（过滤 `!read_only`，读取 `default_config`）、`POST /api/agents` `{ spec }`、`PUT /api/agents/{id}` `{ version, spec }`、`DELETE /api/agents/{id}?version={v}`、`POST /api/agents/reorder` `{ ids }`。
  - 注册表：`GET /api/tools`（取 `groups`）、`GET /api/skills`（过滤 `!disable_model_invocation`）、`GET /api/memory/sections`（仅 `capabilities.memory == true` 时拉取）。
  - 乐观锁冲突：编辑态锁定初始 `baseVersion`，遇到 `409 conflict` 提示 `Agent 已被其他操作修改，请刷新后重试`；`409 name_taken` 提示 `已有同名 Agent`。
- **完整状态矩阵**：
  - `loading`：加载详情与注册表显示占位文案 `正在加载…`。
  - `empty`：工具/技能/记忆分区为空分别显示 `暂无可用工具。` / `暂无可用技能。` / `还没有分区，记忆整理时会自动生成。`。
  - `default` / `active`：修改任意字段唤醒 `SaveBar` 并激活 `useUnsavedGuard`。
  - `busy`：保存/删除中禁用按钮。
  - `error`：加载失败列表页提供内联「重试」；模型被删时提示且阻止保存直到更换模型。
  - `disabled`：记忆/执行环境条件不满足时原地灰化锁定，已有数据原样随表单回传。
  - `light-clear` / `light-classic` / `dark` / `reducedMotion` / `reducedTransparency`：遵循全局原语。
- **手势、动画与触感**：
  - 勾选工具/技能/分区触发 `MochyMotion.pop` + `tactile.modeToggle()`；拖拽排序起手 `tactile.contextMenuLift()`。

---

### - [x] SET-07：设置分区 7 — 网页搜索（`WebSearchSettings` + `ProviderKeyGroup`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/docs/behavior/settings.md` §5、`web/src/components/settings/search/{WebSearchSettings,ProviderKeyGroup}.vue`、`web/src/features/settings/search/searchSettingsApi.ts`
- **分类**：`WEB-PIXEL-PARITY`（选择即保存、非当前方式组原地禁用防跳动、只写 API Key 且跨搜索/抓取共享完全对齐）
- **布局与视觉规范**：
  - 5 个 `MochySettingsGroup`（组间距 `28pt`）：
    1. **搜索方式**（单选行组，右侧选中显示 `checkmark` `16pt` `tokens.accent`）：
       - `自动`（`用部署配置的提供商，没有时用当前对话模型自带的搜索`）
       - `模型搜索`（`由一个模型用它自带的搜索去搜`）
       - `搜索提供商`（`用你自己的 API Key 调用托管搜索服务`）
       - 组尾说明：`部署默认：{providerName}` 或 `部署未配置默认提供商，自动方式将使用当前对话模型自带的搜索`。
    2. **搜索模型**（当 `method != "model"` 时整组 `opacity(0.5)` 且交互禁用，**原地不动**）：限高 `240pt` 可滚单选列表，首项 `当前对话的模型`（`id: ""`），其余同模型目录；若已选模型已删显示红字 `指定的模型已删除，请重新选择。`。
    3. **搜索提供商（`ProviderKeyGroup`）**（`method != "provider"` 原地 `opacity(0.5)` 禁用）：按服务端返回顺序列出提供商单选行（已存 Key 的行右侧附 `已保存` 芯片）；下方 `API Key` 只写输入框（掩码输入，占位 `输入新的 Key 以更换` / `粘贴 API Key`）+ 右侧 `保存`（`.quiet`），下方状态行：已存时 `shield.checkmark` + `已保存` + `清除` 链接，未存时 `尚未保存 {name} 的 API Key` / `选择一家提供商后生效`。
    4. **抓取方式**（单选 3 项：`自动`、`直接抓取`、`抓取提供商`，附部署抓取默认说明）。
    5. **抓取提供商（`ProviderKeyGroup`）**（`fetch_method != "provider"` 原地禁用；与搜索提供商共用同一套 `keys` 状态，一处保存另一处同步显示 `已保存`）。
- **API 与 Store 绑定**：
  - `GET /api/tools/web-settings` → `SearchSettings`。
  - `PUT /api/tools/web-settings` 始终提交全量 `{ method, model, provider, fetch_method, fetch_provider, keys? }`（`keys` 仅传待变更项：非空 trim 保存、`""` 清除、未列不动；Key 永不回传）。
  - 选中「搜索提供商」或「抓取提供商」但当前未选具体提供商时，暂不发 PUT，待用户点选一家提供商后一并保存。
- **完整状态矩阵**：
  - `loading`：首次加载居中 `24pt` `ProgressView`。
  - `empty`：无提供商配置时仅展示说明。
  - `default` / `active`：单选点击立即发 PUT，服务端确认后对勾才移动。
  - `busy`：一次仅允许一个在途保存请求，期间禁用单选与 Key 表单防止乱序。
  - `error`：读取或保存失败显示 `tokens.dangerInk` 提示并保留原选择。
  - `disabled`：未启用方式对应的模型/提供商组原地 `opacity(0.5)` 禁用，切换方式零位移。
  - `light-clear` / `light-classic` / `dark` / `reducedMotion` / `reducedTransparency`：遵循扁平单选行规范。
- **手势、动画与触感**：
  - 单选切换触发 `tactile.branchSwitchTick()`；保存/清除 Key 成功清空输入框并触发 `tactile.runEnded(succeeded: true)`。

---

### - [x] SET-08：设置分区 8 — 我的设备（`DevicesView` 设置页入口）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/docs/behavior/settings.md` §6、`web/src/features/machines/components/DevicesView.vue`、`web/src/features/machines/api/machineApi.ts`
- **分类**：`WEB-PIXEL-PARITY`（与 Web 设置页「我的设备」内联展开配对、行内重命名、行内撤销确认完全对齐）
- **布局与视觉规范**：
  - 顶部说明行 + 右侧 `+ 添加设备` 按钮（`.quiet`，`pairing == true` 且未展开配对卡时显示）。
  - 内联配对卡（圆角 `12pt`、`1pt` `tokens.line` 描边、内边距 `16pt`），按 `MochyMotion.layout` 平滑展开/跟随高度变化，三步流同 `ENV-02`。配对完成后上方展开绿勾提示 `已添加 {name}`。
  - 本机行（不可重命名/撤销，带 `本机` 芯片）+ 已配对设备列表（每行左侧 `8pt` `StatusLampView` + 名称/在线态 + `DeviceOsTagView` + `{hostname} · {当前在线|最后在线 X}` + 右侧 `pencil` 与 `trash` `40×40pt` 图标钮）。
  - 点击 `trash` 行内向下平滑展开 `tokens.dangerSoft` 确认栏：`撤销后该设备会立即断开，需重新配对才能使用。` + `取消`（`.ghost`）+ `确认撤销`（`.dangerSolid`）。
- **API 与 Store 绑定**：
  - 统一复用 `EnvironmentsStore` 与 `PairDeviceModalView`（唯一真相源，无重复设备 Store 或配对卡片），对应 `GET /api/machines`、`GET /api/machines/host`、`PATCH /api/machines/{id}`、`DELETE /api/machines/{id}`、`GET /api/machines/install`、`GET /api/machines/pair/{code}`、`POST /api/machines/pair/confirm`。
- **完整状态矩阵**：
  - `loading`：首次加载居中 `ProgressView`。
  - `empty`：`laptopcomputer` `32pt` `tokens.ink3` + `还没有配对的设备` + `添加你的电脑后，可以在会话中挂载给 Agent 使用。`。
  - `default` / `active`：支持行内重命名编辑态与行内撤销展开态（互斥，开启其一自动关闭另一项）。
  - `busy`：撤销或配对请求期间禁用按钮并显示 `ProgressView`。
  - `error`：接口报错显示于列表顶部 `tokens.dangerSoft` 提示条。
  - `disabled`：`pairing == false` 时文案切为 `本机可以在会话中挂载给 Agent 使用。这里只有本机能连接，不能配对其他电脑。` 并隐藏添加按钮。
  - `light-clear` / `light-classic` / `dark` / `reducedMotion` / `reducedTransparency`：遵循扁平组与令牌规范。
- **手势、动画与触感**：
  - 展开配对/撤销确认使用 `MochyMotion.layout` + `tactile.modeToggle()`；确认撤销触发 `tactile.swipeThresholdSnap()`。

---

### - [x] SET-09：设置分区 9 — 用量统计（`UsageStatsView`，管理员专属）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/UsageStatsView.vue`、`web/src/components/settings/usageStats.ts`、`web/src/shared/api/usageApi.ts`
- **分类**：`WEB-PIXEL-PARITY`（设置内唯一保留水平行分割线的数据表，7 列等宽数字对齐，客户端按用户/模型双维度聚合）
- **布局与视觉规范**：
  - 仅 `user.isAdmin == true` 可见与进入。
  - 顶部维度行：左侧 `按维度`（`MochyFont.body`），右侧 `PillToggleView`（`用户` / `模型`）。
  - 表格容器：横向可滚动 `ScrollView(.horizontal)`，无外框，保留 `0.5pt` `tokens.edge` 行分割线（表头 `tokens.line`）：
    - 7 列：`用户 / 模型`（或 `模型`，最大宽 `224pt`，模型附 `20pt` 圆形 `ModelAvatarView` + 等宽名）、`调用`、`输入`、`输出`、`总 token`、`约成本`（`${cost.toFixed(3)}`）、`失败`（`> 0` 用 `tokens.dangerInk`，否则 `tokens.ink3`）；全部数字右对齐 `monospacedDigit()` + 千分位格式化。
    - 按用户模式：每个用户先有一行小计（高 `36pt`、`tokens.fill1` 底、中粗字重），下方缩进 `28pt` 展示其各模型明细行（高 `36pt`）。
    - 底部固定 `合计` 行（`tokens.fill1` 底、顶线 `tokens.edge`、`MochyFont.captionMedium`）。
  - 底部免责声明：`成本由后端按 token 粗略估算（固定单价表，仅供量级参考，非账单）。`（`MochyFont.caption` `tokens.ink3`）。
- **API 与 Store 绑定**：
  - `GET /api/admin/usage/summary`（可选 `from`/`to` RFC3339）→ `UsageCell[]`；客户端按 `user_id`（`user_name || user_id`）和 `model` 聚合小计与总计。
- **完整状态矩阵**：
  - `loading`：居中 `22pt` `ProgressView`。
  - `empty`：居中 `暂无用量数据`（12pt `tokens.ink3`）。
  - `default` / `active`：支持瞬时切换 `用户` / `模型` 维度（不重发请求）。
  - `busy`：刷新期间禁用重复请求。
  - `error`：居中红字 `加载用量数据失败`（403 非管理员同步报错）。
  - `disabled`：非管理员在 `SettingsList` 中隐藏该入口。
  - `light-clear` / `light-classic` / `dark` / `reducedMotion` / `reducedTransparency`：小计与合计行使用 `tokens.fill1`，行分割线使用 `tokens.edge`。
- **手势、动画与触感**：
  - 切换维度触发 `MochyMotion.layout` + `tactile.branchSwitchTick()`；支持横向流畅滚动查看完整 7 列。

---

### - [x] SET-IOS-01：iOS 专属 — 已连接服务器与添加服务器（`SettingsServersSection` + `ServerConnectCard`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：无直接对应（iOS 客户端需支持多部署切换），复用 `web/src/components/settings/ui/settings.css`（`.ms-group`、`.ms-action-add`）与 `design-system.md` §5 玻璃板
- **分类**：`IOS-NATIVE-R2`（多服务器配置文件管理为 iOS 客户端独有能力）
- **布局与视觉规范**：
  - `MochySettingsGroup(title: "已连接服务器")`：每行最小高 `56pt`，圆角 `8pt`，当前活跃服务器背景 `tokens.fill2` + `mochyElevation(.elev0)` + 右侧 `checkmark` `tokens.accent`；多于 1 台服务器时每行右侧提供 `40×40pt` `trash` 图标钮（点击先弹 `MochyConfirmDialog`「移除服务器「{name}」？」）。
  - 末行 `.ms-action-add`：`plus` `15pt` + `添加服务器`（`tokens.accentInk`，高 `48pt`），弹 `ServerConnectView` Sheet（`MochyWorkspacePlate(cornerRadius: 20)` + `MochySurfaceInputWell`）。
- **API 与 Store 绑定**：
  - 探测：`GET {origin}/api/capabilities` → `DeploymentCapabilities { form, identity, push }`；`identity == "local"` 显示 `tokens.warnSoft` 阻断提示。
  - 绑定 `AppSessionStore`：`servers`、`activeServer`、`switchServer(id:)`、`removeServer(id:)`、`signInWithBrowser`。
- **完整状态矩阵**：
  - `loading` / `busy`：探测中「正在探测服务…」禁用输入；认证中主按钮转圈；切换服务器时整组防连点。
  - `empty`：0 台服务器时由根路由呈现全屏 `ServerConnectView`。
  - `default` / `active`：当前服务器行高亮 `tokens.fill2` + `elev0`。
  - `error`：探测或登录失败在卡片内展示 `tokens.dangerSoft` 横条；`local` 模式展示 `tokens.warnSoft` 提示块。
  - `disabled`：仅剩 1 台服务器时隐藏移除按钮；地址栏为空禁用「探测服务器」。
  - `light-clear` / `light-classic` / `dark` / `reducedMotion` / `reducedTransparency`：遵循 `MochyWorkspacePlate` 与 `MochyFlatRowButtonStyle` 规则。
- **手势、动画与触感**：
  - 切换服务器 `tactile.branchSwitchTick()`；移除确认 `tactile.swipeThresholdSnap()`；添加按钮 `tactile.modeToggle()`。

---

### - [x] SET-IOS-02：iOS 专属 — 触感反馈与环境微音效分组（`deviceGroup`）
- **当前 `ios/` 审计结论**：已在 `ios/App/Features/Settings/Components/SettingsFeaturesDeviceGroup.swift`（`deviceGroup`）、`ios/App/Shared/Feedback/TactileEngine.swift`、`ios/App/Shared/Feedback/AmbientSoundEngine.swift` **100% 完整实现且符合视觉与交互规范**。
- **Web 参考**：无对应 Web 项，复用 `web/src/components/settings/ui/settings.css` `.ms-group` + `switch.css` `.ui-switch`
- **分类**：`IOS-NATIVE-R2`（调用 iOS `UIImpactFeedbackGenerator` / `UISelectionFeedbackGenerator` / `AVAudioSession(.ambient)` 硬件触感与微音效）
- **布局与视觉规范**：
  - `MochySettingsGroup(title: "触感与声音")`，两行最小高 `56pt`，内边距 `10pt × 6pt`：
    1. `iphone.radiowaves.left.and.right`（`17pt` `tokens.ink3`，`22pt` 固定宽）+ `触感反馈` + `MochySwitchView`（`settings.hapticsToggle`）。
    2. `speaker.wave.2` + `环境微音效`（副标题 `自动遵循静音键，不打断音乐或播客` `MochyFont.caption` `tokens.ink2`）+ `MochySwitchView`（`settings.soundToggle`）。
- **API 与 Store 绑定**：
  - 纯本机持久化：`TactileEngine.isEnabled`（`UserDefaults` 键 `mochy.feedback.haptics.enabled`，默认 `true`）；`AmbientSoundEngine.isEnabled`（`UserDefaults` 持久化）。
- **完整状态矩阵**：
  - `loading` / `empty` / `busy` / `error` / `disabled`：本地瞬时生效无异步阻塞或错态。
  - `default` / `active`：开关开态 `tokens.accent` 轨道，关态 `tokens.fill2` 轨道。
  - `light-clear` / `light-classic` / `dark` / `reducedMotion` / `reducedTransparency`：`MochySwitchView` 在 `reduceMotion` 下瞬切滑块，暗色模式开态滑块采用 `tokens.onAccent`。
- **手势、动画与触感**：
  - 点击整枚 `44×44pt` 开关以 `MochyMotion.pop` 切换状态。

---

### - [x] SET-IOS-03：iOS 专属 — APNs 推送通知状态与授权分组（`deviceGroup`）
- **当前 `ios/` 审计结论**：已在 `ios/App/Features/Settings/Components/SettingsFeaturesDeviceGroup.swift`（`deviceGroup`）、`ios/App/AppContainer.swift` 与 `ios/Packages/MochyCore/Sources/MochyCore/Transport/Core/PushRegistrationClient.swift` **100% 完整实现**。
- **Web 参考**：替代 `web/src/components/settings/features/FeaturesPage.vue` 中浏览器 Web Notification 权限流
- **分类**：`IOS-NATIVE-R1`（iOS 必须经 `UNUserNotificationCenter` 申请授权并通过 APNs 注册设备 Token）
- **布局与视觉规范**：
  - `MochySettingsGroup(title: "推送通知")`：
    - 状态行 1（高 `48pt`，水平内边距 `10pt`）：`系统权限` | `{已允许|已拒绝|未申请|未知}`（`tokens.ink2`）。
    - 状态行 2（高 `48pt`）：`服务端 APNs 推送` | `{已启用|未配置}`（取自 `activeCapabilities?.push`）。
    - 条件操作钮（上边距 `8pt`，左边距 `8pt`，`MochyButtonStyle(.quiet)`）：`notDetermined` 显示 `开启运行完成与提问提醒`（`settings.enablePushButton`）；`denied` 显示 `前往系统设置开启通知`（跳转 `UIApplication.openSettingsURLString`）。
- **API 与 Store 绑定**：
  - 授权后 `UIApplication.shared.registerForRemoteNotifications()`，回调设备 Token 后当 `activeCapabilities?.push == true` 时调用 `PUT /api/push/devices/{deviceID}` `{ platform: "ios", environment: "sandbox"|"production", device_token }`；登出时 `DELETE /api/push/devices/{deviceID}`。
- **完整状态矩阵**：
  - `loading` / `busy`：视图 `.task` 异步刷新 `UNUserNotificationCenter.notificationSettings()`。
  - `empty` / `disabled`：服务端未开启 push 时仍展示系统权限状态，不发起无意义的设备注册请求。
  - `default` / `active`：已允许时不冗余展示引导按钮。
  - `error`：系统授权异常时刷新回真实系统状态。
  - `light-clear` / `light-classic` / `dark` / `reducedMotion` / `reducedTransparency`：遵循 `MochySettingsGroup` 与 `MochyButtonStyle(.quiet)`。
- **手势、动画与触感**：
  - 点击申请/跳转系统设置按钮按标准按压淡入反馈。

---

### - [x] SET-IOS-04：iOS 版本号、服务端版本哈希与主机页脚（`versionFooter`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：`web/src/components/chat/SettingsList.vue`（lines 95–125）、`web/src/shared/api/systemApi.ts`
- **分类**：`IOS-NATIVE-R2`（展示 iOS Bundle 版本号 + 当前连接主机 + 服务端 commit 短哈希，点击可复制排障摘要；移除 Web 专有的 Service Worker 强刷按钮）
- **布局与视觉规范**：
  - 顶部 `0.5pt` `tokens.edge` 分割线，下距 `12pt` 单行居中 `MochyFont.metaMono` 11pt `tokens.ink3`：`v{shortVersion} ({buildNumber}) · {backendHash} · {activeHost}`（主机名超长中间省略）。
- **API 与 Store 绑定**：
  - `GET /api/health`（超时 `3s`）读取 `{ version }`，`"dev"` 原样显示，其余取前 7 位，失败显示 `--`。
- **完整状态矩阵**：
  - `loading`：`backendHash` 位置展示 `10pt` `ProgressView`。
  - `empty` / `error`：读取失败降级为 `--`，不影响设置页使用。
  - `default` / `active`：点击整行复制完整版本与主机信息并轻提示「已复制」。
  - `busy` / `disabled`：无阻塞。
  - `light-clear` / `light-classic` / `dark` / `reducedMotion` / `reducedTransparency`：`tokens.edge` 与 `tokens.ink3`。
- **手势、动画与触感**：
  - 点击复制触发 `tactile.branchSwitchTick()`。

---

## 4. `MochyRunLiveActivity`（灵动岛、锁屏横幅与生命周期协调器）

> **实现状态**：本节功能已全部在 `ios/` 落地并接入对应 Store 与原生交互。

---

### - [x] LA-01：灵动岛 Compact 与 Minimal 紧凑形态
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：视觉符号对齐 `web/src/components/chat/AgentSymbol.vue` 与 `design-system.md` 广色域状态灯
- **分类**：`IOS-NATIVE-R1`（iOS Dynamic Island 专属硬件形态，复用 Mochy `AgentSymbolView` 与 P3 状态灯色阶）
- **布局与视觉规范**：
  - **Compact Leading**：`AgentSymbolView(size: 16, state: style.visualState, paused: true)`，前景色 `style.tint`，`padding(.leading, 2)`。
  - **Compact Trailing**：
    - 活跃运行态（`thinking`/`runningTool`/`responding`）：`Text(timerInterval: startedAt...startedAt+8h, countsDown: false, showsHours: false)`，`MochyFont.metaMono.monospacedDigit()` 11pt `tokens.inkSoft`，`minimumScaleFactor(0.85)`，`frame(maxWidth: 48, alignment: .trailing)`。
    - 非活跃态（`waitingQuestion`/`succeeded`/`failed`/`cancelled`）：胶囊徽章（`待回复` / `完成` / `失败` / `已停`），`MochyFont.labelSm` 10pt/500 `style.chipInk`，内边距 `6pt × 2pt`，背景 `style.tint.opacity(0.18)` `Capsule()`。
  - **Minimal**：`AgentSymbolView(size: 15, state: style.visualState, paused: true)`，前景色 `style.tint`。
  - **Keyline Tint**：`.keylineTint(style.tint)`，从 App Group 读取用户当前 `AccentPreset` 推导深色 `MochyTokens`（默认 `.violet`）。
- **API 与 Store 绑定**：
  - 读取 `context.state: MochyRunActivityState`（由前台 `LiveActivityCoordinator` 或后台 APNs `aps.content-state` 推送驱动）；点击任意区域触发 `.widgetURL(URL("mochy://branch/\(branchId)"))`。
- **完整状态矩阵**：
  - `loading`（启动瞬间 `thinking`）：`tokens.thinking` 蓝紫符号 + 实时递增计时器。
  - `empty`：无运行任务时不创建 Live Activity。
  - `default` / `active`（`runningTool`/`responding`）：`tokens.lampRun` 蓝灯符号 + 计时器。
  - `busy`（`waitingQuestion`）：用户主题色 `tokens.accent` 等待符号 + `待回复` 胶囊。
  - `error`（`failed`）：`tokens.lampErr` 红符号 + `失败` 胶囊。
  - `disabled`（`cancelled`）：`tokens.ink3` 灰符号 + `已停` 胶囊。
  - `light-clear` / `light-classic` / `dark`：灵动岛硬件底恒为纯黑，统一使用深色 `MochyTokens(preset: sharedPreset, isDark: true)`。
  - `reducedMotion`：`AgentSymbolView` 始终传 `paused: true`（Widget 静态渲染，天然符合减少动态效果）。
  - `reducedTransparency`：胶囊背景保持 ≥0.18 不透明度与高对比 `chipInk`。
- **手势、动画与触感**：
  - 单击紧凑岛跳转主 App 并定位至 `branchId`；长按由系统弹簧展开至 Expanded 形态。

---

### - [x] LA-02：灵动岛 Expanded 展开形态
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：状态语义对齐 `web/src/components/chat/RunActivity.vue` 与 `toolCallFriendly.ts`
- **分类**：`IOS-NATIVE-R1`（Dynamic Island Expanded 三区布局，延续 Mochy 徽章与胶囊语法）
- **布局与视觉规范**：
  - `.leading`：`AgentBadgeView(symbolSize: 22, containerSize: 36)`（圆形 `style.tint.opacity(0.15)` 底 + `0.75pt` 135° `style.tint` 渐变描边 + 居中 `AgentSymbolView`），`padding(.leading, 4)`。
  - `.trailing`：水平间距 `6pt`，活跃态显示 `LiveTimerText(showsHours: true, color: tokens.ink2)` + `PhaseStatusChip`（`5pt` 状态圆点 + `MochyFont.labelSm` 状态文案 `思考中`/`工具`/`回复中`/`待回复`/`已完成`/`失败`/`已停止`，内边距 `7pt × 3pt`，`style.tint.opacity(0.16)` 底 + `0.5pt` `style.tint.opacity(0.28)` 描边），`padding(.trailing, 4)`。
  - `.bottom`：`VStack(alignment: .leading, spacing: 5)`，水平内边距 `6pt`，底边距 `4pt`：
    - 标题：`state.displayTitle(fallback: attributes.title)`（空回退 `对话`），`MochyFont.bodyMedium` 14pt `tokens.ink` 单行省略。
    - 副行：若 `phase == .runningTool` 且 `activeToolName` 非空，显示 `ToolPillView`（`wrench.and.screwdriver` `9pt` `tokens.lampRun` + 友好工具名 `MochyFont.metaMono` `tokens.inkSoft`，`tokens.fill2` 胶囊 + `0.5pt` `tokens.lineStrong` 描边，内边距 `7pt × 2.5pt`）+ 去重后的补充 `statusText`；其余相位显示 `resolvedSubtitle`（`MochyFont.caption` `tokens.ink2`，最多 2 行）。
- **API 与 Store 绑定**：同 `LA-01`。
- **完整状态矩阵**：覆盖全部 7 态相位与 `light-clear`/`light-classic`/`dark`（恒定深色灵动岛表面）、`reducedMotion`、`reducedTransparency`（提升 `PhaseStatusChip` 与 `ToolPillView` 边框对比度）。
- **手势、动画与触感**：点击展开岛任意区域深链回主 App 对应会话；系统自动处理长按展开与收起弹簧。

---

### - [x] LA-03：锁屏与 StandBy 实时活动横幅（`LockScreenBannerView`）
- **实现状态**：已按本节规范在 `ios/` 完整实现并通过构建与测试验证。
- **Web 参考**：135° 顶部左上镜面高光与深炭双层背景对齐 `web/src/assets/styles/components/workspace-material.css`
- **分类**：`IOS-NATIVE-R1`（锁屏通知卡片与 StandBy 展示，延续 Mochy 135° 镜面微光材质语言）
- **布局与视觉规范**：
  - 整卡：`HStack(alignment: .center, spacing: 12)`，内边距 `horizontal: 16pt, vertical: 14pt`。
  - 左侧：`AgentBadgeView(symbolSize: 28, containerSize: 44)`。
  - 右侧：`VStack(alignment: .leading, spacing: 5)`：
    - 顶行：标题（`MochyFont.bodyMedium` `tokens.ink` 单行）+ `Spacer` + 右侧（活跃态 `LiveTimerText(showsHours: true)` `tokens.ink2`；非活跃态 `PhaseStatusChip`）。
    - 底行：
      - `runningTool` 且有工具名：`6pt` `statusDot`（带 `3pt` `glow` 阴影）+ `执行工具`（12pt `tokens.ink2`）+ `ToolPillView`。
      - 其他态：`6pt` `statusDot` + `resolvedSubtitle`（12pt `tokens.ink2` 最多 2 行）+ 非活跃态右侧总耗时 `formattedElapsedDuration`（`H:MM:SS` 或 `M:SS`，`MochyFont.metaMono` `tokens.ink3`）。
  - 背景双层渐变：底层 `LinearGradient(colors: [tokens.plateSolid, tokens.canvas], .topLeading -> .bottomTrailing)`；表层 135° 镜面微光（`white.opacity(specStart*0.55) 0% -> specMid*0.45 28% -> clear 62%`）；卡片系统背景色 `.activityBackgroundTint(tokens.canvas)`，操作色 `.activitySystemActionForegroundColor(tokens.ink)`。
- **API 与 Store 绑定**：同 `LA-01`。
- **完整状态矩阵**：
  - `loading`/`default`/`active`/`busy`/`error`/`disabled`：完整覆盖 7 相位（`thinking`、`runningTool`、`responding`、`waitingQuestion`、`succeeded`、`failed`、`cancelled`），终态（完成/失败/取消）自动切换为状态胶囊 + 总耗时。
  - `empty`：不展示。
  - `light-clear` / `light-classic` / `dark`：锁屏横幅固定采用高对比深炭玻璃质感（与用户 `accentPreset` 联动染色）。
  - `reducedMotion`：静态渲染无动画。
  - `reducedTransparency`：跳过表层镜面微光渐变，改用纯色 `tokens.plateSolid`。
- **手势、动画与触感**：点击横幅直接唤起主 App 并路由至 `mochy://branch/{branchId}`。

---

### - [x] LA-04：`MochyRunActivityState` 7 态相位与 APNs JSON 编解码契约
- **当前 `ios/` 审计结论**：已在 `ios/Packages/MochyCore/Sources/MochyCore/Domain/Chat/LiveActivityModels.swift` 与 `ios/LiveActivity/MochyRunActivityAttributes.swift` **100% 完整实现**。
- **Web 参考**：后端 APNs `aps.content-state` 协议与 `AGUIStreamReducer` 运行态映射
- **分类**：`IOS-NATIVE-R1`（`ActivityAttributes.ContentState` 跨主 App 与 Widget Extension 共享契约）
- **数据结构与契约规范**：
  - `MochyRunActivityAttributes`：`branchId: String`、`title: String`。
  - `MochyRunActivityState`（`Codable, Hashable, Sendable`）：
    - `phase: Phase`（7 枚举：`thinking`, `runningTool`, `responding`, `waitingQuestion`, `succeeded`, `failed`, `cancelled`）
    - `branchId: String`、`title: String`、`statusText: String`、`activeToolName: String?`、`hasPendingQuestion: Bool`
    - `startedAt: Date`、`updatedAt: Date`：编码为 Unix Epoch 秒（`TimeInterval`），解码同时兼容 `Double`、`Int64` 与 ISO8601 字符串，100% 对齐服务端 APNs `aps.content-state` 载荷。
- **API 与 Store 绑定**：
  - 复用 `MochyCore`，主 App 与 `MochyLiveActivity` 扩展零重复定义。
- **完整状态矩阵**：
  - 全部 7 种相位、空标题回退（`对话`）、冗余默认 `statusText` 折叠（如 `succeeded`+`"已完成"` 回退为 `"轻点查看回复"`）与 8 小时有界计时区间均已完整处理；与明暗/降级无关（纯数据模型层）。
- **手势、动画与触感**：数据契约层无直接手势。

---

### - [x] LA-05：`LiveActivityCoordinator` 生命周期、APNs 推送令牌上报与后台恢复
- **已落地核验**：`ios/App/LiveActivity/LiveActivityCoordinator.swift`、`ios/App/AppContainer.swift`、`ios/App/AppContainer+Stores.swift` 与 `ios/App/MochyApp.swift` 已完整实现 Swift 6 严格并发安全的 ID 索引管理、`Activity.request(pushType: .token)`、`pushTokenUpdates` 流式监听上报 `PUT /api/push/branches/{branchId}/live-activity`、终态 `keepVisibleSeconds = 12` 延迟消失、`mochy://branch/{branchId}` 深链打开，以及全部 3 项补齐项：
  1. **`AppContainer` 级后台托管**：已通过 `AppContainer.startLiveActivityObservation()` 订阅 `ChatSessionStore.liveActivityState`、`onRunEnded` 与 `ConversationListStore.conversations`，解绑 `ChatView` 视图生命周期，用户退回侧栏或切换 Tab 后仍持续更新/收尾实时活动。
  2. **冷重启孤儿接管与清理**：`AppContainer.onAuthStateUpdated()` 与前台 `handleForeground()` 调用 `LiveActivityCoordinator.reconcileSystemActivities(...)` 扫描 `Activity<MochyRunActivityAttributes>.activities`，对仍运行分支自动接管 ID、`pushTokenUpdates` 并去重，对已结束孤儿立即清理；`endAll()` 全量清理系统残留实例。
  3. **非空 `staleDate` 续期**：全部 `ActivityContent(state:staleDate:)` 请求/更新均设置 `30min` 滚动 `staleDate`（终态设对应展示窗口 `staleDate`），防止断网失联后锁屏永久卡在活跃态。
- **Web 参考**：无对应（iOS ActivityKit 专属），后台运行状态源对齐 `/api/activity/stream` 与 SSE 流
- **分类**：`IOS-NATIVE-R2`（跨前后台 ActivityKit 协调与 APNs Live Activity Push Token 注册）
- **API 与 Store 绑定**：
  - 上报令牌：`PUT /api/push/branches/{escapedBranch}/live-activity` `{ device_id, environment: "sandbox"|"production", activity_token }`（小写十六进制字符串），每次 `activity.pushTokenUpdates` 轮换自动重传。
  - 权限检查：`ActivityAuthorizationInfo().areActivitiesEnabled` 为 `false` 时静默跳过不报错、不阻断聊天。
  - 深链承接：`AppNavigationRouter.handleDeepLink(_:)` 解析 `mochy://branch/{branchId}`，若尚未完成身份初始化则暂存 `pendingDeepLinkBranchId`，就绪后立即切换至 `AppDockTab.chat` 并打开目标分支。
- **完整状态矩阵**：
  - `loading`：App 冷启动期间先接管存活 Activity，待 `sessionStore.state == .ready` 后触发挂起深链。
  - `empty`：登出或切换服务器调用 `liveActivity.endAll()` 立即清除全部实时活动。
  - `default` / `active`：活跃运行每阶段更新 `ActivityContent(state:staleDate:)`，保持最多 1 条/分支。
  - `busy`：等待提问（`waitingQuestion`）保持实时活动可见不自动关闭，直到用户回复继续运行或运行终止。
  - `error`：`Activity.request` 在模拟器或无权限环境抛出异常时静默降级不崩溃；运行失败进入 `.failed` 展示 `12s` 后自动消失。
  - `disabled`：系统设置关闭 Live Activities 时完全静默跳过。
  - `light-clear` / `light-classic` / `dark` / `reducedMotion` / `reducedTransparency`：主题色变更时写入 App Group 共享配置，供下次更新同步生效。
- **手势、动画与触感**：
  - 进入 `waitingQuestion` 在前台同时触发 `tactile.questionNudge()`（115ms 双脉冲轻击）；运行终结触发 `tactile.runEnded(succeeded:)`。

---

## 5. 实现状态汇总

| 模块 | 清单项总数 | 已完成 `[x]` | 待补齐 `[ ]` | 实现说明 |
|---|---:|---:|---:|---|
| **1. 文件空间 & FilePreviewPane** | 6 | 6 | 0 | `CloudSpaceStore`、目录树、详情页、上传计划、`/delete-impact` 弹窗、跨会话引用与三源 `FilePreviewPaneView` 全部落地 |
| **2. 环境 & 电脑 & 终端 & 预览** | 8 | 8 | 0 | `EnvironmentsRootView`、`EnvironmentsStore`、配对弹窗 `PairDeviceModalView`、休眠/唤醒、文件浏览、WS PTY 终端、预览入口与 5 类弹窗全部落地 |
| **3. 设置（9 大 Web 分区 + 4 项 iOS 专属）** | 14 | 14 | 0 | 主从框架、`SaveBar`/`ConfirmDialog`、Web 全部 9 分区（其中桌面/PWA 专属 `conversationPeek`/`fileInspectorStyle` 按总纲 §2 `IOS-NATIVE-R2-09` 在 iOS 显式省略）、触感与声音、APNs 推送、服务器移除确认与后端版本哈希全部落地 |
| **4. MochyRunLiveActivity** | 5 | 5 | 0 | 7 态契约、App Group 主题色同步、共享 `MochyToolNameCatalog` 友好工具名映射、无障碍/降透明适配、`AppContainer` 级后台托管与冷重启接管/`staleDate` 全部落地 |
| **合计** | **33** | **33** | **0** | — |
