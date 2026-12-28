# 0004. Provider-mediated egress is fenced by omitting the tool

## Context

A seat's web tool (for example codex `web_search` or gemini
`read_url_content`) fetches from the provider's infrastructure over the same
connection the model call itself uses. A process-boundary network deny
cannot stop it: a wrapper permissive enough to let the seat reach its model
is permissive enough to let the tool fetch, and a stricter wrapper kills the
whole turn.

## Decision

The mediated half of `net` is enforced by capability omission: the tool is
never offered to the model. The claude driver passes a closed tool roster
(`--tools=Read,Glob,Grep` with `--strict-mcp-config --restricted`) rather
than a denylist, so excluded tools are absent from the tool schema rather
than refused at call time. The codex driver passes the top-level
`-c web_search="disabled"` (the `[tools] web_search` key is parsed and
ignored by codex). The gemini driver selects a driver-authored agent whose
`tools:` list excludes the web tools.

Verdicts on this lever come from forced-dispatch probes that attempt the
tool and observe its absence, never from the model's own description of
its toolset.

Capture the Codex request before generation with a real capability
catalog. An empty catalog could hide the tool even in the control.
Because a catalog request uses provider authentication, require its
separate network opt-in even if floor requires fence probes.

## Consequences

The mechanism depends on each vendor exposing a lever, and residue remains
per seat (a denylist of one tool on codex, inherited MCP servers). Each
driver's sub-claim detail names its residue. The local half of `net` is a
separate problem, handled by sandboxing at the process boundary.

## Gemini agent selection evidence

On 2026-09-23, the agy 1.2.7 probe reached permission-layer denial even
though the driver verified its own agent files and argv. On 2026-10-06,
the agy 1.3.0 rerun corrected two driver errors. A colon in the agent
description must be quoted or invalid YAML silently selects the default
agent. The allowlist uses the tool name `run_command`, while the permission
action is named `command`. The controlled rerun found the requested web tool
absent. The mediated claim was raised on 2026-10-08 after forced dispatches
covered every available web path. A permission denial establishes that
the tool was bound and dispatch reached the permission layer.

The driver writes its custom agent underneath the directory passed as
`--add-dir` for both invoke and resume. For an ask, that is driver-owned
scratch space. For a hire, it is the engagement worktree. Matching the
directory ID, frontmatter name, and argv proves what the driver supplied.
The forced-dispatch probe establishes which capability the vendor loaded.

## Additional tool sources

Codex's hosted web switch covers the built-in web declaration. The
ChatGPT apps MCP server exposes a separate hosted search tool. A live
probe on Codex CLI 0.149.1 on 2026-10-12 reached that tool with the
built-in search disabled. With apps disabled, two forced attempts recorded
no tool call. The request-capture fixture was blind to that server because
it connected separately from the model endpoint. The driver also turns
off default-on image, plugin, connector-discovery, and dependency-install
features that would otherwise add capabilities or reach out during setup.

For Claude, withholding shell tools and suppressing ambient hooks are
both needed for the ledger claim. The first closes model-driven shell
access. The second prevents a configured startup hook from acting before
the model receives its roster. Managed-policy hooks are outside the
measured suppression. Strict MCP configuration closes inherited server
declarations. An empty stream supplies no roster evidence. The
first-record roster check confirms actual
capabilities on the streaming path.

## Streaming roster evidence

The first Claude stream frame must be a valid system/init with the exact
expected tool roster and an empty MCP server list. Startup hooks can act
before init, so a later matching frame cannot establish startup custody.
A mismatch terminates the child and owns classification. Early process
or stream failure without a frame supplies invocation evidence only.
Keep already captured stderr and partial output for diagnosis.

A Gemini omission probe needs a default-agent control that reaches
mediated egress under the same permissive grant. Agent fallback,
malformed output and missing control evidence limit the claim.

For the default-agent control, disable omission before the first launch.
The agy 1.3.3 rerun on 2026-10-14 observed a headless auto-denial of the
URL tool itself. A successful mediated fetch, a tool denial and an early
file-read failure establish different observation boundaries.
