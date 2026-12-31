package main

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/mattn/go-runewidth"
	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/findings"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultjson"
)

func TestModelProvenanceNamesTheSeatsOwnRecord(t *testing.T) {
	t.Setenv("COLUMNS", "")
	obs := "gpt-6.1-terra"
	for source, want := range modelSources {
		s := source
		var b bytes.Buffer
		writeModelProvenance(&b, "peer: ", envelope.Model{Requested: obs, Observed: &obs, Verification: envelope.Observed, Source: &s})
		got := b.String()
		if !strings.Contains(got, want) || !strings.Contains(got, "not an independent check") || !strings.HasPrefix(got, "peer: ") {
			t.Errorf("%s: %q", source, got)
		}
		if len(got) > 81 {
			t.Errorf("%s: %d columns, wider than an 80-column terminal: %q", source, len(got)-1, got)
		}
	}
	t.Setenv("COLUMNS", "48")
	src := "rollout_turn_context"
	var narrow bytes.Buffer
	writeModelProvenance(&narrow, "peer: ", envelope.Model{Requested: obs, Observed: &obs, Verification: envelope.Observed, Source: &src})
	for _, line := range strings.Split(strings.TrimRight(narrow.String(), "\n"), "\n") {
		if len(line) > 48 {
			t.Errorf("48 columns: %q is %d wide", line, len(line))
		}
	}
	if got := strings.Join(strings.Fields(narrow.String()), " "); got != "peer: observed: from codex's own session log, not an independent check" {
		t.Errorf("48 columns: wrapped text changed: %q", got)
	}
	var b bytes.Buffer
	writeModelProvenance(&b, "peer: ", envelope.UnverifiedModel("m"))
	if b.Len() != 0 {
		t.Fatalf("unverified model printed provenance: %q", b.String())
	}
	unknown := "new_place"
	writeModelProvenance(&b, "peer: ", envelope.Model{Requested: obs, Observed: &obs, Verification: envelope.Observed, Source: &unknown})
	if !strings.Contains(b.String(), "the agent's own new_place") {
		t.Fatalf("unknown source: %q", b.String())
	}
}

func TestFileNameShowsWhatATerminalWouldObey(t *testing.T) {
	for in, want := range map[string]string{
		"docs/ünï code.md":      "docs/ünï code.md",
		"a\x1b[2K\rb":           `a\x1b[2K\rb`,
		"a\nfiles  none":        `a\nfiles  none`,
		"exe\u202egnp.sh":       `exe\u202egnp.sh`,
		"x\u2066y\u200bz\u2028": `x\u2066y\u200bz\u2028`,
	} {
		if got := fileName(in); got != want {
			t.Errorf("fileName(%q) = %q, want %q", in, got, want)
		}
	}
	if got := terminalSafe("a\u202eb\x1b[31mc"); got != "abc" {
		t.Errorf("terminalSafe = %q", got)
	}
}

func TestFindingsHumanFitsNarrowTerminals(t *testing.T) {
	file, l1, l2 := "internal/fetch/retry.go", 42, 57
	long := "internal/peer/driver/codex/some/deeply/nested/package/with/a/long/name/retry.go"
	doc := findings.Document{Status: findings.StatusParsed, Findings: []findings.Finding{
		{Severity: "high", File: &file, Line: &l1, Claim: "a cancelled request is retried 3 more times"},
		{Severity: "medium", File: &file, Line: &l2, Claim: "backoff has no jitter; callers retry together"},
		{Severity: "info", Claim: "no file attached to this one"},
		{Severity: "low", File: &long, Line: &l1, Claim: "see https://example.invalid/a/very/long/path/that/does/not/fit/in/forty/columns", Evidence: "the loop re-enters when ctx.Err() != nil", Confidence: "high"},
	}}
	for _, width := range []int{80, 60, 40} {
		var b bytes.Buffer
		writeFindingsHuman(&b, "peer result: ", doc, width)
		out := b.String()
		for _, want := range []string{"peer result: 4 findings", "high    internal/fetch/retry.go:42", "medium  internal/fetch/retry.go:57", "info    (no file)", "(high confidence) the loop"} {
			if !strings.Contains(out, want) {
				t.Errorf("width %d: missing %q in\n%s", width, want, out)
			}
		}
		for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
			if n := runewidth.StringWidth(line); n > width {
				t.Errorf("width %d: line is %d wide: %q", width, n, line)
			}
		}
		if !strings.Contains(strings.ReplaceAll(out, "\n", ""), "deeply/nested") || !strings.Contains(strings.Join(strings.Fields(strings.ReplaceAll(out, "\n          ", "")), " "), long+":42") {
			t.Errorf("width %d: long path not kept whole across its broken lines:\n%s", width, out)
		}
		if got := strings.Join(strings.Fields(out), " "); !strings.Contains(got, "a cancelled request is retried 3 more times") {
			t.Errorf("width %d: claim text lost in wrapping:\n%s", width, out)
		}
	}
	var one bytes.Buffer
	writeFindingsHuman(&one, "peer result: ", findings.Document{Status: findings.StatusParsed, Findings: doc.Findings[:1]}, 80)
	if !strings.HasPrefix(one.String(), "peer result: 1 finding\n") {
		t.Fatalf("singular: %q", one.String())
	}
}

func TestResultFindingsPrintsHumanListBesideJSON(t *testing.T) {
	answer := "ok\n```json\n{\"findings\": [{\"severity\": \"low\", \"file\": \"a.go\", \"line\": 2, \"claim\": \"c\"}]}\n```\n"
	resultFixture(t, "eng_findings_human", registry.StateIdle, fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: answer})
	code, doc, stderr := findingsRun(t, "eng_findings_human")
	if code != exitOK || len(doc.Findings) != 1 {
		t.Fatalf("exit=%d %+v", code, doc)
	}
	if !strings.Contains(stderr, "peer result: 1 finding\n  low  a.go:2\n") {
		t.Fatalf("stderr has no human list: %q", stderr)
	}
}

func TestAdmissionWindowInPlainWords(t *testing.T) {
	for seconds, want := range map[int]string{3600: "this hour", 86400: "today", 600: "per 600s"} {
		if got := admissionWindow(seconds); got != want {
			t.Errorf("admissionWindow(%d) = %q, want %q", seconds, got, want)
		}
	}
}

func TestAskPrintsFindingsListAfterAnswer(t *testing.T) {
	t.Setenv("COLUMNS", "")
	root := t.TempDir()
	t.Setenv("PEER_BLOB_ROOT", root)
	answer := "ok\n```json\n{\"findings\": [{\"severity\": \"high\", \"file\": \"a.go\", \"line\": 7, \"claim\": \"c\"}]}\n```\n"
	ref, err := blob.Write(root, []byte(answer))
	if err != nil {
		t.Fatal(err)
	}
	result := &engage.AskResult{EngagementID: "eng_x", Envelope: &envelope.Envelope{Turn: 1, Response: &envelope.Response{SHA256: ref.SHA256, BlobPath: ref.Path, Bytes: ref.Bytes}}}
	f, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	writeAskFindings(f, result)
	got := readFile(t, f.Name())
	if !strings.Contains(got, "peer ask: 1 finding\n  high  a.go:7\n") {
		t.Fatalf("ask --findings did not print the list: %q", got)
	}
}

func TestAskReceiptLinesOnlyOffATerminal(t *testing.T) {
	for _, tty := range []bool{false, true} {
		orig := isTerminal
		isTerminal = func(*os.File) bool { return tty }
		_, out, errout, _ := askJSONHarness(t, "success")
		code := runAsk([]string{"codex", "fixture request"}, out, errout)
		isTerminal = orig
		if code != exitOK {
			t.Fatalf("tty=%v: exit %d", tty, code)
		}
		stderr := readFile(t, errout.Name())
		if got := strings.Contains(stderr, "success, turn 1, delegation dlg_"); got == tty {
			t.Fatalf("tty=%v: stable receipt line present=%v:\n%s", tty, got, stderr)
		}
		if tty && !strings.Contains(stderr, "codex  ") {
			t.Fatalf("terminal headline missing:\n%s", stderr)
		}
	}
}

func TestAskHumanBudgetOrderingFollowsOutcome(t *testing.T) {
	for _, tc := range []struct {
		name, mode, result string
		code               int
		budgetAfterResult  bool
	}{
		{name: "success", mode: "success", result: "answer:fixture", code: exitOK, budgetAfterResult: true},
		{name: "refusal", mode: "provider-refusal", result: "peer ask: provider_refused", code: exitRefused},
		{name: "failure", mode: "provider-failure", result: "peer ask: fixture_provider_error", code: exitProviderFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, _, _ = askJSONHarness(t, tc.mode)
			t.Setenv("PEER_ASK_LIMIT", "off")
			combined, err := os.CreateTemp(t.TempDir(), "ask-output")
			if err != nil {
				t.Fatal(err)
			}
			defer combined.Close()

			if code := runAsk([]string{"codex", "fixture"}, combined, combined); code != tc.code {
				t.Fatalf("runAsk exit=%d, want %d", code, tc.code)
			}
			if err := combined.Sync(); err != nil {
				t.Fatal(err)
			}
			output := readFile(t, combined.Name())
			budgetAt := strings.Index(output, "peer: ask admission off")
			resultAt := strings.Index(output, tc.result)
			if budgetAt < 0 || resultAt < 0 {
				t.Fatalf("missing budget or result output: %q", output)
			}
			if got := resultAt < budgetAt; got != tc.budgetAfterResult {
				t.Fatalf("budget-after-result=%v, want %v: %q", got, tc.budgetAfterResult, output)
			}
		})
	}
}

func TestWrappedLinesNeverSplitAnID(t *testing.T) {
	id := "eng_01m9bs0gn7ghxwdgvkxkf9m16e"
	for _, width := range []int{80, 48, 42, 40} {
		var b bytes.Buffer
		writeWrapped(&b, "peer: result: ", id+" turn=1 seat=codex verb=ask state=idle status=success", width)
		out := b.String()
		if !strings.Contains(out, id) {
			t.Errorf("width %d: id split across lines:\n%s", width, out)
		}
		for _, line := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
			if n := runewidth.StringWidth(line); n > width {
				t.Errorf("width %d: %q is %d wide", width, line, n)
			}
		}
	}
}

func TestWideGlyphsFitTerminalColumns(t *testing.T) {
	for _, tc := range []struct {
		name, text string
	}{
		{name: "CJK", text: strings.Repeat("界", 41)},
		{name: "emoji", text: strings.Repeat("🙂", 41)},
		{name: "CJK words", text: strings.Repeat("界", 25) + " " + strings.Repeat("界", 25)},
		{name: "emoji words", text: strings.Repeat("🙂", 25) + " " + strings.Repeat("🙂", 25)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := tc.text
			if got := runewidth.StringWidth(text); got <= 80 {
				t.Fatalf("test input is only %d columns wide", got)
			}

			var wrapped bytes.Buffer
			writeWrapped(&wrapped, "peer: ", text, 80)
			for _, line := range strings.Split(strings.TrimRight(wrapped.String(), "\n"), "\n") {
				if got := runewidth.StringWidth(line); got > 80 {
					t.Fatalf("writeWrapped overflowed 80 columns (%d): %q", got, line)
				}
			}

			lines := wrapWords(text, 80)
			if got, want := strings.ReplaceAll(strings.Join(lines, ""), " ", ""), strings.ReplaceAll(text, " ", ""); got != want {
				t.Fatalf("wrapWords changed non-whitespace content: got %q, want %q", got, want)
			}
			for _, line := range lines {
				if got := runewidth.StringWidth(line); got > 80 {
					t.Fatalf("wrapWords overflowed 80 columns (%d): %q", got, line)
				}
			}
		})
	}
}

func TestAskFindingsSaysWhenTheAnswerIsUnreadable(t *testing.T) {
	t.Setenv("PEER_BLOB_ROOT", t.TempDir())
	result := &engage.AskResult{EngagementID: "eng_x", Envelope: &envelope.Envelope{Turn: 1, Response: &envelope.Response{SHA256: strings.Repeat("0", 64), BlobPath: "missing", Bytes: 3}}}
	f, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	writeAskFindings(f, result)
	if got := readFile(t, f.Name()); !strings.Contains(got, "findings unavailable") {
		t.Fatalf("an unreadable answer was skipped silently: %q", got)
	}
}

func TestOutputWidthFollowsTheTerminal(t *testing.T) {
	origTTY, origWidth := isTerminal, terminalWidth
	defer func() { isTerminal, terminalWidth = origTTY, origWidth }()
	t.Setenv("COLUMNS", "")
	isTerminal = func(*os.File) bool { return true }
	for reported, want := range map[int]int{120: 120, 60: 60, 20: 40, 0: 80} {
		n := reported
		terminalWidth = func(*os.File) (int, error) { return n, nil }
		if got := outputWidth(); got != want {
			t.Errorf("terminal %d columns: outputWidth = %d, want %d", reported, got, want)
		}
	}
	t.Setenv("COLUMNS", "50")
	if got := outputWidth(); got != 50 {
		t.Errorf("COLUMNS=50 must win over the terminal: got %d", got)
	}
	t.Setenv("COLUMNS", "")
	isTerminal = func(*os.File) bool { return false }
	if got := outputWidth(); got != 80 {
		t.Errorf("off a terminal: outputWidth = %d, want 80", got)
	}
}

func TestTerminalSafeRemovesWhatATerminalWouldObey(t *testing.T) {
	for name, tc := range map[string][2]string{
		"plain text":                          {"tab\tand é 漢字 🎉\n", "tab\tand é 漢字 🎉\n"},
		"color":                               {"\x1b[1;31mred\x1b[0m", "red"},
		"clipboard write":                     {"a\x1b]52;c;eA==\x07b", "a]52;c;eA==b"},
		"unterminated title swallows nothing": {"a\x1b]0;title\nstill here", "a]0;title\nstill here"},
		"cursor movement":                     {"a\x1b[2K\x1b[1Ab", "ab"},
		"rebuilt sequence":                    {"\x1b\x1b[0m[31mx", "[31mx"},
		"C1 CSI":                              {"a\u009b31mb", "a31mb"},
		"raw C1 byte":                         {"a\x9b31mb", "a\ufffd31mb"},
		"split C1":                            {"a\xc2\x1b[0m\x9bb", "ab"},
		"carriage return":                     {"rm -rf x\rls", "rm -rf x\nls"},
		"windows newline":                     {"a\r\nb", "a\nb"},
		"backspace and DEL":                   {"ab\b\x7fc", "abc"},
	} {
		if got := terminalSafe(tc[0]); got != tc[1] {
			t.Errorf("%s: terminalSafe(%q) = %q, want %q", name, tc[0], got, tc[1])
		}
	}
}

const hostileAnswer = "ok\x1b]52;c;eA==\x07\x1b[2K done\n"

func setTerminal(t *testing.T, tty bool) {
	t.Helper()
	orig := isTerminal
	isTerminal = func(*os.File) bool { return tty }
	t.Cleanup(func() { isTerminal = orig })
}

func checkSeatText(t *testing.T, name string, tty bool, got string) {
	t.Helper()
	if hostile := strings.ContainsAny(got, "\x1b\x07"); hostile == tty {
		t.Errorf("%s: terminal=%v, control codes present=%v: %q", name, tty, hostile, got)
	}
	if !strings.Contains(got, "ok") || !strings.Contains(got, "done") {
		t.Errorf("%s: terminal=%v lost the text around the codes: %q", name, tty, got)
	}
}

func TestAnswersReachATerminalWithoutControlCodes(t *testing.T) {
	for _, tty := range []bool{true, false} {
		setTerminal(t, tty)
		_, out, errout, _ := askJSONHarness(t, "success")
		if code := runAsk([]string{"codex", hostileAnswer}, out, errout); code != exitOK {
			t.Fatalf("ask: exit=%d stderr=%s", code, readFile(t, errout.Name()))
		}
		checkSeatText(t, "ask", tty, readFile(t, out.Name()))

		resultFixture(t, "eng_hostile", registry.StateIdle, fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: hostileAnswer})
		_, stdout, _ := resultRun(t, "eng_hostile")
		checkSeatText(t, "result", tty, stdout)
		if _, raw, _ := resultRun(t, "eng_hostile", "--raw"); raw != hostileAnswer {
			t.Errorf("result --raw: terminal=%v changed the bytes: %q", tty, raw)
		}
	}
}

func TestSeatErrorsAndFindingsReachATerminalWithoutControlCodes(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	file := hostileAnswer
	doc := findings.Document{Status: findings.StatusParsed, Findings: []findings.Finding{{Severity: "low", File: &file, Claim: hostileAnswer, Evidence: hostileAnswer}}}
	for _, tty := range []bool{true, false} {
		setTerminal(t, tty)
		for name, write := range map[string]func(*os.File){
			"finding": func(f *os.File) { writeFindingsHuman(f, "", doc, 80) },
			"wrapped": func(f *os.File) { writeWrapped(f, "peer: ", hostileAnswer, 80) },
			"error":   func(f *os.File) { reportCLIError(f, "ask", "provider_failed", errors.New(hostileAnswer)) },
			"external": func(f *os.File) {
				text := hostileAnswer
				writeAskPanelText(f, f, askPanelOutput{Voices: []askPanelVoice{{ExternalText: &text}}})
			},
			"voice answer": func(f *os.File) {
				text := hostileAnswer
				writeAskPanelText(f, f, askPanelOutput{Voices: []askPanelVoice{{Result: &resultjson.Output{ResponseText: &text}}}})
			},
			"voice error": func(f *os.File) {
				writeAskPanelText(f, f, askPanelOutput{Voices: []askPanelVoice{{Error: &envelope.Error{Message: hostileAnswer}}}})
			},
			"no response": func(f *os.File) {
				reportNoResponse(f, "eng_x", &envelope.Envelope{Error: &envelope.Error{Code: "provider_failed", Message: hostileAnswer}}, 1, nil)
			},
		} {
			f, err := os.CreateTemp(t.TempDir(), "out")
			if err != nil {
				t.Fatal(err)
			}
			write(f)
			f.Close()
			checkSeatText(t, name, tty, readFile(t, f.Name()))
		}
	}
}
