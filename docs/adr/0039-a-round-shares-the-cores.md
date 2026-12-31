# 0039. A round's checks share the cores

## Context

A release round ran its checks one after another, because some tests time things and
fail on a busy machine. Inside one check, Go runs the tests of a package in turn, so
`cmd/peer` alone kept a round waiting while most cores did nothing.

## Decision

**Every check starts at once, and a turn is needed to run a test.** There is one turn
for each core. A turn is a file lock (`tools/floor/slots.py`), so a killed holder gives
it back. Tests that time things then meet at most one other test for each core, which
is what `go test ./...` has always given them.

**Breaks take a turn only while no test waits for one.** A test
that sleeps keeps its turn and leaves its core idle, so breaks from the shared build may
go on in spare turns, at the lowest priority: as many as there are cores while the tests
run, half as many after. One that is too slow there is judged again in an ordinary turn.

**A test that fails without its break gets a second try once the round's tests have ended.**
At the lowest priority on full cores it may get almost no time. A test of the shared build
is tried there again, in an ordinary turn, because a rebuild takes far longer. The round names every test
that failed first and passed later, in the shared build too, because it may be one that
sometimes fails. Outside a round only the shared build has a second try.

**Jest takes one turn for each test file** (`tools/floor/jest-turns.cjs`), and starts as many
workers as there are turns. A fixed share of the cores made it the last to finish.

**The longest packages run in parts.** `tools/floor/go_tests.py` builds such a package
once and starts it several times, each time with other tests. The binary lists its own
tests, and the package fails unless each of them ran exactly once. The rest goes to one
ordinary `go test`.

**No check was dropped.** The Go tests still run without seats, in the public copy and
signed out in the floor, because each of those can fail where the others pass.

## Consequences

Two copies of one package now overlap. A test must not use a fixed path, port or mount
outside its own folders. Mounting a disk image on macOS takes a lock for that reason.

A package's time in the output is the sum of its parts, not how long it took.

`-jobs` sets the number of turns, for a machine that is short of memory. Windows has no
shared turns; there `go_tests.py` keeps to its own `-jobs`.
