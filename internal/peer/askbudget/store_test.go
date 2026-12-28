package askbudget

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
)

func service(n int64) Service { return Service{Clock: func() time.Time { return at(n) }} }
func admit(t *testing.T, s Service, root, id string, p Policy) Decision {
	t.Helper()
	d, e := s.Admit(context.Background(), root, req(id), p)
	if e != nil || !d.Admitted {
		t.Fatal(d, e)
	}
	return d
}
func writeRow(t *testing.T, root, id, verb string, n int64) {
	t.Helper()
	b, _ := json.Marshal(Row{id, verb, stamp(at(n))})
	if e := os.WriteFile(filepath.Join(root, id+".json"), b, 0600); e != nil {
		t.Fatal(e)
	}
}
func stateBytes(t *testing.T, root string) []byte {
	t.Helper()
	b, e := os.ReadFile(filepath.Join(root, stateName))
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func TestStoreFailureRetentionDuplicateLookupAndWindow(t *testing.T) {
	root := t.TempDir()
	s := service(100)
	admit(t, s, root, "eng_one", policy(1))
	original := stateBytes(t, root)
	// Simulate a crash/fence/spawn failure: there is deliberately no registry row.
	_, e := s.Admit(context.Background(), root, req("eng_two"), policy(1))
	requireCode(t, e, "budget_exceeded")
	_, e = s.Admit(context.Background(), root, req("eng_one"), policy(1))
	requireCode(t, e, "budget_already_admitted")
	if !bytes.Equal(original, stateBytes(t, root)) {
		t.Fatal("duplicate refreshed ticket")
	}
	r, e := s.Lookup(context.Background(), root, "eng_one")
	if e != nil || r == nil || r.Ticket.AdmittedAt != stamp(at(100)) {
		t.Fatal(r, e)
	}
	if !bytes.Equal(original, stateBytes(t, root)) {
		t.Fatal("lookup wrote state")
	}
	writeRow(t, root, "eng_one", "ask", 100)
	d, e := s.Admit(context.Background(), root, req("eng_two"), policy(1))
	requireCode(t, e, "budget_exceeded")
	if d.CountBefore != 1 {
		t.Fatal("ticket+row double counted", d)
	}
	s = service(3700)
	admit(t, s, root, "eng_two", policy(1))
}
func TestStoreFractionalTimeAndPolicyWidening(t *testing.T) {
	root := t.TempDir()
	s := Service{Clock: func() time.Time { return at(100).Add(900 * time.Millisecond) }}
	admit(t, s, root, "eng_one", policy(2))
	writeRow(t, root, "eng_one", "ask", 100)
	precision := admit(t, service(101), root, "eng_precision", policy(2))
	if precision.CountBefore != 1 {
		t.Fatal(precision)
	}
	// Separate orphan ticket fixture ensures policy widening cannot be saved
	// accidentally by the registry duplicate of the precision fixture above.
	root = t.TempDir()
	admit(t, service(100), root, "eng_one", policy(2))
	s = service(200)
	p := Policy{Limit: 2, WindowSeconds: 1}
	d := admit(t, s, root, "eng_two", p)
	if d.CountBefore != 0 {
		t.Fatal(d)
	}
	_, e := s.Admit(context.Background(), root, req("eng_three"), policy(2))
	requireCode(t, e, "budget_exceeded")
}
func TestStoreDenialPersistsHighwater(t *testing.T) {
	root := t.TempDir()
	admit(t, service(100), root, "eng_one", policy(1))
	_, e := service(200).Admit(context.Background(), root, req("eng_two"), policy(1))
	requireCode(t, e, "budget_exceeded")
	d, e := service(150).Admit(context.Background(), root, req("eng_two"), policy(1))
	requireCode(t, e, "budget_exceeded")
	if d.EffectiveNow != stamp(at(200)) || !d.ClockClamped {
		t.Fatal(d)
	}
}
func TestStoreOffAndHistoricalKinds(t *testing.T) {
	root := t.TempDir()
	g := storedPlanFixture(t, root)
	now, err := time.Parse(time.RFC3339, g.AdmittedAt)
	if err != nil {
		t.Fatal(err)
	}
	p := policy(1)
	p.Off = true
	d := admit(t, Service{Clock: func() time.Time { return now.Add(time.Second) }}, root, "eng_off", p)
	if d.Mode != "off" || d.Enforced || d.CountBefore != len(g.Slots) {
		t.Fatal(d)
	}
	_, e := (Service{Clock: func() time.Time { return now.Add(time.Second) }}).Admit(context.Background(), root, req("eng_two"), policy(len(g.Slots)+1))
	requireCode(t, e, "budget_exceeded")
	r, e := (Service{Clock: func() time.Time { return now.Add(time.Second) }}).Lookup(context.Background(), root, "eng_off")
	if e != nil || r == nil || r.Ticket.Mode != "off" {
		t.Fatal(r, e)
	}
}
func TestStoreInvalidAndUnknownEvidenceUnchanged(t *testing.T) {
	for _, kind := range []string{"corrupt", "unknown", "identity", "future", "state", "symlink"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			admit(t, service(100), root, "eng_one", policy(24))
			switch kind {
			case "corrupt":
				os.WriteFile(filepath.Join(root, "eng_bad.json"), []byte("{"), 0600)
			case "unknown":
				writeRow(t, root, "eng_bad", "", 100)
			case "identity":
				os.WriteFile(filepath.Join(root, "eng_bad.json"), []byte(`{"engagement_id":"eng_other","verb":"ask","created_at":"1970-01-01T00:01:40Z"}`), 0600)
			case "future":
				writeRow(t, root, "eng_bad", "ask", 101)
			case "state":
				os.WriteFile(filepath.Join(root, stateName), []byte("{"), 0600)
			case "symlink":
				outside := filepath.Join(t.TempDir(), "row")
				os.WriteFile(outside, []byte("secret"), 0600)
				requireAskbudgetSymlink(t, outside, filepath.Join(root, "eng_bad.json"))
			}
			before := stateBytes(t, root)
			_, e := service(100).Admit(context.Background(), root, req("eng_two"), policy(24))
			requireCode(t, e, "budget_evidence_invalid")
			if !bytes.Equal(before, stateBytes(t, root)) {
				t.Fatal("invalid evidence rewritten")
			}
		})
	}
	root := filepath.Join(t.TempDir(), "absent")
	_, e := service(100).Admit(context.Background(), root, req("eng_one"), Policy{})
	requireCode(t, e, "budget_config_invalid")
	if _, e = os.Stat(root); !os.IsNotExist(e) {
		t.Fatal("invalid config created root")
	}
}

func TestStoreIgnoresMalformedNonEvidenceFiles(t *testing.T) {
	root := t.TempDir()
	var diagnostics []string
	s := service(100)
	s.diagnostic = func(message string) { diagnostics = append(diagnostics, message) }
	if e := os.WriteFile(filepath.Join(root, "recovery-note.json"), []byte("{"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(root, "eng_panel.panel-synthesis.json"), []byte("{}"), 0600); e != nil {
		t.Fatal(e)
	}
	writeRow(t, root, "hire_legacy", "hire", 100)

	d, e := s.Admit(context.Background(), root, req("eng_after_unrelated"), policy(24))
	if e != nil || !d.Admitted {
		t.Fatalf("unrelated malformed files blocked ask admission: decision=%+v err=%v", d, e)
	}
	if len(diagnostics) != 2 {
		t.Fatalf("diagnostics = %q, want one for each unknown file and none for peer's own synthesis record", diagnostics)
	}
	for _, name := range []string{"recovery-note.json", "hire_legacy.json"} {
		found := false
		for _, message := range diagnostics {
			if strings.Contains(message, name) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("diagnostics = %q, missing %q", diagnostics, name)
		}
	}
}

func TestStoreMalformedAskEvidenceStillRefuses(t *testing.T) {
	root := t.TempDir()
	if e := os.WriteFile(filepath.Join(root, "eng_ask_evidence.json"), []byte("{"), 0600); e != nil {
		t.Fatal(e)
	}

	_, e := service(100).Admit(context.Background(), root, req("eng_after_corruption"), policy(24))
	requireCode(t, e, "budget_evidence_invalid")
}

func TestStoreBoundsCancelAndUncertainCommit(t *testing.T) {
	for _, which := range []string{"aggregate", "entries", "row", "state", "tickets", "cancel"} {
		t.Run(which, func(t *testing.T) {
			root := t.TempDir()
			admit(t, service(100), root, "eng_one", policy(24))
			writeRow(t, root, "eng_row", "ask", 100)
			if which == "entries" {
				writeRow(t, root, "eng_second_row", "ask", 100)
			}
			before := stateBytes(t, root)
			l := defaultLimits
			s := service(101)
			switch which {
			case "aggregate":
				l.aggregate = 1
			case "entries":
				l.entries = 1
			case "row":
				l.rowBytes = 1
			case "state":
				l.stateBytes = 1
			case "tickets":
				l.tickets = 0
			}
			s.bounds = &l
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if which == "cancel" {
				s.beforeCommit = cancel
			}
			_, e := s.Admit(ctx, root, req("eng_two"), policy(24))
			if which == "cancel" {
				requireCode(t, e, "budget_deadline_exceeded")
			} else {
				requireCode(t, e, "budget_evidence_invalid")
			}
			if !bytes.Equal(before, stateBytes(t, root)) {
				t.Fatal("failed scan committed")
			}
		})
	}
	root := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := service(100)
	s.afterReplace = cancel
	d, e := s.Admit(ctx, root, req("eng_one"), policy(24))
	requireCode(t, e, "budget_deadline_exceeded")
	if d.Admitted || !e.(*Error).Uncertain {
		t.Fatal(d, e)
	}
	r, e := service(100).Lookup(context.Background(), root, "eng_one")
	if e != nil || r == nil {
		t.Fatal("uncertain commit lost custody", r, e)
	}
}
func TestALookupReadsAgainWhenTheFileChangesUnderIt(t *testing.T) {
	root := t.TempDir()
	admit(t, service(100), root, "eng_one", policy(24))
	whole := stateBytes(t, root)
	path := filepath.Join(root, stateName)
	damage := func() {
		if e := os.WriteFile(path, []byte("{"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	damage()
	reads := 0
	s := service(100)
	s.afterReadChunk = func() {
		if reads++; reads == 2 {
			next := filepath.Join(t.TempDir(), "next")
			if e := os.WriteFile(next, whole, 0600); e != nil {
				t.Error(e)
			}
			if e := fsutil.RenameReplace(next, path); e != nil {
				t.Error(e)
			}
		}
	}
	r, e := s.Lookup(context.Background(), root, "eng_one")
	if e != nil || r == nil || reads != 3 {
		t.Fatal("a file that changed during the lookup lost the ask", r, e, reads)
	}
	damage()
	reads = 2
	_, e = s.Lookup(context.Background(), root, "eng_one")
	requireCode(t, e, "budget_evidence_invalid")
	if reads != 2+snapshotReads {
		t.Fatal("a damaged file was not given up", reads)
	}
}
func TestLookupAbsentAndRootAliases(t *testing.T) {
	absent := filepath.Join(t.TempDir(), "missing")
	r, e := service(100).Lookup(context.Background(), absent, "eng_one")
	if e != nil || r != nil {
		t.Fatal(r, e)
	}
	if _, e = os.Stat(absent); !os.IsNotExist(e) {
		t.Fatal("lookup created root")
	}
	root := t.TempDir()
	admit(t, service(100), root, "eng_one", policy(1))
	alias := filepath.Join(t.TempDir(), "alias")
	requireAskbudgetSymlink(t, root, alias)
	_, e = service(100).Admit(context.Background(), alias, req("eng_two"), policy(1))
	requireCode(t, e, "budget_exceeded")
}

func TestScanCancellationStopsAtChunkBoundary(t *testing.T) {
	root := t.TempDir()
	payload := []byte(`{"engagement_id":"eng_row","verb":"ask","created_at":"1970-01-01T00:01:40Z","padding":"` + string(bytes.Repeat([]byte("x"), 256<<10)) + `"}`)
	if e := os.WriteFile(filepath.Join(root, "eng_row.json"), payload, 0600); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	chunks := 0
	s := service(100)
	s.afterReadChunk = func() { chunks++; cancel() }
	d, e := s.Admit(ctx, root, req("eng_one"), policy(24))
	requireCode(t, e, "budget_deadline_exceeded")
	if d.Admitted || chunks != 1 {
		t.Fatal(d, chunks)
	}
	if _, e = os.Stat(filepath.Join(root, stateName)); !os.IsNotExist(e) {
		t.Fatal("cancelled scan committed")
	}
}
func TestUnsafeSidecarsAndIoFailures(t *testing.T) {
	for _, name := range []string{stateName, lockName} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			target := filepath.Join(t.TempDir(), "secret")
			os.WriteFile(target, []byte("secret"), 0600)
			requireAskbudgetSymlink(t, target, filepath.Join(root, name))
			_, e := service(100).Admit(context.Background(), root, req("eng_one"), policy(24))
			requireCode(t, e, "budget_evidence_invalid")
			actual, _ := os.ReadFile(target)
			if string(actual) != "secret" {
				t.Fatal("sidecar target changed")
			}
		})
	}
	root := filepath.Join(t.TempDir(), "file")
	os.WriteFile(root, []byte("x"), 0600)
	d, e := service(100).Admit(context.Background(), root, req("eng_one"), policy(24))
	requireCode(t, e, "budget_io_error")
	if d.Admitted {
		t.Fatal(d)
	}
}
