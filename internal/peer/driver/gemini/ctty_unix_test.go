//go:build darwin || linux

package gemini

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The helper process holds a fresh pty as its controlling terminal; its control leg proves that before the runner leg is believed.
const cttyHelperEnv = "PEER_TEST_GEMINI_CTTY_HELPER"

const fakeTTYProbe = "#!/bin/sh\nif (exec 3</dev/tty) 2>/dev/null; then echo CTTY; else echo NOCTTY; fi\n"

func TestExecRunner_ProviderHasNoControllingTerminal(t *testing.T) {
	probe := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(probe, []byte(fakeTTYProbe), 0o755); err != nil {
		t.Fatal(err)
	}
	master, slaveName, err := openPTY()
	if err != nil {
		t.Skipf("SKIP (loud): cannot open a pty here (%v); the controlling-terminal check is unmeasured on this host", err)
	}
	defer master.Close()
	slave, err := os.OpenFile(slaveName, os.O_RDWR, 0)
	if err != nil {
		t.Skipf("SKIP (loud): cannot open pty slave %s (%v); the controlling-terminal check is unmeasured on this host", slaveName, err)
	}
	defer slave.Close()

	cmd := exec.Command(os.Args[0], "-test.run=^TestExecRunnerCTTYHelper$", "-test.v")
	cmd.Env = append(os.Environ(), cttyHelperEnv+"="+probe)
	cmd.Stdin = slave
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Run(); err != nil {
		t.Fatalf("helper failed: %v\n%s", err, out.String())
	}
	got := out.String()
	if !strings.Contains(got, "control=CTTY") {
		t.Fatalf("positive control failed: a plain child of the helper did not see a controlling terminal, so this harness cannot tell detached from attached:\n%s", got)
	}
	if !strings.Contains(got, "runner=NOCTTY") {
		t.Fatalf("ExecRunner's provider still has a controlling terminal; a signed-out agy would open a browser sign-in:\n%s", got)
	}
}

func TestExecRunnerCTTYHelper(t *testing.T) {
	probe := os.Getenv(cttyHelperEnv)
	if probe == "" {
		t.Skip("helper for TestExecRunner_ProviderHasNoControllingTerminal")
	}
	control, err := exec.Command(probe).Output()
	if err != nil {
		t.Fatalf("control leg: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var stderr bytes.Buffer
	measured, err := ExecRunner{}.Run(ctx, probe, nil, "", os.Environ(), &stderr, nil, nil)
	if err != nil {
		t.Fatalf("runner leg: %v (%s)", err, stderr.String())
	}
	os.Stdout.WriteString("control=" + strings.TrimSpace(string(control)) + "\n")
	os.Stdout.WriteString("runner=" + strings.TrimSpace(string(measured)) + "\n")
}
