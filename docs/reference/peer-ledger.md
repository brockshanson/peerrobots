# `peer ledger`

`peer ledger` is a read-only view over a `.peerrobots` root. It walks captured
envelopes and, for the bead query only, reads the matching registry rows. It
does not update `usage_cumulative`, registry state, envelopes, or the live
provider meters.

```text
peer ledger seats [--since 24h] [--dir <.peerrobots-root>]
peer ledger bead <bead-id> [--dir <.peerrobots-root>]
```

`--dir` defaults to `./.peerrobots`. `--since` accepts a positive Go duration
and filters by an envelope's `ended_at`; it is available to either query, even
though the normal bead comparison is all captured turns for that bead.

## Separate pools, never a shared scalar

The command renders independent rows for `codex`, `gemini`, and
`claude`. It deliberately emits no cross-pool aggregate: each row has
its own provider quota, reset cadence, and model relationship. The table keeps
three distinct kinds of signal separate:

- `weighted(k)` is attributed envelope usage. It starts with normalized
  `input + output`, applies a model's cache weights where their relationship is
  established, and never adds `thinking`.
- `bu` is an intra-Codex-pool comparison only. One `bu` is one million weighted
  tokens at `gpt-5.6-luna`; `gpt-6.2-sol` uses 10, `gpt-6.1-terra` 5,
  `gpt-5.6-sol` 5, and `gpt-5.6-terra` 2.5.
  Gemini and Claude show `n/a` because no public intra-pool ratio is available.
- `pool fill` and `resets` are live, measured provider data from
  `codexbar usage --json`. They are not derived from tokens. If CodexBar is
  absent, errors, or returns unusable JSON, both fields are `unknown` rather
  than zero.

## Coverage: a floor is not an absence

Every row carries a `measured` column — `43/48` means the arithmetic beside it
was summed over 43 of the 48 turns in the window. A provider that refuses a
turn (a quota refusal is exactly this) writes `availability: "capture_failed"`,
and that turn's tokens are unrecoverable.

Such a turn does **not** discard the turns beside it. A cell whose sum omits at
least one turn is prefixed `≥`: the value is real and is a lower bound. Three
states are kept apart, and only the first is a total:

| Cell | Meaning |
|---|---|
| `5330.0` | complete: every turn in the window contributed |
| `≥5330.0` | a floor: this much was measured, some turns could not be |
| `unknown` | nothing was measurable; no floor exists to report |

Coverage is per field as well as per row, which is why the `≥` marks live on
individual cells: a turn can report `input`/`output` while leaving `cache_write`
null, so one cell can be a floor while its neighbour is a total. The `measured`
column is the headline denominator — turns whose usage was reported at all —
and an individual cell's own coverage can be lower.

This replaces an earlier one-way latch under which a single
unmeasured turn set the whole agent's summary to `unknown`, destroying the
measured arithmetic beside it. The invariant it was defending is intact: a sum
that omits turns is never presented as a total, and an absence is never
rendered as zero. What changed is that "we measured nothing" and "we measured
43 of 48" no longer print the same word. An agent with no turns at all still
reads `0.0` over `0/0` — nothing was missed there.

`cache_r(k)`, `cache_w(k)`, and `thinking(k)` are displayed as useful
breakdowns. `usage.charged_micros` / `usage.list_equivalent_micros`
(replacing the single `cost_micros` field) are not
displayed or summed here either: a list-price figure is a list-price figure
on one agent and structurally absent on the other two, not a common
currency, and quota burn — what this report is for — is computed
independently below, never from either cost field.

The trailing `orchestrator (claude-burn)` context line has no numbers. Claude
consultations share the orchestrator's five-hour provider window and are already
included in Claude-side burn accounting, so adding an orchestrator row would
double count.

## Seat normalization and model flags

The embedded default pricebook is
`internal/peer/ledger/pricebook.json`. A checked-in override at
`<.peerrobots-root>/pricebook.json` replaces it completely; because the runtime
directory is normally ignored, add that deliberate configuration file with
`git add -f .peerrobots/pricebook.json` without changing the directory-wide
ignore rule.

The table records `input_includes_cache` as `true`, `false`, or the explicit
string `"unknown"`:

- Codex cache reads are part of its input counter, so they are removed before
  the cache-read weight is applied.
- Claude-consult input and cache counters are disjoint, so input is not
  reduced.
- Gemini is `"unknown"` under RULING D8. Its cache read remains displayed with
  the `unmeasured relation` flag, receives no cache weight, and weighted usage
  remains `input + output`. That is exact if cache is a subset and a visible
  undercount if it is disjoint; it is never a double count.

An observed model that is absent from the pricebook, or any
`verification: "unverified"` model, is conservatively assigned the most
expensive multiplier available in its own pool and flagged. Display aliases in
the pricebook handle Agy model labels such as `Gemini 3.5 Flash (Medium)`.

## Bead query limit

`peer ledger bead <bead-id>` selects only envelopes whose existing
`registry.Row.BeadID` matches. Its footer explicitly calls this a **SCREENING
ONLY** query: it can compare captured turns and attributed burn, but it cannot
see rework performed after a seemingly cheap turn. It is evidence for deciding
whether a similarly shaped bead should use a frontier agent, not a verdict on
the completed work.
