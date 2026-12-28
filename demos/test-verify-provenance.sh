#!/usr/bin/env bash

set -euo pipefail

SOURCE_DEMOS="$(cd "$(dirname "$0")" && pwd)"
SOURCE_REPO="$(cd "$SOURCE_DEMOS/.." && pwd)"
ROOT="${PEER_DEMO_ROOT:-/tmp/peer-demo}"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/peer-demo-provenance.XXXXXX")"
DEMOS="$TMP/demos"

cleanup() {
  rm -rf "$TMP"
}
trap cleanup EXIT

[ -f "$ROOT/env.sh" ] || {
  echo "test-verify-provenance.sh: no sandbox at $ROOT — run: bash demos/build-fixture.sh" >&2
  exit 2
}

cp -R "$SOURCE_DEMOS" "$DEMOS"
PROVENANCE="$DEMOS/out/provenance.txt"
GOLDEN="$DEMOS/expected/provenance-sentinel.txt"

# shellcheck source=lib/goldens.sh
. "$DEMOS/lib/goldens.sh"
# This is a golden the hash includes but no tape frame reads. Changing it after
# provenance is recorded keeps every narrated frame green, isolating the
# --require-fresh-gifs branch as the reason verify exits 1.
printf 'provenance control\n' > "$GOLDEN"
printf 'PEER_DEMO_FIXTURE_TAG=test-fixture\nEXPECTED_SHA256=%s\n' "$(goldens_hash "$DEMOS")" > "$PROVENANCE"
printf 'provenance drift\n' > "$GOLDEN"

set +e
PEER_DEMO_ROOT="$ROOT" PEER_DEMO_REPO="$SOURCE_REPO" bash "$DEMOS/verify.sh" >"$TMP/without-flag" 2>&1
without_flag_status=$?
PEER_DEMO_ROOT="$ROOT" PEER_DEMO_REPO="$SOURCE_REPO" bash "$DEMOS/verify.sh" --require-fresh-gifs >"$TMP/with-flag" 2>&1
with_flag_status=$?
set -e

if [ "$without_flag_status" -ne 0 ]; then
  cat "$TMP/without-flag" >&2
  echo "test-verify-provenance.sh: without flag exit=$without_flag_status, want 0" >&2
  exit 1
fi
if [ "$with_flag_status" -ne 1 ]; then
  cat "$TMP/with-flag" >&2
  echo "test-verify-provenance.sh: --require-fresh-gifs exit=$with_flag_status, want 1" >&2
  exit 1
fi
if ! grep -Fq 'WARNING: GIF provenance does not match the current goldens.' "$TMP/without-flag"; then
  cat "$TMP/without-flag" >&2
  echo "test-verify-provenance.sh: stale-golden warning missing" >&2
  exit 1
fi
if ! grep -Fq 'verify.sh: GIFs are not provenance-matched to the current goldens.' "$TMP/with-flag"; then
  cat "$TMP/with-flag" >&2
  echo "test-verify-provenance.sh: --require-fresh-gifs did not cause its failure" >&2
  exit 1
fi
grep -F 'WARNING: GIF provenance does not match the current goldens.' "$TMP/without-flag"
printf 'ok: stale present provenance warns without the flag and --require-fresh-gifs exits 1\n'
