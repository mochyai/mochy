<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="brand/dist/mochy-banner-dark.svg">
    <img src="brand/dist/mochy-banner-light.svg" alt="Mochy" width="720">
  </picture>
</p>

<p align="center">
  <strong>Your next-generation cloud-native Agent Harness — any device, any model, seamless handoff anywhere.</strong>
</p>

<p align="center">
  <strong>English</strong> · <a href="README.zh-CN.md">简体中文</a>
</p>

<p align="center">
  <a href="#quick-start">Quick Start</a> ·
  <a href="#forms">Deployment Forms</a> ·
  <a href="docs/principles.md">Design Principles</a> ·
  <a href="https://github.com/mochyai/mochy/releases/latest">Download</a>
</p>

<p align="center">
  <a href="LICENSE"><img alt="License: Apache-2.0" src="https://img.shields.io/badge/license-Apache--2.0-111113"></a>
</p>

---

Mochy is an open-source, self-hostable, cloud-native Agent Harness.

Run it locally out of the box just like a desktop agent tool — or deploy it to the cloud so your agents stay online 24/7 across every device you own. Close your laptop mid-task, walk out the door, and pick up the exact same live session from your phone.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme-hero-showcase-dark.webp">
    <img alt="Mochy desktop app and mobile PWA working on the same live session: multi-model sidebar, branched route optimization with inline file preview on desktop, and seamless approval and preview deployment from mobile" src="docs/assets/readme-hero-showcase-light.webp" width="720">
  </picture>
</p>

## Why Mochy?

### Close Your Laptop. Tasks Keep Running.

**Ever carried an open laptop across the room terrified a long agent run would drop? Or stayed glued to your desk babysitting parallel sessions because stepping away meant risking a stalled turn?**

Mochy hosts sessions and execution on the server. Kick off a task at your desk, close the lid, and walk away. From your phone, follow live streaming progress, approve sensitive tool calls, or steer the agent mid-run. Agents can run inside isolated cloud sandboxes or securely reach your personal computer through a lightweight client that makes outbound-only connections with zero listening ports. Across device switches and flaky networks, state resumes automatically and work never drops.

### Single Pure-Go Binary. Light and Fast.

**Tired of Python or JavaScript agent harnesses that eat hundreds of megabytes of RAM before you even send a prompt, or drag in fragile language runtimes and tangled dependency trees?**

Mochy's core compiles in pure Go to a single standalone binary: no external runtime to install, no sprawling dependency tree, no version conflicts, and zero pollution of your local machine. Whether running a single chat or dozens of concurrent sessions and background branches, memory, CPU, and disk I/O stay remarkably low — and the advantage grows with every parallel task you open.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme-memory-scaling-dark.svg">
    <img alt="Memory footprint and multi-session scaling comparison: baseline RSS 62 MB for Mochy (3x less than Claude Code at 188 MB), 89 MB at 20 concurrent sessions (38x less), and 121 MB at 50 sessions — still 36% below a single Claude Code session" src="docs/assets/readme-memory-scaling-light.svg" width="720">
  </picture>
</p>

### One Vault for Every Key. Automatic Failover Built In.

**API keys from three providers, relay credits here, subscription plans there — scattered across apps and wasted whenever a route throttles or goes down?**

Multi-channel routing belongs inside the harness. Mochy encrypts and stores all your API keys in one place and syncs them across desktop and mobile. Bind multiple endpoints and provider accounts to the same model in priority order: when a channel stalls on time-to-first-token, hits rate limits, or drops mid-stream, Mochy silently probes and fails over to the next healthy route while preserving partial output and cross-endpoint reasoning state. You can also switch routes manually mid-run — no external proxy gateway required.

### Native Agentic Core: Let the Model Shine

**Frustrated by bloated agent platforms that stuff thousands of tokens of rigid instructions into the system prompt, break prompt caches on every turn, force models through awkward custom tools, or downgrade native APIs through lossy compatibility wrappers?**

Mochy is built from line one around modern agent runtime fundamentals:

- **Minimal, neutral context with rock-solid prompt caching.** System instructions stay near zero, tool groups mount only when needed, and concise environment hints appear on demand without micromanaging the model. Switching skills, changing presets, or forking a conversation keeps the cache prefix intact. The harness enforces safety boundaries and supplies clean tools — then gets out of the model's way.
- **Idiomatic core tools aligned with model pretraining.** Instead of inventing unfamiliar abstractions, Mochy ships a focused toolset shaped around established conventions and executes read-only calls concurrently while serializing mutations automatically.
- **First-class native protocols everywhere.** Mochy speaks each provider's latest native protocol directly — Anthropic Messages, OpenAI Responses, and Google Gemini — preserving thinking controls, reasoning replay, and multimodal capabilities in full. For open-weight models and multi-protocol relays, you choose the exact wire format per binding.
- **Zero-copy conversation trees instead of sprawling JSONL files.** Ditch ever-growing `.jsonl` logs that slow down parsing and duplicate whole histories on every fork. Conversations live natively as trees in a relational database: shared history nodes cost zero extra copies, branching anywhere is instant, and sibling branches run truly in parallel.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme-context-and-fork-dark.svg">
    <img alt="First-turn context and conversation fork overhead: Mochy Coding uses 6,941 tokens (32.5% less than Claude Code's 10,278, with 9x less system prompt injection) and Mochy Chat uses 0 tokens; 50 forks on an 80-turn conversation add 584 KB with Mochy's shared tree vs 26.6 MB with full-copy forks (46.6x less disk)" src="docs/assets/readme-context-and-fork-light.svg" width="720">
  </picture>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme-benchmark-dark.svg">
    <img alt="Public benchmarks on the same model (DeepSeek-V4.1-Flash direct API, max thinking, 327K output, 1M context, pass@1): overall pass rate Mochy 58.0% (47/81) vs Claude Code 56.8% (46/81); SWE-bench Verified 85.0% (17/20) vs 80.0% (16/20); Terminal-Bench 4.1 49.2% (30/61) vs 49.2% (30/61), with an 81-task per-item outcome matrix" src="docs/assets/readme-benchmark-light.svg" width="720">
  </picture>
</p>

### Built for Taste and Daily Craft

**Tired of bolting together twenty plugins only to end up with a clunkier agent?**

Good tools shouldn't push integration homework onto the user. Long-term memory, automatic compaction, and branched conversations are cohesive, built-in parts of Mochy. The interface keeps the calm familiarity of an everyday messenger and is tuned specifically for mobile home-screen PWAs — crisp, responsive, and effortless on both desktop and phone.

<a id="forms"></a>

## From Desktop App to Production Cloud: One Codebase, Three Forms

There is no shortage of single-user local toys. What's rare is serious engineering that starts effortlessly on your laptop and scales unchanged to serve teams in production. All three forms of Mochy run the exact same core with zero forked business logic:

| Form | Best For | Packaging | Storage & Scaling |
| :--- | :--- | :--- | :--- |
| **Desktop** | Personal, zero-setup local use | Standalone desktop app | Embedded SQLite; your computer is the default execution environment |
| **Single** | Personal server / Homelab / NAS | Docker Compose or single `server` binary | SQLite with zero external dependencies, built-in password auth (optional PostgreSQL & OIDC), connects phones and personal computers |
| **Cloud** | Teams & production deployments | *N* stateless `server` instances | PostgreSQL + S3 + OIDC, horizontal scaling, rolling deploys & zero-interruption failover |

- **Zero-downtime rolling updates and instance failover.** Run state, queues, and streaming events persist atomically so stateless cloud instances scale horizontally. Deploys drain cleanly; if a node crashes or stalls, another instance takes over active streams and background runs within milliseconds while fencing stale writes — no dropped streams, no lost work.
- **Multi-user isolation and credential security.** Built-in OIDC login enforces strict per-user isolation across conversations, files, and memory (even admins cannot read other users' chats). Stored API keys are encrypted at rest with subkeys derived from a root key. Cloud sandboxes support Docker and E2B with private-network blocking by default and preview origins isolated from main-site sessions.
- **Direct S3 & edge file delivery.** Object buckets stay strictly private while scaling seamlessly from zero-config local proxying to presigned S3 transfers and edge-verified CDN delivery — keeping uploads, downloads, and model attachment fetches off your application servers' memory and bandwidth.
- **Production observability out of the box.** Native Prometheus metrics, W3C distributed tracing, OTLP export, and automatically redacted structured logs trace every request from gateway to scheduler, tool execution, and upstream model TTFT.
- **CI-enforced architectural guardrails.** Strict unidirectional domain layering ([`archtest`](internal/archtest)), dual SQLite/PostgreSQL contract suites, per-turn database round-trip budgets, and automated cross-version rollback verification (running the previous release binary against newly migrated schemas on every commit) keep upgrades safe and reversible.

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme-cloud-resilience-dark.svg">
    <img alt="Mochy cloud-native runtime resilience metrics: 30 ms cold start ready, 99.3% prompt cache kept on restart, 220 ms mid-stream live-reload resume, 175 ms cross-instance sync p95 at 64 concurrent sessions across 2 nodes" src="docs/assets/readme-cloud-resilience-light.svg" width="720">
  </picture>
</p>

## Quick Start

No model keys are needed before launching. Once Mochy opens, go to **Settings → Channels → Add Channel**, paste your API key, select your models, and start chatting.

### 1. Desktop (Local, Out of the Box)

No development toolchain required. Includes embedded SQLite storage and local execution out of the box (to open in your regular browser, choose **Browser** from the top-right desktop menu, or **Open in Browser** from the macOS menu bar or system tray).

- **macOS / Linux** (detects OS/architecture, verifies `SHA256SUMS`, installs, and launches):

```sh
curl -fsSL https://raw.githubusercontent.com/mochyai/mochy/main/scripts/desktop/install.sh | sh
```

- **Windows** (PowerShell; verifies `SHA256SUMS` and creates a Start Menu shortcut; Windows 11 ARM64 runs the x64 build automatically):

```powershell
irm https://raw.githubusercontent.com/mochyai/mochy/main/scripts/desktop/install.ps1 | iex
```

You can also download installers directly from [GitHub Releases](https://github.com/mochyai/mochy/releases/latest) (see [Quick Start · Desktop](docs/quickstart.md#desktop) for Linux runtime dependencies, uninstall, and backup/restore steps).

### 2. Single-Node Server (Personal Server / NAS)

Ideal for self-hosting on a VPS, Homelab, or NAS with Docker and Docker Compose — no need to clone the repo or build from source. Download [`compose.single.yaml`](docs/compose.single.yaml), set `MOCHY_PASSWORD`, and start (database, root key, and attachments all live under `./data`):

```sh
mkdir mochy && cd mochy
curl -fsSLO https://raw.githubusercontent.com/mochyai/mochy/main/docs/compose.single.yaml
umask 077 && printf 'MOCHY_PASSWORD=%s\n' 'replace-with-a-strong-password' > .env
docker compose -f compose.single.yaml up -d
```

Open `http://<your-host>:52538` and sign in with the password you set. For remote access over the public internet (such as from your phone), put Mochy behind an HTTPS reverse proxy or private mesh like Tailscale rather than sending credentials over plain HTTP (see [Quick Start · Single-Node](docs/quickstart.md#single-node)).

### 3. Multi-User & Cloud Cluster Deployment

For OIDC single sign-on, PostgreSQL + S3 configuration, and horizontal scaling with official prebuilt images, see the **[Quick Start Guide](docs/quickstart.md)** (including [OIDC Setup](docs/quickstart.md#oidc-setup), [Cloud Deployment](docs/quickstart.md#cloud-deployment), and the [Tiered File Delivery Guide](docs/file-delivery.md)).

## Roadmap

- [x] Tree-structured conversation forking & parallel branches
- [x] Native multi-protocol APIs & automatic multi-channel failover
- [x] Remote personal computer pairing, Docker / E2B sandboxes & web previews
- [x] Peer agent delegation
- [x] Cron schedules & process-stream monitors
- [x] Cross-session long-term memory & dedicated File Space
- [ ] Agent Teams (multi-role collaboration)
- [ ] Plugin system
- [ ] Subscription quota integration
- [ ] External webhook triggers
- [ ] Partitioned memory & semantic vector recall
- [ ] Managed platform credentials & zero-secret-on-disk sandboxes
- [ ] Native iOS / Android apps
- [ ] ...

## Local Development & Engineering Docs

To modify Mochy or build from source, install Go 1.26+, Bun 1.3.14, and Node.js 22.12+, then build the web bundle and run the single-node server (the same frontend build works across all authentication modes):

```sh
(cd web && bun install --frozen-lockfile && VITE_API_BASE_URL= bun run build)
GOWORK=off go build -o ./server ./cmd/server

DATA="$HOME/.mochy-single"
mkdir -p "$DATA" && ./server --dsn="sqlite:$DATA/db" --state-dir="$DATA/state" --frontend-dir=web/dist
```

Open `http://127.0.0.1:52538/` in your browser. Unauthenticated local mode (without `MOCHY_PASSWORD`) binds strictly to loopback — never forward or expose an unauthenticated port to the public internet. See **[Building from Source](docs/quickstart.md#building-from-source)** for desktop packaging and offline flags.

If you'd like to contribute or dig into Mochy's architecture and verification practices:

- **[Contributing Guide](CONTRIBUTING.md)** & **[Web Dev Guide](web/README.md)** (Chinese) — worktree workflow, frontend dev setup, and pre-commit checks
- **[Design Principles](docs/principles.md)** (Chinese) — product boundaries, first-principles reasoning, and architectural red lines
- **[Key Decisions](docs/decisions.md)** (Chinese) — what was chosen, what was rejected, why, and when to revisit
- **[Verification Guide](docs/verification.md)** (Chinese) — static architecture guards, dual SQLite/PostgreSQL contract suites, differential testing, and multi-instance failover tests

## License & Security

Mochy is licensed under the [Apache License 2.0](LICENSE). Third-party notices and icon attributions are listed in [NOTICE](NOTICE) and [web/public/third-party-icons.txt](web/public/third-party-icons.txt). To report a security vulnerability privately, please follow [SECURITY.md](SECURITY.md).
