package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/findings"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestResultFindingsOfAHireWhoseFilesWereNotSavedIsAFailure(t *testing.T) {
	const id = "eng_unsaved"
	for _, answer := range []string{"```json\n{\"findings\": []}\n```\n", "prose only"} {
		_, envRoot, _ := resultFixture(t, id, registry.StateError, fixtureTurn{turn: 1, status: envelope.StatusError, body: answer})
		env, err := envelope.ReadTurn(envRoot, id, 1)
		if err != nil {
			t.Fatal(err)
		}
		env.Error.Code = "worktree_capture_failed"
		if _, _, err := envelope.Store(envRoot, env); err != nil {
			t.Fatal(err)
		}
		if code, doc, diag := findingsRun(t, id); code != exitProviderFailed || doc.Response == nil || !strings.Contains(diag, "files weren't saved") {
			t.Errorf("%q: exit %d, status %s, %s", answer, code, doc.Status, diag)
		}
	}
}

func findingsRun(t *testing.T, id string) (int, findings.Document, string) {
	t.Helper()
	code, stdout, stderr := receiptRun(t, "result", id, "--findings")
	var doc findings.Document
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("stdout is not one findings document: %v %q", err, stdout)
	}
	return code, doc, stderr
}

func TestResultFindingsParsedUnparseableAndNoAnswer(t *testing.T) {
	answer := "ok\n```json\n{\"findings\": [{\"severity\": \"low\", \"file\": \"a.go\", \"line\": 2, \"claim\": \"c\"}]}\n```\n"
	resultFixture(t, "eng_findings", registry.StateIdle, fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: answer})
	code, doc, _ := findingsRun(t, "eng_findings")
	if code != exitOK || doc.Status != findings.StatusParsed || len(doc.Findings) != 1 || doc.Response == nil || doc.Schema != findings.Schema {
		t.Fatalf("parsed: exit=%d %+v", code, doc)
	}

	resultFixture(t, "eng_prose", registry.StateIdle, fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "no structured block here"})
	code, doc, stderr := findingsRun(t, "eng_prose")
	if code != exitTransactionError || doc.Status != findings.StatusUnparseable || doc.Findings != nil || !strings.Contains(stderr, "unparseable") {
		t.Fatalf("unparseable: exit=%d %+v %q", code, doc, stderr)
	}

	resultFixture(t, "eng_none", registry.StateError, fixtureTurn{turn: 1, status: envelope.StatusError})
	code, doc, _ = findingsRun(t, "eng_none")
	if code != exitTransactionError || doc.Status != findings.StatusNoAnswer || doc.Response != nil || doc.Findings != nil {
		t.Fatalf("no answer: exit=%d %+v", code, doc)
	}
}

func TestResultFindingsRefusesShapingFlags(t *testing.T) {
	for _, flag := range []string{"--raw", "--ack", "--metadata-only"} {
		if code, _, _ := receiptRun(t, "result", "eng_x", "--findings", flag); code != exitUsage {
			t.Fatalf("--findings %s: exit=%d", flag, code)
		}
	}
}

func TestAskFindingsAppendsTheInstruction(t *testing.T) {
	_, out, errout, _ := askJSONHarness(t, "success")
	if code := runAsk([]string{"codex", "review this", "--findings", "--json"}, out, errout); code != exitOK {
		t.Fatalf("exit=%d stderr=%s", code, readFile(t, errout.Name()))
	}
	got := oneAskJSONObject(t, readFile(t, out.Name()))
	text, _ := got["response_text"].(string)
	if !strings.HasSuffix(text, "review this"+findings.Instruction) {
		t.Fatalf("seat did not receive the findings instruction: %q", text)
	}
}
