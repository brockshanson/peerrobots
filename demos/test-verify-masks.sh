#!/usr/bin/env bash
set -euo pipefail

DEMOS="$(cd "$(dirname "$0")" && pwd)"
ROOT=/nonexistent-demo-root
# shellcheck source=lib/masks.sh
. "$DEMOS/lib/masks.sh"

fails=0
check() { # check <label> <maskfn> <input> <want>
  local got
  got="$(printf '%s\n' "$3" | "$2")"
  if [ "$got" = "$4" ]; then
    printf 'ok    %s\n' "$1"
  else
    printf 'FAIL  %s\n      got:  %s\n      want: %s\n' "$1" "$got" "$4"
    fails=$((fails + 1))
  fi
}

check 'mask hides a dlg_ id (ask summary line)' mask \
  'peer: delegation dlg_1cevx10489brs1r4yqa8zxvgvp engagement eng_01m96rermjgvry4npcgef4jyw8 seat=codex' \
  'peer: delegation <DELEGATION_ID> engagement <ENGAGEMENT_ID> seat=codex'
check 'mask hides every dlg_ id on a line' mask \
  'peer ask: read again with peer result dlg_1cevx10489brs1r4yqa8zxvgvp; peer ack dlg_1cevx10489brs1r4yqa8zxvgvp when done.' \
  'peer ask: read again with peer result <DELEGATION_ID>; peer ack <DELEGATION_ID> when done.'
check 'mask_frozen hides a dlg_ id' mask_frozen \
  '  "delegation_id": "dlg_1cevx10489brs1r4yqa8zxvgvp",' \
  '  "delegation_id": "<DELEGATION_ID>",'
# Positive control: the frozen fixture's ids are fixed by build-fixture.sh, part of the byte-for-byte contract.
check 'mask_frozen keeps a fixed eng_ id literal' mask_frozen \
  'peer status eng_01k7m4h0000000000000000ask' \
  'peer status eng_01k7m4h0000000000000000ask'
# A dlg_ with the wrong length is not an id peer mints; leave it visible.
check 'mask leaves a malformed dlg_ alone' mask \
  'dlg_short' 'dlg_short'

[ "$fails" -eq 0 ] || { echo "test-verify-masks.sh: $fails failure(s)" >&2; exit 1; }
echo 'ok: demo masks hide random ids and keep fixed ones'
