package doctor

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestProbeHelper(t *testing.T) {
	mode := os.Getenv("PEER_DOCTOR_PROBE_HELPER")
	if mode == "" {
		return
	}
	switch mode {
	case "exact":
		os.Stdout.WriteString(strings.Repeat("x", CaptureBytes))
	case "overflow":
		os.Stdout.WriteString(strings.Repeat("x", CaptureBytes))
		os.Stderr.WriteString("overflow")
	case "wait":
		time.Sleep(10 * time.Second)
	case "pipe-parent":
		cmd := exec.Command(os.Args[0], "-test.run=^TestProbeHelper$")
		cmd.Env = append(os.Environ(), "PEER_DOCTOR_PROBE_HELPER=wait")
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if e := cmd.Start(); e != nil {
			os.Exit(9)
		}
		os.WriteFile(os.Getenv("PEER_DOCTOR_CHILD_PID"), []byte(fmtInt(cmd.Process.Pid)), 0600)
	case "copilot-help":
		os.Stdout.WriteString(strings.Repeat("x", 17310))
	case "sigkill":
		if self, e := os.FindProcess(os.Getpid()); e == nil {
			_ = self.Kill()
		}
		time.Sleep(10 * time.Second)
	case "environment":
		os.Stdout.WriteString("OPENAI_API_KEY=" + os.Getenv("OPENAI_API_KEY") + "\n")
		os.Stdout.WriteString("PEER_DOCTOR_ENV_CONTROL=" + os.Getenv("PEER_DOCTOR_ENV_CONTROL") + "\n")
	case "scoped-environment":
		os.Stdout.WriteString(os.Getenv("PEER_DOCTOR_PROBE_MARKER") + "|" + os.Getenv("PEER_DOCTOR_PROBE_SECRET"))
	}
	os.Exit(0)
}

func TestProbeWithEnvUsesItsExactScopedEnvironment(t *testing.T) {
	t.Setenv("PEER_DOCTOR_PROBE_SECRET", "must-not-reach-child")
	got, err := ProbeWithEnv(context.Background(), []string{
		"PEER_DOCTOR_PROBE_HELPER=scoped-environment",
		"PEER_DOCTOR_PROBE_MARKER=scoped-only",
	}, os.Args[0], "-test.run=^TestProbeHelper$")
	if err != nil || got != "scoped-only|" {
		t.Fatalf("ProbeWithEnv exact environment = %q, %v", got, err)
	}
}
func fmtInt(n int) string { return strconv.Itoa(n) }
func TestProbeCaptureBoundAndPositiveControl(t *testing.T) {
	t.Setenv("PEER_DOCTOR_PROBE_HELPER", "exact")
	s, e := Probe(context.Background(), os.Args[0], "-test.run=^TestProbeHelper$")
	if e != nil || len(s) != CaptureBytes {
		t.Fatal("exact cap positive failed", len(s), e)
	}
	t.Setenv("PEER_DOCTOR_PROBE_HELPER", "overflow")
	s, e = Probe(context.Background(), os.Args[0], "-test.run=^TestProbeHelper$")
	if e == nil || s != "" {
		t.Fatal("combined output overflow admitted", len(s), e)
	}
	var b capture
	n, e := b.Write([]byte(strings.Repeat("a", CaptureBytes+3)))
	if e != nil || n != CaptureBytes+3 || len(b.data) != CaptureBytes || !b.overflow {
		t.Fatal("capture truncation/backpressure contract")
	}
}

func TestProbeAdmitsCopilotsMeasuredHelp(t *testing.T) {
	t.Setenv("PEER_DOCTOR_PROBE_HELPER", "copilot-help")
	got, err := Probe(context.Background(), os.Args[0], "-test.run=^TestProbeHelper$")
	if err != nil || len(got) != 17310 {
		t.Fatalf("Copilot 1.0.121's 17,310-byte --help = %d bytes, %v", len(got), err)
	}
}

func TestProbe_ScrubsCredentialEnvironmentBeforeExec(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "do-not-spawn")
	t.Setenv("PEER_DOCTOR_ENV_CONTROL", "present")
	t.Setenv("PEER_DOCTOR_PROBE_HELPER", "environment")
	got, err := Probe(context.Background(), os.Args[0], "-test.run=^TestProbeHelper$")
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	if got != "OPENAI_API_KEY=\nPEER_DOCTOR_ENV_CONTROL=present" {
		t.Fatalf("child environment = %q, want credential removed with control retained", got)
	}
}
func TestProbeParentCancellationAndProductionDeadline(t *testing.T) {
	t.Setenv("PEER_DOCTOR_PROBE_HELPER", "wait")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	start := time.Now()
	s, e := Probe(ctx, os.Args[0], "-test.run=^TestProbeHelper$")
	if !errors.Is(e, context.DeadlineExceeded) || s != "" || time.Since(start) > time.Second {
		t.Fatal("short parent deadline lost", e, time.Since(start))
	}
	if ProbeTimeout != 10*time.Second || probeTimeout != ProbeTimeout {
		t.Fatalf("production deadline = %s, want 10s: Copilot has taken 4.2s to answer", probeTimeout)
	}
	probeTimeout = 300 * time.Millisecond
	t.Cleanup(func() { probeTimeout = ProbeTimeout })
	start = time.Now()
	s, e = Probe(context.Background(), os.Args[0], "-test.run=^TestProbeHelper$")
	elapsed := time.Since(start)
	if !errors.Is(e, context.DeadlineExceeded) || s != "" || elapsed < 250*time.Millisecond || elapsed > 2*time.Second {
		t.Fatal("a probe with no caller deadline must still be bounded", e, elapsed)
	}
}
func TestProbeWaitDelayBoundsInheritedPipe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("owned inherited-pipe runtime fixture is Unix; Windows cross-build separately")
	}
	pidfile := t.TempDir() + "/child.pid"
	t.Setenv("PEER_DOCTOR_PROBE_HELPER", "pipe-parent")
	t.Setenv("PEER_DOCTOR_CHILD_PID", pidfile)
	t.Cleanup(func() {
		b, _ := os.ReadFile(pidfile)
		pid, _ := strconv.Atoi(string(b))
		if pid > 0 {
			p, _ := os.FindProcess(pid)
			if p != nil {
				p.Kill()
			}
		}
	})
	start := time.Now()
	_, e := Probe(context.Background(), os.Args[0], "-test.run=^TestProbeHelper$")
	if !errors.Is(e, exec.ErrWaitDelay) || time.Since(start) > time.Second {
		t.Fatal("descendant pipe extended probe wait", e, time.Since(start))
	}
}

func TestProbeKilledBeforeAnsweringReadsAsNoAnswer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX signals; Windows has no SIGKILL to send")
	}
	t.Setenv("PEER_DOCTOR_PROBE_HELPER", "sigkill")
	start := time.Now()
	got, err := Probe(context.Background(), os.Args[0], "-test.run=^TestProbeHelper$")
	if got != "" || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("killed probe = %q, %v — a probe killed from outside answered nothing, which callers must read as no answer, not as an absent version", got, err)
	}
	if !strings.Contains(err.Error(), "killed") {
		t.Fatalf("the error must still say the probe was killed: %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatalf("a killed probe must return at once, took %s", time.Since(start))
	}
}
