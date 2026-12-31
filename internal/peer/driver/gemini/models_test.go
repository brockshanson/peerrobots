package gemini

import (
	"slices"
	"strings"
	"testing"
)

const agyList = "Fetching available models...\ngemini-4-neon-high\tGemini Neon (High)\ngemini-4-neon-medium\tGemini Neon (Medium)\ngemini-4-carbon-medium\nngemini\n" +
	"gemini-helium-medium\tGemini Helium (Medium)\ngemini-4-hydrogen-high\ngemini-4-hydrogen-medium\tGemini Hydrogen (Medium)\ngemini-pro-orchestrator\nclaude-opus-5-5-medium\n"

func TestPeerPicksItsUsualGeminiFromAgysList(t *testing.T) {
	names := ListedModels(agyList)
	if len(names) != 8 || names[0] != "gemini-4-neon-high" {
		t.Fatalf("listed %q", names)
	}
	without := func(families ...string) []string {
		return slices.DeleteFunc(slices.Clone(names), func(m string) bool {
			return slices.ContainsFunc(families, func(f string) bool { return strings.Contains(m, f) })
		})
	}
	for _, c := range []struct {
		names []string
		want  string
		says  bool
	}{
		{names, "gemini-4-hydrogen-medium", false},
		{append([]string{"gemini-4.5-hydrogen-medium"}, names...), "gemini-4.5-hydrogen-medium", false},
		{without("hydrogen"), "gemini-helium-medium", false},
		{without("hydrogen", "helium"), "gemini-4-neon-medium", true},
		{nil, DefaultModel, false},
	} {
		if got, note := ChooseModel(c.names); got != c.want || (note != "") != c.says {
			t.Errorf("%q: %q, %q", c.names, got, note)
		}
	}
}
