---
description: Summarize peer engagement attention, activity, and recent terminal outcomes
argument-hint: '[<engagement-id>] [--all]'
disable-model-invocation: true
allowed-tools: Bash
---

# /peer:status

Observe intent (`docs/design/bridge-contract.md` §2): a read-only status
projection, effect `read`. Never writes.

Resolve `peer` with `command -v peer`. If that fails, originate exactly this
message and stop: `peer: unavailable: this command requires \`peer\` on PATH.
Install the approved PeerRobots release for this host, then run \`peer
version --json\`.`

If `peer` resolves, run `peer status $ARGUMENTS` (an engagement id and/or
`--all` are passed through unchanged; with no arguments it reports open and
errored engagements). Relay stdout as the report. `peer status` exits `0`
whenever it successfully reported, regardless of what it reported — a
failed or stale engagement is still a successful report, not a command
failure. Use the state words exactly as printed (with `--json`, the
`disposition` field); do not invent your own triage vocabulary on top of
them (`Snapshot.Disposition` is the one classification,
`docs/design/bridge-contract.md` §2). Only a
non-zero exit — an unreadable registry or an unknown engagement id — is a
command failure; surface that stderr verbatim.
