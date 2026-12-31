# 桌面首版计划

状态：第 2 节（2.6 只做了后端，前端入口推后；含 2.8 未同步云空间关闭、容器页按能力隐藏与 `~/.agents/skills` 实时发现）、第 3 节和 4.4（网页搜索与本机记忆）已实现，各节的“进度”写了做在哪里、和计划的出入、还没实测的部分；4.1–4.3 与第 5 节未做。记的是桌面第一个对外版本还差什么、先做什么。首版只发 macOS。路径相对模块根。

## 1. 目标和约束

- 目标：桌面版像一个认真做过的桌面应用，而不是把网页套进窗口：装得上、出错看得见、关了窗口任务照跑、本机的操作顺手。
- 约束（`docs/principles.md`）：业务代码里没有“如果是桌面就……”。每一项都要落在下面四种位置之一：
  - **外壳**：`cmd/desktop` 的窗口层，以及 `scripts/desktop`、CI；
  - **提供方**：按轴划分的实现，由 `cmd/desktop` 挑；没有提供方的形态就没有这项能力；
  - **能力事实**：服务端从数据或部署配置得出、告诉前端的事实（例如“这台电脑是本服务端自己的主机”“能不能被远程连入”），前端按事实显示，不按形态；
  - **通用功能**：所有形态都受益的功能，桌面只是最先用上。
- 页面和外壳之间只走同源 HTTP，不经 Wails 的资源服务和绑定（`docs/decisions.md` 1.7）。外壳要给页面的能力，也做成服务端的接口。

## 2. 首版要做的（按重要性排序）

排序依据：先是装不上；再是坏了看不见、做到一半被打断；再是走不通的界面；最后是质感。

### 2.1 装得上（外壳：安装脚本和 CI）

- 现状：`scripts/desktop/build.sh` 只做 ad-hoc 签名；默认只编 darwin/arm64；CI 没有桌面构建任务，也没有发布渠道。浏览器下载的 ad-hoc 包会被 Gatekeeper 拦下，用户要去“隐私与安全性”里放行。
- 要做：首版不做 Developer ID 签名和公证（见 4.3），改用安装脚本分发：
  - 一条 `curl … | sh` 按 `uname -m` 下载对应架构的包，解压到“应用程序”。curl 下载的文件不带隔离标记，Gatekeeper 不拦。
  - `build.sh` 出 arm64 和 amd64 两个包；CI 在打 tag 时出包并发布。
  - 发布渠道待定：仓库现在是私有的，外人下载不了它的 Releases。
- 进度：已实现。`scripts/desktop/install.sh`（发布时叫 `install-desktop.sh`）按 CPU 下载 `Mochy-darwin-<arch>.tar.gz`，对 `SHA256SUMS` 校验，换进“应用程序”（不可写时 `~/Applications`）；`build.sh` 默认出两个 macOS 包和 Linux 包，并在输出目录写 `SHA256SUMS`、放安装脚本；`.github/workflows/release.yml` 在推 `v*` tag 时于 macOS runner 上出包，连同用户机器客户端（二进制、`install.sh`、`install.ps1`）传到这个 tag 的 Release，两者共用一份 `SHA256SUMS`。桌面安装脚本和服务端 `machines.download_url` 默认都指向本仓库最新 Release，仓库公开并发出第一个 `v*` tag 之前外人仍下载不了；`--download-url` 和部署配置可以指到别处。本机实测过出包、从本地目录安装、覆盖升级、校验不符时拒绝；装好的 app 没有隔离标记。CI 任务还没在 GitHub 上跑过。
- 代价：ad-hoc 签名的身份每次构建都变，用户给过的系统授权（访问文稿、桌面、下载文件夹，控制别的应用）每次升级都要重新给一遍。

### 2.2 webview 里会失效的浏览器能力（提供方和能力事实，不改 Wails）

- 现状：窗口用 Wails v3 的免 cgo（purego）后端。它的 macOS WebKit 委托只处理导航生命周期、渲染进程重启、摄像头和麦克风、文件选择面板，没有导航策略、新窗口和下载（`webview_window_darwin_purego.go`）。v3 的 cgo 后端和 v2 也一样：Wails 的做法是前端自己调用 `BrowserOpenURL`，而我们的页面不用 Wails 的运行时（`docs/decisions.md` 1.7）。上游的 issue #5799、#5043、#6528 和 PR #6300 都还开着。于是在桌面上：
  - 聊天消息里的 Markdown 链接没有 `target`，点外部链接会让整个窗口跳走，没有地址栏和后退按钮；
  - `target="_blank"` 的链接（渠道文档、网页搜索和抓取结果、云对象）点了没反应；
  - 云空间下载、导出对话图片，没反应或在窗口里直接打开文件；
  - WKWebView 不提供网页的 `Notification`，运行结束、agent 提问的系统提醒（`web/src/shared/services/systemNotification.ts`）一条都不会弹。
- 思路：不 fork、不改 Wails。桌面上服务端和用户在同一台电脑上，WebView 做不了的事交给服务端，由 `cmd/desktop` 选用的提供方调 Wails 现成的 Go 接口（`Browser.OpenURL`、通知服务、`Show`/`Focus`/`ExecJS`/`SetURL`）。服务端把“能在这台电脑上打开链接、保存文件、弹通知”作为能力告诉前端；前端只看能力，不看形态。没有这个提供方的形态，前端照浏览器的标准做法。
- 要做：
  - **外部链接**：前端统一接管点击，指向别的源的 http(s) 链接不让当前页跳走：有能力时交给服务端，用系统浏览器打开；没有能力时开新标签页。同源但要求开新窗口的链接（例如云对象的签名链接）在有能力时同样交给系统浏览器：窗口开不出新窗口。服务端只接受 http 和 https。这一条改变了浏览器里的行为（以前在当前页打开），所以加一个开关，默认开，关掉恢复在当前页打开。开关是本设备的偏好，和系统通知开关一样存在本机（`web/src/shared/stores/preferenceStore.ts`），服务端不改。开关只管没有这项能力时的做法；有这项能力时一律交给系统浏览器，因为窗口没有地址栏和后退，在当前页打开就回不来了。
  - **云空间下载**：本地存储的下载链接本来就带签名、不需要 cookie（`internal/blob/localfs/sign.go`）。有能力时把它交给系统浏览器，由浏览器下载到“下载”文件夹。
  - **导出对话图片**：图片在页面里生成，没有现成链接。有能力时发给服务端，存进“下载”文件夹。
  - **通知**：什么时候提醒的规则留在前端。有能力时前端把通知交给服务端，由提供方用原生通知弹出；用户点通知，外壳把窗口提到前面，再用 `ExecJS` 发一个“打开某个页面”的消息，前端已经在处理 service worker 发来的同一种消息。通知权限也经服务端申请和查询。
  - **兜底**：前端接管不到的导航（例如脚本直接改地址）仍会让窗口跳走。托盘加一项“重新载入 Mochy”，用一张新票据把窗口带回首页。
- 先验证：动手前在打包好的 app 里逐项确认上面四种失效；ad-hoc 签名的 app 能不能拿到通知权限也要实测，拿不到的话通知这一项等 4.3 的签名。
- 为什么靠前：这些是用户以为能用、其实悄悄坏了的功能。
- 进度：已实现（L0 `hostui` 及其规则 `Screen`、原生 HTTP 入口 `hostui/httpapi` 的 `/api/host-ui*`、提供方 `hostui/wails`、`cmd/desktop`、前端），见 `docs/decisions.md` 1.8。通知服务起不来（不在 .app 里运行、没有会话总线）时只是通知不可用，链接、下载照常，窗口照常打开。打包好的 app 里实测过：通知服务能起来，服务端照常服务；四种失效的逐项确认、ad-hoc 签名下能否拿到通知权限，要人在窗口里点，留给第 3 节的验收清单。

### 2.3 启动失败看得见（外壳）

- 现状：服务端启动失败时，`cmd/desktop/main.go` 的 `runWindowed` 直接 `os.Exit`，用户只看到 Dock 图标闪一下；第二次启动遇到“没有响应”，只写到标准错误和日志。
- 要做：用原生对话框说明失败原因，附“打开日志所在文件夹”（`logs/desktop.log`）。
- 进度：已实现（`cmd/desktop/windows.go` 的 `showFailure`）。取得实例失败（没有响应、已在运行）时单开一个对话框；服务端启动或运行中失败时在已有的应用上弹。按钮 Show Log 在访达里选中 `logs/desktop.log`；托盘和 Help 菜单平时也有 Show Log。服务端和内嵌的本机执行器写同一个日志，独立客户端在终端里显示的每条执行记录，桌面上只在这个文件里。打包好的 app 里用非 loopback 的监听地址造过一次启动失败：进程停在对话框上，没有一闪而过；对话框本身没有截图核对。

### 2.4 运行中的任务不被悄悄打断（外壳）

- 现状：
  - 关最后一个窗口只隐藏，进程和运行照旧（`docs/decisions.md` 1.7），但没有任何防 App Nap、防系统空闲睡眠的处理。窗口隐藏后进程可能被系统节流，长任务被拖慢；空闲睡眠会打断正在跑的命令。
  - 从菜单、Dock 或托盘退出时直接排空服务端，运行中的任务在宽限期后被打断，没有提示。
- 要做：外壳读同一个事实“现在有没有在跑的任务、有几个”，不自己判断规则：
  - 有任务时持有系统的活动声明和防睡眠声明，没有时释放；
  - 有任务时退出先确认“有 N 个任务在运行，退出会中断”。
- 进度：已实现。事实是本机主人没结束的运行数（`host/wire` 的 `Runtime.ActiveRuns`，即 `run/app` 的 `ListActiveRuns`）；外壳每 5 秒读一次，有运行时持有 `NSActivityUserInitiated`（含不因空闲睡眠），没有时放开；菜单、Dock、托盘退出前读一次，有运行就先问。等用户回答问题的运行也算在跑，它自己有离开计时。Linux 上不持有任何声明（首版只发 macOS）。`TestAwakeHoldsIdleSleepWhileOn` 用 `pmset` 核对声明的持有和放开。

### 2.5 设备页不教走不通的路（能力事实）

- 现状：桌面只监听 loopback，别的电脑连不进来，但设备页（`web/src/features/machines/components/DevicesView.vue`）仍然教用户在另一台电脑上跑安装命令配对。本机在设备页里完全看不见：兼容层的 `GET /v1/machines` 只列配对的电脑。
- 要做：
  - 能不能被远程连入是部署的事实（`ListenScope`）。服务端把“这里不能配对”作为能力告诉前端，前端隐藏配对入口。
  - 本机作为只读项出现在设备页：不能撤销，显示连接状态。数据来自 machine 自己的列表（带上来源和在线状态），不借 environment 的默认电脑接口。
- 进度：已实现，和计划有两处出入。一是能力事实取的是“有没有给别的电脑连入的入口”（是否配置了用户电脑、挂了 daemon 端点），而不是直接看 `ListenScope`：单机形态也只听 loopback，却可能经反向代理接受配对，`ListenScope` 判断不了。二是事实放在原生路由 `GET /api/machines/host`（`{"pairing", "host"}`，host 来自 machine 的列表里来源为本机的那台），不往 `GET /api/machines` 里加字段。桌面上只挂列表路由，配对、改名、撤销的路由不挂；设备页不显示“添加设备”和空状态，只显示“本机”一行。

### 2.6 在 Finder 里显示、用编辑器打开（提供方和能力事实）

- 现状：工具卡片里的文件路径只能看，不能点。
- 要做：由 2.2 的同一个提供方实现“在 Finder 里显示”和“用默认程序打开”。前端在两个事实都成立时显示入口：服务端声明了 2.2 的本机能力，并且路径属于 `host_id` 那台电脑（挂载的就是本服务端自己的主机）。不往电脑的执行协议里加新操作。
- 进度：后端已实现，前端入口推后，首版不做。`hostui` 的 `Reveal`、`OpenPath`（只认绝对路径），提供方 `hostui/wails`，原生入口 `POST /api/host-ui/reveal`、`/api/host-ui/open-path`；现在没有页面调用。负责人定的约束：不在工具卡片上加按钮，那样桌面和服务端的卡片就不一样了；以后做时，入口是点文件名打开，或者放进右键菜单。

### 2.7 窗口细节（外壳）

- 记住窗口大小和位置。
- Cmd+N 开新窗口，Cmd+W 隐藏窗口。
- 菜单栏图标换成单色模板图，现在用的是彩色的 `icon-192.png`。
- 可选：登录时启动。
- 进度：前三项已实现，登录时启动没做。窗口位置用 macOS 自己的窗口帧自动保存（只第一个窗口，屏幕变了系统会挪回可见处），Linux 上不记；应用菜单换成自己的一套（File 里加 New Window，Cmd+N），顺带去掉了 Wails 默认 Help 菜单里会把窗口带到 wails.io 的一项；菜单栏图标是由 `favicon.svg` 生成的单色模板图 `cmd/desktop/tray-template.png`。

### 2.8 未同步云空间关闭、容器页隐藏与本机技能目录（提供方和能力事实）

- 现状：桌面端尚未接通云空间同步、也不配置容器沙箱，却仍注册云空间工具、挂载云空间路由，且前端一直显示云空间和容器标签页；本机技能目录也没有默认接通 `~/.agents/skills`。
- 进度：已实现，见 `docs/context-construction.md`。
  - **云空间关闭**：`cmd/desktop` 通过 `wire.Options.DisableCloudSpace: true` 装配，不注册云空间工具、不挂 `/api/cloud-space/*`、`/api/v1/cloud-space/*` 与 `/api/signed/cloud-space/*`、`Read` 拒绝 `space:/` 同时保留本地图片读取、`UserSkills` 置空；`/api/capabilities`（及 `/capabilities`）暴露 `"cloud_space": false`，业务代码零形态分支。
  - **前端按能力显隐**：侧边导航和布局根据 `/api/capabilities` 的 `cloud_space` 与 `sandboxes` 事实分别隐藏云空间和容器入口，命中已禁用视图时自动回退到对话页。
  - **本机技能实时发现**：`cmd/desktop` 默认将 `SkillsDirs` 指向 `~/.agents/skills`（可用 `--skills-dirs` / `SKILLS_DIRS` 覆盖），运行中新增或修改技能无需重启即可被 `GET /api/skills` 发现，并在预设或会话选中后按纪元增量注入。

## 3. 发布门槛：窗口层验收

- 现状：e2e 的 S10 用 `--headless` 跑，窗口层没有自动化覆盖：票据换 cookie、隐藏和再显示、第二次启动交接、托盘、退出时排空。2.2 的几项也只能实机看。
- 要做：在 `docs/verification.md` 加一份桌面发布前的手动验收清单，每次出包按清单走一遍。它不参与上面的排序，是每次发布都要过的门槛。
- 进度：清单在 `docs/verification.md` 8.4 节，还没有按它走过一遍。

## 4. 暂缓，以后作为单独的功能做

这几项不进首版清单，各自单独立项。4.1、4.2、4.3 的签名和 4.4 是负责人定的；4.3 的钥匙串因为依赖签名，随签名一起推后。

### 4.1 agent 在本机的执行权限和项目文件夹（通用功能）

- 现状：
  - 桌面上 agent 不经确认就能执行任意命令；文件工具不限根目录（和旧客户端一致，`internal/tools/app/outside_test.go`）；默认电脑也不再弹挂载卡片。
  - 没指定目录的 world 一律从用户主目录开始（`cmd/desktop/desktop.go` 的 `localMachine`）。hostexec 的 world 已经有 `Root`（“用户批准过的目录”），但 environment 的挂载不带目录。
- 方向：
  - 会话级的执行模式，比如“执行命令前问我 / 自动”，询问用 inbox 的卡片；和 `docs/default-environment.md` 第 6 节的命令级权限一起设计。
  - 会话可以选一个文件夹作为工作目录；选择方式要对配对电脑同样成立，例如由服务端在那台电脑上列目录、前端补全路径。
  - 在页面里看得到本机执行过什么：独立客户端在终端里实时显示每条执行记录，桌面上这些记录只写进 `logs/desktop.log`。和执行模式一起设计。

### 4.2 首次启动引导

- 现状：装完第一屏是空的聊天，没有配置模型时用不了。
- 方向：没有可用模型时引导配置；这是共用的前端流程，各形态一样。
- 同一类：没有任何执行环境（没有沙箱，也没有电脑）时，Agent 模式里给一句事实性的提示，指到设备页去连电脑。不阻止启动，也不阻止进入 Agent 模式：配对要服务端先跑起来。

### 4.3 Developer ID 签名、公证，以及依赖签名的钥匙串

- 为什么暂缓：要加入 Apple Developer Program（每年 99 美元）。负责人打算做 iOS 原生 app 时一起加入，届时一并做。
- 要做：Developer ID 签名、hardened runtime、公证并装订 app 和 DMG、universal 包、CI 出 Draft Release。调研结论（entitlements、公证流程、runner、版本号、负责人要准备的证书和 key）在做的时候整理进本节。
- 根密钥放进 macOS 钥匙串（`RootKeyStore` 加一个钥匙串提供方，由 `cmd/desktop` 挑，首次启动把文件里的密钥迁过去、删掉文件）也放在这里：钥匙串条目的访问控制按签名身份认，ad-hoc 签名每次构建都变，升级后要么每次弹窗，要么读不到。在此之前，根密钥仍是状态目录里的明文文件（`internal/host/data/statedir.go`），和它加密的数据库放在一起。

### 4.4 网页搜索（通用功能）

- 进度：已实现，见 `docs/web-search.md`。`WebSearch`、`WebFetch` 在每种形态上都注册，定义逐字相同；谁去搜、谁去抓是每个用户在“设置 → 网页搜索”里的选择，key 存在服务端、用根密钥派生的子密钥加密。桌面没有部署默认，“自动”就是用对话模型自带的搜索、由本机直接抓取，`cmd/desktop` 不需要任何搜索代码。真上游实测还没做（`docs/web-search.md` 5.3）。
- **本机记忆（`~/.agents/memories`）**：`cmd/desktop` 默认开启记忆（`Memory.Enabled = true`）并通过 `wire.Options.MemoryDir` 指向 `~/.agents/memories`（可用 `--memories-dir` / `MOCHY_MEMORIES_DIR` 覆盖），由 `memory/data.Local` 直接读写本机 Markdown 文件（不经云空间、不建 `files_entries`）；单用户身份外拒绝平面本地目录。用户开关 `memory_enabled` 仍默认关闭，未开启时不建目录、不跑提取；开启后在 Epoch 注入直接给出本机目录路径，不输出 `cloud_pull`/`cloud_push` 指引。

## 5. 以后再说

- Windows 的 Authenticode 代码签名与凭据管理器存根密钥（桌面版已正式支持 Windows 打包、命名管道控制通道与 `install-desktop.ps1` 安装脚本，见 `docs/decisions.md` 1.7）。
- Linux 的发行版包签名（如 `.deb`/Flatpak）以及根密钥放进 Secret Service（桌面版已支持 Linux 打包、GTK4/WebKitGTK 6.0 原生钩子与 `install-desktop.sh` 安装脚本，见 `docs/decisions.md` 1.7）。
- 挂载的是本机时，拖进对话的文件直接按路径引用，不再上传。
- 全局快捷键唤起窗口。
- 状态目录的备份、重置入口。macOS 卸载和手动备份、恢复步骤见[快速开始](quickstart.zh-CN.md#卸载与保留数据)。
