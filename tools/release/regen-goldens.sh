#!/usr/bin/env bash
set -euo pipefail
fail() { printf 'regen-goldens.sh: %s\n' "$*" >&2; exit 1; }
[ "$#" = 1 ] && [ -n "$1" ] || fail 'usage: bash tools/release/regen-goldens.sh TAG (explicit existing tag required)'
TAG="$1"
REPO="$(cd "$(dirname "$0")/../.." && pwd)"
export GIT_NO_REPLACE_OBJECTS=1
export GIT_OPTIONAL_LOCKS=0
git check-ref-format "refs/tags/$TAG" >/dev/null 2>&1 \
  && git -C "$REPO" show-ref --verify --quiet "refs/tags/$TAG" \
  || fail "existing tag required: $TAG"
SHA="$(git -C "$REPO" rev-parse --verify "refs/tags/$TAG^{commit}")" \
  || fail "tag $TAG does not name a commit"
check_source() {
  # verify.sh compares behavior against HEAD; require the candidate checkout before
  # any recording, so that existing gate cannot fail only after goldens changed.
  [ "$(git -C "$REPO" rev-parse --verify 'HEAD^{commit}')" = "$SHA" ] \
    || fail 'check out the candidate commit before regenerating goldens'
  # Explicit flags override status/diff hiding configuration. Index flags can hide
  # tracked edits even from status, so refuse those before trusting cleanliness.
  INDEX_FLAGS="$(git -C "$REPO" ls-files -v | LC_ALL=C awk '/^[a-zS] /')" \
    || fail 'cannot inspect source index'
  [ -z "$INDEX_FLAGS" ] || fail 'index assume-unchanged/skip-worktree flags must be cleared first'
  DIRT="$(git -C "$REPO" -c core.fsmonitor=false -c core.untrackedCache=false status --porcelain=v1 --untracked-files=all --ignore-submodules=none)" \
    || fail 'cannot inspect source cleanliness'
  [ -z "$DIRT" ] || fail 'tracked or untracked changes present; commit or remove them first'
}
check_source
export PEER_DEMO_TAG="$TAG"
export PEER_DEMO_MAIN_REF="$SHA"
export PEER_DEMO_EXPECTED_SHA="$SHA"
ROOT="${PEER_DEMO_ROOT:-/tmp/peer-demo}"
printf 'Candidate tag: %s\nFrozen commit (peer and peer-setup): %s\n' "$TAG" "$SHA"
bash "$REPO/demos/build-fixture.sh"
[ "$(git -C "$REPO" rev-parse --verify "refs/tags/$TAG^{commit}")" = "$SHA" ] \
  || fail "tag $TAG moved during fixture build"
for source in "$ROOT/src" "$ROOT/src-main"; do
  [ "$(git -C "$source" rev-parse --verify HEAD)" = "$SHA" ] \
    || fail "checkout $source does not equal frozen commit $SHA"
  DIRT="$(git -C "$source" -c core.fsmonitor=false -c core.untrackedCache=false status --porcelain=v1 --untracked-files=all --ignore-submodules=none)" \
    || fail "cannot inspect checkout $source"
  [ -z "$DIRT" ] || fail "checkout $source is dirty"
done
# The original checkout supplies verify.sh itself; check its custody again after
# the fixture build, immediately before allowing it to rewrite expected/.
check_source
bash "$REPO/demos/verify.sh" --update
bash "$REPO/demos/verify.sh"
printf '\nTranscript golden diff (review before committing):\n'
git -C "$REPO" diff --stat -- demos/expected
git -C "$REPO" diff -- demos/expected
