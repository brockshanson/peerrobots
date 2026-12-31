package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestEveryMutationEntryStillFindsItsPlace(t *testing.T) {
	script := filepath.Join("..", "floor", "check_mutation_anchors.py")
	if _, err := os.Stat(script); err != nil {
		t.Skip(err)
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip(err)
	}
	if out, err := exec.Command(python, "-I", "-X", "utf8", script, filepath.Join("..", "..")).CombinedOutput(); err != nil {
		t.Errorf("a test's mutation entry names code that has moved: %v\n%s", err, out)
	}
}
