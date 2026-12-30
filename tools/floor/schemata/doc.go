// Command schemata compiles many mutation entries into one source overlay, so
// that one build serves every mutant. docs/adr/0028 records why, and what is
// and is not trusted to it. It only rewrites source and never decides a
// verdict: an entry it cannot express exactly is returned with a reason, and
// mutate_engine.py proves that entry with a rebuild.
//
// main.go reads the request: Root is the checkout to read and type-check, and
// BuildRoot the identical checkout the overlay is built in. In the answer,
// Reason says why an entry is not in the shared build, and CompileError is
// set when the mutant itself does not compile.
//
// rewrite.go gives a mutated function a switch at its top. When the running
// process is mutant N, the call goes to a copy holding N's body. A package
// variable picks its value the same way, if evaluating a value that is then
// dropped cannot be observed (inert). A body that would notice being one call
// deeper is refused (frameSensitive), and //line directives keep every line
// number, also after a variable's extra candidates. The mutant is chosen by the folder the executable is in, not by the
// environment: tests assert on, and scrub, the environment, while a
// re-executed or symlinked test binary still resolves to the same folder.
//
// check.go type-checks each mutant alone. The shared build cannot stand in for
// that: an import used only by the original body, or by another mutant's copy,
// would hide this one's "imported and not used". Before it accepts anything,
// control proves that it passes a good file and refuses a broken one. The
// other files of a package are parsed once, without their function bodies.
//
// goshim.go is the same program started under the name `go`. Some tests build
// this repository's own commands and run them, which would be a fresh link in
// every test process, of a program without the mutants. It answers that one
// kind of `go build` from a cached build of the overlay, writes beside the
// result which mutant it is (selectorSuffix), and passes every other use of go
// through untouched. Stamping a version runs git status, which must not refresh
// the index of a checkout that has to stay unchanged (leaveIndexAlone).
package main
