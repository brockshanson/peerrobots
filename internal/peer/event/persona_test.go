package event

import (
	"encoding/json"
	"os"
	"testing"
)

func TestPersonaOverrideIsPerEventAndPersists(t *testing.T) {
	w, err := NewWriter(t.TempDir(), "persona-session", "persona-run")
	if err != nil {
		t.Fatal(err)
	}
	const supplied = "p_0123456789abcdef"
	first, err := w.AppendWithPersona("eng-persona", EngagementStarted, "agent", "role", supplied, nil)
	if err != nil {
		t.Fatal(err)
	}
	if first.PersonaHash != supplied {
		t.Fatalf("caller content fingerprint lost: got %q", first.PersonaHash)
	}
	second, err := w.AppendWithPersona("eng-empty", EngagementStarted, "agent", "role", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	third, err := w.Append("eng-default", EngagementStarted, "agent", "role", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := labelPersonaHash("agent", "role")
	if second.PersonaHash != want || third.PersonaHash != want {
		t.Fatalf("empty/default hash must use label fallback, not prior content: %q %q", second.PersonaHash, third.PersonaHash)
	}
	f, err := os.Open(w.path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	decoder := json.NewDecoder(f)
	for i, hash := range []string{supplied, want, want} {
		var stored Event
		if err := decoder.Decode(&stored); err != nil {
			t.Fatal(err)
		}
		if stored.PersonaHash != hash || stored.SequenceNumber != i+1 {
			t.Fatalf("stored event %d: hash=%q sequence=%d", i, stored.PersonaHash, stored.SequenceNumber)
		}
	}
}
