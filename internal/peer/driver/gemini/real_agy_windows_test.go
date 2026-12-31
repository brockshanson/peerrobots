package gemini

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func TestRealAgyPassesTheFullWindowsCheck(t *testing.T) {
	if os.Getenv("PEER_TEST_REAL_SEAT_BINARIES") != "1" {
		t.Skip("PEER_TEST_REAL_SEAT_BINARIES is not 1; this starts the installed agy against a local model")
	}
	agy := os.Getenv(agyBinEnv)
	if agy == "" {
		var err error
		if agy, err = exec.LookPath("agy"); err != nil {
			t.Skip("agy is not installed")
		}
	}
	for name, ask := range map[string]bool{"ask": true, "hire": false} {
		t.Run(name, func(t *testing.T) {
			var stderr bytes.Buffer
			d := New(Config{WorkspaceWrite: true, Ask: ask, RealHome: t.TempDir(), BlobRoot: t.TempDir(), SessionRoot: t.TempDir(), Stderr: &stderr,
				Getenv: func(name string) string {
					switch name {
					case agyBinEnv:
						return agy
					case "XDG_STATE_HOME", "XDG_DATA_HOME", "GEMINI_API_KEY":
						return ""
					}
					return os.Getenv(name)
				}})
			d.tryToChangeCopilot(t)
			if ask && !d.LimitReads() || !d.checked() {
				t.Fatal("this job would not be checked")
			}
			if err := selfcheck.Check(t.Context(), func(ctx context.Context) selfcheck.Report {
				report := d.checkReport(ctx, agy)
				t.Logf("%+v", report)
				return report
			}, d.fullLimits()...); err != nil {
				t.Errorf("%v\n%s", err, &stderr)
			}
		})
	}
}
