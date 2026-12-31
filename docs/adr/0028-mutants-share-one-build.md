# 0028. Mutants share one build

## Context

The floor proves that each registered test notices the fault it guards against. It
used to rebuild and relink a test binary for each of about 2,500 faults. The tests
take milliseconds; the builds took hours.

## Decision

**One build holds every Go mutant it can.** `tools/floor/schemata` adds each mutant's
code beside the original, and a test process picks one when it starts.
`tools/floor/shared_build.py` runs the registered tests against that build.

**The shared build may only report a clean kill.** That takes the same tests passing
in the same binary with no mutant chosen, then every registered test failing with it.
A mutant that survives, times out, fails some other test, trips `go vet`, or cannot be
built goes to the old proof: its own checkout and its own rebuild. A fault in the
shared build then costs time. It cannot turn a survivor into a kill unless the
registered test really failed in a process running that mutant.

**The tree agrees with the code.** Each run's checkout holds the mutated file too.
Otherwise a test that compares the program with its own source would fail because the
two differ, and count as a kill that a rebuild would not give.

**A checkout is reused only when nothing in it changed.** Each run's checkout is
searched for files whose status-change time moved, which a test cannot set back. Runs
that share one look are all repeated alone when it finds something. When the checkout
the build came from changes, every result is dropped.

**The compile check asks the type checker first.** Only an acceptance counts. A mutant
it rejects or cannot judge is compiled as before.

## Consequences

`FLOOR_MUTATION_REBUILD=1` proves every mutant the old way, to compare the two. The
receipt names how each entry was proven (`proof`, `rebuilt_because`).

Without the shared build a run is right but many times slower, so it never goes off
quietly. The log says `shared-build OFF` with the reason, the receipt keeps it in
`shared_build.off`, and a round repeats it at once as a warning.

A constant, a type or an embedded file cannot be switched at run time. Such a mutant
gets test binaries of its own from the same warm build tree. Entries with build tags
or their own `cwd` always take the old path.
