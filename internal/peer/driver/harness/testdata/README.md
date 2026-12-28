# harness fixtures

- `workflow-hook-pair-2026-08-05.jsonl` — an archived, current-format
  wrapped daily-log pair: one PreToolUse and one PostToolUse hook payload
  for a `Workflow` tool call (the oracle fixture), captured 2026-08-05
  during a probe for whether `Workflow`'s `agent()` fan-outs each fire a
  `PreToolUse` hook. Hooks receive only each record's
  `data.input` object; tests unwrap that before calling the handlers under
  test (`archivedWorkflowHookPair` in `workflow_test.go`).
- `notification-completed-wfterminus-run1.jsonl`,
  `notification-failed-wffail-A.jsonl`,
  `notification-agenttask-agentbg-run1.jsonl` — three `UserPromptSubmit`
  task-notification captures used by `TestWorkflowNotification_*` (B2, B3,
  B4, B7). Copied byte-for-byte on 2026-09-19 from
  `.agents/lane-reports/spike-fixtures-2026-08-12/` (never published),
  except for the redaction below. The sibling
  `fastfail-pretooluse-wffail-B.jsonl` / `fastfail-posttooluse-wffail-B.jsonl`
  fixtures in that source directory are not read by any test in this
  package and were left uncopied.

## Redactions (2026-09-19)

All three notification fixtures above embed the capturing host's home
path, in both its plain slash form (in `transcript_path` and in several
`.claude/projects/...` references inside the free-text `prompt` field) and
its dash-mangled form (Claude Code's own project-directory naming
convention — in `cwd` and in the mangled project-directory segments of
`output-file`/diagnostics paths inside `prompt`). None of these fields,
nor the `cwd` field (which `WorkflowNotificationPayload` doesn't even
unmarshal), is read against a fixed literal anywhere in this package —
`workflowNotificationFixture` only decodes `session_id`/`transcript_path`/
`prompt`, and `mintWorkflowForNotification` builds its own transcript path
from the test's own tmp dir rather than the fixture's. Under the same
redaction rule, every occurrence of each form of the capturing
host's home path was replaced with a neutral placeholder home path in the
same form; all other bytes — session ids, task ids, run ids, subpaths,
token/usage figures — are untouched. Guarded by
`TestWorkflowNotificationFixtures_RedactionIsNarrowAndPinned`
(`internal/peer/driver/harness/workflow_test.go`), which pins each file's
sha256 and asserts neither home-path form remains.

## Redactions (2026-09-19, transcript paths)

Both records carry `transcript_path`, and the PostToolUse record's
`tool_response` additionally carries `transcriptDir` and `scriptPath` — all
four values embed the capturing host's home-path segment in its
dash-mangled form (Claude Code's own project-directory naming convention).
None of these fields is read against a fixed literal anywhere in this
package: `TestWorkflowBoundary_ArchivedPairMintsAndEnrichesMatchedEngagement`
checks `transcript_dir` only for internal consistency against the payload's
own (already-redacted) value, never against the original capture. Under the
redaction rule for recorded goldens: any value no assertion reads may
be redacted, pinned by a test, and disclosed here — all four values now
share the fixed placeholder prefix
`/home/user/.claude/projects/fixture-workspace/`, with the rest of each
path (session id, subagent/workflow subpath, script filename) left intact
since none of it is host-identifying. Nothing else in the file changed.
Guarded by `TestWorkflowFixture_RedactionIsNarrowAndPinned`
(`internal/peer/driver/harness/workflow_test.go`), which pins the four
exact redacted values and asserts neither the real nor the dash-mangled
form of the capturing host's home path remains anywhere in the file.
Byte-fidelity with the original 2026-08-05 capture is broken for exactly
these four values.
