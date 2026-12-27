#!/bin/sh
# Installs mochy, then connects this computer to a server.
#   curl -fsSL <download-url>/install.sh | sh -s -- --server https://your-server --download-url <download-url>
# Copy the exact command from your server's Settings → Devices.
# --download-url is the folder holding this script, the binaries and
# SHA256SUMS. MOCHY_BIN overrides the install directory
# (default ~/.local/bin).
set -eu

fail() {
	echo "mochy install: $*" >&2
	exit 1
}

fetch() { # url dest
	case "$1" in
	http://* | https://*)
		if command -v curl >/dev/null 2>&1; then
			curl -fsSL "$1" -o "$2"
		elif command -v wget >/dev/null 2>&1; then
			wget -q "$1" -O "$2"
		else
			fail "need curl or wget"
		fi
		;;
	file://*)
		src="${1#file://}"
		[ -f "$src" ] || fail "$src not found"
		cp "$src" "$2"
		;;
	*)
		[ -f "$1" ] || fail "$1 not found"
		cp "$1" "$2"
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

# add_to_path makes $1 reachable from new shells by appending one line to the
# shell's startup file, once.
add_to_path() {
	case ":$PATH:" in *":$1:"*) return ;; esac
	case "$(basename "${SHELL:-sh}")" in
	zsh) rc="$HOME/.zshrc" ;;
	bash) if [ "$(uname -s)" = Darwin ]; then rc="$HOME/.bash_profile"; else rc="$HOME/.bashrc"; fi ;;
	fish)
		echo "Add $1 to PATH: fish_add_path $1"
		return
		;;
	*) rc="$HOME/.profile" ;;
	esac
	line="export PATH=\"$1:\$PATH\""
	if ! grep -qsF "$line" "$rc"; then
		printf '\n# mochy\n%s\n' "$line" >>"$rc"
		echo "Added $1 to PATH in $rc (new terminals pick it up)"
	fi
}

main() {
	server=''
	base=
	while [ $# -gt 0 ]; do
		case "$1" in
		--server) [ $# -ge 2 ] || fail "--server needs a URL"; server="$2"; shift 2 ;;
		--download-url) [ $# -ge 2 ] || fail "--download-url needs a URL"; base="${2%/}"; shift 2 ;;
		*) fail "unknown option $1" ;;
		esac
	done
	[ -n "$base" ] || fail "--download-url is required; copy the command from Settings → Devices"

	case "$(uname -s)" in
	Darwin) os=macos ;;
	Linux) os=linux ;;
	*) fail "unsupported system $(uname -s); on Windows use the PowerShell command from Settings → Devices" ;;
	esac
	case "$(uname -m)" in
	x86_64 | amd64) arch=x64 ;;
	arm64 | aarch64) arch=arm64 ;;
	*) fail "unsupported CPU $(uname -m)" ;;
	esac
	file="mochy-cli-$os-$arch"
	bindir="${MOCHY_BIN:-$HOME/.local/bin}"

	tmp="$(mktemp -d)"
	trap 'rm -rf "$tmp"' EXIT
	fetch "$base/SHA256SUMS" "$tmp/SHA256SUMS"
	want="$(awk -v f="$file" '$2 == f || $2 == "*" f { print $1 }' "$tmp/SHA256SUMS")"
	[ -n "$want" ] || fail "$file is not available in $base"
	echo "Downloading $file from $base"
	fetch "$base/$file" "$tmp/$file"
	[ "$(sha256 "$tmp/$file")" = "$want" ] || fail "checksum mismatch for $file"

	mkdir -p "$bindir"
	# Copy next to the target, then rename: a running copy keeps its old file.
	cp "$tmp/$file" "$bindir/.mochy.new"
	chmod 755 "$bindir/.mochy.new"
	mv -f "$bindir/.mochy.new" "$bindir/mochy"
	echo "Installed $bindir/mochy"
	# The client was called eino-machine; drop the old binary so only one remains.
	rm -f "$bindir/eino-machine"
	add_to_path "$bindir"

	set -- "$bindir/mochy"
	[ -z "$server" ] || set -- "$@" --server "$server"
	# Piped into sh, stdin is this script: give the client the terminal.
	if (: </dev/tty) 2>/dev/null; then
		exec "$@" </dev/tty
	fi
	echo "Run: $*"
}

main "$@"
