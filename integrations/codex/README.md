# Codex bridge

This directory packages peer for OpenAI's local Codex surfaces. There are
three surfaces and two mechanisms, because Codex itself supports plugins in
some places and not others:

| Surface | Mechanism | Why |
|---|---|---|
| Codex CLI | `marketplace/peer` plugin (a local marketplace source) | the CLI loads plugins that bundle skills and MCP servers |
| Codex desktop app | the same `marketplace/peer` plugin | the desktop app shares the CLI's plugin mechanism |
| Codex IDE extension | `ide/`: a standalone skill plus MCP configuration | the IDE extension does not support plugins |

Every path is **local**: the bridge talks to the `peer` binary on `PATH` and
to the repository's `.peerrobots/` state. Hosted ChatGPT surfaces cannot reach
a local `peer` binary and are out of scope.

## What's in `marketplace/`

```
marketplace/
  .agents/plugins/marketplace.json     marketplace manifest: declares the marketplace
                                       and lists `peer`. Required (see Install).
  peer/
    .codex-plugin/plugin.json          plugin manifest (name, interface, skills/mcpServers pointers)
    .mcp.json                          stdio MCP server entry: command "peer", args ["mcp-serve"]
    .peerrobots/bridge-capability.json capability document; `peer-setup detect` reads it to
                                       recognise an installed peer bridge on any host
    skills/peer/SKILL.md               the skill: five intents, explicit and implicit
                                       activation, and where it stops
    skills/peer/agents/openai.yaml     explicit-activation UI metadata (display name, default prompt)
```

## Install (CLI and desktop app)

The easy path is `peer-setup`, which carries a copy of this tree inside its own
binary and needs no checkout:

```sh
peer-setup plan --preset codex --out "$HOME/.peerrobots/plan.json" &&
  peer-setup apply --plan "$HOME/.peerrobots/plan.json" --receipt "$HOME/.peerrobots/codex-receipt.json" &&
  peer-setup verify --preset codex --receipt "$HOME/.peerrobots/codex-verify.json"
```

If you edited this tree and want `peer-setup` to install your copy, pass
`--codex-tree <dir>` or set `$PEER_CODEX_TREE`.

### By hand, with Codex's plugin commands

```sh
codex plugin marketplace add /absolute/path/to/peer/integrations/codex/marketplace
codex plugin add peer@peerrobots
codex plugin list          # peer@peerrobots, installed + enabled
```

`marketplace add` writes a `[marketplaces.peerrobots]` stanza to
`~/.codex/config.toml`; `plugin add` copies the plugin into
`$CODEX_HOME/plugins/cache/peerrobots/peer/<version>/` and writes
`[plugins."peer@peerrobots"] enabled = true`. Measured on codex-cli 0.146.0.

**The marketplace manifest must be at an accepted path.** codex 0.146.0 accepts
a marketplace manifest at exactly four paths: `.agents/plugins/marketplace.json`,
`.agents/plugins/api_marketplace.json`, `.claude-plugin/marketplace.json`, and
`.cursor-plugin/marketplace.json`. `.codex-plugin/marketplace.json` is **not**
one of them, even though the plugin's own manifest lives in `.codex-plugin/`.
Without a manifest at an accepted path, both install routes fail with
`marketplace root does not contain a supported manifest`.

### By hand, editing `~/.codex/config.toml`

```toml
[marketplaces.peerrobots]
source_type = "local"
source = "/absolute/path/to/peer/integrations/codex/marketplace"

[plugins."peer@peerrobots"]
enabled = true
```

**These stanzas alone are not enough.** They register the marketplace (so
`codex plugin marketplace list` shows it) but copy nothing into the plugin
cache, so `codex plugin list` stays empty. Run `codex plugin add peer@peerrobots`
afterwards; it leaves your stanzas alone. Restarting Codex does not substitute
for that step.

### MCP server only

To register just the MCP server, with no skill, `peer install mcp --dry-run`
prints the registration block and the absolute `peer` path to use. It writes
nothing; add the block to your Codex configuration yourself.

## Update

Update the `peer` binary as usual; the plugin does not pin a `peer` version
and resolves `peer` on `PATH` at call time. To refresh the plugin files after a
peer release, re-run `peer-setup plan` and `apply`: apply replaces the installed
tree and re-registers the plugin. Codex CLI 0.146.0 has no
`codex plugin update`, and whether `codex plugin marketplace upgrade` refreshes
a local source's cached copy is unmeasured, so don't rely on it.

## Disable

```toml
[plugins."peer@peerrobots"]
enabled = false
```

The marketplace stays registered, but the skill and MCP server are inactive:
no `peer` process starts and implicit activation never fires. Nothing in
`.peerrobots/` is touched.

## Uninstall

`peer-setup uninstall --receipt <the apply receipt> --apply` reverses a
`peer-setup` install: it asks Codex to remove the plugin, confirms with
`codex plugin list`, then deletes the files.

By hand:

- **If `codex plugin add` ran** (the plugin-command path, or the config-edit
  path followed by `plugin add`): `codex plugin remove peer@peerrobots --json`
  removes the installed plugin and its version directory. It leaves the empty
  `$CODEX_HOME/plugins/cache/peerrobots/` directory and the
  `[marketplaces.peerrobots]` stanza; remove the stanza yourself if you no
  longer want the marketplace.
- **If only the config stanzas were added**, nothing was copied into the
  cache; removing the two stanzas is the whole uninstall.

## The IDE path

See [`ide/README.md`](ide/README.md). In short: the IDE extension has no
plugin mechanism, so the same skill directory installs standalone, and the
MCP server is registered with the block `peer install mcp --dry-run` prints.
