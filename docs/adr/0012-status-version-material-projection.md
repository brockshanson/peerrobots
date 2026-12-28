# 0012. Status versions identify changes in the material projection

## Context

Event sequence numbers are per writer. Two workers can both emit the same
number, and log rotation can reset a counter. A status poller needs to
detect changes in what it can read.

## Decision

Hash an explicit list of projection fields and compare tokens for
equality. The format is opaque to callers, with a prefix that can change
when the field set changes. Exclude continuous freshness data, request
cursor data and clock-derived summaries. Include observed lease state
because a stored expiry and process observation can change what work
needs intervention. Exclude disposition's silence crossing because it
can happen with the same log and lease observations. Its other inputs
are already represented in the projection.

The token contains eight bytes of the digest. A collision can hide a
change in a conditional poll. Use the full read as the authoritative
view. The token conveys neither authorization nor integrity.

## Consequences

An unchanged response still carries freshness. A complete read supplies
the current disposition. A new snapshot field becomes version material
only when someone makes that decision explicitly.

## Observation scope and default listing

An omitted log directory uses the writer's default root resolver.
An explicit relative directory stays relative to the caller, including
when its spelling happens to match the default. Readers can salvage
admitted header observations across malformed payloads and disclose a cap
or read failure. Only admitted event data can enter the projection.
Compare timestamp instants and use append order for ties.

The event adapter shares the writer’s resolver so redirected state
does not leave it reading the legacy stream.

The default listing omits idle and retired history. An unacknowledged
error still needs attention. An operator acknowledgement can hide a
terminal error, and the hidden count attributes only that additional
suppression. Acknowledgement has no meaning for a new in-flight turn.

Tool recurrence evidence uses a bounded window of logical attempts,
including path-less attempts so old evidence ages out. Each target is
represented by a one-way digest. The resulting observation can name the
count while keeping the path and private tool join IDs out of status.

Use event recency for fast polling. An unpaired tool start can survive
a terminated provider and supplies insufficient reason to stay at the
active cadence.

The cockpit distinguishes an individual record rejected by its strict
decoder from a reader that terminates early and loses an entire tail.
The record size limit follows the writer's bound. Tail offsets advance
only for newline-terminated records, and warnings are visible inside
the alternate-screen UI because its ordinary stderr would be obscured.

Refresh the attention projection regardless of the active tab so the
reader can discover outstanding engagements without opening the cockpit.
Send ordinary logging to a separate sink to protect the terminal frame.

Exercise strict event decoding for merged streams and per-seat runs.
The top-level listing misses the nested streams.

Watch emits advisory control lines assembled from validated identifiers
and a closed reason enum. The consumer re-reads status for the authoritative
state. Dropped, duplicate, delayed, and reordered notifications therefore
do not become incorrect transitions. Provider-authored event content
does not cross the control stream.

Provider-authored fields cross the status boundary through explicit
typed admission. Tool names and timestamps are validated, generic event
payloads are never copied into status, and a valid header can survive a
payload rejection. The cockpit retains the last successful projection
through a refresh error and reconciles selection by engagement identity.

## Reporting boundaries

A successful status read exits zero even when it reports an engagement
that needs intervention. Usage and transaction failures have distinct
exit codes. A known ID can select retired or acknowledged details.
The SessionStart hook reports open work to stdout because the host
injects that stream into session context. Empty or unreadable status
is silent so routine hooks do not obscure sessions that need attention.

Listing versions fold a sorted set of engagement projections. Row
inclusion and acknowledgement can change that set. Fresh process
observations accompany a read outside the digest. Disposition uses the
same silence threshold as live telemetry and skips acknowledged rows
in the aggregate view even during replay. Its notifications are advisory.
Default watch reports new transitions and counts older outcomes on
stderr. Explicit replay opts in to those outcomes.

The raw events verb is a diagnostic boundary with a stderr warning.
It selects by engagement ID so future payload shapes and retired rows
remain inspectable. Its cursor is a one-based append-log line ordinal.
A scan error reports incomplete delivery to the caller.

## Session-start recovery ordering

Session-start reconciliation names live or potentially abandoned work
first. It can name terminal backlog when there is no live work to
name. This keeps recent failures from crowding out active work.
Acknowledgement shrinks the backlog and can change the material version.
The cockpit admits shell compatibility events without treating them as
engagement transitions.

Session-start reconciliation bounds the names it prints while keeping
full totals. The shell can fall back to the older read-only reconcile
verb. Provider child PIDs are host-local. A remote process observation
is unknown. A new stored PID can change the material version, while
a fresh probe against the same stored PID does not.

A conditional response can reduce bytes returned while still scanning
the log through EOF to compute the material projection. A short reply
supplies no evidence about disk I/O.

The tool-target window can include a completed call whose pre record
rotated out. Deduplicate logical attempts by admitted identity so
copies of one event cannot count as independent evidence. Provider
fixtures keep their wire shape while using neutral identifiers.

Keep unsupported event vocabulary on the original record as diagnostic
material. It stays outside normal status. A valid wire token beyond the
status vocabulary is a vocabulary miss. A known token with invalid
shape is malformed.

Remind a human about an old failure only when it is still eligible for
acknowledgement and its failed capture is readable. Age from the
completed capture or a newer admitted event. The row may have changed
during recovery, and an engagement can fail long after it started.
