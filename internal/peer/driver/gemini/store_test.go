package gemini

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/seatstore"
)

func TestStoredAgyNeverFallsBackToPATH(t *testing.T) {
	root := t.TempDir()
	getenv := func(k string) string {
		switch k {
		case "XDG_CONFIG_HOME":
			return filepath.Join(root, "config")
		case "XDG_DATA_HOME":
			return filepath.Join(root, "data")
		}
		return ""
	}
	installed := filepath.Join(root, "agy")
	if err := os.WriteFile(installed, []byte("\x7fELF stored"), 0o755); err != nil {
		t.Fatal(err)
	}
	onPATH := func(string) (string, error) { return installed, nil }
	s, err := seatstore.Open(getenv)
	if err != nil {
		t.Fatal(err)
	}
	st, err := s.Stage("gemini", seatstore.Source{File: installed})
	if err != nil {
		t.Fatal(err)
	}
	e, err := st.Keep("1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = agyfreeze.TeardownTree(agyfreeze.TreePin{Root: e.Dir()}) })

	b, err := resolveAgyWith(getenv, onPATH)
	if err != nil || b.Source != agySourceStore || b.wantSHA != e.SHA256() {
		t.Fatalf("resolveAgy = %+v, %v", b, err)
	}
	frozen, err := freezeAgyBinary(b)
	if err != nil {
		t.Fatal(err)
	}
	if err := frozen.close(); err != nil {
		t.Fatal(err)
	}
	b.wantSHA = "00"
	var refusal *driver.SeatBinaryError
	if _, err := freezeAgyBinary(b); !errors.As(err, &refusal) || refusal.Reason != driver.SeatBinaryStoredChanged {
		t.Fatalf("a stored agy with other bytes gave %v", err)
	}

	if err := agyfreeze.TeardownTree(agyfreeze.TreePin{Root: e.Dir()}); err != nil {
		t.Fatal(err)
	}
	if b, err := resolveAgyWith(getenv, onPATH); !errors.As(err, &refusal) || b.resolved() {
		t.Fatalf("a missing stored agy resolved to %q, %v", b.Path, err)
	}
}
