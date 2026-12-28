#!/usr/bin/env bash

set -euo pipefail

ROOT="${PEER_DEMO_ROOT:-/tmp/peer-demo}"
KEEP_CACHE=0
while [ $# -gt 0 ]; do
  case "$1" in
    --root) ROOT="$2"; shift 2 ;;
    --keep-cache) KEEP_CACHE=1; shift ;;
    -h|--help) sed -n '2,32p' "$0"; exit 0 ;;
    *) echo "build-fixture.sh: unknown argument: $1" >&2; exit 2 ;;
  esac
done

DEMOS="$(cd "$(dirname "$0")" && pwd)"
REPO="$(cd "$DEMOS/.." && pwd)"

say() { printf '\033[36m==>\033[0m %s\n' "$*" >&2; }
die() { printf 'build-fixture.sh: %s\n' "$*" >&2; exit 1; }

command -v go  >/dev/null || die "no Go toolchain on PATH; the sandbox builds peer from source"
command -v git >/dev/null || die "no git on PATH"
HOST_GO="$(command -v go)"; HOST_GIT="$(command -v git)"; HOST_MAKE="$(command -v make)"
HOST_GOMODCACHE="$(go env GOMODCACHE)"

# Ignore replacement objects when binding source identity to a release commit.
export GIT_NO_REPLACE_OBJECTS=1
export GIT_OPTIONAL_LOCKS=0
TAG="${PEER_DEMO_TAG:-$(git -C "$REPO" describe --tags --abbrev=0)}"
git check-ref-format "refs/tags/$TAG" >/dev/null 2>&1 \
  && git -C "$REPO" show-ref --verify --quiet "refs/tags/$TAG" \
  || die "tag $TAG does not exist in $REPO"
TAG_SHA="$(git -C "$REPO" rev-parse --verify "refs/tags/$TAG^{commit}")" \
  || die "tag $TAG does not name a commit"
MAIN_REF="${PEER_DEMO_MAIN_REF:-$(git -C "$REPO" rev-parse HEAD)}"
EXPECTED_SHA="${PEER_DEMO_EXPECTED_SHA:-}"
if [ -n "$EXPECTED_SHA" ]; then
  [ "$TAG_SHA" = "$EXPECTED_SHA" ] || die "tag $TAG moved from expected commit $EXPECTED_SHA"
  [ "$MAIN_REF" = "$EXPECTED_SHA" ] || die "peer-setup source must equal expected commit $EXPECTED_SHA"
  INDEX_FLAGS="$(git -C "$REPO" ls-files -v | LC_ALL=C awk '/^[a-zS] /')" \
    || die "cannot inspect source index"
  [ -z "$INDEX_FLAGS" ] || die "source index has hiding flags"
  DIRT="$(git -C "$REPO" -c core.fsmonitor=false -c core.untrackedCache=false status --porcelain=v1 --untracked-files=all --ignore-submodules=none)" \
    || die "cannot inspect source cleanliness"
  [ -z "$DIRT" ] || die "source repository is dirty"
fi

ID_ASK=eng_01k7m4h0000000000000000ask
ID_ERR=eng_01k7m4h1000000000000000err
ID_RUN=eng_01k7m4h2000000000000000run

FIXED_TS="${PEER_DEMO_EPOCH:-2026-08-21T09:41:07Z}"
FIXED_LEASE="${PEER_DEMO_LEASE:-2026-08-21T09:46:07Z}"

say "sandbox root: $ROOT"
# A previously interrupted build may have left this fixture's detached worker
# alive. Its id is scoped to this root, so stop it before deleting/reusing the
# root; otherwise it can recreate a lease sidecar in the next fixture.
pkill -9 -f "$ROOT/bin/peer __ask-worker" 2>/dev/null || true
if [ -d "$ROOT/gen/run/.peerrobots/registry" ]; then
  for row in "$ROOT/gen/run/.peerrobots/registry"/*.json; do
    [ -e "$row" ] || continue
    prior_id="$(basename "$row" .json)"
    case "$prior_id" in
      *.lease) continue ;;
      eng_*) pkill -9 -f "__ask-worker $prior_id" 2>/dev/null || true ;;
    esac
  done
fi
pkill -9 -f "$ROOT/bin/codex" 2>/dev/null || true
sleep 1
if [ "$KEEP_CACHE" = 1 ] && [ -d "$ROOT/home/.cache" ]; then
  mv "$ROOT/home/.cache" "${TMPDIR:-/tmp}/peer-demo-gocache.$$"
fi
[ -d "$ROOT" ] && chmod -R u+w "$ROOT" 2>/dev/null
rm -rf "$ROOT"
mkdir -p "$ROOT/bin" "$ROOT/home" "$ROOT/gen" "$ROOT/peer-status" "$ROOT/project"
if [ "$KEEP_CACHE" = 1 ] && [ -d "${TMPDIR:-/tmp}/peer-demo-gocache.$$" ]; then
  mkdir -p "$ROOT/home"
  mv "${TMPDIR:-/tmp}/peer-demo-gocache.$$" "$ROOT/home/.cache"
fi

export HOME="$ROOT/home"
export PATH="$ROOT/bin:/usr/bin:/bin:/usr/sbin:/sbin"
export GOMODCACHE="$HOST_GOMODCACHE"
export GOPROXY=off          # proves the sandbox build reaches no network
unset CODEX_HOME CLAUDE_CONFIG_DIR GEMINI_CONFIG_DIR BEADS_DIR 2>/dev/null || true

ln -sf "$HOST_GO"   "$ROOT/bin/go"
ln -sf "$HOST_GIT"  "$ROOT/bin/git"
ln -sf "$HOST_MAKE" "$ROOT/bin/make"
install -m 0755 "$DEMOS/lib/stub-codex" "$ROOT/bin/codex"

cat > "$ROOT/home/.gitconfig" <<'EOF'
[user]
	name = peer demo
	email = demo@example.invalid
[init]
	defaultBranch = main
[safe]
	directory = *
EOF

say "cloning $TAG into the sandbox"
git clone --quiet --no-hardlinks "$REPO" "$ROOT/src" 2>/dev/null
git -C "$ROOT/src" -c advice.detachedHead=false checkout --quiet --detach "$TAG_SHA"
git -C "$ROOT/src" status --porcelain --untracked-files=no | grep -q . \
  && die "the cloned checkout is dirty; make install would refuse"

git clone --quiet --no-hardlinks "$REPO" "$ROOT/src-main" 2>/dev/null
git -C "$ROOT/src-main" -c advice.detachedHead=false checkout --quiet --detach "$MAIN_REF"
if [ -n "$EXPECTED_SHA" ]; then
  [ "$(git -C "$REPO" rev-parse --verify "refs/tags/$TAG^{commit}")" = "$EXPECTED_SHA" ] \
    || die "tag $TAG moved during fixture checkout"
  for source in "$ROOT/src" "$ROOT/src-main"; do
    [ "$(git -C "$source" rev-parse --verify HEAD)" = "$EXPECTED_SHA" ] \
      || die "checkout $source does not equal expected commit $EXPECTED_SHA"
    DIRT="$(git -C "$source" status --porcelain --untracked-files=all --ignore-submodules=none)" \
      || die "cannot inspect checkout $source"
    [ -z "$DIRT" ] || die "checkout $source is dirty"
  done
fi

say "make install BINDIR=$ROOT/bin (this is the real installer, first run is slow)"
( cd "$ROOT/src" && make install BINDIR="$ROOT/bin" ) >/dev/null
git -C "$ROOT/src" checkout -- go.mod go.sum 2>/dev/null || true
git -C "$ROOT/src" status --porcelain --untracked-files=no | grep -q . \
  && die "the sandbox checkout is dirty after the warm build; the tape's make install would refuse"

"$ROOT/bin/peer" version >/dev/null || die "installed peer will not run"

say "building the unreleased peer-setup companion from $MAIN_REF"
( cd "$ROOT/src-main" && go build -o "$ROOT/bin/peer-setup" ./cmd/peer-setup )

gen_one() { # gen_one <dirname> <mode> <brief>
  local name="$1" mode="$2" brief="$3"
  mkdir -p "$ROOT/gen/$name"
  ( cd "$ROOT/gen/$name" \
    && PEERROBOTS_DIR="$ROOT/gen/$name/.peerrobots" STUB_CODEX_MODE="$mode" "$ROOT/bin/peer" ask codex "$brief" \
  ) >"$ROOT/gen/$name.stdout" 2>"$ROOT/gen/$name.stderr" || true
  ls "$ROOT/gen/$name/.peerrobots/registry"/*.json >/dev/null 2>&1 \
    || die "generation '$name' produced no registry row (see $ROOT/gen/$name.stderr)"
}

say "generating engagements against the stub seat"
gen_one ask  ok   "Review internal/fetch/retry.go for correctness bugs. Two findings maximum."
gen_one err  fail "Summarise the migration plan in docs/design/peer-deployment.md."

say "generating an abandoned engagement (detached worker, then killed)"
mkdir -p "$ROOT/gen/run"
(
  cd "$ROOT/gen/run"
  PEERROBOTS_DIR="$ROOT/gen/run/.peerrobots" STUB_CODEX_MODE=hang STUB_CODEX_SLEEP=600 "$ROOT/bin/peer" ask codex \
    "Port the event writer's rotation logic to the new schema." --detach \
    >"$ROOT/gen/run.stdout" 2>"$ROOT/gen/run.stderr" || true
) || true
sleep 3
# SIGKILL, deliberately: a worker that is given the chance to clean up writes
# an error row, and the row we want is the one a vanished worker leaves —
# `invoking`, with a lease nobody will renew.
run_eng_id="$(head -1 "$ROOT/gen/run.stdout" 2>/dev/null || true)"
case "$run_eng_id" in
  eng_*) pkill -9 -f "__ask-worker $run_eng_id" 2>/dev/null || true ;;
  *) die "could not read the detached engagement id from $ROOT/gen/run.stdout (got '$run_eng_id'); refusing to pkill by the bare '__ask-worker' pattern, which could kill an unrelated in-flight worker on this machine" ;;
esac
pkill -9 -f "$ROOT/bin/codex" 2>/dev/null || true
sleep 1

sedi() { sed -i '' "$@" 2>/dev/null || sed -i "$@"; }

freeze() { # freeze <gendir> <canonical-id>
  local dir="$ROOT/gen/$1" canon="$2" real
  [ -d "$dir/.peerrobots/registry" ] || return 0
  real="$(basename "$(ls "$dir/.peerrobots/registry"/*.json | head -1)" .json)"
  [ -n "$real" ] || return 0

  mv "$dir/.peerrobots/registry/$real.json" "$dir/.peerrobots/registry/$canon.json"
  [ -d "$dir/.peerrobots/envelopes/$real" ] \
    && mv "$dir/.peerrobots/envelopes/$real" "$dir/.peerrobots/envelopes/$canon"

  local f
  while IFS= read -r f; do
    sedi \
      -e "s/$real/$canon/g" \
      -e "s#$dir#$ROOT/peer-status#g" \
      -e "s/20[0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9]\(\.[0-9]*\)*Z/$FIXED_TS/g" \
      -e "s/\"lease_expires_at\":\"$FIXED_TS\"/\"lease_expires_at\":\"$FIXED_LEASE\"/g" \
      -e "s/\(ask-codex-\)[0-9abcdefghjkmnpqrstvwxyz]\{6\}/\1${canon: -6}/g" \
      "$f"
  done < <(find "$dir" -type f \( -name '*.json' -o -name '*.jsonl' \))
}

say "freezing ids and timestamps"
freeze ask "$ID_ASK"
freeze err "$ID_ERR"
freeze run "$ID_RUN"

say "merging into $ROOT/peer-status"
mkdir -p "$ROOT/peer-status/.peerrobots/registry" \
         "$ROOT/peer-status/.peerrobots/envelopes" \
         "$ROOT/peer-status/.peerrobots/blobs" \
         "$ROOT/peer-status/.peerrobots/events"
: > "$ROOT/peer-status/.peerrobots/events/events.jsonl"
for name in ask err run; do
  d="$ROOT/gen/$name"
  [ -d "$d/.peerrobots/registry" ] || continue
  cp -R "$d/.peerrobots/registry/." "$ROOT/peer-status/.peerrobots/registry/"
  [ -d "$d/.peerrobots/envelopes" ] && cp -R "$d/.peerrobots/envelopes/." "$ROOT/peer-status/.peerrobots/envelopes/"
  [ -d "$d/.peerrobots/blobs" ]     && cp -R "$d/.peerrobots/blobs/."     "$ROOT/peer-status/.peerrobots/blobs/"
  [ -f "$d/.peerrobots/events/events.jsonl" ] \
    && cat "$d/.peerrobots/events/events.jsonl" >> "$ROOT/peer-status/.peerrobots/events/events.jsonl"
done

cat > "$ROOT/env.sh" <<EOF
# sourced by the demo tapes — hermetic sandbox for the peer demos
export PEER_DEMO_ROOT="$ROOT"
# Provenance. The sandbox outlives the checkout that built it, so it records
# what it was built from and demos/verify.sh refuses to run against a fixture
# whose release tag no longer matches the repository: a stale
# fixture diffed against goldens recorded from that same stale binary is an
# instrument measuring itself, and it passes forever.
export PEER_DEMO_FIXTURE_TAG="$TAG"
export PEER_DEMO_FIXTURE_MAIN_REF="$MAIN_REF"
export HOME="$ROOT/home"
export PATH="$ROOT/bin:/usr/bin:/bin:/usr/sbin:/sbin"
export GOMODCACHE="$HOST_GOMODCACHE"
export GOPROXY=off            # the tapes must not reach the network
export GOFLAGS=-mod=readonly  # ...and must not rewrite the checkout's go.mod
export TERM=xterm-256color
export CLICOLOR=0
export NO_COLOR=1
export PS1='\$ '
export SHELL=/bin/bash
unset CODEX_HOME CLAUDE_CONFIG_DIR BEADS_DIR PEERROBOTS_DIR PEER_MODEL PEER_MODEL_CODEX PEER_AGY_BIN PEER_COPILOT_BIN
EOF

say "done"
printf '\n' >&2
"$ROOT/bin/peer" version >&2
say "peer-status ledger:"
( cd "$ROOT/peer-status" && PEERROBOTS_DIR="$ROOT/peer-status/.peerrobots" "$ROOT/bin/peer" status --all ) >&2
