#!/usr/bin/env bash
set -euo pipefail

SOURCE_DEMOS="$(cd "$(dirname "$0")" && pwd)"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/peer-gif-provenance.XXXXXX")"
trap 'rm -rf "$TMP"' EXIT

# shellcheck source=lib/goldens.sh
. "$SOURCE_DEMOS/lib/goldens.sh"
# shellcheck source=lib/provenance.sh
. "$SOURCE_DEMOS/lib/provenance.sh"

DEMOS="$TMP/demos"
mkdir -p "$DEMOS/expected" "$DEMOS/out"
printf 'frame\n' > "$DEMOS/expected/arrival-00.txt"
printf 'gif-a' > "$DEMOS/out/install-to-first-result.gif"
printf 'gif-b' > "$DEMOS/out/peer-status-tour.gif"

write_provenance() { # write_provenance <tag-line-or-empty>
  {
    [ -z "$1" ] || printf '%s\n' "$1"
    printf 'EXPECTED_SHA256=%s\n' "$(goldens_hash "$DEMOS")"
    printf 'GIF_SHA256_install-to-first-result.gif=%s\n' "$(sha256_file "$DEMOS/out/install-to-first-result.gif")"
    printf 'GIF_SHA256_peer-status-tour.gif=%s\n' "$(sha256_file "$DEMOS/out/peer-status-tour.gif")"
  } > "$DEMOS/out/provenance.txt"
}

fails=0
expect() { # expect <label> <want-status> <stderr-substring-or-empty>
  local status=0
  gifs_match_goldens >"$TMP/out" 2>"$TMP/err" || status=$?
  if [ "$status" -ne "$2" ]; then
    printf 'FAIL  %s: status=%s want %s\n' "$1" "$status" "$2"; cat "$TMP/err"; fails=$((fails + 1)); return
  fi
  if [ -n "$3" ] && ! grep -Fq "$3" "$TMP/err"; then
    printf 'FAIL  %s: stderr lacks %q\n' "$1" "$3"; cat "$TMP/err"; fails=$((fails + 1)); return
  fi
  printf 'ok    %s\n' "$1"
}

want_tag=v0.37.0
write_provenance 'PEER_DEMO_FIXTURE_TAG=v0.37.0'
expect 'matching tag, goldens and GIFs are fresh (positive control)' 0 ''

write_provenance 'PEER_DEMO_FIXTURE_TAG=v0.36.2'
expect 'a GIF rendered from an earlier release is stale' 1 'recorded fixture_tag=v0.36.2 release=v0.37.0'

write_provenance ''
expect 'provenance without a tag is stale' 1 'recorded fixture_tag=<missing>'

want_tag=unknown
write_provenance 'PEER_DEMO_FIXTURE_TAG=v0.37.0'
expect 'no release tag to compare against is not fresh' 1 'no release tag'

want_tag=v0.37.0
write_provenance 'PEER_DEMO_FIXTURE_TAG=v0.37.0'
printf 'changed\n' > "$DEMOS/expected/arrival-00.txt"
expect 'changed goldens are still caught alongside a matching tag' 1 'does not match the current goldens'

status=0
PEER_DEMO_ROOT="$TMP/no-fixture" bash "$SOURCE_DEMOS/verify.sh" --update --require-fresh-gifs >"$TMP/out" 2>"$TMP/err" || status=$?
if [ "$status" -eq 2 ] && grep -Fq 'cannot be combined' "$TMP/err"; then
  printf 'ok    --update --require-fresh-gifs is refused\n'
else
  printf 'FAIL  --update --require-fresh-gifs: status=%s\n' "$status"; cat "$TMP/err"; fails=$((fails + 1))
fi

[ "$fails" -eq 0 ] || { echo "test-gif-provenance.sh: $fails failure(s)" >&2; exit 1; }
echo 'ok: GIF provenance must match goldens, GIFs and the release tag'
