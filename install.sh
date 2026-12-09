#!/bin/sh
# Installs the latest cairn release: curl -fsSL https://raw.githubusercontent.com/ken8203/cairn/main/install.sh | sh
# CAIRN_INSTALL_DIR picks the directory, ~/.local/bin by default.
set -eu

repo=ken8203/cairn
dir=${CAIRN_INSTALL_DIR:-$HOME/.local/bin}

fail() {
	echo "cairn install: $*" >&2
	exit 1
}

case $(uname -s) in
Darwin) os=darwin ;;
Linux) os=linux ;;
*) fail "no build for $(uname -s); install from source: go install github.com/$repo/cmd/cairn@latest" ;;
esac
case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
*) fail "no build for $(uname -m)" ;;
esac

if command -v sha256sum >/dev/null; then
	sha256() { sha256sum "$1" | cut -d' ' -f1; }
elif command -v shasum >/dev/null; then
	sha256() { shasum -a 256 "$1" | cut -d' ' -f1; }
else
	fail "needs sha256sum or shasum to check the download"
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

archive=cairn_${os}_${arch}.tar.gz
url=https://github.com/$repo/releases/latest/download
curl -fsSL -o "$tmp/$archive" "$url/$archive" || fail "couldn't download $url/$archive"
curl -fsSL -o "$tmp/checksums.txt" "$url/checksums.txt" || fail "couldn't download checksums.txt"

want=$(awk -v f="$archive" '$2 == f { print $1 }' "$tmp/checksums.txt")
[ -n "$want" ] || fail "$archive is not in checksums.txt"
[ "$(sha256 "$tmp/$archive")" = "$want" ] || fail "$archive doesn't match its checksum"

tar -xzf "$tmp/$archive" -C "$tmp" cairn
mkdir -p "$dir"
mv "$tmp/cairn" "$dir/cairn"
echo "installed cairn $("$dir/cairn" version) in $dir"

case ":$PATH:" in
*":$dir:"*) echo "next: cairn setup" ;;
*) echo "next: add $dir to PATH in your shell profile, then run cairn setup" ;;
esac
