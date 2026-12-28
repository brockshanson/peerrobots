# 0014. Harness admission and lineage are resolved before the child runs

## Context

A nested PreToolUse hook needs the launching agent's engagement to
attach the child. On Claude Code 2.1.226, three observed nested launches
exposed the launcher's agent ID and type in PreToolUse. The matching
PostToolUse carried a tool-to-agent identifier only after the child's
nested launch had already happened.

## Decision

Resolve a launcher before minting its child. Peek at the oldest matching
pending mint by type within the session. Leave queue consumption to
SubagentStop. This join is best effort. Same-type launches whose hook
order differs from launch order can still be attributed incorrectly.

Claim a candidate engagement with an exclusive marker. A binder that
loses the same-agent append race rereads the first recorded binding and
releases only the claim it personally acquired. A race with all candidates
claimed waits briefly for a sibling's append. An incomplete trailing
record may still be in flight. Diagnose duplicate canonical claims and
allow a crash-stranded marker to deny that binding for the session.
The hook cannot attest to session teardown, so age cannot authorize
marker removal.

Agent hooks may return a complete input with an updated prompt so the
host's original permission system can still decide. They do not emit an
approval. Workflow admission can block, and post-admission enrichment
cannot block a later human prompt. An unmatched post hook cannot invent
the preceding admission. If a child never obtains a binding, report the
missing lineage.

## Consequences

A given engagement has at most one canonical launcher within a session.
The binding does not turn a heuristic match into an authoritative join.
A caller that observes an anomaly can investigate without rewriting the
outcome of a running child.

## Pending mint publication

Store each pending mint in its own file and publish it by renaming a
staged file. A shared read-and-rewrite queue could lose a concurrent
append. The filename uses a nanosecond key and a local sequence
because receipt timestamps have only second resolution. Harvest
prefers a matching type and falls back to the oldest entry when there
is no match. It claims a file through exclusive marker creation and
removes the payload for hygiene afterwards. On the tested filesystem
two callers could each report a successful unlink, whereas an
exclusive create had one winner. The marker is the ownership evidence.

The initial invoking and refusal records use whole-row saves while the
mint still owns the fresh ID. The invoking save precedes publication in
the pending queue. A refused mint never publishes there. Introducing a
writer that can discover the row through another route before either
save would invalidate this ordering assumption.

Harness admission compares the declared agent type's derived ceiling
with operator policy. The driver cannot shrink that type's structural
capabilities as it could grant a narrower request to a seat it launches.

## Inherited capability and harvest

A resolvable built-in definition with inherited tools presents an
unconstrained ceiling. A finite deny roster still leaves the open
MCP namespace reachable. Server behavior and separate file-read
denials are outside this harness measurement. The outer Workflow hook
can refuse the workflow, while unseen interior launches remain honor-only.

Workflow-interior Stop joins use the run token in the transcript path.
Using the ordinary pending queue would consume another launch's entry.
An exclusive engagement marker lets only one harvest capture, save
and emit evidence after a retry. The capture adapter uses mint-time
fence evidence, and reloads the terminal row under lock after I/O to
preserve intervening writes.

The pending queue claim and the engagement harvest claim protect
different effects. Seed the harvest claim when checking duplicate
capture so queue exclusivity cannot short-circuit the assertion.

## Binding record and hook response boundaries

A newline commits a binding record. Readers ignore an incomplete
trailing append so they can use the committed records and retry.
A malformed completed line fails binding because skipping it could
attach an agent to the wrong engagement.

Claude Code replaces the tool input with the returned updated input.
The hook round-trips every field and changes the prompt only. The
response can supply that input while leaving permission with the host.
Exit 2 signals denial on the PreToolUse failure path.

Omit the permission field so the host keeps the operator’s configured
approval behavior. If the hook cannot encode the updated input, refuse
the launch. The minted row has not delivered its assigned-artifact
instruction.

Lexical workflow inspection can conservatively reject a request.
It cannot attest to confinement of vendor-internal children after
launch when no per-child hook ran. Apply resulting state changes
against a fresh locked row.

The project definition lookup uses the workdir in the hook payload
because the hook process can have another cwd. Then check user
definitions and built-ins. User definitions can use symlinks.

Agent and Task grants can transitively reach shell and write tools even
when the launching roster lacks them. Treat delegation as a capability
separate from the launcher process's measured filesystem boundary.

Harness seat custody ends with the host session. A stop event supplies
no cross-session continuation. The measured stop payload supplied
neither model identity nor token counts. The envelope reports both as
unknown. The last assistant message can corroborate a missing artifact
without supplying the deliverable.

Harness admission compares the agent's derived ceiling with operator
policy using the schema's order from least to most permissive. An
unknown mode supplies no evidence of a broader mode.
