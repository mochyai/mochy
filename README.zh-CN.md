<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="brand/dist/mochy-banner-dark.svg">
    <img src="brand/dist/mochy-banner-light.svg" alt="Mochy" width="720">
  </picture>
</p>

<p align="center">
  <strong>你的下一代云原生 Agent Harness —— 任意设备，任意模型，随时随地无缝接力。</strong>
</p>

<p align="center">
  <a href="README.md">English</a> · <strong>简体中文</strong>
</p>

<p align="center">
  <a href="#快速开始">快速开始</a> ·
  <a href="#forms">部署形态</a> ·
  <a href="docs/principles.md">设计原则</a> ·
  <a href="https://github.com/mochyai/mochy/releases/latest">下载客户端</a>
</p>

<p align="center">
  <a href="LICENSE"><img alt="License: Apache-2.0" src="https://img.shields.io/badge/license-Apache--2.0-111113"></a>
</p>

---

Mochy 是一个开源、可自托管的云原生 Agent Harness。

你可以选择像常规单机 Harness 一样在本地开箱即用；也可以将它部署上云，享受 Agent 7×24 小时持续在线、轻松触及你的每一台设备——哪怕随时合上笔记本出门，掏出手机依然无缝接力控场。

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme-hero-showcase-dark.zh-CN.webp">
    <img alt="Mochy 桌面端与手机主屏 PWA 同框无缝接力：桌面端多模型会话侧边栏与带分支对比的首屏优化任务，出门后在手机端同一会话实时验收并继续合入发布预览" src="docs/assets/readme-hero-showcase-light.zh-CN.webp" width="720">
  </picture>
</p>

## 为什么选择 Mochy？

### 合上电脑，任务继续

**你是否也被迫拎过不敢合盖的电脑狼狈地赶路，生怕跑了一半的任务断掉？或者被几个还在工作的会话钉死在桌子前焦躁地干瞪眼，起身走开又怕它半路翻车？**

Mochy 将会话与执行完整托管于服务端：在电脑上发起任务，合上屏幕即可离开；出门在外随时拿起手机跟进实时进展、审批操作请求，或在中途直接插话调整方向。Agent 既可在隔离的云端容器沙箱中独立运行，也能经由轻量客户端安全接入你的个人电脑，直接读写本地文件、执行命令——客户端仅单向主动外连，不在本机开放任何监听端口。无论切换设备还是网络闪断，状态自动无缝续接，任务始终在线。

### 纯 Go 编译开箱即用，够轻，够轻快

**受够了 Py 或 JS 写的一个又一个 Harness 快不到哪儿去却要霸占你寸土寸金的内存？受够了想用 Agent 还要先拖家带口地安装臃肿的运行时和套娃依赖，环境散落满地还动辄爆炸？**

Mochy 核心由纯 Go 构建为单个独立二进制文件：无需预先配置任何外部语言运行时，无需拉取深如黑洞的依赖树，既不污染本机环境，也彻底告别版本冲突，开箱即可直接运行。无论是日常单线对话，还是同时推进数十个并发会话与后台分支，内存、CPU 与磁盘 I/O 开销始终保持在极低水平——并行任务越多，轻量与高吞吐的优势就越显著。

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme-memory-scaling-dark.zh-CN.svg">
    <img alt="内存占用与多会话并发扩展对比：基准占用 Mochy 仅 62 MB（较 Claude Code 188 MB 省 3 倍），20 并发仅 89 MB（省 38 倍），开满 50 会话 121 MB 仍低于 Claude Code 1 会话 188 MB（省 36%）" src="docs/assets/readme-memory-scaling-light.zh-CN.svg" width="720">
  </picture>
</p>

### 多 Key 一站式收纳丝滑切换，充分利用你的每一分资源

**你家的 Key 他家的 Key，这里的订阅那里的订阅，赠送的额度买来的额度……是不是也散落各处难以找到？正用着的渠道炸了或者想换个分组，切换起来麻烦得要死；常用的软件又各有各的限制，每家剩点零头放着吃灰白白浪费？**

多渠道调度本就该由 Harness 一站式解决。Mochy 将其直接内建于 Harness 核心：所有 API Key 在一处集中加密托管，一次配置，桌面与手机全端同步可用。你可以将不同站点、不同分组的零散额度汇聚到同一模型名下，按优先级自由编排——遇到首字响应迟缓、限流报错或中途断流，底层自动静默探活、无缝切换至下一条可用线路，并妥善保全已生成的半截进度与跨端点思考状态；运行途中亦可随时手动一键切线。无需额外架设外置转发网关，手头的每一把 Key 与每一分零散余额都能在统一的会话流中物尽其用。

### 原生 Agentic 内核：把潜能还给模型

**对那些在系统提示词里硬塞万字平台八股、驻满无关功能把模型捆死的臃肿平台感到厌倦？痛恨莫名其妙就雪崩的缓存、模型一展身手前还要先和不顺手的奇形怪状的工具搏斗、只能用转接的非原生协议搞得模型既慢又傻？**

Mochy 从第一行代码起，就锚定现代 Agent 运行时的最佳实践设计：
- **极简中性上下文，干预点到即止。** Mochy 竭力保持 System Prompt 趋近于零，工具组按需挂载、定义精炼克制，必要环境提示仅按模块按需出现、点到即止，绝不按着头教模型干事；哪怕中途改技能、切预设、分叉会话，缓存前缀也稳如磐石。让 Harness 回归本义：只在危险边界阻拦越界行为，给模型提供充分的能力和好用的工具，其余交给模型自由施展通用智能。
- **贴合预训练直觉的顺手工具集。** 工具不在多，而在每一把都顺手。Mochy 不自造奇形怪状的陌生用法逼模型现场磨合，而是按业界反复验证的最佳实践精选核心工具组合，释放模型最大能力；底层自动按“纯读并发、变更串行”调度，快而不乱。
- **各家皆原生，拒绝低人一等。** Mochy 拒绝用兼容格式或是内部转换阉割模型。无论是 Anthropic Messages、OpenAI Responses 还是 Google Gemini，全部以各自最新一代的原生协议直连，独门的思考强度、推理链回放与多模态能力一分不落。遇到支持多协议的开源模型与中转转换端点，走哪套格式同样由你自由指定。
- **告别满地冗余 JSONL，会话树原生分叉零拷贝。** 告别那些往你的磁盘里塞一堆越聊解析越慢、分叉还要整份复制的 `.jsonl` 文本文件。会话底层原生建在关系型数据库的树状结构之上，零冗余共享历史节点，任意位置瞬间分叉，同一棵树的多条分支真正并行推进。

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme-context-and-fork-dark.zh-CN.svg">
    <img alt="首轮上下文与会话分叉开销对比：首轮上下文 Mochy 编码配置 6,941 token（较 Claude Code 10,278 省 32.5%，提示词注入省 9 倍）、Mochy 纯聊天 0 token；80 轮长对话连续分叉 50 次 Mochy 树状共享仅增 584 KB，较传统整份复制 26.6 MB 节省 46.6 倍" src="docs/assets/readme-context-and-fork-light.zh-CN.svg" width="720">
  </picture>
</p>

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme-benchmark-dark.zh-CN.svg">
    <img alt="同模型公开基准实测（DeepSeek-V4.1-Flash 官方直连、max 思考、327K 输出、1M 上下文、pass@1）：总通过率 Mochy 58.0%（47/81）vs Claude Code 56.8%（46/81）；SWE-bench Verified 85.0%（17/20）vs 80.0%（16/20）；Terminal-Bench 4.1 49.2%（30/61）vs 49.2%（30/61），并附 81 题逐题过题对比矩阵" src="docs/assets/readme-benchmark-light.zh-CN.svg" width="720">
  </picture>
</p>

### Mochy 懂你的品味和体验

**插件多到装不完，一看智商减一半？Mochy 帮你精选现代 Harness 最佳实践，Agent 本该如此简单。亲和清爽的类 IM 交互，更为移动端专项精心打磨，顺手顺眼还顺心。**

好工具不该把调研、拼装和尝试的成本转嫁给用户。从长期记忆、自动压缩到分支对话，Mochy 精选核心能力的优秀实践内聚内化，无需东拼西凑即可直接投入工作。对话界面保持日常 IM 的亲和清爽，针对手机主屏 PWA 专项调校的界面排布和流式交互手感，无论在桌面还是掌上，每一处都干净跟手。

<a id="forms"></a>

## 从桌面 App 到生产级云原生：一份代码，三种形态

市面上从不缺好玩的单机个人玩具，缺的是既能让你在本机零负担开跑、又能原样搬上云端扛住团队与生产流量的严肃工程。在 Mochy 里，三种形态跑的是同一套完整、零分叉的内核：

| 形态                  | 适用场景             | 运行方式                 | 存储与扩展                                                              |
| :-------------------- | :------------------- | :----------------------- | :---------------------------------------------------------------------- |
| **桌面版（Desktop）** | 个人开箱即用         | 独立桌面应用             | 内置 SQLite，本机即默认执行环境，双击即用                               |
| **单机版（Single）**  | 个人服务器 / Homelab | Docker Compose / 单个 `server` 二进制 | 默认 SQLite 零外部依赖，内建单密码登录（可选 PostgreSQL 与 OIDC），随时连手机与个人电脑 |
| **云端版（Cloud）**   | 团队与生产级云部署   | N 个无状态 `server` 实例 | PostgreSQL + S3 + OIDC，水平扩展，滚动发版与实例故障零中断接管          |

- **滚动热更与故障零中断。** 运行状态、任务队列与流式事件全程原子落库，云端多实例无状态水平扩展。日常发版平滑排空；即便某个实例意外宕机或假死，正在生成的流式回复与后台长任务也会由其他实例秒级无缝接管，并自动拦截旧实例的迟到写入防止数据冲突，用户侧不断流、不丢活。
- **原生多用户隔离与数据安全。** 内建标准 OIDC 统一登录，不同用户之间的会话、文件与记忆在数据层严格隔离（管理员也无法读取他人会话），用户托管的 API Key 等敏感凭据经根密钥派生子密钥加密落库；云端沙箱支持 Docker 与 E2B，默认封禁内网访问并将网页预览与主站登录态隔离。注重数据隐私的团队，随时可以自托管在自己的基础设施内。
- **大文件与多模态附件旁路直传。** 对象存储桶全程保持私有，无需迁移数据即可从零配置平滑升级至 S3 预签名直传与 CDN 边缘验签分发；浏览器上传下载与模型拉取附件全程不占用应用服务器带宽与内存，大流量下依然轻快稳健。
- **开箱即用的生产级可观测性。** 原生内建 Prometheus 指标、W3C 分布式追踪、OTLP 导出与自动脱敏的结构化日志关联，从网关请求、任务调度、工具执行到每一次上游模型调用与首字延迟全链路透明可查，轻松接入现有监控告警体系。
- **平滑升级与稳定运行的安全保障。** 严格的单向领域分层（[`archtest`](internal/archtest)）、SQLite 与 PostgreSQL 双引擎契约测试、每轮对话的数据库往返预算，以及每次提交用旧版程序在新库上实测读写的跨版本回滚兼容，全部由 CI 硬门禁托底，确保线上持续升级稳健可控、随时可安全回退。

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/readme-cloud-resilience-dark.zh-CN.svg">
    <img alt="Mochy 云原生运行时核心指标：30 ms 冷启动就绪、99.3% 热重启缓存保全、220 ms 中流热更续传、175 ms 64 并发跨实例状态同步" src="docs/assets/readme-cloud-resilience-light.zh-CN.svg" width="720">
  </picture>
</p>

## 快速开始

打开页面不需要预先准备模型密钥；启动后进入 **设置 → 渠道 → 添加渠道** 填入你的 API Key 并勾选模型即可开始对话。

### 1. 桌面版（本机开箱即用）

无需配置任何开发环境，内置本地 SQLite 存储与本机执行环境（需要用浏览器时，在右上角桌面控制菜单、macOS 菜单栏或系统托盘选择 **浏览器** / **Open in Browser** 即可）。

- **macOS / Linux**（自动识别系统与芯片架构、校验 `SHA256SUMS` 并安装启动）：

```sh
curl -fsSL https://raw.githubusercontent.com/mochyai/mochy/main/scripts/desktop/install.sh | sh
```

- **Windows**（PowerShell，校验 `SHA256SUMS` 并创建开始菜单快捷方式，Windows 11 ARM64 自动兼容 x64 包）：

```powershell
irm https://raw.githubusercontent.com/mochyai/mochy/main/scripts/desktop/install.ps1 | iex
```

也可以直接前往 [GitHub Releases](https://github.com/mochyai/mochy/releases/latest) 手动下载对应系统与芯片架构的桌面安装包（Linux 运行时依赖、卸载与本地数据备份恢复说明见 [快速开始 · 桌面版](docs/quickstart.zh-CN.md#桌面版)）。

### 2. 单机版（个人服务器 / NAS 一键部署）

适合在个人服务器、Homelab 或 NAS 上自托管，无需克隆代码仓库或编译前后端，只需安装 Docker 与 Docker Compose。新建空目录下载 [`compose.single.yaml`](docs/compose.single.yaml)，设置访问密码 `MOCHY_PASSWORD` 即可启动（数据库、根密钥与附件全部保存在 `./data` 单目录下）：

```sh
mkdir mochy && cd mochy
curl -fsSLO https://raw.githubusercontent.com/mochyai/mochy/main/docs/compose.single.yaml
umask 077 && printf 'MOCHY_PASSWORD=%s\n' '换成你自己的强密码' > .env
docker compose -f compose.single.yaml up -d
```

打开 `http://服务器或本机地址:52538` 输入刚才设置的访问密码即可进入。若需从公网远程连接（如出门用手机访问云服务器），请配合 HTTPS 反向代理或 Tailscale 等私网组网，避免在公网上用明文 HTTP 传输密码与会话（详见 [快速开始 · 单机版](docs/quickstart.zh-CN.md#单机版)）。

### 3. 多用户与云端集群部署

接入 OIDC 统一登录、配置 PostgreSQL + S3 并使用官方预编译镜像水平扩展的完整步骤，请参阅 **[快速开始指南](docs/quickstart.zh-CN.md)**（含 [接入 OIDC](docs/quickstart.zh-CN.md#接入-oidc)、[云端部署](docs/quickstart.zh-CN.md#云端部署) 与 [S3 分级直传指南](docs/file-delivery.zh-CN.md)）。

## Roadmap

- [x] 树状会话分叉与多分支并行
- [x] 原生多协议直连与多渠道自动切线
- [x] 个人电脑远程接入、Docker / E2B 沙箱与网页预览
- [x] 平级 Agent 委派
- [x] Cron 和进程流监控唤醒
- [x] 跨会话长期记忆与独立文件空间
- [ ] Agent Team 多角色团队协同
- [ ] 插件能力
- [ ] 订阅额度接入
- [ ] 外部 Webhook 推送唤醒
- [ ] 分区记忆与向量语义召回
- [ ] 平台凭据托管与沙箱零密钥落盘
- [ ] iOS / Android App
- [ ] ...

## 本地开发与工程文档

需要自行修改代码或从源码编译运行 Mochy 时，在干净源码根目录下准备好 Go 1.26+、Bun 1.3.14 与 Node.js 22.12+，即可构建前端并启动单机服务端（同一份前端产物通用于所有身份模式）：

```sh
(cd web && bun install --frozen-lockfile && VITE_API_BASE_URL= bun run build)
GOWORK=off go build -o ./server ./cmd/server

DATA="$HOME/.mochy-single"
mkdir -p "$DATA" && ./server --dsn="sqlite:$DATA/db" --state-dir="$DATA/state" --frontend-dir=web/dist
```

启动后在本地浏览器打开 `http://127.0.0.1:52538/`（未设置 `MOCHY_PASSWORD` 的免登模式严格锁定本机回环地址，切勿将无认证端口转发或暴露至公网；源码打包桌面应用及离线参数说明见 **[从源码构建](docs/quickstart.zh-CN.md#从源码构建)**）。

如果你希望参与代码贡献，或关心 Mochy 底层的决策、架构与验证细节，可以阅读：

- **[参与开发指南](CONTRIBUTING.zh-CN.md)** & **[Web 开发指南](web/README.md)** —— 工作树规范、前端本地联调与提交前门禁
- **[设计原则](docs/principles.md)** —— 产品边界、第一性原理推演与架构红线
- **[关键取舍](docs/decisions.md)** —— 每一项核心机制“选了什么、没选什么、为什么、何时重新考虑”
- **[验证体系](docs/verification.md)** —— 静态架构门禁、SQLite / PostgreSQL 双引擎契约测试、新旧差分与多实例故障接管验证

## 许可与安全

Mochy 基于 [Apache License 2.0](LICENSE) 开源。第三方组件来源与许可声明见 [NOTICE](NOTICE) 及 [前端图标说明](web/public/third-party-icons.txt)；发现安全漏洞请按 [SECURITY.zh-CN.md](SECURITY.zh-CN.md) 私密上报。
