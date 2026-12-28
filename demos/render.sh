#!/usr/bin/env bash

set -euo pipefail

DEMOS="$(cd "$(dirname "$0")" && pwd)"
REPO="$(cd "$DEMOS/.." && pwd)"
ROOT="${PEER_DEMO_ROOT:-/tmp/peer-demo}"
OUT="$DEMOS/out"
HOST_VHS="$(command -v vhs || true)"

[ -n "$HOST_VHS" ] || {
  echo "render.sh: vhs is not on PATH" >&2
  exit 1
}

[ -f "$ROOT/env.sh" ] || {
  echo "render.sh: no sandbox at $ROOT — run: bash demos/build-fixture.sh" >&2
  exit 1
}
# Read only the fixture identity. env.sh deliberately narrows PATH for the
# commands *inside* each tape; importing it here would hide host vhs, ffmpeg,
# and ttyd before VHS starts.
# shellcheck disable=SC1090
TAG="$( . "$ROOT/env.sh"; printf %s "$PEER_DEMO_FIXTURE_TAG" )"
export PEER_DEMO_ROOT="$ROOT"
# shellcheck source=lib/goldens.sh
. "$DEMOS/lib/goldens.sh"

bash "$DEMOS/verify.sh"
mkdir -p "$OUT"
for tape in install-to-first-result.tape peer-status-tour.tape; do
  ( cd "$REPO" && "$HOST_VHS" "demos/$tape" )
done
rm -f "$OUT/cockpit-tour.gif"

hash="$(goldens_hash "$DEMOS")"
tmp="$OUT/provenance.txt.tmp.$$"
trap 'rm -f "$tmp"' EXIT
{
  printf 'PEER_DEMO_FIXTURE_TAG=%s\n' "$TAG"
  printf 'EXPECTED_SHA256=%s\n' "$hash"
  for gif in install-to-first-result.gif peer-status-tour.gif; do
    printf 'GIF_SHA256_%s=%s\n' "$gif" "$(sha256_file "$OUT/$gif")"
  done
  [ -f "$OUT/provenance.txt" ] && grep '^HERO_' "$OUT/provenance.txt" || true
} > "$tmp"
mv "$tmp" "$OUT/provenance.txt"
trap - EXIT
printf 'render.sh: wrote %s (fixture=%s goldens=%s)\n' "$OUT/provenance.txt" "$TAG" "$hash"
