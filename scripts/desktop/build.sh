#!/bin/bash
# Builds the desktop app: the frontend into cmd/desktop/frontend for
# go:embed, then the desktop binary for each target on Wails' official backend
# (native cgo on macOS and Linux; CGO_ENABLED=0 on Windows — never -tags=purego,
# so hardware crypto assembly stays enabled). A darwin target
# becomes Mochy-<arch>.app, ad-hoc signed (codesign is on macOS only), and
# Mochy-Desktop-macos-<pkg_arch>.zip holding it as Mochy.app for install.sh; a
# windows target embeds its PE icon/manifest resources into a GUI-subsystem
# Mochy.exe packaged as Mochy-Desktop-windows-<pkg_arch>.zip for install.ps1; a
# linux target becomes Mochy-Desktop-linux-<pkg_arch>.tar.gz with a .desktop
# entry and icon. The out-dir also gets SHA256SUMS of the packages and
# install-desktop.sh / install-desktop.ps1 for local folder installs; a release
# publishes the 6 desktop packages merged with the 4 mochy-cli binaries and
# combined SHA256SUMS (.github/workflows/release.yml). Nothing is notarized or
# Authenticode-signed.
# Usage: scripts/desktop/build.sh [version] [out-dir] [os/arch ...]
# Without explicit targets, builds the native host target (or darwin/arm64,
# darwin/amd64, windows/amd64, windows/arm64 on macOS). out-dir defaults to
# dist/desktop under the module root.
set -euo pipefail

VERSION="${1:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}"
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
OUT="${2:-$ROOT/dist/desktop}"
[[ "$OUT" = /* ]] || OUT="$PWD/$OUT"
shift $(( $# < 2 ? $# : 2 ))
HOST_OS="$(go env GOOS)"
HOST_ARCH="$(go env GOARCH)"
TARGETS=("$@")
if [[ ${#TARGETS[@]} -eq 0 ]]; then
  case "$HOST_OS" in
  darwin) TARGETS=(darwin/arm64 darwin/amd64 windows/amd64 windows/arm64) ;;
  linux)  TARGETS=("linux/$HOST_ARCH") ;;
  windows) TARGETS=(windows/amd64 windows/arm64) ;;
  *) TARGETS=("$HOST_OS/$HOST_ARCH") ;;
  esac
fi
BUNDLE_ID="${BUNDLE_ID:-io.github.mochyai.mochy}"
LINUX_APP_ID=io.github.mochyai.mochy
GO_WINRES="${GO_WINRES:-github.com/tc-hib/go-winres@v0.3.3}"
cd "$ROOT"
mkdir -p "$OUT"

cleanup() {
  rm -f "$ROOT"/cmd/desktop/rsrc_windows_*.syso
}
trap cleanup EXIT

echo "building the frontend"
# The desktop app serves the page itself: same origin, its launch cookie, no sign-in.
# Every VITE_* the page reads is pinned here, above anything web/.env* or the shell sets.
(cd web && bun install --frozen-lockfile &&
  VITE_API_BASE_URL= VITE_ENABLE_DEV_ROUTES=false \
    VITE_ENABLE_CLIENT_EXECUTOR=false VITE_ALLOW_UNAUTHENTICATED_CLIENT_EXECUTOR=false \
    VITE_COMMIT_HASH="$(git rev-parse HEAD 2>/dev/null || echo dev)" bun run build)
EMBED=cmd/desktop/frontend
find "$EMBED" -mindepth 1 ! -name .gitkeep -exec rm -rf {} +
cp -R web/dist/. "$EMBED/"
ICON="$EMBED/icon-512.png"

for target in "${TARGETS[@]}"; do
  os="${target%/*}"
  arch="${target#*/}"
  pkg_arch="$arch"
  [[ "$arch" == "amd64" ]] && pkg_arch=x64
  bin="$OUT/mochy-desktop-$os-$arch"
  ldflags="-s -w -X main.version=$VERSION"
  if [[ "$os" == "windows" ]]; then
    GOWORK=off GOFLAGS= GOOS= GOARCH= \
      go run "$GO_WINRES" make --in scripts/desktop/winres.json --arch "$arch" --out cmd/desktop/rsrc
    bin="$bin.exe"
    ldflags="-s -w -H=windowsgui -X main.version=$VERSION"
  fi
  if [[ -n "${MOCHY_DEFAULT_WEB_URL:-}" ]]; then
    ldflags="$ldflags -X main.defaultWebURL=${MOCHY_DEFAULT_WEB_URL}"
  fi
  echo "building $bin ($VERSION)"
  case "$os" in
  darwin)
    if [[ "$HOST_OS" != "darwin" ]]; then
      echo "darwin targets require a macOS host (CGO_ENABLED=1)" >&2
      exit 1
    fi
    cgo_arch="$arch"
    [[ "$arch" == "amd64" ]] && cgo_arch=x86_64
    GOWORK=off CGO_ENABLED=1 GOOS=darwin GOARCH="$arch" \
      CGO_CFLAGS="-arch $cgo_arch ${CGO_CFLAGS:-}" \
      CGO_LDFLAGS="-arch $cgo_arch ${CGO_LDFLAGS:-}" \
      go build -trimpath -ldflags "$ldflags" -o "$bin" ./cmd/desktop
    ;;
  linux)
    if [[ "$HOST_OS" != "linux" || "$HOST_ARCH" != "$arch" ]]; then
      echo "linux/$arch requires a native linux/$arch host with libgtk-4-dev and libwebkitgtk-6.0-dev (CGO_ENABLED=1)" >&2
      exit 1
    fi
    GOWORK=off CGO_ENABLED=1 GOOS=linux GOARCH="$arch" \
      go build -trimpath -ldflags "$ldflags" -o "$bin" ./cmd/desktop
    ;;
  windows)
    GOWORK=off CGO_ENABLED=0 GOOS=windows GOARCH="$arch" \
      go build -trimpath -ldflags "$ldflags" -o "$bin" ./cmd/desktop
    ;;
  *)
    echo "$os: no desktop package yet (cmd/desktop builds for darwin, linux and windows)" >&2
    exit 1
    ;;
  esac
  case "$os" in
  darwin)
    app="$OUT/Mochy-$arch.app"
    rm -rf "$app"
    mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"
    mv "$bin" "$app/Contents/MacOS/mochy-desktop"
    plist_version="${VERSION#v}"
    plist_version="${plist_version//\//-}"
    sed -e "s|@VERSION@|$plist_version|g" -e "s|@BUNDLE_ID@|$BUNDLE_ID|g" \
      scripts/desktop/Info.plist > "$app/Contents/Info.plist"
    if command -v iconutil >/dev/null; then
      set_dir="$(mktemp -d)/Mochy.iconset"
      mkdir -p "$set_dir"
      for size in 16 32 128 256 512; do
        sips -z $size $size "$ICON" --out "$set_dir/icon_${size}x${size}.png" >/dev/null
        sips -z $((size * 2)) $((size * 2)) "$ICON" --out "$set_dir/icon_${size}x${size}@2x.png" >/dev/null
      done
      iconutil -c icns "$set_dir" -o "$app/Contents/Resources/Mochy.icns"
      rm -rf "$(dirname "$set_dir")"
    fi
    if command -v codesign >/dev/null; then
      codesign --force --deep --sign - "$app"
    fi
    stage="$(mktemp -d)"
    cp -R "$app" "$stage/Mochy.app"
    zip_out="$OUT/Mochy-Desktop-macos-$pkg_arch.zip"
    rm -f "$zip_out"
    if command -v ditto >/dev/null 2>&1; then
      COPYFILE_DISABLE=1 ditto -c -k --keepParent "$stage/Mochy.app" "$zip_out"
    else
      (cd "$stage" && zip -qry "$zip_out" Mochy.app)
    fi
    rm -rf "$stage"
    ;;
  windows)
    stage="$(mktemp -d)"
    mv "$bin" "$stage/Mochy.exe"
    rm -f "$OUT/Mochy-Desktop-windows-$pkg_arch.zip"
    (cd "$stage" && zip -q "$OUT/Mochy-Desktop-windows-$pkg_arch.zip" Mochy.exe)
    rm -rf "$stage"
    ;;
  linux)
    stage="$(mktemp -d)/mochy-desktop"
    mkdir -p "$stage"
    mv "$bin" "$stage/mochy-desktop"
    cp scripts/desktop/mochy.desktop "$stage/$LINUX_APP_ID.desktop"
    cp "$ICON" "$stage/$LINUX_APP_ID.png"
    COPYFILE_DISABLE=1 tar --format=ustar -C "$(dirname "$stage")" -czf "$OUT/Mochy-Desktop-linux-$pkg_arch.tar.gz" mochy-desktop
    rm -rf "$(dirname "$stage")"
    ;;
  *)
    echo "$os: no desktop package yet (cmd/desktop builds for darwin, linux and windows)" >&2
    exit 1
    ;;
  esac
done
cp scripts/desktop/install.sh "$OUT/install-desktop.sh"
cp scripts/desktop/install.ps1 "$OUT/install-desktop.ps1"
(
  cd "$OUT"
  shopt -s nullglob
  pkgs=(Mochy-Desktop-*.zip Mochy-Desktop-*.tar.gz)
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "${pkgs[@]}" > SHA256SUMS
  else
    shasum -a 256 "${pkgs[@]}" > SHA256SUMS
  fi
)
echo "done: $OUT"
