# Seat cassettes

`replay` stands in for a vendor seat CLI so a driver's real argv and real
spawn environment reach a real process while nothing reaches a provider.
`internal/peer/cassette.Install` builds it, copies it in as `codex`,
`claude` or `copilot`, and puts a driver's `testdata/cassettes/` beside it.

Run: `go test -tags cassette -run Cassette ./internal/peer/driver/...`

A cassette is `NN-name.json`:

    {"argv": ["exec", "--json", "re:^cassette:slow"], "stdout_file": "ok.jsonl",
     "stderr_file": "", "exit": 0, "delay_ms": 30000}

Cassettes are tried in file-name order; the first whose every `argv`
pattern matches some argument plays (a literal matches exactly, `re:` is a
regexp). Each call is appended to `cassettes/calls.jsonl` with its argv and
the NAMES (never values) of its environment, so tests assert both which
cassette played and that the secrets allowlist held. A call no cassette
matches exits 97 and is logged as a miss: the `90-ask` cassettes pin the
driver's fence flags, so dropping one (say `--ignore-user-config`) fails the
test instead of silently replaying.

Every stdout is recorded from a real CLI, never synthesized: see each
driver's `testdata/README.md`. The codex signed-out pair was recorded on
fish 2026-12-08 against codex-cli 0.154.0 with an empty HOME and env, so no
credential existed to spend. The claude 2.1.258 refusal is a single JSON
object from before the closed-roster check and cannot play through the live
path; a stream-json refusal recording is still needed.
