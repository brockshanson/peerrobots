//go:build unix

package engage

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

func writeLeaseFile(t *testing.T, dir string, l *supervisor.Lease) {
	t.Helper()
	data, err := json.Marshal(l)
	if err != nil {
		t.Fatalf("marshal lease: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, l.EngagementID+".lease.json"), data, 0o644); err != nil {
		t.Fatalf("write lease: %v", err)
	}
}

func TestKillVoiceProcess_RefusesForeignOrExpiredLease(t *testing.T) {
	for _, tc := range []struct {
		name    string
		host    string
		expires time.Time
	}{
		{"foreign host", "some-other-host", time.Now().Add(time.Hour)},
		{"expired", "", time.Now().Add(-time.Hour)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			cmd := exec.Command("sleep", "30")
			if err := cmd.Start(); err != nil {
				t.Fatalf("start sleep: %v", err)
			}
			defer func() { _ = cmd.Process.Kill(); _, _ = cmd.Process.Wait() }()
			host := tc.host
			if host == "" {
				host, _ = os.Hostname()
			}
			writeLeaseFile(t, dir, &supervisor.Lease{
				LeaseSchemaVersion: supervisor.LeaseSchemaVersion,
				EngagementID:       "eng_stale",
				Pid:                cmd.Process.Pid,
				Host:               host,
				ClockSource:        "test",
				RenewedAt:          tc.expires.Add(-time.Hour).UTC().Format(time.RFC3339),
				LeaseExpiresAt:     tc.expires.UTC().Format(time.RFC3339),
				LeaseTTLSeconds:    3600,
				RenewalCount:       1,
			})
			signaled, err := killVoiceProcess(dir, "eng_stale", supervisor.DefaultPidProbe, 100*time.Millisecond)
			if signaled || !errors.Is(err, errLeaseNotSignalAuthority) {
				t.Fatalf("killVoiceProcess = (%v, %v), want refusal", signaled, err)
			}
			if !supervisor.DefaultPidProbe(cmd.Process.Pid) {
				t.Fatal("an unrelated process named by a stale/foreign lease was killed")
			}
		})
	}
}

func TestCancellingAJobRemovesItsCopyOfTheSignIn(t *testing.T) {
	state, leases := t.TempDir(), t.TempDir()
	t.Setenv("PEERROBOTS_DIR", state)
	t.Setenv("TMPDIR", t.TempDir())
	homes, err := hidden.PrivateHomes()
	if err != nil {
		t.Fatal(err)
	}
	worker := exec.Command("sleep", "30")
	if err := worker.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { _ = worker.Wait() }()
	t.Cleanup(func() { _ = worker.Process.Kill() })
	other := exec.Command("sleep", "30")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
	put := func(path, text string) string {
		t.Helper()
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o600)); err != nil {
			t.Fatal(err)
		}
		return path
	}
	signIn := func(name string, pid int) (string, string) {
		copilot, gemini := filepath.Join(state, "copilot-sessions", name), filepath.Join(homes, "peer-agy-home-"+name)
		for _, home := range []string{copilot, gemini} {
			put(filepath.Join(home, "peer-owner.pid"), strconv.Itoa(pid))
		}
		return put(filepath.Join(copilot, "config.json"), `{"lastLoggedInUser":{"host":"h","login":"octo"},"authTokens":{"h:octo":"made-up"}}`),
			put(filepath.Join(gemini, "token"), "made-up")
	}
	copilotCopy, geminiCopy := signIn("eng_cancelled", worker.Process.Pid)
	otherCopilot, otherGemini := signIn("eng_running", other.Process.Pid)
	host, _ := os.Hostname()
	writeLeaseFile(t, leases, &supervisor.Lease{
		LeaseSchemaVersion: supervisor.LeaseSchemaVersion, EngagementID: "eng_cancelled", Pid: worker.Process.Pid, Host: host, ClockSource: "test",
		RenewedAt: time.Now().UTC().Format(time.RFC3339), LeaseExpiresAt: time.Now().Add(time.Hour).UTC().Format(time.RFC3339), LeaseTTLSeconds: 3600, RenewalCount: 1,
	})
	if signaled, err := killVoiceProcess(leases, "eng_cancelled", supervisor.DefaultPidProbe, killGraceTerminate); err != nil || !signaled {
		t.Fatalf("cancel = %v, %v", signaled, err)
	}
	if raw, err := os.ReadFile(copilotCopy); err != nil || strings.Contains(string(raw), "made-up") || !strings.Contains(string(raw), "octo") {
		t.Errorf("Copilot's copy after the cancel = %s, %v; want the account without its token", raw, err)
	}
	if _, err := os.Stat(geminiCopy); !os.IsNotExist(err) {
		t.Errorf("Gemini's copy is still there after the cancel: %v", err)
	}
	for _, path := range []string{otherCopilot, otherGemini} {
		if raw, err := os.ReadFile(path); err != nil || !strings.Contains(string(raw), "made-up") {
			t.Errorf("the cancel took the sign-in from a running job: %s, %v", raw, err)
		}
	}
}
