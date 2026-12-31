# Peer bridge rules

This plugin exposes the Peer engagement runtime's consult, delegate, and
observe intents (`docs/design/bridge-contract.md`) as `peer:ask`,
`peer:hire`, and `peer:status`. Every entry point resolves the `peer`
binary from PATH and relays its stdout/stderr/exit code — it never
reimplements engagement state or falls back to a raw provider CLI call
(`codex`, `agy`, `claude`) when `peer` is unavailable or fails.

This file is a host slot Claude Code does not have (`docs/design/
agy-bridge-surface-spike.md` §3): agy merges `rules/AGENTS.md` into its
active rule set on every session; a Claude Code emission of this payload
omits the file entirely rather than placing it somewhere Claude would
read it as prose. Content lives here, once, so it never drifts between
hosts that do support it.

## Assigned output path — `peer:ask` and `peer:hire`

Both verbs assign the agent a deterministic file to write its complete
answer to, and say so in the brief before your own request text — never
in this file, since the brief is the only per-invocation channel that
actually reaches the agent (`peer ask`/`peer hire` inject it; there is no
system-prompt lever for any agent). The terminal or chat
text the agent prints during that turn is corroboration, not the
deliverable, and is never mined as one.

If an engagement fails with `error.code` `harvest_output_missing`, that
means the agent never wrote its assigned file — a missing or empty file
is a loud, terminal failure by design, not a partial
success to reconstruct from stderr, stdout, or whatever text did print.
Do not retry by scraping a different channel; report the failure as-is.

`peer ask`'s per-engagement scratch directory (`.peerrobots/scratch/
<engagement-id>/`) is the one place an agent may write
anything at all under the default fence — it is disposable, not
archived, and nothing there is deleted automatically.

## Recovering a result without an id

An engagement id identifies one run; recency does not. If a prior result is
requested but its id is unknown, run `peer status --all` to list timestamped
candidates and ask the operator to confirm one before `peer result
<engagement-id>`. Never substitute `peer result --latest`: it is a guess,
not necessarily the run in question.

## Stopping or cancelling a detached ask

To stop a detached ask, confirm the engagement ID and run `peer ask kill <id>`
on the worker's host. A stale lease prevents signalling. Check the recorded
outcome with `peer status <id> --json` before reporting the ask as cancelled.
