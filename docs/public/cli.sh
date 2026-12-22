#!/bin/sh
# flotila CLI installer: the binary of the latest release (or FLOTILA_VERSION)
# for this OS and architecture, checked against the release's SHA256SUMS.
#
#   curl -fsSL https://flotila.dev/cli.sh | sh
#
# FLOTILA_VERSION=v0.23.0   a release instead of the latest one
# FLOTILA_BIN_DIR=DIR       where to put it (default /usr/local/bin; sudo is
#                           used when the directory is not writable)
set -eu

REPO=pipozzz/flotila
DIR=${FLOTILA_BIN_DIR:-/usr/local/bin}

die() { echo "flotila cli: $*" >&2; exit 1; }

case $(uname -s) in
Linux) os=linux ;;
Darwin) os=darwin ;;
*) die "unsupported OS: $(uname -s) (Linux or macOS)" ;;
esac
case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
aarch64 | arm64) arch=arm64 ;;
*) die "unsupported architecture: $(uname -m) (amd64 or arm64)" ;;
esac
command -v curl >/dev/null || die "curl is needed"
command -v tar >/dev/null || die "tar is needed"

v=${FLOTILA_VERSION:-}
if [ -z "$v" ]; then
	# /releases/latest redirects to /releases/tag/v<version>.
	v=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest") ||
		die "cannot reach github.com"
	v=${v##*/}
fi
case $v in v*) ;; *) v=v$v ;; esac
case $v in v[0-9]*) ;; *) die "no release found ($v)" ;; esac

file="flotila_${v#v}_${os}_${arch}.tar.gz"
url="https://github.com/$REPO/releases/download/$v"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

echo "Downloading flotila $v ($os/$arch)"
curl -fsSL -o "$tmp/$file" "$url/$file" || die "cannot download $url/$file"
curl -fsSL -o "$tmp/SHA256SUMS" "$url/SHA256SUMS" || die "cannot download $url/SHA256SUMS"
want=$(awk -v f="$file" '$2 == f || $2 == "*" f { print $1 }' "$tmp/SHA256SUMS")
[ -n "$want" ] || die "$file is not listed in SHA256SUMS"
if command -v sha256sum >/dev/null; then
	got=$(sha256sum "$tmp/$file" | awk '{ print $1 }')
else
	got=$(shasum -a 256 "$tmp/$file" | awk '{ print $1 }')
fi
[ "$got" = "$want" ] || die "checksum mismatch for $file"
tar -xzf "$tmp/$file" -C "$tmp" flotila

if [ -d "$DIR" ] && [ -w "$DIR" ]; then
	install -m 0755 "$tmp/flotila" "$DIR/flotila"
elif [ ! -e "$DIR" ] && mkdir -p "$DIR" 2>/dev/null; then
	install -m 0755 "$tmp/flotila" "$DIR/flotila"
else
	echo "Installing into $DIR with sudo"
	sudo install -d -m 0755 "$DIR"
	sudo install -m 0755 "$tmp/flotila" "$DIR/flotila"
fi
echo "Installed $DIR/flotila ($v). Next: flotila login https://<your admin domain>"
