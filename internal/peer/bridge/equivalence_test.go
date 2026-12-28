package bridge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var expectedClassification = map[string]string{
	"ReceiptVersion": "invariant",
	"DelegationID":   "invariant",
	"EngagementID":   "invariant",
	"BeadActor":      "invariant",
	"Name":           "invariant",
	"Intent":         "invariant",
	"Verb":           "invariant",
	"Seat":           "invariant",
	"Status":         "invariant",
	"TerminalReason": "invariant",
	"BeadID":         "invariant",
	"ParentBeadID":   "invariant",
	"Artifacts":      "invariant",
	"Source":         "invariant",
	"Attachments":    "invariant",
	"Model":          "host-variant",
	"Usage":          "host-variant",
	"StartedAt":      "host-variant",
	"EndedAt":        "host-variant",
	"Lineage":        "host-variant",
	"Host":           "host-authored",
}

func TestReflectedEquivalenceAllowlist(t *testing.T) {
	rt := reflect.TypeOf(Receipt{})
	seen := map[string]bool{}
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		got := f.Tag.Get("equivalence")
		want, decided := expectedClassification[f.Name]
		if !decided {
			t.Errorf("Receipt field %s has no entry in expectedClassification — adding a field is a classification decision, make it here", f.Name)
			continue
		}
		if got != want {
			t.Errorf("Receipt field %s classified %q in the struct tag but %q in the pinned map", f.Name, got, want)
		}
		seen[f.Name] = true
	}
	for name := range expectedClassification {
		if !seen[name] {
			t.Errorf("expectedClassification names field %s which no longer exists on Receipt — remove the entry with the field", name)
		}
	}
	// Lineage must not carry an invariant sub-field (G2): the comparator's
	// walk is container-level, so an invariant nested here would be
	// silently skipped.
	lt := reflect.TypeOf(Lineage{})
	for i := 0; i < lt.NumField(); i++ {
		if tag := lt.Field(i).Tag.Get("equivalence"); tag == "invariant" {
			t.Errorf("Lineage field %s is tagged invariant inside a host-variant container — move it to the receipt top level (G2)", lt.Field(i).Name)
		}
	}
}

func loadReceipt(t *testing.T, name string) Receipt {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "receipts", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	var r Receipt
	if err := json.Unmarshal(data, &r); err != nil {
		t.Fatalf("decode fixture %s: %v", name, err)
	}
	return r
}

func TestFixturePairSemanticallyEquivalent(t *testing.T) {
	claude := loadReceipt(t, "claude.json")
	codex := loadReceipt(t, "codex.json")
	for name, r := range map[string]Receipt{"claude": claude, "codex": codex} {
		if err := r.Validate(); err != nil {
			t.Fatalf("%s fixture invalid: %v", name, err)
		}
	}
	if diffs := EquivalentReceipts(claude, codex); len(diffs) != 0 {
		t.Fatalf("expected equivalence, got diffs: %v", diffs)
	}
	if claude.Artifacts[0].SHA256 == codex.Artifacts[0].SHA256 {
		t.Error("fixtures list artifacts in the same order — reorder one so the unordered-set rule (G13) is exercised")
	}
	if claude.Model.Verification == codex.Model.Verification {
		t.Error("fixtures share a model verification — vary one so host-variant freedom is exercised")
	}
	if claude.Host == codex.Host {
		t.Error("fixtures share a host block — vary it so host-authored freedom is exercised")
	}
}

func TestViolatingPairRejected(t *testing.T) {
	claude := loadReceipt(t, "claude.json")
	violating := loadReceipt(t, "violating-codex.json")
	if err := violating.Validate(); err != nil {
		t.Fatalf("violating fixture must be individually VALID (it violates equivalence, not the schema): %v", err)
	}
	diffs := EquivalentReceipts(claude, violating)
	if len(diffs) == 0 {
		t.Fatal("violating pair reported equivalent")
	}
	var sawBead, sawArtifact bool
	for _, d := range diffs {
		if strings.Contains(d, "BeadID") {
			sawBead = true
		}
		if strings.Contains(d, "artifact") {
			sawArtifact = true
		}
	}
	if !sawBead || !sawArtifact {
		t.Fatalf("expected diffs naming BeadID and artifacts, got: %v", diffs)
	}
}

func TestHostAuthoredBypassDetected(t *testing.T) {
	a := loadReceipt(t, "claude.json")
	b := loadReceipt(t, "codex.json")
	a.Host.Version = "2.1.34\x1b[31mescape"
	b.Host.Version = "2.1.34\x1b[31mescape"
	diffs := EquivalentReceipts(a, b)
	if len(diffs) == 0 {
		t.Fatal("inadmissible host-authored content passed the equivalence check")
	}
}
