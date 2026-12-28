#!/usr/bin/env bash

set -uo pipefail

DEMOS="$(cd "$(dirname "$0")" && pwd)"
WORK="$(mktemp -d "${TMPDIR:-/tmp}/peer-pkill-scope-check.XXXXXX")"
trap 'rm -rf "$WORK"' EXIT

THIS_ID="eng_01k7m4h2000000000000000chk"
OTHER_ID="eng_01k7m4h2000000000000000oth"

spawn_decoy() {
  local id="$1" tagfile="$2" dir
  dir="$(mktemp -d "$WORK/decoy.XXXXXX")"
  printf '#!/usr/bin/env bash\nsleep 300\n' > "$dir/__ask-worker"
  chmod +x "$dir/__ask-worker"
  "$dir/__ask-worker" "$id" &
  local pid=$!
  echo "$pid" > "$tagfile"
}

spawn_decoy "$THIS_ID"  "$WORK/this.pid"
spawn_decoy "$OTHER_ID" "$WORK/other.pid"
this_pid="$(cat "$WORK/this.pid")"
other_pid="$(cat "$WORK/other.pid")"

sleep 1

if ! kill -0 "$this_pid" 2>/dev/null || ! kill -0 "$other_pid" 2>/dev/null; then
  echo "pkill-scope-check: decoy process(es) did not start; cannot test" >&2
  kill -9 "$this_pid" "$other_pid" 2>/dev/null || true
  exit 2
fi

pkill -9 -f "__ask-worker $THIS_ID" 2>/dev/null || true
sleep 1

fail=0
if kill -0 "$this_pid" 2>/dev/null; then
  echo "pkill-scope-check: FAIL — the scoped pattern did not kill the targeted decoy (pid $this_pid)" >&2
  fail=1
else
  echo "pkill-scope-check: ok — targeted decoy ($THIS_ID, pid $this_pid) was killed"
fi
if ! kill -0 "$other_pid" 2>/dev/null; then
  echo "pkill-scope-check: FAIL — the scoped pattern killed an UNRELATED decoy (pid $other_pid, id $OTHER_ID) — this is the exact cross-process-kill risk this check exists to catch" >&2
  fail=1
else
  echo "pkill-scope-check: ok — unrelated decoy ($OTHER_ID, pid $other_pid) survived"
fi

kill -9 "$this_pid" "$other_pid" 2>/dev/null || true

if [ "$fail" = 1 ]; then
  exit 1
fi
echo "pkill-scope-check: the engagement-id-scoped pkill pattern cannot reach a process outside this run."
