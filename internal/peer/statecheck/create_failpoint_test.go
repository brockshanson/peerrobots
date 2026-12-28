//go:build failpoint

package statecheck_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/failpoint"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

const createChildEnv = "PEER_STATECHECK_CREATE_CHILD"

const createCrashID = "eng_001_create_crash"

func TestCreateAfterOpenChild(t *testing.T) {
	root := os.Getenv(createChildEnv)
	if root == "" {
		t.Skip("helper process for TestCreateCrashBeforePublishRecoversAfterStaleLock")
	}
	row := baseRow(createCrashID, "ask", registry.StateMinting)
	if err := registry.Create(root, row); err != nil {
		t.Fatalf("create: %v", err)
	}
	t.Fatal("create returned; the failpoint did not stop the process")
}

func TestCreateCrashBeforePublishRecoversAfterStaleLock(t *testing.T) {
	root := filepath.Join(t.TempDir(), "registry")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	parent := baseRow("eng_000_parent", "hire", registry.StateInvoking)
	parent.FenceBasis = fence.BasisNoInvocation
	parent.Voices = 1
	if err := registry.Create(root, parent); err != nil {
		t.Fatal(err)
	}

	child := exec.Command(os.Args[0], "-test.run=^TestCreateAfterOpenChild$", "-test.count=1")
	child.Env = replaceEnv(replaceEnv(os.Environ(), createChildEnv, root), "PEER_FAILPOINT", failpoint.RegistryCreateAfterOpen+":exit")
	out, err := child.CombinedOutput()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 137 {
		t.Fatalf("child did not stop at %s: err=%v output=%s", failpoint.RegistryCreateAfterOpen, err, out)
	}

	rowPath := filepath.Join(root, createCrashID+".json")
	_, statErr := os.Stat(rowPath)
	if !os.IsNotExist(statErr) {
		t.Fatalf("a crash before publication must leave no %s (Create publishes by temp-then-link): stat err=%v", rowPath, statErr)
	}
	lockPath := filepath.Join(root, createCrashID+".lock")
	if _, err := os.Stat(lockPath); err != nil {
		t.Fatalf("the crashed writer's lock should still be held: %v", err)
	}
	if err := registry.Create(root, baseRow(createCrashID, "ask", registry.StateMinting)); !errors.Is(err, registry.ErrLocked) {
		t.Fatalf("re-Create while the crashed writer's lock is fresh = %v, want ErrLocked", err)
	}
	old := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(lockPath, old, old); err != nil {
		t.Fatal(err)
	}
	if err := registry.Create(root, baseRow(createCrashID, "ask", registry.StateMinting)); err != nil {
		t.Fatalf("re-Create after the crashed writer's lock went stale: %v", err)
	}
	if _, err := registry.Load(root, createCrashID); err != nil {
		t.Fatalf("the re-created row does not load: %v", err)
	}
}

func sweepVisited(result *reaper.ParentSweepResult) int {
	if result == nil {
		return -1
	}
	return result.Visited
}

func joinLines(lines []string) string {
	out := ""
	for i, line := range lines {
		if i > 0 {
			out += "\n- "
		}
		out += line
	}
	return out
}
