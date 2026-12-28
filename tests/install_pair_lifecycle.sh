#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
TMP_BASE="${TMPDIR:-/tmp}"
TEMP_ROOT="$(mktemp -d "${TMP_BASE%/}/peer-sample0203-install-pair.XXXXXX")"
TEMP_ROOT="$(cd "$TEMP_ROOT" && pwd)"
LOG_DIR="$TEMP_ROOT/logs"
GO_CACHE="$TEMP_ROOT/go-build-cache"
GO_TMP="$TEMP_ROOT/go-tmp"
CURRENT_TREE="$TEMP_ROOT/current"
A29_TREE="$TEMP_ROOT/a29"

cleanup() {
  rm -rf -- "$TEMP_ROOT"
}
trap cleanup EXIT HUP INT TERM

mkdir -p "$LOG_DIR" "$GO_CACHE" "$GO_TMP"

show_log() {
  local log="$1"
  cat "$log" >&2
}

clone_tree() {
  local tree="$1"
  local log="$2"

  if ! git clone --quiet --no-hardlinks "$REPO_ROOT" "$tree" >"$log" 2>&1; then
    show_log "$log"
    return 1
  fi
}

tag_tree() {
  local tree="$1"
  local tag="$2"
  local log="$3"

  if ! git -C "$tree" tag "$tag" >"$log" 2>&1; then
    show_log "$log"
    return 1
  fi
}

run_make_logged() {
  local tree="$1"
  local bindir="$2"
  local log="$3"
  local target="$4"

  (
    cd "$tree"
    # An untracked injected file makes Go's automatic VCS metadata vary even
    # though this Makefile's explicit release stamp is unchanged. Disable
    # that unrelated metadata so the pair-hash assertions test publication,
    # not Go's ambient checkout status.
    GOPROXY=off GOSUMDB=off GOFLAGS=-buildvcs=false GOCACHE="$GO_CACHE" GOTMPDIR="$GO_TMP" TMPDIR="$GO_TMP" \
      make "$target" BINDIR="$bindir"
  ) >"$log" 2>&1
}

run_install() {
  local tree="$1"
  local bindir="$2"
  local log="$3"

  if run_make_logged "$tree" "$bindir" "$log" install; then
    return 0
  fi

  # BINDIR is deliberately outside PATH. The Makefile publishes both files
  # before this advisory resolution check, so its expected non-zero exit is
  # accepted only when the explicit diagnostic proves that was the reason.
  if rg -q --fixed-strings "INSTALLED BUT NOT RESOLVED" "$log"; then
    return 0
  fi

  show_log "$log"
  return 1
}

sha() { shasum -a 256 "$1" | awk '{print $1}'; }

run_lifecycle() {
  local label="$1"
  local tree="$2"
  local expected_failures="$3"
  local bindir="$TEMP_ROOT/$label-bindir"
  local broken_file="$tree/cmd/peer-setup/zz_samp0203_test_inject.go"
  local pass=0
  local fail=0
  local -a fail_lines=()

  check() {
    local desc="$1"
    shift
    if "$@"; then
      echo "ok   - $desc"
      pass=$((pass + 1))
    else
      echo "FAIL - $desc"
      fail=$((fail + 1))
      fail_lines+=("$desc")
    fi
  }

  mkdir -p "$bindir"
  if [ -e "$broken_file" ]; then
    echo "install_pair_lifecycle.sh: scratch clone unexpectedly contains $broken_file" >&2
    return 1
  fi

  echo "== $label: baseline install (establishes the first matching pair) =="
  run_install "$tree" "$bindir" "$LOG_DIR/$label-install-1.log"
  check "peer published" test -e "$bindir/peer"
  check "peer-setup published" test -e "$bindir/peer-setup"
  check "no peer.prev yet" test ! -e "$bindir/peer.prev"
  check "no peer-setup.prev yet" test ! -e "$bindir/peer-setup.prev"

  local baseline_peer_sha
  local baseline_setup_sha
  local baseline_peer_version
  local baseline_setup_version
  baseline_peer_sha="$(sha "$bindir/peer")"
  baseline_setup_sha="$(sha "$bindir/peer-setup")"
  baseline_peer_version="$("$bindir/peer" version --json)"
  baseline_setup_version="$("$bindir/peer-setup" version --json)"
  echo "baseline peer sha256:       $baseline_peer_sha"
  echo "baseline peer-setup sha256: $baseline_setup_sha"
  check "baseline versions match (same commit stamp)" \
    test "$(echo "$baseline_peer_version" | sed 's/.*"commit":"\([^"]*\)".*/\1/')" = \
         "$(echo "$baseline_setup_version" | sed 's/.*"commit":"\([^"]*\)".*/\1/')"

  echo "unrelated" > "$bindir/unrelated-file"

  echo
  echo "== $label: injected failure: peer-setup fails to build on a re-install attempt =="
  cat > "$broken_file" <<'EOF'
package main

this is not valid go
EOF
  local install_rc
  set +e
  run_make_logged "$tree" "$bindir" "$LOG_DIR/$label-install-2.log" install
  install_rc=$?
  set -e
  check "install exits non-zero on injected peer-setup build failure" test "$install_rc" -ne 0
  check "peer hash unchanged after injected failure (no mixed pair)" \
    test "$(sha "$bindir/peer")" = "$baseline_peer_sha"
  check "peer-setup hash unchanged after injected failure" \
    test "$(sha "$bindir/peer-setup")" = "$baseline_setup_sha"
  check "injected failure created no peer.prev (nothing was touched)" \
    test ! -e "$bindir/peer.prev"
  check "injected failure created no peer-setup.prev (nothing was touched)" \
    test ! -e "$bindir/peer-setup.prev"
  rm -f "$broken_file"

  echo
  echo "== $label: second successful install (creates a .prev pair for rollback) =="
  run_install "$tree" "$bindir" "$LOG_DIR/$label-install-3.log"
  check "peer.prev holds the prior (baseline) peer" \
    test "$(sha "$bindir/peer.prev")" = "$baseline_peer_sha"
  check "peer-setup.prev holds the prior (baseline) peer-setup" \
    test "$(sha "$bindir/peer-setup.prev")" = "$baseline_setup_sha"

  echo
  echo "== $label: rollback: restores the matching prior pair, not peer alone =="
  if ! run_make_logged "$tree" "$bindir" "$LOG_DIR/$label-rollback.log" uninstall-rollback; then
    show_log "$LOG_DIR/$label-rollback.log"
    return 1
  fi
  check "rollback restored peer to the prior hash" \
    test "$(sha "$bindir/peer")" = "$baseline_peer_sha"
  check "rollback restored peer-setup to the prior hash" \
    test "$(sha "$bindir/peer-setup")" = "$baseline_setup_sha"
  check "rollback consumed peer.prev" test ! -e "$bindir/peer.prev"
  check "rollback consumed peer-setup.prev" test ! -e "$bindir/peer-setup.prev"

  echo
  echo "== $label: uninstall: removes the owned pair and previous files, preserves unrelated files =="
  if ! run_make_logged "$tree" "$bindir" "$LOG_DIR/$label-uninstall.log" uninstall; then
    show_log "$LOG_DIR/$label-uninstall.log"
    return 1
  fi
  check "uninstall removed peer" test ! -e "$bindir/peer"
  check "uninstall removed peer-setup" test ! -e "$bindir/peer-setup"
  check "uninstall removed peer.prev" test ! -e "$bindir/peer.prev"
  check "uninstall removed peer-setup.prev" test ! -e "$bindir/peer-setup.prev"
  check "uninstall preserved the unrelated file" test -e "$bindir/unrelated-file"

  echo
  echo "== $label summary: $pass passed, $fail failed =="
  if [ "$fail" -ne "$expected_failures" ]; then
    printf '%s: expected %s failed checks, got %s:\n' "$label" "$expected_failures" "$fail" >&2
    printf 'FAILED: %s\n' "${fail_lines[@]}" >&2
    return 1
  fi
}

echo "== fixture setup: two isolated local clones under $TEMP_ROOT =="
clone_tree "$A29_TREE" "$LOG_DIR/a29-clone.log"
if ! git -C "$REPO_ROOT" show 'a29e144a:Makefile' > "$A29_TREE/Makefile" 2> "$LOG_DIR/a29-makefile.log"; then
  show_log "$LOG_DIR/a29-makefile.log"
  exit 1
fi
if ! git -C "$A29_TREE" add Makefile > "$LOG_DIR/a29-git-add.log" 2>&1 || \
   ! git -C "$A29_TREE" -c user.name='PeerRobots lifecycle test' -c user.email='test@invalid' \
      -c core.hooksPath=/dev/null commit --quiet -m 'test: restore a29 install recipe' \
      > "$LOG_DIR/a29-git-commit.log" 2>&1; then
  show_log "$LOG_DIR/a29-git-add.log"
  show_log "$LOG_DIR/a29-git-commit.log"
  exit 1
fi
tag_tree "$A29_TREE" "sample0203-a29-$BASHPID" "$LOG_DIR/a29-tag.log"

clone_tree "$CURRENT_TREE" "$LOG_DIR/current-clone.log"
tag_tree "$CURRENT_TREE" "sample0203-current-$BASHPID" "$LOG_DIR/current-tag.log"

run_lifecycle "a29" "$A29_TREE" 4
run_lifecycle "current" "$CURRENT_TREE" 0

echo
echo "== result: a29 produced 4 expected failures; current passed all 21 checks =="
