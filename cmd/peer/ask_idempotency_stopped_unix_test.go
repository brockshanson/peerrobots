//go:build unix

package main

import (
	"os"
	"os/exec"
	"testing"

	"golang.org/x/sys/unix"
)

func TestAskKeyOutlivesAClaimStoppedBeforeItsText(t *testing.T) {
	const at = "PEER_KILLED_CLAIM_ROOT"
	if root := os.Getenv(at); root != "" {
		// From here on, this process can make files but not write a byte to them.
		if err := unix.Setrlimit(unix.RLIMIT_FSIZE, &unix.Rlimit{Cur: 0, Max: 0}); err != nil {
			t.Fatal(err)
		}
		if _, err := claimAskKey(root, "key", "digest"); err != nil {
			os.Exit(3)
		}
		os.Exit(0)
	}
	root := t.TempDir()
	cmd := exec.Command(os.Args[0], "-test.run=^TestAskKeyOutlivesAClaimStoppedBeforeItsText$")
	cmd.Env = append(os.Environ(), at+"="+root)
	if err := cmd.Run(); cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 3 {
		t.Fatalf("control: the first claim was not stopped: %v", err)
	}
	outcome, err := claimAskKey(root, "key", "digest")
	if err != nil || outcome.Claim == nil {
		t.Fatalf("a stopped claim that asked nothing keeps its key: %+v, %v", outcome.Refusal, err)
	}
}
