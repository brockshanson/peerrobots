#!/usr/bin/env bash
set -euo pipefail
HERO="$(cd "$(dirname "$0")" && pwd)"
OUT="$HERO/../out"
CLI="${HYPERFRAMES_CLI:-$HERO/../../.claude/skills/hyperframes/scripts/plugin-cli.mjs}"
export HYPERFRAMES_NO_TELEMETRY=1
cd "$HERO"
mkdir -p assets
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK" "$HERO/assets/gsap.min.js"' EXIT
[ -f assets/gsap.min.js ] || curl -sfL https://cdn.jsdelivr.net/npm/gsap@3.15.0/dist/gsap.min.js -o assets/gsap.min.js
node build-lines.mjs
node "$CLI" check --json >/dev/null
for th in dark light; do
  node "$CLI" render --workers 2 --fps 50 --format png-sequence --variables "{\"theme\":\"$th\"}" --output "$WORK/$th" --quiet
  first="$(find "$WORK/$th" -name '*.png' -print -quit)"
  ffmpeg -loglevel error -y -framerate 50 -pattern_type glob -i "$(dirname "$first")/*.png" \
    -filter_complex "scale=960:-1:flags=lanczos,mpdecimate=hi=1:lo=1:frac=0,split=3[a][b][c];[c]crop=48:14:34:44,scale=960:280:flags=neighbor[d];[a][d]vstack,palettegen=max_colors=256:stats_mode=full[p];[b][p]paletteuse=dither=bayer:bayer_scale=5:diff_mode=rectangle" \
    -fps_mode vfr -loop -1 -final_delay 200 "$WORK/hero-$th.gif"
  mv "$WORK/hero-$th.gif" "$OUT/hero-$th.gif"
done
# shellcheck source=../lib/goldens.sh
. "$HERO/../lib/goldens.sh"
{ grep -v '^HERO_' "$OUT/provenance.txt"; hero_provenance "$HERO/.."; } >"$WORK/provenance.txt"
mv "$WORK/provenance.txt" "$OUT/provenance.txt"
