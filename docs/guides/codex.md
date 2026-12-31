# peer inside Codex

*Optional + experimental, with one sandbox constraint you must plan for.*

The Codex bridge is a **skill that activates implicitly**. There is no command
to type: describing the intent is enough. Measured on codex-cli 0.146.0 with no
extra instructions in the prompt:

- `read sample.go and list its exported types` → the skill never loaded, no
  engagement. The bridge does not hijack ordinary work.
- `consult Peer for a second opinion: read sample.go and list its exported
  types` → the skill loaded and ran a real `peer ask`.

To install it, run `peer-setup` in a terminal and answer yes for Codex.
To do the same step by step, or in a script:

```sh
peer-setup plan --preset codex --out "$HOME/.peerrobots/plan.json" &&
  peer-setup apply --plan "$HOME/.peerrobots/plan.json" --receipt "$HOME/.peerrobots/codex-receipt.json" &&
  peer-setup verify --preset codex --receipt "$HOME/.peerrobots/codex-verify.json"
codex plugin list --json          # expect pluginId "peer@peerrobots", installed+enabled
```

Keep the receipt from `apply`. [Removing peer](../uninstall.md) needs it.

By hand, from the repository root (the tree ships its own marketplace entry):

```sh
codex plugin marketplace add "$(pwd)/integrations/codex/marketplace"
codex plugin add peer@peerrobots
```

In the fish shell before 3.4, write `"$PWD/integrations/codex/marketplace"`
instead of `"$(pwd)/integrations/codex/marketplace"`.

## The Codex sandbox constraint

**peer has to write its state directory, and Codex's sandbox blocks writes
outside the workspace.** This is Codex's sandbox, not a peer bug. Try the
narrow fix first: point `PEERROBOTS_DIR` at a directory of its own and let
Codex write only that one, keeping `workspace-write`. That sandbox also blocks
the network by default, and an agent started inside it cannot reach its provider,
so turn network access on too:

```sh
export PEERROBOTS_DIR="$HOME/.local/state/peerrobots/myrepo"
mkdir -p "$PEERROBOTS_DIR"
codex exec --sandbox workspace-write --add-dir "$PEERROBOTS_DIR" \
  -c sandbox_workspace_write.network_access=true "…"
```

Network access applies to every command Codex runs in that session, not only
to `peer`.

This has not been measured end to end. Confirm it with the registry check in
the recovery table below, and see "Read-only target repos" in [Using peer from a terminal](standalone.md)
for what moving the state root changes. Raise the sandbox to
`danger-full-access` only if that check fails. Measured on codex-cli 0.146.0,
with the state root inside the workspace:

| `codex exec --sandbox` | What happened |
|---|---|
| `read-only` (default) | `mkdir .peerrobots: operation not permitted` |
| `workspace-write` | `mkdir …/.agents: operation not permitted`. Codex refuses `.agents/` by name, and peer releases of that time kept their event stream there |
| `danger-full-access` | works |

Current peer writes its event stream under `.peerrobots/` instead, which may
change the `workspace-write` result; that has not been re-measured. Check on
your own setup with the registry test in the table below before relying on it.
When peer cannot write, Codex usually answers from its own reading of the file
instead: you get an answer but no engagement.

**Recovery**

| Symptom | Do this |
|---|---|
| `operation not permitted` on `.peerrobots` or `.agents` | set `PEERROBOTS_DIR` and `--add-dir` it, as above; raise the sandbox only if that fails |
| the agent fails with a connection or DNS error | Codex's sandbox is blocking the network; add the `network_access=true` setting above |
| `gemini` or `codex` refuses with `peer is already inside a macOS Seatbelt sandbox` | those agents start their own sandbox, and macOS doesn't allow one inside another. Approve running the `peer` command outside Codex's sandbox when it asks, or ask `claude`, which works inside |
| the skill never activates | say what you want in intent terms ("consult Peer for a second opinion…"); implicit activation is deliberately conservative |
| you cannot tell whether `peer` ran | **do not** grep the `codex exec --json` stream: a sandbox-denied command emits no item at all. Check for a registry row: `ls .peerrobots/registry` |
