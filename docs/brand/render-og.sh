#!/usr/bin/env bash
# Renders og.svg to ../public/og.png (1280x640) with headless Chrome, using the
# Geist fonts from docs/node_modules (run `npm ci` in docs/ first), so no
# system-wide font install is needed. CHROME overrides the browser binary.
set -euo pipefail
here=$(cd "$(dirname "$0")" && pwd)
fonts="$here/../node_modules/@fontsource-variable"
chrome=${CHROME:-}
if [ -z "$chrome" ]; then
	for c in "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" \
		"/Applications/Chromium.app/Contents/MacOS/Chromium" \
		google-chrome chromium chromium-browser; do
		if command -v "$c" >/dev/null 2>&1; then chrome=$c; break; fi
	done
fi
[ -n "$chrome" ] || { echo "Chrome or Chromium not found (set CHROME)" >&2; exit 1; }
[ -d "$fonts/geist" ] || { echo "run npm ci in docs/ first" >&2; exit 1; }

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cp "$fonts/geist/files/geist-latin-wght-normal.woff2" "$tmp/geist.woff2"
cp "$fonts/geist-mono/files/geist-mono-latin-wght-normal.woff2" "$tmp/geist-mono.woff2"
{
	cat <<'HTML'
<!doctype html><html><head><style>
@font-face{font-family:"Geist";src:url(geist.woff2) format("woff2");font-weight:100 900}
@font-face{font-family:"Geist Mono";src:url(geist-mono.woff2) format("woff2");font-weight:100 900}
html,body{margin:0;overflow:hidden}svg{display:block}
</style></head><body>
HTML
	grep -v '^<?xml' "$here/og.svg"
	echo '</body></html>'
} >"$tmp/og.html"
"$chrome" --headless=new --disable-gpu --hide-scrollbars --force-device-scale-factor=1 \
	--window-size=1280,640 --virtual-time-budget=3000 --user-data-dir="$tmp/profile" \
	--screenshot="$here/../public/og.png" "file://$tmp/og.html" >/dev/null 2>&1
echo "wrote docs/public/og.png"
