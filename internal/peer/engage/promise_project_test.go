package engage

import (
	"bytes"
	"context"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/project"
)

func TestPromiseAnAskSaysWhenItCannotCheckTheHistory(t *testing.T) {
	repo := projectRepo(t)
	if out, err := exec.Command("git", "-C", repo, "config", "remote.origin.url", "https://me:FAKETOKEN123@example.invalid/r.git").CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	for _, refuses := range []bool{false, true} {
		if refuses {
			t.Setenv("GIT_TEST_ASSUME_DIFFERENT_OWNER", "1")
		}
		opts, stderr := testOpts(t, "question"), &bytes.Buffer{}
		opts.Stderr, opts.BudgetGetenv, opts.ProjectDir = stderr, policyEnv(t, map[string]string{"read": "project"}), repo
		l := &projectLauncher{roleLauncher: newRoleLauncher(t)}
		if _, err := Ask(context.Background(), opts, l); err != nil {
			t.Fatal(err)
		}
		view := l.views[0]
		closed := false
		for _, p := range view.Hide {
			closed = closed || p == filepath.Join(repo, ".git")
		}
		t.Logf("refuses %v: %+v notes %q", refuses, project.Place(view.Place), stderr)
		if !closed {
			t.Errorf("refuses %v: .git stays open and stderr says %q", refuses, stderr)
		}
	}
}
