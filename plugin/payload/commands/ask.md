---
description: Consult one agent or a panel (codex, gemini, claude, or copilot) and return a bounded answer inline
argument-hint: <agent>[,<agent>...] "<request>"
disable-model-invocation: true
allowed-tools: Bash
---

# /peer:ask

Consult intent (`docs/design/bridge-contract.md` §2): a bounded question, an
inline answer, effect `engage`.

Resolve `peer` with `command -v peer`. If that fails, do not fall back to a
raw provider CLI call (`codex`, `agy`, `claude`) — originate exactly this
message and stop: `peer: unavailable: this command requires \`peer\` on PATH.
Install the approved PeerRobots release for this host, then run \`peer
version --json\`.` No provider command, event, or ledger mutation is
attempted.

If `peer` resolves, pass the request literally through quoted-heredoc stdin.
Choose a delimiter absent from the request; never interpolate its contents:

```bash
peer ask <agent> - <<'PEER_BRIEF'
<request>
PEER_BRIEF
```

By default the agent can read this project, except credential files that peer
hides, and what it reads goes to its provider. It cannot change the project, and
it does not know this conversation. When the request names a file, or cannot be
answered without one, add `--attach <path>` for each before the heredoc, such
as `peer ask <agent> - --attach internal/fetch/retry.go <<'PEER_BRIEF'`. Attach
files inside this project, not folders, and only what the request needs.

Use the literal agent from `$ARGUMENTS`; preserve quotes, backticks, `$()` and
other text in the body. The agent `<agent>` is `codex`, `gemini`,
`claude`, or `copilot`. `agy` also means `gemini`.

Several agents joined by commas with no spaces, such as `codex,gemini`, are a
panel: pass the list as one word in place of `<agent>`. Each agent answers without
seeing the others, and stdout carries every answer under its agent's name. Relay
all of them, and do not merge them into one. A panel can finish with some agents
unanswered; stderr and stdout name them, so say which.

For installation or sign-in troubleshooting, `peer doctor` reports offline
evidence and fix commands without calling a model. A normal ask does not require
a separate preflight: the verb performs its own authoritative compatibility
check inside the same transaction as its effects. Capture stdout and stderr.
On exit `0`, relay stdout as the answer.
On any non-zero exit, surface the captured stderr **verbatim** and stop —
never summarize, never interpret, never retry with a raw provider call.

One exception to stopping on an error: on macOS, `codex` and `gemini` start
their own sandbox and cannot do that inside the host's. When Bash is sandboxed
and stderr says `already inside a macOS Seatbelt sandbox` or `codex
login status was unavailable`, offer to run the same command once outside the
Bash sandbox, through the host's normal permission prompt. If that is declined,
stop. Never add `--unfenced`.

If a later request asks to recover a consultation but no engagement id is
known, run `peer status --all` to list timestamped candidates and ask the
operator to confirm one before running `peer result <engagement-id>`. Never
substitute `peer result --latest`: it is a guess, not necessarily the run in
question.

To stop a detached ask, confirm the engagement ID and run `peer ask kill <id>`
on the worker's host. A stale lease prevents signalling. Check the recorded
outcome with `peer status <id> --json` before reporting the ask as cancelled.

This command never teaches the caller a transport flag: agent, request and the
files it names are the whole surface. No `--model`, timeout, or capture-path detail belongs in
this command's own vocabulary — those are `peer ask`'s, not this wrapper's.
