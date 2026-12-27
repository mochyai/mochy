**English** · [简体中文](quickstart.zh-CN.md)

<a id="快速开始"></a>

# Quick Start

No need to install Go, Bun, or Node to build from scratch — pick the form that matches how you want to run Mochy. To develop locally or compile from source, see [Building from Source](#building-from-source) below.

| Use Case | How to Start | Auth & Storage |
| --- | --- | --- |
| Standalone desktop app on macOS, Windows, or Linux with direct local machine execution | [Desktop](#desktop) | Local (no login), SQLite |
| One-command Docker setup on a personal server, NAS, or workstation | [Single-Node (Docker Compose)](#single-node) | Password login (`MOCHY_PASSWORD`), SQLite + local directory |
| Multi-user deployment with PostgreSQL, S3, and an OIDC identity provider | [Cloud Deployment](#oidc-setup) | OIDC, PostgreSQL, S3 |

You do not need to configure model keys before starting. Once the app opens, go to **Settings → Channels → Add Channel**, choose a provider, enter your API key, and enable the models you want to use.

<a id="桌面版"></a>

## Desktop

- **macOS / Linux** — run this single command in your terminal to detect OS/architecture, verify `SHA256SUMS`, install, and launch:

```sh
curl -fsSL https://raw.githubusercontent.com/mochyai/mochy/main/scripts/desktop/install.sh | sh
```

  - On macOS, quarantine attributes are cleared automatically (avoiding Gatekeeper prompts), and `Mochy.app` is installed into `/Applications` (falling back to `~/Applications` if `/Applications` is not writable).
  - On Linux, Mochy installs into `~/.local/share/mochy-desktop`, symlinks `~/.local/bin/mochy-desktop`, and registers a desktop launcher entry. Runtime dependencies are GTK4 and WebKitGTK 6.0 (Debian/Ubuntu: `sudo apt install libgtk-4-1 libwebkitgtk-6.0-4`; Fedora: `sudo dnf install gtk4 webkitgtk6.0`; Arch: `sudo pacman -S gtk4 webkitgtk-6.0`).

- **Windows** (PowerShell; Windows 11 includes WebView2 Runtime; on Windows 10, install the Evergreen WebView2 Runtime first if missing):

```powershell
irm https://raw.githubusercontent.com/mochyai/mochy/main/scripts/desktop/install.ps1 | iex
```

  Verifies `SHA256SUMS` (Windows 11 ARM64 automatically uses the x64 package), installs into `%LOCALAPPDATA%\Programs\Mochy\Mochy.exe` without `Zone.Identifier` warnings, creates a Start Menu shortcut, and launches Mochy.

You can also manually download packages from [GitHub Releases](https://github.com/mochyai/mochy/releases/latest) (`Mochy-Desktop-macos-arm64.zip`, `Mochy-Desktop-windows-x64.zip`, or `Mochy-Desktop-linux-x64.tar.gz`).

The desktop app bundles both the web UI and the local server — no separate process is required. To open Mochy in your browser, click **Open in Browser** in the top-right desktop menu, macOS menu bar, or system tray.

<a id="卸载与保留数据"></a>

### Uninstall & Data Retention

**Closing the window does not quit the background server.** Before uninstalling, backing up, or restoring, wait for active tasks to finish and quit cleanly from the macOS menu bar or system tray (**Quit Mochy**, or press `Cmd+Q` / `Ctrl+Q`).

Uninstalling removes only the application binary; your local conversations and attachments remain on disk and are reused if you reinstall:

- **macOS**: Move `Mochy.app` to the Trash (installed by default in `/Applications` or `~/Applications`; source builds output to `dist/desktop/`).
- **Linux**: Delete `~/.local/share/mochy-desktop`, `~/.local/bin/mochy-desktop`, `~/.local/share/applications/io.github.mochyai.mochy.desktop`, and `~/.local/share/icons/hicolor/512x512/apps/io.github.mochyai.mochy.png`.
- **Windows**: Delete the install folder (`%LOCALAPPDATA%\Programs\Mochy` by default) and the Start Menu shortcut `Mochy.lnk`.

Default data directories (if overridden with `--state-dir` or `MOCHY_STATE_DIR`, use your configured directory):

- **macOS**: In Finder press `⇧⌘G` and open `~/Library/Application Support/mochy/desktop`.
- **Linux**: `~/.config/mochy/desktop` (or `$XDG_CONFIG_HOME/mochy/desktop` if `XDG_CONFIG_HOME` is set).
- **Windows**: Paste `%APPDATA%\mochy\desktop` into the File Explorer address bar.

**The backup/restore steps below apply only to the desktop-exclusive data directory. Do not move or replace shared directories.**

- **Backup**: Copy the entire desktop data directory to a private backup location. It contains both the SQLite database and the default root key — protect it accordingly. If you configured a custom `MOCHY_ROOT_KEY`, reuse the same value when restoring.
- **Restore**: Move the existing data directory aside first, then copy the backup cleanly into the original path without merging or overwriting. Launch Mochy and verify your conversations and attachments.

Do not move or delete the parent `mochy` directory, which may store pairing state for the standalone computer client (`mochy`). By default, backups do not include local skills (`~/.agents/skills`), memories (`~/.agents/memories`), or working files elsewhere on disk — back those up separately if needed.

<a id="单机版"></a>

## Single-Node

Best for running Mochy quickly on a personal server, VPS, NAS, or local machine using the official prebuilt containers without cloning the repository. Only Docker and Docker Compose are required (official prebuilt images currently target `linux/amd64`, which runs on x86_64 hosts and Apple Silicon Macs with Rosetta/QEMU; on pure ARM64 Linux hosts without `amd64` emulation, see [Building from Source](#building-from-source)).

Create an empty directory, download [`compose.single.yaml`](compose.single.yaml), set `MOCHY_PASSWORD`, and start:

```sh
mkdir mochy && cd mochy
curl -fsSLO https://raw.githubusercontent.com/mochyai/mochy/main/docs/compose.single.yaml
umask 077 && printf 'MOCHY_PASSWORD=%s\n' 'replace-with-a-strong-password' > .env
docker compose -f compose.single.yaml up -d
```

Open `http://<your-host>:52538` (change the port by adding `MOCHY_PORT=<port>` to `.env`) and sign in with the password you set.

- **Single-directory persistence**: The SQLite database, auto-generated root key, and uploaded attachments are all stored under `./data`. Stop the container with `docker compose -f compose.single.yaml down` and back up `./data` together with `.env` for a complete backup.
- **Upgrading**: Run `docker compose -f compose.single.yaml pull && docker compose -f compose.single.yaml up -d` in the same directory.
- **Remote & public internet security**: If accessing your server over the public internet (for example, from your phone), add `MOCHY_BIND=127.0.0.1` to `.env` to close the plain-HTTP public port and terminate HTTPS with a reverse proxy such as Caddy, Nginx, or Cloudflare Tunnel forwarding to `127.0.0.1:52538` (same-origin HTTPS reverse proxies work out of the box with no extra domain config). If connecting over a private mesh such as Tailscale, bind `MOCHY_BIND` to the mesh interface address instead of exposing plain HTTP to the internet.
- **Isolated-origin web previews (tiered support)**:
  - Local loopback launches (Desktop app or Single-Node listening on `127.0.0.1` without a public `MOCHY_SITE_URL`): automatically use `http://<id>.localhost:<port>` with zero configuration.
  - Self-hosted Single-Node with 1 domain (e.g., `mochy.example.com`): no second apex domain needed — set a non-overlapping wildcard subdomain `MOCHY_PREVIEW_DOMAIN=preview.example.com` in `.env` and forward `*.preview.example.com` alongside the main site to `127.0.0.1:52538` in your outer HTTPS reverse proxy (the `web` container automatically passes preview subdomains through to the backend based on `MOCHY_PREVIEW_DOMAIN`), serving previews at `https://<id>.preview.example.com`.
  - Self-hosted Single-Node without a domain (LAN / bare IP): configure a dedicated preview port pool `MOCHY_PREVIEW_LISTEN=:52540-52549` in `.env` (or a single port like `:52539` if you only need 1 preview open at a time) and publish the corresponding port range. Each active preview claims its own port origin `http://<host>:<port>` and port-scoped cookie (`mochy_preview_<port>`), keeping concurrent tabs isolated while automatically stripping main-site session cookies.
  - When a remote Single-Node configures neither option, previews stay disabled by default (`preview_mode: disabled`); multi-instance Cloud (`--form=cloud`) strictly requires a separate apex domain (`eTLD+1`) for `MOCHY_PREVIEW_DOMAIN`.

<a id="接入-oidc"></a>

## OIDC Setup

Start here for multi-user deployments (single-node with OIDC or multi-instance cloud). The example below serves both the web UI and API from a single HTTPS origin — replace the example domains and client ID with your own values.

1. Register an application in your identity provider with Authorization Code flow + PKCE (`S256`) and scopes `openid profile email`. Register callback URL `https://chat.example.com/api/auth/callback`.
2. Create a `configs` directory and add `configs/config.yaml`. `provider` must exactly match the `issuer` in your IdP's discovery document; the server appends `/api/auth/callback` to `base_url` by default.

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

> Note: OIDC (`auth.enabled: true`) and built-in password mode (`MOCHY_PASSWORD`) are mutually exclusive — do not enable both. The frontend detects the active login mode automatically via `/api/capabilities` without rebuilding.

<a id="云端部署"></a>

## Cloud Deployment

[`docs/compose.yaml`](compose.yaml) uses the official prebuilt images `ghcr.io/mochyai/mochy:latest` and `ghcr.io/mochyai/mochy-web:latest` and mounts the `configs/config.yaml` prepared above. Provision a PostgreSQL database and a read/write S3 bucket reachable from the containers first.

Create `configs/cloud.env` with the following variables. Restrict permissions to the deployment user and never commit it to Git:

```dotenv
MOCHY_DSN=postgres://USER:PASSWORD@db.example.com:5432/mochy
MOCHY_BLOB_URL=s3://YOUR_BUCKET?region=us-east-1
AWS_ACCESS_KEY_ID=YOUR_ACCESS_KEY_ID
AWS_SECRET_ACCESS_KEY=YOUR_SECRET_ACCESS_KEY
MOCHY_ROOT_KEY=YOUR_ROOT_KEY
OIDC_CLIENT_SECRET=YOUR_CLIENT_SECRET
```

- Generate `MOCHY_ROOT_KEY` once with `openssl rand -hex 32` and back it up securely. Reuse the exact same key across restarts and additional instances.
- For S3-compatible providers, append `&endpoint=https://s3.example.com&use_path_style=true` as needed. If using a public OIDC client without a secret, omit `OIDC_CLIENT_SECRET`.

```sh
docker compose -p mochy -f docs/compose.yaml up -d
```

Stop the stack with `docker compose -p mochy -f docs/compose.yaml down` (the named `data` volume is preserved).

Multiple instances share PostgreSQL, S3, the root key, and OIDC configuration, while each instance keeps its own local volume and listen port.

<a id="通过反向代理直传-s3"></a>

### Direct S3 Transfers Behind a Reverse Proxy

When single-node or cloud deployments use S3, you can expose a dedicated HTTPS origin for browsers and model providers. The bucket stays private while clients upload and download via short-lived signed URLs without routing file bytes through the application server. No proxy is needed by default. For the complete L0–L3 tiered architecture (including Caddy/Nginx, Cloudflare Worker, AWS CloudFront OAC/Lambda@Edge templates, and the 10-second `--check-delivery` self-check), see the [Tiered File Delivery Guide](file-delivery.md).

With S3 already configured, simply set `MOCHY_PRESIGN_PUBLIC_ORIGIN=https://files.example.com`. Precedence is `--presign-public-origin`, then `MOCHY_PRESIGN_PUBLIC_ORIGIN`, then `storage.presign_public_origin` in config YAML. The value must contain only the `https://` scheme, ASCII hostname, optional port, and optional trailing `/`. Setting this option with local file storage fails startup.

By default, the SDK signs against `blob_url`. `presign_endpoint` selects a different storage endpoint before signing (useful when signing and server-side I/O use distinct endpoints). `presign_public_origin` rewrites only the delivered origin after signing. Both may be combined; either declares that signed URLs are publicly reachable and may be passed to upstream model providers. Server-side reads/writes and pre-sign object checks always go through `blob_url`.

- Use only a trusted dedicated reverse proxy with a fixed upstream and verified upstream TLS. Restore the exact `Host` header signed by the SDK (including non-default ports): path-style buckets keep the bucket name in the path, while virtual-hosted buckets place it in `Host` (e.g., `bucket.s3.example.com`). Never pick the upstream from a client-supplied `Host`.
- Forward `GET`/`PUT` paths (preserving percent-encoding), full query strings, bodies, and signed headers (including length, content type, and checksum headers) verbatim, and preserve download response headers. Never rewrite paths, re-sign, or redirect. Configure CORS for your app origin allowing preflight and required upload headers.
- Let object storage verify every signature. Disable proxy caching so expired signatures cannot keep serving files. Treat full signed URLs as temporary bearer tokens and strip query strings, auth headers, and bodies from proxy, upstream, and monitoring logs.

<a id="检查服务"></a>

## Verifying the Service

On either single-node or cloud hosts, run:

```sh
curl -fsS http://127.0.0.1:52538/readyz
curl -fsS http://127.0.0.1:52538/api/capabilities
```

The first endpoint should return `"ready":true`. The second returns `form` and `identity` according to the active deployment mode:

- Local passwordless single-node: `form: "single"`, `identity: "local"`;
- Password-protected single-node (`MOCHY_PASSWORD`): `form: "single"`, `identity: "builtin"`;
- Single-node with OIDC: `form: "single"`, `identity: "oidc"`;
- Multi-instance cloud: `form: "cloud"`, `identity: "oidc"`.

When using OIDC, verify `identity` is `"oidc"`, then proxy the full site over HTTPS to `http://127.0.0.1:52538` preserving paths, streaming responses, and WebSockets (if you also configure a wildcard `preview_domain` for sandbox previews, point that wildcard proxy directly to port `52538` on the `mochy` container). Open the site, verify redirect to your IdP and login back into Mochy, then upload and download a test file.

<a id="从源码构建"></a>

## Building from Source

To modify Mochy or build from source, clone a clean working tree and install Go 1.26+, Bun 1.3.14, and Node.js 22.12+. Run all commands below from the repository root.

<a id="源码构建桌面版"></a>

### Build the Desktop App from Source

- **macOS** (for Intel Macs, replace both `arm64` occurrences with `amd64`):

```sh
scripts/desktop/build.sh dev dist/desktop darwin/arm64
open dist/desktop/Mochy-arm64.app
```

- **Linux** (for ARM64, replace `amd64` with `arm64`; outputs `dist/desktop/Mochy-Desktop-linux-x64.tar.gz`, installable locally via `dist/desktop/install-desktop.sh --download-url dist/desktop`):

```sh
scripts/desktop/build.sh dev dist/desktop linux/amd64
```

- **Windows** (cross-compilable from macOS/Linux; for ARM64 replace `amd64` with `arm64`; outputs `dist/desktop/Mochy-Desktop-windows-x64.zip` — extract and run `Mochy.exe`, or install locally via `.\dist\desktop\install-desktop.ps1 -DownloadUrl dist\desktop`):

```sh
scripts/desktop/build.sh dev dist/desktop windows/amd64
```

<a id="源码启动单机服务"></a>

### Run the Single-Node Server from Source

The same web build serves local passwordless, `MOCHY_PASSWORD`, and OIDC modes — build it once:

```sh
(cd web && bun install --frozen-lockfile && VITE_API_BASE_URL= bun run build)
GOWORK=off go build -o ./server ./cmd/server
```

The server reads environment variables and `configs/config.yaml` from the current working directory. For a clean first run, start in a directory without other deployment configs and point to an empty data directory:

```sh
DATA="$HOME/.mochy-single"
mkdir -p "$DATA" && ./server --dsn="sqlite:$DATA/db" --state-dir="$DATA/state" \
  --frontend-dir=web/dist
```

Open <http://127.0.0.1:52538/> (in fully offline environments where the remote model catalog cannot be fetched, append `--model-catalog-url=off`).

> **Security boundary**: Local passwordless mode (without `MOCHY_PASSWORD`) binds strictly to loopback `127.0.0.1` for local personal use only. When deploying on a remote server for access from phones or other computers, set `MOCHY_PASSWORD` (with `--listen` or the Docker Compose setup above), use a private mesh like Tailscale, or configure OIDC behind an HTTPS reverse proxy. **Never forward or expose an unauthenticated port to the public internet.**

To enable OIDC in a source-built single-node server, prepare `configs/config.yaml` (and pass `OIDC_CLIENT_SECRET` if required), choose a fresh `DATA` directory, specify `--listen`, and run `./server`. Press `Ctrl+C` to stop. For frontend development details, see the [Web Dev Guide](../web/README.md) (Chinese).
