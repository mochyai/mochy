[English](file-delivery.md) · **简体中文**

# 文件交付分级部署指南

Mochy 把文件存储和文件交付分开配置：底层对象桶始终保持**私有**，按你的部署规模和流量需求，在四个层级里逐级升级即可，不需要数据库迁移，也不改变桌面版和单机版的本地文件逻辑。

| 层级 | 适用场景 | 浏览器上传/下载 | 外部模型读取附件 | 所需额外组件 |
|---|---|---|---|---|
| **L0** | 桌面、单机、小规模云端（默认） | 经 Mochy 服务端 | 内联字节（或受限于公网可达性） | 无 |
| **L1** | 有私有 S3 兼容桶和公网 HTTPS 域名，最快直传落地 | 浏览器直连裸 S3/B2/R2 端点（5 行桶 CORS） | 应用侧 `/api/signed/model-attachment` | 无（5 行桶 CORS + `MOCHY_MODEL_ATTACHMENT_KEY`） |
| **L2** | 希望隐藏存储厂商域名或收敛入口，使用自有域名直传 | 经自有域名可信反代直连 S3（`MOCHY_PRESIGN_PUBLIC_ORIGIN`） | 应用侧 `/api/signed/model-attachment` | Caddy / Nginx（见 `deploy/file-delivery/{caddy,nginx}`） |
| **L3-A** | AWS S3 私有桶，希望**零边缘函数**实现永久模型直连 | 搭配 L1 或 L2 | CloudFront RSA + Trusted Key Group + S3 OAC | `deploy/file-delivery/aws-cloudfront-oac/` |
| **L3-B** | 任意 S3 兼容私有桶，同一边缘入口承载上传下载与永久模型直连 | 边缘验签并重签回源 | `/model?token=` 无状态 EdgeHMAC（60s 回源重签） | `deploy/file-delivery/{cloudflare-worker,aws-cloudfront-edge}/` |

> 所有模板都在仓库的 [`deploy/file-delivery/`](../deploy/file-delivery/) 目录下，且全部支持通过 `mochy-server --check-delivery` 在 10 秒内做端到端自检。

---

## 层级详解与配置

### L0：默认模式（零配置）

桌面版、单机版和未配置公网交付地址的云端实例默认处于 L0。浏览器通过应用接口读写文件，模型调用时由服务端读取附件并按模型支持的方式内联提交。无需任何额外配置。

### L1：裸 S3 / B2 / R2 直传 + 应用侧稳定模型链接

当你的 Mochy 服务端已有公网 HTTPS 地址（`MOCHY_BASE_URL`）和私有 S3 兼容桶时，只需两步即可把浏览器上传下载分流到对象存储，同时给外部模型提供稳定的多轮附件链接：

1. 在私有桶上配置 5 行 CORS 规则，允许你的前端来源（`https://chat.example.com`）发起 `GET`、`HEAD`、`PUT`、`OPTIONS` 以及 `Content-Type`、`Content-Length`、`x-amz-checksum-sha256`、`x-amz-meta-sha256`、`Range`、`If-Range`、`If-None-Match`、`If-Modified-Since`。
2. 配置 `MOCHY_BLOB_URL` 与至少 32 字节的 `MOCHY_MODEL_ATTACHMENT_KEY`：

```dotenv
MOCHY_BASE_URL=https://chat.example.com
MOCHY_BLOB_URL=s3://YOUR_BUCKET?endpoint=https://s3.example.com&region=us-east-1&use_path_style=true
MOCHY_MODEL_ATTACHMENT_KEY=<openssl rand -hex 32>
```

开启后，浏览器直接凭短期预签名 URL 与 S3 端点交互，模型通过 `/api/signed/model-attachment?token=...` 拉取附件（支持 `HEAD`/`GET`/`Range`，查库校验对象存活与单 `file_id` 撤销状态，强制附带 `Content-Security-Policy: sandbox`、`X-Content-Type-Options: nosniff`、`Cache-Control: private, no-store`）。

> 即使后续升级到 L3，也建议**保留** `MOCHY_MODEL_ATTACHMENT_KEY`：超过 2000px 需要动态缩放的图片、历史附件路径以及非不可变路径的文件（`NamedKey`），会自动回落到应用侧 `/api/signed/model-attachment` 安全交付，不会暴露到边缘。

### L2：自有域名反向代理直传 S3 + 应用侧稳定模型链接

在 L1 的基础上，如果你想给浏览器提供统一的自有 HTTPS 域名（不暴露底层 S3/B2/R2 端点），挂一层专用 HTTPS 反代并设置 `MOCHY_PRESIGN_PUBLIC_ORIGIN`（模型读链仍走 `/api/signed/model-attachment`）：

```dotenv
MOCHY_BASE_URL=https://chat.example.com
MOCHY_BLOB_URL=s3://YOUR_BUCKET?endpoint=https://s3.example.com&region=us-east-1&use_path_style=true
MOCHY_PRESIGN_PUBLIC_ORIGIN=https://files.example.com
MOCHY_MODEL_ATTACHMENT_KEY=<openssl rand -hex 32>
```

直接使用仓库里的最小模板：

- **Caddy**：[`deploy/file-delivery/caddy/Caddyfile`](../deploy/file-delivery/caddy/Caddyfile)
- **Nginx**：[`deploy/file-delivery/nginx/files.conf`](../deploy/file-delivery/nginx/files.conf)

关键护栏（模板已内置）：

1. 固定上游地址并校验上游 TLS，回源时恢复 SDK 实际签名的 `Host`（路径式为 `s3.example.com`，虚拟主机式为 `bucket.s3.example.com`），绝不用客户端 `Host` 选上游。
2. 禁用缓冲与缓存，剥离 `Cookie`/`Authorization`，原样保留路径转义、查询串与 `Range` 头。
3. 响应统一加 `Content-Security-Policy: sandbox` 和 `X-Content-Type-Options: nosniff`，访问日志过滤完整 URI 与认证头（避免记录签名令牌）。

### L3-A：零函数边缘交付（CloudFront RSA + S3 OAC）

如果你的对象存储在 Amazon S3（或支持 CloudFront OAC 的私有桶），并且不想维护任何边缘代码，使用 CloudFront 原生签名 URL + OAC：

1. 生成一对**恰好 2048 位**的 RSA 密钥（AWS CloudFront 及 Mochy `WithModelEdge` 均要求精确 2048-bit RSA）：

   ```sh
   openssl genrsa -out model-edge-private.pem 2048
   openssl rsa -pubout -in model-edge-private.pem -out model-edge-public.pem
   chmod 0600 model-edge-private.pem
   ```

2. 用 [`deploy/file-delivery/aws-cloudfront-oac/template.yaml`](../deploy/file-delivery/aws-cloudfront-oac/template.yaml) 部署 CloudFormation 栈（需在 `us-east-1` 准备好 ACM 证书），并按模板末尾注释为私有 S3 桶同时授予该分发 `s3:GetObject`（`${BucketArn}/${KeyPrefix}u/*`）和 `s3:ListBucket`（`${BucketArn}`，确保已删除对象返回 `404` 而非 `403`）。
   - 该模板使用自定义 `OriginRequestPolicy`（仅放行 `response-content-type`、`response-content-disposition`）和自定义 `ResponseHeadersPolicy`（附加 `CSP: sandbox` 与 `nosniff`），适用于标准按量计费 CloudFront（不兼容 CloudFront Free 固定套餐）。
3. 在 Mochy 服务端配置栈输出的 `PublicKeyId` 与私钥文件：

   ```dotenv
   MOCHY_MODEL_EDGE_MODE=cloudfront_rsa
   MOCHY_MODEL_EDGE_ORIGIN=https://model-files.example.com
   MOCHY_MODEL_EDGE_KEY_ID=<Stack Output PublicKeyId>
   MOCHY_MODEL_EDGE_KEY_FILE=/etc/mochy/model-edge-private.pem
   # 可选：签名时间桶（环境变量用 Go duration，默认 168h，最小 2h）
   MOCHY_MODEL_EDGE_TIME_BUCKET=168h
   ```

### L3-B：无状态 EdgeHMAC 边缘交付（任意 S3 兼容私有桶）

如果你使用任意 S3 兼容服务（R2、AWS S3、自建 MinIO/RustFS 等），希望用同一个自定义域名同时承载短期预签名上传下载（`/<bucket>/*`）与永久模型读链（`/model?token=`），选用 `L3-B`：

- **Cloudflare Worker**（全部上游 S3 子请求显式携带 `cache: 'no-store'`，彻底禁用 Cloudflare 边缘子请求缓存，防止陈旧或已删对象命中缓存）：[`deploy/file-delivery/cloudflare-worker/`](../deploy/file-delivery/cloudflare-worker/)（含 `worker.js`、`wrangler.toml.example`、`worker.test.mjs`）
- **AWS CloudFront + Lambda@Edge**（支持 Free 套餐与 PAYG，参数化任意 `s3Endpoint`；内置 `OriginKeepaliveTimeout: 60` 保持边缘节点到 S3 的 TLS 长连接，默认内存 `--memory-size 512` MB、支持 `[128, 10240]` 配置并在变更时自动发布新的 `AWS::Lambda::Version`；通过 `--write-handler` 导出函数包并经 `S3Bucket`/`S3Key` 部署以避开 CloudFormation 4 KiB 内联限制）：[`deploy/file-delivery/aws-cloudfront-edge/`](../deploy/file-delivery/aws-cloudfront-edge/)

**前提条件：** `L3-B` 要求使用**静态** S3 `AccessKey`/`SecretKey`（不支持 STS 临时会话令牌 `SessionToken`）且 `MOCHY_BLOB_URL` 启用路径式访问（`use_path_style=true`）。

配置 Mochy 服务端环境变量（非敏感项也可写入配置文件 `storage:` 段）：

```dotenv
MOCHY_BLOB_URL=s3://mochy-bucket?endpoint=https://s3.example.com&region=us-east-1&use_path_style=true
# 如需对象前缀，使用查询参数 prefix=prod/（不要写成 s3://mochy-bucket/prod）
MOCHY_PRESIGN_ENDPOINT=https://files.example.com
MOCHY_MODEL_EDGE_MODE=hmac
MOCHY_MODEL_EDGE_ORIGIN=https://files.example.com
MOCHY_MODEL_EDGE_KEY_ID=k1
MOCHY_MODEL_EDGE_KEY=<与边缘 modelReadKeys.k1 相同的 >=32 字节随机密钥>
```

对应 YAML `storage:` 非敏感字段：

```yaml
storage:
  blob_url: "s3://mochy-bucket?endpoint=https://s3.example.com&region=us-east-1&use_path_style=true"
  presign_endpoint: "https://files.example.com"
  model_edge_mode: "hmac"          # "" | "off" | "hmac" | "cloudfront_rsa"
  model_edge_origin: "https://files.example.com"
  model_edge_key_id: "k1"
  model_edge_time_bucket: 604800   # 仅 cloudfront_rsa 使用，YAML 单位为秒；环境变量用 Go duration（如 168h）
```

> 密钥 `MOCHY_MODEL_EDGE_KEY`（或路径 `MOCHY_MODEL_EDGE_KEY_FILE`）只从环境变量读取，不写入 YAML 配置文件，也不出现在命令行参数中。若使用本地文件存储（非 `s3://`）时设置了 `model_edge_mode`，服务端会拒绝启动。
>
> **Docker Compose 透传提示：** 仓库示例 [`docs/compose.yaml`](compose.yaml) 已通过 `env_file: ../configs/cloud.env` 自动导入整份环境文件；若你使用自定义 `docker-compose.yml` 且仅以 `environment:` 白名单透传变量，请同步在 `services.mochy.environment`（或 `docker-compose.override.yml`）中透传 `MOCHY_MODEL_ATTACHMENT_KEY` 及 `MOCHY_MODEL_EDGE_{MODE,ORIGIN,KEY_ID,KEY,KEY_FILE,TIME_BUCKET}`。

---

## 浏览器预览与下载分流规则（L1–L3）

开启对象存储直传（L1、L2 或 L3-B）后，前端与服务端会在已建连的应用域名（`https://chat.example.com`）与签名直传存储（`https://files.example.com` 或 `https://s3.example.com`）之间采用统一分流策略：

- **小体积交互预览（`<= 2 MiB`）与分块文本：** 复用已预热的应用连接直接返回，避免小图和文本预览产生额外预签名往返与冷 TLS 建连开销。
- **大图（`> 2 MiB`）与浏览器下载：** 分流到短期预签名直传地址，绕开应用服务器带宽。
- **大体积 PDF：** 通过字节范围请求渐进式流式加载，无需整份缓冲完成后再首屏渲染。

---

## Cloudflare R2 特别说明（不要用 R2 Custom Domain）

1. **R2 预签名 URL 只在 S3 API 端点有效：** Cloudflare R2 的 SigV4 预签名链接只能请求 S3 API 端点（`https://<account>.r2.cloudflarestorage.com`，`region=auto`，`use_path_style=true`），**不支持**对 R2 Custom Domain 验证 SigV4 签名。
2. **不要直接给私有附件桶开启 R2 Custom Domain：** R2 Custom Domain 会把整个桶暴露为公开可读地址，绕过签名校验，破坏私有桶隔离。
3. **正确用法：** 保持 R2 桶**完全私有**，在 L1 直接对 S3 API 端点配置 CORS，在 L2 用反代指向 S3 API 端点，或在 L3-B 部署 [`deploy/file-delivery/cloudflare-worker/`](../deploy/file-delivery/cloudflare-worker/) 指向 R2 S3 API 端点。

---

## 安全不变量与已知权衡

所有 L3 模板与服务端代码共同守住以下边界：

1. **只暴露严格不可变对象键：** 边缘 `/model` 仅放行匹配 `^u/[^/]+/o/[A-Za-z0-9_-]+$` 的路径（如有 `prefix=` 先剥离前缀），拒绝历史 `files/`、`images/uploaded/`、路径穿越（`..`、`\`、控制字符）以及可复用路径（`NamedKey`，如 `u/<owner>/docs/report.pdf`），一律返回 `403`。服务端同时保证 `NamedKey` 永远不会落入 4 段 `u/<owner>/o/<id>` 命名空间。
2. **禁止 302 跳转：** 边缘直接流式回源并返回 `200`/`206`，避免模型提供商抓取 302 失败。
3. **沙箱与防嗅探响应头（及 CloudFront Free `>=400` 说明）：** 全部正常对象响应强制带 `Content-Security-Policy: sandbox`、`X-Content-Type-Options: nosniff`、`Referrer-Policy: no-referrer` 与 `Cache-Control: private, no-store`。
   - **CloudFront Free 套餐说明：** CloudFront Free 不允许挂载自定义 `ResponseHeadersPolicy`，且 CloudFront 在上游返回 `>=400` 时不执行 `viewer-response` 函数；因此在 Free 套餐下，上游返回的 `>=400` 错误响应带有 AWS 托管策略的 `X-Content-Type-Options: nosniff` 但不含 `Content-Security-Policy: sandbox`（Lambda@Edge 自身生成的 `403`/`405`/`503` 与所有 `<400` 对象响应均带 `CSP: sandbox`）。使用 `aws-cloudfront-edge` 的 `--pricing-plan PAYG` 模式会自动创建自定义 `ResponseHeadersPolicy`，覆盖全部状态码。
4. **删后即 404 与 `Copy` 共享对象权衡：** 边缘关闭对象缓存（CloudFront 使用 `CachingDisabled`，Cloudflare Worker 上游 `fetch` 显式设置 `cache: 'no-store'`），单副本对象在桶内删除后立刻返回 `404`。需注意无状态撤销的一个权衡：如果用户在 `space:/` 中对文件执行过 `Copy`，使两个逻辑 `file_id` 共享同一个 `object_id`，仅删除其中一个副本时底层对象仍为另一存活副本保留，此前签发给该 `object_id` 的无状态 L3 链接在**全部副本都被删除前**仍可读（精确到单个 `file_id` 的即时撤销需依赖有状态的 L1/L2 `/api/signed/model-attachment`）。
5. **查询参数严格收敛与日志脱敏：** `/model` 在 `viewer-request` 与 `origin-request` 两层均仅允许单个 `token` 参数，任何 `X-Amz-*` 或 `response-content-*` 注入直接 `403`；服务端日志自动对 `?token=`、`Signature=`、`X-Amz-Signature=` 脱敏。

---

## 双 `kid` 零停机轮换与秒级回退

### `L3-B` 双 `kid` 轮换

1. **先扩边缘密钥集：** 在边缘配置（Cloudflare Worker `MODEL_READ_KEYS` 或 AWS Secrets Manager `modelReadKeys`）中**保留旧 `k1`，新增 `k2`**，部署并确认边缘生效。
2. **切换服务端签发密钥：** 将 `MOCHY_MODEL_EDGE_KEY_ID` 改为 `k2`、`MOCHY_MODEL_EDGE_KEY` 改为 `k2` 的值，重启服务端并跑一遍 `mochy-server --check-delivery`。
3. **到期后移除旧 `k1`：** 过渡窗口内 `k1` 与 `k2` 同时可读；确认历史会话不再需要旧链接后，从边缘密钥集移除 `k1` 并重新部署。

### `L3-A` Trusted Key Group 轮换

1. 生成新的 2048-bit RSA 密钥对，在 CloudFront 新增第二把 `PublicKey` 并加入同一个 `KeyGroup`（两把公钥并行生效）。
2. 将服务端 `MOCHY_MODEL_EDGE_KEY_ID` 和 `MOCHY_MODEL_EDGE_KEY_FILE` 切换到新密钥并重启，跑 `mochy-server --check-delivery` 验证。
3. 等待超过 **`TimeBucket + grace`**（默认 `168h` 时间桶 + 1 天缓冲窗口，建议等待 **> 9 天**）让旧链接自然过期后，再从 `KeyGroup` 移除旧公钥。

### 秒级回退到 L2

在环境变量中设置 `MOCHY_MODEL_EDGE_MODE=off`（或 `none`，不区分大小写；可直接覆盖 YAML 中的 `storage.model_edge_mode`，且启动时不会读取 `MOCHY_MODEL_EDGE_KEY_FILE`）并重启服务端，模型附件会立刻切回 L2/L1（保留 `MOCHY_MODEL_ATTACHMENT_KEY`），浏览器上传下载不受影响，无需改动边缘栈或数据库。

---

## 10 秒端到端自检（`--check-delivery`）

配置好 S3 与任意层级的交付地址后，直接用相同的环境变量/配置文件运行（无需连接业务数据库）：

```sh
./server --check-delivery
```

自检会在 10 秒内自动完成以下 5 步，并在退出前通过 `defer` 清理探针对象（即使中途失败也会执行清理）：

1. 对预签名上传地址发起 `OPTIONS` CORS 预检（校验 `200`/`204`、`Access-Control-Allow-Origin`、`Allow-Methods` 含 `PUT`、`Allow-Headers` 覆盖非简单签名头）；
2. 带 `Origin` 头用预签名 `PUT` 上传一个 1×1 PNG 探针附件（验证 `200` 与 `Access-Control-Allow-Origin`）；
3. 验证浏览器预签名 `GET`（`200` 且字节一致 + CORS）、`Range: bytes=0-15`（`206`，16 字节）与越界 `Range`（`416`）；
4. 启用了 `L3` 边缘交付时，验证边缘模型链接 `HEAD`（`200`、`Content-Type: image/png`、精确 `Content-Length`、`Content-Security-Policy` 含 `sandbox`、零 `3xx` 跳转）与 `GET`（`200` 且字节一致、零 `3xx` 跳转）；未启用 `L3` 时自动跳过并标记 `model_edge_skipped`；
5. 删除探针对象并验证删后预签名 `GET`（以及 `L3` 模式下的边缘 `HEAD`/`GET`）立即返回 `404`。
