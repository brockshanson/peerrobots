# Claude telemetry: synthetic documented stream

Date: 2026-10-17. Attribution: GPT-6-based Codex, reasoning effort unavailable, Codex desktop app. Recipient: offline driver tests and future fixture maintainers.

`documented.jsonl` is handwritten synthetic data, **not a provider capture**. No model, CLI account or live seat was invoked to produce it. IDs, content, usage and cost are invented test values. It combines documented message/block structures with the existing driver's measured closed-roster init shape; it does not establish compatibility with a new installed CLI version.

The primary [programmatic CLI documentation](https://code.claude.com/docs/en/headless#stream-responses) documents newline-delimited stream-json. The primary [streaming SDK documentation](https://code.claude.com/docs/en/agent-sdk/streaming-output#message-flow), read on 2026-10-17, documents complete assistant content blocks before final result, with partial `stream_event` records available only when enabled. The primary [tool call documentation](https://platform.claude.com/docs/en/agents-and-tools/tool-use/handle-tool-calls) specifies tool_use ID/name/input and user tool_result linkage. These sources describe the protocol; this fixture exercises an implementation of it.

This driver observes complete assistant text blocks and the closed Read/Glob/Grep tool pairs incrementally. It does not request token deltas. Text and tool-result bodies become hashes and byte lengths, not control-plane prose. Tool-result evidence hashes the content field’s raw JSON encoding, not decoded text, and is not a retrieval pointer; raw capture/envelope parsing remains separate. Unknown records count as unmatched, partial/nested/system/result records as skipped. Orphan results do not invent tool identity. Streaming is off by default and opt-in through EnableTelemetry; legacy injected runners that lack the optional streaming interface remain buffered.

## Validation

Offline mapper, chunked reader and spawned fake CLI tests exercise these records. The fake CLI waits for a telemetry event before it exits, proving observation precedes completion. Gate rejection and off/nil controls retain the prior transport and fence behavior.

## Sanity-check

Synthetic evidence proves parser behavior against these documented shapes. It is not a live installed-seat rehearsal or evidence that every future CLI shape is covered. No roster or invocation flag was widened.
