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
# Stage 2: Runtime (Nginx)
# ================================
FROM nginx:1.31-alpine@sha256:25a0ee122bb000ec1286aa01f6dd34c8e01fb1a2c730e723398c513093cdc2c8

# 安装 curl 用于健康检查
RUN apk upgrade --no-cache && apk add --no-cache curl

# 复制自定义 Nginx 配置
COPY nginx.conf /etc/nginx/nginx.conf

# 配置非 root 运行目录权限（放在 COPY dist 之前以复用构建缓存，避免重复拷贝 dist 层）
RUN chown -R nginx:nginx /usr/share/nginx/html \
        /var/cache/nginx \
        /var/log/nginx \
        /etc/nginx/conf.d && \
    touch /var/run/nginx.pid && \
    chown nginx:nginx /var/run/nginx.pid

# 从构建阶段复制构建产物到 Nginx 目录
COPY --from=builder --chown=nginx:nginx /app/dist /usr/share/nginx/html

# 切换到非 root 用户
USER nginx

# 暴露端口
EXPOSE 8080

# 健康检查
HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
  CMD curl -f http://localhost:8080/health || exit 1

# 启动 Nginx
CMD ["nginx", "-g", "daemon off;"]
