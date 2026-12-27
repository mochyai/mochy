# Mochy 三端统一设计与原生交互总纲（iOS / Android / PWA）

这篇是 Mochy **iOS 26+ 原生端、Android 15/16+ 原生端与 Web/PWA 端**之间的最高共同契约。目的很直接：

1. **三端品牌感高度统一**：用户在任何一个端打开 Mochy，看到的色彩、字体、光影材质、图标、消息气泡、工具卡、动效节奏与产品文案必须像同一个团队做出来的同一件作品。
2. **告别 PWA 权宜之计**：过去为了兼容浏览器和单页路由而在移动端做的妥协，在原生端一律回到操作系统第一性原理重做，真正用上原生路由栈、手势物理、实时磨砂光学、键盘联动与系统生态入口。
3. **差异只写在明文台账里**：三端只有在平台特色能力（如 iOS 26 Liquid Glass、Android 15/16 预测式返回与实时通知、桌面端多栏工作台）上允许不同；任何未登记的视觉、交互或能力差异一律视为漂移缺陷。

> 各端具体实现细则仍落在各自文档中，冲突时以本总纲的**跨端规则与最新令牌口径**为准：
> - Web / PWA：`web/docs/design-system.md`、`web/docs/motion.md`、`web/docs/behavior/`
> - iOS：`docs/ios-ui-spec.md`、`ios/AGENTS.md`
> - Android：`docs/android-ui-spec.md`、`android/AGENTS.md`

---

## 1. 三端共同不变的品牌灵魂（Invariant Brand Soul）

### 1.1 色彩、画布与表面层级（单一数学源：`web/src/shared/theme/palette.ts`）

所有端共用同一套 Ottosson OKLCH 派生算法，**严禁手调十六进制色值或使用系统默认紫/蓝主题**：

| 令牌 / 规则 | 统一口径（以最新 `origin/main` 为准） |
| --- | --- |
| **背景画布 `canvas`** | **均匀远距自然光纯色底**：浅色 `L=0.948`、深色 `L=0.158`。旧版三束椭圆径向窗光（`--light-key/ambient/shade`）已在 Web 主线退役，iOS 与 Android 同步收口为均匀 `canvas` 底，不再自绘径向光斑；光感只保留在 135° 定向高光切边、内凹滑槽与无色投影上。 |
| **工作区底板 `plate`** | 浅色 `L=0.99` @ **不透明度 `0.72`**（与 Web 对齐，不再用旧 `0.60`）；深色 `L=0.215` @ **`0.72`**。 |
| **代码井 `surfaceCode`** | 浅色 `m(0.32, 0.045, 0.45)`；深色 **`oklch(0 0 0 / 0.18)`**（与 Web 对齐，不再用旧 `0.26`），保证暗底代码井低于回复层但绝不黑穿聊天底板。 |
| **抬起输入层 `raised`** | 浅色 `0.996` @ `0.94`、深色 `0.294` @ `0.94`，**严格禁止加 backdrop 模糊**（防止成为上方弹出菜单的嵌套采样根）。 |
| **停靠检查器卡片 `inspectorSheet`** | 宽屏右侧第三栏（`.inspector-sheet--inset`）二层同心抬起卡片表面：浅色 `oklch(1 0 0 / 0.78)`、深色 `oklch(0.246 C H / 0.84)`；降透明模式退回不透明 `raisedSolid`。 |
| **9 套官方强调色预设** | `violet`（默认，H=286）、`indigo`（264）、`steel`（240）、`pine`（168）、`champagne`（66，固定 L=0.76/C=0.07）、`rose`（10）、`berry`（345）、`iris`（318）、`graphite`（0，无色）。**未批准前不在单端私自新增自定义色相轮 UI**（协议/本地偏好字段可保留透传兼容，防止跨端同步丢字段）。 |
| **四档中性墨水 `ink`** | `ink`（0.265/0.938）、`inkSoft`（0.395/0.845）、`ink2`（0.450/0.780）、`ink3`（0.530/0.700）。**严禁对中性文字叠透明度调淡**（唯一例外是空首屏装饰水印 `watermark = ink @ 6%`）；在气泡、选中行、置顶底板与用量小计行内，`ink3` 自动提档指向 `ink2`（`withPromotedQuietInk`）。 |
| **双族状态色** | 发光灯点 `--lamp-{ok,run,warn,err}`（Display-P3 满饱和，仅运行灯带呼吸柔光）；文字与淡底涂色 `--{ok,run,warn,danger}` 及 `-ink`/`-soft`/`on-*`。颜色不能是唯一编码，必须伴随图标或文字。 |
| **强调色克制原则** | 主按钮一律使用前景色实底（`btnPrimaryBg`/`btnPrimaryFg`），列表选中行与导航当前项底色一律使用中性 `fill2`（`selectedSurface`），强调色只留在图标、文字链接、开关轨道、选中指示与焦点环 `mark` 上。 |
| **无色投影与 `showShadow`** | 所有阴影无色相；关闭阴影（`noShadow`）仅清空外投影，焦点环、内凹滑槽、`contact`、`thumb` 与运行光不受影响。 |
| **降透明退化一致规则** | 开启系统「降低透明度」或应用内降透明选项时，玻璃层必须真正退回不透明实底（`alpha = 1.0`）；深色模式实底退化态统一补绘清晰轮廓（`0.5pt/1dp lineStrong`），避免卡片与底板糊成一片。 |

### 1.2 排版、几何、图标与品牌徽标

- **字体栈**：西文统一自托管 **Plus Jakarta Sans Variable**（正体与真斜体，裁剪全部合字 `ff/fi/fl/ffi/ffl`，防止 `file`/`config` 丢 `i` 点）；中文优先系统原生（iOS `PingFang SC`、Android `Noto Sans CJK SC`）；等宽统一系统等宽栈（零网络字体请求）。
- **15 档字号阶梯与 Markdown 字重/预览档**：从 `labelSm (10/16)`、`meta (11/16)`、`xs (12/16)`、`code (13/20)`、`sm (14/22)`、`base (16/24)`、`lg (18/26 页标题)`、`xl (20/28)`、`2xl (24/32)` 到空首屏独占的 `displayPoster (32–44)`，遵循「先定块基准，再拉三级，让次项退后而非放大主项」。Markdown 行内加粗 `**bold**` 在 iOS 与 Android 上**严格取 `600`（SemiBold）**（不拉到 `700` Bold）；`FilePreview` Markdown 文档预览统一采用紧凑 `prose-sm` 标题字级（`H1 18 / H2 16 / H3 14 / H4+ 13`，字重 `600`）。
- **移动端无障碍字号缩放**：iOS 必须接入 Dynamic Type（`relativeTo:`），Android 必须兼容系统 `fontScale`；文字容器一律使用最小高度（`minHeight` / `heightIn(min = ...)`），严禁写死固定高度导致大字号纵向裁切。
- **4px/4pt/4dp 网格与同心圆角**：间距取 4 的倍数；圆角严格 `4 / 8 / 12 / 16 / 20 / full`，嵌套圆角 = 外圆角 − 内缩。粗指针 / 触控控件视觉高度对齐 `40`（`lg` 为 `44`），实际可点热区 iOS ≥ `44×44pt`、Android ≥ `48×48dp`。
- **统一图标与品牌资产**：
  - 默认界面图标：Hugeicons Stroke Rounded（1.5 描边，全站统一目录）；
  - 发送图标：Phosphor **圆角** `paper-plane-tilt`（禁止用尖角折线替代）；
  - 会话图标：MingCute `chat-1-line`；
  - 品牌图形：**6 个自带底色的品牌**（`Mochy`、`Kimi`、`Zhipu`、`OpenRouter` 在深色下退回炭纸 `#303030`，`Xiaomi` 橙与 `AIHubMix` 蓝保留自有底色），浅色方砖外框统一取 `tokens.line`；
  - 专属动态符号：`AgentSymbol` 与 `CompactSymbol` 三端共用同一套路径与状态编排。

### 1.3 对话区结构与阻尼弹簧动效

- **真人 IM 呈现**：参照微信 / iMessage，不改造成 IDE 时间线面板。气泡静止无描边，仅靠底色与 `bubble` 投影区分（助手气泡 `4pt/4dp` 开口尾角统一在左上 `topLeading`/`topStart`，与 Web 一致；Android 半透明表面外投影经 `ClipOp.Difference` 内部挖空遮罩，杜绝硬件阴影透底形成内外双层描边）；时间分隔与系统提示居中；**默认分离工具气泡（`mergeToolCalls == false`）**：表现层消息投影（不修改存储层消息，对齐 `web/src/features/chat/mappers/sessionMappers.ts` 与 `web/src/features/chat/groupToolCallMessages.ts`）将混合助手回复拆分为独立文本气泡与独立工具气泡，仅合并连续同类友好文件工具（`read`/`edit`/`write`）为文件组气泡，开启 `mergeToolCalls == true` 时才切入合并容器气泡；工具卡默认收成一行，展开直接躺在回复上，只有代码和终端输出沉入 `surfaceCode`；消息操作进长按/右键菜单。
- **四档弹簧唯一来源**：
  - `stream`（`92ms`, damping `1.0`）：流式气泡壳、等待三点交接、长按认出瞬间的按压下沉；
  - `fade`（`160ms`, damping `1.0`）：透明度与小位移；
  - `layout`（`260ms`, damping `1.0`，位移 > `80` 按 `√(d/80)` 拉长周期）：行展开/收起、水滴形变、页面推入/弹出；
  - `pop`（`300ms`, damping `0.78`，~2% 过冲）：表面出现、菜单长出、开关切换。
  - 三端全部尊重系统「减弱动态效果」（Reduce Motion），开启时直接落终态、停止呼吸光与循环旋转。

### 1.4 能力门控与四主标签模型

一级导航三端统一严格镜像后端 `GET /api/capabilities`：

1. **消息**（常驻）
2. **文件空间**（仅 `cloud_space == true` 时显示；未拿到能力前默认隐藏防闪烁）
3. **环境**（仅环境能力开启时显示）
4. **设置**（常驻；其中「网页搜索」「我的设备」「用量统计」严格按能力与管理员权限显隐。注：Android 的「我的设备」页同时承载配对电脑与推送登记，故按 `machinesEnabled || push` 显隐；iOS 该页仅承载配对电脑，按 `machinesEnabled` 显隐，推送随系统通知权限管理。）

多服务器切换药丸仅在 `servers.count > 1` 时出现在侧栏顶栏；桌面专属无效开关（`conversationPeek`、`fileInspectorStyle`）在移动端设置页显式省略（保留 JSON 字段透传兼容）。

---

## 2. 原生第一性原理准则（告别 PWA 权宜之计）

Web/PWA 受制于单文档 DOM、单 URL 历史与浏览器沙盒，不得不做大量妥协。到了原生 iOS 与 Android 上，以下每一项**必须按原生原理重做**，禁止照搬 PWA 权宜写法：

| 过去的 PWA 权宜做法 | 为什么在手机上显得业余 | 原生端强制架构（iOS 与 Android 共同要求） |
| --- | --- | --- |
| 用 `if/else` 或 `when` 替换整页视图，切标签/返回时销毁重挂 | 切换标签丢滚动位置和筛选态；返回时背后是一片空白背景而不是上一页 | **保留式多标签 + 分层导航栈**：各主标签独立保留状态与滚动位置（iOS 原生 `TabView`；Android `SaveableStateHolder`）；推入/弹出时**上一页保持挂载在下方**，侧滑返回时实时露出上一页视差预览。 |
| 手机端「文件空间」把桌面目录树竖向堆在文件列表上方，或直接覆盖路由路径 | 浪费首屏空间，且侧滑返回直接跳回根目录而不是上一级文件夹 | **按窗口尺寸/Size Class 三档自适应分工**：Compact 档（iOS `!regular \|\| width < 560pt \|\| height < 480pt`；Android `width < 600dp \|\| height < 480dp`，含手机、折叠外屏、短屏横屏与窄分屏）用真正的**逐级目录压栈**（`/` → `/a` → `/a/b`），侧滑逐级退回，辅助目录跳转收进轻量弹层；Regular Medium/Expanded 档（iOS `regular && width ≥ 560pt && height ≥ 480pt`；Android `width ≥ 600dp && height ≥ 480dp`，含折叠内屏、平板竖屏/分屏/横屏、三折叠与 DeX 自由窗口）采用 **Scheme A Regular Liquid Glass 导航胶囊**（彻底移除桌面式左侧竖向导航轨）：主列可见时（右侧停靠或 `<700pt/dp` 覆层抽屉），在主列顶部与详情顶栏 `y = 8` 齐平放置 `44pt/dp` Liquid Glass 分段导航胶囊（`消息` / `空间` / `环境` / `设置` + `PanelLeft` 折叠按钮），并去除主列内冗余页面大标题；主列折叠或 `<700pt/dp` 覆层收起时，化为详情顶栏左上内联的紧凑 `~84×44pt/dp` Liquid Glass 导航胶囊（`PanelLeft` 展开钮 + 当前目的地菜单切换），**全部 4 个 Regular 目的地均支持按标签页独立折叠的主列**（经 `⌘⇧S` / `Ctrl/Meta+Shift+S` 与导航胶囊开关切换）+ 统一 `20pt/dp` 圆角的详情主板（iOS `MochyWorkspacePlate` 刻意采用显式 `RoundedRectangle(cornerRadius: 20, style: .continuous)` 配对称 `8pt` 外壳边距（而非系统 `ConcentricRectangle`），经 `mochyRegularBottomSafeInset` 从容器底部安全区扣除该 `8pt` 外边距并在内部滚动内容与页脚中预留剩余安全区，以保持 `20pt`/`20dp` 跨端设计令牌一致并在 iPadOS 26/27 约 `28pt` 窗口圆角与缩放弧内实现 `28 - 8 = 20pt` 同心贴合；Android Regular 外壳位于 `statusBars`/`captionBar` 之下与 `navigationBars` 之上，统一施加 `8dp` 外边距，四个目的地统一采用 `20dp` `MochyRadius.Xxl` 详情主板）；在 `tier == Expanded` 且**避让铰链后的实测详情板宽 ≥ `760pt/dp`** 时，**消息、文件空间与环境三个目的地均将 `FilePreview`（及消息页的 `ToolSource`）以 `.inspector-sheet--inset` 二层同心抬起卡片停靠在同一块避让铰链后的 `20pt/dp` 详情玻璃主板右侧**（`12pt/dp` 连续圆角 = `20 - 8`，内边距 `top/trailing/bottom = 8, leading = 4`，表面 `tokens.inspectorSheet`，阴影 `elev0`，零竖向直分割线；托管预览与工具原文保持透明背板与右上 `✕` 关闭钮），低于 `760pt/dp` 时无缝退回全屏/抽屉覆层，开合/缩放时无损保留选中态、草稿与路由。 |
| 设置页把多字段新建/编辑表单（渠道、模型、Agent、路由绑定）塞进半屏底部抽屉 | 键盘一弹表单被压成一条缝，滚动、保存栏与返回保护全打架 | **复杂 CRUD 表单一律推入全屏导航栈页**（顶部返回、滚动无遮挡、底部悬浮保存条、离开未保存确认）；底部抽屉只留给单选、轻量参数与快捷操作。 |
| 底部抽屉只有顶部 `36×4` 小横条能拖动关闭 | 用户习惯从内容任意位置往下滑顺势关掉抽屉 | **嵌套滚动移交（Scroll-to-Dismiss）**：内部列表滚到顶后再往下拉，位移与松手速度（`99ms` 投射）无缝移交给抽屉本体完成关闭或回弹。 |
| 靠 `VisualViewport` 轮询或 `scrollToItem(last)` 追键盘和流式消息 | 键盘弹出时最新消息被遮住或晚几帧跳一下；长回复流式增长时反复跳回消息顶部 | **帧同步键盘联动 + 像素级贴底**：键盘高度每帧变化同步补偿消息列表偏移；流式增长只按底部实际溢出像素平滑滚动，绝不把超过一屏的长回复顶回头部；手动回滑进入 `48pt/dp` 区间才重新吸附。 |
| 输入框只认纯字符串、缺乏原生剪贴板图片粘贴 | 中文拼音组合态易被状态回写打断或误发；截图无法直接粘贴进对话 | **组合态安全 + 原生富粘贴**：发送前保护 CJK marked text（未确认拼音不丢失/不误发）；同步防连点双发；原生接入剪贴板/输入法图片粘贴（iOS `UIPasteboard`、Android `contentReceiver` / `OnReceiveContentListener`）。 |
| 点了「选择文本」却没有退出出口，长按压感坐标与滚动冲突 | 用户进了一次划词模式就再也打不开消息菜单 | **划词态可逆退出 + 局部坐标压感**：点气泡外部、滚动或切换分支自动退出划词态；长按按压下沉原点取气泡**局部坐标**，触发菜单后消费抬手事件防止误触气泡内链接。 |
| 依赖浏览器切后台冻结连接，缺网络恢复与锁屏发消息保护 | 进电梯切回 App 消息卡死不续传；点完发送立刻锁屏导致请求丢包 | **网络路径监听 + 后台宽限**：监听 `NWPathMonitor` / `ConnectivityManager`，断网恢复与回前台立刻对账并重连活动会话流与列表流；发送与上传带后台完成宽限（iOS `beginBackgroundTask`），准入失败绝不清空用户草稿。 |
| 2D 会话地图与系统侧滑返回抢手势 | 从左/右边缘拖动画布时误退出地图 | **手势分区避让**：全屏 2D 画布打开时明确排除边缘侧滑冲突（iOS 禁 pop 手势，Android `systemGestureExclusion`），子节点详情抽屉打开时返回键只收起抽屉不缩整张地图。 |
| 网页无跨应用分享与系统快捷入口 | 看到链接/图片还得手动复制切换 App 粘贴 | **完整 OS 入站生态**：支持从系统分享面板把文本、链接、图片、文件直送新对话或最近会话，并在登出/切账号时立刻清空最近会话快捷数据。 |

---

## 3. 三端分化显式台账（唯一允许的平台差异）

凡是不在本表中的差异，一律按漂移问题修平：

| 维度 | iOS 26+ 原生端 | Android 15/16+ 原生端 | Web / PWA 端 |
| --- | --- | --- | --- |
| **铬层玻璃光学** | 系统原生 `.glassEffect` + `GlassEffectContainer`（Liquid Glass），享受实时光学折射与胶囊融合；底板不叠 `.ultraThinMaterial` 双重磨砂 | `GraphicsLayer` 实时录制 Layer 0+1，经 GPU `RenderEffect` 模糊 + 饱和度增强裁切绘制到浮岛/底栏/抽屉/提示胶囊，配 135° 定向高光切边；`.workspace-raised` 保持无模糊 | CSS 四档 `backdrop-filter`（`-webkit-` 在前）+ 135° `::after` 连续亮边；不支持或降透明时退回实底 |
| **导航容器与返回手势** | 原生 `TabView` + `NavigationStack` + 受 `viewControllers.count > 1` 保护的 UIKit 边缘侧滑返回 | `SaveableStateHolder` + 双层 `MochyStackHost` + Android 15/16 `PredictiveBackHandler`（左/右双边缘实时缩放露底页卡片预览） | Vue Router `/chat/*` + `history.back()` + `instantBack` 防双层转场重播 |
| **列表物理与触感** | 原生橡皮筋回弹；`UIImpactFeedbackGenerator` / `UISelectionFeedbackGenerator` / `UINotificationFeedbackGenerator`（8 个语义边界，流式零震动） | 原生边缘拉伸回弹（Stretch Overscroll）；`VibrationEffect` 高清触觉原语（同 8 个语义边界，流式零震动） | CSS 惯性滚动；无精细硬件触感 |
| **环境微音效** | 内存合成 PCM WAV，`.ambient` + `.mixWithOthers`，遵循静音键不打断音乐 | 内存合成 PCM，`USAGE_ASSISTANCE_SONIFICATION`，零音频焦点抢占，遵循静音/震动模式 | 无 |
| **后台进度与推送** | ActivityKit 灵动岛与锁屏实时活动（`MochyRunLiveActivity`）+ APNs（支持无内容唤醒中继） | Android 16 `Notification.ProgressStyle` 实时进度通知（Live Updates，API 35 回退常驻进度通知）+ 统一推送注册接缝（前台同分支静默抑制） | 浏览器标签页通知 / 受限于后台冻结 |
| **系统入站与快捷方式** | `MochyShareExtension`（App Group 队列）+ `AppIntents`（Action Button / Shortcuts / Siri） | `ACTION_SEND` / `ACTION_SEND_MULTIPLE` 入站分享 + `res/xml/shortcuts.xml` 启动快捷动作 + `ShortcutManager` Direct Share 最近会话目标 | PWA Share Target（能力有限） |
| **鉴权与凭据存储** | `ASWebAuthenticationSession` OAuth2 PKCE S256 + Keychain；多服务器切换 | `AuthTabIntent` / Custom Tabs OAuth2 PKCE S256 + Android Keystore `AES/GCM/NoPadding`；多服务器切换 | 同源 HttpOnly Cookie |
| **媒体/文档/终端** | `PhotosPicker` / 相机 / `UIDocumentPicker` / `PDFKit` / 原生分享 / `UIPasteboard` 贴图 / 原生终端 | Photo Picker / 相机 / SAF / `PdfRenderer`（互斥锁串行防并发崩溃） / `MediaStore` / 系统分享 / 富粘贴 / 原生 `terminal.v1` Canvas 终端 + 快捷按键条 | `<input type="file">` / PDF.js / xterm.js / `modern-screenshot` |
| **宽屏 / 折叠屏 / 桌面形态** | 基于 **Size Class + 容器宽高** 的三档统一自适应壳（不按设备类型 `userInterfaceIdiom == .pad` 或写死 `768pt` 分支）。现有应用当前即可运行在 iPhone Duo 上（无立即禁架限制）；**2027 年 4 月**起 App Store 最低提交基线为 **iOS/iPadOS 27 SDK**，且自 **2027 年 4 月**起使用 **iOS 27.1+ SDK** 构建的提交需提供 iPhone Duo 截图（Mochy 主动使用 **Xcode 27.1 / iOS 27.1 SDK** 构建以接入 `UIHingeInteraction` 与 `UIViewReservedRegion`，运行基线保留 `deploymentTarget: 26.0`，且因 `TARGETED_DEVICE_FAMILY: "1,2"` 需附 13 英寸 iPad 截图）；方向配置为 iPhone 3 方向（`portrait`、`landscapeLeft`、`landscapeRight`，无 Home 键 iPhone / Duo 上苹果忽略倒置竖屏）、iPad 全部 4 方向，不设 `UIRequiresFullScreen`：<br>• **Compact**（`!regular \|\| width < 560pt \|\| height < 480pt`）：iPhone、iPhone Duo 外屏（`466×678pt` / `678×466pt`）、短屏横屏（`height < 480pt` 强留 Compact）、iPad Slide Over / 1/3 Split View → 底部 Liquid Glass 4 标签 `TabView` + 全屏 `NavigationStack` 推入与边缘侧滑返回。<br>• **Regular Medium**（`regular && 560pt ≤ width < 1024pt && height ≥ 480pt`）：iPhone Duo 7.6" 展开内屏（`669×951pt` / `951×669pt`）、iPad mini（`744×1133pt`）、iPad 11" 竖屏、iPad 1/2 与 2/3 Split View → **Scheme A Regular Liquid Glass 导航胶囊**（彻底移除桌面式左侧竖向导航轨；主列展开/覆层态顶部与详情顶栏 `y = 8pt` 齐平放置 `44pt` 分段胶囊 `消息`/`空间`/`环境`/`设置` + `PanelLeft` 折叠圆钮并去重主列页面大标题；主列折叠或 `<700pt` 覆层收起时，在详情顶栏左上内联呈现 `~84×44pt` 紧凑导航胶囊供 1 键展开主列或切换目的地）+ **全部 4 个 Regular 目的地均支持按标签页独立折叠的主列**（`<760pt` 宽 `256pt`、`<1100pt` 宽 `284pt`、`≥1100pt` 宽 `308pt`；`<700pt` 倾向覆层主列，支持 `⌘⇧S` 与胶囊开关切换）+ 刻意采用显式 `RoundedRectangle(cornerRadius: 20, style: .continuous)` 与对称 `8pt` 外壳边距的 `MochyWorkspacePlate` 详情主板（经 `mochyRegularBottomSafeInset` 从容器底部安全区扣除该 `8pt` 外边距并在内部滚动内容/页脚中预留剩余底部安全区，保持 `20pt`/`20dp` 跨端设计令牌一致并在 iPadOS 26/27 约 `28pt` 窗口圆角与缩放弧内实现 `28 - 8 = 20pt` 同心贴合）+ 外侧水平留白之内居中限宽 `784pt` 的对话阅读列（结构化设置详情表单统一居中限宽 `672pt`）。<br>• **Regular Expanded**（`regular && width ≥ 1024pt && height ≥ 480pt`）：iPad 11" 横屏、iPad 13" 竖/横屏 → 当 **`tier == Expanded` 且避让铰链后的实测详情板宽 ≥ `760pt`** 时，**消息、文件空间与环境三个目的地均将 `FilePreview`（以及消息页的 `ToolSource`）以 `.inspector-sheet--inset` 二层同心抬起卡片停靠在同一块避让铰链后的 `20pt` 详情玻璃主板右侧**（宽 `360–440pt` / 详情板 `42%`，`12pt` 连续圆角 = `20 - 8`，边距 `top/trailing/bottom = 8pt, leading = 4pt`，表面 `tokens.inspectorSheet`，阴影 `elev0`，零竖向直分割线；托管预览/工具原文保持透明背板与右上 `✕` 关闭按钮），低于 `760pt` 时无缝退回全屏/抽屉覆层。<br>折叠连续性接入 iOS 27.1 `UIHingeInteraction` 与 `UIViewReservedRegion`（已落地聊天半开桌面水平折痕上下分屏，双端阈值与降级规则完全统一：上半屏消息流净可用高 `≥140pt`、下半屏输入框扣除底部安全区与实时键盘后净可用高 `≥148pt` 且中间保留物理折痕净空 `creaseGap`（零厚折痕上下各补 `6pt`），空间收紧不满足双屏阈值时统一平滑回退为单列布局且不卸载重挂滚动、草稿或输入状态；同时已落地空会话海报、长按菜单、会话地图与服务器连接页的折痕避让），配齐 `⌘` 快捷键、指针悬停与右键菜单。 | 基于 **窗口尺寸 + `FoldingFeature`** 的三档统一自适应壳（不按设备型号或写死 `768dp` 分支），当前基线 `compileSdk = 36` / `targetSdk = 36` / `minSdk = 35`（`targetSdk = 36` 在 `≥600dp` 屏自动移除竖屏与信箱锁定），对齐 Google Play 合规时间线：**2027 年 4 月**起强制生效面向**折叠屏**的 **Tier 3 自适应质量标准与额外 3 张折叠屏截图**，**2027 年 8 月**起新应用与更新强制升级 **`targetSdk = 37`**：<br>• **COMPACT**（`width < 600dp \|\| height < 480dp`）：极窄外屏（`<360dp`）、常规手机竖屏、短屏横屏（`height < 480dp` 强留 Compact）、窄分屏 → 底部悬浮玻璃 4 标签坞 + 全屏推入与 `PredictiveBackHandler` 返回。<br>• **REGULAR_MEDIUM**（`600dp ≤ width < 1024dp && height ≥ 480dp`）：大折叠屏内屏、平板竖屏、半屏分屏 → 与 iOS 1:1 统一采用 **Scheme A Regular Liquid Glass 导航胶囊**（彻底移除桌面式左侧竖向导航轨；主列展开/覆层态顶部 `y = 8dp` 放置 `44dp` 分段胶囊 `消息`/`空间`/`环境`/`设置` + `PanelLeft` 折叠按钮并去重主列大标题；主列折叠或 `<700dp` 覆层收起时，详情顶栏左上内联呈现 `~84×44dp` 紧凑导航胶囊）+ **全部 4 个 Regular 目的地均支持按标签页独立折叠的主列**（`<760dp` 宽 `256dp`、`760..1099dp` 宽 `284dp`、`≥1100dp` 宽 `308dp`；`<700dp` 默认倾向覆层，支持 `Ctrl/Meta+Shift+S` 与胶囊开关切换，遇垂直 `FoldingFeature` 时接缝吸附物理铰链）+ Regular 外壳位于 `statusBars`/`captionBar` 之下与 `navigationBars` 之上、统一 `8dp` 外边距，四个目的地统一采用 `20dp`（`MochyRadius.Xxl`）圆角详情主板 + 外侧水平留白之内居中限宽 `784dp` 的对话阅读列（结构化设置详情表单统一居中限宽 `672dp`）。<br>• **REGULAR_EXPANDED**（`width ≥ 1024dp && height ≥ 480dp`）：平板横屏、三折叠展开态、DeX 自由窗口 → 当 **`tier == REGULAR_EXPANDED` 且避让铰链后的实测详情板宽 ≥ `760dp`** 时，**消息、文件空间与环境三个目的地均将 `FilePreview`（以及消息页的 `ToolSource`）以 `.inspector-sheet--inset` 二层同心抬起卡片停靠在同一块避让铰链后的 `20dp` 详情玻璃主板右侧**（宽 `360–440dp` / 详情板 `42%`，`12dp` 圆角 = `20 - 8`，边距 `top/trailing/bottom = 8dp, leading = 4dp`，表面 `tokens.inspectorSheet`，阴影 `Elev0`，零竖向直分割线；托管预览/工具原文保持透明背板与右上 `✕` 关闭钮），低于 `760dp` 时无缝退回全屏/抽屉覆层。<br>折叠连续性接入 Jetpack WindowManager `FoldingFeature`（`ObserveMochyAdaptiveLayout`）与 `configChanges`（开合无损延续状态；**聊天水平折痕半开桌面上下分屏已全面落地并与 iOS 达成完整对等**：单一稳定 `Column` 将消息流置于折痕上半屏净可用高 `≥140dp`、中间保留物理折痕净空（零厚折痕上下各补 `6dp`）、输入框置于扣除底部安全区与实时 IME 后的下半屏净可用高 `≥148dp`，空间收紧不满足双屏阈值时统一平滑回退为单列且不卸载重挂滚动、草稿或输入状态；同时已落地空会话海报、弹窗、抽屉、菜单、登录引导与地图详情的折痕避让，仅终端上下分屏列为后续规划），适配 `captionBar`/`displayCutout` 避让，配齐 `Ctrl/Meta` 快捷键（带 CJK 组合态保护）、指针悬停与右键菜单。 | 桌面多栏工作台（自动收起 40px 侧轨、悬停会话预览、分栏文件预览板） |
| **移动端显式省略** | 移除 `conversationPeek`、`fileInspectorStyle`（保留字段透传） | 移除 `conversationPeek`、`fileInspectorStyle`（保留字段透传） | 桌面端全部保留 |

### 3.1 Android 碎片化厂商大屏/折叠屏六类边缘形态覆盖口径

Android 生态形态与尺寸高度碎片化。以下 6 类边缘形态在单一三档计算器（`AdaptiveLayoutCalculator`）与窗口观察层（`ObserveMochyAdaptiveLayout`，位于 `shared/navigation/WindowAdaptiveObserver.kt`）中做尽力而为（best-effort）统一覆盖，不针对单个厂商写特判：

| 边缘形态 | 判定与典型尺寸 | 统一自适应行为 |
| --- | --- | --- |
| **1. 极窄折叠外屏** | `width < 360dp`（如翻盖小外屏或高缩放模式） | 归入 `COMPACT` 且标记 `isUltraNarrowCompact = true`；收紧壳边缘距与工具栏可折叠文本，保留头像、状态灯与主操作热区不裁切。 |
| **2. 短屏手机横屏** | `width ≥ 600dp` 但 `height < 480dp` | **强制留在 `COMPACT`**（`isShortLandscapeCompact = true`），严禁误切出 Regular 双栏压扁消息区与输入框。 |
| **3. 近方形大折叠内屏** | `600dp ≤ width < 760dp && height ≥ 480dp` | 归入 `REGULAR_MEDIUM`；`<700dp` 倾向覆层主列，检测到垂直 `FoldingFeature` 时将主从分割缝精确吸附到物理铰链边界并避让遮挡区（`isOccluding`）。 |
| **4. 翻盖半开桌面姿态（Tabletop）** | 水平方向 `FoldingFeature` 处于 `HALF_OPENED`（或 `isSeparating`）且 `bounds.top ∈ [120dp, height - 120dp]` | 标记 `isTabletopHalfOpened = true` 并给出 `tabletopSplitTopDp` / `tabletopSplitBottomDp`；**聊天半开桌面上下分屏已全面落地并与 iOS 达成完整对等**：在单一稳定 `Column` 内将消息流置于折痕上半屏（净可用高 `≥ 140dp`）、中间保留物理折痕净空（零厚折痕上下各补 `6dp`）、输入框落于扣除底部安全区与实时 IME 后的下半屏（净可用高 `≥ 148dp`），当空间收紧（如键盘抬起导致下屏不足）时统一平滑回退为单列且不卸载重挂任何滚动、草稿或输入状态；同时空会话海报、确认/输入弹窗、底部抽屉、长按菜单、登录引导页与会话地图详情均已避让水平折痕弯折区（终端画布/辅助键条的上下分屏桌面态列为后续规划）。 |
| **5. 平板 / 三折叠 / DeX 自由窗口** | `width ≥ 1024dp && height ≥ 480dp` | 归入 `REGULAR_EXPANDED`；安全处理 `captionBar` / `displayCutout` insets；满足 **`tier == REGULAR_EXPANDED` 且避让铰链后的实测详情板宽 ≥ `760dp`** 时，**消息、文件空间与环境三个目的地均将 `FilePreview`（及消息页的 `ToolSource`）以 `.inspector-sheet--inset` 二层同心抬起卡片停靠在同一块避让铰链后的 `20dp` 详情玻璃主板右侧**（宽 `360–440dp` / `42%`，`12dp` 圆角、`top/trailing/bottom = 8dp, leading = 4dp`、`tokens.inspectorSheet`、`Elev0`、零竖向分割线，托管预览透明背板 + 右上 `✕` 关闭），低于 `760dp` 时退回全屏/抽屉覆层；**全部 4 个 Regular 目的地均支持按标签页独立折叠主列**（`Ctrl/Meta+Shift+S` 与 Scheme A 导航胶囊开关）；支持硬件快捷键（`Ctrl/Meta+N`、`Ctrl/Meta+1..4`、`Ctrl/Meta+,`、`Ctrl/Meta+Shift+S`、`Ctrl/Meta+F`、`Ctrl/Meta+Enter`、`Ctrl/Meta+.`、文件空间 `Ctrl/Meta+Shift+.` 切换隐藏文件、`Esc`，输入快捷键带 CJK 输入法组合态保护）与鼠标悬停 / 右键上下文菜单。 |
| **6. 多窗口 / Multi-Resume 并排流式连续性** | 分屏、浮窗与自由缩放场景 | 开启 `resizeableActivity="true"` 与无损 `configChanges`（不销毁重建 Activity），开合/拖拽调整窗口大小期间 WebSocket、SSE 流式输出、草稿与滚动位置保持不断流；窗口可见即持续更新当前分屏内的流式对话与前台同分支通知抑制判定。 |

---

## 4. 工程底线与跨端防腐要求

1. **三端同步改动纪律**：任何涉及色彩公式、字号阶梯、图标、品牌底色、能力门控、或核心交互语义的修改，必须同时更新本总纲对应条目并核对三端差异，不允许单端“顺手改好看”。
2. **Android 架构与性能底线**：
   - 严禁引入 `material3` / `material-icons`；
   - 严禁在 `app/` 组合根写入业务规则、字节/位图解码或纯路由分类逻辑（`app/` 只承载 OS Activity/Intent/Shortcut/Coordinator 接线，纯规则下沉 L0 `domain/` / L2 `stores/`，本地媒体与缓存 I/O 统一收进 `shared/media/` 或 `transport/local/`）；
   - 严禁使用裸 `.collectAsState(`（全量走 `collectAsStateWithLifecycle()`）；
   - 严禁跨 Store 互引、跨 Feature 互引或单实现仪式接口；
   - 所有 L0 领域模型与 L2 状态快照通过 Compose `stability_config.conf` 声明稳定，L0 保持零 Android/Compose 依赖；
   - R8 使用注解驱动的 `kotlinx.serialization` 规则，不靠整包 `-keep`。
3. **iOS 架构与并发底线**：
   - Swift 6 严格并发零 `@unchecked Sendable`、零 `nonisolated(unsafe)`；
   - 生产代码零 `try?`，零裸 `_ =`；
   - 全局 HTTP/SSE 统一走带 `authEpoch` 保护的 401 鉴权回调，401/403 立即终止重试循环；
   - 共享目录 `DesignSystem/{Core,Artwork}` 零 `UIKit` 依赖。
4. **双端三档自适应断点与 2027 平台基线**：
   - **iOS**：现有应用当前即可运行在 iPhone Duo 上（无立即禁架要求）；**2027 年 4 月**起 App Store 最低提交基线为 **iOS/iPadOS 27 SDK**，且自 **2027 年 4 月**起使用 **iOS 27.1+ SDK** 构建的提交需提供 iPhone Duo 截图（Mochy 主动使用 **Xcode 27.1 / iOS 27.1 SDK** 构建以接入 `UIHingeInteraction` 与 `UIViewReservedRegion`，保留 `deploymentTarget: 26.0` 与 `TARGETED_DEVICE_FAMILY: "1,2"`，并附 13 英寸 iPad 截图；方向配置为 iPhone 3 方向 `portrait`/`landscapeLeft`/`landscapeRight`、iPad 全部 4 方向，不设 `UIRequiresFullScreen`）。严禁以 `userInterfaceIdiom == .pad` 或写死 `768pt` 决定布局结构；一切外壳、主列、阅读列与停靠检查器仅由水平 Size Class、容器宽高（含 `height < 480pt` 强留 Compact）、`UIHingeInteraction` 与 `UIViewReservedRegion` 驱动。
   - **Android**：当前以 `compileSdk = 36` / `targetSdk = 36` / `minSdk = 35` 对齐 Android 16/17 与 Google Play 规范（`targetSdk = 36` 在 `≥600dp` 屏移除竖屏与信箱锁定；**2027 年 4 月**起强制生效面向**折叠屏**的 **Tier 3 自适应质量标准与额外 3 张折叠屏截图**；**2027 年 8 月**起新应用与更新强制升级 **`targetSdk = 37`**），开启 `resizeableActivity="true"` 与无损 `configChanges`；严禁按设备型号或写死 `768dp` 切换外壳，统一由纯 Kotlin `AdaptiveLayoutCalculator` 与 `ObserveMochyAdaptiveLayout`（Jetpack WindowManager `FoldingFeature`）驱动。
5. **待负责人拍板的方向取舍**：凡涉及产品方向而非工程缺陷的分歧（如是否全端开放自定义主题色轮、是否把 Android `minSdk` 下探至 31–34、移动 PWA 窄屏是否同步改为逐级目录压栈、长按消息菜单是否维持自定义下沉弹出 vs 系统原生上下文预览、开源版 Android 推送唤醒策略），均记录在交付决策表中等待确认，不在代码中私自拍板。
