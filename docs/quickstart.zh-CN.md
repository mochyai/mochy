[English](quickstart.md) · **简体中文**

# 快速开始

无需安装 Go、Bun 或 Node 从头编译，按使用场景任选一种方式即可直接启动。需要本地开发或自行编译时，见文末[从源码构建](#从源码构建)。

| 使用场景 | 启动方式 | 登录和存储 |
| --- | --- | --- |
| 在 Mac、Windows 或 Linux 上用独立桌面窗口，让 Agent 直接操作本机 | [桌面版](#桌面版) | 本机免登，SQLite |
| 在个人服务器、NAS 或本机用 Docker 一键体验 | [单机版（Docker Compose）](#单机版) | 单密码登录（`MOCHY_PASSWORD`），SQLite + 本地目录 |
| 已有数据库、对象存储和统一身份服务 | [云端部署](#接入-oidc) | OIDC、PostgreSQL、S3 |

打开页面不需要预先准备模型密钥。启动后进入「设置 → 渠道 → 添加渠道」选择模型服务、填写密钥并勾选要启用的模型即可开始对话。

## 桌面版

- **macOS / Linux**：在终端执行下面一行命令，自动识别系统与芯片架构、校验 `SHA256SUMS` 并完成安装启动：

```sh
curl -fsSL https://raw.githubusercontent.com/mochyai/mochy/main/scripts/desktop/install.sh | sh
```

  - macOS 自动清理隔离标记（免 Gatekeeper 拦截弹窗），将 `Mochy.app` 装入 `/Applications`（无写权限时退回 `~/Applications`）。
  - Linux 装入 `~/.local/share/mochy-desktop` 并写入 `~/.local/bin/mochy-desktop` 软链及桌面应用菜单项。运行时依赖 GTK4 与 WebKitGTK 6.0（Debian/Ubuntu：`sudo apt install libgtk-4-1 libwebkitgtk-6.0-4`；Fedora：`sudo dnf install gtk4 webkitgtk6.0`；Arch：`sudo pacman -S gtk4 webkitgtk-6.0`）。

- **Windows**（PowerShell，Windows 11 自带 WebView2 Runtime；Windows 10 如未安装需先装 Evergreen WebView2 Runtime）：

```powershell
irm https://raw.githubusercontent.com/mochyai/mochy/main/scripts/desktop/install.ps1 | iex
```

  校验 `SHA256SUMS`（Windows 11 ARM64 自动兼容 x64 包），免 `Zone.Identifier` 拦截标记装入 `%LOCALAPPDATA%\Programs\Mochy\Mochy.exe`、创建开始菜单快捷方式并启动。

也可以前往 [GitHub Releases](https://github.com/mochyai/mochy/releases/latest) 手动下载对应系统的安装包（`Mochy-Desktop-macos-arm64.zip`、`Mochy-Desktop-windows-x64.zip` 或 `Mochy-Desktop-linux-x64.tar.gz`）。

桌面应用已内嵌前端页面与本机服务，无需另起进程。需要在浏览器中打开时，点击右上角桌面控制菜单里的「浏览器」，或在菜单栏（macOS）/ 系统托盘里选择「Open in Browser」。

### 卸载与保留数据

**关窗不会自动退出后台服务。** 卸载、备份或恢复前，等任务完成，从菜单栏（macOS）或系统托盘选择「Quit Mochy」（或按 `Cmd+Q` / `Ctrl+Q`），等应用完全退出。

卸载时，只删除应用本身，本地对话和附件会保留，重装后沿用原数据目录即可：

- **macOS**：把使用的 `Mochy.app` 移到废纸篓（安装脚本默认放在 `/Applications` 或 `~/Applications`，源码构建产物在 `dist/desktop/`）。
- **Linux**：删除 `~/.local/share/mochy-desktop`、`~/.local/bin/mochy-desktop`、`~/.local/share/applications/io.github.mochyai.mochy.desktop` 和 `~/.local/share/icons/hicolor/512x512/apps/io.github.mochyai.mochy.png`。
- **Windows**：删除安装目录（安装脚本默认在 `%LOCALAPPDATA%\Programs\Mochy`）和开始菜单快捷方式 `Mochy.lnk`。

默认数据目录（用 `--state-dir` 或 `MOCHY_STATE_DIR` 改过位置的，以实际目录为准）：

- **macOS**：在访达按 `⇧⌘G`，输入 `~/Library/Application Support/mochy/desktop`。
- **Linux**：`~/.config/mochy/desktop`（如设了 `XDG_CONFIG_HOME` 则为 `$XDG_CONFIG_HOME/mochy/desktop`）。
- **Windows**：在资源管理器地址栏输入 `%APPDATA%\mochy\desktop`。

**以下步骤只适用于桌面版独占的数据目录。请勿整体移动或替换共用目录。**

- **备份**时把整个数据目录复制到另一处私密位置。默认根密钥和数据库都在里面，妥善保管副本。若另设了 `MOCHY_ROOT_KEY`，恢复时还需沿用原值。
- **恢复**时先把现有数据目录移到别处保留，再把备份整份复制回原路径，避免合并或覆盖。启动 Mochy，核对对话和附件。

不要移动或删除默认目录的上一级 `mochy`，那里可能有独立电脑客户端的配对信息。按默认配置，备份不含本机技能（`~/.agents/skills`）、记忆（`~/.agents/memories`）和其他位置的工作文件。请保留这些文件，按需另行备份。

## 单机版

适合在个人服务器、NAS 或本机用预编译容器快速跑起来，无需克隆代码仓库。只需安装 Docker 和 Docker Compose（官方预编译镜像目前构建为 `linux/amd64`：x86_64 主机与开启 Rosetta/QEMU 的 Apple Silicon Mac 可直接运行；未启用 `amd64` 模拟的纯 ARM64 Linux 主机请参考文末[从源码构建](#从源码构建)）。

新建一个空目录，下载 [`compose.single.yaml`](compose.single.yaml)，写入访问密码 `MOCHY_PASSWORD` 并启动：

```sh
mkdir mochy && cd mochy
curl -fsSLO https://raw.githubusercontent.com/mochyai/mochy/main/docs/compose.single.yaml
umask 077 && printf 'MOCHY_PASSWORD=%s\n' '换成你自己的强密码' > .env
docker compose -f compose.single.yaml up -d
```

打开 `http://服务器或本机地址:52538`（可通过在 `.env` 中加 `MOCHY_PORT=端口` 修改映射端口），输入刚才设置的访问密码即可进入。

- **单目录持久化**：SQLite 数据库、自动生成的根密钥和上传附件全部保存在当前目录的 `./data` 下。执行 `docker compose -f compose.single.yaml down` 停机后，备份整个 `./data` 目录与 `.env` 即完成完整备份。
- **升级镜像**：在同一目录下执行 `docker compose -f compose.single.yaml pull && docker compose -f compose.single.yaml up -d`。
- **公网与远程访问安全**：若通过公网远程访问（例如手机在外面连接云服务器），请在 `.env` 中加入 `MOCHY_BIND=127.0.0.1` 关闭公网明文直连端口，再通过同机 Caddy、Nginx 或 Cloudflare Tunnel 等 HTTPS 反向代理将域名转发到 `127.0.0.1:52538`（同源 HTTPS 反代开箱即用，无需额外配置域名变量）；若使用 Tailscale 等私网组网访问，可将 `MOCHY_BIND` 设为私网网卡地址，避免在公网上用明文 HTTP 传输密码与会话。
- **独立源 Web 预览（分级支持）**：
  - 本机回环启动（桌面版或监听 `127.0.0.1` 且未配公网 `MOCHY_SITE_URL` 的单机版）：零配置自动使用 `http://<id>.localhost:<端口>`。
  - 单机自建有 1 个域名（如 `mochy.example.com`）：无需另买第二主域，在 `.env` 配置同主域非重叠泛解析子域 `MOCHY_PREVIEW_DOMAIN=preview.example.com`，并在外层 HTTPS 反向代理中将 `*.preview.example.com` 与主站同样转发到 `127.0.0.1:52538` 即可（`web` 容器会自动按 `MOCHY_PREVIEW_DOMAIN` 将预览子域透传给后端），预览运行在 `https://<id>.preview.example.com`。
  - 单机自建无域名（局域网/裸 IP）：在 `.env` 配置独立预览端口池 `MOCHY_PREVIEW_LISTEN=:52540-52549`（若仅需同时打开 1 个预览，也可配置单端口 `:52539`）并映射对应端口段，每个活跃预览独占一个端口源 `http://<访问主机>:<端口>` 与按端口隔离的 Cookie（`mochy_preview_<端口>`），多标签并发互不串用，且自动剥离主站会话 Cookie。
  - 远端单机未配置上述任一项时，预览保持默认关闭（`preview_mode: disabled`）；多实例云端（`--form=cloud`）强制要求不同根域（`eTLD+1`）的 `MOCHY_PREVIEW_DOMAIN`。

## 接入 OIDC

多用户部署（单机接 OIDC 或多实例云端）从这里开始。以下示例让页面和 API 共用一个 HTTPS 地址，请把示例域名和客户端 ID 换成自己的值。

1. 在身份服务中注册应用，启用授权码流程和 PKCE（S256），允许 `openid profile email`。登记回调地址 `https://chat.example.com/api/auth/callback`。
2. 创建 `configs` 目录并新建 `configs/config.yaml`。`provider` 必须与身份服务发现文档里的 `issuer` 完全一致；服务端默认在 `base_url` 后拼接 `/api/auth/callback`。

```yaml
server:
  base_url: https://chat.example.com
auth:
  enabled: true
  provider: https://id.example.com
  client_id: mochy
  frontend_url: https://chat.example.com
  cookie_secure: true
```

> 注意：OIDC（`auth.enabled: true`）与单密码模式（`MOCHY_PASSWORD`）二选一，请勿同时设置。前端会自动根据后端 `/api/capabilities` 识别登录方式，无需单独重新打包网页。

## 云端部署

[`docs/compose.yaml`](compose.yaml) 直接使用官方预编译镜像 `ghcr.io/mochyai/mochy:latest` 与 `ghcr.io/mochyai/mochy-web:latest`，挂载上一节准备好的 `configs/config.yaml`。先准备好容器可访问的 PostgreSQL 数据库和可读写的 S3 存储桶。

在 `configs/cloud.env` 中填写下列值。只允许部署用户读取这个文件，不要提交到仓库。

```dotenv
MOCHY_DSN=postgres://USER:PASSWORD@db.example.com:5432/mochy
MOCHY_BLOB_URL=s3://YOUR_BUCKET?region=us-east-1
AWS_ACCESS_KEY_ID=YOUR_ACCESS_KEY_ID
AWS_SECRET_ACCESS_KEY=YOUR_SECRET_ACCESS_KEY
MOCHY_ROOT_KEY=YOUR_ROOT_KEY
OIDC_CLIENT_SECRET=YOUR_CLIENT_SECRET
```

- 首次部署用 `openssl rand -hex 32` 生成根密钥并妥善备份。重启和增加实例时沿用同一个值。
- 使用 S3 兼容服务时，按需在存储地址后加 `&endpoint=https://s3.example.com&use_path_style=true`。使用无密钥的 OIDC 客户端时，删除最后一行。

```sh
docker compose -p mochy -f docs/compose.yaml up -d
```

停止服务用 `docker compose -p mochy -f docs/compose.yaml down`，命名卷 `data` 会保留。

多实例共用 PostgreSQL、S3、根密钥和 OIDC 配置，每个实例独占自己的数据卷和监听端口。

### 通过反向代理直传 S3

单机和多实例使用 S3 时，可以给浏览器和模型服务一个独立的 HTTPS 地址。桶仍保持私有，客户端凭短期签名上传或下载，文件不经过应用服务器。默认无需配置代理。如需完整的 L0–L3 分级交付方案（含 Caddy/Nginx、Cloudflare Worker、AWS CloudFront OAC/Lambda@Edge 模板与 `--check-delivery` 10 秒自检），见[文件交付分级部署指南](file-delivery.zh-CN.md)。

已有 S3 配置时，只需加 `MOCHY_PRESIGN_PUBLIC_ORIGIN=https://files.example.com`。同一选项按 `--presign-public-origin`、`MOCHY_PRESIGN_PUBLIC_ORIGIN`、配置文件 `storage.presign_public_origin` 的顺序取值。地址只含 HTTPS 协议、主机（域名用 ASCII 形式）和可选端口，可带末尾的 `/`。使用本地文件存储时设置此项会导致启动失败。

SDK 默认按 `blob_url` 指定的存储签名。原有的 `presign_endpoint` 在签名前指定另一个存储端点，适用于签名和服务端读写使用不同端点的部署。`presign_public_origin` 在签名后只替换交付地址。两项可同时用，任一项都声明签名链接可供公网访问，模型服务可能收到签名下载链接。服务端读写和签下载链接前的对象检查仍走 `blob_url`。

- 只使用受信任的专用反向代理，固定回源目标并校验上游 TLS。回源时恢复 SDK 实际签署的 `Host`（含非默认端口）。路径式桶名留在路径中，虚拟主机式桶名在 `Host` 中，例如 `bucket.s3.example.com`。代理不可用客户端传入的主机选择上游。
- 原样转发 GET、PUT 的路径和转义、完整查询串、正文及签署头（包括长度、类型和校验头），保留下载响应头。禁止重写路径、重新签名和重定向。按应用来源配置浏览器跨域访问，允许预检和所需的上传头。
- 每次都由存储验签。禁用代理缓存，避免签名失效后仍能获取文件。完整链接等同临时授权，代理、上游和监控日志均应排除查询串、授权头和文件内容。

## 检查服务

单机和云端都可以在服务所在机器上执行以下命令：

```sh
curl -fsS http://127.0.0.1:52538/readyz
curl -fsS http://127.0.0.1:52538/api/capabilities
```

第一条应返回 `"ready":true`。第二条的 `form` 和 `identity` 按模式区分：
- 本机免登单机版：`form` 为 `single`，`identity` 为 `local`；
- 密码登录单机版（设了 `MOCHY_PASSWORD`）：`form` 为 `single`，`identity` 为 `builtin`；
- 单机接 OIDC：`form` 为 `single`，`identity` 为 `oidc`；
- 云端多实例：`form` 为 `cloud`，`identity` 为 `oidc`。

使用 OIDC 时，先确认 `identity` 为 `oidc`，再通过同机 HTTPS 反向代理将整个站点转发到 `http://127.0.0.1:52538`，保留路径，支持流式响应和 WebSocket（若还额外配置了独立沙箱预览通配符域名 `preview_domain`，将该通配符域名的反向代理直接指向 `mochy` 容器的 `52538` 端口）。打开站点，确认能跳转到身份服务、登录后回到 Mochy，再上传并下载一个测试文件。

## 从源码构建

需要自行修改代码或从源码运行 Mochy 时，准备一份干净的源码，安装 Go 1.26+、Bun 1.3.14 和 Node.js 22.12+。以下命令均在仓库根目录执行。

### 源码构建桌面版

- **macOS**（Intel Mac 将两处 `arm64` 换成 `amd64`）：

```sh
scripts/desktop/build.sh dev dist/desktop darwin/arm64
open dist/desktop/Mochy-arm64.app
```

- **Linux**（ARM64 将 `amd64` 换成 `arm64`；输出 `dist/desktop/Mochy-Desktop-linux-x64.tar.gz`，可用 `dist/desktop/install-desktop.sh --download-url dist/desktop` 安装到本地用户目录）：

```sh
scripts/desktop/build.sh dev dist/desktop linux/amd64
```

- **Windows**（可在 macOS / Linux 下交叉编译，ARM64 将 `amd64` 换成 `arm64`；输出 `dist/desktop/Mochy-Desktop-windows-x64.zip`，可直接解压运行 `Mochy.exe`，或用 `.\dist\desktop\install-desktop.ps1 -DownloadUrl dist\desktop` 安装本地构建产物）：

```sh
scripts/desktop/build.sh dev dist/desktop windows/amd64
```

### 源码启动单机服务

同一份前端构建产物适用于本机免登、`MOCHY_PASSWORD` 与 OIDC 所有模式，只需构建一次：

```sh
(cd web && bun install --frozen-lockfile && VITE_API_BASE_URL= bun run build)
GOWORK=off go build -o ./server ./cmd/server
```

服务端会自动读取环境变量及工作目录下的 `configs/config.yaml`，首次试用请在未放其他部署配置的环境中启动，并选一个空数据目录：

```sh
DATA="$HOME/.mochy-single"
mkdir -p "$DATA" && ./server --dsn="sqlite:$DATA/db" --state-dir="$DATA/state" \
  --frontend-dir=web/dist
```

打开 <http://127.0.0.1:52538/> 即可使用（纯离线环境无法拉取在线模型目录时，可在启动参数末尾追加 `--model-catalog-url=off`）。

> **安全边界提示**：不设 `MOCHY_PASSWORD` 的本机免登模式严格锁定回环地址 `127.0.0.1`，仅供本机自己使用。若部署到远端服务器供手机或其他电脑远程连接，请设置环境变量 `MOCHY_PASSWORD`（并配合 `--listen` 或使用上面的 Docker Compose 单机方案）、配合 Tailscale 等私网组网，或按上文接入 OIDC + HTTPS 反向代理，**切勿将无认证免登端口转发或裸开到公网**。

若在单机源码模式下接入 OIDC，准备好 `configs/config.yaml`（若有客户端密钥则传入 `OIDC_CLIENT_SECRET`）后，换一个新 `DATA` 目录并指定监听地址直接运行 `./server` 即可。按 `Ctrl+C` 停止服务；要开发前端，见 [Web 开发指南](../web/README.md)。
