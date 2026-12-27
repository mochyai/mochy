# Mochy Android 15/16+ UI/UX 分册执行规格 04：文件空间、环境与原生终端、9 大设置分区及 Live Updates 实时更新

> 本分册是 `docs/android-ui-spec.md` 总纲下的 **04 号执行规格书**，定义 Android 15/16+（API 35/36）纯原生客户端（Kotlin 2.1+ & Jetpack Compose）的另外三大主目的地与系统级后台协同：**文件空间（Cloud Space）与多源 `FilePreviewPane`（含原生 `PdfRenderer`）**、**环境（云端沙箱 + 已配对电脑 + 配对向导 + 远端文件 + WebSocket `terminal.v1` 原生 VT100/ANSI 真彩终端 + 端口预览）**、**设置（与 Web 对齐的全部 9 大分区 + Android 原生专属服务器/触感音效/推送分区）**、以及 **Android 16 API 36 `Notification.ProgressStyle` Live Updates 实时进度通知与 `/api/push/devices/{id}` 推送体系**。

---

## 0. 全局铁律、架构边界与 `.kt` 文件切分契约

### 0.1 强制视觉与架构铁律

1. **严禁 Material 3 默认列表与表单壳**：严禁使用 Material 3 `ListItem`、灰底分组卡片、`AlertDialog`、`Switch`、`Slider`、`NavigationBar`、`TopAppBar`、Material `Icons.*`、Roboto 字体或 `Color(0x...)` / `.sp` 裸字面量（终端模拟器内部 ANSI 标准色表统一封装在 `domain/workspace/TerminalModels.kt` 与 `features/environments/AnsiTerminalRenderer.kt`，业务层保持 `raw_tokens = 0`）。
2. **统一窗光扁平直铺范式**：所有列表与设置页底层统一铺 `MochyWindowCanvas()` + `52.dp` 高 `MochyPageHeader`（`18sp/26sp/500 tokens.ink`）+ 扁平无框分组 `MochySettingsGroup`（组标题 `12sp/16sp/400 tokens.ink3`，组间距 `28.dp`，行间 `2.dp` 无分隔线；**唯一例外**为 `UsageStatsPage` 7 列密集数字表保留 `0.5.dp tokens.edge` 横线）。选中行一律采用中性 `tokens.fill2` + `mochyElevation(MochyElevationLevel.Elev0)`，主题色仅点缀在选中图标、文字链接与徽章上。
3. **统一应用内确认弹窗与未保存拦截**：所有破坏性二次确认与未保存修改离开拦截（含点击顶栏返回、切换底部 Dock 标签与 Android 15/16 边缘预测式返回手势 `PredictiveBackHandler`）一律弹出 `MochyConfirmDialog`（`20.dp` 圆角工作区玻璃板 + `.DangerSolid` / `.Primary` 与 `.Quiet` 按钮，移动端上下叠放确认在上），严禁调用系统 `android.app.AlertDialog`。
4. **单向依赖与特性隔离**：`features.cloudspace`、`features.environments`、`features.settings` 彼此之间 **0 交叉 import**（`allowedFeatureEdges = emptySet()`）；跨页复用的 `FilePreviewPane`、`PdfPageViewer`、`PairingSheet`、`ServerConnectCard`、`SavedServersSection` 全部下沉至 `L2.5 com.mochy.android.shared.*`；跨 Store 联动（如文件空间「引用到当前对话」切 Tab 注入 `DraftStore`、切换 `(serverId, userSub)` 原子取消各 Store 协程作用域并清空缓存）唯一在 `L4 AppContainer` 组装。
5. **零死开关铁律（`ANDROID-NATIVE-R2-09`）**：设置 › 显示页显式省略桌面/PWA 专属的 `右侧悬停会话`（`conversationPeek`，Android 由系统级跟手预测式返回取代）与 `文件预览样式`（`fileInspectorStyle`，由三档自适应外壳自动调度：满足 `tier == REGULAR_EXPANDED` 且避让铰链后的实测详情板宽 `≥ 760.dp` 时，在 `Messages`、`CloudSpace` 与 `Environments` 统一以 `.inspector-sheet--inset` 二层同心抬起卡片停靠在 `20.dp` 避让铰链后的详情玻璃主板右侧（`12.dp` 圆角、`start = 4.dp, top/end/bottom = 8.dp`、`tokens.inspectorSheet`、`Elev0`、零竖向分割线，托管预览透明背板 + 右上 `✕` 关闭），低于 `760.dp` 时退回全屏/抽屉 `FilePreviewPane`）；`PreferenceModels` 保留这两个 JSON 字段的读写兼容，界面上暴露的每一项开关均须 100% 实时驱动 UI 渲染。

### 0.2 五层代码归属与 `.kt` 文件切分总表（硬约束：`<= 400` 行/文件，`<= 25` 文件/目录）

| 层级与包路径 | 目标 `.kt` 文件清单（每目录文件数 `<= 14`，单文件行数上限 `<= 400`） | 覆盖规格项 |
| --- | --- | --- |
| **L0 `domain.workspace` & `domain.session`** | `AnsiVtBuffer.kt`, `AnsiVtGridScreen.kt`, `AnsiVtSgrParser.kt`, `CloudSpaceModels.kt`, `CloudSpacePathRules.kt`, `EnvironmentModels.kt`, `MediaPathRules.kt`, `PushModels.kt`, `TerminalModels.kt`（`domain.workspace`，9 文件）；`AgentModels.kt`, `ChannelModels.kt`, `ModelCatalogModels.kt`, `MonitorModels.kt`, `MonitorSchedule.kt`, `PreferenceModels.kt`, `SettingsMutationModels.kt`, `UsageModels.kt`（`domain.session`，8 文件） | 全量纯 Kotlin 领域规则与状态机 |
| **L1 `transport.api`** | `CloudSpaceClient.kt`, `EnvironmentsClient.kt`, `TerminalSessionClient.kt`（OkHttp WebSocket `terminal.v1`）, `SettingsAdminClient.kt`, `PushClient.kt`（与其余 API Client 共 11 文件） | 全量 REST / Range / WebSocket 契约 |
| **L2 `stores`** | `CloudSpaceStore.kt`, `EnvironmentsStore.kt`, `TerminalSessionStore.kt`, `SettingsStore.kt`, `PushRegistrationStore.kt`（零 Store 间互相引用） | 全量 `StateFlow` 状态源 |
| **L2.5 `shared.workspace`, `shared.pairing`, `shared.serverconnect`** | `WorkspaceOverlayEntry.kt`, `FilePreviewPane.kt`, `FilePreviewFormattedBody.kt`, `FilePreviewMediaBodies.kt`, `PdfPageViewer.kt`, `PdfDocumentHandle.kt`（与 `ToolSourcePane.kt` 共 7 文件）；`PairingSheet.kt`, `PairingStepBodies.kt`（2 文件）；`ServerConnectCard.kt`, `SavedServersSection.kt`, `ServerProbeResultCard.kt`（3 文件） | `CS-06`, `ENV-02`, `SET-01`, `SET-08` |
| **L3 `features.cloudspace`** | `CloudSpaceScreen.kt`, `CloudSpaceMasterTree.kt`, `CloudSpaceTreeBranch.kt`, `CloudSpaceDirectoryPane.kt`, `CloudSpaceBreadcrumbsBar.kt`, `CloudSpaceEntryRow.kt`, `CloudSpaceBatchBar.kt`, `CloudSpaceDialogs.kt`, `CloudSpaceDeleteConfirmDialog.kt`, `CloudSpaceEntryActionSheet.kt`, `CloudSpaceQuickJumpSheet.kt`, `CloudSpaceScreenOverlays.kt`, `CloudSpaceReferencesBar.kt`, `CloudSpaceUploadSheet.kt`, `CloudSpaceUploadHelpers.kt`, `CloudSpaceFormatters.kt`（16 文件） | `CS-01`~`CS-06` |
| **L3 `features.environments`** | `EnvironmentsScreen.kt`, `EnvironmentsMasterList.kt`, `EnvironmentDetailPane.kt`, `EnvironmentDetailHeader.kt`（含 `EnvironmentTerminalTabBody`）, `EnvironmentDisplayHelpers.kt`, `EnvironmentContextMenu.kt`, `EnvironmentFilesTab.kt`, `EnvironmentPortsTab.kt`, `EnvironmentLifecycleModals.kt`, `AnsiTerminalCanvas.kt`, `AnsiTerminalRenderer.kt`, `TerminalAccessoryBar.kt`, `TerminalKeyboardBridge.kt`（13 文件） | `ENV-01`, `ENV-03`~`ENV-08` |
| **L3 `features.settings`（主壳与公共 UI）** | `SettingsScreen.kt`, `SettingsMasterList.kt`, `SettingsDetailPane.kt`, `SettingsEditorRoutes.kt`, `SettingsEditorDrafts.kt`, `MochySaveBar.kt`（含 `MochySettingsGroup` 等公共控件）（6 文件） | `SET-00`, `SET-AND-04` |
| **L3 `features.settings`（账户、显示、功能、搜索、设备、用量）** | `AccountServersPage.kt`, `GeneralFeaturesPage.kt`, `AppearanceDisplayPage.kt`, `AppearanceAccentPicker.kt`, `WebSearchSettingsPage.kt`, `DevicesSettingsPage.kt`, `UsageStatsPage.kt`, `UsageBreakdownTable.kt`（8 文件） | `SET-01`~`SET-03`, `SET-07`~`SET-09`, `SET-AND-01`~`03` |
| **L3 `features.settings`（渠道与绑定）** | `ChannelsBindingsPage.kt`, `ChannelEditorSheet.kt`, `BindingSheet.kt`（3 文件） | `SET-04` |
| **L3 `features.settings`（模型与 Agent）** | `ModelsSettingsPage.kt`, `ModelEditorSheet.kt`, `ThinkingLadderField.kt`, `AgentSettingsPage.kt`, `AgentEditorSheet.kt`（5 文件；`features.settings` 共 22 文件） | `SET-05`, `SET-06` |
| **L4 `app`** | `LiveRunNotificationCoordinator.kt`, `MochyPushMessagingService.kt`（与 `MainActivity`、`AppContainer` 等共 8 文件） | `LU-01`~`LU-04` |

---

## §1 文件空间（Cloud Space）与多源 `FilePreviewPane`

> **能力门控（Capability Gate）**：一级导航「文件空间」标签严格受 `DeploymentCapabilities.showCloudSpaceTab`（经 `CapabilitiesStore.state`，对应 `GET /api/capabilities` 的 `cloud_space == true`）门控；首次连接未获缓存前默认隐藏防闪烁；切换服务器后若新服务端未启用 `cloud_space`，自动回落至「消息」标签。`COMPACT` 档（`width < 600dp || height < 480dp`）采用逐级目录压栈（支持 `PredictiveBackHandler` 退回上级）；`REGULAR` 档（`width ≥ 600dp && height ≥ 480dp`）在 `RegularWorkspaceShell`（位于 `statusBars`/`captionBar` 之下与 `navigationBars` 之上，统一施加 `8.dp` 外边距）内采用 **Scheme A Regular Liquid Glass 导航胶囊**（彻底移除桌面式左侧竖向导航轨；主列可见或 `<700dp` 覆层抽屉展开时，主列顶部与详情顶栏 `y = 8.dp` 齐平放置 `44.dp` 分段胶囊 `消息`/`空间`/`环境`/`设置` + `PanelLeft` 折叠按钮并省略主列冗余页标题；主列折叠或覆层收起时，详情顶栏左上内联呈现 `~84×44.dp` 紧凑导航胶囊）+ **支持按标签页独立折叠的目录树主列**（`<760dp` 宽 `256dp`、`760..1099dp` 宽 `284dp`、`≥1100dp` 宽 `308dp`；`<700dp` 倾向覆层，支持 `Ctrl/Meta+Shift+S` 与胶囊开关切换，遇垂直 `FoldingFeature` 时接缝吸附物理铰链）+ 右侧统一 `20.dp`（`MochyRadius.Xxl`）圆角详情主板（`tier == REGULAR_EXPANDED` 且避让铰链后的实测详情板宽 `≥ 760.dp` 时，`FilePreview` 以 `.inspector-sheet--inset` 二层同心抬起卡片停靠在 `20.dp` 详情玻璃主板右侧，`12.dp` 圆角、`start = 4.dp, top/end/bottom = 8.dp`、`tokens.inspectorSheet`、`Elev0`、零竖向分割线，`< 760.dp` 时退回全屏/抽屉覆层）。

### `CS-01` 三段式主目录树与记忆/技能快捷入口（`CloudSpaceMasterTree`）

- [x] **`CS-01` 三段式主目录树与记忆/技能快捷入口（`CloudSpaceMasterTree`）**
- **Web 基线**：`web/src/components/cloud-space/FileSpaceMasterTree.vue`、`FileSpaceTreeBranch.vue`、`fileSpaceState.ts`、`web/docs/design-system.md` §5。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`domain/workspace/CloudSpacePathRules.kt`, `features/cloudspace/CloudSpaceMasterTree.kt`, `CloudSpaceTreeBranch.kt`
- **精确布局、排序与交互规范**：
  - 顶栏：`COMPACT` 档显示 `MochyPageHeader(title = "文件空间")`（高 `52.dp`，水平内边距 `16.dp`）；`REGULAR` 档（`isRegularShell == true`）由主列顶部 Scheme A `44.dp` 分段导航胶囊展示 `"空间"`，省略冗余的 `MochyPageHeader("文件空间")`。
  - 主列表：`LazyColumn`（水平内边距 `8.dp`，底部留出悬浮底栏净空 `88.dp` + `navigationBars`），包含三大分组（组间 `20.dp`）：
    1. **分组 1 `位置`（右侧等宽副标 `space:/`）**：
       - 首行固定 `主目录`（`minHeight = 44.dp`，圆角 `6.dp`，左 `Home 17.dp tokens.ink3` + `主目录` `14sp tokens.ink` + 右 `/` `11sp` mono `tokens.ink3`）。
       - 递归目录树（`CloudSpaceTreeBranch`）：左侧 `44×44.dp` 展开热区（`ChevronDown 13.dp`，收起态旋转 `-90°`，展开态 `0°`；无子目录时留 `20.dp` 占位）；语义目录图标映射：`Documents -> FileText`、`Pictures -> Image`、`Projects -> Code2`、`Downloads -> Download`、`Uploads -> Upload`、`memories -> BookOpen`、`skills -> Zap`、其余 `Folder`（顶层 `17.dp`，子级 `15.dp`，`tokens.ink3`）。
       - **固定优先级排序（`sortSpaceEntries`）**：根目录下非隐藏文件夹严格按 `Documents, Pictures, Projects, Downloads, Uploads` 置顶，其余按 `Collator(Locale.CHINA)` 字典序；文件夹永远排在文件前；`.` 开头隐藏项排末尾。
       - 子级缩进：左外边距 `16.dp` + 内边距 `10.dp`，左缘画 `1.dp` 纵向两端渐隐引导线（`0% transparent -> 18%..82% tokens.line -> 100% transparent`）。
    2. **分组 2 `记忆与技能`（右侧等宽副标 `/.agents`，常驻显示不受隐藏开关影响）**：
       - `记忆`（`BookOpen 17.dp`，选中时图标与字升为 `tokens.accentInk`）→ 导航至 `.agents/memories`。
       - `技能`（`Zap 17.dp`）→ 导航至 `.agents/skills`。
    3. **分组 3 `隐藏目录`（右侧副标 `dot-prefix`）**：仅当 `showHidden == true` 且存在 `.` 开头根目录时显示，名称用 `12sp` 等宽 `tokens.ink2`。
  - **底栏固定开关**：顶边 `1.dp` 横向渐隐线，整行 `minHeight = 44.dp` 可点（`role = Role.Switch`），左 `显示隐藏文件`（`12sp tokens.ink2`），右 `MochySwitch(size = Small)`（点击触发 `tactile.modeToggle()`）。
  - **滑片选中态**：目录树切换目录时文字与图标不动，仅选中底板（`tokens.fill2` + `Elev0`）以布局弹簧平滑移位（`web/docs/motion.md` §4「文件导航」）。
- **API 绑定**：`GET /api/cloud-space/files?path={dir}&limit=100&offset={n}`，按代数 `directoryGeneration` 丢弃过期回包，瞬时失败保留上次树缓存。

### `CS-02` 目录详情、面包屑动效、搜索筛选与 SAF/相册分批直传（`CloudSpaceDetailPane`）

- [x] **`CS-02` 目录详情、面包屑动效、搜索筛选与 SAF/相册分批直传（`CloudSpaceDetailPane`）**
- **Web 基线**：`web/src/components/cloud-space/FileSpaceDetailView.vue`、`FileSpaceToolbar.vue`、`useFolderUpload.ts`、`cloudSpaceApi.ts`、`web/docs/motion.md` §4「文件导航」。
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R2-07`（SAF 多文件/目录树与 Photo Picker 接入 `upload-plan` 直传管线）
- **目标文件**：`features/cloudspace/CloudSpaceDirectoryPane.kt`, `CloudSpaceBreadcrumbsBar.kt`, `CloudSpaceUploadSheet.kt`, `CloudSpaceUploadHelpers.kt`
- **精确布局、动效与批量上传协议**：
  - **工具栏（`minHeight = 44.dp`，水平内边距 `12.dp`）**：
    - 左侧：`44×44.dp` 返回圆钮（手机端推入子页时显示，支持跟手预测式返回）+ 横向弹性滚动面包屑（根 `~` + `/ segment` 逐段按钮，末段 `12sp/500 tokens.ink`，父段 `12sp/400 tokens.ink2`；进入子目录新段从右侧滑入，退回上级多余段向右滑出淡去，共同父路径保持原位）+ `44×44.dp` 复制路径钮（复制 `space:/...`，`1.8s` 绿勾反馈）+ 上下文徽章（`.agents/memories` 显 `记忆`、`.agents/skills` 显 `技能`、其他隐藏路径显 `隐藏`）。
    - 右侧 4 枚 `44×44.dp` 透明图标圆钮（`18.dp` 图标，常态透明，按压 `tokens.fill2`）：① 搜索开关（`Search`）；② 多选开关（`CheckSquare`）；③ 新建文件夹（`FolderPlus`）；④ 上传（`Upload`，弹出浮层菜单：`选择文件 (SAF)` `OpenMultipleDocuments`、`选择文件夹 (SAF)` `OpenDocumentTree`、`选择照片与视频` `PickMultipleVisualMedia`）。
  - **防抖搜索栏**：展开高 `40.dp` `MochySurfaceInput`（圆角 `8.dp`），占位随路径切换：`搜索记忆…` / `搜索技能…` / `筛选文件…`，输入 `260ms` 防抖请求服务端 `q` 参数并重置 `page = 1`。
  - **分批预签名上传管线（`FolderBatchUploader`）**：
    1. 流式计算所选 `Uri` 文件大小、MIME 与 SHA-256 / MD5 摘要（`ContentResolver.openInputStream` 分块读取，零整文件驻留内存），按每批 `<= 1000` 个请求 `POST /api/cloud-space/upload-plan` `{ path, files: [{ rel, size, md5?, sha256?, content_type? }] }`。
    2. 对响应中 `status == "upload"` 的条目并发池（上限 `4` 路）无凭据 `PUT` 至 `upload_url`（携带返回 `headers`；若无直传或对象存储网络不可达，自动回退 `POST /api/cloud-space/files` `multipart/form-data`）；`status == "unchanged"` 秒传跳过。
    3. 批次完成后调用 `POST /api/cloud-space/commit` `{ object_ids }` 提交落库，刷新当前目录并递增 `treeRevision`。
    4. 上传期间工具栏下展示圆角 `8.dp` `tokens.fill1` 进度卡：顶行左 `正在上传 {done}/{total}`（`12sp tokens.ink`）、右 `{pct}%`（`12sp tabular-nums tokens.ink2`），底行 `4.dp` 胶囊进度条（`tokens.fill2` 轨 + `tokens.accent` 填充）；若有失败项在 `tokens.dangerSoft` 错误条提示 `{failed} 个文件上传失败`，完成触发 `tactile.runEnded(failed == 0)`。
  - **表头静止与目录切换方向感**：非纯会话目录显示表头（容器宽 `< 440.dp` 隐去修改时间，`< 340.dp` 隐去大小）；切换目录时表头静止，下方列表进入子目录从 `+12.dp` 右侧滑入、返回上级从 `-12.dp` 左侧滑入（`MochyMotion.layout`），数据到达按 `50ms`（最多 5 档）错峰显现。
  - **底栏分页**：高 `32.dp`，左 `共 N 项`（有隐藏项附 ` · M 项隐藏`，搜索态写 `匹配 N 项`），`total > 100` 时右侧显示 `44×44.dp` 翻页钮与 `{page}/{totalPages}`。

### `CS-03` 文件条目行、多选批量移动/删除操作栏与 `@space` 引用入对话

- [x] **`CS-03` 文件条目行、多选批量移动/删除操作栏与 `@space` 引用入对话**
- **Web 基线**：`web/src/components/cloud-space/FileSpaceEntryRow.vue`、`useUploadTitle.ts`、`web/docs/design-system.md` §5。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/cloudspace/CloudSpaceEntryRow.kt`, `CloudSpaceBatchBar.kt`
- **精确布局与批量/引用交互**：
  - **条目行（`minHeight = 48.dp`，圆角 `6.dp`）**：
    - 隐藏条目常态 `alpha = 0.8f`；类型着色图标（`17.dp`）：文件夹/`Uploads` 用 `tokens.accentInk`、图片用 `tokens.okInk`、代码/CSV/JSON 用 `tokens.runInk`、Markdown/文档用 `tokens.ink2`。
    - **会话目录双行规则**：若条目含 `session_tree` 且会话标题不同于目录名，第一行以 `14sp tokens.ink` 显示最新会话标题，第二行以 `11sp` mono `tokens.ink3` 显示 UUID（超长中间省略并固定保留末尾 8 位），且不占大小与日期列；若当前目录全是会话目录则自动隐去列表表头。
    - **单行 8 项操作菜单**（右侧 `44×44.dp` `MoreVertical` 圆钮或长按行触发 `tactile.contextMenuLift()` 唤出 `.workspace-popover` 菜单）：
      1. `打开目录` / `预览`
      2. `引用到当前对话`（仅文件：向活跃聊天输入框注入 `@space` / `space:/{path}` 文件引用芯片并自动切至「消息」标签聚焦输入框）
      3. `下载`（仅文件：`GET /api/cloud-space/files/{id}/download-url` 下载并通过系统分享或 `DownloadManager` / SAF 保存）
      4. `复制真实路径`（写入 `space:/{path}`）
      5. `重命名`
      6. `移动到…`
      7. `多选`（进入多选模式并勾选本行）
      8. 分隔线 + `删除`（`tokens.dangerInk`）
  - **多选批量操作栏（`CloudSpaceBatchBar`）**：
    - 进入多选模式后，每行左导平滑展开 `18×18.dp`（圆角 `4.dp`）复选框，点击整行切换勾选并触发 `tactile.branchSwitchTick()`。
    - 页面底部悬浮 `.workspace-popover` 胶囊操作栏（圆角 `16.dp`，`Elev2`，高 `52.dp`，水平外边距 `16.dp`）：左侧 `已选 N 项`（`12sp/500 tokens.ink`）+ `全选`/`取消全选` 链接；右侧动作按钮：`引用`（将已选文件批量作为 `space:/...` 引用推入聊天输入框）、`移动…`（打开批量目标目录弹窗逐项迁移并汇总结果）、`删除`（`.Danger` 按钮，合并拉取 `/delete-impact` 引用影响预检后执行批量删除）、以及关闭多选 `X` 钮。

### `CS-04` 新建/重命名/移动弹窗与 `409 delete_impact_changed` 漂移保护（`CloudSpaceModals`）

- [x] **`CS-04` 新建/重命名/移动弹窗与 `409 delete_impact_changed` 漂移保护（`CloudSpaceModals`）**
- **Web 基线**：`web/src/components/cloud-space/FileSpaceModals.vue`、`useFileSpaceActions.ts`。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/cloudspace/CloudSpaceDialogs.kt`, `CloudSpaceDeleteConfirmDialog.kt`, `CloudSpaceEntryActionSheet.kt`, `CloudSpaceScreenOverlays.kt`
- **精确契约与安全校验**：
  - **新建文件夹**：`POST /api/cloud-space/folders` `{ path }`（名称上限 `128` 字，禁含 `/`）。
  - **重命名 / 移动到**：`POST /api/cloud-space/{entries|folders}/{id}/move` `{ dest_path }`（上限 `256` 字）；`移动` 模式在输入框下方提供 4 枚快捷目录胶囊 `Documents/`、`Pictures/`、`Projects/`、`Downloads/`，点击自动拼入 `{dir}/{name}`。
  - **带会话引用预检的删除确认**：
    - 弹窗打开立即请求 `GET /api/cloud-space/{folders|entries}/{id}/delete-impact` → `{ affected_files, session_count, total_refs, sibling_copies, impact_token }`；加载期间显示 `正在检查会话引用…` 并禁用确认钮。
    - `total_refs > 0` 时明确警示：`该目录内有 {affected_files} 个文件被历史会话引用（共 {total_refs} 处引用），删除后这些对话将无法再查看，仍要删除？`（单文件写 `有 {session_count} 个会话引用了此文件…`），确认按钮文案升为实心红 `.DangerSolid` **`仍要删除`**；`sibling_copies > 0` 时展示 `tokens.fill1` 提示 `另有 {sibling_copies} 份副本使用相同内容，删除此项不会影响其他副本。`
    - 删除请求：`DELETE /api/cloud-space/{folders|entries}/{id}?force={total_refs > 0}&impact_token={impact_token}`；若服务端返回 **HTTP `409`（`error == "delete_impact_changed"`）**，不关闭弹窗，立即用响应体最新 `impact` 刷新统计并弹出琥珀色警示条（`tokens.warnSoft`/`tokens.warnInk`）`引用状态已更新，请核对上方提示后重新确认删除。`

### `CS-05` 跨会话文件引用条 `CloudSpaceReferencesBar`

- [x] **`CS-05` 跨会话文件引用条 `CloudSpaceReferencesBar`**
- **Web 基线**：`web/src/components/cloud-space/FileSpaceReferencesBar.vue`。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/cloudspace/CloudSpaceReferencesBar.kt`
- **精确布局与跳转**：嵌在 `FilePreviewPane` 正文下方、路径底栏上方（仅当 `isLoading || references.isNotEmpty()` 时渲染）；调用 `GET /api/cloud-space/entries/{id}/references`；顶行 `MessageSquare(12.dp)` + `被 N 处会话引用`（`11sp tokens.ink3`），下方 `FlowRow(spacedBy(6.dp))` 排布圆角 `6.dp` `tokens.fill1` 会话胶囊（`{title ?: "未命名会话"}` + `ArrowUpRight 12.dp`，最大宽 `208.dp`），点击触发 `tactile.branchSwitchTick()`、关闭预览并直跳对应 `branch_id`。

### `CS-06` 统一多源 `FilePreviewPane`（Markdown、行号代码、CSV/JSON、图片与原生 `PdfRenderer`）

- [x] **`CS-06` 统一多源 `FilePreviewPane`（Markdown、行号代码、CSV/JSON、图片与原生 `PdfRenderer`）**
- **Web 基线**：`web/src/components/file-preview/FilePreviewPane.vue`、`FilePreviewBody.vue`、`filePreviewApi.ts`。
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R2-07`（使用 Android 系统 `android.graphics.pdf.PdfRenderer` 零依赖原生渲染 PDF）
- **目标文件**：`shared/workspace/FilePreviewPane.kt`, `FilePreviewFormattedBody.kt`, `FilePreviewMediaBodies.kt`, `PdfPageViewer.kt`
- **精确三源加载与五类渲染规范**：
  - **容器与返回**：`COMPACT` 与 `REGULAR_MEDIUM` 档（以及避让铰链后的实测详情板宽 `< 760.dp` 时）退回 Layer-3 全屏/抽屉覆层（底色不透明 `tokens.plateSolid` 防透字，挂载 `PredictiveBackHandler` 与 `Esc` 支持逐级退回）；满足 **`tier == REGULAR_EXPANDED`（`width ≥ 1024dp && height ≥ 480dp`）且避让铰链后的实测详情板宽 `≥ 760.dp`** 时，**`Messages`、`CloudSpace` 与 `Environments` 三个目的地均在 `20.dp` 避让铰链后的详情玻璃主板右侧以 `.inspector-sheet--inset` 二层同心抬起卡片停靠 `FilePreview`（以及 `Messages` 上的 `ToolSource`）**（宽 `360–440.dp`，按详情板 `42%` 钳位；`12.dp` 圆角 `MochyRadius.Lg` = `20 - 8`，外层内边距 `start = 4.dp, top = 8.dp, end = 8.dp, bottom = 8.dp`，表面 `tokens.inspectorSheet`、降透明 `tokens.raisedSolid`，阴影 `Elev0`，零描边零竖向分割线；停靠态 `isDocked = true` 下 `FilePreviewPane` 使用 `Color.Transparent` 背板、关闭 `PredictiveBackHandler` 缩放、页头不放左侧 `←` 返回箭头而改为右侧 `✕` 关闭按钮），拖拽收窄至 `< 760.dp` 时无缝退回全屏/抽屉覆层。
  - **48dp 顶栏**：左显示文件名（`14sp/500 tokens.ink`）与副行 `{文件空间|会话附件|工作区} · {size}[ · {encoding}]`（`11sp tokens.ink3`）；右侧 `44×44.dp` 动作圆钮：`引用`（文件空间源显示，注入 `space:/...` 至聊天）、`格式化/源码`（Markdown/CSV/JSON 切换）、`自动换行`（代码/文本切换，激活态 `tokens.accentFill1`/`tokens.accentInk`）、`复制`（`1.5s` 绿勾）、`下载/分享`、`关闭 X`。
  - **三源 HTTP/Range 分片管线**：
    1. `CloudSpace`：先取 `GET /api/cloud-space/files/{id}/download-url`（缓存至 `expiresAt - 30s`），直连 URL 支持 `Range: bytes=0-262143`（`256 KB` 分片，上限 `2 MB`）；失败失效缓存并回退 `GET /api/cloud-space/files/{id}/content`。
    2. `Environment`：`GET /api/environments/{envId}/files/content?path={path}`（二进制上限 `50 MB`，超限提示 `文件过大，请下载后查看`）。
    3. `Attachment`：`GET /api/branches/{branchId}/attachments/content?ref={ref}`。
    - 文本编码嗅探：优先严格 UTF-8（兼容分片边界半截多字节），回退 UTF-16LE/BE 与 `Charset.forName("GB18030")`。
  - **六类专属内容渲染器**：
    1. **Markdown**：默认渲染 `MochyMarkdownText(compactDocumentStyle = true)`（采用对齐 Web `prose-sm` 的紧凑文档标题字级 `H1 18 / H2 16 / H3 14 / H4+ 13sp`、`FontWeight.SemiBold (600)`、`6.dp` 块间距，行内 `**bold**` 严格取 `600` SemiBold；可一键切源码行号视图）。
    2. **代码与纯文本（`FilePreviewCodeBody`）**：双列布局——左 `44.dp` 右对齐 `tabular-nums` 行号列（`tokens.ink3`，不可被文本选区选中）+ 右 `13sp/20sp` 等宽语法高亮代码（支持横向滚动或自动换行、分片底栏 `{loaded} / {total}` + `加载更多`）。
    3. **CSV / TSV 表格（`FilePreviewCsvJsonBody`）**：解析 RFC 4180 引号转义，冻结首行表头（`tokens.fill1`），双向虚拟滚动网格 + 单归属 `0.5.dp tokens.line` 单元格线，顶栏可切回原始文本。
    4. **JSON 结构化视图（`FilePreviewCsvJsonBody`）**：2 空格缩进语法着色 + 可折叠对象/数组节点（标注 `{N keys}` / `[N items]`）+ 一键复制子树路径或切原始文本。
    5. **图片**：双指捏合缩放 `1x..5x`、双击 `2x` 切换、平滑平移。
    6. **PDF 原生渲染（`PdfPageViewer`）**：将下载/缓存的 PDF 写入 `context.cacheDir` 临时文件并以 `ParcelFileDescriptor.MODE_READ_ONLY` 打开 **`android.graphics.pdf.PdfRenderer`**；在 `LazyColumn` 中按页测量宽高比，使用单线程互斥渲染队列 + `LruCache<Int, Bitmap>` 按视口宽度乘以当前捏合缩放倍率（`1x..4x`）高清光栅化页面（白底托纸 + 页间 `8.dp` 阴影缝 + 右上角胶囊页码 `当前页 / 总页数`），关闭或切文件时确定性 `close()` 释放 native 句柄，**零 WebView、零第三方 `.so` 体积膨胀**。

---

## §2 环境（云端沙箱、已配对电脑、配对向导与 `terminal.v1` 原生终端）

> **能力门控**：一级导航「环境」标签受 `DeploymentCapabilities.showEnvironmentsTab`（经 `CapabilitiesStore.state`，对应 `machinesEnabled || sandboxes.isNotEmpty()`）门控；可见期间每 `15s` 静默轮询 `GET /api/environments`，每 `30s` 推进本地时钟重算休眠与清理倒计时。`COMPACT` 档（`width < 600dp || height < 480dp`）采用单列推入详情与 `PredictiveBackHandler` 返回；`REGULAR` 档（`width ≥ 600dp && height ≥ 480dp`）在 `RegularWorkspaceShell`（位于 `statusBars`/`captionBar` 之下与 `navigationBars` 之上，统一施加 `8.dp` 外边距）内采用 **Scheme A Regular Liquid Glass 导航胶囊**（彻底移除桌面式左侧竖向导航轨；主列顶部放置 `44.dp` 分段胶囊并省略主列冗余 `MochyPageHeader("环境")`；主列折叠或覆层收起时详情顶栏左上内联呈现 `~84×44.dp` 导航胶囊）+ **支持按标签页独立折叠的环境主列**（`<760dp` 宽 `256dp`、`760..1099dp` 宽 `284dp`、`≥1100dp` 宽 `308dp`；`<700dp` 倾向覆层，支持 `Ctrl/Meta+Shift+S` 与胶囊开关切换，遇垂直 `FoldingFeature` 时接缝吸附物理铰链）+ 右侧统一 `20.dp`（`MochyRadius.Xxl`）圆角详情主板（`tier == REGULAR_EXPANDED` 且避让铰链后的实测详情板宽 `≥ 760.dp` 时，环境文件预览 `FilePreview` 以 `.inspector-sheet--inset` 二层同心抬起卡片停靠在 `20.dp` 详情玻璃主板右侧，`12.dp` 圆角、`start = 4.dp, top/end/bottom = 8.dp`、`tokens.inspectorSheet`、`Elev0`、零竖向分割线，`< 760.dp` 时退回全屏/抽屉覆层），支持指针悬停与右键菜单。

### `ENV-01` 三段式环境主列表（`EnvironmentsMasterList`）

- [x] **`ENV-01` 三段式环境主列表（`EnvironmentsMasterList`）**
- **Web 基线**：`web/src/components/environments/EnvironmentsMasterList.vue`、`EnvironmentMasterRow.vue`、`envDisplay.ts`、`web/docs/design-system.md` §8「环境详情」。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/environments/EnvironmentsMasterList.kt`
- **精确三分组结构与状态文案**：
  1. **`我的电脑`**（`computers.isNotEmpty()` 时显示，`host` 本机置顶 + 已配对电脑去重排列）：
     - 每行 `minHeight = 48.dp`，圆角 `6.dp`：左 `Laptop(18.dp, tokens.ink3)`；主列首行显示 `name.ifBlank { hostname }`（`14sp tokens.ink`）+ `本机` / `默认` 中性芯片（`MochyBadge`）；次行显示 `StatusLamp(state = if (online) StatusLampState.Ok else StatusLampState.Offline)` + **`DeviceOsTag`**（`13.dp` 填充剪影 Apple / Windows / Linux + `macOS · arm64` 芯片，不收缩，后方主机名才截断）。
     - `pairing == true` 时组末附 `+ 添加设备` 动作行（`14sp/500 tokens.accentInk`）。
  2. **`虚拟环境`**（部署支持 `sandboxes` 或已有常驻工作区时显示）：
     - `workspaces.isEmpty()` 时渲染 **0-VM 虚线邀请行**（`1.dp` 虚线 `tokens.lineStrong`，圆角 `6.dp`，左 `+` `tokens.accentInk` + `新建工作区`）。
     - 常驻工作区行：左 `Server(18.dp)`，首行名称（默认 `工作区` 或 `工作区 · {id前6位}`，多于 1 个工作区时默认项标 `默认` 芯片）；次行 `StatusLamp` + 状态与资源文案：
       - 有活跃占用（`active_holds` 非空）：**蓝灯呼吸 `Running`** + 占用原因（如 `对话运行中、终端会话`）；
       - 运行中空闲：**绿灯 `Ok`** + `运行中 · 30m 后休眠`；
       - 已休眠：**琥珀灯 `Warn`** + `已休眠`；
       - 若后端报告了运行时配额，显示 `2 核 CPU · 4 GiB 内存`（缺失哪项省哪项，全缺则收起该行）。
  3. **`临时环境 (N)`**（`ephemerals.isNotEmpty()` 时显示，顶置 `1.dp` 渐隐线，默认折叠，选中项在其中时自动展开）：
     - 子行标题 `临时沙箱 · {sourceTitle}`，休眠后次行显示清理倒计时 `已休眠 · Xm 后清理` / `即将清理`。

### `ENV-02` 三步电脑配对向导 `PairingSheet`（安装命令、`ABCD-EFGH` 与轮询上线）

- [x] **`ENV-02` 三步电脑配对向导 `PairingSheet`（安装命令、`ABCD-EFGH` 与轮询上线）**
- **Web 基线**：`web/src/components/environments/PairDeviceModal.vue`、`machineApi.ts`、`web/docs/behavior/settings.md` §6。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`shared/pairing/PairingSheet.kt`, `PairingStepBodies.kt`
- **精确三步状态机与 API 契约**：
  - 承载于 `MochySheetScaffold`（`20.dp` 顶圆角 `.workspace-popover` 半屏/自适应抽屉，标题 `添加设备`，关闭时递增 `openGeneration` 立即取消所有在途请求与轮询协程）。
  - **Step 1（安装命令 + 配对码输入）**：
    - 拉取 `GET /api/machines/install` → `{ download_url }`（失败时说明原因并保留下方配对码输入框可用）；提供一键切换 `macOS / Linux`（`curl -fsSL {dl}/install.sh | sh -s -- --server {server} --download-url {dl}`）与 `Windows` PowerShell 命令块 + `44×44.dp` 复制钮。
    - 配对码输入框：`MochySurfaceInput`（等宽大写 `letterSpacing = 1.5sp`，关闭自动纠错，`PairCodeFormatter` 自动过滤非字母数字并在满 8 位时格式化为 `ABCD-EFGH`）+ `下一步` 主按钮。
  - **Step 2（主机指纹核对与命名）**：
    - 请求 `GET /api/machines/pair/{ABCD-EFGH}`（或深链 `mochy://pair?token=...` 走 `GET /api/machines/pair?token={token}`）获取 `{ hostname, os, arch, fingerprint }`。
    - 双列圆角 `8.dp` `tokens.fill1` 信息卡展示 `主机名`、`系统架构`、`设备指纹`（等宽完整折行）；经深链进入时顶部醒目提示 `仅在你刚刚于该电脑运行了 mochy 时确认。确认后，挂载该设备的会话可在此电脑执行命令。`；可选填写自定义 `设备名称`（占位 `hostname`，上限 `64` 字）；底栏 `上一步` + `确认添加`。
  - **Step 3（提交确认与 `3s × 60` 上线轮询）**：
    - 调用 `POST /api/machines/pair/confirm` `{ code? | token?, name }`；随后每 `PAIR_POLL_MS = 3000ms` 轮询一次 `GET /api/machines`（上限 `PAIR_POLL_MAX = 60` 次），展示旋转指示器与 `请在电脑终端输入 y 确认配对`（深链写 `正在连接…`）；一旦检测到新设备 ID 出现，立即刷新 `GET /api/environment/default`、触发 `tactile.runEnded(true)`、关闭抽屉并自动选中该新设备。

### `ENV-03` & `ENV-04` 环境详情页头、休眠/唤醒、`409 world_busy` 保护与 `文件 | 终端 | 预览入口` 分段

- [x] **`ENV-03` 电脑详情页头、离线提示与 0-VM 空引导卡（`EnvironmentDetailPane` + `ComputerDetailHeader`）**
- [x] **`ENV-04` 工作区/临时沙箱顶栏、休眠唤醒与 `409 world_busy` 占用解析（`WorkspaceHeaderBar`）**
- **Web 基线**：`web/src/components/environments/EnvironmentDetailView.vue`、`ComputerDetailSection.vue`、`WorkspaceHeaderBar.vue`、`EnvironmentModals.vue`。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/environments/EnvironmentDetailPane.kt`, `EnvironmentDetailHeader.kt`, `EnvironmentDisplayHelpers.kt`, `EnvironmentLifecycleModals.kt`
- **精确布局与生命周期接口**：
  - **0-VM 空引导卡**：居中圆角 `12.dp` `tokens.fill1` 卡片，`48.dp` `tokens.accentFill1` 图标盒 + `还没有工作区` + `.Primary` `创建工作区`（调用 `POST /api/environments` `{ confirm_additional_persistent: false }`）。
  - **电脑详情头（`ComputerDetailHeader`）**：显示名称、`本机`/`默认电脑` 徽章、`DeviceOsTag`、`StatusLamp` + `在线`/`离线`、`{hostname} · 最后在线 X 分钟前`；非本机右侧 `44×44.dp` 更多菜单含 `设为默认电脑`（`PUT /api/environment/default` `{ machine_id }`）、`重命名`（`PATCH /api/machines/{id}`）、`断开并解绑`（`DELETE /api/machines/{id}`，经解绑确认框）；电脑离线时保留下方分段栏并在内容区居中提示 `电脑已离线，连接后可使用文件和终端。`
  - **工作区与临时沙箱头（`WorkspaceHeaderBar`）**：
    - 标题旁显示状态灯与运行/休眠文案，次行展示 `{cpu} 核 CPU · {memory} 内存`（缺失则省略）。
    - 常驻工作区右侧：主动作钮（运行中为 `Moon` + `休眠` `POST /api/environments/{id}/sleep`；休眠中为 `Play` + `唤醒` `POST /api/environments/{id}/wake`）+ 更多菜单（`重命名`、`配置与规格…` `PATCH /api/environments/{id}/spec`、`启动脚本设置…`、`新建另一个工作区…` `confirm_additional_persistent: true`、`销毁环境…` `DELETE /api/environments/{id}?confirm=true`，**常驻工作区销毁弹窗强制要求勾选 `确认永久销毁此工作区` 复选框才解锁红色销毁钮**）。
    - 临时沙箱右侧：`所属对话`（跳回 `sourceBranchId`）+ `.Danger` `立刻销毁`。
    - **`409 world_busy` 保护**：休眠请求返回 HTTP `409` `{ error: "world_busy", active_holds: [...] }` 时，将 `run/bg_exec/monitor_stream/monitor_clock/terminal/preview_ws/io` 映射为中文占用原因展示在顶栏下方 `tokens.dangerSoft` 横条中，保持本地运行态不变。
  - **三页签分段栏**：左对齐按字宽排布 `MochyPillToggle`：`文件`、`终端`、以及仅当 `!isComputer || activeEnv.machinePreview == true` 时显示第 3 项 `预览入口`（有活跃预览时写 `预览入口 (N)`），按 `envId` 记忆上次停留的子页签。

### `ENV-05` 远端环境文件浏览器 `EnvironmentFilesTab`

- [x] **`ENV-05` 远端环境文件浏览器 `EnvironmentFilesTab`**
- **Web 基线**：`web/src/components/environments/EnvironmentFilesTab.vue`、`containerApi.ts`。
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R2-07`
- **目标文件**：`features/environments/EnvironmentFilesTab.kt`
- **精确契约与交互**：
  - 环境休眠时居中渲染 `Moon` 图标盒 + `环境已休眠` + `.Primary` `唤醒并浏览文件` 一键唤醒并自动拉取根目录。
  - 初始根目录：已配对电脑取 `work_dir`（空回退 `/`），常驻工作区取 `/workspace`，临时沙箱取 `/tmp/work`。
  - 列表接口：`GET /api/environments/{targetId}/files?path={dir}&limit=100&cursor={cursor?}` → `{ current_path, parent_path, entries, next_cursor, truncated }`；提供面包屑 + 复制路径、本地关键字筛选、SAF 文件上传（`POST /api/environments/{targetId}/files` `multipart/form-data` `file` 字段，`120s` 超时）、下拉刷新、底部 `加载更多` 游标分页；点击文件直接打开 `CS-06` `FilePreviewPane(source = Environment)`，长按/菜单支持 `预览`、`复制路径`、`下载`。

### `ENV-06` WebSocket `terminal.v1` 纯原生 VT100/ANSI 真彩终端与快捷辅助键栏

- [x] **`ENV-06` WebSocket `terminal.v1` 纯原生 VT100/ANSI 真彩终端与快捷辅助键栏**
- **Web 基线**：`web/src/components/container-terminal/ContainerTerminalView.vue`、`ContainerTerminalPane.vue`、`EnvironmentTerminalTab.vue`、`terminalApi.ts`。
- **分类**：`ANDROID-NATIVE-R1` + `ANDROID-NATIVE-R2`（零 WebView / 零 `xterm.js`，纯 Kotlin VT100/ANSI 解析引擎 + Compose `Canvas` 高帧率字符网格 + 软键盘上方专业终端辅助键条）
- **目标文件**：`domain/workspace/AnsiVtBuffer.kt`, `AnsiVtGridScreen.kt`, `AnsiVtSgrParser.kt`, `transport/api/TerminalSessionClient.kt`, `stores/TerminalSessionStore.kt`, `features/environments/EnvironmentDetailHeader.kt`（`EnvironmentTerminalTabBody`）, `AnsiTerminalCanvas.kt`, `AnsiTerminalRenderer.kt`, `TerminalAccessoryBar.kt`
- **精确 WebSocket `terminal.v1` 协议契约（`TerminalSessionClient`）**：
  1. 预检 `GET /api/environments/{containerId}` 确认 `state == "running"`。
  2. 通过 OkHttp `newWebSocket` 连接 `wss://{host}/api/environments/{containerId}/terminal?cols={cols}&rows={rows}`（HTTP 部署为 `ws://`；`cols` 钳位 `2..500`，`rows` 钳位 `1..300`），携带 Bearer / Cookie 认证头与**必选子协议头 `Sec-WebSocket-Protocol: terminal.v1`**。
  3. **上行帧**：键盘与粘贴产生的 UTF-8 字节流一律以 **Binary Frame（`ByteString`）** 发送（超过 `64 KB` 按 `64 KB` 分块发送）；画布网格行列变化（`40ms` 防抖）以 **Text Frame** 发送 JSON `{"type":"resize","cols":C,"rows":R}`。
  4. **下行帧**：收到 **Binary Frame** 直接喂入 `AnsiVtBuffer` 增量字节流（妥善处理跨帧拆开的 UTF-8 多字节与 CSI 转义序列）；收到 **Text Frame** 解析服务端控制消息：
     - `{"type":"ready"}` → 状态置 `Ready` 并立即回发一次当前精确 `resize`；
     - `{"type":"exit","exitCode":N}` → 状态置 `Exited(N)` 并向屏幕缓冲区追加 `\r\n[Process exited with code N]`；
     - `{"type":"error","message":"..."}` → 状态置 `Error(msg)` 并在顶栏下展示 `tokens.dangerSoft` 错条。
  5. **会话保活与释放规则（`TerminalSessionStore`）**：活跃的终端 WebSocket 连接与历史滚回缓冲由应用级 `TerminalSessionStore` 托管，**在切换主标签页、切换环境子页签、`COMPACT ↔ REGULAR` 布局切换重挂以及 Compact 档返回环境列表页期间均保持存活不中断**（重挂同一运行中环境且认证作用域 `(serverId, userSub)` 不变时直接复用连接并保留阅读位置，仅原本跟随最新输出时自动滚底）；**仅在**显式点击重连、切换到不同环境、目标容器休眠/停止、环境销毁/电脑解绑，或账号/服务器作用域变更时，发送标准 WebSocket Close Code `1000`（`"terminal tab closed"`）断开并释放会话。
- **纯 Kotlin VT100/ANSI 引擎与 Compose `Canvas` 渲染器（`AnsiVtBuffer` + `AnsiTerminalCanvas`）**：
  - **视觉容器**：固定深炭凹井 `tokens.terminal`（`oklch(0.129 0.042 264.695)` ≈ `#0F1117`，明暗主题下恒定深色不随预设色相变化，圆角 `12.dp`）；`38.dp` 顶栏（左 `StatusLamp` `Connecting->StatusLampState.Warn / Ready->StatusLampState.Ok / Exited->StatusLampState.Offline / Error->StatusLampState.Danger` + `shell` + 当前路径，右 `44×36.dp` 重连钮）；底部状态提示条（`❯ 点击终端输入命令` + `UTF-8 · connected`）。
  - **终端转义序列完备集**：
    - 标准流控与光标：`CR`/`LF`/`BS`/`TAB`/`BEL`、CSI 光标定位（`CUP H/f`, `CUU A`, `CUD B`, `CUF C`, `CUB D`, `CHA G`, `VPA d`）、擦除屏幕/行（`ED J`, `EL K`, `ECH X`）、增删行与滚动区（`DECSTBM r`, `IL L`, `DL M`, `SU S`, `SD T`）、光标显隐（`?25h/?25l`）、应用光标键模式（`DECCKM ?1h/?1l`）、括号粘贴模式（`?2004h/?2004l`）、**主屏幕与备用屏幕缓冲区无缝切换（`?1049h` / `?1049l`，支持 `vim`、`htop`、`less`、`tmux` 全屏交互）**。
    - **色彩与字形属性（SGR）**：粗体、暗淡（dim）、斜体、下划线、反显（inverse）、隐藏、**标准 ANSI 16 色（`30–37`/`40–47`/`90–97`/`100–107`）、xterm 256 色调色板（`38;5;n` / `48;5;n`）与 24-bit Truecolor 真彩色（`38;2;r;g;b` / `48;2;r;g;b`）**；默认前景色 `#E5E7EB`、闪烁竖条光标 `2.dp` `#93C5FD`、长按拖拽选区背景 `#334155`。
    - **安全过滤**：显式拦截并吞掉 OSC `0` / `2` / `8` / `52` 序列（严禁远端恶意输出篡改客户端剪贴板或注入外部伪造链接）。
    - **性能与手势**：环形缓冲区保留 `5000` 行历史回滚（`scrollback = 5000`），宽字符（CJK 双列宽）精确占 2 格；支持垂直惯性回滚查看历史、双指捏合实时缩放等宽字号（`10sp..18sp`，默认 `13sp`，行高 `1.25×`，缩放后自动重算 `cols × rows` 并防抖发 `resize`）、长按选词复制；通过自定义 `PlatformTextInputModifierNode` / `InputConnection` 对接 Android 软键盘与物理外接键盘。
- **软键盘上方快捷辅助键栏（`TerminalAccessoryBar`）**：
  - 当终端获得输入焦点时，紧贴 `WindowInsets.ime` 顶缘渲染 `40.dp` 高横向滚动玻璃键条（`.workspace-popover`）：
  - 按键序列：`ESC`、`TAB`、`CTRL`（粘滞锁存键：点一次高亮 `tokens.accentFill1` + `tokens.accentInk` 并触发 `tactile.branchSwitchTick()`，与下一次字母键合成 `0x01..0x1A` 控制码后自动复位；双击常驻锁定）、`ALT`（粘滞合成 `ESC + key`）、`↑`、`↓`、`←`、`→`（按 `DECCKM` 发送 `ESC [ A..D` 或 `ESC O A..D`，支持长按连发）、`/`、`-`、`|`、`~`、`粘贴`（读取剪贴板，若开启 `?2004h` 自动包裹 `\e[200~...\e[201~`）。
  - 当前终端承载于「环境」目的地的 `EnvironmentTerminalTabBody`（`EnvironmentDetailHeader.kt`）中；从聊天工具卡/会话面板以 Layer-3 多标签全屏覆盖层（`WorkspaceOverlayEntry`）打开终端，以及 Flip 水平 `HALF_OPENED` 半开桌面姿态（`isTabletopHalfOpened == true`）下将终端字符画布居于折痕上半屏、`TerminalAccessoryBar` 与输入区落于下半屏的上下分屏布局，均列为后续规划。

### `ENV-07` 活跃端口预览列表与 Custom Tabs 安全票据打开（`EnvironmentPreviewsTab`）

- [x] **`ENV-07` 活跃端口预览列表与 Custom Tabs 安全票据打开（`EnvironmentPreviewsTab`）**
- **Web 基线**：`web/src/components/environments/EnvironmentPreviewsTab.vue`、`containerApi.ts`。
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R2-06`
- **目标文件**：`features/environments/EnvironmentPortsTab.kt`
- **精确布局与接口**：
  - 顶栏右侧 `+ 暴露端口`（`.Quiet` 按钮）；展开圆角 `12.dp` `tokens.fill1` 新建表单：`端口号`（数字键盘校验 `1..65535`）、`初始路径`（默认 `/`，校验 `/` 开头）、`标题（可选）` → `POST /api/environments/{targetId}/previews` `{ target_kind: "sandbox" | "local_host", port, initial_path, title? }`。
  - 列表请求 `GET /api/environments/{targetId}/previews`（电脑目标附 `?target_kind=local_host`）：有效卡片铺 `tokens.fill1` 底 + 绿灯 + 标题 + `:{port}{path}` 等宽芯片 + 每 `30s` 刷新的剩余时间；已过期卡片透明底 + `1.dp tokens.line` 描边 + `已过期`。
  - 操作按钮：
    - `打开预览`：调用 `POST /api/environments/previews/{previewId}/open-ticket` 换取一次性隔离代理 `{ url, expires_at }`，按「设置 › 功能 › 外部链接」偏好通过 **Android Custom Tabs（`CustomTabsIntent`）** 或系统默认浏览器打开。
    - `复制`：签发票据 URL 写入系统剪贴板并显 `2s` `已复制`。
    - `停止`：`DELETE /api/environments/previews/{previewId}` 撤销暴露。

### `ENV-08` 环境管理五类模态框（`EnvironmentModals`）

- [x] **`ENV-08` 环境管理五类模态框（`EnvironmentModals`）**
- **Web 基线**：`web/src/components/environments/EnvironmentModals.vue`、`containerApi.ts`。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/environments/EnvironmentLifecycleModals.kt`
- **精确五类弹窗表单与安全契约**（统一承载于 `20.dp` 圆角工作区玻璃模态卡，`maxWidth = 360.dp`，内边距 `20.dp`）：
  1. **重命名（`Rename`）**：标题 `重命名设备` / `重命名环境`，`MochySurfaceInput`（上限 `64` 字），提交发 `PATCH /api/machines/{id}` 或 `PATCH /api/environments/{id}` `{ name }`。
  2. **配置与规格 / 启动脚本（`Spec` / `Startup`）**：多档位部署显示 `规格档位`（`capability_tier`）与 `资源配置`（`default -> 默认规格` / `heavy -> 高性能规格`），下附 3 行等宽 `启动命令（唤醒时执行）`（占位 `例如：~/.mochy/on-start.sh`），提交发 `PATCH /api/environments/{id}/spec` `{ capability_tier?, profile?, startup_cmd }`。
  3. **新建工作区（`CreateWorkspace`）**：可选名称（占位自动递增 `工作区` / `工作区 2`）+ 可选规格档位与资源配置，提交发 `POST /api/environments` `{ name?, capability_tier?, profile?, confirm_additional_persistent: true }`。
  4. **销毁环境确认（`DestroyWorkspace`）**：标题 `销毁「{name}」？`；常驻工作区说明 `永久删除此工作区及其磁盘数据，无法恢复。` 并**强制要求勾选自定义 `18×18.dp` 复选框行 `确认永久销毁此工作区`** 后才启用 `.DangerSolid` `销毁` 按钮（临时环境无需勾选）；提交发 `DELETE /api/environments/{id}?confirm=true`。
  5. **解绑电脑确认（`UnpairMachine`）**：标题 `解绑「{name}」？`，说明 `解绑后该设备立即断开，需重新配对才能使用。`，主钮 `.DangerSolid` `确认解绑` → `DELETE /api/machines/{id}`。

---

## §3 设置（Web 全部 9 大分区 + Android 原生专属能力）

### `SET-00` 设置主从导航框架、浮动 `MochySaveBar`、未保存拦截与本机时区同步

- [x] **`SET-00` 设置主从导航框架、浮动 `MochySaveBar`、未保存拦截与本机时区同步**
- **Web 基线**：`web/src/components/chat/SettingsList.vue`、`SettingsPanel.vue`、`SettingsPages.vue`、`SaveBar.vue`、`ConfirmDialog.vue`、`useUnsavedGuard.ts`、`settingsEntry.ts`、`web/docs/behavior/settings.md` §1–§2。
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R1`（`PredictiveBackHandler` 接入未保存拦截与层级返回）
- **目标文件**：`features/settings/SettingsScreen.kt`, `SettingsMasterList.kt`, `SettingsDetailPane.kt`, `SettingsEditorRoutes.kt`, `MochySaveBar.kt`
- **精确导航、编辑与同步契约**：
  - **自适应主从壳（三档契约）**：`COMPACT` 档（`width < 600dp || height < 480dp`）单列推入子分区（一级页隐藏返回钮由底部 Dock 导航，二级及更深子页顶栏左带 `44×44.dp` 返回钮并支持边缘预测式返回）；`REGULAR` 档（`width ≥ 600dp && height ≥ 480dp`）在 `RegularWorkspaceShell`（位于 `statusBars`/`captionBar` 之下与 `navigationBars` 之上，统一施加 `8.dp` 外边距）内采用 **Scheme A Regular Liquid Glass 导航胶囊**（彻底移除桌面式左侧竖向导航轨；主列顶部放置 `44.dp` 分段胶囊并省略主列冗余 `MochyPageHeader("设置")`；主列折叠或覆层收起时详情顶栏左上内联呈现 `~84×44.dp` 导航胶囊）+ **支持按标签页独立折叠的 `SettingsMasterPane`（`SettingsMasterList.kt`）主列**（`<760dp` 宽 `256dp`、`760..1099dp` 宽 `284dp`、`≥1100dp` 宽 `308dp`；`<700dp` 倾向覆层，支持 `Ctrl/Meta+Shift+S` 与胶囊开关切换，遇垂直 `FoldingFeature` 时接缝吸附物理铰链）+ 右侧统一 `20.dp`（`MochyRadius.Xxl`）圆角详情主板（详情板内结构化设置详情表单统一居中限宽 `672.dp`，与 iOS `672pt` 对齐；顶部 `y = 8.dp` 导航条与详情页头齐平，初始默认展示 `账户` 或 `功能`，折/展无损保留分区与子路由）。
  - **从聊天一键直达（`settingsEntry`）**：从聊天输入框菜单或会话面板点「管理」进入设置时，Agent 模式若选中已保存预设则直达 `agents/{id}`，否则直达当前 `models/{modelId}`（未选或已删则落到模型列表）。
  - **即时生效 vs 浮动 `MochySaveBar`**：
    - 开关（`MochySwitch`）、单选（`MochyPillToggle` / 单选行）、复选框与拖拽排序（`DragReorderList`：长按 `36×44.dp` 手柄起手触发 `tactile.contextMenuLift()`，跨过邻行中线换位触发 `tactile.thinkingDetent()`，靠近滚区上下缘自动滚屏）一律**立即提交服务端**；失败绝不吞错，回滚原值并在页内报错。
    - 文本输入与复合表单字段（名称、URL、API Key、提示词、压缩阈值、思考档位梯）攒在本地草稿，有变更时从底部安全区上方 `16.dp` 沿 `MochyMotion.pop` 弹出 `.workspace-popover` **`MochySaveBar`**（圆角 `16.dp`, `Elev2`, 最大宽 `480.dp`：左 `有未保存的修改` 或红字校验错，右 `放弃`/`取消` `.Ghost` + `保存`/`添加` `.Primary`）。
    - **`dirty` 离开守卫**：存在未保存草稿时，点击返回、切换分区、切换底部 Dock 标签或触发系统 `PredictiveBackHandler` 均弹出 `MochyConfirmDialog`（标题 `放弃未保存的修改？`；新建页点 `取消` 直接退回不弹窗）。
    - **`justCreated` 新建标亮**：新建渠道、模型或 Agent 成功后返回列表，自动滚至新行并以 `tokens.mark.copy(alpha = 0.14f)` 底色高亮 `600ms` 后在 `900ms` 内渐隐（仅播一次）。
    - **`StoreSyncOverlay`**：模型/渠道目录后台重同步期间，仅在设置详情面板 `52.dp` 页头下方覆盖轻模糊同步遮罩防编辑冲突，**严禁在聊天页覆盖遮罩**。
    - **前台时区同步**：每次进入主界面或从后台恢复前台时，比对 `ZoneId.systemDefault().id` 与 `GET /api/user/time-zone`，不一致时自动 `PUT /api/user/time-zone` `{ time_zone }`。

### `SET-01` 分区 1 — 账户与多服务器连接管理（`账户` + `已连接服务器`）

- [x] **`SET-01` 分区 1 — 账户与多服务器连接管理（`账户` + `已连接服务器`）**
- **Web 基线**：`web/src/components/chat/SettingsList.vue`、`SettingsPanel.vue`（`account`）、`auth.ts`；多服务器契约对齐总纲 `ANDROID-NATIVE-R2-06`。
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R2-06`
- **目标文件**：`features/settings/AccountServersPage.kt`, `shared/serverconnect/SavedServersSection.kt`, `ServerConnectCard.kt`, `transport/auth/CustomTabsAuthLauncher.kt`, `KeystoreCredentialStore.kt`
- **精确布局与多服务器 PKCE 状态机**：
  - **主列表顶部账户行**：开启多用户鉴权时渲染可点行（`40.dp` 圆形头像 `GET /api/user/{sub}/avatar?v={ver}`，失败回退 `tokens.accentFill1` 首字母圆标 + 用户名 + 可选 `管理员` 徽章 + 邮箱/当前服务器地址 + `ChevronRight`）；单机未开鉴权（`identity == "none"`）渲染不可点静态行（`User 20.dp` + `本地用户` / `多用户认证未启用`）。
  - **账户详情页**：居中 `64×64.dp` 圆形头像按钮（点击拉起 Android Photo Picker `PickVisualMedia(ImageOnly)`，校验 MIME ∈ `{png, jpeg, gif, webp}` 且 `<= 5 MB` 后 `POST /api/user/avatar`，超限或格式不符显 `4s` 红字 `仅支持 PNG、JPEG、GIF、WebP 格式` / `文件大小不能超过 5MB`）+ 姓名 + 邮箱 + 全宽淡红 `.Danger` `退出登录` 按钮（经 `MochyConfirmDialog` 确认后依次执行：`DELETE /api/push/devices/{deviceId}` → `LiveRunNotificationCoordinator.endAll()` → `POST /api/auth/logout` → 清除 `KeystoreCredentialStore` 当前服务器凭据）。
  - **多服务器管理组（`已连接服务器`，`SavedServersSection` + `ServerConnectCard`）**：
    - 列出已保存的所有服务器档案 `(serverId, origin, displayName, userSub)`，当前活跃项铺 `tokens.fill2` + `Elev0` + 右侧 `Check(16.dp, tokens.accent)`；多于 1 台服务器时右侧带 `40×40.dp` `Trash2` 移除钮（二次确认）；末行 `+ 添加服务器`（`tokens.accentInk`）打开 `ServerConnectCard` 抽屉。
    - **添加与登录流**：支持官方默认服务器快捷入口或输入任意自部署地址 → 请求 `GET {origin}/api/capabilities` 探测 `{ form, identity, push }`（若 `identity == "local"` 桌面单机进程态，展示 `tokens.warnSoft` 友好说明阻断；若 `builtin` 或 `oidc`，在 `domain.auth.PKCE` 生成 32 字节密码学随机 `code_verifier` 与 `S256` `code_challenge`，通过 **Android Custom Tabs / `AuthTabIntent`** 拉起 `/api/identity/authorize` 或 `/api/oidc/login`，回调 `mochy://auth/callback` 由 `AuthCallbackActivity` 换取令牌并以 Android Keystore 硬件级 `AES/GCM/NoPadding` 存入 `KeystoreCredentialStore`）。
    - **原子切服隔离**：切换 `(serverId, userSub)` 时，`AppContainer` 原子取消旧账号下全部 L2 Store 的 `CoroutineScope`、断开旧 SSE/WebSocket、清空内存态并挂载新账号隔离缓存，零跨服串号；侧栏顶栏多服务器切换胶囊**仅当 `servers.size > 1` 时显示**。

### `SET-02` 分区 2 — 显示与外观（`显示`：9 预设 + 自定义 OKLCH 色盘、预览卡与 `ANDROID-NATIVE-R2-09` 裁剪）

- [x] **`SET-02` 分区 2 — 显示与外观（`显示`：9 预设 + 自定义 OKLCH 色盘、预览卡与 `ANDROID-NATIVE-R2-09` 裁剪）**
- **Web 基线**：`web/src/components/chat/SettingsPanel.vue`（`display`）、`palette.ts`、`web/docs/design-system.md` §1 & §5。
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R2-09`
- **目标文件**：`features/settings/AppearanceDisplayPage.kt`, `AppearanceAccentPicker.kt`
- **精确三组布局、色盘引擎与零死开关契约**：
  - 顶部内嵌一张实时渲染的迷你气泡对话预览卡（左一句助手气泡，采用左上 `topStart = 4.dp` 开口尾角 + 工具状态刻度；右一句用户染色气泡，采用右下 `bottomEnd = 4.dp` 尾角），用户切换主题、色点或阴影时零延迟实时反馈。
  - **分组 1 `外观`**：
    1. `主题`：`MochyPillToggle`（`Sun` `浅色` / `Moon` `深色` / `Monitor` `跟随系统`，默认 `跟随系统`）。
    2. `主题色`：渲染 Web 全量 **9 枚官方 OKLCH 预设色点**——`violet`（紫 `H=286`，默认）、`indigo`（靛蓝 `H=264`）、`steel`（钢蓝 `H=240`）、`pine`（松绿 `H=168`）、`champagne`（香槟金 `H=66, L=0.76, C=0.07`）、`rose`（绯红 `H=10`）、`berry`（莓红 `H=345`）、`iris`（鸢尾 `H=318`）、`graphite`（石墨 `H=0, neutral=true`）+ **第 10 枚 `自定义` 彩虹色环钮**（点开 OKLCH 色相环 `0°..360°` + Hex 输入抽屉，提取目标色相喂入同一个 `MochyPalette.derivePalette` 引擎，自动满足全站 `4.8:1` / `4.65:1` WCAG 对比度拟合，绝不产生不可读野生色！）。每枚色点触控区 `36×36.dp`、内圆 `20×20.dp`（`1.dp tokens.line` 内边），选中态套 `2.dp tokens.ink` 外环并触发 `tactile.branchSwitchTick()`。
    3. `浅色风格`：`MochyPillToggle`（`清透` 默认 / `经典`），实时切换 `windowColors` 暖色衰减增益，深色模式下仍可修改并保存。
    4. `界面阴影`：`MochySwitch`（`showShadow`，关闭时清空 `Elev0/Card/Elev1/Elev2/Bubble/Notice/Peek`，保留凹槽 `Well`、接触影与运行发光）。
    5. `移动端样式`：`MochyPillToggle`（`沉浸` 默认 / `卡片`）。
    6. `会话列表`（副文 `紧凑模式下，每项仅显示一行`）：`MochyPillToggle`（`标准` / `紧凑`）。
    7. `子任务会话`（副文 `由 Agent 启动的会话是否出现在会话列表`）：`MochyPillToggle`（`显示` / `隐藏`）。
    8. `运行状态样式`（副文 `会话运行时使用头像光圈或普通转圈提示`）：`MochyPillToggle`（`光圈` / `普通转圈`）。
    9. `会话面板样式`（副文 `右上角会话面板以侧栏或磁贴浮层打开`）：`MochyPillToggle`（`侧栏` / `磁贴`）。
    - **显式省略项（`ANDROID-NATIVE-R2-09`）**：**严禁**渲染 Web 的 `右侧悬停会话`（`conversationPeek`）与 `文件预览样式`（`fileInspectorStyle`，由三档自适应外壳自动调度：满足 `tier == REGULAR_EXPANDED` 且避让铰链后的实测详情板宽 `≥ 760.dp` 时，在 `Messages`、`CloudSpace` 与 `Environments` 统一以 `.inspector-sheet--inset` 二层同心抬起卡片停靠在 `20.dp` 详情玻璃主板右侧（`12.dp` 圆角、`start = 4.dp, top/end/bottom = 8.dp`、`tokens.inspectorSheet`、`Elev0`、零竖向分割线），低于 `760.dp` 时退回全屏/抽屉 `FilePreviewPane`）两项在移动端无实际作用的开关；`PreferenceModels` 仍保留字段序列化默认值（`true` / `"inset"`）。
  - **分组 2 `消息阅读`**：
    10. `次要长内容`（副文 `控制思考过程等辅助内容的展开方式`）：`MochyPillToggle`（`始终展开` / `自动折叠`）。
    11. `思考标题`：`MochyPillToggle`（`简洁` / `带标题`）。
    12. `消息时间`：`MochySwitch`（绑定 `!hideTimestamp`）。
  - **分组 3 `工具调用`**：
    13. `工具调用样式`：`MochyPillToggle`（`简洁` / `经典`）。
    14. `合并工具调用`（副文 `连续调用以一组摘要展示`）：`MochySwitch`（`mergeToolCalls`）。
    15. `流式工具自动展开`（副文 `展开末尾连续运行中的工具，各自完成或出现其他消息后自动收起`）：`MochySwitch`（`autoExpandStreamingTools`）。
  - 窄屏规则：容器宽 `< 420.dp` 时，带 `MochyPillToggle` 的行自动转为上下左对齐堆叠（间距 `8.dp`），带 `MochySwitch` 的行保持左右同行。

### `SET-03` 分区 3 — 通用与功能（`功能` + `渠道切换与路由策略` + Android 触感/微音效/通知）

- [x] **`SET-03` 分区 3 — 通用与功能（`功能` + `渠道切换与路由策略` + Android 触感/微音效/通知）**
- **Web 基线**：`web/src/components/settings/features/FeaturesPage.vue`、`FeaturesRoutingPage.vue`、`RoutingPolicySection.vue`、`MemoryModelSetting.vue`、`TitleModelSetting.vue`、`ImageModelSetting.vue`。
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R2-02/03/05`
- **目标文件**：`features/settings/GeneralFeaturesPage.kt`
- **精确四组开关与二级路由策略契约**：
  1. **`智能与能力`**（关联子行关闭时**原地灰化禁用不卸载**，页面 0 高度跳动）：
     - `Agent 记忆`（`GET/PUT /api/memory/settings`）+ 子行 `记忆模型`（开弹窗选模型，首项 `默认`；关闭时副文 `开启记忆后可选`；有 `retry_at` 时提示 `记忆整理暂停中，将于 HH:mm 自动重试`）。
     - `会话标题总结` + 子行 `标题总结模型`（过滤文本输出模型，首项 `默认（跟随对话模型）`）+ `默认画图模型`（过滤 `outputsImage` 模型，首项 `自动`；均绑定 `GET/PUT /api/model/settings`）。
  2. **`渠道与路由`**：单行下钻入口 `渠道切换与路由策略`（右侧显示 `自动切换` / `手动切换`），推入 `FeaturesRoutingPage`：
     - `渠道切换`：`MochyPillToggle`（`自动` / `手动`）；
     - `路由与首字响应策略`（`GET/PUT /api/routing-policy`）：`缓存粘性窗口`（`sticky_ttl_sec`）、`慢首字响应阈值`（`slow_ttft_sec`，`0` 为关闭）、`慢首字处理方式`（`提示手动切换` / `自动切换`，当阈值为 `0` 或全局手动切换时原地灰化说明原因）、`首字超时红线`（`first_frame_timeout_sec`，开启时强制校验 `> slow_ttft_sec`）。
  3. **`本设备`（融合 Android 原生反馈、通知与时区）**：
     - **`推送与实时进度通知`**：展示 Android 13+ `POST_NOTIFICATIONS` 系统授权态、Android 16 API 36 `canPostPromotedNotifications()` Live Updates 晋升权限态、以及服务端推送状态（`capabilities.push`）；未授权提供 `开启运行完成与提问提醒`（触发运行时权限请求），被拒提供 `前往系统通知设置`（拉起 `Settings.ACTION_APP_NOTIFICATION_SETTINGS`）。
     - **`触感反馈`**：`MochySwitch`（默认 `true`，控制 `TactileEngine` 8 类语义边界 `VibrationEffect`，关闭后 100% 静默）。
     - **`环境微音效`**：副文 `自动遵循静音模式，不打断音乐或播客` + `MochySwitch`（默认 `true`，控制 `AmbientSoundEngine` `USAGE_ASSISTANCE_SONIFICATION` 合成微音）。
     - **`外部链接`**：`MochyPillToggle`（`应用内打开` Custom Tabs / `系统浏览器`）。
     - **`时区同步`**：只读或一键重同步展示当前已同步至服务端的 IANA 时区（如 `Asia/Shanghai`，`GET/PUT /api/user/time-zone`）。
  4. **`隐私与诊断`**：`参与体验改进计划`（`GET/PUT /api/experience/consent`，未加载完成前严格锁定开关，绝不伪造默认勾选）。

### `SET-04` 分区 4 — 模型目录与规格（`模型`）

- [x] **`SET-04` 分区 4 — 模型目录与规格（`模型`）**
- **Web 基线**：`web/src/components/settings/models/ModelsPage.vue`、`ModelDetailPage.vue`、`ModelCardHeader.vue`、`ModelRoutes.vue`、`ModelCompactionSection.vue`、`ThinkingLadderField.vue`、`ModelAdvancedSection.vue`、`web/docs/behavior/settings.md` §4。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/settings/ModelsSettingsPage.kt`, `ModelEditorSheet.kt`, `ThinkingLadderField.kt`, `SettingsEditorDrafts.kt`
- **精确布局与核心交互契约**：
  - **模型列表页（`ModelsListPage`）**：顶右 `+ 添加模型`；同时含对话与画图模型时渲染 `对话 N | 画图 M` 页签（搜索 `> 8` 个模型时跨类检索）；每行支持左侧手柄拖拽排序（`POST /api/catalog/reorder`），展示 `36.dp` `ModelAvatar`、名称、可用渠道摘要或琥珀色 `sendProblem` 不可发提示、以及右侧上下文窗口标签（如 `200K` / `画图`）；底部提供 `.Danger` `重置模型列表`（`POST /api/catalog/reset`，弹窗明确列出将被清理的无绑定自建模型）。
  - **模型详情页（`ModelDetailPage`）**：
    1. **负空间名片头（`ModelCardHeader`）**：圆角 `12.dp` `tokens.fill1` 卡片，`48.dp` `ModelAvatar` + 名称 + 只读等宽 ID 芯片 + 简介；已登记模型点 `编辑`（或直接点名称/简介）原地切入编辑态并独立发 `PATCH /api/catalog/{id}`（含乐观锁 `version`），新建态则随底部 `MochySaveBar` 一并 `POST /api/catalog`。
    2. **渠道故障转移优先级（`ModelRoutesSection`）**：绑定渠道 `> 1` 时提供 `跟随全局 | 单独排序` `MochyPillToggle`；切至 `单独排序` 亮出 `已单独排序` 品牌徽章与左侧拖拽手柄，松手即时保存该模型专属故障转移顺序；下方灰显未启用渠道并提供快捷启用开关。
    3. **上下文与甜点磁吸压缩（`ModelCompactionSection`，非纯生图模型）**：非内置 ID 可点 `参照规格`（`ReferenceSpecSheet`，读取 `GET /api/models/presets` 一键套用内置窗口、甜点线与思考梯；未知新模型未套参照时前置必填 `上下文窗口` 并支持 `POST /api/channels/probe` 自动探测）；压缩阈值三档 `推荐甜点 | 跑满窗口 | 自定义`——`自定义` 展开 `28.dp` 凹槽玻璃滑条（支持点击数值精确键入、滑入推荐甜点 **`±3%` 区间自动磁吸**并触发 `tactile.thinkingDetent()` + `推荐甜点` 徽章）。
    4. **高级折叠区与思考档位梯编辑器（`ModelAdvancedSection` + `ThinkingLadderField`）**：收起态展示窗口/思考档数/补充指令 3 枚摘要芯片（自定义项升为品牌色徽章）；展开后含 `ThinkingLadderField`（`2..10` 档凹槽圆钉编辑器：`off` 固定最左不可移不可改名，禁用保留词 `auto`，档名限小写字母/数字/`-`/`_` 原样下发，拖动换位触发 `tactile.thinkingDetent()`，支持一键 `恢复默认`）与 developer 角色 `补充指令`（支持一键填入官方优化模板）；页底 `.Danger` `删除模型`（删后重拉 `/api/channels` 更新未关联计数）。

### `SET-05` 分区 5 — 渠道与模型绑定（`渠道`）

- [x] **`SET-05` 分区 5 — 渠道与模型绑定（`渠道`）**
- **Web 基线**：`web/src/components/settings/channels/ChannelsPage.vue`、`ChannelPresetPicker.vue`、`ChannelNewPage.vue`、`ChannelDetailPage.vue`、`ChannelModelsPage.vue`、`BindingSheet.vue`、`channelRules.ts`、`modelMatch.ts`、`web/docs/behavior/settings.md` §3。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/settings/ChannelsBindingsPage.kt`, `ChannelEditorSheet.kt`, `BindingSheet.kt`, `SettingsEditorDrafts.kt`
- **精确 CRUD、探测测试与高置信绑定契约**：
  - **渠道列表页（`ChannelsListPage`）**：顶右 `+ 添加渠道`；按 `已启用 · 按顺序尝试`（支持拖拽排序 `POST /api/channels/reorder`）与 `未启用` 分组；每行 `32×32.dp` 圆角 `8.dp` 渠道方砖 `ChannelAvatar`（浅色带 `0.5.dp` 纸边）+ 名称 + 徽章（仅知名渠道且使用其官方原地址时标 `官方`；服务端下发渠道标 `服务端配置的渠道`）+ 次行（`{N} 个未关联` 琥珀告警 + `StatusLamp` + `{host} · {N} 个模型 · {格式}`，电脑离线等受阻时标 `{原因} · 将被跳过`）+ 右侧可用余额（`GET /api/channels/{id}/balance`，仅报可花余额，耗尽显 `余额不足`）+ 启用 `MochySwitch`；页底 `.Danger` `重置渠道`。
  - **预设网格与两步新建页（`ChannelPresetPickerPage` + `ChannelNewPage`）**：
    - 快速添加预设区（`ChannelsBindingsPage.kt`）使用 `FlowRow`（水平与垂直间距均为 `8.dp`）自然换行排布 `GET /api/channels/presets` 预设胶囊，并支持添加自定义服务渠道。
    - 新建两步页（`1 填写连接 — 2 选择模型` 随时可点互切）：通过**显式探测按钮**调用 `POST /api/channels/probe` 执行连通性测试与远端模型拉取，并在编辑 Base URL、接口格式、发送位置或 API Key 时立即失效陈旧探测结果与自动勾选状态（支持根据 Key 特征友好提示切换匹配厂商；`auth == "invalid"` 时绝不自动勾选任何模型；读不到远端列表时如实显示 `unreadReason` + `重试` + 固定次要入口 `从我的模型中选择` `OwnModelsSheet`，**绝不用本地目录冒充远端列表**）。
    - **高置信匹配不自动建模型**：仅对高置信匹配到用户既有模型的 ID 自动勾选（用户手动动过一次后不再覆盖），对不上的远端 ID 以「未关联」加入渠道（`POST /api/channels/{id}/unlinked`），绝不擅自污染聊天模型下拉框。
  - **渠道详情与原子绑定面板（`ChannelDetailPage` + `BindingSheet`）**：
    - 服务端渠道只读展示余额与模型；自有渠道提供 `BalanceCard` 刷新、连通性探测、多选接口格式（`GET /api/request-formats`）、各格式 `EndpointPreviewEditor` 请求地址实时预览（严格对齐后端规则，含 Gemini `{model}`/`{method}` 与保留 `alt=sse`）、请求发出位置（`服务器` vs `已配对电脑`）、单渠道路由覆盖（4 项折叠策略）、`图片内联发送` 开关、以及底部 `删除渠道`。
    - 点击任一绑定行弹出 `BindingSheet`：支持原地改写渠道内上游模型 ID、搜索关联既有模型或显式点「新建模型」、多格式渠道切换该绑定专属协议格式，点保存发单次原子 `PUT /api/channels/{id}/binding`（乐观锁 `version`）。

### `SET-06` 分区 6 — Agent 预设与能力配置（`Agent`）

- [x] **`SET-06` 分区 6 — Agent 预设与能力配置（`Agent`）**
- **Web 基线**：`web/src/components/settings/agents/AgentsPage.vue`、`AgentDetailPage.vue`、`ModelPickerSheet.vue`、`web/docs/behavior/settings.md` §4。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/settings/AgentSettingsPage.kt`, `AgentEditorSheet.kt`, `SettingsEditorDrafts.kt`
- **精确布局与稀疏覆盖/遮罩规则**：
  - **列表页（`AgentsListPage`）**：顶右 `+ 添加 Agent`，拖拽调整聊天菜单展示顺序（`POST /api/agents/reorder`）；每行 `36.dp` `AgentAvatar` + 名称 + `{模型名} · {思考档} · {N} 个工具`（若所指模型已删或无可用渠道，显示可点击琥珀色告警直跳模型选择）。
  - **新建/详情页（`AgentDetailPage`）**：
    - 顶置 `48.dp` `AgentAvatar` 实时摘要名片；
    - `基本`：`名称`（必填）+ `描述`（注 `主 Agent 分派子任务时据此选择。`）；
    - `模型`：**必填**（无站点默认模型概念；新建自动预填 `firstUsableModel`，点击弹 `ModelPickerSheet` 仅列 `supportsAgentTools` 模型；模型已删时阻止保存直至重选）+ 内联 `ThinkingControl`（模型无档位时原地写 `该模型无可选思考档位。`）；
    - `系统提示词`：组头右侧实时显示 `{count} 字`，`minHeight = 176.dp` 多行 `MochySurfaceInput`；
    - `工具 · 已选 X/Y`（`GET /api/tools` 2 列复选网格 + `全选/全不选`）与 `技能 · 已选 X/Y`（`GET /api/skills` 过滤 `!disable_model_invocation`）；
    - `记忆分区 · 已选 X/Y`（`GET /api/memory/sections`；当部署未开记忆或用户关闭全局记忆时，**整组原地灰化锁定不移除、不丢失已勾选项**；已不存在的旧分区灰显允许取消勾选）；
    - `执行环境`：`默认锁定环境` 开关（`envPolicy == "isolated"`，无沙箱部署时原地灰化锁定）；
    - 提交走底部 `MochySaveBar`（`POST /api/agents` / `PUT /api/agents/{id}` `{ version, spec }`），精确映射 HTTP `409 conflict`（`Agent 已被其他操作修改，请刷新后重试`）与 `409 name_taken`（`已有同名 Agent`）。

### `SET-07` 分区 7 — 网页搜索与抓取（`网页搜索`）

- [x] **`SET-07` 分区 7 — 网页搜索与抓取（`网页搜索`）**
- **Web 基线**：`web/src/components/settings/search/WebSearchSettings.vue`、`ProviderKeyGroup.vue`、`web/docs/behavior/settings.md` §5。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/settings/WebSearchSettingsPage.kt`
- **精确即时保存与只写共享 Key 契约**：
  - 绑定 `GET / PUT /api/tools/web-settings`（`PUT` 始终提交完整 `{ method, model, provider, fetch_method, fetch_provider, keys? }`，串行防并发乱序，服务端确认后单选对勾才落位）。
  - 五组扁平布局（当前方式未用到的下方子组**原地置 `alpha = 0.5f` 禁用，严禁卸载抽走造成布局跳动**）：
    1. `搜索方式`：`自动` / `模型搜索` / `搜索提供商` + 底部部署默认说明（如 `部署默认：Firecrawl` 或无默认回退说明）；
    2. `搜索模型`（`method == "model"` 激活）：限高 `240.dp` 单选列表，首项 `当前对话的模型`（`""`）+ 模型目录；
    3. `搜索提供商`（`method == "provider"` 激活，未选具体提供商前暂缓发 `PUT`）：按服务端返回顺序不加推荐标签列出各家 + 下方只写掩码 `API Key` 输入框与 `保存` 按钮（保存后清空输入框，仅显示 `ShieldCheck` + `已保存` + `清除` 链接发空串 `""`）；
    4. `抓取方式`：`自动` / `直接抓取` / `抓取提供商` + 部署抓取默认说明；
    5. `抓取提供商`（`fetch_method == "provider"` 激活）：与搜索提供商**按厂商共享同一把 Key 状态**（在抓取下为 Exa 存了 Key，搜索下的 Exa 同步显示 `已保存`）。

### `SET-08` 分区 8 — 设备管理（`我的设备`：已配对电脑 + 推送注册移动设备）

- [x] **`SET-08` 分区 8 — 设备管理（`我的设备`：已配对电脑 + 推送注册移动设备）**
- **Web 基线**：`web/src/features/machines/components/DevicesView.vue`、`web/docs/behavior/settings.md` §6。
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R2-05`
- **目标文件**：`features/settings/DevicesSettingsPage.kt`
- **精确布局与行内确认契约**：
  - **已配对电脑组**（共享 `EnvironmentsStore`，零重复状态）：顶右 `+ 添加设备` 在页内沿 `MochyMotion.layout` 平滑展开内联三步配对卡（逻辑同 `ENV-02`，配对成功顶部亮绿勾 `已添加 {name}`）；列出只读 `本机`（若存在）及全部已配对电脑（`8.dp StatusLamp` + 名称 + `DeviceOsTag` + `{hostname} · 当前在线 / 最后在线 X` + 右侧 `40×40.dp` `Pencil` 行内重命名与 `Trash2` 按钮）；点 `Trash2` **在行下平滑展开 `tokens.dangerSoft` 行内确认栏**（`撤销后该设备会立即断开，需重新配对才能使用。` + `取消` + `.DangerSolid` `确认撤销`，绝不弹系统弹窗）。
  - **本台移动设备推送登记卡**：展示当前 Android 客户端持久化 `deviceId`（前 8 位等宽标识）、推送通道状态（`已注册` / `系统通知未开启` / `服务端未配置推送`），提供一键 `重新同步推送令牌`（重发 `PUT /api/push/devices/{deviceId}`）与 `从此服务器注销推送`（`DELETE /api/push/devices/{deviceId}`）。

### `SET-09` 分区 9 — 用量统计（`用量统计`，管理员专属）

- [x] **`SET-09` 分区 9 — 用量统计（`用量统计`，管理员专属）**
- **Web 基线**：`web/src/components/chat/UsageStatsView.vue`、`usageStats.ts`、`usageApi.ts`。
- **分类**：`WEB-PIXEL-PARITY`
- **目标文件**：`features/settings/UsageStatsPage.kt`, `UsageBreakdownTable.kt`
- **精确门控、摘要卡片、趋势柱图与 7 列对账表**：
  - **管理员门控**：仅 `user.isAdmin == true` 在 `SettingsMasterPane`（`SettingsMasterList.kt`）显示入口；接口调用 `GET /api/admin/usage/summary?from={rfc3339?}&to={rfc3339?}`。
  - **时间范围与维度控制栏**：顶行左侧时间范围 `MochyPillToggle`（`近 7 天` / `近 30 天` / `全部`），右侧聚合维度 `MochyPillToggle`（`用户` / `模型`，切换维度在客户端内存瞬时重聚合）。
  - **Token 摘要卡片与每日柱状图（`UsageSummaryCards`）**：
    - 顶置紧凑 3 卡概览条（圆角 `12.dp` `tokens.fill1`）：`输入 / 缓存 Token`、`输出 Token`、`总调用 / 估算成本`（全 `tabular-nums`）；
    - 当响应包含按日序列（或选择 `近 7 天` / `近 30 天` 区间）时，渲染轻量 Compose `Canvas` 每日 Token 柱状图（输入 `tokens.accentFill2` + 输出 `tokens.accent` 堆叠圆角柱，触摸悬停浮显当日明细，`reducedMotion` 下免生长动画）。
  - **7 列等宽有线明细表**（设置中唯一保留 `0.5.dp tokens.edge` 行横线的密集数字表，支持横向平滑滚动）：
    - 列定义：`用户 / 模型`（模型行前挂 `20.dp` `ModelAvatar` + 等宽模型 ID，最大宽 `224.dp`）、`调用`、`输入`、`输出`、`总 token`、`约成本`（`$0.000`）、`失败`（`> 0` 用 `tokens.dangerInk`，`0` 用 `tokens.ink3`），全部右对齐千分位 `tabular-nums`。
    - `用户` 维度下每位用户先出一行 `36.dp` 高 `tokens.fill1` 底小计行（内部 `withPromotedQuietInk()`），其下左缩进 `28.dp` 列出该用户各模型明细；表尾固定 `合计` 行（`tokens.fill1` 底 + `tokens.edge` 顶线）；底附说明 `成本由后端按 token 粗略估算（固定单价表，仅供量级参考，非账单）。`

### `SET-AND-04` 版本号、后端提交短哈希与连接主机页脚

- [x] **`SET-AND-04` 版本号、后端提交短哈希与连接主机页脚**
- **Web 基线**：`web/src/components/chat/SettingsList.vue`（底部版本栏）、`systemApi.ts`。
- **分类**：`ANDROID-NATIVE-R2`（移除 Web Service Worker 强刷钮，替换为原生版本与排障复制）
- **目标文件**：`features/settings/SettingsMasterList.kt`
- **精确布局与契约**：设置主列表底部固定 `0.5.dp tokens.edge` 顶线，请求 `GET /api/health`（`3s` 超时，取 `{ version }` 前 7 位或 `"dev"`，失败显 `--`），居中单行渲染 `11sp` mono `tokens.ink3`：`v{versionName} ({versionCode}) · {backendHash} · {activeServerHost}`；轻点整行复制完整诊断摘要至剪贴板并触发 `tactile.branchSwitchTick()`。

---

## §4 Android 16 Live Updates（实时进度通知）与后台推送体系

> **架构落点**：`L0 domain.workspace.PushModels`（纯状态映射）→ `L1 transport.api.PushClient`（设备注册 REST）→ `L2 stores.PushRegistrationStore`（令牌同步与生命周期）→ `L4 app.LiveRunNotificationCoordinator` + `MochyPushMessagingService`（跨 Store 订阅 `ChatSessionStore`、`ConversationListStore` 与 `AppNavigationState`，在后台与锁屏实时投递 Android 16 `Notification.ProgressStyle` 晋升通知并执行前台同分支横幅抑制）。

### `LU-01` `/api/push/devices/{id}` Android 设备令牌注册与无 GMS 静默降级（`PushClient`）

- [x] **`LU-01` `/api/push/devices/{id}` Android 设备令牌注册与无 GMS 静默降级（`PushClient`）**
- **后端契约出处**：`internal/push/httpapi/httpapi.go`、`internal/push/domain/types.go`。
- **分类**：`ANDROID-NATIVE-R2-05`
- **目标文件**：`domain/workspace/PushModels.kt`, `transport/api/PushClient.kt`, `stores/PushRegistrationStore.kt`
- **精确 HTTP 端点、校验规则与生命周期**：
  - **持久化 `deviceId`**：首次安装在 `LocalPreferencesPersistence` 生成并固化一个 UUIDv4 字符串（`36` 字符，严格满足后端 `ParseDeviceID` 约束：`1..128` 位 `[A-Za-z0-9._-]`）。
  - **注册请求**：当用户已登录、`CapabilitiesStore.push == true`、且获取到有效推送令牌时，调用：
    - `PUT /api/push/devices/{deviceId}`
    - 请求 JSON（严格匹配 `decodeStrict` 三字段，禁止携带任何未知字段）：
      ```json
      {
        "platform": "android",
        "environment": "production",
        "device_token": "<32..512 位区分大小写 [A-Za-z0-9._:-] 令牌>"
      }
      ```
      （Debug 构建传 `"environment": "sandbox"`，Release 构建传 `"production"`；**严禁将 Android 推送令牌转小写**，完整保留原始大小写与冒号/连字符/下划线/点号；成功响应 `204 No Content`）。
  - **注销与切换**：退出登录或移除服务器时调用 `DELETE /api/push/devices/{deviceId}`（`204 No Content`）；令牌轮换或切换活跃服务器后自动重新 `PUT`。
  - **无 GMS / 模拟器零阻塞降级**：在未内置 Google Play Services 的国产 ROM、AOSP、GrapheneOS 或无签名开发构建上，获取远端推送令牌不可用时**必须 100% 静默捕获降级**，不弹报错、不重试刷屏，本地前台/后台存活期内的 `LiveRunNotificationCoordinator` 实时进度通知照常工作。

### `LU-02` Android 16 (API 36) `Notification.ProgressStyle` 晋升实时更新通知与 API 35 兼容回退

- [x] **`LU-02` Android 16 (API 36) `Notification.ProgressStyle` 晋升实时更新通知与 API 35 兼容回退**
- **Web / 跨端参考**：状态机对齐 `web/docs/behavior/runs.md` §5 & §9 及 `MochyToolNameCatalog`。
- **分类**：`ANDROID-NATIVE-R2-04`
- **目标文件**：`app/LiveRunNotificationCoordinator.kt`
- **精确通知通道、7 态映射与 API 36 `ProgressStyle` 规范**：
  - **双通知通道分离（严防刷屏震动）**：
    1. `mochy_live_runs`（名称 `Agent 实时运行进度`，`NotificationManager.IMPORTANCE_DEFAULT`，`setSound(null, null)`、`enableVibration(false)`、`setShowBadge(false)`）：专用于运行过程中的静默实时进度刷新与状态栏胶囊（Status Bar Chip）展示。
    2. `mochy_run_alerts`（名称 `提问待回复与运行完成提醒`，`NotificationManager.IMPORTANCE_HIGH`）：仅用于 `waitingQuestion`（模型提问/挂载审批到达）及用户不在前台观看该分支时的顶层运行完结（`succeeded` / `failed`）横幅唤醒。
  - **7 相位视觉与文案映射表**（工具名统一经 `L0 MochyToolNameCatalog` 转为中文动词，如 `编辑文件`、`运行命令`、`搜索网页`）：

| 相位 `RunLivePhase` | 状态栏短芯片 `shortCriticalText`（`<= 7` 字） | 通知主标题 | 通知正文 `contentText` | `ProgressStyle` 进度段与着色 | `ongoing` |
| --- | --- | --- | --- | --- | --- |
| `Thinking` | `思考中` | 会话标题（空回退 `对话`） | `正在思考…` | 第 1 段高亮（天蓝 `#3B82F6`），流动或脉冲 | `true` |
| `RunningTool` | `执行工具` | 会话标题 | `正在执行：{友好工具名}`（附参数短摘） | 第 2 段高亮（运行蓝 `#2563EB`）+ 当前步节点 Point | `true` |
| `Responding` | `回复中` | 会话标题 | `正在生成回复…` | 第 3 段推进（主题强调色 ARGB） | `true` |
| `WaitingQuestion` | `待回复` | `{会话标题} · 等待确认` | 具体第一问或挂载审批问题 | 琥珀/强调色驻留点 + 快捷动作钮 `打开回复` | `true` |
| `Succeeded` | `已完成` | `{会话标题} · 已完成` | 末条回复首句摘要（空回退 `运行已完成，轻点查看回复`） | `100%` 满段翡翠绿 `#16A34A` | `false` |
| `Failed` | `失败` | `{会话标题} · 运行失败` | `运行失败：{错误摘要}` | 停驻段绯红 `#DC2626` | `false` |
| `Cancelled` | — | — | 用户手动停止：立即 `notificationManager.cancel(notifId)` 撤下通知，不发完成提醒 | — | `false` |

  - **Android 16（`Build.VERSION.SDK_INT >= 36`）原生 Live Updates 构建细节**：
    - 使用系统 `Notification.ProgressStyle()`：配置三阶段 `ProgressStyle.Segment`（思考 / 工具执行 / 回复生成）及计划章节 `TodoWrite` 对应的 `ProgressStyle.Point` 节点（有明确计划步骤 `completed/total` 时 `setProgress` 精确映射百分比，纯自由流式时 `setProgressIndeterminate(true)` 且 `setStyledByProgress(false)`）。
    - 调用 `builder.setRequestPromotedOngoing(true)`（并在 `AndroidManifest.xml` 声明 `<uses-permission android:name="android.permission.POST_PROMOTED_NOTIFICATIONS" />`）、`builder.setOngoing(true)`、`builder.setShortCriticalText(shortChip)`，使通知在 Android 16 状态栏左上胶囊、锁屏置顶实时卡与 Always-On Display 上获系统级晋升展示。
    - **零耗电系统级计时器**：绑定 `builder.setWhen(startedAtEpochMillis).setShowWhen(true).setUsesChronometer(true)`（进入 `Succeeded`/`Failed` 终态时置 `setUsesChronometer(false)` 并在副标写入总耗时 `M:SS`），由 Android `SystemUI` 进程自行跳秒，**严禁在 App 进程开 1 秒定时器刷 `notify()`**！
    - 小图标 `setSmallIcon(R.drawable.ic_stat_mochy_agent)` 采用纯白单色透明底 `24×24dp` `AgentSymbol` 剪影矢量图（严禁放彩色圆底图标导致 Android 状态栏变白块）。
  - **Android 15（API 35）平滑回退**：当 `SDK_INT == 35` 或用户关闭应用的 `canPostPromotedNotifications()` 权限时，自动回退为同通道标准 Ongoing Chronometer 进度条通知（`builder.setProgress(...)` + 相同标题、工具中文名与深链动作）。
  - **多分支隔离与终态清理**：通知 ID 按 `branchId.hashCode()` 唯一映射（同一分支始终原地更新不堆叠多条，不同并发分支各自独立）；子 Agent 会话（`origin.parentTreeId != null`）不单独发通知（由父会话统一汇报）；登出或切服务器调用 `endAll()` 立即清空。

### `LU-03` 深链 `PendingIntent` 直跳目标分支（`mochy://branch/{branchId}`）

- [x] **`LU-03` 深链 `PendingIntent` 直跳目标分支（`mochy://branch/{branchId}`）**
- **分类**：`ANDROID-NATIVE-R2-04/05`
- **目标文件**：`app/LiveRunNotificationCoordinator.kt`, `MainActivity.kt`, `AppContainer.kt`
- **精确路由契约**：
  - 每条实时进度通知与后台推送提醒均绑定 `PendingIntent.getActivity(context, branchId.hashCode(), Intent(Intent.ACTION_VIEW, Uri.parse("mochy://branch/${Uri.encode(branchId)}")).setPackage(context.packageName).addFlags(Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP), PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE)`。
  - `MainActivity`（`launchMode="singleTask"`）在 `onCreate` 与 `onNewIntent` 中将 URI 交给 `AppContainer.handleDeepLinkUri(uriString)`：若鉴权已就绪，立即切至 `AppDockTab.MESSAGES` 并在当前导航栈原位打开目标 `branchId`（绝不重建整个进程或冲掉已在流的 SSE 连接）；若冷启动鉴权尚在初始化，存入 `AppNavigationSnapshot.pendingDeepLink`（`PendingDeepLink.Branch`）待首帧放行后立即跳转。

### `LU-04` 前台同分支横幅静默抑制与后台推送承接（`MochyPushMessagingService`）

- [x] **`LU-04` 前台同分支横幅静默抑制与后台推送承接（`MochyPushMessagingService`）**
- **Web 基线**：`web/docs/behavior/runs.md` §9「系统通知：正在看这个会话时不通知」。
- **分类**：`WEB-PIXEL-PARITY` + `ANDROID-NATIVE-R2-05`
- **目标文件**：`app/LiveRunNotificationCoordinator.kt`, `MochyPushMessagingService.kt`
- **精确抑制不变量（Active-Branch Foreground Suppression）**：
  - 前台可见与同分支判定由 `MainActivity` 生命周期跟踪（`onStart()` / `onStop()` 驱动 `AppContainer.setAppInForeground(Boolean)`，对应 `STARTED` 及以上可见态）与 `AppContainerWiring.observeLiveRunAndForegroundBranch()` 协同完成：通过 `resolveWorkspaceOverlayPresentation(metrics, navState).activeForegroundChatBranchId` 解析当前前台可见会话分支（要求 `selectedTab == AppDockTab.MESSAGES && !hasBlockingFullScreenOverlay`，含图库灯箱、配对表、全屏工作区覆层与全屏会话地图均未遮挡消息流），当 `isAppInForeground && activeForegroundChatBranchId == branchId` 时即判定用户正在观看该分支（同时兼容 Android 多窗口 / Multi-Resume 并排场景：Multi-Resume 下双窗均为 `RESUMED`，传统分屏下可见非焦点窗仍处于 `STARTED` 介于 `onStart`/`onStop` 之间——只要该分支在屏幕上可见，持续保持流式更新与前台同分支通知抑制判定）。
  - **前台同分支 100% 抑制规则**：
    1. 当用户正停留在 `branchId` 的聊天界面前台观看时，无论是本地 SSE 流触发的 `waitingQuestion` / `run_succeeded` / `run_failed`，还是远端推送服务送达的 `AlertMessage`（携带 `branch_id`、`run_id`、`kind`），**一律严禁弹出系统 Heads-up 悬浮通知横幅或播放系统通知提示音**（此时界面内已有 `TactileEngine` 触感、`AmbientSoundEngine` 完成和弦与 `AskUserCard` 原位展开）。
    2. 当用户正在前台观看分支 A（或停留在「文件空间 / 环境 / 设置」标签），而后台分支 B 进入 `waitingQuestion` 或顶层运行结束（`succeeded` / `failed`）时，正常经 `mochy_run_alerts` 发出通知，一触即切换至分支 B。
    3. 用户主动停止（`cancelled`）、发版迁移中断（`interrupted`）与子 Agent 分支运行结束，前后台一律不弹打扰横幅。

---

## §5 分册 04 规格核查汇总

| 章节 | 模块范围 | 规格项编号 | 合计项数 | 核心 Android 15/16 原生技术锚点 |
| --- | --- | --- | ---: | --- |
| **§1** | 文件空间 & 多源 `FilePreviewPane` | `CS-01` ~ `CS-06` | **6** | SAF 多文件/目录树 & Photo Picker → `upload-plan` 直传、多选批量栏、`@space` 引用、`409` 引用漂移保护、`android.graphics.pdf.PdfRenderer` 零依赖高清 PDF |
| **§2** | 环境、配对向导 & `terminal.v1` 终端 | `ENV-01` ~ `ENV-08` | **8** | 三段式主机/沙箱列表、`ABCD-EFGH` 配对轮询、`409 world_busy`、OkHttp `terminal.v1` 二进制帧 + 纯 Kotlin VT100/ANSI 16/256/Truecolor `Canvas` 终端 + IME 辅助键条、Custom Tabs 端口预览、五类生命周期弹窗 |
| **§3** | 全部 9 大设置分区 + Android 原生项 | `SET-00` ~ `SET-09`, `SET-AND-04` | **11** | Custom Tabs OAuth2 PKCE + Keystore AES-GCM 多服原子切换、9 预设 + 自定义 OKLCH 色盘、`ANDROID-NATIVE-R2-09` 零死开关裁剪、显式探测（编辑即失效旧结果）与原子绑定、甜点 `±3%` 磁吸滑条、思考档位梯、行内设备撤销、管理员 7 列用量表 + 每日柱图 |
| **§4** | Android 16 Live Updates & 后台推送 | `LU-01` ~ `LU-04` | **4** | `PUT /api/push/devices/{id}` (`platform="android"` 大小写保真)、API 36 `Notification.ProgressStyle` + `setRequestPromotedOngoing(true)` + 系统级 `Chronometer`、`mochy://branch/{id}` 深链、前台同分支横幅静默抑制 |
| **总计** | | | **29** | 全部目标文件满足 `<= 400` 行/文件、`<= 25` 文件/目录、`allowedFeatureEdges = []`、`raw_tokens = 0` |
