# 0015. Panel evidence stays bound to its invocation

## Context

Legacy panel wrappers capture answers through command substitution.
Subprocess variables die at that boundary. Concurrent writers and
offloaded runs also make a fixed status filename unreliable on its own.

## Decision

Use explicit sidecars to cross the subprocess boundary. A local usage
read checks the launch watermark when supplied. An offloaded usage
sidecar shares a filename across remote requests. The transport compares
its internal ID with the ID recovered from the captured reply, then
writes a caller-retagged sidecar. Missing or unmatched evidence yields
an empty usage field without aborting the consult. Declared model labels
and observed model identities are separate
facts. Archive raw response bytes before interpreting the delimiters.
A missing closing delimiter is a failed capture and the partial output
does not become an answer.

Use the same sentinel scanner for response text and byte accounting.
Interpret delimiters with surrounding whitespace or CRLF while
preserving the archived raw bytes.

Run-scoped event output and append-only merges preserve other invocations'
rows. The panel merge deduplicates by event ID and appends each new
record in one write. The read-then-append dedup step allows duplicates
if the same run is merged concurrently. Go event streams use writer ID
and sequence to distinguish separate producers. Both append paths
attempt to terminate a short write to reduce the risk that a torn
record swallows a later entry.
The default event root is resolved at the caller's repository.
Relative overrides must not create a nested state directory when a
hook starts in its config folder. A hook with an uncontrolled cwd uses
an absolute override. A run's code provenance refers to the emitter's
own checkout. A test gate attests to that exact revision.

Research retries a failed consult at most once when a fallback model is
configured. The time bound must reach descendants, since they may keep
the command-substitution pipe open after the consult shell dies. GNU
timeout owns a process group. The Perl fallback has both parent and
child establish that group to cover the fork/exec race. A panel with no
usable opening responses has no basis for synthesis.

Exit 2 from a consult marks an unavailable or skipped seat. Report that
outcome without counting its diagnostic as a completed review.

The opt-in Stop review counts working changes and commits since session
start because review can run after a commit. Untracked files are outside
its thresholds.

The teammate wrapper passes a separate hook root for each invocation.
A shared configuration would race another teammate before either has a
conversation ID. Pass registry correlation only to that hook’s child
process.

The teammate Stop hook records observation with an empty decision so it
does not hold the agent open.

## Consequences

The local freshness window cannot establish invocation identity for
concurrent consults. The recorded outcome distinguishes seat refusal,
timeout, capture failure, and a usable partial panel.

The legacy teammate Stop hook can backfill a pending conversation ID
for its own registry row. It must not replace a proven ID or let an
unrelated registry path become an event workspace. The registry
capability is provided to the hook without forwarding it to ordinary
seat tools.

## Explicit destinations, handoff verdicts and teammate continuity

An unwritable explicit event destination fails to preserve one stream
of record. With no Git root, default event resolution anchors to the
current working directory.

Approve a handoff only on an explicit verdict token after a recognized
label. Evaluate negative verdicts first. Missing or ambiguous verdicts
request changes because incidental approval words and scores supply no
approval evidence. Resolve the judge persona before making review files.

A teammate nudge requires a proven conversation handle. The Gemini
wrapper gives the nudge its own hook-discovery root and withholds that
registry capability from ordinary seat tools. Stop-hook and wrapper
records can report the same completion under different event IDs, so
the lifecycle consumer deduplicates by turn.

## Event append and observed cost

The Go event writer and the Python append merge share a 512 KiB record
limit. Oversized records can stop a scanner and hide the rest of the
stream. Mark truncation before appending. Append preserves the source
sequence numbers. A streaming watch has no bounded batch for the
append path's deduplication.

Codex input totals include cached input across requests in a turn.
Repeated prefix transmission can dominate the input total even for a
short brief. Attribute partial costs to the voices that reported them.

The synchronous event forwarder leaves time-bounded background dispatch
to the installed hook caller. Per-writer run streams preserve sequence
custody. A launch-provided run ID correlates sessions. Only a primary
session start writes the repo-local latest pointer.

Legacy Claude and Gemini response files carry framing. The legacy
Codex response file holds the unwrapped body and adds framing for
stdout. Archive discovery follows the wrapper's request ID, which can
differ from the lock's request ID.

## Panel result custody and teammate scope

Use the same result object in CLI JSON and MCP structured content.
A panel-wide read failure and a provider failure have distinct meanings.
One unreadable voice cannot hide its siblings. Admission can be visible
before responses arrive. A panel token counter remains unknown when a
finished voice did not report that counter.

The teammate Stop hook receives an invocation-scoped registry file.
Before a first turn, a conversation ID can be absent for multiple
teammates. Resolve the event workspace from the admitted registry file
because the vendor starts the hook from its config directory.

## Persona evidence and compatibility

Compute composed persona identity from its declared frontmatter name,
normalized rendered prompt and versioned composition inputs. A file
rename alone leaves the name unchanged. A stable fallback label
identifies an invocation with no composed persona.

The disabled host forwarder leaves stdin unread and starts no child.
The enabled path detaches the bounded writer so it cannot hold up the
observed session. Admit legacy merged events with their original
sequence number so a compatible merged stream remains readable.

The legacy teammate sweep retires by time since its last usable
observation. With no positive heartbeat the reason is timeout-based
suspicion. Attribute the event to the sweep invocation so it remains
distinct from the teammate's own stop evidence.

A same-stance preview leaves the rotation index unchanged and preserves
the next slot in the balanced schedule.

On 2026-08-03, six agy 1.1.10 observations saw the same Stop-hook model
label for different requested models. Keep the hook label as diagnostic
evidence. The provider observation establishes the resolved model.

The legacy registry atomically replaces whole records. A wrapper and
a Stop hook can read the same prior row. Atomic publication protects the
file from tearing while a later replacement can still erase the earlier
writer's fields.

A legacy sweep dry run reports its candidate retirements without
changing their state.
