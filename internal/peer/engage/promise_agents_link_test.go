package engage

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestPromiseAFollowUpNamesTheProjectsOwnAgentsLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("links need rights on Windows")
	}
	for _, c := range []struct {
		name      string
		committed bool
	}{{".agents", true}, {".agents", false}, {".agents/agents", true}, {".agents/agents", false}} {
		name, committed := c.name, c.committed
		opts, lane, shared := testNudgeOptions(t.TempDir()), filepath.Join(t.TempDir(), "eng_linked"), t.TempDir()
		opts.RepoRoot = gitTestRepo(t)
		if committed {
			if err := errors.Join(os.MkdirAll(filepath.Dir(filepath.Join(opts.RepoRoot, name)), 0o755), os.Symlink(shared, filepath.Join(opts.RepoRoot, name))); err != nil {
				t.Fatal(err)
			}
			gitOutputForHarvest(t, opts.RepoRoot, "add", ".agents")
			gitOutputForHarvest(t, opts.RepoRoot, "commit", "-q", "-m", "link")
		}
		gitOutputForHarvest(t, opts.RepoRoot, "worktree", "add", "-q", "--detach", lane)
		if !committed {
			if err := errors.Join(os.MkdirAll(filepath.Dir(filepath.Join(lane, name)), 0o755), os.Symlink(shared, filepath.Join(lane, name))); err != nil {
				t.Fatal(err)
			}
		}
		id := "session"
		row := nudgeTestRow("eng_linked", "gemini", &registry.ContinuationRef{Kind: "session", ID: &id, Scope: envelope.ScopeAnySession}, nil)
		row.Verb, row.State, row.Fence, row.FenceRequest, row.Workdir = "hire", registry.StateIdle, completeNudgeFence(), defaultHireRequest(), &lane
		row.BaseCommit = gitOutputForHarvest(t, opts.RepoRoot, "rev-parse", "HEAD")
		if err := registry.Create(opts.RegistryRoot, row); err != nil {
			t.Fatal(err)
		}
		agent := &linkAgent{fakeLauncher: fakeLauncher{seat: "gemini"}}
		opts.ResolveLauncher = func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error) {
			return agent, row.ModelRequested, "", nil
		}
		_, err := Nudge(context.Background(), row.EngagementID, "more", opts)
		var refused *NudgeNotStartedError
		var want driver.AgentsLink
		if committed && name == ".agents" {
			want.Outer = shared
		} else if committed {
			want.Inner = shared
		}
		if agent.link != want {
			t.Errorf("%s, committed %t: the agent was told %+v, want %+v (%v)", name, committed, agent.link, want, err)
		}
		if !committed && name == ".agents" && (!errors.As(err, &refused) || agent.ran || !strings.Contains(err.Error(), "or start a new job")) {
			t.Errorf("a link that the hire made: ran %t, %v", agent.ran, err)
		}
	}
}

type linkAgent struct {
	fakeLauncher
	link driver.AgentsLink
	ran  bool
}

func (a *linkAgent) Resume(ctx context.Context, e *driver.Engagement, msg string) (*envelope.Envelope, error) {
	a.link, a.ran = e.AgentsLink, true
	return a.fakeLauncher.Resume(ctx, e, msg)
}
