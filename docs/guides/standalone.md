# Using peer from a terminal

*Core. Local engagement capture; no host integration or shared Beads ledger required. This is the whole product for most uses.*

```sh
cd ~/some/project
peer ask codex "Review the attached file for correctness bugs. Two findings maximum." --attach path/to/your-file
```

Illustrative output, not a live run: this transcript is captured offline on
macOS, with the provider's answer, model and usage figures canned, and no
provider was called. Running the command yourself calls the agent for real.
There is no offline or demo mode. In a terminal it looks like this:

```
codex  gpt-6.1-terra  12s                             unreviewed  4jk1sg
────────────────────────────────────────────────────────────────────────
1. High: the loop returns nil on the first error, so a failed call looks
   like a success.
2. Low: there is no delay between attempts, so a brief outage uses up
   every retry at once.
────────────────────────────────────────────────────────────────────────
4,875 tokens  $0.0051 list  ask 1/24 this hour

reply  peer nudge 4jk1sg '<message>'
check  peer judge 4jk1sg
done   peer ack 4jk1sg --turn=1
```

The first line names the agent, the model, the time taken, the state and a short
id. The model comes from the agent's own session log; when it differs from the
one you asked for, the line shows both. With one model, the answer is the only thing on stdout.
`list` is what the tokens cost at the public price, not a charge. `ask 1/24`
counts against `PEER_ASK_LIMIT`, a cap per rolling window that failed asks also
use up. `reply` continues the same session; an agent that kept no session shows a
command for a new ask instead. Piped or in CI, peer prints stable `peer:` lines
instead, and `--json` gives a calling agent the same facts plus `next_steps`
([Reading an ask result](../reference/reading-ask-results.md#reading-an-ask-from-an-agent)).

Every command that takes an id accepts the short one.
`peer help seats --why` shows what the agent was allowed to touch on your
platform.

```sh
peer result <id>                        # the answer again, plus token usage
peer status --all                       # timestamped candidates when the id is unknown
peer result <id> --json                 # usage and answer for scripts
peer ack <id> --turn=<n>                # mark only the turn you reviewed as seen
```

Use the `done` command from the answer. If the job has changed, read the
new turn before marking it seen. Without `--turn`, `peer ack` marks the newest
turn when the command starts and prints its number.

When the engagement id is unknown, use the timestamped `peer status --all`
candidates and ask the operator to confirm one before `peer result
<id>`. `peer result --latest` still works as a convenience, but it
is a guess, not necessarily the run in question; stderr and JSON name the run
it picked.

```sh
peer status --all                       # every engagement in this project
peer status <engagement-id>             # one engagement: state, facts, next command
peer status <engagement-id> --json      # the same read model, for scripts
peer ledger seats                       # usage, by agent
peer events <engagement-id>             # RAW provider-authored lines — read the warning
```

Other agents and options:

```sh
peer ask gemini "…"                     # needs `agy` on PATH or PEER_AGY_BIN
peer ask claude "…"                     # needs `claude` on PATH
peer ask copilot "…"                    # needs `copilot` on PATH
peer ask codex "…" --model gpt-5.6-luna # per-call model; precedence: peer help ask
peer ask codex "…" --detach             # returns an id immediately
peer ask codex "…" --timeout 10m        # answer, or exit 6 + id; the turn keeps running
peer wait <engagement-id> --timeout 5m  # block until terminal
```

**What an agent may touch.** peer runs each agent inside a *fence* with five
limits: file writes, network, local services, the engagement ledger, and
secrets (environment variables). File reads have
[their own limit](../reference/roles.md#limit-reads): an ask starts with your
project, and a hire with its worktree, the Git history, installed programs, package
caches and the project's installed dependencies. Each limit is
either **enforced** (a mechanism stops the agent) or **not enforced** (the agent
is asked to comply and nothing stops it; JSON output spells this `honor`).
Two defaults can surprise you. On Windows, a command can read the variables saved for
your account, such as with `setx`, so `secrets` is not enforced until
[`peer-setup windows`](../windows/support.md#saved-environment-variables) has moved them.
On macOS, `secrets: anything` or `read: anything` in `policy.yaml` can
[turn that limit off](../reference/roles.md#keep-other-programs-secrets-out).
Which limits are enforced depends on the agent, its version and your system, so ask peer:

```sh
peer help seats --why                   # what each agent can do, and the evidence
```

[How the sandbox works](../reference/sandbox.md) says what enforces them for each agent
on each system, and what they leave open.

The programs update themselves, so peer
[tests the limits again](../reference/sandbox.md#check-it) when one changes. If a new
version fails and no older copy passed, the job stops with `limit_check_failed`.
`limit_check` in the JSON output names the limit and the versions. With `read: anything`
for a `gemini` ask or `secrets: anything` for `codex` on macOS, there is no test, and a
version peer hasn't measured runs with a warning instead.

Native Windows has the same test for all four agents, with one more exception: a `gemini`
ask or hire with web search isn't tested, and a version peer hasn't measured runs with a warning.

`ask` and `hire` do refuse (`fence_unenforced`) when peer can't limit writes for
another reason, such as a failed sandbox check. MCP `peer_ask` refuses too. The
refusal says why. To run it anyway, pass `--unfenced --confirm-unfenced` on the
command line, and `peer receipt` then marks the run UNFENCED. MCP never passes
those flags.

The fence is local. It says nothing about what the provider keeps; see the
[provider data-retention reference](../reference/provider-data-retention.md)
for each login path's terms.

**Where state lives.** Under the Git toplevel's `.peerrobots/`: the registry,
envelopes, blobs, scratch space, and `events/events.jsonl`, even when you run
from a subdirectory. `PEERROBOTS_DIR` overrides that root. Outside Git, peer
uses the current directory if writable; launched from `/` or an unwritable
directory, it uses the per-user config location
(`~/Library/Application Support/peerrobots/state` on macOS,
`$XDG_CONFIG_HOME/peerrobots/state` or `~/.config/peerrobots/state` on Linux).

**What it records.** Recordings can contain prompts, code and credentials;
nothing is redacted. The event stream holds each agent's raw tool commands, and
blobs hold full briefs and answers. On macOS and Linux peer keeps the state
root `0700` and the event stream and blobs `0600`, and tightens older ones on
the next write. On Windows it sets no ACLs: the directory's inherited
permissions apply. Copy, share or back up `.peerrobots/` as you would a shell
history file.

**Read-only target repos.** When peer cannot write the repo it runs in (a
sandboxed agent, a read-only mount, a checkout you do not own), set
`PEERROBOTS_DIR` to a writable per-user directory, such as
`~/.local/state/peerrobots/<repo-name>`. `ask` then works without writing the
repo. What changes:

- State is no longer next to the repo. Another clone, or the same clone
  without that variable, sees none of these rows, results or ledger entries.
- Backup and recovery must cover that directory
  ([local state recovery](../reference/local-state-recovery.md)).
- The event stream's `harness_sha` is still read from the working
  directory's Git HEAD, not from the state root.
- `hire` still needs a writable repo: `git worktree add` records each
  worktree under the repo's `.git/`, wherever the worktree itself lives.
Event streams written by older peer releases under `.agents/events/events.jsonl`
stay readable while the new stream is empty. `peer-setup` also records the
absolute path of each agent CLI in a per-user `peerrobots/seat-paths.json`, so
apps launched from a GUI (which don't see your shell `PATH`) can find them;
normal `PATH` lookup is the fallback.

**Recovery**

| Symptom | Do this |
|---|---|
| `no such file or directory: codex` | install the agent's CLI (see [Seats](../../README.md#seats)), or use an agent you have |
| an engagement is stuck at `invoking` | Run `peer reap` when the lease is expired and dead-process evidence is local. If liveness remains unjudgeable, inspect `peer status <id> --json`, then explicitly clear an ask with `peer ask kill <id> --confirm-stranded` (or use `peer hire kill <id>` for a hire). Neither path replays the provider or deletes retained output. |
| `peer status` shows `(parse_errors: N …)` | the event log has damaged lines; the good records still landed. `peer events <id>` to look |
| output looks stale | every response carries `checked_at` and `next_check_after`; re-run after that many seconds |


## Peer status tour

![peer status tour](../../demos/out/peer-status-tour.gif)

`peer status` with no arguments is deliberately narrow: open and errored rows
only, because finished history doesn't need attention. `--all` widens it. Both,
and the detail view, come from one read model that `--json` exposes unchanged.

This tour is recorded from a fixture at the release tag with the
[fixture builder](../../demos/build-fixture.sh), [transcript verifier](../../demos/verify.sh),
and [renderer](../../demos/render.sh). The README's hero GIF is not: its output
is recorded from a `peer` built from the checkout's HEAD, with a stand-in for
Codex, because it shows what the next release ships. See
[`demos/README.md`](../../demos/README.md).
