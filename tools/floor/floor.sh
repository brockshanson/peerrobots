#!/usr/bin/env bash

set -uo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" >/dev/null 2>&1 && pwd -P)"
DEFAULT_REPO_ROOT="$(cd -- "$SCRIPT_DIR/../.." >/dev/null 2>&1 && pwd -P)"

fail_usage() {
  echo "floor: $*" >&2
  exit 2
}

usage() {
  cat <<'USAGE'
floor — stamped counts + mandatory mutation proof, as a standalone gate.

Usage:
  tools/floor/floor.sh [options]

Options:
  --json                        machine-readable output on stdout; exit code
                                 and json .ok always agree.
  --expect <N|manifest.json>    exact mismatch, EITHER direction, fails.
                                 N: jest passed-test count only (ergonomic).
                                 manifest.json: every dimension checked
                                 separately (see --emit-manifest).
  --emit-manifest <path>        write this run's manifest (the --expect
                                 manifest form) to <path>. Cheap, regenerate
                                 after every merge.
  --require-mutation-proof      fail unless every test file added/modified
                                 since --base is named in a mutation entry
                                 under tools/floor/mutations/*.json that was
                                 applied, ran red, and whose failing tests
                                 included the entry's expect_fail set. Mutants
                                 whose guarded file or specs changed since
                                 --base compile-check by default. Set
                                 FLOOR_MUTATION_COMPILE=0 only to disable
                                 that check (loudly); set it to 1 to compile
                                 the entire table. The whole-table check can
                                 take several minutes.
                                 An opt-in FLOOR_MUTATION_CACHE is pre-push
                                 only (with --base last-green) and requires
                                 FLOOR_MUTATION_CACHE_INPUTS naming a versioned
                                 hermetic-input JSON declaration.
  --base <ref>                  required with --require-mutation-proof and
                                 with --expect-blocked. `last-green` (pre-push
                                 only) resolves to the newest clean passing
                                 stamp on an ancestor of HEAD.
  --allow-no-new-tests          overrides the "no new tests to prove" refusal
                                 when the diff adds no test files. Recorded
                                 visibly in the stamp.
  --stamp <path>                where to write the stamp (default:
                                 .agents/floor-<sha>.json under --repo-root).
  --repo-root <path>            run against this checkout instead of the one
                                 floor.sh ships with (fixtures, tests).
  --emit-blocked <path>         write a floor-blocked/1 manifest SCAFFOLD of
                                 this run's observed failures to <path>, with
                                 every "cause" left empty for you to fill in
                                 by hand (tools/floor/blocked_set.py, spec
                                 §3.2). Lane-local — never committed in-tree.
  --expect-blocked <manifest>   reconcile this run's observed failures
                                 against a filled-in --emit-blocked manifest
                                 before comparing to --expect (which must be
                                 in MANIFEST form — a bare count cannot carry
                                 the per-suite credit-back arithmetic).
                                 Requires --base. Governing invariant:

                                     observed + blocked ≡ canonical

                                 A failure outside the declared set, or a
                                 manifest that names the lane's own diff
                                 (anti-laundering), refuses or fails the run
                                 — see tools/floor/blocked_set.py.
  --allow-blocked-recovered     accept a --expect-blocked manifest entry that
                                 is declared but no longer observed failing
                                 (i.e. it recovered). Named, argv-visible,
                                 and stamped — the escape hatch, not silent
                                 credit.
  --seat <name>                 label written into an --emit-blocked
                                 manifest's "seat" field (default: unknown).
  --verify-stamp <path> --sha <sha>
                                 verify mode: does not run the floor. Exits 0
                                 iff <path> parses, its .sha == <sha>, and it
                                 is a clean receipt (ok:true dirty:false
                                 synthetic:false).
  --require-unfenced             with --verify-stamp: also fail unless the
                                 stamp's "fence" field carries zero credited
                                 entries — i.e. the gate it stamps did not
                                 rely on any blocked-set exclusion.
  --no-git                       forbid ALL git use (sha/dirty/--base). Sets
                                 GOFLAGS=-buildvcs=false for the Go phase.
                                 DIRTY is unknown, not false: the stamp's
                                 "dirty" field is null. Refuses (exit 2) with
                                 --require-mutation-proof or --expect-blocked
                                 (both need a git diff against --base). With
                                 no --sha and no explicit --stamp, writes NO
                                 stamp file at all — an unattributed run may
                                 gate, but may not issue a receipt.
  --sha <sha>                    supplies the attribution --no-git cannot
                                 compute (stamp gets "sha_source":"injected").
                                 Refused (exit 2) when floor CAN resolve a
                                 different sha itself — an injected sha may
                                 never override a resolvable one.
  --expect-min <baseline.json>   floor-baseline/1 manifest: per-arm ("git"/
                                 "nogit", selected by whether --no-git was
                                 passed) floors, a "slack" ceiling per
                                 dimension, and a suite map. go/jest counts
                                 must be >= the arm's floor and <= floor+slack
                                 (a pin drifted too far in either direction is
                                 itself a defect); skip counts (jest_suites_
                                 skipped/jest_tests_skipped) must be EXACTLY
                                 equal, in both directions; suites in the
                                 manifest must still be present and may not
                                 have DECREASED (removals/regressions fail,
                                 additions/increases do not).
  -h, --help                     this text.

A go_test_cassette phase runs after go_test (same arms, including --no-git):
`go test -tags cassette` over every package discovered to hold a
`//go:build cassette` replay test (tools/floor/cassette_packages.py — diffs
`go list -json` with and without the tag, so a new cassette test is picked up
with no edit here). Its pass/fail and counts are reported under the stamp's
"cassette" key and gate the floor like any other phase; it does not touch the
go/jest counts --expect-min pins.

Environment:
  FLOOR_GO_TEST_CASSETTE_CMD=<cmd> override the go_test_cassette phase's
                                 command (testability seam, same contract as
                                 FLOOR_GO_TEST_CMD — setting it marks the run
                                 synthetic).
  FLOOR_MUTATION_WORKERS=<N>      bound concurrent disposable mutation
                                 checkouts (default: detected CPU count).
  FLOOR_MUTATION_FULL_PACKAGE=1   run complete Go packages rather than the
                                 registered failing tests; enables union
                                 baselines when two or more groups qualify.
  FLOOR_MUTATION_SERIAL_BASELINES=1
                                 disable compatible Go baseline unions.
  FLOOR_MUTATION_REBUILD=1        prove every mutant by its own rebuild, as
                                 before the shared mutation build
                                 (tools/floor/shared_build.py). Verdicts are
                                 the same; it takes many times longer.
  FLOOR_MUTATION_CACHE=<dir>      reuse clean mutation kills from this dir
                                 when FLOOR_MUTATION_CACHE_INPUTS declares
                                 hermetic semantic inputs.
  FLOOR_MUTATION_CACHE_DEBUG=1    append cache key components as JSON lines
                                 to <FLOOR_MUTATION_CACHE>/cache-debug.jsonl.
  FLOOR_GOCACHE=<dir>             reuse this Go build cache instead of the
                                 run-owned cache. It must be an absolute
                                 path and remains after floor. Refused when
                                 it is Go's caller-default cache unless
                                 FLOOR_GOCACHE_ALLOW_SHARED=1.
  FLOOR_GOCACHE_MAX_GB=<N>        clear the entire reused cache with
                                 `go clean -cache` when it exceeds N GiB
                                 (plain decimal 0..1024; default: 10).

floor does not write .agents/harness-gate.json.
USAGE
}

JSON_MODE=0
EXPECT_ARG=""
REQUIRE_MUTATION_PROOF=0
BASE_REF=""
STAMP_PATH=""
ALLOW_NO_NEW_TESTS=0
EMIT_MANIFEST=""
VERIFY_STAMP=""
VERIFY_SHA=""
REQUIRE_UNFENCED=0
EMIT_BLOCKED=""
EXPECT_BLOCKED=""
ALLOW_BLOCKED_RECOVERED=0
SEAT_NAME="unknown"
REPO_ROOT="${FLOOR_REPO_ROOT:-$DEFAULT_REPO_ROOT}"
NO_GIT=0
EXPECT_MIN_ARG=""

while [ "$#" -gt 0 ]; do
  case "$1" in
    --json) JSON_MODE=1; shift ;;
    --expect) [ "$#" -ge 2 ] || fail_usage "--expect requires a value"; EXPECT_ARG="$2"; shift 2 ;;
    --expect=*) EXPECT_ARG="${1#--expect=}"; shift ;;
    --require-mutation-proof) REQUIRE_MUTATION_PROOF=1; shift ;;
    --base) [ "$#" -ge 2 ] || fail_usage "--base requires a value"; BASE_REF="$2"; shift 2 ;;
    --base=*) BASE_REF="${1#--base=}"; shift ;;
    --stamp) [ "$#" -ge 2 ] || fail_usage "--stamp requires a value"; STAMP_PATH="$2"; shift 2 ;;
    --stamp=*) STAMP_PATH="${1#--stamp=}"; shift ;;
    --allow-no-new-tests) ALLOW_NO_NEW_TESTS=1; shift ;;
    --emit-manifest) [ "$#" -ge 2 ] || fail_usage "--emit-manifest requires a value"; EMIT_MANIFEST="$2"; shift 2 ;;
    --emit-manifest=*) EMIT_MANIFEST="${1#--emit-manifest=}"; shift ;;
    --repo-root) [ "$#" -ge 2 ] || fail_usage "--repo-root requires a value"; REPO_ROOT="$2"; shift 2 ;;
    --repo-root=*) REPO_ROOT="${1#--repo-root=}"; shift ;;
    --verify-stamp) [ "$#" -ge 2 ] || fail_usage "--verify-stamp requires a value"; VERIFY_STAMP="$2"; shift 2 ;;
    --verify-stamp=*) VERIFY_STAMP="${1#--verify-stamp=}"; shift ;;
    --sha) [ "$#" -ge 2 ] || fail_usage "--sha requires a value"; VERIFY_SHA="$2"; shift 2 ;;
    --sha=*) VERIFY_SHA="${1#--sha=}"; shift ;;
    --require-unfenced) REQUIRE_UNFENCED=1; shift ;;
    --emit-blocked) [ "$#" -ge 2 ] || fail_usage "--emit-blocked requires a value"; EMIT_BLOCKED="$2"; shift 2 ;;
    --emit-blocked=*) EMIT_BLOCKED="${1#--emit-blocked=}"; shift ;;
    --expect-blocked) [ "$#" -ge 2 ] || fail_usage "--expect-blocked requires a value"; EXPECT_BLOCKED="$2"; shift 2 ;;
    --expect-blocked=*) EXPECT_BLOCKED="${1#--expect-blocked=}"; shift ;;
    --allow-blocked-recovered) ALLOW_BLOCKED_RECOVERED=1; shift ;;
    --seat) [ "$#" -ge 2 ] || fail_usage "--seat requires a value"; SEAT_NAME="$2"; shift 2 ;;
    --seat=*) SEAT_NAME="${1#--seat=}"; shift ;;
    --no-git) NO_GIT=1; shift ;;
    --expect-min) [ "$#" -ge 2 ] || fail_usage "--expect-min requires a value"; EXPECT_MIN_ARG="$2"; shift 2 ;;
    --expect-min=*) EXPECT_MIN_ARG="${1#--expect-min=}"; shift ;;
    -h|--help) usage; exit 0 ;;
    *) fail_usage "unknown argument: $1 (see --help)" ;;
  esac
done

if [ -n "$EXPECT_BLOCKED" ]; then
  [ -n "$EXPECT_ARG" ] || fail_usage "--expect-blocked requires --expect <manifest.json> (manifest form) — produce one with --emit-manifest"
  if [[ "$EXPECT_ARG" =~ ^[0-9]+$ ]]; then
    fail_usage "--expect-blocked requires --expect in MANIFEST form, not a bare scalar count — credit-back needs per-suite counts"
  fi
  [ -n "$BASE_REF" ] || fail_usage "--expect-blocked requires --base <ref>"
fi
if [ "$REQUIRE_UNFENCED" -eq 1 ] && [ -z "$VERIFY_STAMP" ]; then
  fail_usage "--require-unfenced only applies to --verify-stamp mode"
fi

# A cache hit is useful local acceleration, not release evidence.  The only
# documented pre-push base is last-green; tag/release proofs must execute their
# mutants afresh against their explicit base.  Verification must likewise be
# free of a live cache setting so a release receipt cannot be laundered through
# a different invocation mode.
if [ -n "${FLOOR_MUTATION_CACHE:-}" ] && [ -n "$VERIFY_STAMP" ]; then
  fail_usage "FLOOR_MUTATION_CACHE is forbidden with --verify-stamp"
fi
if [ -n "${FLOOR_MUTATION_CACHE:-}" ] && [ "$REQUIRE_MUTATION_PROOF" -eq 1 ] && [ "$BASE_REF" != "last-green" ]; then
  fail_usage "FLOOR_MUTATION_CACHE is pre-push only; explicit-base tag-tier mutation proof must run without it"
fi

if [ "$NO_GIT" -eq 1 ]; then
  [ "$REQUIRE_MUTATION_PROOF" -eq 1 ] && fail_usage "--no-git and --require-mutation-proof are incompatible — mutation proof needs a git diff against --base"
  [ -n "$EXPECT_BLOCKED" ] && fail_usage "--no-git and --expect-blocked are incompatible — blocked-set reconciliation needs a git diff against --base"
fi

if [ -n "$VERIFY_STAMP" ]; then
  [ -n "$VERIFY_SHA" ] || fail_usage "--verify-stamp requires --sha"
  [ -f "$VERIFY_STAMP" ] || { echo "floor: --verify-stamp: no such file: $VERIFY_STAMP" >&2; exit 1; }

  VERIFY_CHECK_OUT="$(python3 -c "
import json, sys
try:
    d = json.load(open(sys.argv[1]))
except Exception:
    print('UNPARSEABLE'); sys.exit()
sha = d.get('sha')
if not isinstance(sha, str) or not sha:
    print('NULL_SHA'); sys.exit()
if sha != sys.argv[2]:
    print('SHA_MISMATCH:' + sha); sys.exit()
bad = []
if d.get('ok') is not True: bad.append('ok=' + repr(d.get('ok')))
if d.get('dirty') is not False: bad.append('dirty=' + repr(d.get('dirty')))
if d.get('synthetic') is not False: bad.append('synthetic=' + repr(d.get('synthetic')))
proof = d.get('mutation_proof')
if proof is not None and (not isinstance(proof, dict) or type(proof.get('cache_hits')) is not int or proof['cache_hits'] != 0):
    bad.append('mutation_proof.cache_hits=' + repr(proof.get('cache_hits')))
if bad:
    print('NOT_A_RECEIPT:' + ','.join(bad)); sys.exit()
print('OK')
" "$VERIFY_STAMP" "$VERIFY_SHA" 2>/dev/null || echo UNPARSEABLE)"

  case "$VERIFY_CHECK_OUT" in
    UNPARSEABLE)
      echo "floor: --verify-stamp: $VERIFY_STAMP does not parse as a stamp" >&2
      exit 1
      ;;
    NULL_SHA)
      echo "floor: --verify-stamp: $VERIFY_STAMP has sha:null (an unattributed run) — cannot verify against any sha, refusing" >&2
      exit 1
      ;;
    SHA_MISMATCH:*)
      echo "floor: --verify-stamp: stamp sha (${VERIFY_CHECK_OUT#SHA_MISMATCH:}) != gated sha ($VERIFY_SHA) — stale stamp, refusing" >&2
      exit 1
      ;;
    NOT_A_RECEIPT:*)
      echo "floor: --verify-stamp: $VERIFY_STAMP names sha $VERIFY_SHA but is not a clean receipt (${VERIFY_CHECK_OUT#NOT_A_RECEIPT:}) — refusing" >&2
      exit 1
      ;;
    OK) : ;;
    *)
      echo "floor: --verify-stamp: $VERIFY_STAMP does not parse as a stamp" >&2
      exit 1
      ;;
  esac

  if [ "$REQUIRE_UNFENCED" -eq 1 ]; then
    FENCE_ENTRY_COUNT="$(python3 -c "
import json
d = json.load(open('$VERIFY_STAMP'))
f = d.get('fence')
print(len(f.get('entries', [])) if f else 0)
" 2>/dev/null || echo -1)"
    if [ "$FENCE_ENTRY_COUNT" = "-1" ]; then
      echo "floor: --verify-stamp --require-unfenced: could not read fence field from $VERIFY_STAMP" >&2
      exit 1
    fi
    if [ "$FENCE_ENTRY_COUNT" != "0" ]; then
      echo "floor: --verify-stamp --require-unfenced: stamp relied on $FENCE_ENTRY_COUNT credited blocked-set entr(y/ies) — refusing" >&2
      exit 1
    fi
  fi
  echo "floor: --verify-stamp: $VERIFY_STAMP matches sha $VERIFY_SHA"
  exit 0
fi

REPO_ROOT="$(cd -- "$REPO_ROOT" >/dev/null 2>&1 && pwd -P)" || fail_usage "--repo-root does not exist: $REPO_ROOT"
if [ "$BASE_REF" = "last-green" ]; then
  [ -n "$EXPECT_BLOCKED" ] && fail_usage "--base last-green cannot be combined with --expect-blocked; pass an explicit ref"
  BASE_REF="$(python3 "$SCRIPT_DIR/last_green.py" "$REPO_ROOT")" || fail_usage "--base last-green: no usable stamp (see above)"
fi

SHA=""
SHA_SOURCE="none"
DIRTY="null"

if [ "$NO_GIT" -eq 1 ]; then
  if [ -n "$VERIFY_SHA" ]; then
    SHA="$VERIFY_SHA"
    SHA_SOURCE="injected"
  fi
  export GOFLAGS="-buildvcs=false${GOFLAGS:+ $GOFLAGS}"
else
  if [ ! -e "$REPO_ROOT/.git" ]; then
    # No .git of REPO_ROOT's own. floor must NOT run `git rev-parse HEAD`
    # here — git would walk ancestor directories and, if one of them holds
    # a repo (real or merely foreign), return THAT repo's sha instead of
    # refusing. Report a nearby foreign toplevel, if one exists, purely as
    # a diagnostic — it does not change the refusal.
    FOREIGN_TOPLEVEL="$(git -C "$REPO_ROOT" rev-parse --show-toplevel 2>/dev/null || true)"
    if [ -n "$FOREIGN_TOPLEVEL" ]; then
      echo "floor: no .git under $REPO_ROOT (nested inside a foreign repo rooted at $FOREIGN_TOPLEVEL) — refusing to stamp an unresolved sha; pass --no-git --sha <sha> if you know the sha" >&2
    else
      echo "floor: no .git under $REPO_ROOT — refusing to stamp an unresolved sha; pass --no-git --sha <sha> if you know the sha" >&2
    fi
    exit 1
  fi

  # .git exists directly under REPO_ROOT — but confirm it actually ROOTS a
  # repo there, not somewhere else (a .git file pointing at a foreign
  # gitdir, or REPO_ROOT sitting inside a worktree/submodule whose real
  # toplevel differs). Costs one extra git call; probe E confirmed this
  # does not misfire on macOS's /var -> /private/var symlink resolution —
  # REPO_ROOT (already resolved via `pwd -P` above) and --show-toplevel's
  # own output land on the same resolved path.
  GIT_TOPLEVEL="$(cd -- "$REPO_ROOT" && git rev-parse --show-toplevel 2>/dev/null || true)"
  if [ "$GIT_TOPLEVEL" != "$REPO_ROOT" ]; then
    echo "floor: $REPO_ROOT/.git does not root a repository at $REPO_ROOT — resolves to $GIT_TOPLEVEL instead — refusing" >&2
    exit 2
  fi

  SHA="$(git -C "$REPO_ROOT" rev-parse HEAD 2>/dev/null || true)"
  if [ -z "$SHA" ]; then
    echo "floor: could not resolve HEAD under $REPO_ROOT — refusing to stamp an unresolved sha" >&2
    exit 1
  fi
  SHA_SOURCE="resolved"

  if [ -n "$VERIFY_SHA" ] && [ "$VERIFY_SHA" != "$SHA" ]; then
    echo "floor: --sha ($VERIFY_SHA) disagrees with the resolvable HEAD ($SHA) under $REPO_ROOT — refusing; an injected sha may not override one floor can resolve itself" >&2
    exit 2
  fi

  DIRTY_STATUS="$(git -C "$REPO_ROOT" status --porcelain --untracked-files=all -- . 2>/dev/null || true)"
  DIRTY_STATUS="$(printf '%s\n' "$DIRTY_STATUS" | grep -Ev '^\?\? \.agents/floor-.*\.json$' || true)"
  if [ -n "$DIRTY_STATUS" ]; then
    DIRTY="1"
  else
    DIRTY="0"
  fi
fi

PLATFORM="$(uname -s | tr '[:upper:]' '[:lower:]')"

WRITE_STAMP=1
if [ -z "$STAMP_PATH" ]; then
  if [ -n "$SHA" ]; then
    STAMP_PATH="$REPO_ROOT/.agents/floor-$SHA.json"
  else
    WRITE_STAMP=0
  fi
fi

SYNTHETIC=0
for _v in FLOOR_GO_BUILD_CMD FLOOR_GO_VET_CMD FLOOR_GO_TEST_CMD FLOOR_GO_TEST_CASSETTE_CMD FLOOR_GO_CROSSBUILD_CMD FLOOR_JEST_CMD FLOOR_MUTATE_JEST_CMD FLOOR_MUTATE_GO_CMD; do
  eval "_val=\${$_v:-}"
  if [ -n "$_val" ]; then
    SYNTHETIC=1
  fi
done
unset _v _val

if [ "$SYNTHETIC" -eq 1 ]; then
  echo "floor: synthetic run — a FLOOR_*_CMD override is set" >&2
fi

resolve_default_jest_cmd() {
  local dir="$DEFAULT_REPO_ROOT"
  while [ -n "$dir" ] && [ "$dir" != "/" ]; do
    if [ -x "$dir/node_modules/.bin/jest" ]; then
      printf '%s' "$dir/node_modules/.bin/jest"
      return 0
    fi
    dir="$(dirname -- "$dir")"
  done
  return 1
}
if ! DEFAULT_JEST_CMD="$(resolve_default_jest_cmd)"; then
  echo "floor: no installed jest binary found under $DEFAULT_REPO_ROOT or its ancestors — refusing to invoke npx" >&2
  exit 2
fi
JEST_CMD="${FLOOR_JEST_CMD:-$DEFAULT_JEST_CMD}"
MUTATE_JEST_CMD="${FLOOR_MUTATE_JEST_CMD:-$DEFAULT_JEST_CMD}"

GO_BIN_RESOLVED="${GO_BIN:-go}"
MUTATE_GO_CMD="${FLOOR_MUTATE_GO_CMD:-$GO_BIN_RESOLVED}"

CALLER_TMPDIR="${TMPDIR:-/tmp}"
WORKDIR_BASE="$CALLER_TMPDIR"
if [ -n "${FLOOR_SHORT_TMP_BASE:-}" ]; then
  WORKDIR_BASE="$FLOOR_SHORT_TMP_BASE"
elif [ "$PLATFORM" = "darwin" ] && [ "${#CALLER_TMPDIR}" -gt 32 ]; then
  WORKDIR_BASE="/tmp"
fi
if ! WORKDIR="$(mktemp -d "$WORKDIR_BASE/f.XXXXXXXX" 2>/dev/null)"; then
  if [ "$WORKDIR_BASE" != "$CALLER_TMPDIR" ]; then
    echo "floor: warning: $WORKDIR_BASE is not writable; using TMPDIR=$CALLER_TMPDIR (long socket paths possible)" >&2
    WORKDIR_BASE="$CALLER_TMPDIR"
  fi
  WORKDIR="$(mktemp -d "$WORKDIR_BASE/f.XXXXXXXX")" || {
    echo "floor: could not create workdir under TMPDIR base=$WORKDIR_BASE" >&2
    exit 1
  }
fi
PHASE_TMPDIR="$WORKDIR/t"
mkdir -p "$PHASE_TMPDIR"

ACTIVE_CHILD_PID=""
BESIDE_PIDS=""
CLEANUP_STARTED=0
SPAWN_IN_PROGRESS=0
PENDING_SIGNAL_STATUS=""
SIGNAL_EXIT_STARTED=0
GOCACHE_LOCK_DIR=""

terminate_active_child() {
  local pids="$ACTIVE_CHILD_PID $BESIDE_PIDS" pid
  ACTIVE_CHILD_PID=""
  BESIDE_PIDS=""
  for pid in $pids; do
    kill -TERM -- "-$pid" 2>/dev/null || kill -TERM "$pid" 2>/dev/null || true
  done
  local deadline=$((SECONDS + 5))
  for pid in $pids; do
    stop_child "$pid" "$deadline"
  done
}

stop_child() {
  local pid="$1" deadline="$2"
  while kill -0 -- "-$pid" 2>/dev/null; do
    if [ "$SECONDS" -ge "$deadline" ]; then
      kill -KILL -- "-$pid" 2>/dev/null || kill -KILL "$pid" 2>/dev/null || true
      break
    fi
    sleep 0.05
  done
  wait "$pid" 2>/dev/null || true
}

release_gocache_lock() {
  [ -n "$GOCACHE_LOCK_DIR" ] || return 0
  rmdir "$GOCACHE_LOCK_DIR" 2>/dev/null || true
  GOCACHE_LOCK_DIR=""
}

cleanup() {
  [ "$CLEANUP_STARTED" -eq 0 ] || return 0
  CLEANUP_STARTED=1
  trap '' INT TERM HUP
  terminate_active_child
  release_gocache_lock
  rm -rf "$WORKDIR"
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
trap 'on_signal 130' INT
trap 'on_signal 143' TERM
trap 'on_signal 129' HUP
set -m

export TMPDIR="$PHASE_TMPDIR"
export GOTMPDIR="$PHASE_TMPDIR"

if [ -n "${FLOOR_GOCACHE:-}" ]; then
  FLOOR_GOCACHE_PATH="$FLOOR_GOCACHE"
  case "$FLOOR_GOCACHE_PATH" in
    /*) ;;
    *) fail_usage "FLOOR_GOCACHE must be an absolute path: $FLOOR_GOCACHE_PATH" ;;
  esac
  CALLER_DEFAULT_GOCACHE="$("$GO_BIN_RESOLVED" env GOCACHE)" || fail_usage "could not resolve the caller default Go cache with go env GOCACHE"
  case "$CALLER_DEFAULT_GOCACHE" in
    /*) ;;
    *) fail_usage "go env GOCACHE returned a non-absolute path: $CALLER_DEFAULT_GOCACHE" ;;
  esac
  GOCACHE="$FLOOR_GOCACHE_PATH"
  GOCACHE_REAL="$(python3 -c 'import os, sys; print(os.path.realpath(sys.argv[1]))' "$GOCACHE")"
  CALLER_DEFAULT_GOCACHE_REAL="$(python3 -c 'import os, sys; print(os.path.realpath(sys.argv[1]))' "$CALLER_DEFAULT_GOCACHE")"
  if [ "$GOCACHE_REAL" = "$CALLER_DEFAULT_GOCACHE_REAL" ] && [ "${FLOOR_GOCACHE_ALLOW_SHARED:-0}" != "1" ]; then
    fail_usage "FLOOR_GOCACHE resolves to the caller default Go cache ($CALLER_DEFAULT_GOCACHE); set FLOOR_GOCACHE_ALLOW_SHARED=1 to clear it deliberately"
  fi
  GOCACHE_MAX_GB="${FLOOR_GOCACHE_MAX_GB:-10}"
  case "$GOCACHE_MAX_GB" in
    0|[1-9]|[1-9][0-9]*) ;;
    *) fail_usage "FLOOR_GOCACHE_MAX_GB must be a plain decimal integer from 0 through 1024" ;;
  esac
  if [ "${#GOCACHE_MAX_GB}" -gt 4 ] || { [ "${#GOCACHE_MAX_GB}" -eq 4 ] && [[ "$GOCACHE_MAX_GB" > "1024" ]]; }; then
    fail_usage "FLOOR_GOCACHE_MAX_GB must be a plain decimal integer from 0 through 1024"
  fi
  mkdir -p "$GOCACHE" || {
    echo "floor: could not create FLOOR_GOCACHE=$GOCACHE" >&2
    exit 1
  }
  GOCACHE_LOCK_DIR="$GOCACHE/.floor-gocache.lock"
  GOCACHE_LOCK_ATTEMPTS=0
  until mkdir "$GOCACHE_LOCK_DIR" 2>/dev/null; do
    GOCACHE_LOCK_ATTEMPTS=$((GOCACHE_LOCK_ATTEMPTS + 1))
    if [ "$GOCACHE_LOCK_ATTEMPTS" -ge 50 ]; then
      echo "floor: timed out waiting for FLOOR_GOCACHE lock at $GOCACHE_LOCK_DIR" >&2
      exit 1
    fi
    sleep 0.1
  done
  GOCACHE_KB="$(du -sk "$GOCACHE" 2>/dev/null | awk 'NR == 1 { print $1 }')"
  case "$GOCACHE_KB" in
    ''|*[!0-9]*)
      echo "floor: could not measure FLOOR_GOCACHE=$GOCACHE" >&2
      exit 1
      ;;
  esac
  GOCACHE_MAX_KB=$((GOCACHE_MAX_GB * 1024 * 1024))
  if [ "$GOCACHE_KB" -gt "$GOCACHE_MAX_KB" ]; then
    echo "floor: FLOOR_GOCACHE=$GOCACHE is ${GOCACHE_KB}KiB over ${GOCACHE_MAX_GB}GiB; clearing the entire cache with go clean -cache" >&2
    if ! GOCACHE="$GOCACHE" "$GO_BIN_RESOLVED" clean -cache; then
      echo "floor: could not clear FLOOR_GOCACHE=$GOCACHE" >&2
      exit 1
    fi
  fi
  release_gocache_lock
else
  GOCACHE="$WORKDIR/gc"
  mkdir -p "$GOCACHE"
fi
export GOCACHE

SHARE=1
JEST_LIMIT=""
if [ "$SYNTHETIC" -eq 0 ]; then
  if [ -z "${PEER_SLOTS:-}" ]; then
    export PEER_SLOTS="$WORKDIR/slots"
    python3 -I "$SCRIPT_DIR/slots.py" create "$PEER_SLOTS" || exit 1
  fi
  SHARE="$(python3 -I "$SCRIPT_DIR/slots.py" part 3)"
  JEST_LIMIT="--maxWorkers=$(python3 -I "$SCRIPT_DIR/slots.py" part 1)"
fi
in_turns() {
  python3 -I "$SCRIPT_DIR/slots.py" run -n "$SHARE" -- "$@"
}

signed_out() {
  local home="$WORKDIR/$1"
  shift
  if [ "${PEER_TEST_GEMINI_FENCE_PROBES:-0}" = 1 ] || [ "$SYNTHETIC" -eq 1 ]; then
    "$@"
  else
    "$SCRIPT_DIR/signed-out.sh" "$home" "$@"
  fi
}

spawn_child() {
  local stdout_path="$1"
  local stderr_path="$2"
  shift 2
  SPAWN_IN_PROGRESS=1
  if [ "$stdout_path" = "$stderr_path" ]; then
    ( cd "$REPO_ROOT" && "$@" ) >"$stdout_path" 2>&1 </dev/null &
  else
    ( cd "$REPO_ROOT" && "$@" ) >"$stdout_path" 2>"$stderr_path" </dev/null &
  fi
  ACTIVE_CHILD_PID="$!"
  SPAWN_IN_PROGRESS=0
  if [ -n "$PENDING_SIGNAL_STATUS" ]; then
    local status="$PENDING_SIGNAL_STATUS"
    PENDING_SIGNAL_STATUS=""
    on_signal "$status"
  fi
}

start_ahead_of_run_child() {
  local name
  name="$(basename -- "${1%.*}")"
  spawn_child "$@"
  BESIDE_PIDS="$BESIDE_PIDS $ACTIVE_CHILD_PID"
  eval "BESIDE_$name=\"$ACTIVE_CHILD_PID $SECONDS\""
  ACTIVE_CHILD_PID=""
}

run_child() {
  local stdout_path="$1"
  local stderr_path="$2"
  shift 2
  local rc=0 pid="" started="" beside
  beside="BESIDE_$(basename -- "${stdout_path%.*}")"
  read -r pid started <<<"${!beside:-}" || true
  if [ -n "$pid" ]; then
    ACTIVE_CHILD_PID="$pid"
    unset "$beside"
  else
    spawn_child "$stdout_path" "$stderr_path" "$@"
    pid="$ACTIVE_CHILD_PID"
    started="$SECONDS"
  fi
  if wait "$pid"; then
    rc=0
  else
    rc=$?
  fi
  if [ "$ACTIVE_CHILD_PID" = "$pid" ]; then
    ACTIVE_CHILD_PID=""
  fi
  PHASE_SECONDS="${PHASE_SECONDS:-}${PHASE_SECONDS:+ }$(basename -- "${stdout_path%.*}")=$((SECONDS - started))"
  return "$rc"
}

run_phase() {
  local name="$1"; shift
  local out="$WORKDIR/$name.log"
  if run_child "$out" "$out" "$@"; then
    echo "floor: $name ok" >&2
    return 0
  else
    echo "floor: $name FAILED — tail:" >&2
    tail -20 "$out" >&2
    return 1
  fi
}

JEST_JSON="$WORKDIR/jest.json"
run_jest() {
  signed_out home-jest bash -c "$JEST_CMD --ci --json $JEST_LIMIT --outputFile=\"\$1\"" jest "$JEST_JSON"
}

OVERALL_OK=1

MUTATION_ANCHORS_RESULT_PATH="$WORKDIR/mutation_anchors.json"
MUTATION_ANCHORS_RC=0
MUTATION_ANCHORS_RESULT_JSON=""
MUTATION_ANCHORS_STATUS=""
MUTATION_COMPILE_MODE="none"
if [ "$REQUIRE_MUTATION_PROOF" -eq 1 ]; then
  case "${FLOOR_MUTATION_COMPILE:-changed}" in
    changed|"") MUTATION_COMPILE_MODE="changed" ;;
    1|all) MUTATION_COMPILE_MODE="all" ;;
    0|off|false)
      MUTATION_COMPILE_MODE="none"
      echo "floor: WARNING FLOOR_MUTATION_COMPILE=${FLOOR_MUTATION_COMPILE} disables changed-entry mutant compilation" >&2
      ;;
    *) fail_usage "FLOOR_MUTATION_COMPILE must be changed (default), 1/all, or 0/off" ;;
  esac
elif [ -n "${FLOOR_MUTATION_COMPILE:-}" ]; then
  echo "floor: FLOOR_MUTATION_COMPILE=${FLOOR_MUTATION_COMPILE} is ignored without --require-mutation-proof" >&2
fi
if [ "$SYNTHETIC" -eq 1 ]; then
  MUTATION_ANCHORS_RESULT_JSON='{"ok": true, "status": "not_applicable", "compile": false, "compile_scope": "none", "compile_checked": 0}'
  MUTATION_ANCHORS_STATUS="not_applicable"
  echo "floor: mutation anchors not applicable — synthetic run" >&2
else
  if [ "$MUTATION_COMPILE_MODE" = "all" ]; then
    if run_child "$MUTATION_ANCHORS_RESULT_PATH" "$WORKDIR/mutation_anchors.stderr" env GO_BIN="$MUTATE_GO_CMD" python3 -I "$SCRIPT_DIR/check_mutation_anchors.py" --compile --json "$REPO_ROOT"; then
      MUTATION_ANCHORS_CHECK_RC=0
    else
      MUTATION_ANCHORS_CHECK_RC=$?
    fi
  elif [ "$MUTATION_COMPILE_MODE" = "changed" ]; then
    if run_child "$MUTATION_ANCHORS_RESULT_PATH" "$WORKDIR/mutation_anchors.stderr" env GO_BIN="$MUTATE_GO_CMD" python3 -I "$SCRIPT_DIR/check_mutation_anchors.py" --compile --changed-since "$BASE_REF" --json "$REPO_ROOT"; then
      MUTATION_ANCHORS_CHECK_RC=0
    else
      MUTATION_ANCHORS_CHECK_RC=$?
    fi
  else
    if run_child "$MUTATION_ANCHORS_RESULT_PATH" "$WORKDIR/mutation_anchors.stderr" env GO_BIN="$MUTATE_GO_CMD" python3 -I "$SCRIPT_DIR/check_mutation_anchors.py" --json "$REPO_ROOT"; then
      MUTATION_ANCHORS_CHECK_RC=0
    else
      MUTATION_ANCHORS_CHECK_RC=$?
    fi
  fi
  cat "$WORKDIR/mutation_anchors.stderr" >&2
  if [ "$MUTATION_ANCHORS_CHECK_RC" -eq 0 ]; then
    echo "floor: mutation anchors ok" >&2
  else
    MUTATION_ANCHORS_RC="$MUTATION_ANCHORS_CHECK_RC"
    echo "floor: mutation anchors FAILED — every listed entry is outside mutation-proof coverage until its anchor is repaired:" >&2
    cat "$MUTATION_ANCHORS_RESULT_PATH" >&2
    OVERALL_OK=0
  fi
  # A checker traceback or a malformed partial write must not prevent stamp
  # assembly below. Preserve the gate's failure in JSON so --json callers get a
  # receipt rather than an empty stdout/error path. A valid report must at
  # least be an object with a boolean `ok`; the checker owns every other field.
  MUTATION_ANCHORS_RESULT_JSON="$(python3 - "$MUTATION_ANCHORS_RESULT_PATH" "$MUTATION_ANCHORS_RC" <<'PYEOF'
import json
import sys

path, rc = sys.argv[1:3]
try:
    with open(path, encoding="utf-8") as result_file:
        result = json.load(result_file)
    if not isinstance(result, dict) or not isinstance(result.get("ok"), bool):
        raise ValueError("checker result is not an object with boolean ok")
except (OSError, UnicodeError, ValueError):
    result = {"ok": False, "error": f"checker crashed rc={rc}"}
print(json.dumps(result, sort_keys=True))
PYEOF
)"
  MUTATION_ANCHORS_STATUS="$(printf '%s' "$MUTATION_ANCHORS_RESULT_JSON" | python3 -c 'import json, sys; print("ok" if json.load(sys.stdin)["ok"] else "FAILED")')"
  if [ "$MUTATION_ANCHORS_STATUS" != "ok" ]; then
    OVERALL_OK=0
  fi
fi

GO_PRESENT=0
GO_OK_COUNT=0
GO_TEST_RAW_FAILED=0
GO_FAILING_JSON="$WORKDIR/go_failing.json"
echo '{}' >"$GO_FAILING_JSON"
ENVIRONMENT_ERROR_JSON="null"
CASSETTE_RESULT_JSON='{"ok": true, "status": "not_applicable", "packages": [], "go_ok_packages": 0, "failing": {"failing_tests": [], "failed_build_packages": []}}'
CASSETTE_STATUS="not_applicable"
if [ -f "$REPO_ROOT/go.mod" ]; then
  GO_PRESENT=1

  if ! command -v codex >/dev/null 2>&1; then
    echo "floor: codex absent from PATH — fence probes in internal/peer/driver/codex would t.Skip and go test would print ok having asserted nothing (control-cell rule)" >&2
    exit 1
  fi

  run_go_build() {
    if [ -n "${FLOOR_GO_BUILD_CMD:-}" ]; then
      eval "$FLOOR_GO_BUILD_CMD"
    else
      "$GO_BIN_RESOLVED" build ./...
    fi
  }
  if ! run_phase go_build run_go_build; then
    OVERALL_OK=0
  fi

  run_go_vet() {
    if [ -n "${FLOOR_GO_VET_CMD:-}" ]; then
      eval "$FLOOR_GO_VET_CMD"
    else
      "$GO_BIN_RESOLVED" vet ./...
    fi
  }
  if ! run_phase go_vet run_go_vet; then
    OVERALL_OK=0
  fi

  run_go_crossbuild() {
    if [ -n "${FLOOR_GO_CROSSBUILD_CMD:-}" ]; then
      eval "$FLOOR_GO_CROSSBUILD_CMD"
    else
      in_turns env GOOS=darwin GOARCH=arm64 "$GO_BIN_RESOLVED" build -p "$SHARE" ./... &&
        in_turns env GOOS=linux GOARCH=amd64 "$GO_BIN_RESOLVED" build -p "$SHARE" ./... &&
        in_turns env GOOS=windows GOARCH=amd64 "$GO_BIN_RESOLVED" build -p "$SHARE" ./... &&
        in_turns env GOOS=windows GOARCH=amd64 "$GO_BIN_RESOLVED" vet -p "$SHARE" ./... &&
        in_turns env GOOS=windows GOARCH=arm64 "$GO_BIN_RESOLVED" build -p "$SHARE" ./...
    fi
  }
  export PEER_TEST_GIT_PRESENT="$([ "$NO_GIT" -eq 1 ] && echo 0 || echo 1)"
  run_go_test() {
    if [ -n "${FLOOR_GO_TEST_CMD:-}" ]; then
      eval "$FLOOR_GO_TEST_CMD"
    else
      : "${PEER_TEST_GEMINI_FENCE_PROBES:=0}"
      export PEER_TEST_GEMINI_FENCE_PROBES
      PEER_TEST_REQUIRE_FENCE_PROBES=1 PEER_TEST_CODEX_SANDBOX_PROBES=1 PEER_TEST_REAL_SEAT_BINARIES=1 signed_out home-go python3 -I "$SCRIPT_DIR/go_tests.py" -timeout 40m -json ./...
    fi
  }
  GO_TEST_JSON="$WORKDIR/go_test.json"
  GO_TEST_STDERR="$WORKDIR/go_test.stderr"
  CASSETTE_PKGS=()
  CASSETTE_DISCOVER_RC=0
  if [ -z "${FLOOR_GO_TEST_CASSETTE_CMD:-}" ]; then
    CASSETTE_PKGS_FILE="$WORKDIR/cassette_pkgs.txt"
    CASSETTE_DISCOVER_STDERR="$WORKDIR/cassette_discover.stderr"
    GO_BIN="$GO_BIN_RESOLVED" python3 "$SCRIPT_DIR/cassette_packages.py" "$REPO_ROOT" >"$CASSETTE_PKGS_FILE" 2>"$CASSETTE_DISCOVER_STDERR" || CASSETTE_DISCOVER_RC=$?
    while IFS= read -r pkg; do
      [ -n "$pkg" ] && CASSETTE_PKGS+=("$pkg")
    done <"$CASSETTE_PKGS_FILE"
  fi
  run_go_test_cassette() {
    signed_out home-cassette python3 -I "$SCRIPT_DIR/go_tests.py" -tags cassette -json "${CASSETTE_PKGS[@]}"
  }
  CASSETTE_TEST_JSON="$WORKDIR/cassette_test.json"
  CASSETTE_TEST_STDERR="$WORKDIR/cassette_test.stderr"
  if [ "$SYNTHETIC" -eq 0 ]; then
    start_ahead_of_run_child "$GO_TEST_JSON" "$GO_TEST_STDERR" run_go_test
    start_ahead_of_run_child "$WORKDIR/jest.log" "$WORKDIR/jest.log" run_jest
    start_ahead_of_run_child "$WORKDIR/go_crossbuild.log" "$WORKDIR/go_crossbuild.log" run_go_crossbuild
    [ "${#CASSETTE_PKGS[@]}" -eq 0 ] ||
      start_ahead_of_run_child "$CASSETTE_TEST_JSON" "$CASSETTE_TEST_STDERR" run_go_test_cassette
  fi
  if ! run_phase go_crossbuild run_go_crossbuild; then
    OVERALL_OK=0
  fi
  if run_child "$GO_TEST_JSON" "$GO_TEST_STDERR" run_go_test; then
    GO_TEST_RC=0
  else
    GO_TEST_RC=$?
  fi

  GO_PARSE_JSON="$WORKDIR/go_parse.json"
  python3 "$SCRIPT_DIR/blocked_set.py" go-parse "$GO_TEST_JSON" "$GO_TEST_STDERR" >"$GO_PARSE_JSON"
  GO_OK_COUNT="$(python3 -c "import json; print(json.load(open('$GO_PARSE_JSON'))['go_ok_packages'])")"
  python3 -c "
import json
d = json.load(open('$GO_PARSE_JSON'))
json.dump({'failing_tests': d['failing_tests'], 'failed_build_packages': d['failed_build_packages']}, open('$GO_FAILING_JSON', 'w'))
"
  ENVIRONMENT_ERROR_JSON="$(python3 -c "import json; print(json.dumps(json.load(open('$GO_PARSE_JSON')).get('environment_error')))")"

  if [ "$GO_TEST_RC" -ne 0 ]; then
    GO_TEST_RAW_FAILED=1
    echo "floor: go_test FAILED (rc=$GO_TEST_RC) — tail:" >&2
    python3 -c "import json; sys_tail = json.load(open('$GO_PARSE_JSON'))['human_tail']; print(sys_tail)" 2>/dev/null | tail -40 >&2
    python3 - "$GO_TEST_JSON" >&2 2>/dev/null <<'PYFAIL' || true
import json, sys
out, failed = {}, []
for line in open(sys.argv[1], errors='replace'):
    try:
        ev = json.loads(line)
    except ValueError:
        continue
    test = ev.get('Test')
    if not test:
        continue
    key = (ev.get('Package', ''), test)
    if ev.get('Action') == 'output':
        out.setdefault(key, []).append(ev.get('Output', '').rstrip('\n'))
    elif ev.get('Action') == 'fail' and '/' not in test:
        failed.append(key)
for pkg, test in failed[:10]:
    print(f"floor: go_test failing: {pkg} {test}")
    for text in out.get((pkg, test), [])[-15:]:
        print('    ' + text[:300])
if len(failed) > 10:
    print(f"floor: go_test failing: ... and {len(failed) - 10} more")
PYFAIL
    if [ -z "$EXPECT_BLOCKED" ]; then
      OVERALL_OK=0
    fi
  else
    echo "floor: go_test ok packages=$GO_OK_COUNT" >&2
  fi

  if [ -n "${FLOOR_GO_TEST_CASSETTE_CMD:-}" ]; then
    run_go_test_cassette() { eval "$FLOOR_GO_TEST_CASSETTE_CMD"; }
    if run_phase go_test_cassette run_go_test_cassette; then
      CASSETTE_RC=0
    else
      CASSETTE_RC=$?
    fi
    CASSETTE_RESULT_JSON="$(python3 -c "import json; print(json.dumps({'ok': $([ "$CASSETTE_RC" -eq 0 ] && echo True || echo False), 'status': 'ran', 'packages': [], 'go_ok_packages': 0, 'failing': {'failing_tests': [], 'failed_build_packages': []}}))")"
    if [ "$CASSETTE_RC" -ne 0 ]; then
      CASSETTE_STATUS="failed"
      OVERALL_OK=0
    else
      CASSETTE_STATUS="ok"
    fi
  else
    if [ "$CASSETTE_DISCOVER_RC" -ne 0 ]; then
      echo "floor: go_test_cassette discovery FAILED — tail:" >&2
      tail -20 "$CASSETTE_DISCOVER_STDERR" >&2
      CASSETTE_RESULT_JSON='{"ok": false, "status": "discovery_failed", "packages": [], "go_ok_packages": 0, "failing": {"failing_tests": [], "failed_build_packages": []}}'
      CASSETTE_STATUS="discovery_failed"
      OVERALL_OK=0
    else
      if [ "${#CASSETTE_PKGS[@]}" -eq 0 ]; then
        CASSETTE_CONSTRAINT_FILES="$WORKDIR/cassette_constraint_files.txt"
        find "$REPO_ROOT" -name '*.go' \
          -not -path '*/node_modules/*' -not -path '*/.git/*' -not -path '*/vendor/*' \
          -exec grep -lE '^//go:build.*\bcassette\b' {} + >"$CASSETTE_CONSTRAINT_FILES" 2>/dev/null
        CASSETTE_CONSTRAINT_COUNT="$(wc -l <"$CASSETTE_CONSTRAINT_FILES" | tr -d ' ')"
        if [ "$CASSETTE_CONSTRAINT_COUNT" -gt 0 ]; then
          echo "floor: go_test_cassette — discovery found ZERO packages but $CASSETTE_CONSTRAINT_COUNT file(s) still carry a //go:build cassette constraint (independent positive control) — refusing to pass silently:" >&2
          sed 's/^/floor:   /' "$CASSETTE_CONSTRAINT_FILES" >&2
          CASSETTE_RESULT_JSON="$(python3 -c "import json; print(json.dumps({'ok': False, 'status': 'discovery_contradicts_positive_control', 'packages': [], 'go_ok_packages': 0, 'constraint_file_count': $CASSETTE_CONSTRAINT_COUNT, 'failing': {'failing_tests': [], 'failed_build_packages': []}}))")"
          CASSETTE_STATUS="discovery_contradicts_positive_control"
          OVERALL_OK=0
        else
          echo "floor: go_test_cassette — no cassette-tagged test files found; skipping" >&2
          CASSETTE_RESULT_JSON='{"ok": true, "status": "skipped_no_packages", "packages": [], "go_ok_packages": 0, "constraint_file_count": 0, "failing": {"failing_tests": [], "failed_build_packages": []}}'
          CASSETTE_STATUS="skipped_no_packages"
        fi
      else
        if run_child "$CASSETTE_TEST_JSON" "$CASSETTE_TEST_STDERR" run_go_test_cassette; then
          CASSETTE_RC=0
        else
          CASSETTE_RC=$?
        fi
        CASSETTE_PARSE_JSON="$WORKDIR/cassette_parse.json"
        python3 "$SCRIPT_DIR/blocked_set.py" go-parse "$CASSETTE_TEST_JSON" "$CASSETTE_TEST_STDERR" >"$CASSETTE_PARSE_JSON"
        CASSETTE_RESULT_JSON="$(python3 - "$CASSETTE_PARSE_JSON" "$CASSETTE_PKGS_FILE" "$CASSETTE_RC" <<'PYEOF'
import json, sys

parse_path, pkgs_path, rc = sys.argv[1:4]
with open(parse_path) as f:
    parse = json.load(f)
with open(pkgs_path) as f:
    pkgs = [line.strip() for line in f if line.strip()]
result = {
    'ok': int(rc) == 0,
    'status': 'ran',
    'packages': pkgs,
    'go_ok_packages': parse['go_ok_packages'],
    'failing': {
        'failing_tests': parse['failing_tests'],
        'failed_build_packages': parse['failed_build_packages'],
    },
}
print(json.dumps(result, sort_keys=True))
PYEOF
)"
        if [ "$CASSETTE_RC" -ne 0 ]; then
          echo "floor: go_test_cassette FAILED (rc=$CASSETTE_RC) — tail:" >&2
          tail -40 "$CASSETTE_TEST_STDERR" >&2
          CASSETTE_STATUS="failed"
          OVERALL_OK=0
        else
          echo "floor: go_test_cassette ok packages=${#CASSETTE_PKGS[@]}" >&2
          CASSETTE_STATUS="ok"
        fi
      fi
    fi
  fi
else
  echo "floor: no go.mod under $REPO_ROOT — skipping go build/vet/test" >&2
fi

AGY_PIN_NAME="agy-pin-drift"
AGY_CEILING_PATH="$REPO_ROOT/internal/peer/driver/gemini/ceiling.go"
AGY_VERSIONCHECK_PATH="$REPO_ROOT/internal/peer/driver/gemini/versioncheck.go"
AGY_WINDOWS_PATH="$REPO_ROOT/internal/peer/driver/gemini/ceiling_winplatform.go"
AGY_PIN=""
AGY_PIN_INSTALLED=""
AGY_PIN_STATUS=""

if [ "$SYNTHETIC" -eq 1 ] || [ "$GO_PRESENT" -eq 0 ]; then
  AGY_PIN_STATUS="not_applicable"
  echo "floor: $AGY_PIN_NAME not applicable — synthetic run or no go.mod under $REPO_ROOT" >&2
elif [ ! -f "$AGY_CEILING_PATH" ]; then
  AGY_PIN_STATUS="unmeasured"
  echo "floor: $AGY_PIN_NAME WARN — unmeasured: a real repo (go.mod present) with no gemini driver (ceiling.go) under $REPO_ROOT; cannot confirm no drift (advisory, does not fail the floor)" >&2
else
	AGY_PIN_PLATFORM="${FLOOR_TEST_AGY_PIN_PLATFORM:-$("$GO_BIN_RESOLVED" env GOHOSTOS 2>/dev/null || true)}"
	AGY_PIN_PATH="$AGY_CEILING_PATH"
	AGY_PIN_DECLARATION="agyVersionMeasured"
	case "$AGY_PIN_PLATFORM" in
		linux)
			AGY_PIN_PATH="$AGY_VERSIONCHECK_PATH"
			AGY_PIN_DECLARATION="agyVersionMeasuredLinux"
			;;
		windows)
			AGY_PIN_PATH="$AGY_WINDOWS_PATH"
			AGY_PIN_DECLARATION="agyVersionMeasuredWindows"
			;;
	esac
	if [ ! -f "$AGY_PIN_PATH" ]; then
		AGY_PIN_PATH="$AGY_CEILING_PATH"
	fi
	AGY_PIN="$(grep -o "$AGY_PIN_DECLARATION  *= \"[^\"]*\"" "$AGY_PIN_PATH" | head -1 | sed -E 's/.*"([^"]*)"/\1/')"
  if [ -z "$AGY_PIN" ]; then
    AGY_PIN_STATUS="unmeasured"
		echo "floor: $AGY_PIN_NAME WARN — unmeasured: could not extract $AGY_PIN_DECLARATION for $AGY_PIN_PLATFORM (advisory, does not fail the floor)" >&2
  elif [ -n "${PEER_AGY_BIN:-}" ] && { case "$PEER_AGY_BIN" in /*) false ;; *) true ;; esac || [ ! -x "$PEER_AGY_BIN" ]; }; then
    AGY_PIN_STATUS="unmeasured"
    echo "floor: $AGY_PIN_NAME WARN — unmeasured: PEER_AGY_BIN=$PEER_AGY_BIN is not an absolute path to an executable; drift against pin $AGY_PIN cannot be checked (no PATH fallback; advisory, does not fail the floor)" >&2
  elif [ -z "${PEER_AGY_BIN:-}" ] && ! command -v agy >/dev/null 2>&1; then
    AGY_PIN_STATUS="unmeasured"
    echo "floor: $AGY_PIN_NAME WARN — unmeasured: agy not on PATH and PEER_AGY_BIN unset; drift against pin $AGY_PIN cannot be checked (advisory, does not fail the floor)" >&2
  else
    AGY_PIN_BIN="${PEER_AGY_BIN:-agy}"
    AGY_PIN_RAW="$("$AGY_PIN_BIN" --version 2>/dev/null)"
    AGY_PIN_RC=$?
    AGY_PIN_INSTALLED="$(printf '%s' "$AGY_PIN_RAW" | tr -d '\r' | head -1 | sed -E 's/^agy //; s/^v//; s/[[:space:]].*$//')"
    if [ "$AGY_PIN_RC" -ne 0 ] || [ -z "$AGY_PIN_INSTALLED" ]; then
      AGY_PIN_STATUS="unmeasured"
      AGY_PIN_INSTALLED=""
      echo "floor: $AGY_PIN_NAME WARN — unmeasured: agy is on PATH but \`agy --version\` failed or printed nothing (rc=$AGY_PIN_RC); drift against pin $AGY_PIN cannot be checked (advisory, does not fail the floor)" >&2
    elif [ "$AGY_PIN_INSTALLED" = "$AGY_PIN" ]; then
      AGY_PIN_STATUS="ok"
      echo "floor: $AGY_PIN_NAME ok (agy $AGY_PIN_INSTALLED matches pin)" >&2
    else
      AGY_PIN_STATUS="drift"
      echo "floor: $AGY_PIN_NAME WARN — installed agy is \"$AGY_PIN_INSTALLED\" but agyVersionMeasured (ceiling.go) is pinned to \"$AGY_PIN\" (disclosed honor-degrade, advisory, does not fail the floor)" >&2
    fi
  fi
fi
AGY_PIN_DRIFT_JSON="$(python3 -c "
import json, sys
name, status, pin, installed = sys.argv[1:5]
print(json.dumps({'name': name, 'status': status, 'pin': (pin or None), 'installed': (installed or None)}))
" "$AGY_PIN_NAME" "$AGY_PIN_STATUS" "$AGY_PIN" "$AGY_PIN_INSTALLED")"

export PEER_TEST_GIT_PRESENT="$([ "$NO_GIT" -eq 1 ] && echo 0 || echo 1)"

if run_child "$WORKDIR/jest.log" "$WORKDIR/jest.log" run_jest; then
  JEST_RC=0
else
  JEST_RC=$?
fi

JEST_SUITES_LINE="$(grep -E '^Test Suites:' "$WORKDIR/jest.log" | tail -1 || true)"
JEST_TESTS_LINE="$(grep -E '^Tests:' "$WORKDIR/jest.log" | tail -1 || true)"
JEST_SUITES="$(echo "$JEST_SUITES_LINE" | grep -oE '[0-9]+ passed' | head -1 | grep -oE '[0-9]+' || true)"
JEST_TESTS="$(echo "$JEST_TESTS_LINE" | grep -oE '[0-9]+ passed' | head -1 | grep -oE '[0-9]+' || true)"
JEST_SUITES_SKIPPED="$(echo "$JEST_SUITES_LINE" | grep -oE '[0-9]+ skipped' | head -1 | grep -oE '[0-9]+' || true)"
JEST_TESTS_SKIPPED="$(echo "$JEST_TESTS_LINE" | grep -oE '[0-9]+ skipped' | head -1 | grep -oE '[0-9]+' || true)"
JEST_SUITES="${JEST_SUITES:-0}"
JEST_TESTS="${JEST_TESTS:-0}"
JEST_SUITES_SKIPPED="${JEST_SUITES_SKIPPED:-0}"
JEST_TESTS_SKIPPED="${JEST_TESTS_SKIPPED:-0}"

JEST_COUNT_WITNESS="$(python3 - "$JEST_JSON" "$JEST_SUITES" "$JEST_TESTS" "$JEST_SUITES_SKIPPED" "$JEST_TESTS_SKIPPED" <<'PYEOF' 2>/dev/null || true
import json, sys

path, suites, tests, suites_skipped, tests_skipped = sys.argv[1:6]
try:
    with open(path) as fh:
        data = json.load(fh)
except Exception as exc:
    print("SKIP jest.json unavailable or unparseable (%s)" % type(exc).__name__)
    raise SystemExit(0)

pairs = [
    ("jest_suites",         suites,         data.get("numPassedTestSuites")),
    ("jest_tests",          tests,          data.get("numPassedTests")),
    ("jest_suites_skipped", suites_skipped, data.get("numPendingTestSuites")),
    ("jest_tests_skipped",  tests_skipped,  data.get("numPendingTests")),
]

disagreements = []
for name, from_log, from_json in pairs:
    if from_json is None:
        print("SKIP jest.json has no field backing %s" % name)
        raise SystemExit(0)
    if int(from_log) != int(from_json):
        disagreements.append("%s (log=%s jest.json=%s)" % (name, from_log, from_json))

if disagreements:
    print("DISAGREE " + "; ".join(disagreements))
else:
    print("AGREE")
PYEOF
)"

case "$JEST_COUNT_WITNESS" in
  AGREE)
    : ;;
  DISAGREE*)
    echo "floor: jest counts disagree with jest.json — ${JEST_COUNT_WITNESS#DISAGREE }" >&2
    echo "floor: the summary line parsed from jest.log is not this run's (see NOTE 562 in floor.sh); refusing to emit counts that downstream reconciliation trusts verbatim" >&2
    exit 1 ;;
  SKIP*)
    echo "floor: count cross-check stood down — ${JEST_COUNT_WITNESS#SKIP }" >&2 ;;
  *)
    echo "floor: count cross-check produced no usable answer; continuing on the log-parsed counts alone" >&2 ;;
esac

JEST_RAW_FAILED=0
if [ "$JEST_RC" -ne 0 ]; then
  JEST_RAW_FAILED=1
  echo "floor: jest FAILED (rc=$JEST_RC) — tail:" >&2
  tail -20 "$WORKDIR/jest.log" >&2
  if [ -z "$EXPECT_BLOCKED" ]; then
    OVERALL_OK=0
  fi
else
  echo "floor: jest ok suites=$JEST_SUITES tests=$JEST_TESTS skipped_suites=$JEST_SUITES_SKIPPED skipped_tests=$JEST_TESTS_SKIPPED" >&2
fi

MANIFEST_JSON="$WORKDIR/manifest.json"
python3 - "$JEST_JSON" "$GO_OK_COUNT" "$JEST_SUITES" "$JEST_TESTS" "$JEST_SUITES_SKIPPED" "$JEST_TESTS_SKIPPED" "$REPO_ROOT" >"$MANIFEST_JSON" <<'PYEOF'
import json, sys, hashlib

jest_json_path, go_ok, jsuites, jtests, jsuites_skipped, jtests_skipped, repo_root = sys.argv[1:8]

suites = {}
try:
    with open(jest_json_path) as f:
        d = json.load(f)
    for tr in d.get('testResults', []):
        name = tr.get('name', '')
        if name.startswith(repo_root + '/'):
            name = name[len(repo_root) + 1:]
        passing = sum(1 for a in tr.get('assertionResults', []) if a.get('status') == 'passed')
        suites[name] = passing
except (FileNotFoundError, json.JSONDecodeError):
    pass

manifest = {
    'go_ok_packages': int(go_ok),
    'jest_suites': int(jsuites),
    'jest_tests': int(jtests),
    'jest_suites_skipped': int(jsuites_skipped),
    'jest_tests_skipped': int(jtests_skipped),
    'suites': suites,
}
canon = json.dumps(manifest, sort_keys=True, separators=(',', ':'))
manifest['digest'] = hashlib.sha256(canon.encode()).hexdigest()
print(json.dumps(manifest, indent=2, sort_keys=True))
PYEOF

if [ -n "$EMIT_MANIFEST" ]; then
  cp "$MANIFEST_JSON" "$EMIT_MANIFEST"
  echo "floor: wrote manifest to $EMIT_MANIFEST" >&2
fi

FAILING_JSON="$(python3 - "$JEST_JSON" "$GO_FAILING_JSON" "$REPO_ROOT" "$JEST_RC" <<'PYEOF'
import json, sys

jest_json_path, go_failing_path, repo_root, jest_rc = sys.argv[1:5]

# A stamp is a receipt, not a log: cap the lists so a catastrophic run cannot
# produce an unbounded artifact, but never drop silently — the totals and the
# truncated flags are always present (spec: no silent caps).
CAP = 100

jest_failing = []
jest_source = 'jest.json'
try:
    with open(jest_json_path) as f:
        d = json.load(f)
    for tr in d.get('testResults', []):
        name = tr.get('name', '')
        if name.startswith(repo_root + '/'):
            name = name[len(repo_root) + 1:]
        failed = [a for a in tr.get('assertionResults', []) if a.get('status') == 'failed']
        for a in failed:
            jest_failing.append({
                'suite': name,
                'test': a.get('fullName') or a.get('title') or '<unnamed>',
            })
        # A suite can fail with zero failing assertions — an import-time or
        # compile-time error means no test ever ran. Naming the suite is the
        # whole point here, so this case must not vanish.
        if not failed and tr.get('status') == 'failed':
            jest_failing.append({
                'suite': name,
                'test': None,
                'note': 'suite failed before any assertion ran (import- or setup-time error)',
            })
except FileNotFoundError:
    jest_source = 'unavailable: jest.json was not written'
except json.JSONDecodeError:
    jest_source = 'unavailable: jest.json could not be parsed'

go_failing = []
go_build = []
try:
    with open(go_failing_path) as f:
        g = json.load(f)
    go_failing = g.get('failing_tests') or []
    go_build = g.get('failed_build_packages') or []
except (FileNotFoundError, json.JSONDecodeError):
    pass

out = {
    'jest': jest_failing[:CAP],
    'jest_total': len(jest_failing),
    'jest_truncated': len(jest_failing) > CAP,
    'jest_source': jest_source,
    'go': go_failing[:CAP],
    'go_total': len(go_failing),
    'go_truncated': len(go_failing) > CAP,
    'go_failed_build_packages': go_build,
    # jest exited non-zero but named no failing test and its JSON parsed
    # fine. That is a real state (config error, worker crash, bad CLI flag)
    # and the honest thing is to say so rather than emit an empty list that
    # reads as "nothing failed".
    'jest_unexplained': jest_rc != '0' and not jest_failing and jest_source == 'jest.json',
}
print(json.dumps(out, sort_keys=True))
PYEOF
)"

EXPECT_INPUT_JSON="$MANIFEST_JSON"
FENCE_RESULT_JSON="null"

if [ -n "$EMIT_BLOCKED" ]; then
  if ! python3 "$SCRIPT_DIR/blocked_set.py" emit \
      --repo-root "$REPO_ROOT" --sha "$SHA" --platform "$PLATFORM" \
      --jest-json "$JEST_JSON" --go-failing "$GO_FAILING_JSON" \
      --seat "$SEAT_NAME" --out "$EMIT_BLOCKED"; then
    echo "floor: --emit-blocked failed" >&2
    exit 2
  fi
  echo "floor: wrote blocked-set scaffold to $EMIT_BLOCKED — every entry's \"cause\" is empty; fill it in by hand (spec §3.2) before using it with --expect-blocked" >&2
fi

if [ -n "$EXPECT_BLOCKED" ]; then
  RECONCILE_OUT="$WORKDIR/reconcile.json"
  RECONCILE_STDERR="$WORKDIR/reconcile.stderr"
  ALLOW_FLAG=()
  [ "$ALLOW_BLOCKED_RECOVERED" -eq 1 ] && ALLOW_FLAG=(--allow-blocked-recovered)
  python3 "$SCRIPT_DIR/blocked_set.py" reconcile \
    --manifest "$EXPECT_BLOCKED" --canonical "$EXPECT_ARG" --base "$BASE_REF" \
    --repo-root "$REPO_ROOT" --jest-json "$JEST_JSON" --go-failing "$GO_FAILING_JSON" \
    --observed-manifest "$MANIFEST_JSON" ${ALLOW_FLAG[@]+"${ALLOW_FLAG[@]}"} \
    >"$RECONCILE_OUT" 2>"$RECONCILE_STDERR"
  RECONCILE_RC=$?
  cat "$RECONCILE_STDERR" >&2

  if [ "$RECONCILE_RC" -eq 2 ]; then
    exit 2
  fi

  FENCE_RESULT_JSON="$(python3 -c "import json; print(json.dumps(json.load(open('$RECONCILE_OUT'))['fence']))")"

  if [ "$RECONCILE_RC" -ne 0 ]; then
    OVERALL_OK=0
  else
    RECONCILED_MANIFEST="$WORKDIR/reconciled_manifest.json"
    python3 -c "import json; json.dump(json.load(open('$RECONCILE_OUT'))['reconciled_manifest'], open('$RECONCILED_MANIFEST', 'w'))"
    EXPECT_INPUT_JSON="$RECONCILED_MANIFEST"
  fi
fi

EXPECT_OK=1
EXPECT_RESULT_JSON="null"
if [ -n "$EXPECT_ARG" ]; then
  if [[ "$EXPECT_ARG" =~ ^[0-9]+$ ]]; then
    if [ "$JEST_TESTS" -ne "$EXPECT_ARG" ]; then
      EXPECT_OK=0
      echo "floor: --expect mismatch — jest_tests: expected $EXPECT_ARG got $JEST_TESTS" >&2
    fi
    EXPECT_RESULT_JSON="$(python3 -c "import json; print(json.dumps({'mode':'scalar','ok': $([ $EXPECT_OK -eq 1 ] && echo True || echo False),'expected':$EXPECT_ARG,'got':$JEST_TESTS}))")"
  else
    if [ ! -f "$EXPECT_ARG" ]; then
      echo "floor: --expect manifest not found: $EXPECT_ARG" >&2
      exit 2
    fi
    EXPECT_DIFF_JSON="$WORKDIR/expect_diff.json"
    python3 - "$EXPECT_ARG" "$EXPECT_INPUT_JSON" >"$EXPECT_DIFF_JSON" <<'PYEOF'
import json, sys

expect_path, got_path = sys.argv[1], sys.argv[2]
with open(expect_path) as f:
    exp = json.load(f)
with open(got_path) as f:
    got = json.load(f)

dims = ['go_ok_packages', 'jest_suites', 'jest_tests', 'jest_suites_skipped', 'jest_tests_skipped']
dim_failures = []
for d in dims:
    e = exp.get(d)
    g = got.get(d)
    if e is not None and e != g:
        dim_failures.append({'dimension': d, 'expected': e, 'got': g})

exp_suites = exp.get('suites', {})
got_suites = got.get('suites', {})
suite_diff = []
for name in sorted(set(exp_suites) | set(got_suites)):
    e = exp_suites.get(name)
    g = got_suites.get(name)
    if e is None and g is not None:
        suite_diff.append({'op': 'added', 'suite': name, 'tests': g})
    elif e is not None and g is None:
        suite_diff.append({'op': 'removed', 'suite': name, 'tests': e})
    elif e != g:
        suite_diff.append({'op': 'changed', 'suite': name, 'from': e, 'to': g})

ok = (not dim_failures) and (not suite_diff)
result = {'mode': 'manifest', 'ok': ok, 'dimension_failures': dim_failures, 'suite_diff': suite_diff}
print(json.dumps(result, indent=2, sort_keys=True))

for f in dim_failures:
    print(f"floor: --expect mismatch — {f['dimension']}: expected {f['expected']} got {f['got']}", file=sys.stderr)
for s in suite_diff:
    if s['op'] == 'added':
        print(f"floor: --expect diff — + {s['suite']} (+{s['tests']})", file=sys.stderr)
    elif s['op'] == 'removed':
        print(f"floor: --expect diff — - {s['suite']} (-{s['tests']})", file=sys.stderr)
    else:
        print(f"floor: --expect diff — ~ {s['suite']} ({s['from']}->{s['to']})", file=sys.stderr)
PYEOF
    cat "$EXPECT_DIFF_JSON" >&2
    EXPECT_RESULT_JSON="$(cat "$EXPECT_DIFF_JSON")"
    EXPECT_OK="$(python3 -c "import json; print('1' if json.load(open('$EXPECT_DIFF_JSON'))['ok'] else '0')")"
  fi
  if [ "$EXPECT_OK" -eq 0 ]; then
    OVERALL_OK=0
  fi
fi

EXPECT_MIN_RESULT_JSON="null"
if [ -n "$EXPECT_MIN_ARG" ]; then
  if [ ! -f "$EXPECT_MIN_ARG" ]; then
    echo "floor: --expect-min baseline not found: $EXPECT_MIN_ARG" >&2
    exit 2
  fi
  ARM="git"
  [ "$NO_GIT" -eq 1 ] && ARM="nogit"
  EXPECT_MIN_DIFF_JSON="$WORKDIR/expect_min_diff.json"
  python3 - "$EXPECT_MIN_ARG" "$EXPECT_INPUT_JSON" "$ARM" >"$EXPECT_MIN_DIFF_JSON" <<'PYEOF'
import json, sys

baseline_path, got_path, arm = sys.argv[1], sys.argv[2], sys.argv[3]
with open(baseline_path) as f:
    baseline = json.load(f)
with open(got_path) as f:
    got = json.load(f)

env = (baseline.get('environments') or {}).get(arm)
if env is None:
    print(json.dumps({'mode': 'expect-min', 'ok': False, 'error': f'no "{arm}" arm in {baseline_path}'}, indent=2, sort_keys=True))
    print(f'floor: --expect-min: baseline {baseline_path} has no "{arm}" arm', file=sys.stderr)
    sys.exit(2)

slack = baseline.get('slack', {})
dims_bracketed = ['go_ok_packages', 'jest_suites', 'jest_tests']
dims_exact = ['jest_suites_skipped', 'jest_tests_skipped']
dim_failures = []

for d in dims_bracketed:
    e = env.get(d)
    if e is None:
        continue
    g = got.get(d)
    if g < e:
        dim_failures.append({'dimension': d, 'reason': 'below floor', 'floor': e, 'got': g})
        continue
    s = slack.get(d, 0)
    ceiling = e + s
    if g > ceiling:
        dim_failures.append({'dimension': d, 'reason': 'the pin is stale, not the tree', 'floor': e, 'ceiling': ceiling, 'got': g})

for d in dims_exact:
    e = env.get(d)
    if e is None:
        continue
    g = got.get(d)
    if g != e:
        dim_failures.append({'dimension': d, 'reason': 'exact skip-count mismatch', 'expected': e, 'got': g})

exp_suites = env.get('suites', {})
got_suites = got.get('suites', {})
suite_diff = []
for name, e in exp_suites.items():
    g = got_suites.get(name)
    if g is None:
        suite_diff.append({'op': 'removed', 'suite': name, 'tests': e})
    elif g < e:
        suite_diff.append({'op': 'decreased', 'suite': name, 'from': e, 'to': g})

ok = (not dim_failures) and (not suite_diff)
result = {'mode': 'expect-min', 'ok': ok, 'arm': arm, 'dimension_failures': dim_failures, 'suite_diff': suite_diff}
print(json.dumps(result, indent=2, sort_keys=True))

for f in dim_failures:
    if f['reason'] == 'below floor':
        print(f"floor: --expect-min mismatch — {f['dimension']}: floor {f['floor']} got {f['got']}", file=sys.stderr)
    elif f['reason'] == 'the pin is stale, not the tree':
        print(f"floor: --expect-min mismatch — {f['dimension']}: {f['got']} is more than the pin's slack above the floor {f['floor']} (ceiling {f['ceiling']}) — the pin is stale, not the tree", file=sys.stderr)
    else:
        print(f"floor: --expect-min mismatch — {f['dimension']}: expected exactly {f['expected']} got {f['got']}", file=sys.stderr)
for s in suite_diff:
    if s['op'] == 'removed':
        print(f"floor: --expect-min diff — suite removed: {s['suite']} (was {s['tests']})", file=sys.stderr)
    else:
        print(f"floor: --expect-min diff — suite decreased: {s['suite']} ({s['from']}->{s['to']})", file=sys.stderr)
PYEOF
  EXPECT_MIN_RC=$?
  if [ "$EXPECT_MIN_RC" -eq 2 ]; then
    exit 2
  fi
  cat "$EXPECT_MIN_DIFF_JSON" >&2
  EXPECT_MIN_RESULT_JSON="$(cat "$EXPECT_MIN_DIFF_JSON")"
  EXPECT_MIN_OK="$(python3 -c "import json; print('1' if json.load(open('$EXPECT_MIN_DIFF_JSON'))['ok'] else '0')")"
  if [ "$EXPECT_MIN_OK" -eq 0 ]; then
    OVERALL_OK=0
  fi
fi

MUTATION_RESULT_JSON="null"
if [ "$REQUIRE_MUTATION_PROOF" -eq 1 ]; then
  if [ -z "$BASE_REF" ]; then
    echo "floor: --require-mutation-proof requires --base <ref>" >&2
    exit 2
  fi
  if [ "$SYNTHETIC" -eq 1 ]; then
    echo "floor: --require-mutation-proof refused — this run is synthetic (a FLOOR_*_CMD override is set); a synthetic run cannot prove anything (§V8)" >&2
    MUTATION_RESULT_JSON='{"ok": false, "error": "refused: synthetic run"}'
    OVERALL_OK=0
  elif [ "$DIRTY" = "1" ]; then
    echo "floor: --require-mutation-proof refused — working tree is dirty; a stamp taken over uncommitted work is not a claim about a sha" >&2
    MUTATION_RESULT_JSON='{"ok": false, "error": "refused: dirty tree"}'
    OVERALL_OK=0
  else
    MUTATION_ENGINE_OUT="$WORKDIR/mutation_result.json"
    if run_child "$MUTATION_ENGINE_OUT" "$WORKDIR/mutation_engine.stderr" "$SCRIPT_DIR/signed-out.sh" --report-only "$WORKDIR/home-mutants" python3 "$SCRIPT_DIR/mutate_engine.py" "$BASE_REF" "$REPO_ROOT" "$WORKDIR" "$MUTATE_JEST_CMD" "$ALLOW_NO_NEW_TESTS" "$MUTATE_GO_CMD"; then
      ENGINE_RC=0
    else
      ENGINE_RC=$?
    fi
    cat "$WORKDIR/mutation_engine.stderr" >&2
    cat "$MUTATION_ENGINE_OUT" >&2
    if [ "$ENGINE_RC" -eq 3 ]; then
      echo "floor: CRITICAL — mutation engine could not restore a mutated file. Check 'git -C $REPO_ROOT status' NOW." >&2
      exit 3
    fi
    MUTATION_RESULT_JSON="$(cat "$MUTATION_ENGINE_OUT")"
    if [ "$ENGINE_RC" -ne 0 ]; then
      OVERALL_OK=0
    fi
  fi
fi

if [ "$REQUIRE_MUTATION_PROOF" -eq 1 ]; then
  MUTATION_RESULT_JSON="$(printf '%s' "$MUTATION_RESULT_JSON" | python3 -c "
import json, sys
d = json.loads(sys.stdin.read())
if isinstance(d, dict):
    d.setdefault('cache_hits', 0)
print(json.dumps(d, sort_keys=True))
")"
fi

if [ "$WRITE_STAMP" -eq 1 ]; then
  mkdir -p "$(dirname -- "$STAMP_PATH")"
fi

STAMP_JSON="$(python3 - "$SHA" "$SHA_SOURCE" "$DIRTY" "$PLATFORM" "$SYNTHETIC" "$OVERALL_OK" "$MANIFEST_JSON" "$ALLOW_NO_NEW_TESTS" "$GO_PRESENT" <<'PYEOF'
import json, sys

sha, sha_source, dirty, platform, synthetic, overall_ok, manifest_path, allow_no_new_tests, go_present = sys.argv[1:10]

with open(manifest_path) as f:
    manifest = json.load(f)

dirty_value = {'0': False, '1': True, 'null': None}[dirty]

stamp = {
    'sha': sha if sha else None,
    'sha_source': sha_source,
    'dirty': dirty_value,
    'platform': platform,
    'synthetic': synthetic == '1',
    'allow_no_new_tests': allow_no_new_tests == '1',
    'go_present': go_present == '1',
    'counts': {
        'go_ok_packages': manifest['go_ok_packages'],
        'jest_suites': manifest['jest_suites'],
        'jest_tests': manifest['jest_tests'],
        'jest_suites_skipped': manifest['jest_suites_skipped'],
        'jest_tests_skipped': manifest['jest_tests_skipped'],
    },
    'manifest_digest': manifest['digest'],
    'ok': overall_ok == '1',
}
print(json.dumps(stamp, indent=2, sort_keys=True))
PYEOF
)"

STAMP_PARTS="$WORKDIR/stamp-parts"
mkdir -p "$STAMP_PARTS"
i=0
for part in "$STAMP_JSON" "$EXPECT_RESULT_JSON" "$EXPECT_MIN_RESULT_JSON" "$MUTATION_RESULT_JSON" "$FENCE_RESULT_JSON" "$ENVIRONMENT_ERROR_JSON" "$FAILING_JSON" "$AGY_PIN_DRIFT_JSON" "$MUTATION_ANCHORS_RESULT_JSON" "$CASSETTE_RESULT_JSON"; do
  i=$((i + 1))
  printf '%s' "$part" >"$STAMP_PARTS/$i.json"
done
STAMP_JSON="$(python3 -c "
import json, sys
parts = [json.load(open(sys.argv[1] + '/' + str(n) + '.json')) for n in range(1, 11)]
stamp, expect, expect_min, mutation, fence, env_err, failing, agy_pin_drift, mutation_anchors, cassette = parts
stamp['expect'] = expect
stamp['expect_min'] = expect_min
stamp['mutation_proof'] = mutation
stamp['fence'] = fence
stamp['environment_error'] = env_err
stamp['failing'] = failing
stamp['agy_pin_drift'] = agy_pin_drift
stamp['mutation_anchors'] = mutation_anchors
stamp['cassette'] = cassette
print(json.dumps(stamp, indent=2, sort_keys=True))
" "$STAMP_PARTS")"

if [ "$WRITE_STAMP" -eq 1 ]; then
  echo "$STAMP_JSON" >"$STAMP_PATH"
fi

echo "floor: seconds ${PHASE_SECONDS:-none}" >&2
if [ "$JSON_MODE" -eq 1 ]; then
  echo "$STAMP_JSON"
else
  echo "floor: FLOOR $([ "$OVERALL_OK" -eq 1 ] && echo ok || echo FAILED) sha=${SHA:-<none>} dirty=$DIRTY synthetic=$SYNTHETIC go_pkgs=$GO_OK_COUNT jest_suites=$JEST_SUITES jest_tests=$JEST_TESTS jest_skipped_suites=$JEST_SUITES_SKIPPED jest_skipped_tests=$JEST_TESTS_SKIPPED agy_pin_drift=$AGY_PIN_STATUS mutation_anchors=$MUTATION_ANCHORS_STATUS cassette=$CASSETTE_STATUS"
  if [ "$WRITE_STAMP" -eq 1 ]; then
    echo "floor: stamp written to $STAMP_PATH"
  else
    echo "floor: no stamp written — --no-git with no --sha and no --stamp cannot name what it measured (an unattributed run may gate, but may not issue a receipt)"
  fi
fi

[ "$OVERALL_OK" -eq 1 ] && exit 0 || exit 1
