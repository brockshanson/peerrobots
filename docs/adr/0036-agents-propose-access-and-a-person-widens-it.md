# 0036. An agent can check and propose access, and a person widens it

## Context

Agents start most of peer's jobs and write many of its roles. They could learn
what a job may touch only by starting it and reading the refusal, and could
check a role only after saving it. Nobody could list the jobs that had been
allowed more than the policy allows today.

## Decision

`peer access`, and `peer_access` over MCP, answer three questions: what would
this job be allowed, does this draft load and what would it change, and what
were past jobs allowed. The command never starts a job, calls a model or
changes a role or the policy.

`explain` runs the checks that a launch runs, up to the first record, so it
can't disagree with the launch about a refusal. It skips the sandbox test,
which starts processes, and says so.

`check` puts a draft through the parser that reads the saved file. The list of
separate mistakes is extra: when it finds none but the parser refuses, the
parser's error stands.

A draft that widens anything is for the person who runs peer to save, and so
is every change to `policy.yaml`. `check` says so in `apply.by`. This is a
message, not a lock: an agent that runs outside a sandbox as the same user can
write the file itself.

An unstated `read` or `secrets` counts as narrower than `anything`, because
stating `anything` turns the default protection off.

`audit` keeps three findings apart: a job allowed more, a job given the right
value that nothing enforced, and a job too old to have a record. It reports who
started a job only from what the job recorded. A person and an agent in the same
terminal look alike to peer, and the output says that.

A follow-up can be allowed more than the first turn, when the policy changed in
between. `grant` stays the first turn's, because it caps what the job may pass
on. The record's `widest` holds the most that any turn had, and `audit` reads it.
A record that this peer didn't save here gets `unknown`: a project can arrive
with records in it.

`check` never looks for the files that a draft names. Over MCP it runs outside
the agent's sandbox, so an answer that depended on them would tell the agent
which files exist. Inside a job, `hidden` entries are counted, not named.

A refusal from `peer ask` carries the same `setting`, `fix`, `ask_person` and
`runs_on` as `explain`. They are optional fields beside `code` and `message`,
which keep their meaning.

## Consequences

A setting must be described in `role.Settings()`, or a test fails. The command,
the MCP tool and the schema read that list.

`explain` can say yes to a job that then fails, because sign-in, quota, the
vendor's service and the sandbox test come later.
