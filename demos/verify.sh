#!/usr/bin/env bash

set -uo pipefail

DEMOS="$(cd "$(dirname "$0")" && pwd)"
# The regression tests copy demos/ so a killed test cannot leave a golden in
# the checkout. They retain the source checkout for tag and HEAD comparison;
# normal verification derives it from demos/ as before.
REPO="${PEER_DEMO_REPO:-$(cd "$DEMOS/.." && pwd)}"
ROOT="${PEER_DEMO_ROOT:-/tmp/peer-demo}"
UPDATE=0
REQUIRE_FRESH_GIFS=0
usage() {
  printf '%s\n' \
    'Usage: bash demos/verify.sh [--update] [--require-fresh-gifs]' \
    '  --update              rewrite expected/ from the fixture' \
    '  --require-fresh-gifs  fail when GIF provenance is missing or stale'
}
while [ $# -gt 0 ]; do
  case "$1" in
    --update) UPDATE=1 ;;
    --require-fresh-gifs) REQUIRE_FRESH_GIFS=1 ;;
    -h|--help)
      usage
      exit 0
      ;;
    *)
      echo "verify.sh: unknown argument: $1" >&2
      exit 2
      ;;
  esac
  shift
done
# --update exits before any freshness check, so the pair would report success without checking the GIFs at all.
if [ "$UPDATE" = 1 ] && [ "$REQUIRE_FRESH_GIFS" = 1 ]; then
  echo "verify.sh: --update and --require-fresh-gifs cannot be combined; run them separately" >&2
  exit 2
fi

[ -f "$ROOT/env.sh" ] || { echo "verify.sh: no sandbox at $ROOT — run: bash demos/build-fixture.sh" >&2; exit 1; }
# shellcheck disable=SC1090
. "$ROOT/env.sh"
# shellcheck source=lib/goldens.sh
. "$DEMOS/lib/goldens.sh"

want_tag="${PEER_DEMO_TAG:-$(git -C "$REPO" describe --tags --abbrev=0 2>/dev/null || echo unknown)}"
have_tag="${PEER_DEMO_FIXTURE_TAG:-<unrecorded>}"
if [ "$want_tag" = "unknown" ]; then
  echo "note: no git in $REPO — cannot check whether the fixture is stale."
elif [ "$have_tag" != "$want_tag" ]; then
  {
    echo "verify.sh: the fixture at $ROOT was built from $have_tag, but this repository's"
    echo "           release tag is $want_tag. A stale fixture passes against stale goldens"
    echo "           and proves nothing. Rebuild it before trusting any result:"
    echo "             bash demos/build-fixture.sh"
  } >&2
  exit 1
fi
want_ref="${PEER_DEMO_MAIN_REF:-$(git -C "$REPO" rev-parse HEAD 2>/dev/null || echo unknown)}"
have_ref="${PEER_DEMO_FIXTURE_MAIN_REF:-<unrecorded>}"
if [ "$have_ref" != "$want_ref" ]; then
  echo "note: the fixture's unreleased peer-setup was built from ${have_ref:0:12}; HEAD is now ${want_ref:0:12}."
  echo "      Rebuild the fixture if cmd/peer-setup has changed since."
fi

HEAD_PROBE=0
if [ "$want_tag" != "unknown" ]; then
  tag_commit="$(git -C "$REPO" rev-parse "refs/tags/$want_tag^{commit}" 2>/dev/null || echo unknown)"
  head_commit="$(git -C "$REPO" rev-parse "HEAD^{commit}" 2>/dev/null || echo unknown)"
  if [ "$tag_commit" = "unknown" ] || [ "$head_commit" = "unknown" ]; then
    echo "note: cannot resolve $want_tag or HEAD to commits — skipping the behaviour probe."
  elif [ "$tag_commit" = "$head_commit" ]; then
    : # HEAD is the release. The fixture IS the product; nothing to probe.
  elif ! command -v go >/dev/null 2>&1; then
    echo "note: no Go toolchain — cannot check whether the tag is behind the product."
  else
    HEAD_PROBE_DIR="$ROOT/.verify-head"
    rm -rf "$HEAD_PROBE_DIR"; mkdir -p "$HEAD_PROBE_DIR"
    if ( cd "$REPO" && go build -o "$HEAD_PROBE_DIR/peer" ./cmd/peer ) 2>"$HEAD_PROBE_DIR/build.log"; then
      HEAD_PROBE=1
    else
      echo "verify.sh: could not build ./cmd/peer from HEAD to check it against the goldens:" >&2
      sed -n '1,20p' "$HEAD_PROBE_DIR/build.log" >&2
      exit 1
    fi
  fi
fi

mkdir -p "$DEMOS/expected"

# shellcheck source=lib/provenance.sh
. "$DEMOS/lib/provenance.sh"

# shellcheck source=lib/masks.sh
. "$DEMOS/lib/masks.sh"

tape_disclosure() { # tape_disclosure <tape>
  local contents
  contents="$(<"$1")"
  case "$contents" in
    *'clear && printf'*'demo environment -- provider calls stubbed'*)
      printf '%s\n' 'demo environment -- provider calls stubbed'
      ;;
    *)
      echo "verify.sh: disclosure missing from $1" >&2
      return 1
      ;;
  esac
}

fails=0
frame() { # frame <name> <maskfn> <dir> <command...>
  local name="$1" maskfn="$2" dir="$3"; shift 3
  local got exp="$DEMOS/expected/$name.txt"
  got="$( cd "$dir" && "$@" 2>&1 | "$maskfn" )"
  if [ "$UPDATE" = 1 ]; then
    printf '%s\n' "$got" > "$exp"
    printf '  recorded  %s\n' "$name"
    return
  fi
  if [ ! -f "$exp" ]; then
    printf '  MISSING   %s (run: bash demos/verify.sh --update)\n' "$name"; fails=$((fails+1)); return
  fi
  local temp_root diff_file got_file
  temp_root="${TMPDIR:-/tmp}"
  diff_file="$temp_root/peer-demo-diff.$$"
  got_file="$temp_root/peer-demo-frame-$name.$$"
  printf '%s\n' "$got" > "$got_file"
  if diff -u "$exp" "$got_file" > "$diff_file" 2>&1; then
    printf '  ok        %s\n' "$name"
  else
    printf '  DRIFTED   %s\n' "$name"; sed -n '1,40p' "$diff_file"; fails=$((fails+1))
  fi
  rm -f "$diff_file" "$got_file"
}

echo "peer-status-tour.tape — frozen fixture, ids compared literally"
PEERROBOTS_DIR="$ROOT/peer-status/.peerrobots" frame peer-status-00-stub-disclosure mask_frozen "$ROOT/peer-status" tape_disclosure "$DEMOS/peer-status-tour.tape"
PEERROBOTS_DIR="$ROOT/peer-status/.peerrobots" frame peer-status-01-status          mask_frozen "$ROOT/peer-status" peer status
PEERROBOTS_DIR="$ROOT/peer-status/.peerrobots" frame peer-status-02-status-all      mask_frozen "$ROOT/peer-status" peer status --all
PEERROBOTS_DIR="$ROOT/peer-status/.peerrobots" frame peer-status-03-detail-run      mask_frozen "$ROOT/peer-status" peer status eng_01k7m4h2000000000000000run
PEERROBOTS_DIR="$ROOT/peer-status/.peerrobots" frame peer-status-04-detail-ask      mask_frozen "$ROOT/peer-status" peer status eng_01k7m4h0000000000000000ask
PEERROBOTS_DIR="$ROOT/peer-status/.peerrobots" frame peer-status-05-json            mask_frozen "$ROOT/peer-status" peer status eng_01k7m4h0000000000000000ask --json
PEERROBOTS_DIR="$ROOT/peer-status/.peerrobots" frame peer-status-06-ledger          mask_frozen "$ROOT/peer-status" peer ledger seats

echo "install-to-first-result.tape"
frame arrival-00-stub-disclosure mask "$ROOT/src"      tape_disclosure "$DEMOS/install-to-first-result.tape"
frame arrival-01-describe      mask "$ROOT/src"      git describe --tags
frame arrival-02-version       mask "$ROOT/src"      peer version

# Use the tape's own project directory. env.sh deliberately leaves
# PEERROBOTS_DIR unset, so this cannot contaminate the frozen status ledger.
rm -rf "$ROOT/project"; mkdir -p "$ROOT/project"
PEERROBOTS_DIR="$ROOT/project/.peerrobots" frame arrival-03-ask mask "$ROOT/project" \
  peer ask codex "Review internal/fetch/retry.go for correctness bugs. Two findings maximum."
PEERROBOTS_DIR="$ROOT/project/.peerrobots" frame arrival-04-status mask_arrival_status "$ROOT/project" peer status --all
PEERROBOTS_DIR="$ROOT/project/.peerrobots" frame arrival-05-usage mask "$ROOT/project" bash -c "sed -n '/\"usage\"/,/},/p' .peerrobots/envelopes/*/1.json"
PEERROBOTS_DIR="$ROOT/project/.peerrobots" frame arrival-06-detect mask "$ROOT/project" peer-setup detect

head_fails=0
head_frame() { # head_frame <name> <maskfn> <dir> <command...>
  local name="$1" maskfn="$2" dir="$3"; shift 3
  local got exp="$DEMOS/expected/$name.txt"
  got="$( cd "$dir" && PATH="$HEAD_PROBE_DIR:$PATH" "$@" 2>&1 | "$maskfn" )"
  local temp_root diff_file got_file
  temp_root="${TMPDIR:-/tmp}"
  diff_file="$temp_root/peer-demo-headdiff.$$"
  got_file="$temp_root/peer-demo-headframe-$name.$$"
  printf '%s\n' "$got" > "$got_file"
  if diff -u "$exp" "$got_file" > "$diff_file" 2>&1; then
    printf '  ok        %s (HEAD)\n' "$name"
  else
    printf '  BEHIND    %s (HEAD)\n' "$name"
    sed -n '1,40p' "$diff_file"
    head_fails=$((head_fails+1))
  fi
  rm -f "$diff_file" "$got_file"
}

if [ "$HEAD_PROBE" = 1 ] && [ "$UPDATE" = 0 ]; then
  echo
  echo "behaviour probe — the same goldens, against a peer built from HEAD"
  PEERROBOTS_DIR="$ROOT/peer-status/.peerrobots" head_frame peer-status-01-status     mask_frozen "$ROOT/peer-status" peer status
  PEERROBOTS_DIR="$ROOT/peer-status/.peerrobots" head_frame peer-status-02-status-all mask_frozen "$ROOT/peer-status" peer status --all
  PEERROBOTS_DIR="$ROOT/peer-status/.peerrobots" head_frame peer-status-03-detail-run mask_frozen "$ROOT/peer-status" peer status eng_01k7m4h2000000000000000run
  PEERROBOTS_DIR="$ROOT/peer-status/.peerrobots" head_frame peer-status-04-detail-ask mask_frozen "$ROOT/peer-status" peer status eng_01k7m4h0000000000000000ask
  PEERROBOTS_DIR="$ROOT/peer-status/.peerrobots" head_frame peer-status-05-json       mask_frozen "$ROOT/peer-status" peer status eng_01k7m4h0000000000000000ask --json
  PEERROBOTS_DIR="$ROOT/peer-status/.peerrobots" head_frame peer-status-06-ledger     mask_frozen "$ROOT/peer-status" peer ledger seats
  rm -rf "$ROOT/.verify-ask-head"; mkdir -p "$ROOT/.verify-ask-head"
  PEERROBOTS_DIR="$ROOT/.verify-ask-head/.peerrobots" head_frame arrival-03-ask mask "$ROOT/.verify-ask-head" \
    peer ask codex "Review internal/fetch/retry.go for correctness bugs. Two findings maximum."
fi

echo
gifs_fresh=1
if ! gifs_match_goldens; then
  gifs_fresh=0
fi

if [ "$UPDATE" = 1 ]; then
  echo "expected/ updated. Review the diff before committing."
  exit 0
fi
if [ "$fails" -gt 0 ]; then
  echo "verify.sh: $fails frame(s) drifted — do NOT re-render until this is understood." >&2
  exit 1
fi
if [ "$REQUIRE_FRESH_GIFS" = 1 ] && [ "$gifs_fresh" -ne 1 ]; then
  echo "verify.sh: GIFs are not provenance-matched to the current goldens." >&2
  exit 1
fi
if [ "${head_fails:-0}" -gt 0 ]; then
  {
    echo "verify.sh: the goldens match the RELEASE ($want_tag) but not the PRODUCT."
    echo "           $head_fails frame(s) differ under a peer built from HEAD"
    echo "           (${head_commit:0:12}). The demo would still pass, and would be"
    echo "           demonstrating behaviour that no longer ships. Do NOT hand-edit"
    echo "           demos/expected/ to close this — that manufactures a green."
    echo "           Cut the release that contains the change, then:"
    echo "             bash demos/build-fixture.sh && bash demos/verify.sh --update"
  } >&2
  exit 1
fi
echo "verify.sh: every narrated frame matches the recorded product output."
