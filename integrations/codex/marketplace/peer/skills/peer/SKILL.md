---
name: peer
description: Reach for the PeerRobots Peer engagement runtime when a task needs another agent's opinion (consult), delegated implementation with a durable receipt (delegate), a look at an in-flight or completed peer engagement (observe/harvest), or an intervention on one already running (steer). Trigger this skill when the user names "peer", "peer ask", "peer hire", a specific agent from another vendor (gemini, claude, copilot), or explicitly asks for a second opinion, a cross-provider review, or an accountable/receipted delegation — NOT for ordinary same-session work a native Codex subagent can already do without external custody.
---

# Peer

Peer is a host-neutral engagement runtime. It
turns a consult or a delegated task into a durable, receipted record —
engagement id, fence declaration, observed model, token/cost usage, and (for
delegate, when the user tracks work in Beads) a beads ledger entry — via the `peer` binary on PATH. This skill exposes five intents (consult, delegate, observe, steer,
harvest), each with a fixed effect class (`read` / `engage` / `ledger`) a
sandboxed host can reason about.

## Boundary with native delegation (read first)

**This skill does not replace Codex's own native subagent/thread delegation.**
Native delegation is the lower-ceremony default for same-session work that
does not need to outlive the turn or go to another vendor — reach for it
first. Reach for Peer specifically when the work needs one of these, which
native delegation structurally cannot provide:

- an **agent from another vendor** than the one running this session (Gemini,
  Claude, Copilot, or a second Codex agent under different routing);
- a **durable receipt** that outlives this session — an engagement id, a
  beads ledger entry, an artifact with a `sha256` digest — because the task's
  accountability needs to survive the conversation;
- **cross-session or cross-provider custody** — resuming, promoting, or
  auditing the work later, from a different tool entirely.

A task that is purely "do this in the current repo, right now, and I'll see
the diff in this turn" belongs to native delegation, not this skill. If in
doubt, prefer native delegation — in side-by-side runs of identical bounded
tasks, native delegation was faster and lower-ceremony for identical bounded tasks; Peer's
advantage is durable custody, not speed.

## The five intents

| Intent | Invocation | Effect | What it does |
|---|---|---|---|
| consult | `peer ask <agent> "<question>" [--attach <path>]...` | `engage` | Ask an agent (`codex`, `gemini`, `claude`, `copilot`) a bounded question; returns an inline answer plus an engagement id. No ledger, no bead. |
| delegate | `peer hire <agent> "<brief>"` | `ledger` | Delegate implementation work in its own worktree; writes a durable engagement receipt. It writes a beads ledger entry only with `PEER_HIRE_ACTOR` set or `--actor <name>`; add that flag only when the user asks for tracking. Use `--voices N` for a competing hire. |
| observe | `peer status [--json]` | `read` | Read the canonical engagement disposition (needs-you / active / stale / recent) — never re-derive this locally. |
| steer | `peer nudge <engagement-id> "<message>"` or `peer promote <engagement-id>` | `engage` | Persist an intervention into a live engagement's thread (`nudge`), or extend its tenure (`promote`). |
| harvest | `peer hire harvest <parent-engagement-id> [--json]` | `read` | Read what a hire produced: each voice's state, branch, commits and diff size. Changes nothing. |

`peer hire harvest` takes the hire's parent engagement ID, not a voice's.
`peer hire --detach` prints it; otherwise find it with `peer status --all`. It
works while the hire is running or after it ends. Add `--diff-voice
<voice-engagement-id>` to read one voice's diff. For one ask's answer use
`peer result <engagement-id>`. If the installed `peer` refuses a verb listed
here, say so plainly and stop: an unsupported capability fails explicitly,
never with an unannounced fallback (bridge-contract.md §4).

## Attach the files a question is about

By default an agent asked with `peer ask` can read this project, except credential
files that peer hides, and what it reads goes to its provider. It cannot change
the project, and it does not know this conversation. When the question names a
file, or needs one to be answered, pass each with its own `--attach`:

```bash
peer ask claude "Is there a bug in internal/fetch/retry.go?" --attach internal/fetch/retry.go
```

Attach only what the question needs. `--attach` takes files inside this
project, not folders. For a change under review use `--review <rev>`, which
attaches the diff and the changed files. A hire works in its own checkout of
the repository and takes no attachments.

## Ask several agents at once

When the user wants more than one opinion, join the agents with commas and no
spaces. Each answers without seeing the others:

```bash
peer ask claude,gemini "Which of these designs fails first?" --attach design.md
```

Relay every answer under its agent's name. Say where they agree and disagree
only after that, as your own reading. A panel can finish with some agents
unanswered; name them.

## Resolving and invoking `peer`

1. Resolve with `command -v peer` (installs to `~/.local/bin/peer`). If
   absent, say so and stop — do not fall back to a raw `codex exec` or `agy`
   call in Peer's place; that silently routes around Peer's custody, which
   the bridge contract forbids (§1: "never... silently routes around Peer
   after a failure").
2. Invoke the verb directly; do not run a separate preflight check first —
   the verb performs the only authoritative compatibility check itself,
   inside the same transaction as its effects.
3. Capture stdout and stderr. On exit `0`, treat stdout as the result. On any
   non-zero exit, relay the captured stderr **verbatim** — never summarize,
   never interpret, never retry with a raw provider CLI as a silent
   fallback. `peer`'s exit codes: `2` usage error, `3` fence refused, `4`
   provider failed, `5` transaction error, `127` binary absent.
4. A fence-integrity warning ("fence for `<agent>` — not enforced (the agent is
   only asked to comply): …") on stderr before a
   successful result is normal, not a failure — relay the result, not just
   the warning.

## Recovering a prior result

`peer result` requires the engagement id for the run in question. If that id
is unknown, run `peer status --all` to list timestamped candidates and ask
the operator to confirm one before running `peer result <engagement-id>`.
Never substitute `peer result --latest`: it is a guess, not necessarily the
run in question. It names the run it picked on stderr (`latest: <id>`) and in
JSON, but that is disclosure, not confirmation.

## Stopping or cancelling a detached ask

To stop a detached ask, confirm the engagement ID and run `peer ask kill <id>`
on the worker's host. A stale lease prevents signalling. Check the recorded
outcome with `peer status <id> --json` before reporting the ask as cancelled.

## Agents

`peer ask` supports `codex`, `gemini`, `claude`, `copilot`. `peer hire`
supports `codex`, `gemini`, `claude`, `copilot`. `peer ask --help` and `peer hire --help`
on this host have the last word.
Model selection follows `askseat.ResolveModel`'s precedence (CLAUDE.md
§"Choosing a model per call") — pass `--model <name>` only when the user
names a specific model; otherwise let the driver's default resolve.

## What this skill will not do

- It will not intercept a request that native delegation can already satisfy
  — see the boundary section above.
- It will not invent a capability the installed `peer` binary does not have
  (anything an older or newer build lacks).
- It will not touch this host's live configuration — installing, updating,
  or removing this plugin is a Codex-native `codex plugin` operation
  (see the package `README.md`), not something this skill does to itself.
