# mcp-host-probe

`stub.py` is a stdio MCP server that writes every JSON-RPC frame it receives
or sends to `$samp0188_LOG` (JSONL, with a monotonic `t`). It has one tool,
`sleep(seconds)`. Use it to see what an MCP host actually sends, for example
whether it sends `notifications/cancelled` when its own tool timeout fires.
It calls no model; the host's own turn is the only quota spent.

Results and their consequences are in `docs/reference/peer-mcp-protocol.md`,
"Host timeouts and cancels, measured".

## Positive control first

Prove that the stub logs a mid-call cancel before trusting a "no cancel" result:

```bash
export samp0188_LOG="$TMPDIR/selftest.log"
{ printf '%s\n' \
  '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}' \
  '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"sleep","arguments":{"seconds":5}}}' \
  '{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":2,"reason":"test"}}'; sleep 2; } \
  | python3 scripts/mcp-host-probe/stub.py
grep -c cancel_observed_for "$samp0188_LOG"   # expect 1, and no response for id 2
```

## Host legs

Run each leg from an empty scratch directory. Record the host version
(`claude --version`, `codex --version`) next to the result.

**Claude Code, hard timeout.** Write a config:

```json
{"mcpServers":{"probe":{"type":"stdio","command":"python3","args":["/abs/path/stub.py"],"env":{"samp0188_LOG":"/abs/path/cc.log"}}}}
```

Then run:

```bash
MCP_TOOL_TIMEOUT=10000 claude -p 'Call the probe sleep tool once with seconds=30. Do not retry.' --model haiku --mcp-config cc.json --strict-mcp-config --allowedTools mcp__probe__sleep < /dev/null
```

**Claude Code, default.** Run the same command without `MCP_TOOL_TIMEOUT`, with
`seconds` set above the idle timeout you are testing (1800 s for stdio).

**Codex.**

```bash
codex exec --skip-git-repo-check --json -m gpt-5.6-luna -s read-only \
  -c 'mcp_servers.probe.command="python3"' -c 'mcp_servers.probe.args=["/abs/path/stub.py"]' \
  -c 'mcp_servers.probe.env={samp0188_LOG="/abs/path/cx.log"}' -c mcp_servers.probe.tool_timeout_sec=10 \
  'Call the probe sleep tool once with seconds=30. Do not retry.' < /dev/null
```

Leave out `tool_timeout_sec` to test the default.

**User Stop.** Start the host's interactive UI with the same server, ask for
`seconds=300`, wait until `tools/call` appears in the log, then press Esc. A
detached `tmux` session with `send-keys Escape` works for both CLIs. Name
the tool explicitly in the prompt; the Codex TUI did not find it otherwise.

## Reading a log

```bash
grep -E 'tools/call|notifications/cancelled|signal|stdin_eof' cc.log
```

A cancel shows as an `in` frame with `notifications/cancelled` and its
`reason`. A host that gives up silently shows no such frame, only a
`signal` note when it shuts the server down.
