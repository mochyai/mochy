# ================================
# Stage 1: Builder
# ================================
# Pure Bun image. `bun run build` here is just `vite build` (no vue-tsc), which
# runs correctly under Bun's runtime — type checking is the CI lint job's
# responsibility (vue-tsc needs a real Node runtime), not the production build's.
FROM oven/bun:1.3.14-alpine@sha256:5acc90a93e91ff07bf72aa90a7c9f0fa189765aec90b47bdbf2152d2196383c0 AS builder

# 设置工作目录
WORKDIR /app

# 安装构建依赖 (如果需要)
RUN apk add --no-cache git

# 复制 package 文件、Bun 锁文件、配置与依赖补丁（bun install 应用 patchedDependencies 时要读）
COPY package.json bun.lock bunfig.toml ./
COPY patches ./patches

# 安装依赖 (frozen-lockfile 确保与锁文件严格一致)
RUN bun install --frozen-lockfile

# 复制源代码
COPY . .

# 定义构建参数（可在构建时通过 --build-arg 传递）
# 留空因为代码中的路径已包含 /api 前缀
ARG VITE_API_BASE_URL=
ARG VITE_ENABLE_CLIENT_EXECUTOR=false
ARG VITE_COMMIT_HASH=

# 设置环境变量供 Vite 构建时使用
ENV VITE_API_BASE_URL=${VITE_API_BASE_URL}
ENV VITE_ENABLE_CLIENT_EXECUTOR=${VITE_ENABLE_CLIENT_EXECUTOR}
ENV VITE_COMMIT_HASH=${VITE_COMMIT_HASH}

# 构建生产版本
RUN bun run build

# ================================
# Stage 2: Caddy Builder
# ================================
# Build Caddy from locked web/caddy/go.mod on patched Go stdlib so the runtime
# binary is reproducible and carries zero fixable CRITICAL/HIGH CVEs under Trivy.
FROM golang:1.27-alpine@sha256:8a75a689dd0c842764e6df05ff6d8a06fd2c2824f3668352f747bef28e6b39fa AS caddy-builder

WORKDIR /caddy-build

COPY caddy/go.mod caddy/go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
    go mod download && go mod verify

COPY caddy/main.go ./
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /caddy-build/caddy .

# ================================
# Stage 3: Runtime (Caddy)
# ================================
FROM alpine:3.23@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2

# 升级系统安全补丁并安装证书、时区与 curl（供健康检查）
RUN apk upgrade --no-cache && apk add --no-cache ca-certificates curl tzdata

# 创建非 root 运行用户与可写目录（放在 COPY dist 之前以复用构建缓存）
RUN addgroup -g 1000 caddy && \
    adduser -D -u 1000 -G caddy caddy && \
    mkdir -p /config /data /etc/caddy /srv && \
    chown -R caddy:caddy /config /data /srv

COPY --from=caddy-builder --chown=root:root /caddy-build/caddy /usr/bin/caddy

# 复制并校验 Caddy 配置
COPY Caddyfile /etc/caddy/Caddyfile
RUN caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile

# 从构建阶段复制构建产物到静态根目录
COPY --from=builder --chown=caddy:caddy /app/dist /srv

# 切换到非 root 用户
ENV XDG_CONFIG_HOME=/config \
    XDG_DATA_HOME=/data
USER caddy

# 暴露端口
EXPOSE 8080

# 健康检查
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD curl -fsS http://127.0.0.1:8080/health || exit 1

# 启动 Caddy
CMD ["caddy", "run", "--config", "/etc/caddy/Caddyfile", "--adapter", "caddyfile"]
