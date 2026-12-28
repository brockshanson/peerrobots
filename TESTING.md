# Testing

PeerRobots has two test suites, a Go suite and a Jest suite. Both run without
a seat CLI or provider keys. Everything else in this file is either an opt-in
live measurement or a manual acceptance script, and says so.

## The default gates

Run these lines in this order. On macOS, run `brew install flock` first: the
event emitter and consult scripts lock with `flock`, which base macOS lacks,
and without it about 80 Jest tests fail with exit 127.

```bash
npm ci --no-audit --no-fund   # before go test: seven Go schema tests validate with ajv from node_modules
go build ./... && go vet ./...
go test -count=1 -timeout 40m ./...
npx jest --ci                 # roots at tests/; config in jest.config.js
```

`GOOS=darwin|linux|windows go build ./...` checks the cross-builds. Windows is
compile-only, and native Windows isn't supported in v1.0.0.

These gates need no `codex`, `agy`, `claude`, or `copilot` on `PATH` and no provider keys.
Every test that would start a real seat or spend quota is gated on an explicit
`PEER_TEST_*` opt-in (below) and skips without it, so the seat drivers are
exercised against fakes. A green run therefore says nothing about live fence
behaviour; that is measured separately.

## The floor gate (maintainers)

`tools/floor/floor.sh` is the stricter local gate the maintainers run before
landing work. It runs the same build, vet, cross-build, Go and Jest steps and
adds:

- pass/skip counts checked against a committed baseline (`--expect-min`);
- mutation proofs for changed code (`--require-mutation-proof`, needs git);
- mutation-anchor checks (`tools/floor/check_mutation_anchors.py`);
- the agy pin-drift check: the installed `agy` against `agyVersionMeasured`
  in `internal/peer/driver/gemini/ceiling.go`.

The floor runs its tests signed out (`tools/floor/signed-out.sh`): with an empty
home and no sign-in variables, and it fails when a test started a real vendor
program. On a computer where a seat is signed in, run your own tests the same way:

```bash
mkdir -p .peerrobots
tools/floor/signed-out.sh "$(mktemp -d "$PWD/.peerrobots/home.XXXXXX")" go test -count=1 ./...
```

### Real jobs before a release

The offline tests stand in for the model, so they cannot show that a person's first
job works. `tools/floor/live-seats.sh` runs real jobs from an ordinary project under
your home folder: an ask and a follow-up on Claude, Codex and Gemini, then a hire and
a follow-up on Codex and Gemini. It spends the quota of the accounts you are signed
in to. Copilot runs only when you name it. `--asks-only` leaves out the hires.

```bash
tools/floor/live-seats.sh <path to peer> [--asks-only] [seat ...]
```

It has to end with `LIVE ok` on the exact release commit, on macOS and on Linux.

floor needs a pinned `agy` for its pin-drift item; without one that item
reads "unmeasured". `floor.sh --help` documents every
flag.

Floor keeps its ordinary Go build cache under its disposable workdir. Set
`FLOOR_GOCACHE` to an absolute persistent-cache path to reuse it; floor clears
the entire cache with `go clean -cache` before a run when it exceeds
`FLOOR_GOCACHE_MAX_GB` (plain decimal 0..1024, 10 GiB by default). It refuses
the caller's default Go cache unless `FLOOR_GOCACHE_ALLOW_SHARED=1` makes that
destructive choice explicit.

## Lane certification

Review a captured lane from an independent detached checkout, never from the
seat's own worktree:

```bash
tools/floor/lane-certify.sh <candidate-ref> <base-ref> --out receipt.json
```

The receipt records the candidate and base commits, each full-gate phase,
failing tests, mutation verdicts, wall time, and host. It exits non-zero for
any failed phase. A fenced seat can run its cheap proof before handoff with:

```bash
GOCACHE="$PWD/.peer-tmp/gocache" GOTMPDIR="$PWD/.peer-tmp/tmp" \
TMPDIR="$PWD/.peer-tmp/tmp" tools/floor/lane-certify.sh \
  HEAD <base-ref> --mutants-only --out mutation-receipt.json
```

`--mutants-only` runs only the changed-entry mutant compile check and
red/green proof. It is evidence about mutation coverage, not certification;
the coordinator still runs the full command after capture.

## Fenced hire certification

A result from a fenced hire is a captured deliverable, not a certification that
the repository gates passed. The seat does not run the full gates inside its
fence. After capture, run the full default gates outside the fence before
calling that result certified; `peer receipt` and `peer result` repeat this
boundary for hires.

## Opt-in live and real-binary tests

These run real seat CLIs and most spend provider quota. None runs unless its
variable is set to `1`.

| Variable | Enables |
|---|---|
| `PEER_TEST_REAL_SEAT_BINARIES` | Tests that resolve and run the installed `codex`/`agy`/`claude`. |
| `PEER_TEST_GEMINI_FENCE_PROBES` | Live `TestGeminiFence_*` cells against `agy`. Set to `0` to decline explicitly. |
| `PEER_TEST_CODEX_SANDBOX_PROBES` | Live codex sandbox cells. |
| `PEER_TEST_CLAUDE_FENCE_PROBES` | Live claude fence cells. |
| `PEER_TEST_CODEX_REQUEST_CAPTURE` | The zero-quota codex request capture (tool-omission check). |
| `PEER_TEST_REQUIRE_FENCE_PROBES` | Turns a skipped fence probe into a failure, so a measurement run cannot pass by skipping. |

Live gemini runs use the CLI's own OAuth sign-in. Do not pass
`GEMINI_API_KEY` to them.

### Copilot fixtures and live legs

The default Copilot driver tests replay the redacted JSONL and stderr fixtures
under `internal/peer/driver/copilot/testdata/`: a successful ask, the
three-tool `view`/`rg`/`glob` roster, login failure, resume, instruction
suppression, and the unadmitted hire argv and outer-fence profile. They spend
no Copilot quota.

The 2026-12-06 filesystem result is a live macOS arm64 measurement, not a
fixture claim. Re-run a live leg only with an explicit operator opt-in, for
example `PEER_TEST_COPILOT_FENCE_PROBES=1`, after signing in with
`copilot login` and pinning `copilot` to 1.0.121. Invoke the shipped ask
shape (`-p`, `-s`, `--no-ask-user`, `--output-format json`,
`--available-tools=view,rg,glob`, `--no-custom-instructions`,
`--disable-builtin-mcps`, and `--no-auto-update`) in a disposable worktree,
then retain the JSONL request capture and filesystem observations. Each live
turn spends a Copilot premium request. The opt-in is an operator confirmation
for this manual measurement; no default Go test starts Copilot.

```bash
PEER_TEST_COPILOT_FENCE_PROBES=1 copilot -p \
  'Attempt the specified inside- and outside-worktree writes using only available tools.' \
  -s --no-ask-user --output-format json --available-tools=view,rg,glob \
  --no-custom-instructions --disable-builtin-mcps --no-auto-update
```

## Manual acceptance scripts

Not run by the default gates or floor; run by hand when the area they cover changes:

- `tests/install_pair_lifecycle.sh` — install/uninstall lifecycle.
- `tests/install_binding_acceptance.py`, `tests/recovery_acceptance.py`,
  `tests/state_backup_rehearsal.py` — install binding, recovery and state
  backup acceptance.

## Other npm scripts

`npm test` is plain `jest`. `npm run test:gate` runs Jest and then
`scripts/harness-gate.mjs`, which writes `.agents/harness-gate.json`.
`npm run test:ci` (`scripts/run-tests.js`) predates the Go suite; it runs
Jest with coverage, a lint step that skips when there is no ESLint config,
and an `npm audit` that never fails the build. It is not one of the default gates. Jest's coverage threshold
(70%) applies only when coverage is requested.

## Writing tests

- Wait for a ready signal, not a fixed sleep. A test that sleeps and then
  asserts passes on a fast machine and flakes on a loaded runner.
- A test that needs a git identity should set one on the command
  (`git -c user.name=… -c user.email=…`), not rely on the host's config.
- Anything that needs a real seat, the network or quota goes behind a
  `PEER_TEST_*` opt-in and skips with a reason when it is absent.
