# The server image: serves both the single form (SQLite + localfs + MOCHY_PASSWORD)
# and the cloud form (PostgreSQL + S3 + OIDC), optionally with the Docker sandbox
# through the host's docker.sock. Build from this directory:
#
#   docker build --build-arg VERSION=$(git rev-parse HEAD) -t mochy .
#
# No configuration is copied in: the deploy file, the DSN and the keys come
# from the deployment (docker-compose.yml).

FROM golang:1.26-alpine@sha256:4d2cf55d41880773be5cf6ad35fbdd53d3555d44e476a7892594482eac973bbe AS builder

WORKDIR /build

COPY go.mod go.sum ./
RUN go mod download && go mod verify

COPY . .

# Build the deterministic sandbox helpers before declaring ARG VERSION so
# version-only rebuilds reuse the helper layer and BuildKit keeps the runtime
# helper layers cached whenever cmd/sandbox-helper and its deps are unchanged.
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath \
    -ldflags="-s -w" -o /build/sandbox-helper.amd64 ./cmd/sandbox-helper && \
    CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath \
    -ldflags="-s -w" -o /build/sandbox-helper.arm64 ./cmd/sandbox-helper

# Both store drivers are pure Go, so the binary is static. VERSION is what
# GET /api/health reports.
ARG VERSION=dev
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux go build -trimpath \
    -ldflags="-s -w -X main.version=${VERSION}" \
    -o /build/server ./cmd/server

FROM alpine:3.23@sha256:469c9ea410b9215eaee7976ba6c0639039b444be8e5d638f7abbada189971eb2

# ca-certificates for HTTPS to model vendors, OIDC and S3; su-exec for the
# entrypoint to drop root; tzdata for TZ.
RUN apk upgrade --no-cache && apk add --no-cache ca-certificates su-exec tzdata

# The server runs as uid 1000; the entrypoint starts as root only to join
# the group of a mounted docker.sock and to own the data volume.
RUN addgroup -g 1000 appuser && adduser -D -u 1000 -G appuser appuser

WORKDIR /app
RUN mkdir -p /app/configs /app/logs /app/data/state && chown -R appuser:appuser /app

# Copy stable helpers and entrypoint before /app/server so per-commit server
# binary rebuilds only invalidate the final COPY layer.
COPY --from=builder --chown=root:root /build/sandbox-helper.amd64 /usr/local/libexec/mochy/sandbox-helper.amd64
COPY --from=builder --chown=root:root /build/sandbox-helper.arm64 /usr/local/libexec/mochy/sandbox-helper.arm64
COPY --chown=root:root scripts/docker-entrypoint.sh /app/docker-entrypoint.sh
RUN chmod 755 /app/docker-entrypoint.sh /usr/local/libexec/mochy/sandbox-helper.amd64 /usr/local/libexec/mochy/sandbox-helper.arm64
COPY --from=builder --chown=appuser:appuser /build/server /app/server

# Inside a container the server is reached across the container network, so it
# listens on :52538; cloud is the default form unless MOCHY_FORM=single is set.
ENV MOCHY_FORM=cloud \
    MOCHY_LISTEN=:52538 \
    MOCHY_STATE_DIR=/app/data/state

EXPOSE 52538

ARG VERSION=dev
LABEL org.opencontainers.image.revision="${VERSION}" \
      org.opencontainers.image.source="https://github.com/mochyai/mochy" \
      org.opencontainers.image.description="Mochy server"

ENTRYPOINT ["/app/docker-entrypoint.sh"]
CMD ["/app/server"]
