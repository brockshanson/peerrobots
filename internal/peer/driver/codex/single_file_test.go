package codex

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func TestASingleFileCodexIsToldHowToGetItsHelpers(t *testing.T) {
	root := t.TempDir()
	plan := launchPlan{program: filepath.Join(root, "bin", "codex")}
	if err := os.Mkdir(filepath.Join(root, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	check := func(stopped error) (string, int) {
		runs := 0
		err := selfcheck.Check(context.Background(), func(context.Context) selfcheck.Report {
			runs++
			return plan.advise(selfcheck.Report{Stopped: stopped})
		}, selfcheck.Files)
		return err.Error(), runs
	}
	if said, runs := check(errNoScript); !strings.Contains(said, "npm install -g @openai/codex") || strings.Contains(said, "Run it again") || runs != 1 {
		t.Errorf("a single file: %d runs, %q", runs, said)
	}
	if said, runs := check(errors.New("something else")); !strings.Contains(said, "Run it again") || runs != 2 {
		t.Errorf("another problem: %d runs, %q", runs, said)
	}
	for _, name := range []string{"bin/" + codexHelperName, "codex-package.json"} {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		if said, runs := check(errNoScript); !strings.Contains(said, "Run it again") || runs != 2 {
			t.Errorf("with %s: %d runs, %q", name, runs, said)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
	}
}
