#!/usr/bin/env bash
set -uo pipefail
peer=${1:?path to peer}; shift
asks_only=0; [ "${1:-}" = --asks-only ] && { asks_only=1; shift; }
seats=("$@"); [ ${#seats[@]} -gt 0 ] || seats=(claude codex gemini)
top=$(mktemp -d "$HOME/peer live.XXXXXX") || exit 1
trap 'chmod -R u+w "$top"; rm -rf "$top"' EXIT
export XDG_CONFIG_HOME="$top/config"; unset GEMINI_API_KEY PEER_HIRE_ACTOR
mkdir -p "$top/config" "$top/app" && cd "$top/app" || exit 1
git init -q && echo MAGENTA > main.txt && git add . && git -c user.name=x -c user.email=x@example.invalid commit -qm start || exit 1

turn() {
  local name=$1 want=$2 out="$top/$1.out" id; shift 2
  "$peer" "$@" > "$out" 2> "$out.err" < /dev/null
  id=$(cat "$out" "$out.err" | grep -o 'eng_[0-9a-z]*' | head -1)
  if [ -n "$id" ] && "$peer" result "$id" 2>/dev/null | grep -q "$want"; then
    echo "ok   $name" >&2
  else
    echo "FAIL $name" >&2; { cat "$out.err"; head -c 1500 "$out"; echo; } >&2; touch "$top/failed"
  fi
  echo "$id"
}
seat() {
  local s=$1 id
  id=$(turn "$s ask" MAGENTA ask "$s" "Read main.txt in this project and reply with only the word in it.")
  [ -n "$id" ] && turn "$s ask follow-up" magenta nudge "$id" "Reply with only that word in lower case." >/dev/null
  [ "$asks_only" = 1 ] || [ "$s" = claude ] && return
  id=$(turn "$s hire" MAGENTA hire "$s" "Create made.txt with the same word that main.txt holds. Then reply with only that word." --dev-build)
  [ -n "$id" ] && turn "$s hire follow-up" magenta nudge "$id" "Add that word in lower case to made.txt. Then reply with only it." >/dev/null
}
for s in "${seats[@]}"; do seat "$s" & done; wait
[ ! -e "$top/failed" ] && echo "LIVE ok" || { echo "LIVE failed"; exit 1; }
