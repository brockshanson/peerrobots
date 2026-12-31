//go:build unix

package main

import (
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestAPanelThatMayReadEverythingIsToldWhereTheProjectIs(t *testing.T) {
	fx := newCommandFixture(t, buildFixturePeer(t), &nativeSeatConfig{Replies: []nativeSeatReply{
		{When: "The project is at \"", Text: "I know where the project is."},
	}})
	r := &releaseRun{closeoutE2EFixture: fx, config: filepath.Join(filepath.Dir(fx.repo), "config", "peerrobots")}
	r.file(t, "policy.yaml", "read: anything\nsecrets: anything\n")
	repo, err := filepath.EvalSymlinks(fx.repo)
	if err != nil {
		t.Fatal(err)
	}
	panel := r.peerJSON(t, r.binary, "ask", "--voice", "codex:Architect", "--voice", "codex:Reviewer", "Is the median right?", "--json")
	voices := closeoutMapSlice(t, panel, "voices")
	if len(voices) != 2 {
		t.Fatalf("panel: %v", panel)
	}
	for _, voice := range voices {
		id := closeoutString(voice, "engagement_id")
		if answer := closeoutString(r.peerJSON(t, r.binary, "result", id, "--json"), "response_text"); answer != "I know where the project is." {
			t.Errorf("voice %s: %q", id, answer)
		}
		if row, err := registry.Load(r.registryRoot, id); err != nil || row.ReadLimit != "" || row.Project == nil || row.Project.Dir != repo {
			t.Errorf("voice %s: %+v, %v", id, row, err)
		}
	}
}
