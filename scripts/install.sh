#!/bin/sh
# Installs rexy on macOS and Linux, or replaces an older one:
#
#   curl -fsSL https://github.com/AwaludinAR/Rexy/releases/latest/download/install.sh | sh
#
# REXY_VERSION picks a version other than the latest, such as 0.3.0.
# REXY_INSTALL_DIR picks the directory. The default is /usr/local/bin for root
# and ~/.local/bin for everyone else.

set -eu

releases=https://github.com/AwaludinAR/Rexy/releases

fail() {
	echo "rexy: $*" >&2
	exit 1
}

has() {
	command -v "$1" >/dev/null 2>&1
}

download() {
	if has curl; then
		curl -fsSL --proto '=https' --retry 3 -o "$2" "$1"
	elif has wget; then
		wget -q -O "$2" "$1"
	else
		fail "curl or wget is needed"
	fi || fail "can't download $1"
}

sha256() {
	if has sha256sum; then
		sha256sum "$1"
	elif has shasum; then
		shasum -a 256 "$1"
	else
		fail "sha256sum or shasum is needed to check the download"
	fi | cut -d ' ' -f 1
}

# A function runs only after all of it has arrived, so a broken connection can't
# run half of this.
main() {
	case $(uname -s) in
	Darwin) os=darwin ;;
	Linux) os=linux ;;
	*) fail "this script supports macOS and Linux; see $releases for other systems" ;;
	esac
	case $(uname -m) in
	x86_64 | amd64) arch=amd64 ;;
	arm64 | aarch64) arch=arm64 ;;
	*) fail "there is no build for $(uname -m)" ;;
	esac

	if [ -n "${REXY_INSTALL_DIR:-}" ]; then
		dir=$REXY_INSTALL_DIR
	elif [ "$(id -u)" -eq 0 ]; then
		dir=/usr/local/bin
	else
		dir=$HOME/.local/bin
	fi

	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT
	trap 'exit 1' HUP INT TERM

	if [ -n "${REXY_VERSION:-}" ]; then
		download "$releases/download/v${REXY_VERSION#v}/checksums.txt" "$tmp/checksums.txt"
	else
		download "$releases/latest/download/checksums.txt" "$tmp/checksums.txt"
	fi
	line=$(grep "  rexy_[0-9.]*_${os}_${arch}\.tar\.gz\$" "$tmp/checksums.txt") ||
		fail "this release has no build for $os/$arch"
	want=${line%% *}
	archive=${line##* }
	version=${archive#rexy_}
	version=${version%%_*}

	echo "downloading rexy $version for $os/$arch"
	download "$releases/download/v$version/$archive" "$tmp/$archive"
	[ "$(sha256 "$tmp/$archive")" = "$want" ] || fail "the download does not match its checksum; try again"
	tar -xzf "$tmp/$archive" -C "$tmp" rexy

	mkdir -p "$dir" 2>/dev/null && [ -w "$dir" ] ||
		fail "can't write to $dir; run this as root or set REXY_INSTALL_DIR"
	# Renaming works even while an older rexy is running.
	cp "$tmp/rexy" "$dir/.rexy.new"
	chmod 755 "$dir/.rexy.new"
	mv -f "$dir/.rexy.new" "$dir/rexy"
	echo "installed $dir/rexy"

	found=$(command -v rexy || true)
	case :$PATH: in
	*":$dir:"*)
		if [ -n "$found" ] && [ "$found" != "$dir/rexy" ]; then
			echo "note: your shell finds $found first; remove it to use this one"
		fi
		;;
	*)
		echo "add it to your PATH, for example in ~/.profile or ~/.zshrc:"
		echo "  export PATH=\"$dir:\$PATH\""
		;;
	esac
	echo "next: rexy provider add"
}

main
