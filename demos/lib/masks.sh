#!/usr/bin/env bash
# eng_/dlg_ ids are random per run except the frozen fixture's eng_ (fixed by build-fixture.sh); mask() hides both, mask_frozen only dlg_.

mask_env() {
  sed -E \
    -e 's/^peer v[^ ]+ \(([0-9a-f]{7,40}|unknown), (clean|dirty)\) [^ ]+\/[^ ]+ go[0-9][^ ]*$/peer <VERSION> (<COMMIT>, \2) <PLATFORM> <GOVERSION>/' \
    -e 's/^v[0-9]+\.[0-9]+\.[0-9]+[^ ]*$/<VERSION>/' \
    -e 's/^(platform[[:space:]]+)[^ \/]+\/[^ ]+/\1<PLATFORM>/' \
    -e 's/^(peer(-setup)?[[:space:]]+present[[:space:]]+)v?[0-9][^ ]*/\1<VERSION>/' \
    -e 's/^(go[[:space:]]+present[[:space:]]+)[0-9][^ ]*/\1<GOVERSION>/'
}

mask_root() {
  local input
  input="$(cat)"
  printf '%s\n' "${input//"$ROOT"/<ROOT>}"
}

mask() {
  mask_root | sed -E \
    -e 's/^(checked_at:[[:space:]]*).*/\1<WALL>/' \
    -e 's/^(elapsed:[[:space:]]*).*/\1<ELAPSED>/' \
    -e 's/^(event_silence:[[:space:]]*).*/\1<ELAPSED>/' \
    -e 's/^([0-9abcdefghjkmnpqrstvwxyz]{6})([[:space:]]+recent[[:space:]])/<ENGAGEMENT>\2/' \
    -e 's/"checked_at":"[^"]*"/"checked_at":"<WALL>"/g' \
    -e 's/eng_[0-9abcdefghjkmnpqrstvwxyz]{26}/<ENGAGEMENT_ID>/g' \
    -e 's/dlg_[0-9abcdefghjkmnpqrstvwxyz]{26}/<DELEGATION_ID>/g' \
  | mask_env
}

# arrival-04 alone prints a fresh `peer status`, with no CLI seam to freeze its id/timestamp/version; keep this mask local so other arrival frames stay byte-for-byte.
mask_arrival_status() {
  mask | sed -E \
    -e 's/20[0-9]{2}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]+)?Z/<WALL>/g' \
    -e 's/^(status_version:[[:space:]]*).*/\1<STATUS_VERSION>/'
}

mask_frozen() {
  mask_root | sed -E \
    -e 's/^(checked_at:[[:space:]]*).*/\1<WALL>/' \
    -e 's/^(elapsed:[[:space:]]*).*/\1<ELAPSED>/' \
    -e 's/^(event_silence:[[:space:]]*).*/\1<ELAPSED>/' \
    -e 's/"checked_at": "[^"]*"/"checked_at": "<WALL>"/g' \
    -e 's/"elapsed_seconds": [0-9]+/"elapsed_seconds": <ELAPSED>/g' \
    -e 's/"event_silence_seconds": [0-9]+/"event_silence_seconds": <ELAPSED>/g' \
    -e 's/"seconds_since_last_event": [0-9]+/"seconds_since_last_event": <ELAPSED>/g' \
    -e 's/dlg_[0-9abcdefghjkmnpqrstvwxyz]{26}/<DELEGATION_ID>/g' \
  | mask_env
}
