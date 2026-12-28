#!/usr/bin/env bash
set -u
usage="usage: signed-out.sh [--report-only] <empty folder> <command...>
Runs a command with an empty home and no sign-in variables, so that no test can
use the owner's subscriptions. Fails when a real vendor program started a session.
Keep the folder outside TMPDIR, because fence tests open TMPDIR and close HOME."
report_only=0
[ "${1:-}" = --report-only ] && { report_only=1; shift; }
[ "$#" -ge 2 ] || { echo "$usage" >&2; exit 2; }
home="$1"; shift
mkdir -p "$home" && home="$(cd -- "$home" && pwd -P)" || exit 2
[ -z "$(ls -A "$home")" ] || { echo "signed-out: $home is not empty" >&2; exit 2; }

if go_bin="$(command -v "${GO_BIN:-go}")"; then
  for name in GOPATH GOCACHE GOMODCACHE; do
    export "$name=$("$go_bin" env "$name")"
  done
fi
for name in $(compgen -e); do
  case "$name" in
    CLAUDE_*|ANTHROPIC_*|CODEX_*|OPENAI_*|GEMINI_*|GOOGLE_*|COPILOT_*|GH_*|GITHUB_*|AWS_*|XDG_*) unset "$name" ;;
  esac
done
export HOME="$home"

"$@"
rc=$?
started="$(find "$home/.claude/projects" "$home/.codex/sessions" "$home/.copilot/session-state" "$home/.gemini/antigravity-cli/conversations" -type f 2>/dev/null)"
if [ -n "$started" ]; then
  printf 'signed-out: a test started a real vendor program, which left:\n%s\n' "$started" >&2
  [ "$rc" -ne 0 ] || [ "$report_only" -eq 1 ] || rc=1
fi
exit "$rc"
