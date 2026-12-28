package copilot

import (
	"slices"
	"strings"
	"testing"
)

func TestDashLeadingBriefReachesTheModelAsText(t *testing.T) {
	for _, text := range []string{"--version", "--allow-all-tools", "-p", "- a list item\n- another"} {
		for name, d := range map[string]*Driver{"ask": New(Config{}), "hire": NewHire(Config{})} {
			args := d.invocationArgs(text, "m", nil, "--session-id=s", "/w", "/u", "/l")
			if args[0] != "--prompt="+text || slices.Contains(args, text) {
				t.Errorf("%s: %q must be joined to its flag: %q", name, text, args)
			}
			if kept := strings.Join(limitArgs(args), " "); strings.Contains(kept, text) {
				t.Errorf("%s: a saved check must not depend on the prompt: %q", name, kept)
			}
		}
	}
}
