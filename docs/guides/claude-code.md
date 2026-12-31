# peer inside Claude Code

*Optional + experimental. Needs Claude Code installed and signed in.*

The Claude Code bridge gives you **two independent surfaces**, and it matters
which one you are using:

| Surface | What it is | How it reaches `peer` |
|---|---|---|
| `/peer:ask`, `/peer:hire`, `/peer:status` | three slash commands | they **shell out** to the `peer` binary via Bash |
| `peer` MCP server, tools `peer_ask`, `peer_status`, `peer_result`, `peer_steer`, `peer_judge`, `peer_doctor`, `peer_ack`, `peer_access` | eight MCP tools and read-only `peer://` resources | in-process MCP |

They are separate paths. A successful call through one does not prove the
other works; test each one you configure.

After [installing peer](../install.md), run `peer-setup` in a terminal and answer yes for Claude Code.
To do the same step by step, or in a script:

```sh
peer-setup detect                                      # read-only; no host CLI run by default
peer-setup plan --preset claude --out "$HOME/.peerrobots/plan.json" &&
  peer-setup apply --plan "$HOME/.peerrobots/plan.json" --receipt "$HOME/.peerrobots/claude-receipt.json" &&
  peer-setup verify --preset claude --receipt "$HOME/.peerrobots/claude-verify.json"
```

A **plan is frozen**: the file carries a digest over its own contents, and
`apply` executes exactly that file rather than recomputing it. Edit a written
plan and it stops loading. If the machine has changed since the plan was
written, apply refuses unless you pass `--allow-drift`.

Expected receipt from `verify` — note it reports what the **host** says, not
what is on disk:

```
bridge.claude  present  applied  functional
               Claude Code reports peer@peerrobots installed and enabled
```

Both receipts are JSON files. Keep the one from `apply`:
[removing peer](../uninstall.md) needs it. Keep both when something fails. Each step records
an outcome (`applied`, `unchanged`, `skipped-manual`, `unavailable`, `failed`,
or `rolled-back`) and how each capability was checked (`presence`, `checksum`,
`document`, or `functional`). Only a `functional` probe asks the host itself,
and it stores the command and exit code so you can rerun the check by hand. A
`presence` or `document` result means the files exist, not that anything
loaded them.

`peer-setup verify` exits:

| Exit | Meaning |
|---|---|
| 0 | every capability it checked is `present` (this is about state, not the probe: a `present … document` line still exits 0) |
| 5 | at least one capability is not `present` (`absent`, `unavailable`, `unauthorized`, `stale`, `unhealthy` or `unknown`), or the check itself failed |
| 2 | usage error, such as an unknown `--preset` or passing `--plan` |

Confirm independently, with Claude Code's own command:

```sh
claude plugin list --json          # expect an entry with "id": "peer@peerrobots"
```

Then, in a Claude Code session: `/peer:ask codex "say ok"`. You get the answer
inline plus the same receipt lines as `peer ask` in a terminal.

**The MCP tool needs an explicit grant.** It is exposed as
`mcp__plugin_peer_peer__peer_ask` — note `plugin_peer_peer`, not `peer`. A
non-interactive session cannot approve it at a prompt, so allowlist it:

```sh
claude -p --allowedTools mcp__plugin_peer_peer__peer_ask "…"
```

**If you turned on Claude Code's Bash sandbox,** `codex` and `gemini` refuse to
start inside it on macOS, because each starts a sandbox of its own and macOS
doesn't allow one inside another. Claude then offers to run the same `peer`
command outside the Bash sandbox. If you approve, `peer` runs with your
account's normal access and still sets each agent's own sandbox.

**Ask several models at once** with a comma and no space:
`/peer:ask codex,gemini "…"`. Each answers without seeing the others.

Each MCP tool's structured result is the matching CLI verb's `--json` object.
`peer_steer` resumes one engagement, like `peer nudge`. There is no MCP hire
tool.

**The attention footer.** While you work through the MCP tools, a reply can end
with one extra line such as `peer: 1 other delegation changed: dlg_… failed.
Call peer_status for details.` It appears when another delegation in the same
project folder has newly reached `needs-you`, `failed` or `result-ready` since
the server last looked. Each change is reported once. Changes that happened
before the server's first look at the folder are not reported. It carries ids and
the state only, never provider text. It is a pointer, not the state itself:
call `peer_status` for that.

**Recovery**

| Symptom | Do this |
|---|---|
| `verify` says `present … document` rather than `functional` | the host was not asked. Re-run `peer-setup apply` from the current release, then `verify` |
| `claude plugin list --json` does not list it | the files were written but the host was never told. Re-run `peer-setup apply`; that is the supported fix |
| `Claude requested permissions to use mcp__plugin_peer_peer__peer_ask` | grant it, or use `--allowedTools` as above |
| `codex login status was unavailable`, or `peer is already inside a macOS Seatbelt sandbox` | Claude Code's Bash sandbox is on. Approve running `peer` outside it, as above |
| turn it off without uninstalling | `claude plugin disable peer@peerrobots` |
| after updating peer, `plan` says `replace the … bridge: its installed payload … is not the one this build ships` | expected: the release changed the bridge's files. Run `peer-setup apply` with that plan; it replaces the files and re-registers the plugin so the host drops its cached copy |
