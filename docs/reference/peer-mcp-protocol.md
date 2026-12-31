# `peer mcp-serve` — protocol currency

`internal/peer/mcpserver` is a hand-rolled, dependency-free MCP server over
stdio (newline-delimited JSON-RPC 2.0). It exposes `peer_ask`, `peer_status`,
`peer_result`, `peer_steer`, `peer_judge`, `peer_ack`,
`peer_access` and `peer_doctor`, plus read-only `peer://`
resources. This
document records which MCP revisions it serves and why.

## Dual-era, by the spec's own name for it

The server declares three revisions, newest first:

| Revision | Era | Status |
|---|---|---|
| `2026-07-28` | modern (stateless) | current stable |
| `2025-11-25` | legacy (handshake) | previous stable |
| `2025-06-18` | legacy (handshake) | what this server used to pin |

`2026-07-28` removed the `initialize` / `notifications/initialized` handshake
and `Mcp-Session-Id` in favor of a stateless core: every request carries its
own protocol version and client capabilities in `_meta`. Rather than jump — which
strands every client still on a handshake — the server is **dual-era**, which
is the spec's own term and an explicitly sanctioned option: "A dual-era server
MAY serve both eras concurrently on the same endpoint or process."

Era is decided **per request**, from how the client opens:

- A request carrying `_meta["io.modelcontextprotocol/protocolVersion"]` is
  served statelessly under the modern revision.
- A request without it is legacy. An `initialize` request negotiates a legacy
  version scoped to this stdio process.

Nothing is remembered between requests, which is what made this cheap: the
server was **already stateless in fact** — `dispatch` never required a
handshake before `tools/call`, and `notifications/initialized` was always a
no-op. Adopting the modern era meant declaring it and carrying the fields it
requires, not restructuring the loop.

The alternative was worse in both directions. A modern-only server is *defined*
to reject a legacy client's `initialize`, and legacy clients have no
fall-forward mechanism. Staying pinned at `2025-06-18` left a bridge whose
selling point is host-neutral conformance two revisions behind its own hosts.

## Workdir resolution puts the caller before deprecated Roots

When `peer mcp-serve` is configured with one or more `--allow-workdir`
folders (the Desktop extension's `project_dirs` setting), `peer_ask`,
`peer_status`, `peer_result`, `peer_ack`, `peer_steer`, `peer_judge` and `peer_access` accept `workdir`.
Use the same project to read a turn and mark it seen. With an engagement ID
and no `workdir`, peer uses the bound project or looks up the ID across the
allowed folders. An ambiguous lookup requires an explicit choice. A supplied
folder must agree with an existing binding.

For calls without an ID, peer checks the following in order.

1. An explicit `workdir` tool argument, if it is inside an allowed folder.
2. The configured project folder, when configuration identifies exactly one.
3. A legacy MCP Roots reply, only when the first two leave several allowed
   folders ambiguous.

Roots cannot select a folder outside `--allow-workdir`, and they cannot
override an explicit caller choice or a single configured folder. They are a
legacy-only tie-breaker: modern `2026-07-28` requests neither ask for nor read
Roots, because SEP-2577 deprecated that capability. A modern call with several
allowed folders and no `workdir` or ID returns the available choices.

## Tool calls run concurrently, and a cancel reaches them

`tools/call` runs off the stdin reader;
every other method is still answered inline. Earlier releases handled
one line at a time, so during a sync `peer_ask` nothing else was read. We
measured it against the real loop: a `notifications/cancelled` and a `ping`
sent mid-call got no response for 3 s, and the cancel never reached the agent.

What a host now sees:

- `ping`, the list methods and `peer_status` are answered while a long ask
  runs. Responses can arrive out of request order, which JSON-RPC allows.
  Match them by `id`.
- `notifications/cancelled` for a call still waiting for a slot removes it:
  it never runs, and it gets no response (the spec's SHOULD NOT). An unknown
  or finished `requestId` is ignored.
- Up to 8 tool calls (reads included) run at once; more wait for a slot and
  can be cancelled while they wait, without spending budget or starting a
  worker. A host that issues
  parallel calls can now start up to 8 sync asks together, each admitted
  against the ask budget.
- Two parallel `peer_steer` calls on one engagement were serialized before.
  Now the second is refused (`snapshot_changed` or `state_not_resumable`)
  rather than queued behind the first.
- An explicit client cancel requests that a synchronous `peer_ask` stop. It runs as `peer ask --detach --json`, then
  `peer result <id> --wait <remaining> --json`, so the server holds the
  engagement id within milliseconds. A cancel during `--detach` is latched:
  it is never delivered to that child, which is writing state and whose
  cancel would be SIGKILL, and the engagement is stopped with
  `peer ask kill <id>` as soon as the id returns. A cancel during the wait
  kills the read-only `peer result --wait` child, then the engagement. Either
  way no response is sent, and `peer status` reads the engagement as retired
  with `retire_reason: cancelled` (measured 96 ms from the cancel to the
  agent gone and status cancelled, darwin, real binary). Stdin EOF, a server
  SIGTERM and a closing chat are not cancels and never kill a turn. The kill
  is one function (`Server.CancelAsk`), the one `tasks/cancel` will call.
- **Known issue on macOS.** The local end-to-end cancellation test has
  intermittently observed the agent exit with the registry row in terminal
  `error` and no cancellation reason. Check the recorded outcome with
  `peer status <id> --json`. The cause is still under investigation.
- Every other tool call that has started its CLI child (a detached
  `peer_ask`, `peer_steer`, `peer_ack`, `peer_hire`, `peer_inspect` and the reads) is
  deliberately not cancelled, because the child would be SIGKILLed
  mid-write. The spec lets a server ignore a cancel it cannot honour, so the
  call still answers, and an engagement id is never lost to a cancel. A
  cancel that arrives before the child starts is honoured, and nothing runs.
- Request ids are matched by their compact JSON form, so `1` and `"1"` are
  different requests, and so are `1` and `1.0`. A `tools/call` with
  `id: null` is not a valid request and runs inline.
- A modern-era cancel missing `clientCapabilities` is malformed under
  2026-07-28. It is dropped, because a notification cannot carry an error.

## Move between a panel and a voice

The status and wait displays call an ask group a panel. In status JSON its
`seat` remains `orchestrator` and `panel.voices` gives the planned order.
A member carries `admission.role: child`. Pass its `admission.plan_id` to
`peer_status` for the whole panel, or follow the last `next_steps` entry in
the member result. A supplied file has no member job. In the experimental
inspector, **Open whole panel** checks that the panel lists this voice.

## Acknowledge the reviewed turn

Reading an answer leaves its status alone. After review, pass its exact
`id` and `turn` to `peer_ack`. Take the turn from the `peer_result` the user
reviewed, not from the `turns` count in `peer_status`: a newer turn may not
have been read. A panel's own id takes turn `0`. The tool also accepts a decimal string for
`turn` so a client can use `next_steps` arguments unchanged. A repeated
request for the same finished turn succeeds with `changed: false`. If the
job changed, read it again before deciding. Acknowledgement never starts an
agent. There is no bulk acknowledgement over MCP.

## A synchronous `peer_ask` is a bounded wait

For a single agent, `peer_ask` without `detach` starts one detached ask and
waits for it with `peer result --wait`. The default is 45 seconds. Set
`wait_seconds` from 1 to 600.

- The turn runs in the detached worker, so it survives the chat closing,
  exactly as with `detach=true`.
- If the answer is ready in time, the result is `peer result <id> --json
  --max-bytes <host page>` for that turn, plus the ask's `budget`: the same
  object as before this change.
- If not, the result is the CLI's timeout object, not an error: `kind:
  "timeout"`, `still_running: true`, `engagement_id`,
  `next_check_after_seconds` and a `hint`. The text block is the hint.
- `seat` must be one of the advertised agents, checked by the server before
  any CLI call. It sits in the CLI's argv before `--`, so a flag-shaped
  value would otherwise be parsed as a CLI flag (for example a
  `--brief-file` outside the allowlist), and a comma list would start an
  untracked multi-agent fan-out.
- `wait_seconds` with `detach=true` is refused, as the CLI refuses
  `--timeout` with `--detach`.
- Attachments are checked twice: by the server against the allowed folders,
  then by the CLI, whose workspace is the chosen folder's git repository.
  A file allowed by the first but outside that repository is now refused,
  as it always was for a detached ask.
- If starting an ask fails, check `delivery`. A `failed_after_admission`
  receipt keeps the engagement ID, code, budget state and recovery read.
  Read that ID with `peer_status`. A `refused_before_admission` receipt has
  no new ID. For `unknown_delivery`, check `peer_status` with `all=true`
  before considering another ask. A lost reply can hide work already running.
- `peer_status` and `peer_result` with `wait_seconds` report `wait.ended` and
  `wait.waited_ms`. A deadline leaves the call running. A terminal wait can
  end in failure. Check the result and its digest separately. For an unchanged
  saved panel or findings document the wait is in `_meta["io.peerrobots/wait"]`.
- An admitted ID keeps its project for callbacks, resource reads and cancellation.
  After a server restart, if more than one allowed project has the ID, read
  it once with an explicit `workdir`. Closing the inspector stops observation.
- An ask that has no engagement id 10 s after `wait_seconds` ran out is still
  starting, which only a very slow disk should cause: the call answers with an
  error that says it may still run and to check `peer_status`. A client that
  asked for progress hears about a slow start every 10 s.
- The 45 s budget counts from the CLI's start of waiting, after admission
  and worker spawn; the measured overhead around a 5 s wait was 0.4 to
  0.7 s with a fixture agent.
- `peer_status` with `id` and `wait_seconds` runs `peer wait <id> --json
  --timeout <n>s`: it returns when the engagement finishes or the wait runs
  out, and either way the result is that status object.

## One-call roles and server limits

`peer_ask` and the experimental `peer_hire` take `role` and `define_roles`.
An ask panel can name a different role on each voice. Definitions apply to
one call and must state all seven limits. Existing role names are reserved.
Start the server with `--limits <absolute-path>` to cap all its launches.
The operator’s policy, the caller’s limits and the agent’s own checks still
apply. A role that exceeds its caller is refused with `role_over_caller`.
See the [role reference](roles.md#let-an-agent-write-a-role) for an example.

## Output schemas by era

- **Legacy era** (`initialize`-negotiated): every tool inlines its full,
  self-contained `outputSchema`, unchanged.
- **Modern era** (2026-07-28): `tools/list` omits `outputSchema` (the spec
  makes it optional) and names it in the tool's
  `_meta["io.peerrobots/outputSchema"]` instead:
  `peer://tools/<name>/output-schema`. `resources/list` lists those, and
  `resources/read` serves exactly the schema the legacy era inlines. That
  cut tools/list from 105 KB to 10 KB (150 KB to 13 KB with the
  experimental tools).
- Why omit rather than shrink or share: a shared `$defs` cannot be
  expressed (no shared-definitions field, and hosts must not fetch external
  `$ref`s by default), and every recorded host failure tied to
  `outputSchema` (an unresolved `$ref` in Claude Code, size-driven tool
  drops in claude.ai connectors, dialect rejection) went away when it was
  removed, not when it shrank. `structuredContent` is unchanged and still
  equals the CLI's `--json` object; the text block still carries the
  answer for hosts that show only text.

## Prompts, completions and resource links

- **Prompts**: `ask` (agent, question) and `panel` (agents as a
  comma list, question, optional `|`-separated personas). Each returns one
  user message that has the model call `peer_ask` with exact arguments; a
  prompt spends nothing itself. Claude Code lists MCP prompts as
  `/mcp__<server>__<prompt>` (its documented convention); how Claude Desktop
  surfaces them is not measured yet.
- **Completions**: agent names for `seat` and the last item of `seats`, and
  engagement ids (newest first, from `peer status --json --all`) for the
  resource templates' `{id}`.
- **Resource links**: an answer's text block is followed by
  `resource_link` blocks for this page and the next one, and a panel links
  each answered voice. Each is a locator `resources/read` serves.

## Host timeouts and cancels, measured

A cancel stops the turn, so a host that cancels on its *own* timeout kills
the durable turn the bounded wait exists to keep. Each host below was
measured against `scripts/mcp-host-probe/`, a stub server that logs every
frame.

| Host (measured 2026-11-07, darwin) | Own timeout fires | Cancel sent? | `reason` | User Stop |
|---|---|---|---|---|
| Claude Code 2.1.319, hard timeout | `MCP_TOOL_TIMEOUT` or per-server `timeout`; default 1e8 ms (about 27.8 h) | yes | `SdkError: Request timed out` | cancel, `AbortError: user-cancel` |
| Claude Code 2.1.319, idle timeout | no response or progress for 1800 s (stdio) or 300 s (remote); `CLAUDE_CODE_MCP_TOOL_IDLE_TIMEOUT` | **no**; the host gives up silently | — | (as above) |
| Codex CLI 0.154.0 | `tool_timeout_sec`; a 200 s call completed at the default | **no**; SIGTERM at host exit | — | **no cancel** |
| Claude Desktop | unmeasured | — | — | — |

What follows for this server:

- **At default host settings, nothing cancels a turn under the 600 s
  maximum.** That is why `wait_seconds` is not clamped per host: the server
  cannot see the host's configured timeout, so a clamp would be a guess.
- **The one killing case is a user setting.** A Claude Code user whose
  `MCP_TOOL_TIMEOUT` or per-server `timeout` is below `wait_seconds` gets a
  cancel at that timeout, and a cancel stops the turn. Use a lower
  `wait_seconds`, or `detach=true`.
- **Do not branch on `reason`.** MCP does not specify it; the strings above
  are the TypeScript SDK's error text and can change without notice.
- **A Codex Stop never reaches the server**, so on Codex a stopped chat
  leaves the turn running. That is a host limitation, not a peer bug.
- **HTTP transport changes the picture.** Claude Code's remote idle timeout
  (300 s) is below the 600 s maximum. It sends no cancel, but the host
  stops waiting, so long sync waits over HTTP need progress notifications.
  A synchronous `peer_ask`, `peer_steer` or `peer_judge` sends
  `notifications/progress` every 10 s when the request carries
  `_meta.progressToken` (and none without one); whether a progress frame
  resets that idle timeout is unmeasured.

Host versions move, so rerun the probe (its README has the steps) before
relying on a row for a newer version.

## Version negotiation is a MUST, and was being broken

The legacy rule is normative:

> "If the server supports the requested protocol version, it MUST respond with
> the same version. Otherwise, the server MUST respond with another protocol
> version it supports."

The server previously answered a fixed constant regardless of what the client
asked. It now echoes any version it supports.

**One deliberate departure from a SHOULD.** The rule adds that the fallback
"SHOULD be the latest version supported by the server." We answer with the
newest *legacy-era* version instead. A client that sent `initialize` has
demonstrated it speaks the legacy era; answering it with `2026-07-28` — the
revision that removed the handshake it just used — offers a version it provably
cannot be speaking, which is the opposite of what the fallback is for.

A modern request naming an unsupported version gets SEP-2575's typed error:
code `-32022`, message `Unsupported protocol version`, and `data` carrying
`supported` and `requested`. The list is not decoration — a client's only
recovery is to retry under a version we named.

## What the modern era requires, and what we emit

Only on modern-era results; a legacy client must not be handed shapes from a
revision it did not negotiate.

- **`resultType`** — REQUIRED. Normally `"complete"`. A confirmation-aware
  tool can instead return MRTR's interim `"input_required"` result with one
  form-mode ElicitRequest and an opaque `requestState`. The host retries the
  same `tools/call` with `inputResponses` and that state. Peer authenticates
  the state with a per-process AES-GCM key and binds it to the server session,
  tool, canonical argument digest, caller-supplied action binding, a 10-minute
  expiry and a single-use nonce; invalid, expired, changed or replayed state is
  refused before the tool can act. Confirmation refuses with
  `elicitation_unavailable` unless the request's client capabilities declare
  form elicitation (an empty `elicitation` object remains compatible). The
  harmless probe alone uses an explicit capability-bypass option so it can
  measure hosts that have not advertised their implementation yet.

Legacy `2025-11-25` and `2025-06-18` clients use the same confirmation
interface through `elicitation/create`. Peer sends that request only after the
client declared form elicitation, or the older empty `elicitation` object, at
`initialize`; a URL-only declaration is insufficient. Peer waits with a
bounded timeout while continuing to dispatch other JSON-RPC traffic, and sends
`notifications/cancelled` to dismiss the host prompt on timeout or
cancellation. The experimental `peer_confirm_probe` tool is listed only when both
`PEER_MCP_EXPERIMENTAL=1` and `PEER_MCP_CONFIRM_PROBE=1`; it changes no state
and exists to measure whether a host renders and resumes MRTR elicitation.
- **`ttlMs` / `cacheScope`** — REQUIRED on a complete `tools/list` result
  (SEP-2549). The tool list is compile-time fixed and identical for every
  caller, so `cacheScope` is `"public"`. `ttlMs` is 5 minutes: the spec cannot
  express "cache forever" (there is no such value — `0` means immediately
  stale), and a finite TTL means a redeployed binary is picked up.
- **`_meta["io.modelcontextprotocol/serverInfo"]`** — SHOULD, on every result.
  Emitted. Note the spec's own warning that this field is self-reported and
  unverified: we never read a peer's copy back to vary behavior.

**Leniency is forbidden here.** `io.modelcontextprotocol/clientCapabilities` is
required on every modern request, and a request missing a required field "MUST
be rejected with JSON-RPC error code `-32602`". Being liberal in what we accept
is the usual instinct and is not available.

## `server/discover` is the era probe, not an optional nicety

`2026-07-28` says servers MUST implement
[`server/discover`](https://modelcontextprotocol.io/specification/draft/server/discover),
and its [stdio binding](https://modelcontextprotocol.io/specification/draft/basic/transports/stdio.md#backward-compatibility)
tells a dual-era client to send it before anything else. A `DiscoverResult` or
a recognized modern error (the `-32022` above) means "modern server"; any
other error or silence means "legacy, fall back to `initialize`".

Earlier releases answered `-32601`. That broke a MUST we
declared, and it told every probing host to treat `peer` as legacy, so the
modern era described above was unreachable in practice, along with every
extension negotiated through per-request capabilities (MCP Tasks,
Skills). MCP Tasks is not implemented yet; when it is, its `taskId` is
`dlg_`, not `eng_` — one task per `tools/call`, no children, terminal
states final, server-minted and unguessable, exactly what `dlg_` already is.

What it answers, modern era only:

- `supportedVersions`: the same list as the `-32022` error, all three
  revisions. The spec's own error example lists a legacy revision beside the
  modern one.
- `capabilities`: `{"tools": {}}`. No `extensions` object: an extension is
  declared only once the server implements it, the rule `supportedVersions`
  already follows.
- `ttlMs` / `cacheScope`: required (`DiscoverResult` is a `CacheableResult`),
  with the `tools/list` values and reasoning.
- `serverInfo`: the same presentation identity `initialize` returns (name,
  version, title, description, icon). Result `_meta` repeats
  only name and version, so answer pages stay inside their size budget.
- `instructions`: the same server instructions `initialize` returns.

A `server/discover` without `_meta` is a legacy request for a method no legacy
revision defines, so it still gets `-32601`. The legacy `initialize` handshake
is unchanged and still negotiates after a probe on the same process.

## What the revision changed that costs us nothing

- **SEP-2577 deprecations** (Roots, Sampling, Logging), plus the separate
  removals of legacy HTTP+SSE and Dynamic Client Registration: we implement
  none of them. No migration debt, and the twelve-month window is irrelevant.
- **Resource-not-found `-32002` → `-32602`**: not applicable. The server
  implements `initialize`, `notifications/initialized`, `server/discover`,
  `tools/list`, `tools/call`, `ping` and nothing else — there is no resources surface, so
  there is no such error path to renumber.
- **`inputSchema` loosened to full JSON Schema 2020-12** (SEP-2106): a
  loosening, so `peer_ask`'s schema stays valid unchanged.
- **`2025-11-25`** is claimed on its schemas, not merely changelog prose. The
  direct required-field diff below found no newly required field in the
  tools-only server surface; its SEP-1303 behavior — input-validation failures
  belong in a tool result rather than a protocol error — is what
  `callPeerAsk` already did.

## Schema evidence for the supported revisions

**Verified 2026-11-07.** The primary sources are the upstream
`schema.json` blobs, pinned by the GitHub Contents API blob SHA captured with
each file (rather than an unpinned changelog or a moving `main` commit):

- [`2025-06-18/schema.json`](https://raw.githubusercontent.com/modelcontextprotocol/modelcontextprotocol/main/schema/2025-06-18/schema.json),
  blob `15c5d5127a247189918a7d4da6c3dec929b75130`
- [`2025-11-25/schema.json`](https://raw.githubusercontent.com/modelcontextprotocol/modelcontextprotocol/main/schema/2025-11-25/schema.json),
  blob `c722dd45ba83610bec2b3f576a7658d5d6dc1553`
- [`2026-07-28/schema.json`](https://raw.githubusercontent.com/modelcontextprotocol/modelcontextprotocol/main/schema/2026-07-28/schema.json),
  blob `0b9ba317f95c3bc4b44724d65790f7aaaf557dbb`

The `2025-06-18` → `2025-11-25` diff changes JSON Schema dialect and the
definition prefix, but changes no required field in the server shapes this
bridge emits. `Tool` retains required `name` and `inputSchema`; it gains only
optional `icons` and `execution`. `ListToolsResult` retains required `tools`,
and `CallToolResult` retains required `content`. `InitializeResult` retains
required `protocolVersion`, `capabilities`, and `serverInfo`. `Implementation`
retains required `name` and `version`; its new `description`, `icons`, and
`websiteUrl` fields are optional. The `TextContent`, `ImageContent`,
`AudioContent`, `EmbeddedResource`, and `ResourceLink` variants likewise keep
their required sets; only `ResourceLink.icons` is added, optionally.

Thus a tools-only server conforming to `2025-06-18` remains conforming to
`2025-11-25` without a required response-field addition. This replaces the
former "unverified" note; there is no remaining changelog-only claim here.

At `2026-07-28`, `Implementation` has exactly the same shape as at
`2025-11-25`: required `name` and `version`; optional `title`, `description`,
`websiteUrl`, and `icons`. `serverInfo()` emits the two required fields and the
available optional presentation fields; `websiteUrl` remains absent because no
canonical public destination has been chosen.

The adjacent modern-era result change is real and not covered by the legacy
compatibility statement: `2026-07-28` requires `cacheScope`, `resultType`, and
`ttlMs` on `ListToolsResult`, and `resultType` on `CallToolResult`. This repo
does not vendor the `2026-07-28` core schema (the vendored
`mcpinspector/testdata/upstream` schema is for Apps, not that core revision),
so the offline local check was against the emitted surface instead:
`mcpserver.go` adds `ttlMs`/`cacheScope` to modern `tools/list` and `decorate`
adds `resultType` to every modern tool result, including `tools/call`.
`TestResultShapeFollowsTheRequestEra` and
`TestToolPresentationMetadataIsOnTheWire` exercise those emissions. No field
was added in this documentation update.

Tags: vendor-documented (direct schema blobs and SHAs above); verified locally
for this implementation's modern tools/list and tools/call emission.

## Output size is a conformance concern, not just ergonomics

A host caps one tool result and clips the overflow itself — Claude Code at
`MAX_MCP_OUTPUT_TOKENS` tokens, 25,000 by default — telling neither the server
nor, legibly, the model. That is an unannounced degradation, which
`bridge-contract.md` §4 names as non-conforming.

`peer_ask` and `peer_result` therefore return one digest-checked page sized
to the host (half the budget, since the page appears both as text and inside
structuredContent) and say so: readable text begins with the agent answer, and
a longer answer ends with `RESPONSE TRUNCATED` and the exact `peer_result`
continuation (`next`). The budget is read from `MAX_MCP_OUTPUT_TOKENS`, since a
host configured lower than the default would otherwise clip us despite our own
truncation. The projection may be short; it may not be short and silent.

## What the model reads, per host

A tool result carries a text block and structuredContent. Hosts do not agree
on which one reaches the model, so neither block may hold a signal the other
lacks. Measured, read-only, on captured state (no provider quota):

| Host | Model sees | Evidence |
|---|---|---|
| Claude Code 2.1.317 (desktop Code tab, server `peer`), 2026-11-03/04 | structuredContent only, re-serialized compact with keys **sorted alphabetically**; the text block is dropped. A tool error (`isError`, no structuredContent) arrives as its text. | `peer_result max_bytes=2` returned the object (`response_text:"po"`, `next`) and no `RESPONSE TRUNCATED` notice; `peer_status` arrived compact, not as the indented text block; `peer_result latest` on an error turn arrived as the error text. |
| Claude Code 2.1.317 headless (`claude -p`, haiku, `--strict-mcp-config`), 2026-11-04 | structuredContent only, same rule as the Code tab | read-only tools on copied state: `peer_status` carried `hidden_count` + `hint`, an empty dir `state_fresh: true` + `hint`, `peer_result max_bytes=2` carried `truncated: true` + `hint` with the exact continuation; `peer_steer` on a codex engagement returned the refusal naming `peer_ask`/`peer_result`. |
| Codex CLI 0.154.0 (`codex exec` with a temporary `-c mcp_servers` entry), 2026-11-03 | both the text and structuredContent | `peer_ask`/`peer_status`/`peer_doctor`: the model quoted both, so the answer reached it twice. |
| Claude Desktop chat | unmeasured | not yet measured; needs a person at the keyboard. |

Consequences, all schema-additive so structuredContent stays byte-equal to
the CLI's `--json`:

- A bounded page that is not the whole answer carries `truncated: true` and a
  one-line `hint` naming the exact `peer_result` continuation (and its CLI
  form), beside `next`. Both are omitted on a complete read. They lead the
  CLI object, but Claude Code sorts keys, so position is not a guarantee
  there; presence is.
- A detached `peer_ask` object carries a `hint` naming `peer_status` and
  `peer_result` for its engagement id.
- The plain-language receipt is an additive field of the CLI result object,
  then rendered answer-first for text hosts. It names a known provider but
  keeps account and plan unknown where Peer has no signal; nothing
  load-bearing lives only in text.

## One model: structuredContent is the CLI's own JSON

Every tool's structuredContent is
the object the matching CLI verb writes with `--json`, and its `outputSchema`
points at that CLI schema. A launch error can also carry the delivery receipt described above.

| Tool | CLI object | Schema |
|---|---|---|
| `peer_ask` | `peer ask --json [--findings]` (result object plus `budget`) | `peer-ask-output.v1.json` |
| `peer_status` | `peer status --json [--if-version] [--limit --cursor]` | `peer-status.v1.json` |
| `peer_result` | `peer result --json --max-bytes … [--offset --expected-sha256] \| --metadata-only \| --overview \| --findings` | `peer-result.v1.json`, `peer-overview.v1.json` or `findings.v1.json` |
| `peer_ack` | `peer ack <id> --turn <n> --json` | `peer://tools/peer_ack/output-schema` |
| `peer_steer` | `peer nudge --json` | `peer-result.v1.json` |
| `peer_judge` | `peer judge --json` | `peer-judge-output.v1.json` (`judge.v1.json` once there is a verdict) |
| `peer_access` | `peer access explain\|check\|audit\|settings --json` (exit 3, a refused job or a draft that won't load, is an answer) | `peer-access.v1.json` |
| `peer_doctor` | `peer doctor --json` (exit 8, "not ready", is an answer) | `doctor.v1.json` |
| `peer_hire` (hidden; see below) | `peer hire --planned --json` | `peer-hire-start.v1.json` |

The read tools, `peer_ack` and `peer_steer` use the same `peer` executable.
Their objects come from the CLI's stdout. `peer_ask` re-enters `peer ask --json` and
then, for a captured synchronous answer, `peer result`; its object is likewise
the CLI's stdout. Facts an earlier design carried in an MCP-only receipt
(paging, `retrieval_uri`,
`trust`, `warnings`, `budget`, `admission`, and the plain-language `receipt`)
are additive fields of those CLI objects, so the CLI gained them too. The
receipt is part of the CLI object: MCP passes it through unchanged.

Resources: `resources/templates/list` names `peer://engagements/{id}/status`
and `peer://engagements/{id}/turns/{turn}/result{?offset,max_bytes,expected_sha256}`.
`resources/read` answers with the same CLI object as text; a result object's
`retrieval_uri` and `next.uri` resolve this way. To continue through a tool,
pass `next_call.arguments` unchanged to `next_call.tool`. This operation is
also in `next_actions`. The older `next` object includes a resource URI
which the strict tool decoder rejects. `resources/list` is empty:
engagements are addressed, not enumerated (`peer_status` lists them).

Observe and harvest are not separate tools: observing one engagement is
`peer_status` with `id` and `if_version`. A voice change or the transition
to stale returns the full status. Time alone refreshes `freshness`.

Use `peer_result` with `id` and `overview: true` (CLI `peer result <id>
--overview --json`) to read a single run, panel or hire without opening any
answers. Optional `wait_seconds` uses the same producer boundary as a normal
read. The `peer-overview.v1.json` document preserves the requested positions,
including missing and refused slots. A failed voice can report its error code
in `failure_reason`. A reserved synthesis that was skipped keeps `state: missing`
and reports `failure_reason: synthesis_skipped`. The reservation alone does
not count as a start. The overview reports recorded evidence, with no
digest verification. Read one voice by its engagement ID to check the answer.
The overview refuses more than 64 slots or 64 KiB of JSON. Use `metadata_only`
for the existing single-record path, including a hire's winner. A panel
still requires the ID of one voice for that operation.

Structured findings: `peer_ask` with `findings: true` asks the agent to end with
one findings block, and `peer_result` with `findings: true` returns the
`findings.v1.json` document as structuredContent. An `unparseable` or
`no_answer` document is a tool result, not a tool error, and carries
`findings: null`; any other CLI failure stays a tool error. `findings` takes no
paging arguments and no `metadata_only`.

`peer_hire` (hidden by default) returns the
`peer hire --planned --json` object (`peer-hire-start.v1.json`). It is listed
in `tools/list`, and callable, only when the server starts with
`PEER_MCP_EXPERIMENTAL=1` **and** the operator-configured authority
(`PEER_MCP_HIRE_BASE`, the launch directory's repository, a capable release
and ledger) passes its local checks; otherwise a call is refused before any
admission. It writes a worktree, a bead and engagement records and spends
provider quota. It has been exercised offline only; a real-host run is still
owed.

The engagement inspector (hidden until proven in a real host) is served only when the server starts with
`PEER_MCP_EXPERIMENTAL=1`. Then `initialize` and `server/discover` declare the
`io.modelcontextprotocol/ui` extension, and `peer_inspect` (the
`peer status --json` object for one engagement) is listed. A client that
negotiates Apps with `text/html;profile=mcp-app` also gets the
`ui://peer/engagement-inspector/v1` view and the app-only
`peer_inspector_read` callback, which admits exactly two reads: a status
object for an id, or one digest-pinned result page. The view holds no
engagement data. It draws one lane per voice. A repeated agent keeps its
position and role. A supplied file has no provider ID and appears before a
synthesis. A hire’s gate reports the pick. A panel with no answers or a hire
whose copies all failed carries `failure_reason`. An all-failed hire has
`state: "error"` and no winner. The view uses observed times and stops
polling after the lanes settle or the host tears it down.

The [simulated host](../../tools/mcp-inspector/view-check.cjs) checks the
view. The earlier inspector branch reported a manual check in VS Code
1.139.1 on macOS on 2026-12-24 with stand-in agents. That check covered
polling, reading an answer and both themes. The combined version still
needs a host trial. Run `node tools/mcp-inspector/preview.cjs` to see sample
data at `/?run=panel&t=64&theme=dark&width=380` or
`/?run=roles&t=40&theme=light&width=760`. Vendored
Apps fixtures and their licences: `THIRD_PARTY_NOTICES.md`.
