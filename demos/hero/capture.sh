#!/usr/bin/env bash
set -euo pipefail
HERO="$(cd "$(dirname "$0")" && pwd)"
DEMOS="$(cd "$HERO/.." && pwd)"
REPO="$(cd "$DEMOS/.." && pwd)"
CHECK=0
case "${1:-}" in
  "") ;;
  --check) CHECK=1 ;;
  *) echo "usage: bash demos/hero/capture.sh [--check]" >&2; exit 2 ;;
esac

W="$(mktemp -d)"; trap 'rm -rf "$W"' EXIT
GOT="$W/got"; mkdir -p "$W/bin" "$W/home" "$W/shop" "$GOT"
(cd "$REPO" && go build -o "$W/bin/peer" ./cmd/peer && go build -o "$W/bin/codex" ./demos/hero/fake-codex)
cd "$W/shop"; git init -q .; echo 'package cart' > cart.go
mkdir -p "$W/home/.codex" "$W/config/peerrobots"; echo 'secrets: anything' >"$W/config/peerrobots/policy.yaml"
peer() { env -i HOME="$W/home" XDG_CONFIG_HOME="$W/config" PATH="$W/bin:/usr/bin:/bin" PEERROBOTS_DIR="$W/shop/.peerrobots" \
  TERM=xterm-256color NO_COLOR=1 LANG=C COLUMNS="${COLS:-80}" "$W/bin/peer" "$@"; }
peer ask codex "Find bugs" --attach cart.go >"$GOT/ask-stdout.txt" 2>"$GOT/ask-stderr.txt" \
  || { cat "$GOT/ask-stderr.txt" >&2; echo "capture.sh: peer ask failed" >&2; exit 1; }
[ "$CHECK" = 1 ] || sleep 40
COLS=61 peer status >"$GOT/status.txt" 2>&1
id="$(COLS=61 peer result "$(grep -o 'dlg_[0-9a-z]*' "$GOT/ask-stderr.txt" | head -1)" 2>&1 | sed -n '1s/.* //p')"
[ -n "$id" ] || { echo "capture.sh: peer result printed no short id" >&2; exit 1; }
COLS=61 peer result "$id" >"$GOT/result.txt" 2>&1
echo 'peer ask codex "Find bugs" --attach cart.go' >"$GOT/ask-command.txt"
echo "peer status" >"$GOT/status-command.txt"
echo "peer result $id" >"$GOT/result-command.txt"
peer help seats --why >"$GOT/help-seats-why.txt"

if [ "$CHECK" = 0 ]; then
  rm -rf "$HERO/expected"; cp -R "$GOT" "$HERO/expected"
  echo "capture.sh: recorded demos/hero/expected; now run: bash demos/hero/render.sh"
  exit 0
fi

mask() {
  sed -E -e '/not enforced:? +secrets$/d' -e "s/(^|[^0-9a-z])$2([^0-9a-z]|\$)/\1<ID>\2/g" \
    -e 's/(dlg|eng)_[0-9a-z]{26}/\1_<ID>/g' -e 's/(^| )([0-9]+m)?[0-9]+s( |$)/\1<TIME>\3/g' \
    -e 's/(^| )([0-9]+m)?[0-9]+s( |$)/\1<TIME>\3/g' -e 's/ +/ /g' "$1"
}
want="$(sed 's/.* //' "$HERO/expected/result-command.txt")"
fails=0
for f in ask-command ask-stdout ask-stderr status-command status result-command result; do
  if diff -u <(mask "$HERO/expected/$f.txt" "$want") <(mask "$GOT/$f.txt" "$id"); then
    echo "  ok        $f.txt"
  else
    echo "  DRIFTED   $f.txt"; fails=1
  fi
done
if command -v node >/dev/null 2>&1; then
  node "$HERO/build-lines.mjs" "$GOT" --check || fails=1
else
  echo "capture.sh: node is not on PATH, so the fence claims were not checked" >&2; fails=1
fi
[ "$fails" = 0 ] || {
  echo "capture.sh: the hero film shows output this peer does not print." >&2
  echo "            Run bash demos/hero/capture.sh, read the diff, then bash demos/hero/render.sh." >&2
  exit 1
}

# shellcheck source=../lib/goldens.sh
. "$DEMOS/lib/goldens.sh"
if ! diff -u <(grep '^HERO_' "$DEMOS/out/provenance.txt") <(hero_provenance "$DEMOS"); then
  echo "capture.sh: demos/out/provenance.txt does not describe this hero; run: bash demos/hero/render.sh" >&2
  exit 1
fi
echo "capture.sh: the hero film matches this peer and its recorded hashes."
