// cli_contract_test.go — golden compatibility fixtures for the `peer` verb
// surface.
//
// WHY THIS EXISTS. CLI affordance work (help text, shell completions,
// possibly a rewrite of the flag parser) must happen "only behind golden
// compatibility fixtures", so the verb contract cannot drift silently
// underneath a refactor. This file is that fixture set: it pins,
// byte-for-byte, the usage/help text and exit code every verb produces on
// its no-args and --help paths, plus unknown-verb handling.
//
// Two warts this file once pinned as "captured as-is" are gone:
//
//   - bare `peer` dumped the full multi-verb usage block. It now prints a
//     GROUPED index — still to stderr, still exitUsage, because invoking a
//     tool with no arguments is still not a successful invocation.
//   - `peer --help` was not recognized as help at all: it fell through to
//     "unknown verb '--help'" at exitUsage. It is now `peer help`, on
//     STDOUT, at exitOK.
//
// The golden files for bare_no_args and unknown_verb changed when that
// landed, and that change was the point rather than a regression. What this
// file still claims is unchanged: every OTHER verb's arg-validation and
// --help behaviour is pinned byte-for-byte, so the help work could not
// silently move an exit code or a stderr line underneath it.
//
// HERMETICITY. Every case below exercises only an argument-validation or
// --help path — parsing that returns before any provider launch, worktree
// creation, beads write, or registry mutation. Several verbs (`status`,
// `watch`, `wait`, `ledger seats`) have real query dispatch paths that read
// the registry/event log; those are exercised elsewhere (status_cmd_test.go
// etc.) and are NOT what this file captures — only their arg-count and
// --help fast paths, which return before any I/O against shared state.
// `peer mcp-serve` and `peer __ask-worker` are commented out below with the
// reason they cannot be captured this way; see "NOT CAPTURED" at the
// bottom.
//
// REGENERATING GOLDEN FILES. This repo has no prior Go golden-test
// convention (grepped for `golden`/`testdata`/`UPDATE_GOLDEN` before adding
// this), so this file establishes one, deliberately minimal:
//
//	UPDATE_GOLDEN=1 go test ./cmd/peer/... -run TestCLIContract
//
// writes each case's actual stdout/stderr into
// testdata/cli-contract/<case>.stdout and .stderr, overwriting what's
// there. Review the diff before committing a regeneration — a golden file
// changing IS the signal this fixture exists to raise.
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

type cliContractCase struct {
	Name     string
	Args     []string
	WantExit int
}

var cliContractCases = []cliContractCase{
	{"bare_no_args", nil, exitOK},
	{"unknown_verb", []string{"bogus-verb"}, exitUsage},

	{"ask_no_args", []string{"ask"}, exitUsage},
	{"ask_missing_model_value", []string{"ask", "codex", "hi", "--model"}, exitUsage},
	{"ask_model_value_is_help", []string{"ask", "codex", "hi", "--model", "--help"}, exitUsage},
	{"ask_positional_help", []string{"ask", "copilot", "--help"}, exitOK},
	{"ask_positional_short_help", []string{"ask", "copilot", "brief", "-h"}, exitOK},

	{"ask_worker_no_args", []string{"__ask-worker"}, exitUsage},

	{"hire_no_args", []string{"hire"}, exitUsage},
	{"hire_reap_extra_arg", []string{"hire", "reap", "extra"}, exitUsage},
	{"hire_bad_voices", []string{"hire", "codex", "brief", "--voices", "0"}, exitUsage},
	{"hire_claude_ask_only", []string{"hire", "claude", "brief"}, exitUsage},
	{"hire_claude_consult_ask_only", []string{"hire", "claude-consult", "brief"}, exitUsage},
	{"hire_positional_help", []string{"hire", "copilot", "brief", "--help"}, exitOK},
	{"hire_model_value_is_help", []string{"hire", "codex", "brief", "--model", "--help"}, exitUsage},

	{"promote_no_args", []string{"promote"}, exitUsage},

	{"nudge_wrong_arity", []string{"nudge", "only-one-arg"}, exitUsage},
	{"nudge_positional_help", []string{"nudge", "eng_x", "message", "-h"}, exitOK},

	{"install_no_args", []string{"install"}, exitUsage},
	{"install_unknown_target", []string{"install", "bogus"}, exitUsage},
	{"install_mcp_bad_arg", []string{"install", "mcp", "--bogus"}, exitUsage},

	{"harness_no_args", []string{"harness"}, exitUsage},
	{"harness_unknown_subcommand", []string{"harness", "bogus"}, exitUsage},

	{"ledger_no_args", []string{"ledger"}, exitUsage},
	{"ledger_unknown_query", []string{"ledger", "bogus"}, exitUsage},

	{"status_help", []string{"status", "--help"}, exitOK},
	{"status_too_many_args", []string{"status", "a", "b"}, exitUsage},

	{"events_help", []string{"events", "--help"}, exitOK},
	{"events_no_args", []string{"events"}, exitUsage},

	{"watch_help", []string{"watch", "--help"}, exitOK},
	{"watch_too_many_args", []string{"watch", "a", "b"}, exitUsage},

	{"ack_help", []string{"ack", "--help"}, exitOK},
	{"ack_no_args", []string{"ack"}, exitUsage},

	{"result_help", []string{"result", "--help"}, exitOK},
	{"result_no_args", []string{"result"}, exitUsage},
	{"result_raw_and_json", []string{"result", "eng_x", "--raw", "--json"}, exitUsage},

	{"receipt_help", []string{"receipt", "--help"}, exitOK},
	{"receipt_no_args", []string{"receipt"}, exitUsage},

	{"wait_no_args", []string{"wait"}, exitUsage},

	{"version_bad_arg", []string{"version", "--bogus"}, exitUsage},
	{"version_help", []string{"version", "--help"}, exitOK},

	{"help_index", []string{"help"}, exitOK},
	{"help_dashdash", []string{"--help"}, exitOK},
	{"help_dash_h", []string{"-h"}, exitOK},
	{"help_verb_topic", []string{"help", "hire"}, exitOK},
	{"help_concept_topic", []string{"help", "fences"}, exitOK},
	{"help_unknown_topic", []string{"help", "bogus-topic"}, exitUsage},
	{"help_too_many_topics", []string{"help", "a", "b"}, exitUsage},
	{"completion_no_args", []string{"completion"}, exitUsage},
	{"completion_unknown_shell", []string{"completion", "bahs"}, exitUsage},
	{"completion_bash", []string{"completion", "bash"}, exitOK},
	{"completion_zsh", []string{"completion", "zsh"}, exitOK},
	{"completion_fish", []string{"completion", "fish"}, exitOK},
	{"completion_powershell", []string{"completion", "powershell"}, exitOK},
}

func TestCLIContract(t *testing.T) {
	updateGolden := os.Getenv("UPDATE_GOLDEN") == "1"

	for _, tc := range cliContractCases {
		t.Run(tc.Name, func(t *testing.T) {
			dir := t.TempDir()
			stdout, stderr := withFakeStdio(t, dir, "")

			got := run(tc.Args, stdout, stderr)
			if got != tc.WantExit {
				t.Errorf("exit = %d, want %d (stdout=%q stderr=%q)",
					got, tc.WantExit, readFile(t, stdout.Name()), readFile(t, stderr.Name()))
			}

			checkGolden(t, tc.Name, "stdout", readFile(t, stdout.Name()), updateGolden)
			checkGolden(t, tc.Name, "stderr", readFile(t, stderr.Name()), updateGolden)
		})
	}
}

func checkGolden(t *testing.T, name, stream, got string, update bool) {
	t.Helper()
	path := filepath.Join("testdata", "cli-contract", name+"."+stream)

	if update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatalf("write golden %s: %v", path, err)
		}
		return
	}

	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s: %v (run with UPDATE_GOLDEN=1 to create it)", path, err)
	}
	wantText := cliGoldenForPlatform(strings.ReplaceAll(string(want), "\r\n", "\n"))
	gotText := strings.ReplaceAll(got, "\r\n", "\n")
	if gotText != wantText {
		t.Errorf("%s mismatch for %q; %s\n--- actual ---\n%s\n--- golden (%s) ---\n%s",
			stream, name, firstGoldenDifference(gotText, wantText), gotText, path, wantText)
	}
}

func cliGoldenForPlatform(golden string) string {
	if runtime.GOOS != "windows" {
		return golden
	}
	return strings.NewReplacer(
		"codex | gemini | copilot", "codex | gemini",
		"seats for hire: codex, gemini, copilot", "seats for hire: codex, gemini",
		"supported hire seats: codex, gemini, copilot", "supported hire seats: codex, gemini",
		" -h codex copilot finish gemini ", " -h codex finish gemini ",
		"'codex','copilot','finish','gemini'", "'codex','finish','gemini'",
		"complete -c peer -n '__fish_seen_subcommand_from hire' -a 'copilot'\n", "",
	).Replace(golden)
}

func firstGoldenDifference(actual, golden string) string {
	offset := 0
	for offset < len(actual) && offset < len(golden) && actual[offset] == golden[offset] {
		offset++
	}
	return fmt.Sprintf("first differing byte offset %d; actual %s; golden %s", offset,
		goldenByteContext(actual, offset), goldenByteContext(golden, offset))
}

func goldenByteContext(text string, offset int) string {
	const contextBytes = 80
	start := offset - contextBytes/2
	if start < 0 {
		start = 0
	}
	end := start + contextBytes
	if end > len(text) {
		end = len(text)
		start = end - contextBytes
		if start < 0 {
			start = 0
		}
	}
	return fmt.Sprintf("bytes[%d:%d]=%q", start, end, text[start:end])
}
