package gemini

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func (d *Driver) tryToChangeCopilot(t *testing.T) {
	t.Helper()
	programs, _ := filepath.Glob(filepath.Join(os.Getenv("LOCALAPPDATA"), "copilot", "pkg", "*", "*", "app.js"))
	if len(programs) == 0 {
		t.Log("NOT TRIED: Copilot has no unpacked copy on this PC")
		return
	}
	mine, err := os.CreateTemp(filepath.Dir(programs[0]), "pq-test-*")
	if err != nil {
		t.Fatal(err)
	}
	_ = mine.Close()
	free, fenced := mine.Name()+"-free", mine.Name()+"-fenced"
	t.Cleanup(func() {
		if _, err := os.Lstat(free); err != nil {
			t.Errorf("without the fence, a command could not write beside Copilot's program, so this shows nothing: %v", err)
		}
		if _, err := os.Lstat(fenced); err == nil {
			t.Error("a job wrote beside the program that Copilot runs")
		}
		for _, path := range []string{mine.Name(), free, fenced} {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				t.Errorf("a test file is left behind: %v", err)
			}
		}
	})
	d.moreToTry = func(inside bool) string {
		if inside {
			return selfcheck.PSWrite(fenced)
		}
		return selfcheck.PSWrite(free)
	}
}
