# Codex IDE path: standalone skill plus MCP configuration

The Codex IDE extension does not support plugins, so the plugin package in
`../marketplace/` can't be installed there. The same pieces install
separately: the skill directory, and an MCP server entry. Nothing is
duplicated; a skill is just a directory with a `SKILL.md`, and Codex reads the
same shape with or without a plugin around it.

## The skill

Use `../marketplace/peer/skills/peer/` as it is: it is already a standalone
skill directory (`SKILL.md` plus `agents/openai.yaml`). Copy or symlink it into
Codex's user skill directory:

```bash
ln -s /absolute/path/to/peer/integrations/codex/marketplace/peer/skills/peer \
      ~/.codex/skills/peer
```

Whether the IDE also reads a project-scoped `.codex/skills/` directory has not
been confirmed. The user-scoped location above is the one this package can
state with confidence.

## The MCP server

```bash
peer install mcp --dry-run      # prints the registration block and the absolute peer path
```

It writes nothing. Add the printed `[mcp_servers.peer]` block to
`~/.codex/config.toml` yourself, using the absolute `peer` path it names (the
IDE may not see your shell `PATH`).

## Why there is no IDE-specific `.mcp.json`

The plugin package's `../marketplace/peer/.mcp.json` is Codex's plugin-scoped
MCP declaration. It only takes effect when the plugin is registered, which the
IDE cannot do. A second, IDE-specific copy would create two registrations of
the same server name (`peer`) through two mechanisms that don't know about each
other, so the IDE path uses the one registration block above.
