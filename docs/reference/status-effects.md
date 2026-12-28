# Activity and worktree residue

Recipient: operators reading `peer status`; scope: CLI observations, 2026-10-17.

The existing freshness capsule carries `last_activity_at` from admitted tool
pre/post events. Lease renewal, provider messages and query time never advance
that clock. Rejected tool names retain a fixed unavailable marker, never a
sanitized or truncated surrogate of the rejected value.

`last_effect_at` dates when the producer observed different Git residue after
an established baseline. It is the sample time, not an exact write time. The
initial dirty worktree, a restarted observer, a changed HEAD or recovery after
an observation failure establish a new baseline and leave this clock empty.
`diff_added` and `diff_deleted` are checked integers describing current residue;
reported zero is distinct from unavailable. Status reads the evidence log and
never runs Git or writes a cache. Its timestamps are canonical UTC.

The producer samples before invocation, at completed tool calls, lease cadence
and terminal events through the existing event writer. Samples have a two-second
shared deadline, capped Git output, at most 4,096 untracked files and an 8 MiB
patch/untracked-content bound. Two samples must agree before a result is emitted.
The canonical Git top-level must equal the engagement's canonical workdir: a
scratch directory nested in another repository never measures its ancestor.

Counts include staged and unstaged tracked changes against HEAD, and nonignored
untracked regular text files. Tracked symlink changes are Git's textual link
residue; untracked symlinks and nonregular files refuse the sample. Ignored
files do not participate. Unborn repositories, changed submodules, binary
residue, deleted worktrees, failed/inconsistent reads and platforms without the
safe beneath-root reader report unavailable. Darwin and Linux have that reader;
other platforms fail closed. A HEAD change resets continuity. Untracked files
with no final newline count their last nonempty line. Git environment redirects,
system/global configuration, optional index writes, text conversion, filesystem
monitoring and external diff commands are disabled. Project Git attributes may
still narrow the sample to unavailable, but cannot authorize external conversion.

Readonly briefs suppress residue in status. Research-and-report work can have
no worktree changes throughout an entirely successful engagement. Residue is
necessary for some kinds of work and never sufficient evidence of progress:
repeating the wrong edit can advance this clock. These fields emit observations
only. They do not decide health or stuckness; the reader draws that inference.
Legacy hire rendezvous diagnostics retain their separate existing meaning.

## Evidence-plane misses

Each original event append classifies the status vocabulary before lossy command
summarization. `closed_set_misses` is keyed by field and original untrusted value,
with integer counts. Literal commands outside the admitted binary/argv grammar
(including unknown binaries and compound shell syntax), rejected summary binary
vocabulary, unknown silence observations and event discriminators are counted.
The same command repeated in pre and post is two observations, not two unique
executions. `closed_set_invalid` separately counts malformed tool names, exit
codes, summaries and undecodable data; these are shape failures rather than
vocabulary evidence. These keys remain untrusted evidence and do not cross into
status. Other writers bypassing the canonical Go writer do not gain fabricated
historical counters; their original events remain available for retrospective
analysis.

Oversized events keep per-field `closed_set_miss_counts` and
`closed_set_miss_keys_lost: true` when raw evidence keys cannot fit. An effect
observation lost to the event cap becomes an explicit unavailable sample with
the append timestamp, so status cannot retain a stale positive effect. Accounting
rides the same atomic append; no recursive miss events are emitted.

## Validation

Targeted Go tests exercise actual persisted concurrent writer output, positive
command admission, a known miss, oversized evidence, producer lifecycle hooks,
content changes with identical line counts, initial dirt, unavailable/recovery,
readonly suppression, nested repositories and malformed effect admission.
Mutation entries are in `tools/floor/mutations/wave-j-effects.json`; final
coordinator proof reports whether those mutations were executed successfully.

## Sanity-check

These are single-custodian measurements of local fixtures. No live provider or
native fence test is implied. Runtime artifacts inside an engagement worktree
participate when Git does not ignore them; the observer does not silently
exclude files by perceived purpose.

Attribution: GPT-6-based Codex, reasoning effort unavailable, Codex desktop app,
2026-10-17.
