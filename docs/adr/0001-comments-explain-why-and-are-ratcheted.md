# 0001. Comments explain why, and their count is ratcheted

## Context

The code base accumulated long comments recording how each piece was built:
issue numbers, review rounds, who decided what and when. Readers of the
published tree are outsiders, mostly agents installing and running `peer`.
History tells them nothing they can act on, and it buries the comments that
do matter.

## Decision

A comment earns its place by saying what the code cannot: why a
non-obvious choice was made, a protocol, OS or vendor constraint, a
concurrency or safety invariant, or a security warning. Functional comments
(doc comments on exported Go identifiers, package docs, `//go:` directives,
build constraints, `//nolint` with a reason, generated-file markers,
license headers, shebangs) always stay. Design decisions too large for a
comment go here, one per record.

`tools/commentlint` counts every other comment line in Go, shell, Python,
JavaScript and Makefiles. Its test fails `go test ./...` when the count
exceeds `tools/commentlint/baseline.json`; `make lint-comments` runs the
same check.

## Consequences

The ceiling only moves down: after deleting comments, run
`go run ./tools/commentlint -write`. Adding a comment means removing
another, turning it into a clearer name or a test, or arguing for a higher
ceiling in review. Doc comments on test functions count, because test files
are not API. Python docstrings are not counted.
