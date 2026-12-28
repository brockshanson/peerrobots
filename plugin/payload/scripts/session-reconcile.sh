#!/usr/bin/env bash
set -u

command -v peer >/dev/null 2>&1 || exit 0

line=$(peer status --session-hook 2>/dev/null) ||
  line=$(peer status --reconcile-line 2>/dev/null) ||
  exit 0

[ -n "$line" ] || exit 0

printf '%s\n' "$line"
exit 0
