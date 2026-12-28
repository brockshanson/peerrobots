#!/usr/bin/env bash
# SessionStart reconciliation line.
#
# Prints ONE line naming the engagements still open in this registry, so a
# session that started cold — or compacted mid-run — learns that it launched
# something at all. That is the missing half of what shipped
# the digest (`peer status`), and a digest cannot help a caller who does not
# know there is anything to read.
#
# It is the failure that stranded two bake-off lanes. Both finished,
# their deliverables sat complete in worktrees, and nobody came back for
# eighteen hours — not because observation was missing, but because nothing
# reminded the orchestrator that observation was owed.
#
# STDOUT, NOT STDERR, and that is the whole point: a SessionStart hook's
# stdout becomes session context, which is where this line has to land to do
# its job. (A sibling version-skew hook once sat next to this one and
# deliberately used stderr instead, because that warning was for the human
# running the session, not for the model's context; it retired under
# an earlier retirement — see check-skew.sh for its replacement.)
#
# READ-ONLY BY CONSTRUCTION. `peer status` never writes — that property is
# load-bearing and pinned by TestStatusIsReadOnly — and this hook adds no
# other command.
#
# SILENT WHENEVER IT HAS NOTHING TO SAY, and never blocking: `peer` absent, a
# runtime too old to know the flag, an unreadable registry, and an empty
# registry all exit 0 with no output. A
# courtesy line that can fail a session is worse than a missed line. In
# particular the "nothing open" case prints NOTHING rather than "nothing
# open" — a hook that speaks every session teaches its reader to skip it.
set -u

command -v peer >/dev/null 2>&1 || exit 0

# Keep status and output separate. A runtime predating --reconcile-line exits
# non-zero (unknown flag, exit 2) and must stay silent rather than having its
# usage error injected into a session's context as if it were a report.
line=$(peer status --reconcile-line 2>/dev/null)
probe_status=$?

[ "$probe_status" -eq 0 ] || exit 0
[ -n "$line" ] || exit 0

printf '%s\n' "$line"
exit 0
