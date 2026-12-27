#!/bin/bash
# Cross-compiles the user-machine client, mochy, for macOS, Linux and
# Windows as mochy-cli-<os>-<arch> (.exe on Windows), with SHA256SUMS and the
# install scripts beside them: a deployment mirrors the whole folder and
# points machines.download_url at it. It publishes nothing.
# Usage: scripts/client/build.sh [version] [out-dir] [os/arch ...]
# The default targets are darwin/arm64, linux/amd64, linux/arm64 and
# windows/amd64. A relative out-dir is relative to the directory you run this
# from; the default (dist/mochy) is relative to the module root.
set -euo pipefail

VERSION="${1:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}"
VERSION="${VERSION#machine-}"
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
OUT="${2:-$ROOT/dist/mochy}"
# Resolve before changing directory, so a relative path means the caller's cwd.
[[ "$OUT" = /* ]] || OUT="$PWD/$OUT"
shift $(( $# < 2 ? $# : 2 ))
TARGETS=("$@")
[[ ${#TARGETS[@]} -gt 0 ]] || TARGETS=(darwin/arm64 linux/amd64 linux/arm64 windows/amd64)
cd "$ROOT"
mkdir -p "$OUT"

for target in "${TARGETS[@]}"; do
  os="${target%/*}"
  arch="${target#*/}"
  pkg_os="$os"
  [[ "$os" == "darwin" ]] && pkg_os=macos
  pkg_arch="$arch"
  [[ "$arch" == "amd64" ]] && pkg_arch=x64
  bin="$OUT/mochy-cli-$pkg_os-$pkg_arch"
  [[ "$os" == "windows" ]] && bin+=".exe"
  echo "building $bin ($VERSION)"
  GOWORK=off CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$bin" ./cmd/mochy
done

(
  cd "$OUT"
  shopt -s nullglob
  bins=(mochy-cli-*)
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "${bins[@]}" > SHA256SUMS
  else
    shasum -a 256 "${bins[@]}" > SHA256SUMS
  fi
)
cp scripts/client/install.sh scripts/client/install.ps1 "$OUT/"
echo "done: $OUT"
