# Demos

## Try the current checkout

Run `./demos/next-release.sh` on macOS with Go, Git, Python 3 and a populated
Go module cache. It builds the real `peer` command with the `standins` build tag and a
fixture version in a temporary directory. It uses local seat programs, a
stand-in tracker and a fresh Git repository. Module downloads are disabled.

Follow a two-role panel through a wait, the inspector’s data and a paged
answer. Then watch the server refuse an over-limit role and the operator’s
team build, review and judge one change. The IDs disappear with the fixture.
The demo checks the inspector protocol. It does not open a chat app.

Use `./demos/next-release.sh --second` to jump to the five review cases.
Try an old acknowledgement, return from a voice to its panel, read a failed
hire's report, check the order of the inbox and see a renamed test caught in a
temporary mutation table. The last check reads declarations without running
the test. Each step needs 15 GB free.

## Recorded demos

The two VHS demos and the README hero film use separate fixtures.

| Artifact | Shows |
|---|---|
| `out/install-to-first-result.gif` | clean tag → `make install` → `peer version` → first consultation → the record it left → what this machine does *not* have |
| `out/peer-status-tour.gif` | the engagement read model: attention, history, detail, JSON, spend |
| `out/hero-{light,dark}.gif` | the README hero: Claude Code asks Codex for a review through peer; see "Hero" below |

## Regenerate

```sh
bash demos/build-fixture.sh          # ~1 min cold, ~15 s warm; builds /tmp/peer-demo
bash demos/verify.sh                 # every narrated command, diffed against expected/
bash demos/render.sh                 # renders both GIFs and writes out/provenance.txt
bash demos/test-verify-provenance.sh # regression: stale present provenance warns/fails
bash demos/test-render-path.sh       # regression: VHS retains the host tool PATH
```

Run them in that order. `verify.sh` is the gate: **a tape that renders is not
evidence.** It proves only that a terminal drew something. `verify.sh` executes
each command the tapes narrate, against the same fixture, and diffs the result
against `expected/`. If a frame would show output the product no longer
produces, it exits 1 before a single pixel is drawn. `render.sh` renders the
whole set only after that gate and writes `out/provenance.txt`: the fixture tag
and SHA-256 of the named `expected/*.txt` set. `verify.sh` always warns when
that hash is missing or stale; `bash demos/verify.sh --require-fresh-gifs`
makes it an error for a caller that elects to require fresh GIFs. Release
automation does not wire that flag yet.

For a release candidate, after the owner authorizes regeneration and the tag
already exists locally, use a clean checkout at that candidate commit:

```sh
bash tools/release/regen-goldens.sh vX.Y.Z
# Review demos/expected/*, then run release preflight --check-demos --live.
```

This requires the explicit tag name (not HEAD, a branch, or a SHA), freezes its
peeled commit, rebuilds both `peer` and the unreleased `peer-setup` companion
from that commit, and re-records the transcript files with `verify.sh --update`.
Both checkouts must match before building and before recording; a moved tag or
dirty source refuses. HEAD must equal the frozen candidate before any fixture
or transcript writes. Tracked and untracked changes, including hidden index
flags, must be cleared first. The script runs the normal verification gate and
prints the transcript diff. Its output identifies the tag and immutable source;
review that diff before committing. It neither creates tags nor renders GIFs.
The ordinary verification gate still compares behavior against HEAD when HEAD
is beyond the tag; use the candidate checkout for the release check.

Regeneration is a release action, separate from preparing this procedure.
VHS/GIF refresh is a separate action, but it must use `render.sh`; direct VHS
invocation leaves no provenance and is intentionally reported as stale.
The direct `verify.sh --update` helper remains available for deliberate fixture
work; the release wrapper supplies the source and cleanliness checks above.

## Hero

`out/hero-light.gif` and `out/hero-dark.gif` sit at the top of the main
README. Everything behind them is in [`hero/`](hero/README.md).

```sh
bash demos/hero/capture.sh        # re-record hero/expected/ (deliberate)
bash demos/hero/render.sh         # check, render both GIFs, stamp HERO_* provenance
make demos-hero-verify            # capture.sh --check; make demos-verify runs it too
```

What is real: `capture.sh` builds `./cmd/peer` from this checkout, not from the
release tag, and records `peer ask`, `peer status` and `peer result`. The film
shows those lines as printed, except that the ask's `peer:` lines are folded
into the "+9 lines" count.

What is staged: the Claude Code and Codex windows are drawn, and the prompts,
edits and side text are narration. Codex's answer comes from
`hero/fake-codex`. No provider is called.

`make demos-hero-verify` fails when this checkout's peer prints something other
than `hero/expected/` (ids and times are masked), when a fence claim the side
text makes is gone from `peer help seats --why`, or when `out/provenance.txt`
does not match the recorded output, the scene and the GIFs. It needs Go and
Node, not the fixture. It does not prove the GIFs were rendered from the scene
pixel for pixel; `render.sh` stamps both hashes together.

## What is real, and what is a stand-in

Everything downstream of the provider is the shipped product.
`build-fixture.sh` clones the repo at its latest release tag into
`/tmp/peer-demo/src`, runs the README's own `make install`, and every
engagement in either demo is minted, fenced, blob-stored, event-logged,
enveloped and registered by that binary. No registry row, envelope, event line
or blob anywhere in `/tmp/peer-demo` is hand-authored.

Three deliberate substitutions, each for a stated reason:

| | why |
|---|---|
| `codex` → `demos/lib/stub-codex` | a demo may not spend provider quota or reach the network. The stub answers exactly the three invocations peer and peer-setup make of `codex`, in the shapes `internal/peer/driver/codex/` parses — including the session rollout file peer reads to *observe* which model ran, so the demo's `verification=observed` line is earned, not printed. |
| `claude`, `agy`, `bd` absent from PATH | so the demo shows peer's real behaviour on a machine with no host bridge and no ledger, which is the standalone posture the README documents. |
| `HOME` = `/tmp/peer-demo/home` | the operator's `~/.claude`, `~/.codex`, `~/.gemini` are never read or written. |

`GOPROXY=off` is exported into the sandbox, so a network fetch during either
tape fails loudly rather than passing unnoticed.

`/tmp/peer-demo` is the default absolute path. Override it with `--root` /
`$PEER_DEMO_ROOT` when necessary: `verify.sh` replaces the selected fixture
root with `<ROOT>` before comparing goldens, because its location is renderer
context rather than product behavior.

## What the frames do not prove

Being explicit about the ceiling, because a GIF invites the reader to assume
more than it shows. These tapes do **not** demonstrate:

- real provider authentication or any network behaviour — the seat is a stub
  and `GOPROXY=off`;
- a live Claude or Codex bridge install — no host plugin surface is touched,
  and `claude`/`agy` are not even on the fixture's PATH;
- the unshipped TUI v2 *Needs you / Active / Recent* shell — see
  "What this tour is not" below.

## Reading the ledger sample

The successful stubbed Codex envelope is shown in the install tape. Its
`availability: reported` counters are genuine product parsing of the stub's
`turn.completed.usage` object. The `usage capture_failed` ledger flag belongs
to the other, deliberately failed fixture engagement; it is not a claim about
that successful envelope.

The remaining `unknown` cells have distinct causes:

- `cache_w(k)` is **undetermined pending the live comparison**. The
  stub uses the `codex exec` usage vocabulary the driver parses, but no live
  seat result was compared in this offline lane. The next concrete step is to
  compare a real Codex `turn.completed.usage` object with the launcher's usage
  mapping, specifically whether a cache-write vocabulary exists to map.
- `weighted(k)` and `bu` are **product-derived unknowns**: the ledger refuses
  to invent a weighted total or burn units when the required cache-write input
  is absent.
- `pool fill` and `resets` are **fixture-environment unknowns**: those are
  live `codexbar usage --json` meter readings, and `codexbar` is intentionally
  not on the fixture PATH. They are not emitted by the provider stub.

## Determinism, exactly

The fixture is frozen after generation: the minted ULIDs are rewritten to three
constants (`eng_01k7m4h0…ask`, `…err`, `…run`) and every RFC3339 instant to one
constant, `2026-08-21T09:41:07Z`. Both are literals in `build-fixture.sh`, not
functions of the clock, so a rebuild next month produces the same ledger.

The live frames retain a small, enumerated set of values that move with their
fresh consultation or the clock. `verify.sh` masks exactly these and fails on
anything else:

| Value | Why it cannot be frozen |
|---|---|
| `checked_at` | the freshness capsule's own timestamp. `status.Options.Now` is a test-only injection seam; there is no CLI flag or env var for it. |
| `elapsed` / `elapsed_seconds` | `now − created_at`. |
| `event_silence` / `seconds_since_last_event` | `now − last decoded event`. |
| `eng_<26>` in `arrival-03-ask` | that frame is a **live** `peer ask`, and `idgen.NewEngagementID` mints a fresh ULID with no seam to pin it. The peer-status fixture's ids are frozen and are compared literally. |
| the short id, timestamps and `status_version` in `arrival-04-status` | that is the same live consultation read back through `peer status`; all three are derived from its fresh id and event time. |

This is an honest gap rather than a solved problem. Closing it needs a clock
and id seam on the CLI (worth a bead); until then the masks above are
enumerated so nobody has to guess which cells in the GIF are load-bearing.

Four more move *with the machine and the release tag*, and are normalised for
the same reason — they are not behaviour:

| Value | Why it is not pinned |
|---|---|
| `<VERSION>` | the release tag the sandbox built from. It changes on every release. |
| `<COMMIT>` | the sha that tag resolves to. |
| `<PLATFORM>` | `goos/goarch`. Pinning it made every non-darwin machine fail. |
| `<GOVERSION>` | the Go toolchain that compiled the binary. |

Those four *were* pinned once: the
goldens recorded `peer v0.30.0 (d88988e3…, clean) darwin/arm64 go1.26.2`, so
`verify.sh` passed on exactly one machine at exactly one tag and failed for
every fresh operator on a current build. The *shape* of each line is still
compared byte for byte — that `peer version` prints a version, a sha, a
clean/dirty marker, a platform and a Go version, in that order — so a frame
that stops printing one of them still drifts and still fails.

### The fixture and GIFs can go stale, and now say so

Masking the version does not solve the other half. `/tmp/peer-demo` outlives
the checkout that built it, and a fixture built at an older tag passes forever
against goldens recorded from that same older binary — an instrument measuring
itself. So `build-fixture.sh` stamps `PEER_DEMO_FIXTURE_TAG` and
`PEER_DEMO_FIXTURE_MAIN_REF` into `env.sh`, and `verify.sh` **refuses to run**
when the recorded tag no longer matches the repository's. A moved `HEAD` is a
printed note rather than a failure: only the unreleased `peer-setup` companion
is built from `HEAD`, and `HEAD` moves on every commit.

## What the peer-status tour is not

`docs/design/peer-arrival-and-cockpit.md` describes a TUI v2 cockpit with
*Needs you / Active / Recent* sections. **That does not exist.** `cmd/peer-tui`
in this tree is the superseded event viewer the same document retires, so
touring it would advertise a shape the product is abandoning.

What the peer-status tour shows instead is the thing that document says the cockpit must be
built *on*: the canonical engagement read model, reached through `peer status`.
The three fixture engagements are chosen to be one row of each kind that IA
calls for — an abandoned `invoking` worker (Needs you), a failed consultation
(Needs you), and a captured one (Recent).

## Layout

```
demos/
  build-fixture.sh              hermetic sandbox + frozen ledger
  verify.sh                     narrated commands vs. recorded output
  expected/*.txt                the recordings
  lib/stub-codex                the only replaced component
  lib/goldens.sh                shared provenance hash helpers
  install-to-first-result.tape
  peer-status-tour.tape
  render.sh                       verifies, renders all GIFs, stamps provenance
  lib/masks.sh                    output masks for verify.sh
  hero/                           the README film: scene, recordings, scripts
  test-render-path.sh             isolated renderer/fixture PATH regression test
  test-verify-provenance.sh       isolated stale-provenance regression test
  out/*.gif
```
