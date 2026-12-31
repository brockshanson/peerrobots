# 0018. A role runs only where nothing past its limits is reachable

## Context

A role is a file with a persona and the most a peer running it may touch. The
existing fence check does not answer that question. `fence.Grant` passes a
request at or below the seat's ceiling and records the mode that was
*requested*, but each launcher builds its arguments from its own
configuration. A role that asked Codex for read-only files through that
request would be recorded as read-only and enforced, and Codex would still be
started with `--sandbox workspace-write`.

## Decision

**Compare what the launch can reach with what the role allows.** A limit holds
only when the reach is at or below it and that bound is enforced, or brokered
by peer for the ledger. For network, both halves must be enforced. Anything
else is refused. peer never changes a launch to make a role fit, because a
role would then mean different things on different seats. Each driver reports
its reach from the configuration that builds its arguments.

- `needs` is a separate check. A seat with no tools is inside every limit and
  may still be useless for the job.
- A role file states all seven limits, except as amended on 2026-12-24 below. An
  unknown key, a missing limit or an
  unknown word stops the load, so a file cannot carry a limit that peer
  ignored. The widest word for a limit always holds.
- `policy.yaml` states the same seven limits for **every** ask, hire and
  nudge. If it covered only roles, leaving the role off would be the way
  around it. A policy that does not load stops every launch.
- The order is policy, reach, needs. All of it comes before the issue, the
  folders, the worktree, the ask budget and any model call. In a panel every
  voice is checked first, and one refusal stops the panel.
- The row stores the role's name, hash and full text. Detached workers,
  redispatches and nudges read the row and never the file, so editing a role
  does not change a run in progress. A nudge and a redispatch check today's
  policy and today's reach, because either can change between turns.
- The hash covers the parsed limits and the persona. It joins the plan digest
  and the idempotency key and is left out when there is no role, so existing
  digests do not change.
- Built-in names are reserved. Roles in a repository are not read: a
  repository could otherwise choose the persona for a peer that works on it.

**Amended 2026-12-24: a role may leave out `read` and `secrets`.** The built-in
`critic` and `builder` said `anything` for both only to run on every seat. The
README's own policy says `read: worktree`, so it refused both roles everywhere. A
role that leaves one out follows `policy.yaml`, or the default when there is no
policy. This does not tighten a role: it makes no claim there, and `peer role
check` shows the value and where it came from. A stated `anything` is still refused
under a narrower policy. A role with `web: on` or named sites must state both,
because the check on what it could send out reads them. The run records the
limits it started with, so a later, wider policy does not open them.

## Consequences

- A role opens nothing but web search ([ADR 0022](0022-web-search-by-role.md)). It is stricter than a launch without one: a seat whose
  limits are not enforced on this machine still answers a plain ask with a
  warning, and refuses a role.
- A seat can have more than one measured mode, and the stated limits select it.
  On macOS `read: worktree` starts Gemini inside peer's own fence
  ([ADR 0020](0020-gemini-job-fence.md)). The mode is unavailable when the
  tested agy version moves past the one the limit was measured on. A mode that
  dropped a Gemini ask's writes was removed on 2026-12-24: one policy could not
  then cover every seat.
- When a limit is not held because the seat's CLI is not the tested version, the
  refusal names both versions and the way back.
- The built-in `builder` role never says `secrets: none`. On macOS a command that
  Codex runs can read other programs' environment, so `none` stopped that role
  there on every seat that could be hired then. ADRs 0024 and 0025 closed that.
- A seat refuses `read: worktree` until its driver reports a read limit that
  was measured there. How each seat holds it is in
  [ADR 0021](0021-read-limits-per-seat.md).
- `write: scratch` or less in the policy turns off every hire.
- The policy also says which credential files stay hidden
  ([ADR 0019](0019-hidden-credential-files.md)).
- The policy binds what peer launches. A program running as the user outside a
  fence can edit the file or point `XDG_CONFIG_HOME` elsewhere.
- Originally an ask or hire had no caller cap. [ADR 0029](0029-agents-define-roles-within-their-callers-limits.md) supersedes this point on 2026-12-26. It distinguishes the limits passed to a nested launch from proof of the caller’s identity.
- A vendor update can stop every role on a seat until that version is
  measured, for the seats whose claims follow
  [ADR 0006](0006-claims-are-gated-on-measured-vendor-versions.md).
