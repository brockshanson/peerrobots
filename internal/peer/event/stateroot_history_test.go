package event

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLegacyHistoryReadOnlyUntilCanonicalNonempty(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	isolateEventRootFromParent(t, dir)
	t.Setenv("PEERROBOTS_DIR", "")
	legacy := filepath.Join(dir, LegacyLogDir, StreamFile)
	canonical := filepath.Join(dir, DefaultLogDir, StreamFile)
	os.MkdirAll(filepath.Dir(legacy), 0700)
	os.WriteFile(legacy, []byte("legacy history\n"), 0600)
	if got := ResolveStreamPath(""); got != legacy {
		t.Fatalf("legacy history not visible when absent: %s", got)
	}
	w, err := NewWriter("", "s", "r")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(canonical, nil, 0600)
	if got := ResolveStreamPath(""); got != legacy {
		t.Fatalf("legacy history not visible when empty: %s", got)
	}
	if _, err := w.Append("eng_new", EngagementStarted, "a", "r", nil); err != nil {
		t.Fatal(err)
	}
	if got := ResolveStreamPath(""); got != canonical {
		t.Fatalf("nonempty canonical not preferred: %s", got)
	}
	data, err := os.ReadFile(legacy)
	if err != nil || string(data) != "legacy history\n" {
		t.Fatalf("legacy history moved or mutated: %q %v", data, err)
	}
}
