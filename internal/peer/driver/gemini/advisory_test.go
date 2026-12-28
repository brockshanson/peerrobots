package gemini

import (
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestFenceAdvisory_OnlyOnTheHirePosture(t *testing.T) {
	if got := New(Config{}).FenceAdvisory(fence.MinimalRequest()); got != "" {
		t.Fatalf("the ask posture must contribute no advisory, got %q", got)
	}
	if got := New(Config{WorkspaceWrite: true}).FenceAdvisory(fence.MinimalRequest()); got == "" {
		t.Fatal("the hire posture must contribute an advisory")
	}
}

func TestFenceAdvisory_MatchesTheMeasuredFence(t *testing.T) {
	text := geminiFenceAdvisoryText

	for _, want := range []string{"operation not permitted", "TERMINAL", "write_to_file", "TMPPREFIX", "Apple's /bin/bash and /bin/sh 3.2", "Go build cache", ".peer-tmp/go-build", ".peer-tmp/go-tmp"} {
		if !strings.Contains(text, want) {
			t.Errorf("the advisory must mention %q — it is the difference between a denial the seat works through "+
				"and one that ends its run", want)
		}
	}

	if !strings.Contains(text, "SHELL INSTEAD") {
		t.Error("the advisory must name the shell as the way to write files, since write_to_file is unusable under the shipped settings")
	}

	if strings.Contains(text, "treat the rest of the suite") {
		t.Error("this is codex's advisory text; agy's tool denials are terminal, so 'report it and continue' is not available")
	}
}
