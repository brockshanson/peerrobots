# What is stable and what is experimental

## Capability tiers

Each verb belongs to one tier.

| Tier | What it means | What is in it |
|---|---|---|
| **Core** | local commands; agent calls require that agent's CLI | `ask`, `hire` (recording it in Beads is optional), `promote`, `nudge`, `judge`, `status`, `result`, `receipt`, `events`, `watch`, `wait`, `ledger`, `ack`, `reap`, `trust`, `doctor`, `seat`, `role`, `access`, `team`, `version`, `bridge`, `plugin`, `mcp-serve`, `completion`, `help`, `install` (manual MCP registration guidance) |
| **Optional** | requires the named integration | `harness` (host hook entry points); Claude and Codex bridges (need those hosts) |
| **Experimental** | in the public **v1.1.0** release, still subject to change | `peer-setup` (`detect`/`plan`/`apply`/`verify`/`uninstall`) and everything that registers a bridge with a host |

Core gives you a local engagement record with no host integration and no
shared Beads issue ledger. JSON output is versioned by schema; see
[machine-readable output](json-output.md).

## Details

`promote` changes a local registry row to resumable; `nudge` resumes its captured
continuation. Neither needs Beads. `hire` recovery subcommands operate on existing
engagements. A new hire needs Beads only when you ask for tracking
([tracked work](../guides/tracked-work.md)). `install mcp` prints manual
registration guidance with an absolute command and names the `peer-setup` bridge
path. It performs no installation: normal invocation returns refusal (3), while
`--dry-run` previews successfully (0).

Things worth knowing before you plan:

- **`peer-setup` ships in v1.0.0.** It registers the Claude Code and Codex
  host bridges. The platform package includes both binaries.

- **The Gemini (`agy`) host bridge is staged, never installed.** `agy` has no
  plugin-install command peer could call, so `peer-setup` writes the files and
  says so rather than claiming a registration. The `gemini` *agent*
  (`peer ask gemini`) is unaffected and is core.
- **`peer-tui` is development-only.** It is not part of the release or
  installed by `make install`. Use `peer status` (and `--json`) as the read
  model.
- **`peer-setup detect` changes nothing, but by default it runs no host CLI
  either.** A host's presence comes from a PATH lookup and on-disk bridge
  evidence only; its version and plugin registration read "not probed".
  Pass `--probe` to also run that host's own `--version` and plugin-list
  commands — those are the HOST's commands, not peer's, and may write their
  own state (a config cache, CLI telemetry) and reach the network. `plan`
  always probes, because a frozen plan needs the machine's real state, and
  says so on stderr.
