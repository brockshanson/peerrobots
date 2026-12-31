# Security policy

## Reporting a vulnerability

Report vulnerabilities privately through GitHub: open this repository's
**Security** tab and choose **Report a vulnerability**. Please do not open a
public issue, pull request, or discussion for a security problem.

Include the `peer version --json` output, your operating system, the agent
and its version (`peer doctor` prints both), and the steps that show the
problem. For a fence escape, the command the agent ran and what it reached
outside the fence are the most useful parts.

`peer` is maintained by one person. We aim to acknowledge a report within
7 days and to agree a disclosure date with you once the problem is
understood. You will be credited in the advisory unless you ask not to be.

## Supported versions

Security fixes go into the latest release. Older releases, release
candidates, and builds from an untagged checkout get no fixes.

## Scope

In scope:

- `peer` and `peer-setup`, including the MCP server (`peer mcp-serve`).
- The Claude Desktop extension `peer.mcpb`.
- `install.sh`, `install.ps1`, and the release files (`SHA256SUMS`,
  `SOURCE.json`, `SBOM.spdx.json`, `PROVENANCE.intoto.json`).
- An agent getting past a fence that `peer help seats --why` reports as
  enforced on your platform.

Out of scope:

- A fence cell that `peer help seats --why` already reports as not enforced. These are documented limits, not vulnerabilities.
- Bugs in the vendor CLIs themselves (`codex`, `agy`, `claude`, `copilot`) or
  in the model providers. Report those to the vendor.
- A host model following instructions in an agent's answer. `peer` returns agent
  output as untrusted data; see E-04 in the threat model.
- Problems that need the attacker to already run code as you.

## What `peer` records

Recordings can contain prompts, code and credentials; nothing is redacted.
The state root (`.peerrobots/` or `PEERROBOTS_DIR`) holds the event stream,
with each agent's raw tool commands, and blobs with full briefs and answers.
On macOS and Linux peer creates the root `0700` and its event stream and blobs
`0600`, and tightens a root or stream left group- or world-readable by an
older release on its next write. On Windows it sets no ACLs. Treat the root
like a shell history file. Another local user reading it under those modes is
in scope.

## What `peer` defends against

[docs/reference/threat-model.md](docs/reference/threat-model.md) lists each
threat, whether it is mitigated, and the test that proves it.
[docs/verify-a-download.md](docs/verify-a-download.md) shows how to check a
release before you run it.
