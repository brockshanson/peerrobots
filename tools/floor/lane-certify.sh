#!/usr/bin/env bash

set -uo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" >/dev/null 2>&1 && pwd -P)"
CALLER_ROOT="$(git rev-parse --show-toplevel 2>/dev/null)" || {
  echo "lane-certify: must run inside the candidate repository" >&2
  exit 2
}
CALLER_TMPDIR="${TMPDIR:-/tmp}"
if ! python3 -I "$SCRIPT_DIR/lane_certify_sweep.py" --tmpdir "$CALLER_TMPDIR" --repo-root "$CALLER_ROOT"; then
  echo "lane-certify: stale temporary-directory sweep failed" >&2
  exit 1
fi

usage() {
  printf '%s\n' 'usage: tools/floor/lane-certify.sh <candidate-ref> <base-ref> [--overrides operator-overrides.json] [--out receipt.json] [--mutants-only]'
}

fail_usage() {
  printf 'lane-certify: %s\n' "$*" >&2
  usage >&2
  exit 2
}

[ "$#" -ge 2 ] || fail_usage "candidate and base refs are required"
CANDIDATE_REF="$1"
BASE_REF="$2"
shift 2
OUT_PATH=""
OVERRIDES_PATH=""
MUTANTS_ONLY=0
while [ "$#" -gt 0 ]; do
  case "$1" in
    --out)
      [ "$#" -ge 2 ] || fail_usage "--out requires a path"
      OUT_PATH="$2"
      shift 2
      ;;
    --out=*) OUT_PATH="${1#--out=}"; shift ;;
    --overrides)
      [ "$#" -ge 2 ] || fail_usage "--overrides requires a path outside the candidate tree"
      OVERRIDES_PATH="$2"
      shift 2
      ;;
    --overrides=*) OVERRIDES_PATH="${1#--overrides=}"; shift ;;
    --mutants-only) MUTANTS_ONLY=1; shift ;;
    -h|--help) usage; exit 0 ;;
    *) fail_usage "unknown argument: $1" ;;
  esac
done

CANDIDATE_SHA="$(git -C "$CALLER_ROOT" rev-parse --verify "${CANDIDATE_REF}^{commit}" 2>/dev/null)" || fail_usage "candidate ref does not resolve to a commit: $CANDIDATE_REF"
BASE_SHA="$(git -C "$CALLER_ROOT" rev-parse --verify "${BASE_REF}^{commit}" 2>/dev/null)" || fail_usage "base ref does not resolve to a commit: $BASE_REF"

if [ -n "$OVERRIDES_PATH" ]; then
  OVERRIDES_PATH="$(python3 -c 'import os, sys; print(os.path.realpath(sys.argv[1]))' "$OVERRIDES_PATH")" || fail_usage "cannot resolve --overrides path"
fi

if [ -n "$OUT_PATH" ]; then
  case "$OUT_PATH" in
    /*) ;;
    *) OUT_PATH="$CALLER_ROOT/$OUT_PATH" ;;
  esac
fi

STARTED="$(date +%s)"
SCRATCH_BASE="$CALLER_TMPDIR"
if [ -n "${FLOOR_SHORT_TMP_BASE:-}" ]; then
  SCRATCH_BASE="$FLOOR_SHORT_TMP_BASE"
elif [ "$(uname -s)" = "Darwin" ] && [ "${#CALLER_TMPDIR}" -gt 32 ]; then
  SCRATCH_BASE="/tmp"
fi
if [ "$SCRATCH_BASE" != "$CALLER_TMPDIR" ] && ! python3 -I "$SCRIPT_DIR/lane_certify_sweep.py" --tmpdir "$SCRATCH_BASE" --repo-root "$CALLER_ROOT"; then
  echo "lane-certify: stale temporary-directory sweep of $SCRATCH_BASE failed" >&2
  exit 1
fi
if ! SCRATCH="$(mktemp -d "$SCRATCH_BASE/peer-lane-certify.XXXXXX" 2>/dev/null)"; then
  if [ "$SCRATCH_BASE" != "$CALLER_TMPDIR" ]; then
    echo "lane-certify: warning: $SCRATCH_BASE is not writable; using TMPDIR=$CALLER_TMPDIR (long socket paths possible)" >&2
    SCRATCH_BASE="$CALLER_TMPDIR"
  fi
  SCRATCH="$(mktemp -d "$SCRATCH_BASE/peer-lane-certify.XXXXXX")"
fi
[ -n "$SCRATCH" ] || {
  echo "lane-certify: could not create scratch directory under $SCRATCH_BASE" >&2
  exit 1
}
mkdir -p "$SCRATCH/tmp" || {
  echo "lane-certify: could not create scratch temporary directory" >&2
  rm -rf "$SCRATCH"
  exit 1
}
export TMPDIR="$SCRATCH/tmp"
export GOTMPDIR="$SCRATCH/tmp"
if [ -z "${GOCACHE:-}" ]; then
  export GOCACHE="$SCRATCH/gocache"
fi
CHECKOUT="$SCRATCH/candidate"
PHASES="$SCRATCH/phases.tsv"
GO_OUTPUT="$SCRATCH/go-test.log"
JEST_JSON="$SCRATCH/jest.json"
ANCHORS_JSON="$SCRATCH/mutation-anchors.json"
ENGINE_JSON="$SCRATCH/mutation-engine.json"
PROTECTION_JSON="$SCRATCH/protection.json"
PROTECTED_RUNS_JSON="$SCRATCH/protected-test-runs.json"
ASSERTIONS_JSON="$SCRATCH/assertions.json"

ACTIVE_CHILD_PID=""
CLEANUP_STARTED=0
SPAWN_IN_PROGRESS=0
PENDING_SIGNAL_STATUS=""
SIGNAL_EXIT_STARTED=0

terminate_active_child() {
  local pid="$ACTIVE_CHILD_PID"
  ACTIVE_CHILD_PID=""
  [ -n "$pid" ] || return 0
  kill -TERM -- "-$pid" 2>/dev/null || kill -TERM "$pid" 2>/dev/null || true
  local deadline=$((SECONDS + 5))
  while kill -0 -- "-$pid" 2>/dev/null; do
    if [ "$SECONDS" -ge "$deadline" ]; then
      kill -KILL -- "-$pid" 2>/dev/null || kill -KILL "$pid" 2>/dev/null || true
      break
    fi
    sleep 0.05
  done
  wait "$pid" 2>/dev/null || true
}

cleanup() {
  [ "$CLEANUP_STARTED" -eq 0 ] || return 0
  CLEANUP_STARTED=1
  trap '' HUP INT TERM
  terminate_active_child
  git -C "$CALLER_ROOT" worktree remove --force "$CHECKOUT" >/dev/null 2>&1 || true
  rm -rf "$SCRATCH"
  git -C "$CALLER_ROOT" worktree prune --expire now >/dev/null 2>&1 || true
}

on_exit() {
  local status="$1"
  trap - EXIT
  cleanup
  exit "$status"
}

on_signal() {
  local status="$1"
  [ "$CLEANUP_STARTED" -eq 0 ] || return 0
  [ "$SIGNAL_EXIT_STARTED" -eq 0 ] || return 0
  if [ "$SPAWN_IN_PROGRESS" -eq 1 ]; then
    PENDING_SIGNAL_STATUS="$status"
    return 0
  fi
  SIGNAL_EXIT_STARTED=1
  exit "$status"
}

trap 'on_exit $?' EXIT
trap 'on_signal 129' HUP
trap 'on_signal 130' INT
trap 'on_signal 143' TERM
set -m

spawn_child() {
  local stdout_path="$1"
  local stderr_path="$2"
  shift 2
  SPAWN_IN_PROGRESS=1
  if [ "$stdout_path" = "$stderr_path" ]; then
    (cd "$CHECKOUT" && "$@") >"$stdout_path" 2>&1 < /dev/null &
  else
    (cd "$CHECKOUT" && "$@") >"$stdout_path" 2>"$stderr_path" < /dev/null &
  fi
  ACTIVE_CHILD_PID="$!"
  SPAWN_IN_PROGRESS=0
  if [ -n "$PENDING_SIGNAL_STATUS" ]; then
    local status="$PENDING_SIGNAL_STATUS"
    PENDING_SIGNAL_STATUS=""
    on_signal "$status"
  fi
}

run_child() {
  local stdout_path="$1"
  local stderr_path="$2"
  shift 2
  spawn_child "$stdout_path" "$stderr_path" "$@"
  local pid="$ACTIVE_CHILD_PID"
  local rc=0
  if wait "$pid"; then
    rc=0
  else
    rc=$?
  fi
  if [ "$ACTIVE_CHILD_PID" = "$pid" ]; then
    ACTIVE_CHILD_PID=""
  fi
  return "$rc"
}

record_phase() {
  local phase="$1"
  local output="$2"
  shift 2
  local rc=0
  if run_child "$output" "$output" "$@"; then
    rc=0
  else
    rc=$?
    printf 'lane-certify: %s failed (exit %s); tail follows\n' "$phase" "$rc" >&2
    tail -40 "$output" >&2 || true
  fi
  printf '%s\t%s\n' "$phase" "$rc" >>"$PHASES"
  return 0
}

record_json_phase() {
  local phase="$1"
  local output="$2"
  shift 2
  local stderr_path="$SCRATCH/${phase}.stderr"
  local rc=0
  if run_child "$output" "$stderr_path" "$@"; then
    rc=0
  else
    rc=$?
    printf 'lane-certify: %s failed (exit %s); tail follows\n' "$phase" "$rc" >&2
    tail -40 "$stderr_path" >&2 || true
  fi
  printf '%s\t%s\n' "$phase" "$rc" >>"$PHASES"
  return 0
}

git -C "$CALLER_ROOT" worktree add --detach "$CHECKOUT" "$CANDIDATE_SHA" >/dev/null || {
  echo "lane-certify: could not create detached candidate worktree" >&2
  exit 1
}

if [ -n "$OVERRIDES_PATH" ]; then
  case "$OVERRIDES_PATH" in
    "$CHECKOUT"|"$CHECKOUT"/*|"$CALLER_ROOT"|"$CALLER_ROOT"/*)
      fail_usage "--overrides must be supplied by the operator outside the candidate tree"
      ;;
  esac
fi

if [ -d "$CALLER_ROOT/node_modules" ] && [ ! -e "$CHECKOUT/node_modules" ]; then
  ln -s "$CALLER_ROOT/node_modules" "$CHECKOUT/node_modules"
fi
JEST_RUNNER="$(cd "$CALLER_ROOT" && node -p "require.resolve('jest/bin/jest')")" || {
  echo "lane-certify: no installed Jest runner available to Node" >&2
  exit 2
}
MUTATE_JEST="node $JEST_RUNNER"

PROTECTION_ARGS=(verify --base "$BASE_SHA")
if [ -n "$OVERRIDES_PATH" ]; then
  PROTECTION_ARGS+=(--overrides "$OVERRIDES_PATH")
fi
record_json_phase protected_safety "$PROTECTION_JSON" python3 -I "$SCRIPT_DIR/protect.py" "${PROTECTION_ARGS[@]}" "$CHECKOUT"
record_json_phase assertion_changes "$ASSERTIONS_JSON" python3 -I "$SCRIPT_DIR/protect.py" assertions --base "$BASE_SHA" --candidate "$CANDIDATE_SHA" "$CHECKOUT"

run_go_test_cassette() {
  local pkgs
  pkgs="$(python3 -I "$SCRIPT_DIR/cassette_packages.py" "$CHECKOUT")" || return $?
  if [ -z "$pkgs" ]; then
    local constraint_files
    constraint_files="$(find "$CHECKOUT" -name '*.go' \
      -not -path '*/node_modules/*' -not -path '*/.git/*' -not -path '*/vendor/*' \
      -exec grep -lE '^//go:build.*\bcassette\b' {} + 2>/dev/null)"
    if [ -n "$constraint_files" ]; then
      echo "lane-certify: go_test_cassette — discovery found ZERO packages but these file(s) still carry a //go:build cassette constraint (independent positive control):"
      printf '%s\n' "$constraint_files"
      return 1
    fi
    echo "lane-certify: go_test_cassette — no cassette-tagged test files found; nothing to run"
    return 0
  fi
  local pkg_array=()
  while IFS= read -r pkg; do
    [ -n "$pkg" ] && pkg_array+=("$pkg")
  done <<<"$pkgs"
  go test -count=1 -tags cassette "${pkg_array[@]}"
}

if [ "$MUTANTS_ONLY" -eq 0 ]; then
  record_phase go_build "$SCRATCH/go-build.log" go build ./...
  record_phase go_vet "$SCRATCH/go-vet.log" go vet ./...
  # Base decides too, so a lane that deletes the scan fails it.
  if [ -f "$CHECKOUT/tools/release/candidate/main.go" ] || git -C "$CALLER_ROOT" cat-file -e "$BASE_SHA:tools/release/candidate/main.go" 2>/dev/null; then
    record_phase privacy_scan "$SCRATCH/privacy-scan.log" go run ./tools/release/candidate scan
  fi
  record_phase go_test "$GO_OUTPUT" go test -json -count=1 -timeout 40m ./...
  record_json_phase protected_test_runs "$PROTECTED_RUNS_JSON" python3 -I "$SCRIPT_DIR/protect.py" runs --base "$BASE_SHA" --go-test-output "$GO_OUTPUT" "$CHECKOUT"
  record_phase jest "$SCRATCH/jest.log" node "$JEST_RUNNER" --ci --json "--outputFile=$JEST_JSON"
  record_phase go_test_cassette "$SCRATCH/go-test-cassette.log" run_go_test_cassette
fi

record_json_phase mutation_anchors "$ANCHORS_JSON" python3 -I "$SCRIPT_DIR/check_mutation_anchors.py" --compile --changed-since "$BASE_SHA" --json "$CHECKOUT"
mkdir -p "$SCRATCH/mutation-work"
record_json_phase mutation_engine "$ENGINE_JSON" python3 -I "$SCRIPT_DIR/breaks.py" --since "$BASE_SHA" --root "$CHECKOUT" --workdir "$SCRATCH/mutation-work" --jest "$MUTATE_JEST" --go go

if [ ! -s "$JEST_JSON" ]; then
  printf '%s' '{}' >"$JEST_JSON"
fi
if [ ! -s "$GO_OUTPUT" ]; then
  : >"$GO_OUTPUT"
fi
if [ ! -s "$PROTECTED_RUNS_JSON" ]; then
  printf '%s' '{"ok": true, "status": "not_run", "checked": 0, "not_applicable_on_host": [], "errors": []}' >"$PROTECTED_RUNS_JSON"
fi

RECEIPT_ARGS=(
  --candidate "$CANDIDATE_SHA"
  --base "$BASE_SHA"
  --started "$STARTED"
  --phases "$PHASES"
  --go-output "$GO_OUTPUT"
  --jest-json "$JEST_JSON"
  --anchors "$ANCHORS_JSON"
  --engine "$ENGINE_JSON"
  --protection "$PROTECTION_JSON"
  --protected-test-runs "$PROTECTED_RUNS_JSON"
  --assertions "$ASSERTIONS_JSON"
  --mode "$([ "$MUTANTS_ONLY" -eq 1 ] && printf '%s' mutants-only || printf '%s' full)"
)
if [ -n "$OUT_PATH" ]; then
  RECEIPT_ARGS+=(--out "$OUT_PATH")
fi

if python3 -I "$SCRIPT_DIR/lane_certify_receipt.py" "${RECEIPT_ARGS[@]}"; then
  exit 0
fi
exit 1
