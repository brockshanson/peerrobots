package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/setup"
)

func changedBridge(t *testing.T, home string) (mine, receipt string) {
	t.Helper()
	dir := filepath.Join(home, ".claude", "plugins", setup.BridgePluginName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	mine = filepath.Join(dir, "mine.txt")
	if err := os.WriteFile(mine, []byte("the user's own work"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := setup.Receipt{
		SetupReceiptVersion: setup.ReceiptVersion,
		Verb:                "apply",
		Entries: []setup.Entry{{
			Capability: setup.CapBridgeClaude, Host: "claude", State: setup.StatePresent, Outcome: setup.OutcomeApplied,
			Targets: []setup.Target{{Path: dir, SHA256: "what setup wrote"}},
		}},
	}
	if err := r.Freeze(); err != nil {
		t.Fatal(err)
	}
	receipt = filepath.Join(home, "receipt.json")
	if err := setup.WriteReceipt(receipt, r); err != nil {
		t.Fatal(err)
	}
	return mine, receipt
}

func TestRefusedUninstallKeepsTheReceiptAndTheFiles(t *testing.T) {
	mine, receipt := changedBridge(t, isolate(t))
	before := readFile(t, receipt)
	for _, args := range [][]string{
		{"uninstall", "--receipt", receipt, "--force", "--out", receipt},
		{"uninstall", "--receipt", receipt, "--apply"},
		{"uninstall", "--receipt", receipt, "--apply"},
		{"uninstall", "--receipt", receipt, "--apply", "--out", receipt},
	} {
		want := exitOK
		if strings.Contains(strings.Join(args, " "), "--apply") {
			want = exitTransactionError
		}
		code, stdout, stderr := capture(t, args...)
		if code != want {
			t.Errorf("%v exit = %d, want %d; stderr %q", args[3:], code, want, stderr)
		}
		if !strings.Contains(stdout, "is unchanged") {
			t.Errorf("%v does not say the setup receipt was kept: %q", args[3:], stdout)
		}
		if readFile(t, receipt) != before {
			t.Fatalf("%v replaced the receipt that proves what setup wrote", args[3:])
		}
		if _, err := os.Stat(mine); err != nil {
			t.Fatalf("%v lost the user's file: %v", args[3:], err)
		}
	}
	if code, _, stderr := capture(t, "uninstall", "--receipt", receipt, "--apply", "--force"); code != exitOK {
		t.Fatalf("--force exit = %d, want %d: %s", code, exitOK, stderr)
	}
	if _, err := os.Stat(filepath.Dir(mine)); !os.IsNotExist(err) {
		t.Errorf("--force left the folder: %v", err)
	}
}

func TestVerifyKeepsASetupReceipt(t *testing.T) {
	_, receipt := changedBridge(t, isolate(t))
	before := readFile(t, receipt)
	_, stdout, _ := capture(t, "verify", "--receipt", receipt)
	if readFile(t, receipt) != before {
		t.Error("verify replaced the receipt uninstall needs")
	}
	if !strings.Contains(stdout, "is unchanged") {
		t.Errorf("verify does not say it kept the receipt: %q", stdout)
	}
}
