#!/bin/sh
# Chrome for the scripts in test/ui/ (CHROME=test/ui/chrome-docker.sh) from
# the chromedp/headless-shell image: the reference browser of the visual
# baselines, and the one CI runs first-run.mjs, a11y.mjs and visual.mjs
# with. Host network, so the DevTools port and the page server stay on
# 127.0.0.1; the image's own entrypoint (which forwards 0.0.0.0:9222) is
# skipped. CHROME_IMAGE overrides the image; --pull only pulls it.
set -eu
image=${CHROME_IMAGE:-chromedp/headless-shell:160.0.8195.45@sha256:4e0b5aa7371da0f37d5aec4287254ee074753ad220a25206332a11459ae2e0b0}
if [ "${1:-}" = --pull ]; then exec docker pull -q "$image"; fi
dir=$(printf '%s\n' "$@" | sed -n 's/^--user-data-dir=//p')
[ -n "$dir" ] || { echo "chrome-docker.sh: no --user-data-dir" >&2; exit 2; }
name=flotila-chrome-$$
trap 'docker rm -f "$name" >/dev/null 2>&1' EXIT INT TERM
docker run --rm --init --name "$name" --network host --user "$(id -u):$(id -g)" \
  -e HOME=/tmp --shm-size=512m -v "$dir:$dir" --entrypoint /headless-shell/headless-shell \
  "$image" --no-sandbox "$@" &
wait $!
