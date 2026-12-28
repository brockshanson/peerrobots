# 0011. Floor receipts attest to an exact tree and real commands

## Context

Test fixtures need to substitute commands and exercise archive exports.
An ancestor repository can supply a plausible but unrelated Git SHA.
A caller needs to distinguish those runs from evidence about a commit.

## Decision

Floor validates the Git root before using its SHA. A no-Git run may check
results using an injected SHA only when it cannot resolve one locally.
A no-Git run without a SHA may gate but cannot produce a verifiable
receipt. The verifier requires a matching SHA and a clean, green,
non-synthetic result. Untracked receipt output does not poison the
dirty-tree check.

Command overrides mark the run synthetic and preclude mutation proof.
Selecting a different repository root still runs the real toolchain.
Floor resolves installed Jest once to avoid network-dependent retrieval.
It passes the same Git-presence verdict through to Jest's collection
filters so the count and its witness agree.

The count floor compares exact dimensions when a manifest is supplied.
Blocked-set credit reconciles per test and per suite. A mutation proof
uses the changed tests, but the anchor sweep checks the whole catalog
so an unselected entry can still become a gate failure.

## Consequences

A passing synthetic or unattributed run can support diagnosis. A release
or pin requires a separately verifiable receipt tied to the source it
claims to attest.

## Counts and failure identities

Jest's captured stderr can contain summaries from nested fixture runs as
well as progressive updates. The outer summary is expected to arrive
last. Outer Jest's separate JSON receipt checks that ordering assumption
without inheriting fixture output. A disagreement fails the gate. An
unavailable or invalid witness is disclosed. The log-derived counts remain
the measured input to the floor.

The stamped counts always describe observations. A blocked-set comparison
can credit canonical counts without mutating the observation. Go build
and vet failures remain hard failures. The receipt carries bounded lists
of failing identities, totals, and truncation indicators outside the
manifest digest. Suites that fail before running an assertion remain
identifiable. An unexplained nonzero exit is surfaced separately.

Go refusal attribution approximates package overlap with the diff using
the known module prefix. Unknown or external packages supply no match.
Jest supplies a suite path for direct matching.

## Collection boundary

The collection oracle compares Jest's discovered files with the checkout's
source set. It queries Git for nested worktree roots and excludes copied
dependencies. The positive control includes a real in-scope fixture.
Each test process uses unique scratch paths so concurrent oracle runs do
not erase or accidentally collect one another's fixtures.

Use an executable script for the process-cleanup decoy so the process
listing keeps the worker and engagement arguments. A shell that execs
one final command can drop the arguments and invalidate the control.

Check collection in both directions. A directory denylist misses new
nested checkouts, and a fixed test root can lose a legitimate suite.
The Git source set includes tracked files and unignored additions.

## Snapshot source attribution

A public cut starts from an annotated source tag. A public tag alias can
rename the result while the source tree, commit date and default export
exclusions remain bound to the source tag. Check live tag ancestry before
making a scratch checkout. Record stale-tag exceptions in the durable
source checkout and fail if the decision cannot be recorded. Report mode
and extra scan markers cannot waive required owner decisions.

The emitter's test overrides the checkout and revision caches after
sourcing the library because source resets them. Only the real-revision
assertion requires Git. Gate comparison can use independently supplied
fixture revisions and receipts.

## Snapshot assembly and collection witness

Assemble the snapshot before scanning it. Apply the cut metadata and
license, align package metadata, build the issue digest and prune
mutation entries only when their target file is omitted. Literal
deny scanning covers the assembled tree. The scoped documentation
scan treats tracker matches in the generated issue digest as advisory.

Spell the generic tracker example so that it does not match an actual
identifier. Otherwise each generated issue digest adds its own advisory.
Before publication, compare staged paths with the curation output so
ambient checkout files cannot enter the snapshot. A staleness override
cannot waive an invalid source or a misconfigured floor.

The public snapshot includes only individually approved pages under
`docs/reference/`. A newly added page stays excluded until approved.

Resolve schema validator dependencies inside a test. A top-level
import failure can prevent suite collection and produce no failed
assertions for that suite. Passing-test counts alone cannot certify
schema conformance.

## Immutable export and mutation evidence

Build release archives from a committed export. Derive archive dates
from the source commit and executable modes from a fixed convention.
A tag cannot supply build inputs through a symlink into the operator's
filesystem. Build the Desktop bundle from the same export and record it
as a separate artifact in the checksum manifest.

In a Git archive, the exported-test guard walks the tracked export
because it has no index. The walk skips repository metadata and
installed dependencies. Publication rehearsals resolve symlinks before
checking scratch containment and require a fresh checkout destination
and a bare local repository with no refs.

Resolve exclusions at their exact locations when a generic directory
name also belongs to a vendor layout. Extra exclusions extend defaults.
Allowlist exceptions cannot restore never-publish roots. Scan complete
retained text lines so an oversized line cannot hide a marker introduced
by a fixture or generated digest.

Check sensitive paths in both slash-delimited and dash-flattened forms.
A host can place the flattened representation in captured transcripts,
where a scan for the original path would miss it.

Mutation execution checks exact anchors before platform selection.
A required probe that refuses to run provides no assertion and cannot
kill a mutation. Keep Jest's collection root fixed when a case changes
its process directory. Check the source checkout after restoring the
separate mutation checkout. The checkout-local mutation runner refuses
pre-existing changes to its targets.

A source file that fails UTF-8 decoding records an invalid mutation
anchor. The floor still checks the rest of the table and writes its
failure stamp.

Exercise real mutation proof with a disposable Git repository and the
actual runner because command overrides mark the receipt synthetic.
Pair off-root mutation controls with a root run of the same mutation
to show that the entry’s working directory changes the evidence.

## Exported link, license and reproducibility checks

Use executable parser branches to derive the completion comparison
inventory. An unknown parser shape fails the check so additional flags
cannot disappear from the comparison.

Treat private-network and tailnet address literals as identifying data.
Scan addresses independently of known literal markers. Allow reserved
documentation ranges in fixtures. Live publication requires the owner
placeholder to be resolved. Align present package license fields with
the published license and preserve absent fields.

The reproducibility check compares the project's Go archives and source
metadata across umask, time zone and clock settings. The Desktop bundle
shares the checksum manifest but its bytes are outside that comparison
because the measured upstream packer varied between runs.

Verify README link targets against the curated tree. The bounded parser
handles supported Markdown links and images. Refuse unsupported nested
label or HTML link forms rather than missing a destination silently.
Demo verification is advisory before tagging because the fixtures
build against a release. It gates a tagged live candidate.

Publication URL validation recognizes the two unresolved cut-time
marker literals. The short owner marker prefix is a scan term and
does not define another replacement value.

A rehearsal can use a filesystem-backed publication destination.
Omit the clone URL from snapshot metadata, where a local path could
identify the operator's filesystem.

Keep the host tool PATH for VHS and its renderer dependencies. Scope
the fixture command PATH to the shell inside the recording. Applying
that scope to the renderer can prevent its terminal and media tools
from starting.

Build demo receipts against checked source with a controlled seat.
Freeze fixture identities and timestamps while retaining emitted
fence, usage, digest and outcome evidence. Refuse a golden comparison
if the recorded release source moved.

A describe-style stamp can supply its release prefix for ordering.
Exact release eligibility still requires a complete release tag and a
clean stamp. Test the checkout's private Workflow wiring when present.
The shipped captured fixture remains in scope on the public tree.
