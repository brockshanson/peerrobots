package codex

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func TestTheLinuxCheckRefusesOnlyAToolThatPeerDoesNotKnow(t *testing.T) {
	for tools, unknown := range map[string]string{
		"list_agent_models":                 "",
		"list_agent_models,web_search":      "",
		"new_tool":                          "new_tool",
		"list_agent_models,new_tool":        "new_tool",
		"list_agent_models2":                "list_agent_models2",
		"list_agents,start_new_agent_model": "start_new_agent_model",
	} {
		for _, write := range []bool{false, true} {
			home := t.TempDir()
			env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "TERM=" + offerToolTERM + tools}
			d := New(Config{WorkspaceWrite: write, Environ: func() []string { return env }, CodexHome: filepath.Join(home, ".codex"), BlobRoot: t.TempDir(),
				Getenv: func(name string) string { return map[string]string{"HOME": home}[name] },
				Hidden: func() (hidden.Files, error) { return hidden.Files{}, nil }})
			work := t.TempDir()
			plan := launchPlan{program: os.Args[0], env: env, write: write, job: jobReads{dir: work, project: &project.View{Place: project.Place{Dir: work}}}}
			r := d.jobReport(t.Context(), plan)
			refused := r.Settled && errors.Is(r.Stopped, errUnknownTool) && strings.Contains(r.Stopped.Error(), `"`+unknown+`"`)
			if refused != (unknown != "") || errors.Is(r.Stopped, errUnknownTool) != refused {
				t.Errorf("Codex offers %s, write %t: %v", tools, write, r.Stopped)
			}
			if v, _ := r.Judge(jobCheckLimits...); v == selfcheck.Pass {
				t.Errorf("a program that tried nothing passed the check")
			}
		}
	}
}
