package supervisor

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWriteLease_RenameFailureCleansUpTmp(t *testing.T) {
	dir := t.TempDir()
	lease := &Lease{EngagementID: "eng-rename-cleanup"}
	path := leasePath(dir, lease.EngagementID)
	if err := os.Mkdir(path, 0o755); err != nil {
		t.Fatalf("make destination a directory: %v", err)
	}

	err := writeLease(dir, lease)
	if err == nil {
		t.Fatal("writeLease succeeded despite a directory destination")
	}
	if !strings.Contains(err.Error(), "supervisor: rename ") {
		t.Fatalf("writeLease error = %v, want wrapped rename failure", err)
	}

	temps, err := filepath.Glob(filepath.Join(dir, "*.tmp.*"))
	if err != nil {
		t.Fatalf("glob lease temp files: %v", err)
	}
	if len(temps) != 0 {
		t.Fatalf("rename-failed temporary lease files remain: %v", temps)
	}
}
