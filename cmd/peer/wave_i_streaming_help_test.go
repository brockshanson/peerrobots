package main

import (
	"strings"
	"testing"
)

func TestWaveIHelpStreamingActualSeats(t *testing.T) {
	body := "\n" + renderedHelp(t, "seats")
	for _, seat := range []string{"codex", "gemini", "claude", "copilot"} {
		start := strings.Index(body, "\n"+seat+"\n")
		if start < 0 {
			t.Fatalf("missing seat section %s", seat)
		}
		section := strings.SplitN(body[start+1:], "\n\n", 2)[0]
		if !strings.Contains(section, "  progress  live\n") {
			t.Fatalf("%s streaming disclosure does not reflect the driver and hire limit:\n%s", seat, section)
		}
	}
}
