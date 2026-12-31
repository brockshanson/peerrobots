# Five operator questions before an ask

This is the short route through the questions that change how an operator
writes a `peer ask` brief or recovers its output. It describes local `peer`
state. It does not establish a provider's retention or training policy.[^1]

## I lost the answer in stdout. How do I get all of it back?

Every completed turn has an engagement ID. Re-read the response with:

```sh
peer result <engagement-id>
```

The response bytes go to stdout. Who answered, the recorded tokens and any limit
that was not enforced go to stderr. `peer result <engagement-id> --json` carries both in one
machine-readable object. If the ID is gone too, run `peer status --all` to list
timestamped candidates and ask the operator to confirm one before `peer result
<engagement-id>`. `peer result --latest` remains available as a convenience,
but it is a guess, not necessarily the run in question; stderr and JSON
name the run it picked.

This recovery is local to the machine that holds the engagement state. It
checks the response bytes against the recorded digest before returning them;
it does not ask the provider a second time. `peer help envelopes` documents
the envelope and blob paths when an operator needs to inspect the stored
record, but `peer result` is the supported recovery path.

## Can an agent read files from my repository?

Yes. By default an `ask` can read the project that holds the current folder,
except [credential files](roles.md#limit-reads) that peer hides, and what it
reads goes to its provider. It cannot change the project: it can write only in a
scratch folder of its own. On Windows, `claude`, `copilot` and `gemini` are not
shown the project. To limit an ask to what you attach, set `read: worktree` in
`policy.yaml` or in a role. If peer cannot hold an agent to the project, or cannot
show it the project, the answer carries a warning.

To make sure the agent has one file, attach it:

```sh
peer ask codex "Review the attached retry logic." --attach internal/fetch/retry.go
```

Attachments are copied to `attached/` in the scratch folder, and the brief
names each copy by its full path. They are capped at 64 files, 1 MiB per file, and 8 MiB in total.

To send a change instead, name a Git revision or a range:

```sh
peer ask codex "Review this change for bugs." --review HEAD~1
```

`--review` attaches the diff and the full text of each changed file. A single revision
means everything committed since then, and changes that you haven't committed are left
out. Deleted and binary files appear only in the diff. The diff counts as one file, and
the limits above apply to the diff, the changed files and your `--attach` files together.
If they don't fit, peer refuses the ask and says which limit was passed.
`--review-diff-only` leaves the changed files out and attaches only the diff.

For the live, per-agent filesystem boundary on this machine, run:

```sh
peer help seats
peer help seats --why
```

The first command lists each agent's limits; `--why` names what holds each one.
Use `--attach` whenever the answer needs particular file contents.

## Does the agent see my caller context?

No. An agent does not inherit your conversation, shell, environment, editor
state, or the files you happen to have open. Put the task, relevant constraints,
exact path names, and the precise question in one self-contained brief. Attach
the exact files whose contents matter. It can read the project's files, but it does
not know which ones you mean.

## Where does token usage land?

Each turn's envelope records whatever usage counters the provider reports:
input, output, thinking, cache-read, cache-write, and—when the provider
supplies it—reported currency cost. `peer result <engagement-id>` prints the
total after the answer; `peer result <engagement-id> --json` exposes each counter
as `.usage`. A missing counter is reported as missing, not invented as zero.

For totals across captured engagements, use `peer ledger seats` or
`peer ledger bead <bead-id>`. Those are historical summaries; they do not ask a
live provider for a meter.

## How do I stop a detached ask?

Run `peer ask kill <engagement-id>` on the worker's host, then check
`peer status <engagement-id> --json` for the outcome.

```sh
peer ask kill <id>
peer status <id> --json
```

The command uses the local worker lease to stop the process tree, records
cancellation in the registry, and preserves any existing receipt. A terminal
engagement returns its current outcome. A stale lease prevents signalling. If
the row is stranded and the operator accepts the uncertainty, first inspect
status, then run `peer ask kill <id> --confirm-stranded`; it clears the row to
`error` without signalling a PID, replaying a provider, or replacing a
durable result.
For synchronous MCP asks, an explicit cancellation requests the same action.
A host disconnect stops waiting and the detached ask continues. See the
[MCP cancellation contract](peer-mcp-protocol.md).

## Source-free walkthrough check — 2026-10-17

This check used only the shipped CLI help, this reference, and the README—not
driver source or `.peerrobots` spelunking. It is a regression screen performed
by the change author, so it is single-custodian evidence rather than an
independent usability study.

| Fresh-user question | Natural answer path | Answer available |
| --- | --- | --- |
| Full answer after lost stdout? | `peer ask --help`, then `peer result <id>` | Yes: replayed answer and recorded usage. |
| Can an agent read my repository files? | `peer ask --help`, `peer help seats --why` | Yes: by default an ask reads the project, and what it reads goes to the provider. `read: worktree` limits it to what you attach. |
| Does it inherit caller context? | `peer ask --help` | Yes: no chat, shell, or open files; write a self-contained brief. |
| Where is usage recorded? | `peer ask --help`, `peer result --help` | Yes: result total or JSON `.usage`; envelope is the durable record. |
| Stop or cancel a detached ask? | `peer ask kill --help` | Run `peer ask kill <id>` on the worker's host and check its recorded outcome. |

Before v1, repeat this with an independent new operator who receives these
surfaces but no source checkout. Their ability to answer all five questions is
the usability verification this desk check cannot provide.

[^1]: [Provider data-retention reference](provider-data-retention.md).
