package bead

import (
	"path/filepath"
	"testing"
)

func TestIntentPathStaysInsideFencedWorkdir(t *testing.T) {
	workdir := t.TempDir()
	supervisor := t.TempDir()
	t.Setenv("PEERROBOTS_DIR", supervisor)
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(workdir))
	want := filepath.Join(workdir, ".peerrobots", "ledger-intents.jsonl")
	if got := IntentPath(workdir); got != want {
		t.Fatalf("intent staging escaped fenced workdir: got=%q want=%q", got, want)
	}
}
