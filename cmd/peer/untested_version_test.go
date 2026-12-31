package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
)

func TestAnswerPageShowsTheUntestedVersionWarning(t *testing.T) {
	env := &envelope.Envelope{Warnings: []envelope.Warning{{Code: "other", Message: "no"}, {Code: envelope.WarningCodeSeatVersionUntested, Message: "not tested"}}}
	rows := turnNotes(env, "ask")
	if len(rows) != 1 || rows[0].label != "warning" || rows[0].text != "not tested" {
		t.Fatalf("rows = %+v", rows)
	}
}

func TestASavedAnswerSaysItHadNoSandbox(t *testing.T) {
	env := &envelope.Envelope{Warnings: []envelope.Warning{{Code: envelope.WarningCodeNoSandbox, Message: "ran with no sandbox"}}}
	if rows := turnNotes(env, "ask"); len(rows) != 1 || rows[0].label != "warning" || rows[0].text != "ran with no sandbox" {
		t.Errorf("rows = %+v", rows)
	}
	if got := resultread.Warnings(env); len(got) != 1 || got[0] != resultread.NoSandboxPrefix+"ran with no sandbox" {
		t.Errorf("warnings = %q", got)
	}
}

func TestASavedAnswerSaysTheSetupTokenWasIgnored(t *testing.T) {
	env := &envelope.Envelope{Warnings: []envelope.Warning{{Code: envelope.WarningCodeSetupTokenIgnored, Message: "peer ignored it"}}}
	if rows := turnNotes(env, "ask"); len(rows) != 1 || rows[0].label != "warning" || rows[0].text != "peer ignored it" {
		t.Errorf("rows = %+v", rows)
	}
	if got := resultread.Warnings(env); len(got) != 1 || got[0] != resultread.SignInPrefix+"peer ignored it" {
		t.Errorf("warnings = %q", got)
	}
}

func TestASavedAnswerSaysItsLimitsWereNotCompared(t *testing.T) {
	env := &envelope.Envelope{Warnings: []envelope.Warning{{Code: envelope.WarningCodeNoComparison, Message: "a policy stops it"}}}
	if rows := turnNotes(env, "ask"); len(rows) != 1 || rows[0].label != "warning" || rows[0].text != "a policy stops it" {
		t.Errorf("rows = %+v", rows)
	}
	if got := resultread.Warnings(env); len(got) != 1 || got[0] != resultread.NoComparisonPrefix+"a policy stops it" {
		t.Errorf("warnings = %q", got)
	}
}

func TestEveryAnswerSaysWhoSearchedForIt(t *testing.T) {
	env := &envelope.Envelope{Warnings: []envelope.Warning{{Code: envelope.WarningCodeSearchedThroughPeer, Message: "through codex; to OpenAI"}}}
	if rows := turnNotes(env, "ask"); len(rows) != 1 || rows[0].label != "searched" || rows[0].text != "through codex; to OpenAI" {
		t.Errorf("rows = %+v", rows)
	}
	out, err := os.Create(filepath.Join(t.TempDir(), "err"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = out.Close() }()
	writeReceiptLines(out, &engage.AskResult{Envelope: env})
	if got := readFile(t, out.Name()); !strings.Contains(got, "peer: through codex; to OpenAI") {
		t.Errorf("plain output: %s", got)
	}
}

func TestEveryAnswerSaysWhenPeerWasTheAuthor(t *testing.T) {
	env := &envelope.Envelope{Warnings: []envelope.Warning{{Code: envelope.WarningCodeNoGitIdentity, Message: "committed as peer"}}}
	if rows := turnNotes(env, "hire"); len(rows) != 1 || rows[0].label != "author" || rows[0].text != "committed as peer" {
		t.Errorf("rows = %+v", rows)
	}
	if got := resultread.Warnings(env); len(got) != 1 || got[0] != "committed as peer" {
		t.Errorf("warnings = %q", got)
	}
	out, err := os.Create(filepath.Join(t.TempDir(), "err"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = out.Close() }()
	writePeerNotes(out, env)
	if got := readFile(t, out.Name()); got != "peer: committed as peer\n" {
		t.Errorf("plain output: %q", got)
	}
}
