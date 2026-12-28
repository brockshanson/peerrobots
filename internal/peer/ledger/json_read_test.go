package ledger

import (
	"encoding/json"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"os"
	"path/filepath"
	"testing"
)

func TestLedgerMissingRootReturnsNonNilEmpty(t *testing.T) {
	root := filepath.Join(t.TempDir(), "absent")
	for _, query := range []func() ([]Summary, error){func() ([]Summary, error) { return Seats(QueryOptions{Root: root}) }, func() ([]Summary, error) { return Bead(QueryOptions{Root: root}, "empty") }} {
		rows, err := query()
		if err != nil || rows == nil || len(rows) != 0 {
			t.Fatalf("rows=%#v err=%v", rows, err)
		}
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("query wrote root")
	}
}
func TestLedgerHistoricalPositiveAndCriticalFieldRejection(t *testing.T) {
	root := t.TempDir()
	env := fixtureEnvelope(t, "codex-envelope.json")
	dir := filepath.Join(root, "envelopes", env.EngagementID)
	os.MkdirAll(dir, 0700)
	path := filepath.Join(dir, "1.json")
	write := func(value envelope.Envelope) {
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(env)
	if rows, err := Seats(QueryOptions{Root: root}); err != nil || rows[0].Turns != 1 {
		t.Fatalf("historical positive rejected: %+v %v", rows, err)
	}
	for _, field := range []string{"identity", "status", "availability", "counter"} {
		t.Run(field, func(t *testing.T) {
			bad := env
			switch field {
			case "identity":
				bad.EngagementID = ""
			case "status":
				bad.Status = "invalid"
			case "availability":
				bad.Usage.Availability = "invalid"
			case "counter":
				v := int64(-1)
				bad.Usage.Input = &v
			}
			write(bad)
			if _, err := Seats(QueryOptions{Root: root}); err == nil {
				t.Fatalf("invalid consumed field accepted: %s", field)
			}
		})
	}
}
func TestLedgerNestedDisappearanceDoesNotBecomeEmpty(t *testing.T) {
	root := t.TempDir()
	env := fixtureEnvelope(t, "codex-envelope.json")
	dir := filepath.Join(root, "envelopes", env.EngagementID)
	os.MkdirAll(dir, 0700)
	path := filepath.Join(dir, "1.json")
	data, _ := json.Marshal(env)
	os.WriteFile(path, data, 0600)
	if rows, err := Seats(QueryOptions{Root: root}); err != nil || rows[0].Turns != 1 {
		t.Fatalf("positive read failed: %+v %v", rows, err)
	}
	old := readLedgerEnvelope
	t.Cleanup(func() { readLedgerEnvelope = old })
	calls := 0
	readLedgerEnvelope = func(file string) ([]byte, error) {
		calls++
		if err := os.Remove(file); err != nil {
			return nil, err
		}
		return os.ReadFile(file)
	}
	if _, err := Seats(QueryOptions{Root: root}); err == nil || calls != 1 {
		t.Fatalf("nested disappearance hidden: calls=%d err=%v", calls, err)
	}
}
