package setup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

func TestDetectAgyHonestDowngrade(t *testing.T) {
	pin := gemini.CheckAgyVersion("").Pin
	for _, tt := range []struct{ name, version, override string }{
		{"matched", pin, ""}, {"newer", "99.0.0", ""}, {"absent", "", ""}, {"invalid-override", pin, "relative-invalid-agy"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home := t.TempDir()
			marker := filepath.Join(home, "agy-probed")
			bin := fakecli.Path(home, "fake-agy")
			if tt.version != "" {
				bin = fakecli.Install(t, home, "fake-agy", fakecli.Config{Stdout: "agy " + tt.version + "\n", Record: &fakecli.Record{Path: marker, Text: "probe"}})
			}
			env := testEnv(t, home, nil, nil)
			env.AgyInspect = nil
			env.Getenv = func(k string) string {
				if k == "PEER_AGY_BIN" {
					return tt.override
				}
				return ""
			}
			lookup := env.LookPath
			env.LookPath = func(name string) (string, error) {
				if name == "agy" && tt.version != "" {
					return bin, nil
				}
				return lookup(name)
			}
			d, err := Detect(env)
			if err != nil {
				t.Fatal(err)
			}
			h := hostByID(t, d, "agy")
			notes := strings.Join(h.Notes, "\n")
			switch tt.name {
			case "matched":
				if h.State != StatePresent || h.Version != pin || strings.Contains(notes, "gemini's limits count as not enforced") {
					t.Fatalf("matched agy detection: %+v", h)
				}
			case "newer":
				for _, want := range []string{pin, tt.version, "gemini's limits count as not enforced", "PEER_AGY_BIN"} {
					if !strings.Contains(notes, want) {
						t.Errorf("missing %q in %s", want, notes)
					}
				}
			case "absent":
				if h.State != StateAbsent || !strings.Contains(notes, "agy not installed") {
					t.Fatalf("absent agy detection: %+v", h)
				}
			case "invalid-override":
				if h.State != StateUnavailable || h.CommandPath != "" || !strings.Contains(notes, "PEER_AGY_BIN") {
					t.Fatalf("invalid override detection: %+v", h)
				}
				if _, err := os.Stat(marker); !os.IsNotExist(err) {
					t.Fatalf("invalid override ran PATH binary: %v", err)
				}
			}
		})
	}
}
