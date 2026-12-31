//go:build linux

package gemini

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
)

func TestPromiseWritesGeminiAgentFileStaysInTheJobsFolder(t *testing.T) {
	for _, c := range []struct {
		name, link string
		ask        bool
	}{
		{"ask, .agents is a link", ".agents", true},
		{"ask, .agents/agents is a link", ".agents/agents", true},
		{"hire, .agents/agents is a link", ".agents/agents", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			workspace, outside := t.TempDir(), t.TempDir()
			if !c.ask {
				plant(t, workspace, ".git", "gitdir: "+filepath.Join(workspace, "none")+"\n")
			}
			if c.link == ".agents" {
				if err := os.Mkdir(filepath.Join(outside, "agents"), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			link := filepath.Join(workspace, filepath.FromSlash(c.link))
			if err := errors.Join(os.MkdirAll(filepath.Dir(link), 0o700), os.Symlink(outside, link)); err != nil {
				t.Fatal(err)
			}
			h := newHookTurns(t, workspace, c.ask)
			check, during := h.runner.onRun, []string{}
			h.runner.onRun = func() { check(); during = treeOf(t, outside) }
			before := treeOf(t, outside)
			env := h.turn(true)
			t.Logf("runs=%d error=%+v", h.runs, env.Error)
			for _, path := range during {
				if filepath.Base(path) == "agent.md" {
					t.Errorf("peer wrote %s, outside the job's folder", path)
				}
			}
			if after := treeOf(t, outside); len(after) != len(before) {
				t.Errorf("the outside folder changed for good: before %q, after %q", before, after)
			}
		})
	}
}

func TestPromiseWritesGeminiCleanupStaysInTheJobsFolder(t *testing.T) {
	workspace, outside := t.TempDir(), t.TempDir()
	plant(t, workspace, ".git", "gitdir: "+filepath.Join(workspace, "none")+"\n")
	plant(t, outside, "go-build/mine", "x")
	h := newHookTurns(t, workspace, false)
	check := h.runner.onRun
	h.runner.onRun = func() {
		check()
		for _, name := range []string{peerTmpRelDir, markerRelDir, ".agents"} {
			at := filepath.Join(workspace, name)
			if err := errors.Join(os.RemoveAll(at), os.Symlink(outside, at)); err != nil {
				t.Error(err)
			}
		}
	}
	before := treeOf(t, outside)
	h.turn(false)
	if after := treeOf(t, outside); len(after) != len(before) {
		t.Errorf("before %q, after %q", before, after)
	}
}

func TestPromiseTheSignInCheckStaysInTheJobsFolder(t *testing.T) {
	for _, followUp := range []bool{true, false} {
		workspace, outside := t.TempDir(), t.TempDir()
		plant(t, workspace, ".git", "gitdir: "+filepath.Join(workspace, "none")+"\n")
		if err := errors.Join(os.Mkdir(filepath.Join(outside, "agents"), 0o700), os.Symlink(outside, filepath.Join(workspace, ".agents"))); err != nil {
			t.Fatal(err)
		}
		h := newHookTurns(t, workspace, false)
		if !followUp {
			h.e.Turn, h.e.Continuation = 1, nil
		}
		before := treeOf(t, outside)
		d := newTestDriver(Config{WorkspaceWrite: true, BlobRoot: t.TempDir(), Runner: h.runner})
		var problem *driver.SignInError
		refused := errors.As(d.PreflightSignIn(t.Context(), h.e), &problem) && problem.Code == driver.SignInFenceSetupFail
		if refused != followUp {
			t.Errorf("follow-up %t: refused %t, %+v", followUp, refused, problem)
		}
		if after := treeOf(t, outside); followUp && len(after) != len(before) {
			t.Errorf("before %q, after %q", before, after)
		}
	}
}

func TestPromiseAFollowUpStaysInsideBelowTheProjectsOwnLink(t *testing.T) {
	workspace, outside := t.TempDir(), t.TempDir()
	plant(t, workspace, ".git", "gitdir: "+filepath.Join(workspace, "none")+"\n")
	if err := errors.Join(os.Mkdir(filepath.Join(workspace, "shared"), 0o700), os.Symlink("shared", filepath.Join(workspace, ".agents")), os.Symlink(outside, filepath.Join(workspace, "shared", "agents"))); err != nil {
		t.Fatal(err)
	}
	h := newHookTurns(t, workspace, false)
	h.e.AgentsLink.Outer = "shared"
	if env := h.turn(true); env.Error == nil || h.runs != 0 {
		t.Errorf("runs %d, %+v", h.runs, env.Error)
	}
	if left, err := os.ReadDir(outside); err != nil || len(left) != 0 {
		t.Errorf("outside holds %v, %v", left, err)
	}
}

func TestPromiseAFirstTurnFollowsTheProjectsLinks(t *testing.T) {
	for _, name := range []string{".agents", ".agents/agents"} {
		workspace, shared := t.TempDir(), t.TempDir()
		plant(t, workspace, ".git", "gitdir: "+filepath.Join(workspace, "none")+"\n")
		link, middle := filepath.Join(workspace, filepath.FromSlash(name)), filepath.Join(workspace, "middle")
		if err := errors.Join(os.MkdirAll(filepath.Dir(link), 0o700), os.Symlink(shared, middle), os.Symlink(middle, link)); err != nil {
			t.Fatal(err)
		}
		h := newHookTurns(t, workspace, false)
		h.e.Turn, h.e.Continuation = 1, nil
		if env := h.turn(false); env.Error != nil || h.runs != 1 {
			t.Errorf("%s: runs %d, %+v", name, h.runs, env.Error)
		}
	}
}

func TestPromiseAProjectsOwnInnerAgentsLinkKeepsWorking(t *testing.T) {
	workspace, shared := t.TempDir(), t.TempDir()
	plant(t, workspace, ".git", "gitdir: "+filepath.Join(workspace, "none")+"\n")
	if err := errors.Join(os.Mkdir(filepath.Join(workspace, ".agents"), 0o700), os.Symlink(shared, filepath.Join(workspace, ".agents", "agents"))); err != nil {
		t.Fatal(err)
	}
	h := newHookTurns(t, workspace, false)
	for want, link := range []string{"", shared} {
		h.e.AgentsLink.Inner = link
		if env := h.turn(true); (env.Error == nil) != (link != "") || h.runs != want {
			t.Errorf("the base commit holds %q: runs %d, %+v", link, h.runs, env.Error)
		}
	}
}

func TestPromiseAProjectsOwnAgentsLinkKeepsWorking(t *testing.T) {
	workspace, shared := t.TempDir(), t.TempDir()
	plant(t, workspace, ".git", "gitdir: "+filepath.Join(workspace, "none")+"\n")
	link := filepath.Join(workspace, ".agents")
	if err := os.Symlink(shared, link); err != nil {
		t.Fatal(err)
	}
	h := newHookTurns(t, workspace, false)
	h.e.AgentsLink.Outer = shared
	if env := h.turn(true); env.Error != nil || h.runs != 1 {
		t.Errorf("the project's own link: runs %d, %+v", h.runs, env.Error)
	}
	h.e.AgentsLink.Outer = ""
	if env := h.turn(true); env.Error == nil || h.runs != 1 {
		t.Errorf("a link that the base commit doesn't hold: runs %d, %+v", h.runs, env.Error)
	}
	if err := errors.Join(os.Remove(link), os.Mkdir(filepath.Join(workspace, "inside"), 0o700), os.Symlink("inside", link)); err != nil {
		t.Fatal(err)
	}
	if env := h.turn(true); env.Error != nil || h.runs != 2 {
		t.Errorf("a link that stays in the folder: runs %d, %+v", h.runs, env.Error)
	}
	if _, err := os.Lstat(link); err != nil {
		t.Errorf("clean-up removed the project's own link: %v", err)
	}
}
