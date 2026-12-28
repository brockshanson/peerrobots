package gemini

import (
	"bytes"
	"context"
	"os/exec"
	"runtime"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver/signin"
)

func TestExecRunner_LoginURLCancelsFakeSeat(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the portable fake seat uses sh")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skipf("sh not on PATH: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var stderr bytes.Buffer
	start := time.Now()
	_, err := ExecRunner{}.Run(ctx, "sh", []string{"-c", "printf 'Authenticate at https://login.example.test/device\\n' >&2; exec sleep 30"}, "", nil, &stderr, nil, nil)
	if !signin.IsLoginURLError(err) {
		t.Fatalf("Run error = %T %v, want LoginURLError", err, err)
	}
	if elapsed := time.Since(start); elapsed >= 5*time.Second {
		t.Fatalf("login URL took %s, want under five seconds", elapsed)
	}
}
