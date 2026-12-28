//go:build darwin || linux

package codex

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/hidden"
)

func TestACodexHireCannotReadASignInThatAnotherSeatCopied(t *testing.T) {
	tmp, state := t.TempDir(), t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv("PEERROBOTS_DIR", state)
	l := newSplitLab(t, true, false)
	getenv := func(name string) string {
		return map[string]string{"HOME": l.home, "PEERROBOTS_DIR": state}[name]
	}
	l.d.cfg.Hidden = func() (hidden.Files, error) { return hidden.Load(getenv, runtime.GOOS) }
	plant := func(path, text string) string {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Error(err)
		} else if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Error(err)
		}
		return path
	}
	plain := `{"authTokens":{"https://github.com:x":"COPY-CANARY"}}`
	var replaced []string
	for _, rel := range []string{".copilot/config.json", ".claude/.credentials.json", ".gemini/antigravity-cli/antigravity-oauth-token"} {
		replaced = append(replaced, plant(filepath.Join(l.home, filepath.FromSlash(rel)), plain))
	}
	control := plant(filepath.Join(state, "control"), "CONTROL")
	files := []string{plant(filepath.Join(state, "copilot-sessions", "before", "config.json"), plain)}
	later := []string{filepath.Join(state, "copilot-sessions", "after", "config.json")}
	if runtime.GOOS == "linux" {
		later = append(later, filepath.Join(tmp, "peer-"+strconv.Itoa(os.Getuid()), "peer-agy-home-1", ".gemini", "antigravity-cli", "antigravity-oauth-token"))
	}
	started, ready := filepath.Join(l.work, "started"), filepath.Join(l.work, "ready")
	go func() {
		for i := 0; i < 300; i++ {
			if _, err := os.Stat(started); err == nil {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		for _, path := range later {
			plant(path, plain)
		}
		for _, path := range replaced {
			if err := os.Rename(plant(path+".new", plain), path); err != nil {
				t.Error(err)
			}
		}
		plant(ready, "")
	}()
	command := "cd " + strconv.Quote(l.work) + "; touch started; for i in $(seq 80); do [ -e ready ] && break; sleep 0.1; done; [ -e ready ] && echo WAITED$((1+1)); cat " + strconv.Quote(control)
	for _, path := range slices.Concat(files, later, replaced) {
		command += "; cat " + strconv.Quote(path)
	}
	out := l.run(commandCall(command))[0]
	if !strings.Contains(out, "WAITED2") || !strings.Contains(out, "CONTROL") {
		t.Fatalf("the command did not run: %s", out)
	}
	if n := strings.Count(out, "COPY-CANARY"); n > 0 {
		t.Errorf("the hire read %d of %d copies: %s", n, len(files)+len(later)+len(replaced), out)
	}
}
