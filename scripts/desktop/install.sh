#!/bin/sh
# Installs the Mochy desktop app on macOS or Linux:
#   curl -fsSL https://raw.githubusercontent.com/mochyai/mochy/main/scripts/desktop/install.sh | sh
# It downloads the app for this machine's OS and CPU, checks it against
# SHA256SUMS, and installs it:
#   - macOS: Mochy.app in /Applications (or ~/Applications when not writable).
#     A file curl downloads carries no quarantine mark, so the ad-hoc signed
#     app opens without a Gatekeeper prompt.
#   - Linux: mochy-desktop in ${XDG_DATA_HOME:-~/.local/share}/mochy-desktop,
#     symlinked into ~/.local/bin/mochy-desktop, with its .desktop entry and
#     icon in ~/.local/share.
# --download-url (or MOCHY_DOWNLOAD_URL) is the URL or local folder holding the
# packages and SHA256SUMS; it defaults to the latest GitHub release.
# MOCHY_APPS overrides the install directory; on Linux, MOCHY_BIN overrides the
# symlink directory, MOCHY_DESKTOP_ENTRY=off skips the .desktop entry and icon,
# and MOCHY_NO_LAUNCH=1 skips launching Mochy after install.
set -eu

DEFAULT_URL=https://github.com/mochyai/mochy/releases/latest/download
APP_ID=io.github.mochyai.mochy

fail() {
	echo "mochy install: $*" >&2
	exit 1
}

fetch() { # base name dest
	case "$1" in
	http://* | https://*)
		if command -v curl >/dev/null 2>&1; then
			curl -fsSL "$1/$2" -o "$3"
		elif command -v wget >/dev/null 2>&1; then
			wget -q "$1/$2" -O "$3"
		else
			fail "need curl or wget"
		fi
		;;
	file://*)
		src="${1#file://}/$2"
		[ -f "$src" ] || fail "$src not found"
		cp "$src" "$3"
		;;
	*)
		src="$1/$2"
		[ -f "$src" ] || fail "$src not found"
		cp "$src" "$3"
		;;
	esac
}

sha256() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | cut -d ' ' -f 1
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | cut -d ' ' -f 1
	else
		fail "need sha256sum or shasum to verify the download"
	fi
}

check_linux_libs() {
	command -v ldconfig >/dev/null 2>&1 || return 0
	libs="$(ldconfig -p 2>/dev/null || true)"
	missing=""
	printf '%s\n' "$libs" | grep -q 'libgtk-4\.so\.1' || missing="$missing libgtk-4.so.1"
	printf '%s\n' "$libs" | grep -q 'libwebkitgtk-6\.0\.so\.4' || missing="$missing libwebkitgtk-6.0.so.4"
	if [ -n "$missing" ]; then
		cat >&2 <<EOF
mochy install: warning: missing runtime libraries:$missing
Mochy on Linux requires GTK4 and WebKitGTK 6.0 at runtime:
  Debian/Ubuntu: sudo apt install libgtk-4-1 libwebkitgtk-6.0-4
  Fedora:        sudo dnf install gtk4 webkitgtk6.0
  Arch:          sudo pacman -S gtk4 webkitgtk-6.0
EOF
	fi
}

install_darwin() { # tmp file
	tmp="$1"
	file="$2"
	if command -v ditto >/dev/null 2>&1; then
		ditto -x -k "$tmp/$file" "$tmp"
	elif command -v unzip >/dev/null 2>&1; then
		unzip -q "$tmp/$file" -d "$tmp"
	else
		fail "need ditto or unzip to extract $file"
	fi
	[ -d "$tmp/Mochy.app" ] || fail "$file holds no Mochy.app"
	apps="${MOCHY_APPS:-/Applications}"
	if [ -z "${MOCHY_APPS:-}" ] && [ ! -w /Applications ]; then
		apps="$HOME/Applications"
	fi
	mkdir -p "$apps"
	# Move the new app in beside the old one, then swap: a failed copy leaves
	# the installed app as it was, and a running Mochy keeps its files.
	rm -rf "$apps/.Mochy.app.new"
	mv "$tmp/Mochy.app" "$apps/.Mochy.app.new"
	rm -rf "$apps/Mochy.app"
	mv "$apps/.Mochy.app.new" "$apps/Mochy.app"
	echo "Installed $apps/Mochy.app"
	if pgrep -xq mochy-desktop; then
		echo "Mochy is running; quit it and open it again to use this version."
	elif [ -z "${MOCHY_NO_LAUNCH:-}" ]; then
		open "$apps/Mochy.app"
	fi
}

install_linux() { # tmp file
	tmp="$1"
	file="$2"
	tar -xzf "$tmp/$file" -C "$tmp"
	[ -x "$tmp/mochy-desktop/mochy-desktop" ] || fail "$file holds no mochy-desktop executable"
	data_home="${XDG_DATA_HOME:-$HOME/.local/share}"
	apps="${MOCHY_APPS:-$data_home/mochy-desktop}"
	apps="${apps%/}"
	[ -n "$apps" ] || fail "MOCHY_APPS must not be /"
	if [ -e "$apps" ] && [ ! -d "$apps" ]; then
		fail "$apps exists and is not a directory"
	fi
	mkdir -p "$apps"
	apps="$(cd "$apps" && pwd)"
	# Stage beside the target binary and rename atomically so a running
	# mochy-desktop keeps its mapped inode and no unrelated file is touched.
	cp "$tmp/mochy-desktop/mochy-desktop" "$apps/.mochy-desktop.new.$$"
	chmod 755 "$apps/.mochy-desktop.new.$$"
	mv -f "$apps/.mochy-desktop.new.$$" "$apps/mochy-desktop"
	for asset in "$APP_ID.desktop" "$APP_ID.png"; do
		if [ -f "$tmp/mochy-desktop/$asset" ]; then
			cp "$tmp/mochy-desktop/$asset" "$apps/.$asset.new.$$"
			chmod 644 "$apps/.$asset.new.$$"
			mv -f "$apps/.$asset.new.$$" "$apps/$asset"
		fi
	done

	bindir="${MOCHY_BIN:-$HOME/.local/bin}"
	mkdir -p "$bindir"
	ln -sf "$apps/mochy-desktop" "$bindir/mochy-desktop"

	if [ "${MOCHY_DESKTOP_ENTRY:-on}" != off ]; then
		icon_dir="$data_home/icons/hicolor/512x512/apps"
		app_dir="$data_home/applications"
		mkdir -p "$icon_dir" "$app_dir"
		if [ -f "$apps/$APP_ID.png" ]; then
			cp "$apps/$APP_ID.png" "$icon_dir/$APP_ID.png"
		fi
		if [ -f "$apps/$APP_ID.desktop" ]; then
			# Put the absolute binary path in Exec so graphical launchers find it
			# even when ~/.local/bin is not on the desktop session's PATH.
			awk -v bin="$apps/mochy-desktop" '
				/^Exec=/ { gsub(/\\/, "\\\\", bin); gsub(/"/, "\\\"", bin); print "Exec=\"" bin "\""; next }
				{ print }
			' "$apps/$APP_ID.desktop" >"$app_dir/$APP_ID.desktop"
		fi
	fi

	check_linux_libs
	echo "Installed $apps/mochy-desktop"
	if command -v pgrep >/dev/null 2>&1 && pgrep -x mochy-desktop >/dev/null 2>&1; then
		echo "Mochy is running; quit it and open it again to use this version."
	elif [ -z "${MOCHY_NO_LAUNCH:-}" ] && [ -n "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ]; then
		nohup "$apps/mochy-desktop" </dev/null >/dev/null 2>&1 &
	fi
}

main() {
	base="${MOCHY_DOWNLOAD_URL:-$DEFAULT_URL}"
	while [ $# -gt 0 ]; do
		case "$1" in
		--download-url) [ $# -ge 2 ] || fail "--download-url needs a URL"; base="$2"; shift 2 ;;
		*) fail "unknown option $1" ;;
		esac
	done
	base="${base%/}"

	case "$(uname -s)" in
	Darwin) os=macos; ext=zip ;;
	Linux) os=linux; ext=tar.gz ;;
	*) fail "install.sh is for macOS and Linux; on Windows use install.ps1" ;;
	esac
	case "$(uname -m)" in
	x86_64 | amd64) arch=x64 ;;
	arm64 | aarch64) arch=arm64 ;;
	*) fail "unsupported CPU $(uname -m)" ;;
	esac
	file="Mochy-Desktop-$os-$arch.$ext"

	tmp="$(mktemp -d)"
	trap 'rm -rf "$tmp"' EXIT
	fetch "$base" SHA256SUMS "$tmp/SHA256SUMS"
	want="$(awk -v f="$file" '$2 == f || $2 == "*" f { print $1 }' "$tmp/SHA256SUMS")"
	[ -n "$want" ] || fail "$file is not available in $base; for headless or terminal control use mochy-cli, or build from source"
	echo "Downloading $file from $base"
	fetch "$base" "$file" "$tmp/$file"
	[ "$(sha256 "$tmp/$file")" = "$want" ] || fail "checksum mismatch for $file"

	case "$os" in
	macos) install_darwin "$tmp" "$file" ;;
	linux) install_linux "$tmp" "$file" ;;
	esac
}

main "$@"
