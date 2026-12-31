# 0029. A role for one call stays within its caller’s limits

## Context

A chat client can ask for a specialist without asking the operator to install a
permanent role. This changes the original assumption in
[ADR 0018](0018-roles-refuse-rather-than-tighten.md) that an ask or hire has no
caller. Its rule about refusing a role that cannot run as written still holds.

## Decision

Accept definitions on a single command with `--define-role` or on a single
`peer_ask` or `peer_hire` request with `define_roles`. The CLI and the MCP
server share the role file reader. These roles state all seven limits. Reject a
name already reserved by peer or used by a built-in or saved role. Store the
exact text, its hash and `defined_by: caller` with the engagement.

Use the tighter of these limits for work started through peer.

- The operator can cap the whole server with `peer mcp-serve --limits <file>`.
  This is a startup setting. An unreadable or incomplete file stops the server.
- A seat receives its engagement ID and seven limits in
  `PEER_PARENT_ENGAGEMENT_ID` and `PEER_CALLER_LIMITS`. A child can be in
  another worktree, so it needs the limits themselves. A caller ID without
  limits, or malformed limits, stops a nested launch. Two lists of named sites
  allow only the sites present in both.
- Without either cap, a one-call definition can request at most the ordinary
  launch limits. It cannot enable web search, network access or local services.
  The policy, project, secrets and provider checks still apply.

Check the role against the policy and caller, then the actual seat against
each. A role can be refused with `role_over_caller`. Even a launch with no
role can fail with `caller_limit_not_held`. A background worker and every
nudge pass on the tighter of the recorded grant and the current turn’s
limits. This preserves the original admission evidence when policy changes.

## Consequences

The environment informs nested peer commands. A program can clear it or
supply a different ID. Treat `caller_engagement_id` as a claim about the
caller. The operating system supplies process isolation. The policy applies
to launches through peer.

`peer role import` previews the role inferred from a Claude Code or Copilot
agent file. A read-only agent gets scratch space because many seats need a
place for their own output. Inspect the mapping before using `--save`.
Saving requires a new name and is refused in a nested peer call.

A lead that needs a member with different permissions can request that member
through an [operator-defined team](0030-a-team-lead-asks-and-peer-starts.md).
