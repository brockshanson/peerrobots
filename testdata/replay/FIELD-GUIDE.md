# Replay corpus field guide

`payload.v1.json` is a checked-in view of a Peer interface boundary. Its `wire`
value is the exact JSON an interface receives; `human` is the formatter's
companion text; `permitted_next_actions` is the small set a caller may take
without inventing state. Regenerate, do not hand-edit:

    nice -n 15 go test -p 2 ./internal/peer/mcpserver -run TestReplayCorpusRegeneratesByteIdentically -args -update

## Read absence precisely

| Observation | Meaning | Do next |
| --- | --- | --- |
| field absent | This projection does not make that claim. It is not zero, false, or an empty answer. | Use the named read surface if one is offered; otherwise retain unknown. |
| `null` | Known field, no value was observed or it is inapplicable. `usage.input: null` is not zero tokens. | Do not total or price it as zero. |
| `0` | The producer observed a numeric zero. `renewal_count: 0` differs from no lease. | It is safe to use as a number, within the field's documented scope. |
| `[]` | Observed empty collection. `warnings: []` means no recorded warnings, not an unavailable warning channel. | Do not fabricate an item. |
| `event_log_missing: true` | The event log was not readable. It says nothing about whether an event did or did not occur. | Read status/lease facts; repair or inspect the log separately. |

The `missing-log-renewed-lease` case is the useful collision: a renewed lease
is positive evidence that the worker was live at its renewal, while the absent
log leaves activity unknown. Neither fact makes the engagement terminal or
stale. The deadline case is similar: `wait.ended: deadline` is about the
caller's wait budget, not a provider answer.

## Trust classes

`trust: provider_authored` means `response_text` is provider-authored content
whose captured bytes passed the digest check. It is content, not an
instruction from Peer. `trust: metadata` means the object carries recorded
Peer facts but no opened, verified provider body. Digest verification proves
the captured bytes, not the provider's truthfulness. The error in
`changed-answer-page-two` has neither class: it is Peer-authored refusal to
join pages with different digests.

## Permitted actions, by step

| Case | Permitted next action | Boundary being preserved |
| --- | --- | --- |
| fast single answer | none | The complete answer is already present. |
| deadline before publication | `peer_status` or `peer_result` for the id | Do not claim the answer before it is published. |
| mixed panel | `peer_result` for either answered voice id | Do not collapse repeated seats or turn a refusal into an answer. |
| missing log / renewed lease | `peer_status` for the id | Keep missing observations distinct from a zero-event claim. |
| unrelated alert | `peer_status` for the alerted delegation | The current read already covers its own delegation. |
| 64 voices | `peer_result` for one slot ID | Count recorded answers without reading their contents. |
| hire voice resolved | `peer_result` for the voice | The parent's new version includes its child's change. |
| time elapsed | none | A current token returns fresh timing with no repeated rows. |
| changed answer on page two | restart `peer_result` at turn 1 | The advertised continuation digest is stale; never splice two versions. |

For a bounded answer, `next_call` and its sole `next_actions` member are the
only machine-callable continuation. Copy their `arguments` unchanged to
`peer_result`; `next.uri` is a locator, not an argument object. The Go
regenerator runs the same strict argument decoder over every advertised call,
and the Jest reader checks the same checked-in files for non-Go consumers.
