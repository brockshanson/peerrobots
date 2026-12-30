package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/setup"
	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentApplyKeepsReceipt(t *testing.T) {
	isolate(t)
	const rounds = 32
	plan := setup.Plan{SetupPlanVersion: setup.PlanVersion, Preset: setup.PresetStandalone}
	if err := plan.Freeze(); err != nil {
		t.Fatal(err)
	}
	receipt := func(dir string, i int) string { return filepath.Join(dir, fmt.Sprintf("%d.json", i)) }
	proctest.Run(t, 3, func(dir string) {
		if err := setup.WritePlanFile(newEnv(), filepath.Join(dir, "plan"), plan); err != nil {
			t.Fatal(err)
		}
	}, func(p *proctest.Process) {
		for i := range rounds {
			path := receipt(p.Dir, i)
			p.Barrier()
			if p.Index == 0 {
				if code, _, stderr := capture(t, "apply", "--plan", filepath.Join(p.Dir, "plan"), "--allow-drift", "--receipt", path); code != exitOK || stderr != "" {
					t.Fatalf("apply exit %d: %s", code, stderr)
				}
			} else if _, _, stderr := capture(t, "verify", "--receipt", path); stderr != "" {
				t.Fatal(stderr)
			}
			if _, err := setup.ReadReceipt(path); err != nil {
				t.Fatal(err)
			}
		}
	}, func(dir string) {
		for i := range rounds {
			r, err := setup.ReadReceipt(receipt(dir, i))
			if err != nil || r.Verb != "apply" || r.PlanDigest != plan.Digest {
				t.Errorf("round %d: lost apply receipt, got %q, plan %q: %v", i, r.Verb, r.PlanDigest, err)
			}
		}
	})
}

func TestSetupReceiptLockFailureLeavesFilesAlone(t *testing.T) {
	mine, receipt := changedBridge(t, isolate(t))
	before := readFile(t, receipt)
	if err := os.Mkdir(receipt+".lock", 0o700); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := capture(t, "uninstall", "--receipt", receipt, "--apply", "--force"); code != exitTransactionError || !strings.Contains(stderr, "lock receipt") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if readFile(t, receipt) != before || readFile(t, mine) != "the user's own work" {
		t.Fatal("changed files without a receipt lock")
	}
	if code, _, stderr := capture(t, "uninstall", "--receipt", receipt); code != exitOK {
		t.Fatalf("preview exit %d: %s", code, stderr)
	}
}

func TestUninstallWritesSeparateReceipt(t *testing.T) {
	home := isolate(t)
	_, receipt := changedBridge(t, home)
	before := readFile(t, receipt)
	out := filepath.Join(home, "other", "receipt.json")
	if code, _, stderr := capture(t, "uninstall", "--receipt", receipt, "--apply", "--force", "--out", out); code != exitOK || stderr != "" {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if readFile(t, receipt) != before {
		t.Fatal("replaced the input receipt")
	}
	if r, err := setup.ReadReceipt(out); err != nil || r.Verb != "uninstall" {
		t.Fatalf("output verb %q: %v", r.Verb, err)
	}
}

func TestVerifyReportsWithoutReceiptLock(t *testing.T) {
	receipt := filepath.Join(isolate(t), "receipt.json")
	want, _, _ := capture(t, "verify", "--receipt", receipt)
	if err := os.Remove(receipt); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(receipt + ".lock"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(receipt+".lock", 0o700); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := capture(t, "verify", "--receipt", receipt)
	if code != want || stdout == "" || !strings.Contains(stderr, "writing receipt") {
		t.Fatalf("exit %d, want %d, printed %q: %s", code, want, stdout, stderr)
	}
}
