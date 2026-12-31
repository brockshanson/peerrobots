---
description: Delegate a deliverable to another agent and receive a named engagement receipt
argument-hint: <agent> "<brief>"
disable-model-invocation: true
allowed-tools: Bash
---

# /peer:hire

Delegate intent (`docs/design/bridge-contract.md` §2): a fenced engagement
with custody, budget, and terminal guarantees; effect `ledger`, because it
manages worktrees and can write the shared beads ledger. A hire is local by
default. It writes that ledger only when `PEER_HIRE_ACTOR` is set, or the user
asks for tracking and names an actor to pass with `--actor`.

The agents are the same as for `/peer:ask`: hire supports `codex`, `gemini`, `claude`,
and `copilot`. `claude` and `copilot` hires don't run on native Windows. In
Claude Code, do not offer `claude` for a hire: it needs a sign-in token, which Claude Code keeps from `peer`.

Resolve `peer` with `command -v peer`. If that fails, originate exactly this
message and stop: `peer: unavailable: this command requires \`peer\` on PATH.
Install the approved PeerRobots release for this host, then run \`peer
version --json\`.` No provider command, event, or ledger mutation is
attempted.

If `peer` resolves, pass the brief literally through quoted-heredoc stdin.
Choose a delimiter absent from the brief; never interpolate its contents:

```bash
peer hire <agent> - <<'PEER_BRIEF'
<brief>
PEER_BRIEF
```

Use the literal agent from `$ARGUMENTS`; preserve quotes, backticks, `$()` and
other text in the body. Do not run a separate preflight: the same call checks the build and environment. Capture
stdout and stderr. On exit `0`, stdout carries each successful voice's body, after
the bead id when the hire is tracked. Relay it without re-summarizing. On any
non-zero exit, surface stderr **verbatim** and stop — the failure reason
(fence refusal, provider failure, precondition failure, or transaction
failure) is already named there per `docs/design/bridge-contract.md` §5;
never retry with a raw `codex` call as a fallback.

One exception to stopping on an error: on macOS, `codex` and `gemini` start
their own sandbox and cannot do that inside the host's. When Bash is sandboxed
and stderr says `already inside a macOS Seatbelt sandbox` or `codex
login status was unavailable`, offer to run the same command once outside the
Bash sandbox, through the host's normal permission prompt. If that is declined,
stop. Never add `--unfenced`.

A fenced hire's result is a captured deliverable, not certification that the
repository gates passed: full gates are not run inside the fence. After capture,
have the full gates run outside the fence before treating the result as
certified. `peer receipt` and `peer result` repeat that boundary for hires.

This command never teaches the caller a transport flag — agent and brief are
the whole surface.
