# Hire retrospective preregistration

**Registered:** 2026-12-08  
**Scope:** historical Peer hire evidence only. This document specifies a pipeline; it reports no retrospective result.

## Evidence boundary and observed layout

The runtime layout to be read is the Git-top-level `.peerrobots/` directory:

- `registry/<engagement-id>.json` — one engagement row; `engagement_id` is the join key and `verb: "hire"` identifies hires.
- `envelopes/<engagement-id>/<turn>.json` — per-turn provider envelopes, including `usage` when captured.
- `events/events.jsonl` — append-only JSONL event stream, keyed by `engagement_id`.

This worktree has no live top-level `.peerrobots/` directory. Inspection found archived examples under `.context/.../peerrobots-snapshot/` with the layout above. The extractor therefore requires the caller to point at an existing runtime root; it must fail rather than treating an absent root as an empty cohort. It ignores lock/state files in `registry/`. Compressed `*.json.gz` and `*.jsonl.gz` are accepted for preserved snapshots but are not silently searched outside the requested root.

Git evidence is deliberately separate from the runtime root. Capture candidates have the exact subject `chore(hire): capture lane work (eng_…)`; lane-reference evidence comes from `refs/heads/hire/codex-eng_*` (and matching remote-tracking refs when present). A caller supplies the non-lane `--landed-ref` or refs that represent the accepted history. This avoids calling every reachable branch “landed.”

## Cohort and definitions

**Hire.** A registry row with `verb == "hire"`, a valid `engagement_id`, and `fence_basis != "no_invocation"`. A no-invocation multi-voice parent is orchestration, not a provider hire, and is retained in `registry_rows` but excluded from estimands. A capture commit without a corresponding registry hire is retained and audited as an unmatched capture, not promoted into the denominator.

**Capture.** A Git commit whose exact subject encodes an engagement ID as above **and** is reachable from a matching `hire/codex-eng_<engagement-id>` ref. The second condition is custody evidence: a cherry-pick may preserve the subject after it has landed, and must not become a second capture. The extractor records the original capture, its stable Git patch ID, and the independent lane refs. A capture with an empty diff has no patch ID and is not matchable by this protocol.

**Landed / accepted change.** A capture is landed when a commit reachable from a caller-declared `--landed-ref` has the same stable Git patch ID. A capture itself counts when that exact commit is reachable from such a ref (for a merge or fast-forward). A hire is landed when at least one of its captures is landed. Where several landed copies match a capture, the earliest committed copy on the declared target history is the accepted-change anchor; all copies remain in `capture_matches` for audit.

**Rework within 21 days.** The unit is an accepted change. Starting at the accepted-change anchor’s committer timestamp, a rework is a later descendant commit reachable from the same declared landing ref and committed no later than 21 × 24 hours afterward that either:

1. has the capture’s reverse stable patch ID (a full reversal); or
2. changes a line introduced by the anchor, established by blaming the later commit’s first-parent preimage over its changed hunk; for an insertion-only hunk, blames its adjacent preimage line.

The predicate does not use wording, PR labels, or an agent’s self-description. It recognizes direct source rework, not every semantic defect. Merge commits are inspected against their first parent. A partial undo of a deletion is not guaranteed to be detected unless it also satisfies the reverse-patch test; this is an acknowledged false-negative direction, not a reason to broaden the label after seeing results.

**Tokens and quota per accepted change.** Raw token measures are summed only from envelopes with `usage.availability == "reported"`: input, output, thinking, cache-read, and cache-write remain separate; `work_tokens = input + output + thinking` excludes cache counters. Any absent or unreported turn withholds that hire’s token total rather than becoming zero. Provider-native `provider_billed` data are retained without converting their unit to dollars or quota.

Quota-normalized burn units are reported only when the extraction run is given a dated, versioned weight manifest that supplies a non-null coefficient for every available token class for that seat/model. The reported value is the manifest’s weighted sum, normalized by its declared reference-unit denominator. No default weights, price table, or cache weight is inferred by this pipeline. Consequently, raw-token and quota-unit summaries can have different complete-case cohorts, both disclosed.

## Confirmatory estimands and hypotheses

1. **Hire land rate.** Estimate the proportion of eligible hires that land at least one capture on the declared target history.
2. **21-day rework rate.** Among accepted changes with a complete 21-day observation window on the declared target history, estimate the proportion satisfying the preregistered rework predicate. The comparison target is the October estimate of **46%** rework; the analysis will state whether the resulting interval is compatible with that estimate, not retrofit the definition to it.
3. **Quota/tokens per accepted change.** Estimate the mean and distribution of complete-case raw token measures and, separately, manifest-qualified quota burn units per accepted change. This is an efficiency descriptive, not a causal claim about which model or task was “better.”

No aggregation is valid across a changed weight manifest. The result will stratify by manifest ID; it will not average incomparable quota units.

## Exclusions and censoring

- Registry rows that are not hires, and no-invocation parent rows, are excluded from the hire denominator and retained in the database.
- A registry hire with no capture is an eligible non-landed hire unless the row itself proves `fence_basis: "refused_ceiling"`; preflight-refused hires are reported as an exclusion stratum rather than treated as failed implementation work.
- Captures without a patch ID, captures not associated with a registry hire, malformed JSON, and Git objects that cannot be resolved are excluded from the affected estimand and written to `exclusions` with a reason.
- Rework is evaluated only if the declared landing ref has observable history through the full 21-day window after the anchor. Shorter follow-up is censored, not called “no rework.”
- A later commit outside the declared target history, a non-source artifact change, or a change with no attributable hunk is not counted.
- Token and quota summaries use only complete reported values under the definitions above. Missingness is reported as coverage, never imputed as free work.

## Inference

For each binary rate, use a percentile nonparametric bootstrap at the estimand’s unit of analysis (hire for landing; accepted change for rework), 10,000 resamples, 95% interval, and fixed seed `20261208`. The point estimate is the unresampled proportion. For token and manifest-qualified quota values, use the same fixed-seed percentile bootstrap over accepted changes for the mean; report the median descriptively without a bootstrap interval. The analysis saves the seed, cohort sizes, all exclusion counts, extraction timestamp, target refs, and weight-manifest digest alongside its output.

Bootstrap intervals describe sampled units in this retrospective corpus; they do not establish provider- or task-general causal effects.

## Predeclared landing predictor

The predictor estimates **landing**, not rework, because rework needs post-landing observation. The training cohort is eligible registry hires created before **2026-11-15**; the evaluation cohort is eligible hires created on or after that date. The binary target is the preregistered hire-landed definition.

Features are restricted to fields durable at hire creation: seat, requested model, driver tier, tenure, integration mode, requested voice count, brief byte length, fence slat mode/enforcement categories, source-head presence, source-dirty flag, parent/redispatch presence, and fence-basis category. The model is a deterministic L2-regularized logistic regression over one-hot categorical features and standardized numeric features, fit only on the pre-cutoff cohort. Feature vocabulary and scaling are learned only from training data; unknown evaluation categories map to the all-zero reference representation.

The predictor excludes terminal state, envelopes, usage, events after mint, capture existence, branch state, gate outcome, observed model, landing evidence, rework evidence, and any raw brief/result text. It reports held-out ROC AUC, support, class balance, and the fixed training parameters. Success threshold: **AUC >= 0.75**. If the later cohort lacks both classes, or the threshold is missed, the output must say `not_evaluable` or `missed`, respectively; it must not substitute a resplit, a tuned threshold, or an in-sample score.

## Database contract

`extract.py` uses Python’s bundled SQLite because DuckDB is not installed in this offline worktree. Its tables are:

- `extraction_meta`: source paths, target refs, extractor version, and optional quota-manifest digest.
- `registry_rows`, `envelopes`, and `events`: normalized join keys and query columns plus immutable raw JSON.
- `git_refs` and `git_commits`: inspected refs, commit metadata, forward and reverse stable patch IDs.
- `captures` and `capture_matches`: subject/branch evidence and auditable patch-ID landing matches.
- `exclusions`: row-level reason codes; absence is never converted to success.

`analyze.py` is read-only with respect to this database and Git history. It writes a separate JSON analysis artifact when explicitly invoked.

## Validation and sanity-check

Validation is intentionally synthetic: the patch-ID matcher is unit-tested in a temporary Git repository whose landing commit is a cherry-pick of a hire capture, and each program has a `--self-test` fixture. The retrospective itself is not run as part of this registration or implementation.

Sanity-check: a declared landing ref is mandatory. This blocks the tempting but false result where the hire’s own `hire/codex-eng_*` branch proves its work “landed.”
