#!/usr/bin/env bash

set -euo pipefail

SOURCE_DEMOS="$(cd "$(dirname "$0")" && pwd)"
SOURCE_REPO="$(cd "$SOURCE_DEMOS/.." && pwd)"
ROOT="${PEER_DEMO_ROOT:-/tmp/peer-demo}"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/peer-demo-render-path.XXXXXX")"
DEMOS="$TMP/demos"

cleanup() {
  rm -rf "$TMP"
}
trap cleanup EXIT

[ -f "$ROOT/env.sh" ] || {
  echo "test-render-path.sh: no sandbox at $ROOT — run: bash demos/build-fixture.sh" >&2
  exit 2
}

cp -R "$SOURCE_DEMOS" "$DEMOS"
mkdir -p "$TMP/bin"
ln -s "$DEMOS/lib/test-vhs" "$TMP/bin/vhs"

set +e
(
  . "$ROOT/env.sh"
  "$TMP/bin/vhs" demos/install-to-first-result.tape
) >"$TMP/old-ordering" 2>&1
old_ordering_status=$?
set -e
if [ "$old_ordering_status" -ne 1 ] || ! grep -Fq 'test-vhs: ffmpeg is not on PATH' "$TMP/old-ordering"; then
  cat "$TMP/old-ordering" >&2
  echo "test-render-path.sh: old ordering did not prove its narrowed-PATH failure" >&2
  exit 1
fi
printf 'red: old ordering hides host ffmpeg from VHS\n'

PATH="$TMP/bin:$PATH" PEER_DEMO_ROOT="$ROOT" PEER_DEMO_REPO="$SOURCE_REPO" \
  bash "$DEMOS/render.sh" >"$TMP/output" 2>&1

for gif in install-to-first-result.gif peer-status-tour.gif; do
  [ -s "$DEMOS/out/$gif" ] || {
    cat "$TMP/output" >&2
    echo "test-render-path.sh: mock renderer did not write $gif" >&2
    exit 1
  }
done
grep -Fq 'PEER_DEMO_FIXTURE_TAG=' "$DEMOS/out/provenance.txt"
grep -Fq 'EXPECTED_SHA256=' "$DEMOS/out/provenance.txt"
printf 'green: render keeps host ffmpeg and ttyd on VHS PATH while tapes own the fixture PATH\n'
