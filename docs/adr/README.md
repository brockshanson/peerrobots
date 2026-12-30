# Architecture decision records

Each record states one decision: the context that forced it, what was
decided, and what follows. Records are numbered in the order they were
written. A record can acquire more rationale for the same decision. A later
record explicitly supersedes a decision when it changes.

| # | Decision |
|---|----------|
| [0001](0001-comments-explain-why-and-are-ratcheted.md) | Comments explain why, and their count is ratcheted |
| [0002](0002-fence-slats-name-resources.md) | A fence is five resource slats, each enforced or honor |
| [0003](0003-enforcement-and-enforcer-are-separate-axes.md) | Enforcement and enforcer are separate axes; split slats carry sub-claims |
| [0004](0004-capability-omission-for-mediated-egress.md) | Provider-mediated egress is fenced by omitting the tool |
| [0005](0005-seat-environment-allowlist.md) | Seat subprocesses get an allowlisted environment |
| [0006](0006-claims-are-gated-on-measured-vendor-versions.md) | Enforcement claims are gated on the measured vendor version |
| [0007](0007-model-selection-precedence.md) | Model selection precedence |
| [0008](0008-host-neutral-plugin-payload.md) | One host-neutral plugin payload, per-host layout tables |
| [0009](0009-bridge-currency-by-payload-digest.md) | Bridge currency is judged by payload digest |
| [0010](0010-engagement-transition-custody.md) | Engagement transitions preserve durable custody |
| [0011](0011-floor-receipt-attribution.md) | Floor receipts attest to an exact tree and real commands |
| [0012](0012-status-version-material-projection.md) | Status versions identify changes in the material projection |
| [0013](0013-provider-outcome-and-evidence.md) | Provider outcomes retain evidence and proven continuation |
| [0014](0014-harness-hook-lineage.md) | Harness admission and lineage are resolved before the child runs |
| [0015](0015-panel-evidence-and-failure.md) | Panel evidence stays bound to its invocation |
| [0016](0016-gemini-headless-denials-and-linux-userns.md) | Gemini names headless denials; Linux user namespaces are granted per binary |
| [0017](0017-seat-store.md) | Stored seat CLIs are addressed by their content |
| [0018](0018-roles-refuse-rather-than-tighten.md) | A role runs only where nothing past its limits is reachable |
| [0019](0019-hidden-credential-files.md) | Credential files are hidden by each seat's own settings |
| [0020](0020-gemini-job-fence.md) | A Gemini hire on macOS can run inside peer's own fence |
| [0021](0021-read-limits-per-seat.md) | Each seat keeps reads to the job's folder its own way |
| [0022](0022-web-search-by-role.md) | A role turns on web search, and only search |
| [0023](0023-named-sites.md) | A role can name the sites its commands reach |
| [0024](0024-codex-command-fence.md) | Codex's commands can run in peer's own fence on macOS |
| [0025](0025-copilot-job-fence.md) | A Copilot hire can run in peer's own fence on macOS |
| [0026](0026-asks-read-the-project.md) | An ask reads the project and nothing else of yours |
| [0027](0027-peer-checks-its-own-fences.md) | peer tests a fence before it trusts it |
| [0028](0028-mutants-share-one-build.md) | Mutants share one build, which may only report a clean kill |
