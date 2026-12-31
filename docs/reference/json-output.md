# Machine-readable output

`peer result <id> --json` also carries `.usage.billing` (which
billing model the call ran under, as observed — subscription, metered API,
or unknown), `.usage.charged_micros` (money actually charged — 0 only on an
observed subscription, null otherwise, never derived from the figure
below), and `.usage.list_equivalent_micros` (what the usage would cost at
list, never a charge). Token counts, what was charged, and what the same
usage would cost at list are three separate things; peer never collapses
them into one number or invents a price.

**Machine-readable output is versioned.** Each JSON surface names its schema
under `schemas/` and carries a semver version. Within a v1 schema a field is
never removed, renamed or narrowed; new optional fields arrive as MINOR
bumps, and anything else is a new schema. A deploy gate can read
`peer help seats --why --json` (`schemas/help-seats-why.v1.json`) to assert
per limit that it is enforced and, from `evidence`, the platform and vendor
CLI version it was measured on and whether the installed CLI matches.
For a verify-style ask, `peer ask --findings` asks the agent to end its answer
with one findings block, and `peer result <id> --findings` prints it as
`schemas/findings.v1.json` (severity, file, line, claim, evidence). Read
`status` first: `parsed` with no findings is a clean answer, while
`unparseable` and `no_answer` exit 5 with `findings: null`. The raw answer is
kept unchanged and named by digest.
