# Claude Desktop extension

`peer.mcpb` adds peer's MCP tools (`peer_ask`, `peer_status`, `peer_result`,
`peer_steer`, `peer_judge`, `peer_doctor`, `peer_ack`) to the Claude desktop app. It is a
thin bundle: a Node launcher that runs the `peer` you already installed as `peer mcp-serve`.
No binary ships inside it, so the extension and the CLI can't drift apart.

Status: **experimental** and **unsigned**. Windows is listed,
but native Windows isn't supported in v1.1.0 ([what works there](../../docs/windows/support.md)).

## Install

1. **Install peer** from the release packages or from source (main README,
   Install). Note the absolute path the installer prints.
2. **Install and sign in to at least one agent CLI** (`codex`, `claude`, or
   `agy`; main README, Prerequisites), then run `peer doctor` until it exits 0.
3. **Record agent locations for GUI apps.** Desktop does not inherit your shell
   `PATH`, so peer stores the absolute path of each agent CLI it finds:

   ```sh
   peer-setup plan --preset standalone --out "$HOME/.peerrobots/plan.json" &&
     peer-setup apply --plan "$HOME/.peerrobots/plan.json" --receipt "$HOME/.peerrobots/desktop-receipt.json"
   peer-setup detect             # read-only; includes a claude-desktop line
   ```

4. **Get `peer.mcpb` from the same release as your peer**, and check it against
   that release's `SHA256SUMS`. The extension refuses a peer older than itself.
5. **Install it:** double-click `peer.mcpb`, or drag it onto Claude Desktop →
   Settings → Extensions.
6. **Set Project folders** (Settings → Extensions → peer → Project folders): the
   folders peer may work in. Until at least one is set, the extension offers
   only `peer_setup_needed`, which says where to add one.
7. **Optional:** set **peer executable** if peer isn't in `~/.local/bin`
   (macOS/Linux) or `%LOCALAPPDATA%\PeerRobots\bin` (Windows).
8. **Check it:** in a new chat, ask Claude to run `peer_doctor`.

If peer is missing, older than the bundle, or a setting is not an absolute
path, the extension shows a single tool, `peer_setup_needed`. Call it; it names
the problem and the fix. After changing a setting, restart Claude Desktop or
disable and re-enable the extension.

## Where asks run

Each project folder becomes `peer mcp-serve --allow-workdir <folder>`. A call
picks one folder, and the engagement is saved in that folder's Git toplevel
`.peerrobots/` (or `$PEERROBOTS_DIR`), exactly as if you had run `peer` there.
For an existing job, pass the same `workdir` when you read it and when you
mark it seen with `peer_ack`. Without a folder, peer uses the project already
associated with that ID or looks for a unique match among allowed folders.
If the ID occurs in multiple projects, choose one explicitly.

For a new ask or a call without a job ID, peer checks the following in order.

1. The `workdir` argument, which `peer_ask`, `peer_status`, `peer_result`,
   `peer_ack` and `peer_steer` accept. It must be inside a project folder.
2. Your configured Project folders, when there is exactly one.
3. MCP Roots, only for an older client, as a tie-breaker when several Project
   folders remain and no `workdir` was supplied.

Roots never reach outside your project folders and cannot override `workdir`
or a single configured folder. Clients on MCP revision 2026-07-28 or later never
consult Roots. With several folders and no `workdir` or job ID, peer lists
the choices and asks you to pick one.

`peer_ask` lets the agent read your project, apart from the credential files
that peer hides. When the chosen project folder is inside a Git checkout, that
is the whole checkout, not only the folder. What the agent reads goes to its
provider. It can't change your project: it can write only in a scratch folder of
its own. A role, or `read: worktree` in `policy.yaml`, limits it to what you
attach. If peer can't hold an agent to the project, or can't show it the project,
the answer carries a warning.

`attach` copies files into the scratch folder. Paths are relative to the chosen
project folder (or absolute inside it), and a path outside that folder is
refused before anything is admitted or charged.

## Each answer's receipt

Every answer carries a short, plain-language receipt: which provider account
and plan answered (account and plan read "unknown" when peer has no signal —
it never guesses one), where the record lives (this chat, plus a local copy
on this computer; never the provider's own chat history), and which
allowance it drew on (e.g. "Codex limits or API usage; not your ChatGPT chat
allowance"). Budget, fence and engagement detail stay available but sit
behind that line rather than leading the answer.

The receipt's cost figure, when shown, keeps a real charge separate from a
list-price estimate: "charged" is a number only when subscription billing
was observed (which reads 0) or an actual metered charge is known; a
list-price figure is always labelled "list-equivalent ... never a charge."
Full field reference: `docs/reference/peer-mcp-protocol.md`.

## Uninstall

Remove **peer** under Claude Desktop → Settings → Extensions. This leaves your
peer CLI and its state alone. Removing the CLI leaves the extension in place,
and it then falls back to `peer_setup_needed`.

## Build

```bash
integrations/claude-desktop/build.sh <VERSION> <OUT_DIR>
```

This stamps the version (also the oldest peer the launcher accepts), runs
`mcpb validate` and `mcpb pack` (pinned `@anthropic-ai/mcpb@2.1.2` via `npx`),
and writes `peer.mcpb`. `make release` runs it for every release and adds
`peer.mcpb` to `SHA256SUMS`. It refuses while the manifest's author or
repository URL is still an unfilled placeholder; `--allow-placeholders` is for
rehearsal builds only. The archive is not byte-reproducible yet, because
`mcpb pack` records file modification times.

Tests: the two Claude Desktop jest suites in `tests/unit/` (offline).
