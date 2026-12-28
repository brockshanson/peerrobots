package doctor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestVersionProbeTimeoutIsDistinctForEverySeat(t *testing.T) {
	dir := t.TempDir()
	paths := map[string]string{}
	for _, name := range []string{"codex", "agy", "claude", "copilot"} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("offline fake"), 0o755); err != nil {
			t.Fatal(err)
		}
		paths[name] = path
	}

	var calls []string
	report := Collect(context.Background(), Dependencies{
		Roster: []string{"codex", "gemini", "claude", "copilot"},
		Getenv: func(string) string { return "" },
		LookPath: func(name string) (string, error) {
			if path := paths[name]; path != "" {
				return path, nil
			}
			return "", os.ErrNotExist
		},
		Probe: func(ctx context.Context, path string, args ...string) (string, error) {
			call := filepath.Base(path) + " " + strings.Join(args, " ")
			calls = append(calls, call)
			if len(args) == 1 && args[0] == "--version" {
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > ProbeTimeout {
					t.Fatalf("version probe %s did not receive the short doctor deadline", call)
				}
				return "", context.DeadlineExceeded
			}
			t.Fatalf("doctor continued past timed-out version probe: %s", call)
			return "", errors.New("unreachable")
		},
	})

	if report.Ready {
		t.Fatal("timed-out version probes reported doctor ready")
	}
	if len(report.Seats) != 4 {
		t.Fatalf("seats=%d", len(report.Seats))
	}
	for _, seat := range report.Seats {
		want := seat.Seat + " did not answer --version within 10s (launch approval pending or hung before main)"
		if seat.Status != "unknown" || seat.Note != want || seat.Version != "" {
			t.Errorf("%s timeout = %+v, want status unknown and note %q", seat.Seat, seat, want)
		}
		if !strings.Contains(seat.Fix, "--version") {
			t.Errorf("%s timeout fix does not offer the bounded probe command: %q", seat.Seat, seat.Fix)
		}
	}
	if got := strings.Join(calls, ";"); got != "codex --version;agy --version;claude --version;copilot --version" {
		t.Fatalf("probe calls=%q", got)
	}
}
