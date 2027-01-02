**English** · [简体中文](file-delivery.zh-CN.md)

# Tiered File Delivery Deployment Guide

Mochy decouples object storage from file delivery: your underlying bucket always remains **private**, and you can step up through four delivery tiers as your traffic grows — with zero database migrations and no changes to local file handling in Desktop or Single-Node deployments.

| Tier | Best For | Browser Uploads / Downloads | Upstream Model Attachment Reads | Additional Components |
|---|---|---|---|---|
| **L0** | Desktop, Single-Node, small Cloud (default) | Via Mochy server | Inline bytes (or limited by public reachability) | None |
| **L1** | Private S3-compatible bucket + public HTTPS app origin; fastest direct transfer | Direct to raw S3/B2/R2 endpoint (5-line bucket CORS) | App-side `/api/signed/model-attachment` | None (5-line bucket CORS + `MOCHY_MODEL_ATTACHMENT_KEY`) |
| **L2** | Hide storage vendor domains behind your own HTTPS origin | Direct to S3 via trusted custom-domain reverse proxy (`MOCHY_PRESIGN_PUBLIC_ORIGIN`) | App-side `/api/signed/model-attachment` | Caddy / Nginx (`deploy/file-delivery/{caddy,nginx}`) |
| **L3-A** | Private AWS S3 bucket with **zero edge code** for permanent model reads | Pairs with L1 or L2 | CloudFront RSA + Trusted Key Group + S3 OAC | `deploy/file-delivery/aws-cloudfront-oac/` |
| **L3-B** | Any S3-compatible private bucket; single edge origin for uploads, downloads & model reads | Edge signature verification + re-signed origin fetch | Stateless `/model?token=` EdgeHMAC (60s origin re-sign) | `deploy/file-delivery/{cloudflare-worker,aws-cloudfront-edge}/` |

> Every template lives in [`deploy/file-delivery/`](../deploy/file-delivery/) and supports a 10-second end-to-end self-check via `mochy-server --check-delivery`.

---

## Tier Details & Configuration

### L0: Default Mode (Zero Config)

Desktop, Single-Node, and Cloud instances without a public delivery origin start at L0. Browsers transfer files through the Mochy API, and the server reads attachments and inlines them when calling upstream models. No extra configuration is required.

### L1: Direct S3 / B2 / R2 Transfers + Stable App-Side Model URLs

When your Mochy server already has a public HTTPS origin (`MOCHY_BASE_URL`) and a private S3-compatible bucket, two steps offload browser transfers to object storage while giving upstream models stable multi-turn attachment links:

1. Add a 5-line CORS policy on your private bucket allowing your frontend origin (`https://chat.example.com`) to send `GET`, `HEAD`, `PUT`, `OPTIONS` with headers `Content-Type`, `Content-Length`, `x-amz-checksum-sha256`, `x-amz-meta-sha256`, `Range`, `If-Range`, `If-None-Match`, and `If-Modified-Since`.
2. Configure `MOCHY_BLOB_URL` and a `MOCHY_MODEL_ATTACHMENT_KEY` of at least 32 bytes:

```dotenv
MOCHY_BASE_URL=https://chat.example.com
MOCHY_BLOB_URL=s3://YOUR_BUCKET?endpoint=https://s3.example.com&region=us-east-1&use_path_style=true
MOCHY_MODEL_ATTACHMENT_KEY=<openssl rand -hex 32>
```

Browsers then talk directly to the S3 endpoint via short-lived presigned URLs, while models fetch attachments from `/api/signed/model-attachment?token=...` (supporting `HEAD`/`GET`/`Range`, checking database liveness and per-`file_id` revocation, and enforcing `Content-Security-Policy: sandbox`, `X-Content-Type-Options: nosniff`, and `Cache-Control: private, no-store`).

> Even after upgrading to L3, **keep** `MOCHY_MODEL_ATTACHMENT_KEY` configured: images over 2000px that require dynamic resizing, legacy attachment keys, and non-immutable paths (`NamedKey`) automatically fall back to app-side `/api/signed/model-attachment` instead of being exposed at the edge.

### L2: Custom-Domain Reverse Proxy to S3 + App-Side Model URLs

Building on L1, put a dedicated HTTPS reverse proxy in front of your bucket and set `MOCHY_PRESIGN_PUBLIC_ORIGIN` to give browsers a clean custom domain without exposing vendor endpoints (model reads continue through `/api/signed/model-attachment`):

```dotenv
MOCHY_BASE_URL=https://chat.example.com
MOCHY_BLOB_URL=s3://YOUR_BUCKET?endpoint=https://s3.example.com&region=us-east-1&use_path_style=true
MOCHY_PRESIGN_PUBLIC_ORIGIN=https://files.example.com
MOCHY_MODEL_ATTACHMENT_KEY=<openssl rand -hex 32>
```

Ready-to-use minimal templates:

- **Caddy**: [`deploy/file-delivery/caddy/Caddyfile`](../deploy/file-delivery/caddy/Caddyfile)
- **Nginx**: [`deploy/file-delivery/nginx/files.conf`](../deploy/file-delivery/nginx/files.conf)

Built-in safety guardrails in both templates:

1. Fixed upstream with verified TLS, restoring the exact `Host` signed by the SDK (`s3.example.com` for path-style, `bucket.s3.example.com` for virtual-hosted) — never routing by client `Host`.
2. Buffering and caching disabled, `Cookie`/`Authorization` stripped, percent-encoded paths, query strings, and `Range` headers forwarded untouched.
3. Responses include `Content-Security-Policy: sandbox` and `X-Content-Type-Options: nosniff`, and access logs exclude full URIs and auth headers so signed tokens are never logged.

### L3-A: Zero-Code Edge Delivery (CloudFront RSA + S3 OAC)

If your files live in Amazon S3 (or a private bucket compatible with CloudFront OAC) and you prefer zero custom edge code, use native CloudFront signed URLs with OAC:

1. Generate an **exact 2048-bit** RSA key pair (required by both AWS CloudFront and Mochy `WithModelEdge`):

   ```sh
   openssl genrsa -out model-edge-private.pem 2048
   openssl rsa -pubout -in model-edge-private.pem -out model-edge-public.pem
   chmod 0600 model-edge-private.pem
   ```

2. Deploy [`deploy/file-delivery/aws-cloudfront-oac/template.yaml`](../deploy/file-delivery/aws-cloudfront-oac/template.yaml) via CloudFormation (requires an ACM certificate in `us-east-1`), and grant the distribution both `s3:GetObject` (`${BucketArn}/${KeyPrefix}u/*`) and `s3:ListBucket` (`${BucketArn}`, so deleted objects return `404` instead of `403`) per the template's comments.
   - This template uses custom `OriginRequestPolicy` (forwarding only `response-content-type` and `response-content-disposition`) and `ResponseHeadersPolicy` (`CSP: sandbox` and `nosniff`), targeting standard PAYG CloudFront (not compatible with CloudFront Free flat-rate plans).
3. Configure the stack's `PublicKeyId` and private key file on Mochy:

   ```dotenv
   MOCHY_MODEL_EDGE_MODE=cloudfront_rsa
   MOCHY_MODEL_EDGE_ORIGIN=https://model-files.example.com
   MOCHY_MODEL_EDGE_KEY_ID=<Stack Output PublicKeyId>
   MOCHY_MODEL_EDGE_KEY_FILE=/etc/mochy/model-edge-private.pem
   # Optional: signature time bucket (Go duration in env, default 168h, min 2h)
   MOCHY_MODEL_EDGE_TIME_BUCKET=168h
   ```

### L3-B: Stateless EdgeHMAC Delivery (Any S3-Compatible Private Bucket)

For any S3-compatible service (R2, AWS S3, self-hosted MinIO/RustFS, etc.) when you want a single custom domain serving both short-lived presigned uploads/downloads (`/<bucket>/*`) and permanent model reads (`/model?token=`):

- **Cloudflare Worker** (explicitly sets `cache: 'no-store'` on every upstream S3 subrequest so Cloudflare edge caching never serves stale or deleted objects): [`deploy/file-delivery/cloudflare-worker/`](../deploy/file-delivery/cloudflare-worker/) (`worker.js`, `wrangler.toml.example`, `worker.test.mjs`)
- **AWS CloudFront + Lambda@Edge** (supports both Free and PAYG plans with any parameterized `s3Endpoint`; sets `OriginKeepaliveTimeout: 60` to keep edge-to-S3 TLS connections warm and defaults Lambda@Edge to `--memory-size 512` MB, configurable in `128`–`10240` MB with automatic `AWS::Lambda::Version` publication on change; exports the handler bundle via `--write-handler` and deploys via `S3Bucket`/`S3Key` to avoid CloudFormation's 4 KiB inline limit): [`deploy/file-delivery/aws-cloudfront-edge/`](../deploy/file-delivery/aws-cloudfront-edge/)

**Prerequisites:** `L3-B` requires **static** S3 `AccessKey`/`SecretKey` credentials (no STS `SessionToken`) and path-style addressing (`use_path_style=true`) in `MOCHY_BLOB_URL`.

Configure Mochy via environment variables (non-secret values can also go under `storage:` in YAML):

```dotenv
MOCHY_BLOB_URL=s3://mochy-bucket?endpoint=https://s3.example.com&region=us-east-1&use_path_style=true
# For an object prefix, pass ?prefix=prod/ (do not write s3://mochy-bucket/prod)
MOCHY_PRESIGN_ENDPOINT=https://files.example.com
MOCHY_MODEL_EDGE_MODE=hmac
MOCHY_MODEL_EDGE_ORIGIN=https://files.example.com
MOCHY_MODEL_EDGE_KEY_ID=k1
MOCHY_MODEL_EDGE_KEY=<same >=32-byte random secret as edge modelReadKeys.k1>
```

Equivalent non-secret YAML `storage:` fields:

```yaml
storage:
  blob_url: "s3://mochy-bucket?endpoint=https://s3.example.com&region=us-east-1&use_path_style=true"
  presign_endpoint: "https://files.example.com"
  model_edge_mode: "hmac"          # "" | "off" | "hmac" | "cloudfront_rsa"
  model_edge_origin: "https://files.example.com"
  model_edge_key_id: "k1"
  model_edge_time_bucket: 604800   # cloudfront_rsa only; seconds in YAML, Go duration (e.g. 168h) in env
```

> Secrets (`MOCHY_MODEL_EDGE_KEY` or `MOCHY_MODEL_EDGE_KEY_FILE`) are read exclusively from environment variables — never YAML config or CLI flags. Setting `model_edge_mode` with local file storage (non-`s3://`) refuses startup.
>
> **Docker Compose note:** [`docs/compose.yaml`](compose.yaml) imports the entire `configs/cloud.env` via `env_file`. If your custom `docker-compose.yml` uses an explicit `environment:` allowlist, pass through `MOCHY_MODEL_ATTACHMENT_KEY` and `MOCHY_MODEL_EDGE_{MODE,ORIGIN,KEY_ID,KEY,KEY_FILE,TIME_BUCKET}`.

---

## Browser Preview & Download Routing (L1–L3)

When direct signed storage is enabled (L1, L2, or L3-B), the frontend and server apply a unified routing split between the warm app origin (`https://chat.example.com`) and direct signed storage (`https://files.example.com` or `https://s3.example.com`):

- **Small interactive previews (`<= 2 MiB`) and chunked text:** served over the warm app connection to avoid cold TLS handshakes and extra presign round-trips on small inline assets.
- **Large images (`> 2 MiB`) and browser downloads:** offloaded directly to short-lived signed storage URLs so heavy transfers bypass the app server.
- **Large PDFs:** streamed progressively via byte-range requests instead of buffering the full document before first render.

---

## Cloudflare R2 Notes (Do Not Enable R2 Custom Domains)

1. **R2 presigned URLs work only against the S3 API endpoint:** Cloudflare R2 verifies SigV4 signatures only on `https://<account>.r2.cloudflarestorage.com` (`region=auto`, `use_path_style=true`), **not** on R2 Custom Domains.
2. **Never attach an R2 Custom Domain to a private attachment bucket:** R2 Custom Domains make the entire bucket publicly readable, bypassing signature checks and breaking tenant isolation.
3. **Recommended setup:** Keep the R2 bucket **completely private**. Use CORS on the S3 API endpoint for L1, proxy to the S3 API endpoint for L2, or deploy [`deploy/file-delivery/cloudflare-worker/`](../deploy/file-delivery/cloudflare-worker/) targeting the R2 S3 API endpoint for L3-B.

---

## Security Invariants & Known Trade-Offs

All L3 templates and server code jointly enforce:

1. **Strictly immutable object keys only:** Edge `/model` accepts only paths matching `^u/[^/]+/o/[A-Za-z0-9_-]+$` (after stripping any `prefix=`). Legacy `files/`, `images/uploaded/`, traversal sequences (`..`, `\`, control chars), and mutable paths (`NamedKey`, e.g., `u/<owner>/docs/report.pdf`) return `403`. The server guarantees `NamedKey` never collides with the 4-segment `u/<owner>/o/<id>` namespace.
2. **No `302` redirects:** Edge nodes stream directly from origin with `200`/`206` so upstream model fetchers never fail on redirect chains.
3. **Sandbox & anti-sniffing headers (and CloudFront Free `>=400` caveat):** Normal object responses always include `Content-Security-Policy: sandbox`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, and `Cache-Control: private, no-store`.
   - **CloudFront Free plan caveat:** CloudFront Free does not permit custom `ResponseHeadersPolicy` and skips `viewer-response` functions when the origin returns `>=400`. On Free plans, origin `>=400` responses carry AWS's managed `X-Content-Type-Options: nosniff` without `Content-Security-Policy: sandbox` (all `<400` object responses and Lambda@Edge-generated `403`/`405`/`503` responses still include `CSP: sandbox`). Deploying `aws-cloudfront-edge` with `--pricing-plan PAYG` attaches a custom `ResponseHeadersPolicy` covering every status code.
4. **Immediate `404` on delete & `Copy` deduplication trade-off:** Edge caching is disabled (CloudFront `CachingDisabled` and Cloudflare Worker upstream `fetch` `cache: 'no-store'`), so deleting a single-reference object immediately returns `404`. Note the trade-off of stateless revocation: if a user copies a file in `space:/` so two logical `file_id`s share one `object_id`, deleting one copy leaves the backing object alive for the other copy, meaning an existing stateless L3 URL for that `object_id` stays readable until **all copies are deleted** (strict per-`file_id` instant revocation requires stateful L1/L2 `/api/signed/model-attachment`).
5. **Strict query allowlisting & log redaction:** `/model` allows only a single `token` query parameter at both `viewer-request` and `origin-request` (any injected `X-Amz-*` or `response-content-*` returns `403`), and server logs automatically redact `?token=`, `Signature=`, and `X-Amz-Signature=`.

---

## Zero-Downtime Dual-`kid` Rotation & Instant Fallback

### `L3-B` Dual-`kid` Rotation

1. **Expand edge keys first:** In your edge config (Cloudflare Worker `MODEL_READ_KEYS` or AWS Secrets Manager `modelReadKeys`), **keep `k1` and add `k2`**, then deploy and verify.
2. **Switch server signing key:** Point `MOCHY_MODEL_EDGE_KEY_ID` to `k2` and `MOCHY_MODEL_EDGE_KEY` to `k2`'s secret, restart Mochy, and run `mochy-server --check-delivery`.
3. **Retire `k1` later:** Both `k1` and `k2` validate during the overlap window. Once older sessions no longer need `k1` links, remove `k1` from the edge key map and redeploy.

### `L3-A` Trusted Key Group Rotation

1. Generate a new 2048-bit RSA key pair, register a second CloudFront `PublicKey`, and add it to the same `KeyGroup` so both keys validate concurrently.
2. Point `MOCHY_MODEL_EDGE_KEY_ID` and `MOCHY_MODEL_EDGE_KEY_FILE` to the new key, restart Mochy, and run `mochy-server --check-delivery`.
3. Wait longer than **`TimeBucket + grace`** (default `168h` bucket + 1-day grace — wait **> 9 days**) for older links to expire naturally before removing the old public key from the `KeyGroup`.

### Instant Fallback to L2

Set `MOCHY_MODEL_EDGE_MODE=off` (or `none`, case-insensitive — overrides `storage.model_edge_mode` in YAML and skips reading `MOCHY_MODEL_EDGE_KEY_FILE` on startup) and restart Mochy. Model attachments immediately fall back to L2/L1 (via `MOCHY_MODEL_ATTACHMENT_KEY`) while browser transfers keep working untouched.

---

## 10-Second End-to-End Self-Check (`--check-delivery`)

Once S3 and any delivery tier are configured, run with the same environment/config (no application database connection required):

```sh
./server --check-delivery
```

The self-check completes 5 checks within 10 seconds and always cleans up its probe object via `defer` (even on failure):

1. Sends an `OPTIONS` CORS preflight to the presigned upload URL (verifies `200`/`204`, `Access-Control-Allow-Origin`, `PUT` in `Allow-Methods`, and non-simple signed headers in `Allow-Headers`);
2. Uploads a 1×1 PNG probe via presigned `PUT` with an `Origin` header (verifies `200` and `Access-Control-Allow-Origin`);
3. Verifies browser presigned `GET` (`200`, byte-exact + CORS), `Range: bytes=0-15` (`206`, 16 bytes), and out-of-bounds `Range` (`416`);
4. When `L3` edge delivery is enabled, verifies edge `HEAD` (`200`, `Content-Type: image/png`, exact `Content-Length`, `Content-Security-Policy` containing `sandbox`, zero `3xx` redirects) and `GET` (`200`, byte-exact, zero `3xx` redirects); otherwise skips cleanly with `model_edge_skipped`;
5. Deletes the probe object and confirms subsequent presigned `GET` (and edge `HEAD`/`GET` in `L3` mode) immediately return `404`.
