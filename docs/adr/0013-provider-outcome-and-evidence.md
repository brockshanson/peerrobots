# 0013. Provider outcomes retain evidence and proven continuation

## Context

Vendor processes can exit successfully while reporting an error. A
stream can start with a conversation identifier before the turn has
produced a result. Host output can also be truncated or lose its link to
the invocation that produced it.

## Decision

Parse the complete blocking result or the last terminal stream frame.
A stream init observation can corroborate the model chosen for a turn.
A completed model record establishes it. A seat-neutral status preserves
structured vendor evidence without guessing from assistant prose.
Separate policy refusal from generic invocation failure. Report contradictory text and terminal failure as an ambiguous outcome.
Preserve refusal text as evidence when the adapter has a usable
refusal record. A Gemini tool denial alongside useful text is an additive
warning. The headless re-auth marker takes precedence over the zero-token
refusal heuristic. That heuristic has measured support for one filter
category in both wire formats. Other categories remain unmeasured.
Gemini's optional structured stderr record augments the generic error
when present. Field spellings in its original mapping were provisional.
Amended 2026-12-12: the provisional field spellings were
wrong for agy 1.5.28's structured stderr record — the real keys are
`short_error`, `error_code` (numeric) and `code_kind`, not `message` and
`code`. agy 1.5.28 also surfaces the SAME filter category the zero-token
heuristic measures in a THIRD wire shape: a non-SUCCESS envelope (exit 3,
empty response, zero usage) carrying that record with
status="UNKNOWN"/code_kind="grpc"/error_code=2, where the older agy said
SUCCESS with zero usage. grpc/UNKNOWN/2 alone is agy's generic
unclassified-exception catch-all, not a safety-specific code, so the
classifier also requires `short_error` to contain agy's own fixed phrase
"blocked by content safety filters" — the vendor's own error text, not
assistant prose, so this stays within the no-guessing-from-prose rule.
An AGY_ERROR outside that combined shape (a real transport status, or
grpc/UNKNOWN/2 without the phrase, e.g. a bare executor crash) stays the
generic structured-error outcome, since only the one shape is measured.

A failed first turn does not establish a new continuation. A failed
resume keeps the incumbent proven handle when the provider supplies no
replacement evidence. On successful Gemini envelopes, a different
conversation ID from the requested ID indicates a fresh conversation and
is retained as diagnosis. A fresh request or continuation uses the same
workdir and applicable fence. An initial session ID printed on failure
can support diagnosis without authorizing future resume.

The caller gets an explicit recovery pointer when an MCP body exceeds the
budget. Reserve room for the truncation notice and keep CLI and MCP
structured output on the same schema. Embed referenced schemas with their
identities so a client can validate locally. Per-request MCP protocol
negotiation leaves established legacy Roots state intact. Discovery must
be reachable before a modern caller decides whether to fall back.

Workspace selection resolves directories and symlinks against the
operator allowlist. An explicit allowed workspace wins, then a sole
configured folder. Legacy Roots hints can resolve ambiguity only
inside the allowlist. Freeze attachment contents against the selected
workspace before invoking the seat so a later resolution cannot pick
up files from a different directory.

Apply the same workspace confinement to MCP context and answer-format
inputs before passing their file contents to the provider.

Direct CLI callers can provide panel context and answer-format files
outside the repository because the operator chooses those files.

A missing result blob is named in the ordinary diagnostic. Keep its
recorded host filesystem path in the debug cause.

## Consequences

The authoritative records are the provider frames, saved output, and
persisted receipt. Spawned command status, progress output, and assistant
text remain useful evidence with distinct meanings. A local path or
unconfirmed identity cannot become a caller-facing claim by accident.

## Later reads

A result read chooses the highest recorded turn even when that turn
failed. It can name earlier turns with usable bytes. Digest verification
checks local content against the provider receipt before emitting it.
Reading is separate from acknowledgement, which is an explicit state
change with its own terminality check. If an acknowledgement fails after
a successful read, the acknowledgement failure owns the exit status.
The blob path addresses same-machine recovery. Cross-machine retrieval
would require a separate transport with end-to-end digest verification.

Gemini has a per-invocation print ceiling so an idle caller cannot block
forever on the vendor default. The driver uses the applicable caller
deadline when choosing its bound. On agy 1.1.28 and later, a measured
timeout could return a zero process exit with partial stdout and a
timeout diagnostic. Classification reads that diagnostic and keeps
partial response evidence while reporting the timeout.

Require the measured stderr lead-in for timeout classification. Generic
timeout wording can accompany an unrelated or completed turn.

When symbolic links are unavailable, the Windows credential-copy
fallback uses the native ACL API to restrict access. This keeps the
restriction independent of shell availability and command output.

## Telemetry evidence and relocated response custody

A silence event compares time since a decoded event with time since a
raw line when one is known. Both measurements share a clock read,
and a raw line can establish activity even when decoding failed.
The transport observes newline-delimited reads. An incomplete line
may leave the raw-line silence counter advancing while bytes arrive.
Keep event ordering explicit when clock precision produces ties.
Telemetry backpressure affects evidence coverage without deciding the
result. The v1 coverage summary records emission failures in its
scanner-error field.

Gemini tool joins scope the step index to the conversation ID. Message
observations expose sequence, length and digest while the result path
owns retrievable assistant text. Short re-auth responses can arrive
inside successful shell consult envelopes. The size gate keeps longer
reviews quoting the same marker from being classified as launch failures.

A relocated restore resolves response blobs by digest inside the active
blob root. A legacy absolute path is eligible only within the resolved
active state root. Verify bytes against the receipt before returning them.

## Observed models, wait receipts and tool joins

The legacy Claude JSON array carries the observed model on the assistant
message. An init record precedes inference. CLI 2.1.221 was observed
resolving an alias across model families without warning. The legacy
Codex JSONL wrapper correlates the thread ID with the recorded
turn_context to resolve the observed model.

A separate Claude CLI 2.1.223 observation on 2026-08-06 recorded
Sonnet after a Haiku request. Compare the observed identity even when
the provider reports a successful invocation.

On Codex CLI 0.154.0, request capture distinguished the generate:false
prewarm from the larger turn request. The repository-instruction switch
removed repository instructions on that invocation while host-level
instructions and the vendor prompt remained.

MCP validates the single seat before constructing CLI argv. A flag-shaped
seat could affect parsing before the argument separator, and a comma list
could enter the multi-seat path. The running wait receipt carries the
minted ID and admission budget. Validate its shape before interpreting a
timeout as continued work. A later read uses the same ID and turn.

Codex per-turn telemetry records completed-message counts, lengths and
digests. Raw bytes remain available through the result path. Tool item
IDs are scoped to the engagement. When a post arrives without a pre,
the driver marks the synthetic pre and leaves latency absent.

## Transport completion and missing metrics

In the legacy shell consult path, the direct Codex CLI can request web
search per invocation. The measured companion 1.0.4 task interface
reads app-server configuration without a corresponding per-call option.

Retry the companion after a nonzero exit or a zero exit with empty
stdout. Long web-search turns sometimes ended without the final answer
frame. The direct CLI route stays single-shot.

Provider exit and pipe drainage are separate. On Linux, cancel and
post-exit cleanup signal the owned process group. Inherited stdout or
stderr descriptors get a bounded grace period because a descendant can
retain them after its provider exits. A wait-delay caused only by held
descriptors preserves the successful provider result.

Token metrics distinguish a reported zero from an omitted counter.
Keep the zero and leave the missing value absent.

## Legacy model evidence, usage and MCP handoffs

The legacy Gemini wrapper resolves the model from the backend
propagation log record. A requested label can appear elsewhere in
the log, and the measured JSON envelope carried no model field.
Compare normalized display label and requested slug because the
provider can successfully fall back for an off-menu request.

Take the turn outcome from the JSON envelope separately from the
observed label recorded in the log.

Codex CLI 0.149.1 on 2026-09-02 reported a content-only refusal with
the same successful frame and nonzero usage as an ordinary turn.
That shape supplies no structured refusal evidence. The mixed
regression combines observed error and completed-assistant shapes
to check ambiguous classification.

On Unix the Claude roster guard signals its owned process group.
Killing only the immediate child can leave descendants holding pipes
and delay Wait. The process group leader identifies the target group.

The roster check reads its initial record while the process is running.
Keep the CLI’s required verbose stream JSON framing. Batch JSON becomes
readable only after the process exits.

After a roster mismatch, bound the time the caller spends waiting and
leave reaping active. A racing descendant can retain a pipe even after
the group was signaled.

Normalize provider counters before pricing so cached inputs and included
reasoning are charged once. A SKU missing a necessary rate cannot
provide an estimate. Prefer observed identity. An estimate using
requested identity discloses that input.

MCP measures advertised tools by compact JSON bytes. Legacy hosts
must compile each schema independently, including both completion and
running receipt shapes for a mixed return. Claude Code 2.1.317 was
observed withholding output schemas from model context. Their bytes
still affect serialization and parsing work.

The same version was observed giving the model structured result
content in place of the text block. Put actionable result signals in
the structured fields as well.

## MCP discovery, progress and argument admission

Gate the experimental inspector tool, resource and advertised capability
on explicit enablement. The UI bundle carries no engagement data.
Evidence arrives through authorized, negotiated status or paged-result
reads. Experimental hire discovery also requires configured start
authority and evaluates capacity per call against the same state root.

A progress token opts into updates. Report increasing progress without
a fixed total because the turn length is unknown. Reuse the status read
model and stop updates after client cancellation. Prompt discovery
supplies instructions and arguments. A later tool call owns admission
and spending.

Translate process-specific diagnostic advice into actions available
through MCP. A chat caller cannot enable debugging through the server’s
process environment, so the hint points to doctor.

Validate tool arguments before resolving a launcher, executing CLI
children or mutating state. An ignored key could otherwise leave its
intended constraint unapplied. The test uses a corresponding valid call
as a positive control. On Windows the provider uses a job object for
descendant cleanup. If setup fails, the direct-child fallback has
narrower reach.

A guarded JSON CLI invocation preserves a diagnostic already emitted on
stdout because it can carry custody or budget data. A failed invocation
with no stdout synthesizes a fallback object from the first stderr
diagnostic while forwarding stderr. A terminal provider outcome requires
agreement between the process exit and stored outcome. A wait timeout
and provider failure can share an exit code while retaining different
recorded states.

A bounded ask that outlives the wait returns a running receipt and the
detached engagement ID. Share successful rendering and exit
classification with synchronous ask. The follow-up hint names both MCP
and CLI actions because the receipt crosses both interfaces.

The foreground wait leaves the detached worker running under its seat
timeout.

MCP result links use locators supplied by the CLI. A locator can name the
current page, a continuation or a captured panel voice. The resource read
serves that same object when the original tool reply could show only a
bounded portion inline.

Embed the published CLI JSON schemas and advertise their definitions
with the tool schema. Claude Code 2.1.312 refused a tool when its schema
referenced an external identifier the host could not resolve.

Claude Invoke and Resume place an option terminator immediately before
user text. The measured parser otherwise interprets dash-leading text as
an option. A receipt read uses the same selection as metadata-only
result without opening the response blob. It omits locators and unsafe
diagnostics from the receipt surface.

Codex Invoke ends option parsing before the user text. CLI 0.154.0 on
macOS treated a dash-leading positional value as an option without
that boundary. agy takes the entire prompt as the next value after -p.
The 2026-11-03 measurement accepted dash-leading text at that boundary.

Claude's runner attributes an exit before the first stream line as a
typed pre-start outcome. That in-process fact can let nudge restore
the previous row if it still owns admission. After provider entry, the
failure remains a recorded turn. Streaming telemetry observes completed
JSON blocks separately from terminal envelope attribution. A result
without a tool start supplies no tool identity.
