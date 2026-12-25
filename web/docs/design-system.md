# 设计系统

这篇讲 Mochy 前端的视觉规则：颜色、文字、几何、材质、图标、对话区的结构、组件从哪来，以及改视觉时怎么走流程。动效另见 [motion.md](./motion.md)。

规则一律以代码为准。文中的数值都从代码里抄出来；它和代码不一致时，改这篇文档，不要改代码去迁就。每条规则后面写了为什么，以及去哪里看或怎么检查。

`docs/design/README.md` 和 `docs/design/stitch-ui-blueprint.md` 只是早期参考。品牌色 `#6056F0`、`.surface/.glass` 这些工具类都已经被下面的体系取代，不要照着它们写。

## 1. 颜色：一个色相生成全部颜色

**规则：不手调颜色。** 所有颜色 token 都由 `src/shared/theme/palette.ts` 的 `derivePalette(preset, scheme, lightStyle)` 根据一个色相算出来。

- 为什么：整个页面采用极远平行无色自然光模型——外部光完全无色，不在平面上制造明暗光斑，只体现在 135° 切面亮边、凹槽亮唇和无色投影上；一切色彩都来自材质自身的微染色与自发光状态灯（见第 5 节「材质与玻璃」）。中性色、线、填充是带一丝预设色相的灰：彩度有固定上限（`surfaceChroma`：浅色 ≤ 0.006，深色 ≤ 0.005，graphite 为 0）。主题色彩度取该色相在这个亮度下 sRGB 上限的 80%（`ACCENT_SHARE`），再加一个绝对上限（`ACCENT_CHROMA_CAP`：浅 0.142，深 0.100），所以 9 个预设一样响，没有哪个更扎眼。阴影完全不带色相。文字（ink）的彩度不超过 0.0045，接近中性。
- 预设：`ACCENT_PRESETS` 一共 9 个，默认是 `violet`（h=286），`iris` 是 h=318。`champagne` 固定 L 0.76、C 0.07，因为黄色只在高亮度下存在；`graphite` 完全无色相。
- 默认预设的清透风格会写成静态文件 `src/assets/styles/tokens/palette-default.css`，保证首帧就有颜色。其他组合由 `src/shared/stores/preferenceStore.ts` 在运行时用 `paletteCss(preset, true, lightStyle)` 注入。
- 改了 `palette.ts` 以后要跑 `bun scripts/gen-palette.ts` 重新生成，不要手改生成的文件。`palette.test.ts` 会逐字节比对静态文件，同时检查对比度、ink 之间的间距、graphite 无色相等规则。

**颜色 token 按用途分组**（Tailwind 类名由 `design-tokens.css` 的 `@theme inline` 映射）：

| 组 | token / 类 | 用途 |
| --- | --- | --- |
| 材质 | `canvas` `plate` `raised` `field` | 窗口底、工作区板、输入框层、输入井 |
| 中性阶梯 | `fill-1` `fill-2` `line` `line-strong` `edge` | 悬停/选中底、分隔线、边 |
| 文字 | `ink` `ink-soft` `ink-2` `ink-3`、`tag`/`on-tag` | 见第 2 节 |
| 主题色 | `accent-color` `accent-hover` `on-accent` `mark` `accent-ink` `accent-fill-1/2` | 可点、选中、焦点 |
| 状态 | `lamp-*`、`ok` `run` `warn` `danger` 及其 `-ink` `on-*` `-soft` | 见下文 |
| 装饰 | `--watermark` | 空首屏的水印，只用在这里：`ink` 加 6% 透明度。它是装饰，不是文字，所以第 2 节"中性 ink 不加 alpha"管不到它 |
| shadcn 角色 | `background` `foreground` `card` `popover` `primary` `muted` `border` `ring` … | 兼容层 |

shadcn 角色名是兼容层：它们由材质合成成不透明色，再输出成 HSL 三元组，所以 `hsl(var(--x) / a)` 仍然能用。新代码优先用上表前五组。尤其 `text-muted-foreground` 是旧写法（还剩 45 处，都在 `src/pages/` 下的演示和实验页），新代码一律用 `text-ink-2` 或 `text-ink-3`。

**内容里的线用半透明的 `line`，不用 `--border`。** `--border` 是 `line` 叠在 card 上合成的不透明色，只在 card 上对：浅色下画到窗格、气泡、代码井上几乎和底同色，有的还比底亮。`line` 是半透明的墨色，叠在什么底上都和底拉开差不多一档（浅色压暗，深色提亮）。Markdown 的表格线、`<hr>`（回复、用户消息和思考过程里都一样），上下文压缩的分隔线，会话胶囊里的竖隔，子 agent 结果的竖线，都用它。

- 引用竖线是 5px 的标记，用 `line-strong`。引用块自带一层不透明的底（md-editor 的主题色），浅色下它本身就比气泡或窗格深约一档 `line`，竖线要同时和这层底、和外面的底拉开。竖线画在底的外面（`background-clip: padding-box`），否则半透明的线叠在这层底上，深色下和气泡分不开。
- 聊天里的宽表格在气泡内单独横滑，竖滑仍滚动对话。文字和其他表格留在原位，分享图沿用整表排版。
- 表格的每条线只由一个单元格画。合并边框会把相邻单元格共用的那条半透明线叠两遍，交叉处发深，WebKit 上整条内线都深一档。竖线归右边的格，首列补左边；横线归表头和偶数行（斑马行），画在它们的填色上，末行补下边。画在普通行上的横线，贴斑马行那一侧只差一层填色，会并进斑马行。
- 思考过程的表格不铺斑马底：md-editor 写死的斑马底在深色下比窗格还暗，线画在上面和窗格分不开。
- 看哪里：`src/components/chat/messageBubble/styles/md-editor.css`。

**中性填充每进一个状态升一档。** 透明元素悬停用 `fill-1`，按下或选中用 `fill-2`。本身就是 `fill-1` 底的元素，悬停用 `fill-2`。主题色淡底同理：`accent-fill-1` 用于静止、悬停或选中，`accent-fill-2` 用于已经是淡底的元素再悬停。透明度浅色 0.08 / 0.145，深色 0.14 / 0.22；`champagne` 浅色色块偏淡，用 0.14 / 0.22；`graphite` 浅色主题色接近黑，淡底改用中灰。列表的选中薄片和导航栏的当前项（手机底栏、桌面侧轨）不用主题色淡底，用中性的 `fill-2`（`--selected-surface`）；主题色只留在当前项的图标和字上。

- 为什么：全站的状态变化保持同一个节奏，不出现散写的透明度。
- 看哪里：`palette.ts` 里 `ACCENT_FILL` 的注释；主题色淡底的示例见 `src/assets/styles/utilities/badge.css` 的 `.ms-badge`，导航当前项的中性底见 `src/components/chat/SidebarNavBar.vue`。

**主题色只表示"可点 / 选中"**，只做点缀：开关轨道、选中态、徽章、文字链接、tab 指示、焦点 `mark`。不大面积铺色，一个界面里的强调色不超过 2 种。

- 为什么：显著性是零和的。彩色越多，每个信号越弱。
- 主按钮也不用品牌色填充。主按钮 `.ms-btn-primary` 用的是前景色实底：读 `--btn-primary-bg` / `--btn-primary-fg`，悬停换成实色 `--btn-primary-hover`，不用透明度调淡；`.ms-btn-quiet` 读 `--btn-quiet-bg` / `--btn-quiet-hover`（`src/assets/styles/utilities/button.css`，取值在 `palette.ts`）。

**状态色分两族**，定义在 `design-tokens.css`，和色相无关，所有预设都一样：
- 灯 `--lamp-ok/run/warn/err`：发光体，满饱和，明暗两种模式同值，`@media (color-gamut: p3)` 下推到 P3。静止的灯不带光晕；只有运行灯有光 `--lamp-run-glow`（运行灯颜色，浅 0.35 / 深 0.6 透明度，跟着灯进 P3），这是全站唯一的发光，工具卡的运行光和侧栏运行中会话头像外圈的转圈（`drop-shadow`）也用它。运行灯点和工具卡运行刻度的光画在同尺寸的 `::after` 上（`0 0 6px`），灯核不动，只有光的透明度在 0.25–1 之间按 1.8s 呼吸；减少动效时光固定在 0.6（`tool-call.css`）。灯色只涂灯点（`.ms-lamp`，第 8 节），不涂文字和图标，文字和图标用对应的 `-ink`。唯一的例外是运行指示：侧栏头像外圈的转圈、运行刻度（`.tool-status-running`）、后台运行的工具图标留在 `--lamp-run`，让"在运行"全站是同一种蓝。侧栏的运行小转圈弧深色下也是 `--lamp-run`，浅色下换成更深的运行涂色 `--run-ink`：灯色在浅色行上不到 3:1，而小转圈只在关掉运行光圈时出现（侧栏展开、收起都一样），这时行上靠它表示在运行。后台工具已中止或等待你回应时，图标换成前台刻度的颜色（中止是 `ink-3` 加 60% 透明度，等待是主题色），不带运行光。强制色下，前台刻度一律画成 CanvasText 实心条（中止仍带 60% 透明度），后台图标不论什么状态都继承状态位的系统色（`tool-call.css`）。
- 涂色 `--ok/--run/--warn/--danger`：会随底色调，各自配 `-ink`（文字用）、`-soft`（淡底）和 `on-*`（实底上的字）。`--danger` 既表示错误，也表示删除：diff 的删除侧（删除行底、「−」号、工具头的「−N」计数）用 `--danger-soft` / `--danger-ink`，和新增侧的 `--ok-soft` / `--ok-ink` 成对。每个 `-ink` 在所有底上（画布、玻璃窗格、raised 都算）、以及叠在窗格/card/浮层上的自己的 `-soft` 上都 ≥ 4.5:1，`palette.test.ts` 的 "keeps every status ink readable…" 逐预设检查。运行涂色和运行灯是同一种蓝。

为什么分两族：LED 天生就是满饱和的；涂料则要看它涂在什么底上。另外，颜色不能是唯一的编码，状态必须同时有图标或文字。

**品牌 Logo 的底纸和品牌色**在 `src/assets/styles/tokens/brand-tokens.css`，也和色相无关：浅色白纸、深色 #303030 炭纸（`--brand-paper`），靠明度和周围分开；只有浅色的渠道方砖保留 0.5px `--line`（`--brand-paper-edge`）。首字母兜底方砖和新建渠道的「+」方砖（`.ms-avatar`）读同一个 token，和白纸方砖一样浅色有线、深色没有。深色下渐变 Logo 的色标提亮（`--icon-*`）。五个品牌带自己的底（`--brand-<id>-ground`），其中黑底的 Mochy、Kimi、OpenRouter 在深色下也换成炭纸。这些 token 由 `BrandMark.vue` 使用（第 8 节）。

**例外：思考档位滑块。** `--thinking*` 是唯一不跟随预设色相的颜色（天蓝，最高档是深蓝到紫的渐变），写死在 `palette.ts` 的 `THINKING` 里，所以每个预设下的滑块都一样。容器终端的屏幕 `--terminal`（`design-tokens.css`）也不随预设和明暗变化，固定深色，因为终端自己画浅色字。

**深色模式不用描边，层级只靠明度**：canvas 0.158、plate 0.215（72% 玻璃）、card 0.246（`--surface`）、raised 0.294，合成后每层都比下一层亮至少 0.04。浅色的 canvas 是 0.948，玻璃 plate 是 0.99 的 72%，透出近三成底色并保持全窗均匀的层次对比。窗格的亮边在 135° 方向受光，右下角是透过玻璃回来的光（`--rim-far`：浅色白 0.55，深色白 0.075）。主题模式有 `system / light / dark` 三种，默认 `system`（`preferenceStore.ts`）。

## 2. 文字：四档 ink 与字号档

**中性文字只用四档 ink**，按文字的用途选，不按"想要多深"选：

| 类 | 用于 | 浅 / 深 L |
| --- | --- | --- |
| `text-ink` | 内容和标题，包括对话头 | 0.265 / 0.938 |
| `text-ink-soft` | 陪着主内容的内容：回复的发送者名、选中的回答者、工具卡里显示的路径/参数/命令 | 0.395 / 0.845 |
| `text-ink-2` | 要读的次级文字：描述、行副标题、弹窗正文、会话列表摘要 | 0.45 / 0.78 |
| `text-ink-3` | 扫一眼的文字：模型 ID、时间、计数、行号、提示、占位 | 0.53 / 0.70 |

- 中性 ink 不加 alpha，也不用 opacity 调淡。opacity 只留给禁用态和未选中态。状态变化（悬停、展开）升一档 ink。语义色（danger、warn、ok、primary、thinking）有自己的 ink，不在这四档里。
- 为什么：以前有几十种灰色写法，收成 4 个 token 后，取值集中在 `palette.ts`，由测试兜底。四档 ink 在画布、玻璃窗格、card、popover、field 上都过 AA（`ink-3` ≥ 4.5:1）。`ink-3` 仍只给"扫一眼"的文字；需要读的文字至少用 `ink-2`。落在悬停/选中行、气泡和代码井上的扫视文字，那些底上 `ink-2` 仍 ≥ 5.5:1。气泡（连同回复上的工具卡和代码井）、导航列表（聊天侧栏、设置列表）的选中行和指针悬停行、聊天侧栏置顶底板上的行、用量表的小计行和指针悬停行里，`--ink-3` 直接改指 `--ink-2`（`message-bubble-surface.css`；`nav-selected.css` 的 `.nav-selected` 和 `.nav-row`；置顶行和用量表行在调用处用 `[--ink-3:var(--ink-2)]`；悬停只在能悬停的设备上生效，和悬停底色一致），里面的 `text-ink-3` 不用另写类就升一档。
- 检查：`palette.test.ts` 的 "keeps the text inks apart" 断言 ink、ink-2、ink-3 之间 ΔL ≥ 0.08，ink-soft 和两侧 ΔL ≥ 0.05；"keeps every ink readable…" 断言各个底上的对比度，"gives quiet text ink-2…" 断言行和气泡上的 `ink-2`。`grep -rnE "text-ink(-soft|-2|-3)?/[0-9]" src` 应该为空。
- 改任何一档 ink 的取值，影响面是它的**全部**现有用法。先 `grep -rn "ink-3" src` 列出来逐个看，汇报"变淡/变深"时把这些一起算上。

**字号档**（`design-tokens.css` 的 `@theme`，字号/行高 px）：

| 类 | 值 | 角色 |
| --- | --- | --- |
| `text-label-sm` | 10/16 | 挨着图标或标题的短标签；弹层行里 12 号名字下方的状态/提示行 |
| `text-meta` | 11/16 | 基准 12 块里的辅助文字、元信息数字 |
| `text-xs` | 12/16 | caption；基准 12 块的内容 |
| `text-code` | 13/20 | 只给正文 14 旁边的等宽标识符（光学上和 14 一样大） |
| `text-sm` | 14/22 | body；基准 14 块的内容 |
| `text-base` | 16/24 | heading；整面标题 |
| `text-lg` | 18/26 | 页标题：设置页的页头（`PageHeader`、设置列表顶栏的「设置」） |
| `text-xl` | 20/28 | 展示字 |
| `text-2xl` | 24/32 | 展示字 |
| `text-display` | 32/40 到 44/52 | 空首屏的海报标题，只用在这里。字重 500 是这一档自带的（`--text-display--font-weight`），用的地方不再另写。字号随聊天窗宽度变化：390px 时 32，690px 时 44，中间线性，两头停住（`cqi`，相对 `.chat-window-core`）；行高始终是字号加 8 |

**先定块的基准，再定块内三级。**
- 基准 14：窗格、页面、设置、列表、底部 sheet。块内标题 16/500，内容 14/400 或 500，辅助 12/400。列表里的行名用 400，设置列表顶部的账户行也是；在列表里 500 只给块标题，和默认密度下会话列表的标题。
- 为什么会话标题例外：默认密度下这个列表每一行都是标题下面紧跟一行 ink-2 摘要，要一行行扫着找。浅色下深色的墨在线性亮度上挤在一起，落到细笔画上 ink 只比 ink-2 深一成左右；摘要又已经在 ink-2 和 12 号的下限，第 3 节的"让次项退后"退无可退，只能靠标题的字重把两行拉开（500 的笔画比 400 粗约四分之一）。紧凑密度没有摘要，标题就是 400。设置页的行有没有副标题看数据（比如路由只在未启用时才有），按行定字重会让同一组的名字忽粗忽细，所以那里的行名统一 400。
- 不用 450 之类的中间值：Chromium 会把 PingFang 吸附成 Medium，同一个标题里中文和西文就粗细不一。
- 基准 12：挂在按钮上的浮层，以及回复里的从属块（工具卡、思考、提示条、运行状态）。块内标题 14/500，内容 12/400 或 500，辅助 11/400。
- 给整个界面命名的标题（浮层、弹窗、sheet、抽屉、面板）不管基准是多少，一律 16/24/500。它和正文分开，不跟着正文缩小。
- 设置页的页头是唯一的页标题，18/26/500（`text-lg`）：设置列表顶栏的「设置」和每个设置页的 `PageHeader`，两栏的页头高度都是 52px，左右齐平。详情页头（`.ms-hero`）里的名字是块标题，16/24/500。
- 字重 600 只留给 20/24 展示字和 Markdown 标题。
- 为什么：层级靠"拉开距离"，不靠统一变大。规则写在 `design-tokens.css` 字号段的注释里。

Markdown 标题（`src/components/chat/messageBubble/styles/md-editor.css`）：h1 = `text-2xl`，h2 = `text-xl`，h3 = `text-base`，h4–h6 = `text-sm`，字重都是 600；`p`/`li` 的行高用 `inherit`。思考区（`.reasoning-markdown-content`）整体降一档：h1–h3 用 14，其余用 12。改 md-editor 的通用规则时，记得会话地图节点也引用了这些样式。

字体：正文用自托管的 Plus Jakarta Sans Variable（正体和斜体）；等宽字体只用一个系统栈 `--font-mono`，不加载网络字体。为什么：离线可用；斜体用字体自己的斜体，不让浏览器把正体压斜；只有一套等宽栈，行内代码和代码块在 Safari 下才一致。

中文按 `--font-sans` 的顺序取：装了的 PingFang、Noto Sans CJK、思源黑体（Source Han Sans）优先；Windows 上两个入口（`main.ts`、体验回放的 `experience-frame.ts`）都调用 `loadCjkWebFont()`（`shared/lib/cjkWebFont.ts`），另外加载 `@fontsource-variable/noto-sans-sc`，雅黑只在它的切片下载完之前顶上。为什么：Windows 没有接近 PingFang 的中文字体，雅黑只有 400 和 700，界面的 500、600 会落成 400 或 700；苹果设备和多数 Linux、Android 自带 PingFang 或 Noto Sans CJK，不该为它们下载。它用标了 `data-optional` 的样式表链接加载，不用 `import()`：`index.html` 的失效构建自救跳过标了 `data-optional` 的资源，加载失败时文字留在雅黑，不会被当成旧版本而刷新整个应用；`import()` 失败派发的 `vite:preloadError` 分不出是哪个资源。

字体文件的下载：Noto Sans SC 按 101 个 unicode-range 切片按需下载，一页中文首次约 0.5 MB，之后走缓存。字体一律不内联进样式表（`vite.config.ts` 的 `assetsInlineLimit`），否则小切片会随样式表发给所有人。Noto Sans SC 的切片和 Jakarta 的斜体不进 PWA 预缓存（`globIgnores`），用到一次后由单独的 `fonts` 运行时缓存留住，不挤占懒加载代码块的 `lazy-assets`。分享图只嵌入 unicode-range 覆盖到图中文字的字体，图里有斜体时才带斜体（`features/chat/share/embeddedFonts.ts`）；下载失败的字体略过，那些字落到系统字体，图照样导出。为什么：modern-screenshot 默认按字体族嵌入全部 `@font-face`，不看 unicode-range，Windows 上一张图就会带上全部切片。

Jakarta 的字体文件不直接用 `@fontsource-variable/plus-jakarta-sans`，而是由 `scripts/gen-jakarta.py`（`uv run scripts/gen-jakarta.py`）从它生成到 `src/assets/fonts/plus-jakarta-sans/`（正体和斜体、`@font-face` 和 OFL 许可一起），去掉全部合字（ff、fi、fl、ffi、ffl），其余特性原样保留，包括数字后把 x 画成 ×、把连字符画成减号的上下文替换。为什么：它的 fi、ffi 用 f 的钩代替 i 的点，file、config 里的 i 就没了点；只去 fi、ffi 又会让 f 跟 f、l 相连而跟 i 不连，所以全去。去掉的是合字本身，不用 CSS 关，免得连带关掉回退字体里的合字（比如 Linux 上 DejaVu Sans 排阿拉伯文要用的 لأ）。脚本还把每条 `@font-face` 的 unicode-range 收窄到文件里真有字形的字符：包里按整段声明，拉丁文件声明了 ※、‰ 却没有这些字形，分享图按范围认领字符时会把它们错算给 Jakarta。上游 2023 年后没再更新，换包版本时重跑脚本即可。

检查：`grep -rnE "text-\[[0-9]+px\]" src` 现有 2 处，属于待收口，新代码不要再加。

## 3. 层级：让次项退后，不放大主项

一个元素看起来有多重，取决于字号 × 字重 × 对比度。要拉开两个元素的层级，就把次要的那个调浅（换低一档 ink）或调小一档，不要把主要的放大。

- 内容标注（发送者名、模型名、时间、对话头、分享导出头）挨着内容，字号和对比度都不超过 14 号正文。
- 为什么：标注常驻在屏幕上，它多醒目一分，就一直从正文那里分走一分注意力。只靠放大主项来拉层级，会让名字和标题都偏大、扎眼。
- 字号和颜色要一起改、一起给人看，不要分成两轮、互相冻结。"看久了能习惯"不算接受，要回头查是不是规则的方向错了。
- 看哪里：`design-tokens.css` 字号段注释的最后一句（"step the quieter one back … never enlarge the main one"）。

## 4. 几何：圆角、间距、外壳

**圆角走 4px 网格，一个类对应一个值**（`design-tokens.css`）：

| 类 | px | 用于 |
| --- | --- | --- |
| `rounded-sm` | 4 | 标签、勾选框、代码 chip |
| `rounded-md` / `rounded` | 8 | 按钮、输入框、菜单项、列表行 |
| `rounded-lg` | 12 | 卡片、工具卡、气泡、浮层 |
| `rounded-xl` | 16 | 面板、输入区、对话框 |
| `rounded-2xl` | 20 | 工作区底板 |
| `rounded-full` | — | 只给开关、头像、状态点 |

嵌套圆角 = 外圆角 − 内缩，这样内外两层同心。

例外：2×2 群聊头像（`ModelAvatar.vue`）的盒子圆角不走类。格子是盒子边长的 5/8，盒子圆角等于格子的半径，所以 32 / 28 / 24 / 20px 的盒子依次是 10 / 8.75 / 7.5 / 6.25px，和格子尺寸一起写在内联 style 里。为什么：盒子的圆角和角上格子的圆重合，格子贴边也不会被切掉。

**间距用 4 的倍数**，优先用 Tailwind 默认刻度（`gap-1` = 4px）。现状有偏离：`gap: 5px`、`gap: 3px` 出现在会话行、等待三点、侧栏等处，可以用 `grep -rnE "gap-\[[0-9.]+px\]|gap: ?[35]px" src` 查到。它们是改到时顺手收口的对象，新代码不要照着写。

**外壳：**
- `--shell-edge` 是窗格到窗口边的距离：移动端 12px，≥768px 时 8px。`--shell-seam` 是两个窗格之间的缝：12px。桌面端的 px 常量在 `src/shared/theme/shell.ts`（`SHELL_EDGE`、`SHELL_SEAM`、`RAIL_WIDTH = 40`），**两处要同步改**。
- 移动端底栏的留白：滚动区底部留 `--mobile-nav-clearance`（5.5rem），贴底页脚留 `--mobile-nav-footer-clearance`（4.5rem）。两者跟着 56px 高的底栏走，底栏高度变了就一起改。
- 移动端底栏的标签：48px 高，图标 20、间距 4、文字 `text-meta` 但行高收到 12px（和字形差不多高），三者在标签里居中。
- 触控目标 44px（`w-11 h-11`）。聊天页顶栏由独立的悬浮玻璃模块（`.workspace-island`）组成：移动端胶囊保持 44px 触控高度（顶距 8px，对应 `chatHeaderClear` 52px），桌面端采用顶距 14px + 40px 正圆/药丸形 Liquid Glass 胶囊（中线 `y = 34px`，对应 `chatHeaderClear` 60px），左主导航轨、左栏「消息」（展开与收起同为 `y = 34px`）与中栏标题及胶囊统一落在这条 `y = 34px` 水平中线上。

## 5. 材质与玻璃

材质按**信息密度与是否承载模糊**收口为一套清晰的分级（`src/shared/theme/palette.ts` 生成令牌，`src/assets/styles/utilities/workspace-material.css` 提供基础类）：

| 档位 | 类 / 出处 | 用在哪里 | 底色不透明度（浅 / 深） | 模糊与饱和度滤镜 |
| --- | --- | --- | --- | --- |
| **1. 无框羽化档** | `.text-glass`、`ChatCard` 桌面左标题 | 压在滚动消息上的裸字（桌面左标题、计时行、上下文脚注） | **0%**（无底无框） | `--island-glass-filter`：`blur(10px) saturate(1.7 / 1.55)` |
| **2. 灵动胶囊档** | `.workspace-island`、`ChatNotice`（含 `ChatHeaderNotice` / `ChatViewportNotice`）、地图 `.map-back` | 小面积悬浮控件与状态条（聊天顶栏胶囊/圆钮、地图返回钮、顶部与全局状态提示胶囊；媒体暗底角标与灯箱共用同滤镜） | 中性胶囊 `--island`：**0.42 / 0.48**（悬停/激活 **0.62 / 0.66**）；有色语义提示胶囊 `--notice-glass`（`--plate-solid` 的 **0.22 / 0.20**）叠 `--*-soft` 语义柔色（合算总透度约 **0.30 / 0.32**，避免双层叠厚发闷），配左上定向高光 `--notice-rim`（顶右与底左前收至全透明，不裹整圈白边）与胶囊投影 `--elev-notice` | `--island-glass-filter`：`blur(10px) saturate(1.7 / 1.55)` |
| **3. 浮层面板档** | `.workspace-popover`（含 `MessageMenu` 箭头、`BaseDialog` 移动端悬浮底部抽屉） | 多行可读浮层（弹出菜单、手机底部悬浮导航栏、移动端底部半屏抽屉、会话面板、浮动保存条、地图控制条与小地图） | `--popover-glass`：**0.74 / 0.80**（独立于输入框；桌面端居中大弹窗 `BaseDialog` 与 `SaveAgentDialog` 经 `--popover-bg: var(--raised)` 保持 **0.94** 无模糊高遮蔽防串字） | `--popover-glass-filter`：`blur(20px) saturate(1.25 / 1.15)` |
| **4. 工作区底板档** | `.workspace-material` | plate，整块工作区窗格（聊天框、设置面板） | `--plate`：**0.72 / 0.72** | `--glass-filter`：`blur(20px) saturate(1.08 / 1.04)` |
| *特例：无模糊抬起层* | `.workspace-raised` | 输入框所在的层（不加模糊以免成为上方菜单的 backdrop root） | `--raised`：**0.94 / 0.94** | **无** |

- 玻璃是磨砂，不做透明亚克力，模糊半径是固定像素，玻璃上不叠 dither 纹理（已彻底移除旧的 `material-dither.svg`）。全站不得在业务组件里散写野生 `blur(...)` 或任意不透明度，新玻璃表面一律归入上表四档之一。
- 边缘是一条在 135° 方向受光的连续 1px 亮边，画在 `::after` 上，不用原生 `border`：左上最亮（`--spec-start`，浅色白 0.86，深色白 0.14），到 45% 处降到 `--spec-mid`（0.32 / 0.05），一整圈不断开，右下角是透过玻璃回来的光 `--rim-far`。为什么画在 `::after` 上：原生 border 会把亮边往里推，圆角窗格上会露出第二条轮廓。为什么不断开：连续的一圈亮边读成玻璃板的切面；中段断开时，读成左上和右下两笔高光，更像一块被打了光的板子。
- 沉在凹槽（`--track` + `--elev-well`）里的可拖动磨砂玻璃滑块走 `.glass-thumb`（同在 `workspace-material.css`）：纯材质类，不抢占调用方的定位（`relative` / `absolute`）与过渡；底色取 `--thumb`（输入层 `--raised-solid` 45% 透底，悬停 `--thumb-hover` 72%），让更暗的无彩凹槽透出来，从而在明暗上落在「凹槽 < 滑块 < 输入栏」之间、呈现齐平的磨砂玻璃感；不加模糊滤镜，共用同一套 `::after` 1px 切边遮罩，渐变取 `--thumb-rim`（左上同为 `--spec-start`，向右下方渐暗隐去，不显凸），配 `--elev-thumb` 贴面影。`prefers-reduced-transparency` 下退回不透明的 `--raised-solid`，强制色下画 1px `CanvasText` 内轮廓。
- `body` 只铺纯色 `var(--canvas)`（`base.css`），不画径向窗光光斑：深浅色统一采用极远平行无色自然光模型，平面明度全屏恒定；外部光完全无色，只体现在 135° `1px` 切面高光、下沉凹槽亮唇（`--elev-well`）和无色投影（`--elev-*`）上。
- 浅色下，同样的彩度更容易让暖色底面显得有色。画布和玻璃保留主题色相，两者的彩度共用同一个系数（`windowColors`）：默认「清透」从最暖处（80°）的 40% 连续过渡到最冷处（260°）的 100%，「经典」统一保留 100%；两种风格合成后的用户气泡目标色保持一致。手机聊天页的不透明底色和系统状态栏也跟随画布。石墨预设下画布与玻璃均无色相。
- `prefers-reduced-transparency` 下关掉模糊：窗格退回 `--plate-solid`（和合成后的玻璃等亮），输入层、浮层与灵动胶囊退回 `--raised-solid`（胶囊激活态退回 `--island-active-solid`）；浏览器不支持 `backdrop-filter` 时按同样的规则退回。`html.no-shadow` 只去掉外投影，焦点环不受影响（见下文「阴影」），亮边和底色不变。

**带滤镜的祖先会变成 backdrop root**：祖先上有 `backdrop-filter`、`filter`、`opacity < 1`、`mask` 或 `clip-path` 时，它内部的玻璃只能模糊这个祖先自己画出来的内容。由此推出下面几条：

- `.workspace-raised` 不加模糊。否则它托着的弹出菜单只糊得到输入框本身，后面的消息会清晰地透出来。回归测试：`e2e/composer-popover-glass.spec.ts`。
- `BaseDialog` 把 4px 遮罩模糊（`.dialog-backdrop-layer`）放在与 `.dialog-panel` 同级的兄弟层上，不包裹面板，避免把外层变成 backdrop root，从而让移动端 8px 内缩的 `rounded-2xl` 底部悬浮抽屉正常采样第 3 档 `--popover-glass` 20px 磨砂玻璃；桌面端居中大弹窗与 `SaveAgentDialog` 经 `--popover-bg: var(--raised)` 保持 94% 无模糊高遮蔽防串字。
- 要关掉某个窗格自己的玻璃，直接在它的玻璃层上写 `backdrop-filter: none`，不要在窗格上改写 `--glass-filter`：这个变量会继承，窗格里的标题栏和弹出菜单会一起失去模糊，后面的消息就透出来了（iOS 上会话页的滑动优化踩过这个坑）。回归测试同上（mobile）。
- 内部还要放玻璃的容器，自己不带 `backdrop-filter`，而是加 `workspace-material-under`，把玻璃放到 `::before` 上（`isolation: isolate`，`z-index: -1`）。
- `.text-glass`（压在滚动消息上的一行字）要淡入淡出时，改 `--text-glass-opacity` / `--text-glass-fade`，不要在宿主上写 `opacity`、`mask` 或 `filter`。要调它某个直接子元素的透明度，写到更内层的元素上（透明度会相乘），因为 `.text-glass > *` 的规则会盖掉你写的值。回归测试：`e2e/run-activity-fade.spec.ts`。
- 名字过长时用 mask 做尾部渐隐，不用省略号。mask 加在内层的名字元素上，不加在玻璃宿主上。
- 已经有 isolation 加模糊 `::before` 底层的元素，不要再加 `backdrop-blur`。

**写法约束：**
- `-webkit-backdrop-filter` 必须写在 `backdrop-filter` 前面。为什么：生产压缩只保留一对属性里的后一条，顺序反了，Chrome 就读不到。检查：`src/test/architecture.test.ts` 的 "backdrop-filter pairs" 会扫全部 css 和 vue。
- 不要把 `backdrop-filter` 写进 Tailwind 的 `@utility`，要写在普通规则里（成对写）。为什么：前缀会在构建时丢掉，dev 下看不出来（待核实：以当前 Tailwind 版本的构建产物为准，可以用 `grep -roE "[^-]backdrop-filter:" dist/assets/*.css` 检查）。
- 叠在画布上的透明度要分主题，不要硬编码。弹窗遮罩是 `--dialog-backdrop` / `--dialog-backdrop-op`（浅 0.22，深 0.45）；所有玻璃层的不透明度与滤镜统一由 `palette.ts` 派生（上表四档），亮色下发灰时先调遮罩深浅再动玻璃。
- 聊天页顶栏不再画通栏底带，而是拆成独立的 `.workspace-island` 悬浮玻璃模块；桌面端（≥768px）静态左标题不带返回键，通过 `.workspace-island-mobile` 剥离硬边胶囊壳与阴影，由 `ChatCard.vue` 自己提供贴合 `y = 34px` 顶栏（40px 胶囊外扩 7px、总高 54px）的余弦羽化胶囊磨砂托底（归入第 1 档无框羽化，降透明度/无 `backdrop-filter`/强制色退回 `--plate-solid` / `Canvas`）。设置、预览、工具原文等平铺窗格顶栏的控件（`header-chip`）仍不自带底。
- `prefers-reduced-transparency` 下，`.text-glass` 退回它下面聊天框的实色 `--plate-solid`，和聊天框同色；强制色下退回 `Canvas`。

**阴影**（`--elev-*` 由 `palette.ts` 生成，不带色相，也不画发丝环）：`shadow-0` 是轻微的抬起，`shadow-1` 是面板，`shadow-2` 是浮层，`shadow-bubble` 是气泡，介于接触阴影和抬起层之间，`--elev-notice` 是 32px 悬浮提示胶囊（避免大面板的负扩散半径把矮胶囊压没）。另外还有 `--elev-contact`（贴在表面上、不离开表面的东西）、`--elev-well`（下沉的滑槽）、`--elev-peek`（移动端 sheet 压在列表上时向左投的影）。`html.no-shadow` 把 `--elev-0/card/1/2/bubble/notice/peek` 清成空阴影（`custom-utilities.css`），根上和分享、深色媒体这几个重新声明阴影的调色板作用域（`chat-share-theme-*`、`media-theme-dark`）里都清，直接读这些 token 的地方也跟着没有投影，分享预览的卡片也一样。它只清 token，不在类上写 `box-shadow: none`；用空阴影而不是 `none`，是为了它放在阴影列表里（比如焦点环旁边）时整条声明仍然有效，焦点环照常显示。运行光、`--elev-well`、`--elev-contact`、`--elev-thumb` 不受影响。

手机文件空间的目录树和文件列表共用一层铺满屏幕的毛玻璃，切换目录时底层固定。底色、透明度和模糊与桌面文件窗格一致，四周没有留白、圆角、亮边或外阴影。

文件空间工具栏在手机上用 18px 的新建文件夹和上传图标，常态透明，点击区域各为 44 × 44px。桌面保留图标和文字。

文件空间的会话目录用两行。第一行用普通文件名的字号和颜色显示最新会话标题，第二行用等宽小字和 `ink-3` 显示 UUID，放不下时省略中间并保留末尾 8 位。旧目录的真实名称按普通文字截断。列表里只有会话目录时省去表头，目录行不占用大小和日期两列。左侧目录树只放标题，悬停显示完整路径。没有标题或标题和目录名相同时只显示一行真实名称。

桌面自动收起的左栏保留 40px 主导航。临时展开的列表用实色板底、面板圆角和浮层阴影，沿水平方向滑入，不挤动中栏与预览。减少动效时直接切换。宽度和收起顺序见[侧栏规则](behavior/sessions.md#5-侧栏与底部导航)。

各浏览器在模糊、backdrop root、导出截图上的具体行为，见 [docs/knowledge/webkit.md](./knowledge/webkit.md) 和 [docs/knowledge/chrome.md](./knowledge/chrome.md)。

## 6. 图标

**规则：界面图标一律从 `@/shared/icons` 导入，不在业务组件里直接 import 图标库。** 这个模块负责选用哪一套图形，导出名保持稳定（`Search`、`X`、`Send`…），调用方只决定尺寸和状态。规则写在 `src/shared/icons/README.md`。

- **默认用 Hugeicons free Stroke Rounded**，原生描边 1.5。新图标先去 `@hugeicons/core-free-icons` 里找，用 `createHugeIcon(name, icon, filledIcon?)` 包一层，再从 `index.ts` 导出。
- **现状里有两处例外，是已经定下的选择，不要"统一"掉它们：**
  - 发送按钮 `Send`：Phosphor `paper-plane-tilt`，固定 Regular 字重（`SendIcon.vue`）。整个仓库里 `@phosphor-icons/vue` **只在这一个文件里用到**，`icons.test.ts` 会断言它渲染出 `data-icon-library="phosphor"`。新图标不要从 Phosphor 取。
  - 会话图标 `MessageSquare` / `MessageCircle`：MingCute `chat-1-line`，在 `ConversationIcon.vue` 里本地改成 24px 坐标、描边 1.5。
- 不用 Lucide。md-editor 默认会往代码块和 mermaid 里注入 Lucide 图标，所以每个 `MdPreview` 都要传 `markdownIcons`（`src/shared/icons/markdownIcons.ts`）替换掉。`icons.test.ts` 的 "exports no Lucide icon" 守着这一条。
- Agent 用手绘的 `AgentSymbol` 画，不用通用的机器人图标。AgentSymbol、头像、行内状态 SVG、品牌图形归它们各自的组件管，不走默认库。
- 已知的直接 import：`ConversationMapPointer.vue` 直接从 `@hugeicons/core-free-icons` 取了 `Cursor02Icon`。检查：`grep -rln "@hugeicons\|@phosphor-icons" src`，除了这一处只应出现在 `src/shared/icons/` 里。
- 系统标志（Apple、Windows、Linux）是品牌图形，不是界面图标，不走默认库：三枚都由 `DeviceOsTag.vue` 自己画成 13px 的填充剪影（`currentColor`，24px 坐标），在列表里并排时分量一样。Apple 用 Simple Icons 的原样路径（CC0，记在 `public/third-party-icons.txt`），Linux 的企鹅取自负责人看过的设计原型，Windows 是四个方格。它们不从 `@/shared/icons` 导出，不认识的系统只显示文字。
- 第三方图标的许可证和本地改动记录在 `public/third-party-icons.txt`。新引入或改动一个第三方图形时，同步更新这个文件。
- 图标和文字并排时，图标的视觉尺寸不比文字小，比如 12 号字配 14px 图标。
- 换任何带方向的图标之前，先看 SVG 的几何。例如 Hugeicons 的 Pin 自带 45° 斜放，置顶动画是在内层把它转正（`ConversationSidebarItem.vue` 里的 `rotate: -45deg`）。只换 import 会让关键帧的方向错掉。

## 7. 对话区：按真人 IM 呈现

对话区的参照物是微信和 iMessage，不是 IDE、DevTools 的时间线或面板。气泡、工具卡、思考过程、气泡阴影，以及消息里模型/用量的现有结构**默认不动**。做视觉统一时，它们只跟着 token 换颜色和圆角。把工具卡改成统一表头、把思考过程改成步骤时间线的提案都被否决过。

结构约束（每条都对应现有代码）：

- **计划条目 HUD** 在「更新计划」气泡上方独立显示。标题后先放计时器图标和本段耗时，沿用本轮用时的格式。第一步出现时，向右倾斜的实心脚印和步数在耗时右侧平滑展开。执行中按秒更新，切换条目时定格。历史缺少开头时隐藏耗时。工具详情沿用流式消息的展开和收起时机，HUD 不占消息序列。条目收放用气泡自身的阴影，不额外叠渐变阴影。
- **气泡**：`MessageBubble.vue` 的 `BUBBLE_BASE_CLASS` 是 `relative px-4 py-2 text-sm shadow-bubble`。正式对话气泡与独立工具气泡共用同一套无描边真人 IM 软垫表面（`--bubble-assistant` 半透灰底、`transparent` 边框、`shadow-bubble` 投影与左上 `rounded-lg rounded-tl-sm` 发言尖角，用户消息按强调色染色 `--bubble-user` 与右下 `rounded-lg rounded-br-sm`）；独立工具气泡（`.tool-bubble`）保持 28px 紧凑高度，左状态灯完全沿用原版 `x = 11px`、`2 × 8px` 造型，仅在内部把节奏拉舒展：状态灯 → `10px` 留白 → 紧贴成组且光学居中的 `[12px 类型图标 (ink-2) + 3.5px + 动作名 (ink-soft, 500)]` → `9px` 分隔的主参数 → `8px` 分隔的次参数 → 右侧 `10px` 网格间距与轻收 `-6px` 的 `24 × 24px` 展开钮（按钮框距右沿 `11px` 与左侧状态灯对称、12px 箭头距右沿 `17px`）。底色写 `--bubble-fill`，不直接写 `background`（会话地图的叠层节点和小地图也读它，见 `message-bubble-surface.css`）。分享导出图和应用内用同一条气泡规则（`message-bubble-surface`），由导出区的 `chat-share-theme-*` 重新给 token 取值，不另写分享专用的底色和边框。
- **用户气泡的颜色**跟随强调色。同一模式共用目标明度，再反推透明度为 30% 的色层。浅色下，强调色越淡，染色比例越高（`0.22 × √(0.142 / 强调色彩度)`），让金色和绿色气泡也能从玻璃上分辨出来。深色沿用 0.3，石墨保持无彩。
- **居中 = 系统发生的事**：时间分隔居中，在首条内容、跨日或超过五分钟没有实质内容后出现；署名单独按身份和执行连续性判断，详见 [时间与署名规则](behavior/chat-labels.md)。系统注入的消息显示成居中的提示药丸（`SystemNoticePill.vue`）。位置本身就是语义。
- **操作进菜单**：PC 上右键、手机上长按唤出菜单（`src/components/chat/messageMenu/`）。气泡下面不放复制、重试、编辑按钮。菜单键盘可达。链接和代码块选区保留原生菜单。
- **渠道重试、切换、报错** 显示在回复下方的同一行，不另起系统卡片。独立卡片只留给需要填表单的情况（缺 key、没配渠道）。
- **工具卡默认收成一行**。收起后仍需要能点的操作（例如打开子会话）放在卡片头部，不放在详情里。
- **展开的工具直接躺在回复表面上**（`--surface-tool`，透明），上沿眉头保持与折叠态一致的 28px 高度（不额外加顶距）；只有代码和终端输出沉进无描边下沉的 `.tool-code-well`（`--surface-code`，独立工具气泡内左/右/下统一 4px 窄边并取 8px 同心圆角 `12 − 4 = 8`，EditDiff 红绿块再内缩 4px 取 4px 同心圆角），Read、Write、Grep、Edit 悬停预览以及工作区“工具原文”面板（`src/components/tool-source/`）里的代码块也一样。代码排版统一 `12px / 20px`（`text-xs leading-5`），内部分隔线统一 `1px var(--line)` 实线（`.tool-well-divider`）。长内容折叠时，代码区按 `2.6` 行（`52px`）通过四段 S 曲线（`1.3rem`）柔和渐隐，使末行文字在触及裁切边界前自然融化，并叠加一层无 `1px` 线框与高光的单向柔雾内收影（`.tool-fold-pocket`，在截断点干净收住不向外渗影、仅向被折叠内容一侧柔散 `22px`，左右留 `10px` 贴壁空余后再经 `clamp(24px, 11%, 46px)` 多段余弦精致淡出），让内容柔和地向内藏入阴影而不是发虚没墨，随弹簧开合同步隐去；下方展开条铺满整行便于点击，代码井统一提示「展开（共 N 行）」。工具原文里展开的多行 JSON 字符串用 `--surface-subtle` 嵌在 `.tool-code-well` 内，不可见字符/控制字符用 `--warn-soft` / `--warn-ink` 标记。
- **AI 回复的图片条** 放在回复组内，紧跟正文气泡；报错和重试永远在图片下方。
- **对话里的图片尺寸**：每张图按原比例缩进同一个正方形框，边长 `--chat-image-box`（240px，窄屏取消息列宽的 80%）。用户发的、AI 回的、工具卡里生成的图都按这一条，生成中的占位格也按它算，落图时不跳。给它的宽度不够时（窄的工具卡、带分享勾选框的行、旁边站着叠起按钮），图缩小让开，不溢出。比框小的图不放大，两边都小于 48px 的放进 48px 的框，保证能点中；长宽比超过 2.5:1 的按 2.5:1 截取（长图从顶部、全景从中间），标「长图」或「全景」，点开看全图。正文 markdown 里的图点不开，只套同一个框、同样不放大，不加 48px 框也不截取，免得截掉的部分再也看不到。图片和自己的文字气泡相隔 4px。
- **一条消息的多张图** 上下排列，每张同单张尺寸，不裁成宫格。超过 3 张时第一张旁边（助手的图在右，用户的图在左）有一个切换按钮，与第一张下沿对齐：展开时写「叠起」，叠起时写「展开」，键盘只经过这一个控件；生成时就给它留好位置，图都落地后才出现，免得落图时图片为它缩小。叠起后是这些图自己叠成的一摞：第一张在上、保持单张的尺寸，后两张斜着垫底，其余藏在下面，第一张角上标张数；按钮站在这一摞旁边（尺寸不一的一摞，它贴着一摞的外沿）。点按钮或点这一摞都能展开；停在底部时展开，也是从原地往下展开，对话不跟着贴底往上推。叠起和展开有动效（见 [motion.md](./motion.md) 第 4 节）。最新一轮默认展开，更早的默认叠起：一轮从一条用户消息起，run 中途送达的通知不另起一轮。读者手动展开或叠起过的以手动为准。工具行里的缩略图、输入框的附件卡、排队缩略图是过程里的小图，保持各自尺寸，只是不放大。
- **输入框的模型选择器下面不放文字**。发送受阻的提示叠在选择器上：加载中是毛玻璃加转圈，失败是淡红毛玻璃加重试图标，没有可用模型时显示 `--`。不加文字行，也不加常驻横幅。
- **输入框主动作钮** 采用 `38×38px` 纯平哑光正圆（发送 `--accent-color` + `19px` 光学回正纸飞机、停止 `--destructive`、继续 `--ok`，右下微收 `2px` 与左侧 `32px` 凹槽胶囊共享水平中线且不撑高输入框），底栏不放行内 `Enter` / `Shift+Enter` 键帽提示。
- **连接状态和 Agent 状态分开表达**。Agent 状态条里不写"重连"。离线横幅只在设备离线时出现。

## 8. 组件方案

**已定方案：**

1. **token 和视觉完全自定义。** 颜色、字号、圆角、材质、阴影全部来自上面几节，不引入任何组件库的主题。
2. **交互原语按需从 shadcn-vue 取。** shadcn-vue 底层是 Reka UI 的无样式原语；我们把源码复制进仓库，之后归我们所有、由我们维护。**新的交互原语一律从它起步**，比如 Dialog、Popover、DropdownMenu、Select、Tabs、Tooltip。为什么：焦点管理、焦点陷阱、ARIA、键盘导航、外部点击和 Esc 这些行为很难写对，Reka 已经写好；视觉则完全由我们的 token 决定。复制进来以后，把 shadcn 默认的类名换成我们的材质和 ink token，例如浮层用 `workspace-popover`，文字用 `text-ink*`，不用 `bg-popover text-muted-foreground`。
3. **已有的手写组件不主动迁移。** 只有在它被改到、并且 Reka 能补上它缺的能力时，才迁移过去。不为迁移而迁移。
4. **为 iOS 专门调过的交互保持现状**，典型的是消息长按菜单：长按时长、按压下沉、触屏宫格定位都是逐项调定的，不换成 Reka 的 ContextMenu。
5. **进出场动效由我们自己驱动。** 接入 Reka 组件时，用 `forceMount` 让内容常驻，开合交给我们的 spring/rAF 动效（见 [motion.md](./motion.md)）。不用它基于 `data-state` 的 CSS 动画。为什么：我们的动效要求可打断、能带着速度续接，CSS 的 `data-state` 动画做不到。
6. **每种反复出现的界面元素只有一个出处。** 原生元素上只差外观的角色（按钮、开关、徽章、状态灯、导航选中态）写成全局 CSS 类，放在 `src/assets/styles/utilities/`，由 `src/assets/styles/index.css` 引入，不进 Tailwind 的 layer。只有要自己管结构或行为的才写 Vue 组件，比如头像的兜底、弹窗的焦点锁定、`PillToggle` 的方向键。不给按钮、开关包一层 `.vue`，也不另起 `.mochy-*` 这类平行类名。为什么：原生 `<button>` 自带键盘、焦点、禁用和表单行为，各处真正不同的只有外观；包一层组件只是把属性翻译成类，还得转发属性、ref 和事件。代价是类名拼错时类型检查不报错。检验办法：对某种元素做一次设计决定，只需要改一处。

**角色和出处：**

| 角色 | 出处 | 用法 |
| --- | --- | --- |
| 文字按钮 | `.ms-btn`（`utilities/button.css`） | 色调 `-primary` `-quiet` `-ghost` `-ghost-danger` `-danger` `-danger-solid`；尺寸 `-sm` 28px、默认 32px、`-lg` 40px，粗指针下一律至少 40px，`-lg` 44px。淡红 `-danger` 是破坏性操作的入口，实心 `-danger-solid` 是不可撤销的终局确认 |
| 顶栏悬浮按钮 | `.header-island-btn`（同上，配 `.workspace-island`） | 聊天页顶栏 44px 独立悬浮动作按钮；纯图标圆钮加 `-icon`，窄屏（≤600px）隐字收圆加 `-collapse`；通过 `--island-bg` / `--island-solid-bg` 把底色与降级交由 `.workspace-island` 统一绘制，禁用态仅调淡子元素以免玻璃宿主出现透明度穿透 |
| 文字链接 | `.ms-link`（同上） | 12 号主题色文字，字色 `--accent-ink`（色板把它调到在会出现的每种底上 ≥ 4.65:1），点击区向外扩到 28px 高 |
| 开关 | `.ui-switch`（`utilities/switch.css`） | 36×20，开关本身就是 `<button role="switch" :aria-checked>`。`.ui-switch--sm` 28×16 只用作整行 `<button role="switch">` 里的 `aria-hidden` 状态标记，是这一行的直接子元素，状态从这一行读，没有自己的触控扩展区。开启时，浅色模式统一用白色圆钮，香槟金轨道上靠位置和轨道颜色区分状态。深色模式沿用 `--on-accent` |
| 状态灯 | `.ms-lamp`（`utilities/lamp.css`） | 6px，`-lg` 8px；`-ok` `-warn` `-err`，`-off` 是空心圈。运行灯写成 `ms-lamp ms-lamp-run`，光和呼吸来自 `tool-call.css`（和 `.tool-status-running` 同一条规则），不另写一种运行光。强制色下 `-ok` `-run` `-warn` `-err` 画成 CanvasText 实心点，`-off` 仍是 1.5px CanvasText 空心圈，开和关靠实心和空心区分 |
| 徽章、标签 | `.ms-badge` / `.ms-chip`（`utilities/badge.css`） | 徽章用品牌淡底 `--accent-fill-1`、字色 `--accent-ink`（色板把它调到在会出现的每种底上 ≥ 4.65:1）标一种状态（官方、已覆盖），标签用中性底写一个事实（默认、已保存、本机） |
| 设备的系统 | `src/features/machines/components/DeviceOsTag.vue` | 设备行副标题的开头：系统标志（Apple、Windows、Linux 三枚同为 13px 填充剪影，第 6 节）加「macOS · arm64」，画成 `.ms-chip`，不收缩，后面的主机名才截断。按设备上报的 `os`、`arch` 字段画，不猜硬件形态 |
| 导航选中态 | `.nav-selected`（`utilities/nav-selected.css`） | `fill-2` 加 `elev-0`，字重 400，自己定了字重的行名照旧（比如会话标题的 500），选中时不重排；行内的 `ink-3` 自动升到 `ink-2`，行首图标（`.nav-icon`）用 `ink`，行尾箭头算元信息，跟着升到 `ink-2`；同一文件的 `.nav-row` 让指针悬停的导航行同样把 `ink-3` 升到 `ink-2`。设置列表和聊天侧栏在用。导航栏（`SidebarNavBar.vue`）的当前项不用这个类，但读同一个 `--selected-surface`，不加 `elev-0`：手机底栏垫成和底栏同心的内胶囊，桌面侧轨是跟着当前项滑动的 40px 圆角块；图标和字仍是 `accent-ink`，当前项的图标用实心。强制色下底被去掉：`nav-selected.css` 的同一条规则给选中行和导航栏的当前项（`aria-current="page"`，手机底栏和桌面侧轨）画 2px Highlight 内描边，聚焦时让给焦点环。设置列表的焦点环平时画在行内，强制色下挪到行外，否则和选中行的内描边一模一样 |
| 输入框 | `surface-input`（`utilities/custom-utilities.css`） | 静止是无框的 `fill-1`，聚焦升到 `field`。强制色下聚焦的环随阴影一起被去掉，改画 2px Highlight 外描边，和全站的焦点环同位 |
| 列表行、分组、表单 | `.ms-row` `.ms-group` `.ms-field` 等（`src/components/settings/ui/settings.css`） | 只在设置页：这个文件跟着设置页懒加载，`features/` 也不能引用它。行默认两行高 52px（粗指针 56），单行用 `.ms-row-single` 44px（粗指针 48），添加行（`.ms-action`）和它共用这一条高度规则；组标题 12/16、字重 400，组间 28px，组标题到首行 4px；行与行之间没有线。破坏性操作不做成行，用 `.ms-btn ms-btn-lg ms-btn-danger`，按内容宽，后果说明写在它下面。添加行（`.ms-action-add`）的字用 `accent-ink`。输入框出错（`aria-invalid`）是 1px `danger` 内边；强制色下每个输入框都有 1px 系统色边，出错的改画 2px CanvasText 内描边（不用 Mark：它不随用户的对比主题走，浅色画布上几乎看不见），聚焦时让给焦点环 |
| 页头 | `src/components/settings/ui/PageHeader.vue` | |
| 单选分段 | `src/components/chat/PillToggle.vue` | 滑块是不透明的 `--raised-solid` 加 `elev-0`，圆角 6 = 轨道 8 − 内缩 2 |
| 凹槽玻璃滑块 | `.glass-thumb`（`utilities/workspace-material.css`） | 沉在 `--track` + `--elev-well` 凹槽里的磨砂玻璃滑块（纯材质：`--thumb` / 悬停 `--thumb-hover` + 135° 单层顺光切边 `--thumb-rim` + `--elev-thumb`，定位与过渡由调用方自定），见第 5 节 |
| 浮层、弹窗 | `.workspace-popover`（第 5 节）、`BaseDialog.vue`、`ConfirmDialog.vue` | 破坏性操作分两步：入口是淡红 `-danger`，它打开的 `ConfirmDialog` 里，确认是实心 `-danger-solid`，取消是 `-quiet`；不破坏数据的确认用 `-primary`。手机上两个按钮纵向叠放，确认在上 |
| 气泡、工具卡 | `message-bubble-surface.css`、`tool-call.css`、`toolCall/toolShell/` | 见第 7 节。独立工具气泡的展开内容区统一由 `toolShell/`（`ToolCallPanel`、`ToolCallDivider`、`ToolCallKvRow`）承载，靠 `.tool-bubble` 外壳统一给出 28px 眉头与左/右/下 4px 同心窄边（8px 圆角），各工具视图不再各自手写负边距出血或外层间距；悬停预览与工作区“工具原文”面板里的代码块同样使用 `.tool-code-well`（`--surface-code`） |
| 头像 | `AgentAvatar.vue`、`ModelAvatar.vue`、`ChannelAvatar.vue` | 圆形还是方砖由头像组件决定。渠道方砖 `ChannelAvatar` 用 `size`：`sm` 24/6、`md` 32/8、`lg` 48/12 |
| 品牌图形 | `src/shared/ui/BrandMark.vue` | 只画 Logo，填满头像组件给的盒子，继承它的圆角。Logo 文件 `src/assets/logo_*.svg` 以 `?raw` 引入后内联，每个实例给渐变 ID 加自己的前缀。文件根上带两种取景：`viewBox` 给方砖，`data-avatar-viewbox` 给圆形。底纸、描边按第 1 节的品牌 token：白纸只在方砖上画 0.5px 线，带自己底色的品牌和圆形都不画 |

- `utilities/` 下按角色写的类（`.ms-btn`、`.ms-link`、`.ui-switch`、`.ms-lamp`、`.ms-badge`、`.ms-chip`、`.nav-selected`）不在 layer 里，所以压得过 Tailwind 工具类。调用处需要别的尺寸或颜色时，加一个变体，不用 `!` 去改写。`surface-input` 例外：它是 Tailwind 的 `@utility`，和其他工具类同在 utilities 层，按 Tailwind 的顺序比。
- 全局样式先加载，懒加载的 CSS（设置页的 `settings.css`、组件的 `<style>`）排在后面，同等优先级时后者赢。所以别处不再定义上表里的类名；`settings.css` 里和它们配合的规则（例如 `.ms-row` 的粗指针高度）要写在被覆盖的规则后面。

**现状**（以代码为准）：

- 只有 shadcn 风格的角色名 token（第 1 节）和 `cn()`（`src/shared/lib/utils.ts`，即 `twMerge(clsx(...))`）。合并 class 统一用 `cn()`。
- 没有 `components.json`，`package.json` 里没装 `reka-ui`。第一个从 shadcn-vue 引入的原语要一并定下放在哪个目录（待定，建议放 `src/shared/ui/`），并补上 `reka-ui` 依赖。
- `src/shared/ui/` 现有的是动效容器：`Collapse.vue`（展开/收起）、`MotionList.vue`（列表进出场和移动）、`useFollowHeight.ts`，以及品牌图形 `BrandMark.vue`。
- 手写的交互组件：
  - `src/components/chat/BaseDialog.vue`：Teleport 加 `role="dialog"/"alertdialog"`、Tab 焦点陷阱、Esc 关闭，移动端从底部弹出。设置页的各个 Sheet（`ModelPickerSheet`、`ChannelIdSheet`、`OwnModelsSheet`、`BindingSheet`、`FormatSheet`）都建立在它之上。`ConfirmDialog.vue` 加 `confirm.ts` 替代了浏览器的 `confirm()`。
  - `src/components/chat/messageMenu/`：`MessageMenu`、`MessageMenuHandle`、`useMessageMenuTrigger`（长按、下沉）。
  - 开关：`.ui-switch`（见上表）是纯 CSS，没有 Vue 组件。
  - roving 焦点：`src/components/settings/ui/roving.ts` 的 `rovingKey`，给 radio group / listbox 用（一个 tab stop，方向键移动，Home/End 到两端）。
- 文字按钮走 `.ms-btn`，不建 Button 组件。设置页以外还有不少手写的文字按钮，图标按钮也还没有统一的出处：改到哪处，再把哪处收进对应的出处，不批量迁移。

### 环境详情

环境详情的「文件 / 终端 / 预览入口」与设置页共用 `PillToggle`，按文字宽度排列，选中底板跟随选项滑动。仅在支持预览时显示第三项。

工作区和临时环境的列表与详情共用状态文案。标题旁用状态灯和一行小字显示「运行中 · 30m 后休眠」。任务或终端占用时优先显示占用原因。临时环境休眠后显示清理时间。窄屏允许整段状态换行，长名称优先截断。

工作区与临时环境标题下用一行次级文字展示运行时报告的 CPU 核数和内存配额。缺少哪项就省略哪项，全部缺失时收起这一行。

电脑详情与虚拟环境共用「文件」「终端」页签。本机和支持端口预览的配对电脑还显示「预览入口」。设备管理收在更多菜单中，离线时保留页签并显示连接提示。

## 9. 改视觉的流程

1. **只改点名项。** 视觉改动只改被点名的那一项，以及由它必然推出的部分。你觉得"顺便也该调"的，比如加字重、缩图标、换颜色，先写成建议提出来，得到同意后再做，不要混进同一版。为什么：变化稍大的地方，看的人就得费力分辨是"没看习惯"还是"真的不对"。
2. **先读线上源码，再列删改。** 要替换或统一一个线上已有的效果之前，先读它的实现（比如 `workspace-material.css`），把每个组成部分列出来，逐项标明保留、改动还是删除。说"线上没有某效果"之前先查源码。对比里必须包含线上原状，不能只拿新方案的几个版本互相比。
3. **看过的原型就是基线。** 正式实现和最后一次被看过的原型之间的任何差异（文案、状态、视觉、流程）都要逐条列出，不要用"小细节"一笔带过。
4. **对比用单项局部静态图加闪切。** 每处改动单独做一张卡片：截目标元素和周边少量上下文的静态图，浅色、深色各一行，左边改前、右边改后，并提供原地闪切。整页场景对比只能作为第二入口。为什么：整页里混着十几处变化，看的人分不清是哪一处让他不舒服，而且现场加载很慢。
5. **字号和颜色一起改、一起给人看**（第 3 节）。提交时把颜色改动单独放一个 commit，方便回退。
6. **改 token 取值就要算全影响面**：`grep` 出这个 token 的全部用法，并写进汇报。
7. 提交前跑 `bun run format:check`、`bun run lint`、`bun run type-check`。

## 10. 现状偏离（改到时收口，新代码别照抄）

- `text-muted-foreground` 45 处，都在 `src/pages/` 下的演示和实验页，应该换成 `text-ink-2` / `text-ink-3`。
- 不在网格上的圆角：`rounded-[3px]`、`rounded-[14px]` 共 3 处（`grep -rnE "rounded-\[[0-9]+px\]" src`）。`PillToggle` 的 `rounded-[6px]` 不算：它是同心圆角，轨道 8 − 内缩 2（第 8 节，也是 `design-tokens.css` 圆角段写的嵌套规则）。
- 不是 4 的倍数的间距（见第 4 节）。
- `text-destructive`（旧的 shadcn 角色）还有约 25 处（`git grep -n "text-destructive" -- src`）。危险文字的出处是 `text-danger-ink`，改到时换过去，淡底 `bg-destructive/10` 换成 `bg-danger-soft`。
- 不可撤销的终局确认应该走 `.ms-btn-danger-solid`（第 8 节「浮层、弹窗」一行）。`CloudSpaceSidebar.vue` 的确认按钮还是手写的实心 `bg-danger`。
- 回底悬浮按钮 `BackToBottomButton.vue` 仍使用旧版 `hsl(var(--background) / 0.8)` + `color-mix` 彩色状态水滴底色与 `backdrop-blur-md`（改到回底按钮时再一并收口并给预览）。
