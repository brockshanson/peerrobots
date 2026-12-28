# 0010. Engagement transitions preserve durable custody

## Context

Detached workers, foreground callers and reapers can observe the same row
at different times. A terminal status, recorded admission or disposable
worktree is meaningful only for the turn and row from which it was derived.

## Decision

Nudge reserves the next turn under the registry row lock before preparing
durable brief or event records. Reopening the row clears its terminal
acknowledgement so a new failure appears in needs-you. A hire requires a
worktree to resume because the provider could fall back to the caller's
cwd. Reaping reserves removal by
clearing the workdir under the same lock after comparing the measured
row. A hire voice remains ineligible for nudge while its parent election
can still read receipts and retire losing worktrees.

Admission charges for an ask plan can precede worker start. An ask
child's creation stamp cannot predate the plan grant, including after a
backward wall-clock step. Workers wait out bounded transient admission
lock contention. A worker that cannot start and a reaper that confirms an
abandoned child can settle rows that would otherwise remain in flight.
The last child settles the ask parent on the same rules whether the
child finishes, is killed or is reaped.

A terminal hire parent can exist without an election claimant. Election
and kill require an eligible parent state in addition to an empty claim.
A terminal row cannot be reopened after the parent bead was released.

## Consequences

Late workers and stale observations cannot replace outcomes produced by
the lock holder. The detach, ask-plan, nudge and reaper regression tests
cover the transition boundaries.

## Detached hires and handoff

A hire parent owns the work item's claim. The detached workers each
finish a voice. A parent enters invoking before children are registered
because the registry rejects child admission under a minting parent.
Each voice carries its own durable effective brief because the assigned
artifact path depends on its worktree. The parent keeps the common brief
for redispatch.

The last finisher claims the election in a bounded row update. The
durable claimant marker owns the decision after the lock is released.
The claimant reloads sibling receipts from disk so the same finish works
when a sibling ran in another process. Gate evaluation, archiving and
ledger calls run outside the row lock. Only the current claimant may
commit the terminal transition. A losing claimant has no error to
report. A failed voice spawn terminalizes that voice alone, allowing the
remaining voices to settle the parent.

A fresh successful election claim creates one single-use in-process
attempt to invoke the judge. A stored claimant marker can confirm
that claim without authorizing another invocation. The MCP judge
requires an explicit valid winner index and nonblank reasoning. The
legacy judge retains its handling of an omitted index.

An explicit kill with worktree removal may reclaim the checkout after
retaining its artifacts. The branch reference stays so later harvest
can still read its history against the main repository. A locked
worktree requires a distinct operator decision. Redispatch creates new
worktrees because branch lookup is keyed on the new voice identities.

Resolve a handoff’s fork point to a commit. Legacy handoffs lacking the
field can use the oldest retained branch reflog entry before a warned
estimate. Reuse existing dependency and environment locations in the
handoff checkout to avoid reprovisioning.

## Delivery and ledger evidence

Store the composed brief after deciding the artifact contract. A
detached worker reads the same bytes as a foreground caller and receives
absolute state paths independently of its provider cwd. An ask worker
will only resume a row minted by the ask path. This keeps a harness row
from entering a different driver merely because it has the same seat name.

The orchestrator captures hire work outside the seat sandbox. The seat
cannot update the linked-worktree index in the main repository. Capture
runs even after provider failure, because an incomplete turn can still
leave useful files. It excludes the assigned output marker by its
worktree-relative name because its contents already have a durable blob.
When Git has no name and email, peer makes that one commit as
`peer <peer@peerrobots.invalid>`, and the result says so. It never writes
to Git's settings, and landing fast-forwards the same commit.

A capture failure keeps the worktree available and leaves any original
provider failure classification in the receipt.

The orchestrator applies ledger intents under current authority from the
parsed prefix of the intent file. An incomplete trailing line is distinct
from a corrupt committed line. The current workflow can apply an intent
even when Git capture failed. Gating that authority on capture is an
unsettled product decision. Archive paths and digests for retired voices
are carried by the existing retirement event so later harvest can find
them without widening the registry schema. A telemetry error cannot undo
a delivered winner or an archive already on disk.

Cancellation owns a terminal row and its primary receipt. A late harvest
may record separate evidence without resurrecting either.

The harness and transaction delivery paths share the missing-artifact
reason so callers can recognize it across both surfaces. The transaction
package stays independent of the harness driver.

Historical ledger queries remain available without the optional live
CodexBar meter. A failed lookup leaves current utilization unknown.

Bound ledger calls use the configured repository. Clear inherited
project and storage selectors while preserving server transport and
authentication settings. Parent validation requires a single returned
record with the exact requested ID.

## Registry locks and leases

An exclusive lock file's acquisition token is the ownership evidence.
The releaser checks that token before removing the lock. A stale breaker
moves the candidate to a private tombstone, checks the displaced file's
age, and attempts to restore it if it was fresh. Both operations retain
narrow races. Release can lose identity between its read and unlink.
Restoration can lose the path to a third writer and report the conflict.
Critical sections must finish within the stale interval. A row's mint
origin records host and process evidence before its first lease.

Stop joins the lease renewal goroutine before removing the sidecar.
Otherwise a rename already in flight could recreate a stopped lease.
The join deliberately waits for the filesystem, so an I/O stall can
delay shutdown. An immediate provider-PID update writes the sidecar
without publishing a second renewal event for the same counter.

Row replacement must succeed while a tailer holds the old row open.
On supported Windows filesystems, the writer uses POSIX rename
semantics and readers request delete sharing. The open handle can
finish reading the old row while later opens see the replacement.

## Worktree removal

Resolve the primary worktree from the linked worktree before removal.
Running deletion from inside the directory being removed can orphan the
branch when the next Git command loses its working directory. Running
from a different linked worktree can make Git test merge status against
the wrong HEAD. The explicit unmerged-removal path requires approval.

For an equivalent unmerged checkout, hold the exact branch and base
in a prepared ref transaction while ordinary non-force removal runs.
Abort on incomplete removal and bound the Git child and protocol reads.

## Custody on timeout, cancellation and restore

An MCP ask latches client cancellation while minting the detached
worker. Interrupting the mint CLI with SIGKILL could lose the engagement
ID. Once the ID is known, an explicit Stop can cancel the worker. Stdin
EOF and server shutdown leave it running. A mutating one-shot CLI call
can be cancelled before it starts and otherwise finishes with its
custody receipt.

A detached voice is registered before invocation. Only the locked
minting-to-invoking update authorizes launch, since separate resume
processes may both observe a minting row. Planned hire discovery reuses
read-only preflight and establishes whether an attempt is possible.
Request admission and capacity are separate. Resolve a missing archive
root via its existing ancestor before comparing prepared authority.

An in-flight worktree can be reaped only when the status lease
evaluation establishes abandonment. A mint with a lease uses the
invoking checks. A lease-less mint needs age and a recorded dead local
PID. An expired supervisor lease alongside a live provider is suspect.
The ordinary dirty and unmerged guards apply. A solitary assigned
result file can be exempted after successful harvest, with path,
regular-file, length and digest verification repeated after archival.

A live admission absent from the backup blocks rollback. Compare the
immutable parent and child admission projections before and after
restore to verify continuity.

## Admission and first-row evidence

Discover the repository before starting a hire. A cwd fallback could
create shared work and local state before Git rejects the checkout.
A newly created minting row must already carry the applicable fence and
basis. The conformance check captures this state before later writes
can repair an invalid first row.

Lease PIDs and mint PIDs can be interpreted only on their originating
host. A missing first lease alone supplies no worker-death evidence.
An aged mint can become abandoned after a same-host process check
establishes that its recorded mint process is dead.

The MCP reader continues processing frames while a tool is running or
queued. Register each call before starting its goroutine so a cancel in
the next frame can find it. A live request ID retains its cancel target
if a duplicate arrives. A queued call can be cancelled before it starts
a child or admits budget. A recorded cancellation suppresses the reply.
When a call must finish, it returns its normal receipt.

## Reaper settlement and evidence holds

A reaper can settle an unclaimed parent whose voices finished without
usable evidence. A usable receipt leaves the parent eligible for
explicit election. The claimant check and settlement share the parent
lock. A stale lease admits the removal decision while dirt and
untracked content still protect the available evidence.

General sweeping holds rows with durable MCP custody. Reclaim them
through an explicit operator path that validates the runtime.

Use the same launcher PID callback to write ask and hire leases, even
when telemetry is disabled. A hire capture lock blocks delivery.
Compare its timestamp with invocation start to distinguish a pre-existing
lock from activity during the turn. Preserve available provider bytes
and any earlier failure as separate evidence.

Normalize historical ledger records when reading them. Process-tier
Claude aliases join the canonical Claude pool. A session-tier alias
remains attributed to the harness. For a mix of measured and unmeasured
turns, expose the measured sum as a floor alongside its denominator.
A wholly unmeasured history has no sum. An empty history has a true zero.

## Cancellation, completion and historical rows

Cancellation retains an already durable receipt even when it wins a
concurrent write. Record cancellation separately. A stale or malformed
lease cannot authorize a signal because the PID may have been reused.

A terminal row can precede the final event and lease-renewal shutdown.
A normal waiter waits for lease release across log rotation. Abandonment
or a stale sidecar with expired lease or confirmed dead local owner can
establish that no producer remains.

Validate the identity and usage fields needed to aggregate historical
ledger records independently of fields those records need not carry.
Normalize in the reader so compatibility does not rewrite old
receipts. Thinking counts describe output that can already be included
in the provider's output count.

Replace registry rows under their per-ID lock. Preserve reservation
manifest fields and recording kind while lifecycle and observed
fields advance. Bound rows parse exact keys to avoid case-insensitive
field aliasing. Historical reads stay permissive. Refuse a write
that would erase an unmodeled field, and reject lossy replacement
characters in canonical identity and provenance.

## Admission identity and process custody

Admission scans only registry files named with canonical engagement
IDs. Exclude and disclose other files so a malformed recovery artifact
cannot block admission. Keep plan identity tombstones beyond the
rolling charge window to prevent replay as a fresh admission.

Before confirming a parent row, report an unstarted panel with the
original reservation IDs and evidence. A reservation ID may have no
result to retrieve and does not imply a new admission is needed.
Voice wait windows share the same start time. Wait expiry leaves
workers running.

A successful group signal establishes the signalled result even if
later PID checks find only dead processes. Windows can place the worker
and its descendants in a named job so a separate command can terminate
them. Kill-on-close reaps retained descendants. Limited-query PID checks
treat uncertain liveness as alive, including STILL_ACTIVE.

A detached Windows worker starts a new process group without the caller's
console. This preserves it across the caller's Ctrl-C. Request job
breakaway only when the enclosing job permits it.

MCP planned-hire refusal creates its terminal row in the first write.
The canonical codec validates that write. CLI refusal retains its
existing custody order.

New ask-plan children without verified write capability omit the
assigned-artifact preamble. The detached verifier accepts older durable
briefs that already carry it so those children can resume. This
compatibility supplies no new write authority.

Worktree destruction stays behind the reaper's custody and landing
checks. A static allowlist guards that production caller boundary.
A stopped supervisor cannot republish a lease through a delayed PID
callback. Lease renewals and out-of-cycle writes use distinct staging
names, including within one process.

Bind a stored MCP record's identity to its filename before replacement.
A plain or differently bound replacement cannot erase a conflicting
MCP record at that path. Historical plain records retain permissive reads.

A detached POSIX worker starts a new session so the caller terminal
can close while the worker retains custody. Admission, capture and
terminal evidence remain the worker’s responsibility.

agy keeps a conversation in its HOME, and peer deletes that HOME after
every turn. The driver copies the one conversation database, and its
journal if there is one, into the state root under the engagement id,
then restores it into the next turn's new HOME. Sign-in files, settings
and agy's working folder are never copied. The seat can write to the
folder peer copies from, so links are refused: one could point at any
file the user can read. If a turn cannot be saved, the older copy is
deleted, because a later turn that resumed it would have forgotten this
one. A missing copy refuses the nudge before agy starts.

Ask, hire and nudge share one start rule. A seat whose write limit
nothing enforces does not start unless the user passed `--unfenced`.
Gemini is the exception when its only problem is a version peer has not
tested: Google updates agy often enough that refusing would stop the seat
within days, so it starts, warns, and records no limit as enforced. A
failed sandbox check, a worktree in a temp folder or a version peer
cannot read still refuses. Nudge has no `--unfenced` flag. It continues a
turn that started with an unenforced limit only while the recorded gap is
the same one, because the user accepted that gap and no other. It checks
before reserving the turn, so a refusal leaves the engagement resumable.
A hire's nudge resolves its launcher from the hire seat table.
