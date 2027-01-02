# AWS CloudFront + Lambda@Edge（通用 S3 兼容存储 `L3-B` 模板）

本目录提供一个与对象存储厂商无关的 AWS CloudFront + Lambda@Edge 模板，可对接任意支持路径式（`use_path_style=true`）与静态访问密钥 SigV4 的 S3 兼容私有桶，在同一个 CloudFront 分发上同时支持：

- `/<bucket>/*`：短期预签名 `GET`/`HEAD`/`PUT` 边缘验签并回源重签（签入 `x-amz-cf-id`，支持 `{ active, previous }` 双密钥轮换）；
- `/model?token=`：`L3-B` 无状态 EdgeHMAC 验签（严格限定不可变路径 `u/<owner>/o/<id>`），边缘现场重签 60 秒上游 S3 请求（支持 `HEAD`/`GET`/`Range`、双 `kid` 轮换）。

## 1. 在 `us-east-1` 准备 ACM 证书与 Secrets Manager 密钥

1. 在 `us-east-1` 为交付域名（例如 `files.example.com`）签发 ACM 证书，记录 `ACM_CERTIFICATE_ARN`。
2. 在 `us-east-1` 创建 Secrets Manager Secret，写入 JSON（需使用静态 `accessKeyId`/`secretAccessKey`，不支持 STS 临时令牌；`modelReadKeys` 可选，每个密钥至少 32 字节 UTF-8）：

   ```json
   {
     "active": {
       "accessKeyId": "<S3_ACCESS_KEY_ID>",
       "secretAccessKey": "<S3_SECRET_ACCESS_KEY>"
     },
     "modelReadKeys": {
       "k1": "<>=32_BYTE_RANDOM_HEX_SECRET>"
     }
   }
   ```

   记录 `SECRET_ARN` 与返回的 `SECRET_VERSION_ID`。

## 2. 打包 Lambda@Edge 函数并上传至 `us-east-1` S3 桶

CloudFormation 的 `Code.ZipFile` 有 4 KiB 内联上限，而完整验签处理器超过该上限，因此先生成 `index.js`、打 zip 包并上传到位于 `us-east-1` 的部署制品桶：

```sh
node --test deploy/file-delivery/aws-cloudfront-edge/edge.test.js

HANDLER_DIR=$(mktemp -d)
HANDLER_SHA=$(node deploy/file-delivery/aws-cloudfront-edge/template.js \
  --write-handler "$HANDLER_DIR" \
  --secret-arn "$SECRET_ARN" \
  --secret-version-id "$SECRET_VERSION_ID" \
  --domain files.example.com \
  --bucket mochy-bucket \
  --region us-east-1 \
  --s3-endpoint s3.us-east-1.amazonaws.com | awk '{print $1}')

(cd "$HANDLER_DIR" && zip -q handler.zip index.js)
aws s3 cp "$HANDLER_DIR/handler.zip" "s3://$CODE_S3_BUCKET/lambda-edge/handler-${HANDLER_SHA}.zip" --region us-east-1
rm -rf "$HANDLER_DIR"
```

## 3. 生成 CloudFormation 模板

模板默认按同一份源码的 SHA-256 生成 `S3Key`（`lambda-edge/handler-<sha256>.zip`）；`AWS::Lambda::Version` 则使用源码与运行时配置（`runtime`/`memorySize`/`timeout`）的联合 SHA-256 作为逻辑 ID 后缀（`Version<12-hex>`）与 `Description`（并同时设置 `DeletionPolicy: Retain` 与 `UpdateReplacePolicy: Retain`），因此在修改 `--memory-size` 等运行时参数时会自动发布新的不可变版本，无需重新打包上传 zip。同时模板在 `CustomOriginConfig` 中设置 `OriginKeepaliveTimeout: 60`（替代 CloudFront 默认 5 秒），保持边缘节点到上游 S3 的 TLS 长连接：

```sh
node deploy/file-delivery/aws-cloudfront-edge/template.js \
  --secret-arn "$SECRET_ARN" \
  --certificate-arn "$ACM_CERTIFICATE_ARN" \
  --secret-version-id "$SECRET_VERSION_ID" \
  --domain files.example.com \
  --bucket mochy-bucket \
  --region us-east-1 \
  --s3-endpoint s3.us-east-1.amazonaws.com \
  --code-s3-bucket "$CODE_S3_BUCKET" \
  --pricing-plan FREE > /tmp/mochy-edge-stack.json
```

可选参数：

- `--memory-size <mb>`：Lambda@Edge 函数内存（默认 `512` MB，支持 `[128, 10240]` 范围内的整数），用于提升冷启动 CPU 与网络吞吐；变更后会自动生成新的 `AWS::Lambda::Version` 资源。
- `--code-s3-key <key>`：覆盖默认的 `lambda-edge/handler-<sha256>.zip` 对象键。

- `--code-s3-version <version-id>`：部署制品桶开启版本控制时，固定 `Code.S3ObjectVersion`。
- `--key-prefix <prefix>`：若 `MOCHY_BLOB_URL` 带对象前缀（例如 `s3://mochy-bucket?region=us-east-1&use_path_style=true&prefix=prod/`），传入 `prod/`（`--write-handler` 与生成模板两步需保持一致）。
- `--pricing-plan PAYG`：使用按量计费分发（省略 `Subscription` 与 `WebACL`），并自动生成自定义 `ResponseHeadersPolicy`（对所有响应状态码统一附加 `Content-Security-Policy: sandbox`、`X-Content-Type-Options: nosniff`、`Referrer-Policy: no-referrer` 与 CORS）；默认 `FREE` 使用 AWS 托管响应头策略并在 `viewer-response` 为 `<400` 响应补充 `CSP: sandbox`。

## 4. 部署并配置 DNS 与 Mochy

```sh
aws cloudformation deploy \
  --region us-east-1 \
  --stack-name mochy-file-delivery \
  --template-file /tmp/mochy-edge-stack.json \
  --capabilities CAPABILITY_IAM
```

等待分发进入 `Deployed` 后，将 `files.example.com` 通过 DNS-only CNAME 指向栈输出的 `DistributionDomain`，并在 Mochy 服务端配置：

```dotenv
MOCHY_BLOB_URL=s3://mochy-bucket?endpoint=https://s3.us-east-1.amazonaws.com&region=us-east-1&use_path_style=true
MOCHY_PRESIGN_ENDPOINT=https://files.example.com
MOCHY_MODEL_EDGE_MODE=hmac
MOCHY_MODEL_EDGE_ORIGIN=https://files.example.com
MOCHY_MODEL_EDGE_KEY_ID=k1
MOCHY_MODEL_EDGE_KEY=<value-of-modelReadKeys.k1>
```

完成后运行 `mochy-server --check-delivery` 做 10 秒端到端验收，详见 [`docs/file-delivery.md`](../../../docs/file-delivery.md)。
