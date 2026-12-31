package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/seats"
)

func TestRecoveryWithoutAnIDRequiresCandidateConfirmation(t *testing.T) {
	for _, rel := range []string{
		"plugin/payload/commands/ask.md",
		"plugin/payload/rules/AGENTS.md",
		"integrations/codex/marketplace/peer/skills/peer/SKILL.md",
		"docs/guides/standalone.md",
		"docs/reference/peer-operator-questions.md",
	} {
		t.Run(rel, func(t *testing.T) {
			body, err := os.ReadFile(filepath.Join("..", "..", rel))
			if err != nil {
				t.Fatalf("read %s: %v", rel, err)
			}
			normalized := strings.Join(strings.Fields(string(body)), " ")
			for _, want := range []string{
				"peer status --all",
				"ask the operator to confirm",
				"not necessarily the run in question",
				"peer result --latest",
			} {
				if !strings.Contains(normalized, want) {
					t.Errorf("missing recovery guard %q", want)
				}
			}
		})
	}
}

func TestResultHelpSaysLatestIsAGuess(t *testing.T) {
	for _, body := range []string{defaultHelpBody("result"), renderedHelp(t, "result")} {
		for _, want := range []string{"peer status --all", "--latest", "may not be the run you mean"} {
			if !strings.Contains(flatText(body), want) {
				t.Errorf("missing %q:\n%s", want, body)
			}
		}
	}
}

func TestDetachedAskStopGuidanceIsTruthful(t *testing.T) {
	for _, rel := range []string{
		"cmd/peer/help.go",
		"plugin/payload/commands/ask.md",
		"plugin/payload/rules/AGENTS.md",
		"integrations/codex/marketplace/peer/skills/peer/SKILL.md",
		"docs/reference/peer-operator-questions.md",
	} {
		t.Run(rel, func(t *testing.T) {
			body, err := os.ReadFile(filepath.Join("..", "..", rel))
			if err != nil {
				t.Fatalf("read %s: %v", rel, err)
			}
			normalized := strings.Join(strings.Fields(string(body)), " ")
			for _, want := range []string{
				"peer ask kill <id>",
				"peer status <id> --json",
				"worker's host",
				"stale lease prevents signalling",
			} {
				if !strings.Contains(strings.ToLower(normalized), want) {
					t.Errorf("missing detached-ask stop guard %q", want)
				}
			}
		})
	}

	if want := `STOPPING A DETACHED ASK Run "peer ask kill <id>" on the worker's host.`; !strings.Contains(flatText(renderedHelp(t, "ask")), want) {
		t.Errorf("the long ask help lost its stop instruction %q", want)
	}

	defaultHelp, err := os.ReadFile(filepath.Join("..", "..", "cmd/peer/default_help.go"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(strings.Fields(string(defaultHelp)), " "), "peer ask kill <id>") {
		t.Error("default ask help lacks the bounded stop-guidance pointer")
	}
}

func TestHostTextNamesOnlyRealVerbsAndTheWholeRoster(t *testing.T) {
	const skill = "integrations/codex/marketplace/peer/skills/peer/SKILL.md"
	read := func(rel string) string {
		body, err := os.ReadFile(filepath.Join("..", "..", rel))
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(strings.Fields(string(body)), " ")
	}
	roster := seats.DefaultForPlatform("linux")
	list := func(names []string, last string) string {
		quoted := make([]string, len(names))
		for i, name := range names {
			quoted[i] = "`" + name + "`"
		}
		quoted[len(quoted)-1] = last + quoted[len(quoted)-1]
		return strings.Join(quoted, ", ")
	}
	for rel, wants := range map[string][]string{
		skill: {
			"`peer ask` supports " + list(roster.AskNames(), "") + ".",
			"`peer hire` supports " + list(roster.HireNames(), "") + ".",
			"Ask an agent (" + list(roster.AskNames(), "") + ")",
			"`peer hire harvest <parent-engagement-id> [--json]`",
			"pass each with its own `--attach`",
			"`peer ask <agent> \"<question>\" [--attach <path>]...`",
			"join the agents with commas and no spaces",
			"peer ask claude,gemini ",
		},
		"plugin/payload/commands/ask.md": {
			"The agent `<agent>` is " + list(roster.AskNames(), "or ") + ".",
			"(" + strings.ReplaceAll(list(roster.AskNames(), "or "), "`", "") + ")",
			"When the request names a file, or cannot be answered without one, add `--attach <path>` for each",
			"argument-hint: <agent>[,<agent>...] \"<request>\"",
			"offer to run the same command once outside the Bash sandbox, through the host's normal permission prompt",
			"Never add `--unfenced`.",
			"Several agents joined by commas with no spaces, such as `codex,gemini`, are a panel",
		},
		"plugin/payload/commands/hire.md": {"hire supports " + list(roster.HireNames(), "and ") + "."},
	} {
		text := read(rel)
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("%s does not say %q", rel, want)
			}
		}
	}

	command := regexp.MustCompile("`peer ([a-z][a-z-]*)(?: ([a-z][a-z-]*))?")
	for _, rel := range []string{skill, "plugin/payload/commands/ask.md", "plugin/payload/commands/hire.md", "plugin/payload/commands/status.md", "plugin/payload/rules/AGENTS.md"} {
		matches := command.FindAllStringSubmatch(read(rel), -1)
		if len(matches) == 0 {
			t.Errorf("%s names no peer command", rel)
		}
		for _, m := range matches {
			verb, sub := m[1], m[2]
			if !slices.Contains(helpVerbNames(), verb) {
				t.Errorf("%s names %q, which is not a peer verb", rel, "peer "+verb)
			}
			if sub != "" && !slices.Contains(verbSubcommands[verb], sub) && !slices.Contains(roster.Names(), sub) {
				t.Errorf("%s names %q, which is not a peer subcommand", rel, "peer "+verb+" "+sub)
			}
		}
	}

	var doc struct{ Seats []string }
	if err := json.Unmarshal([]byte(read("integrations/codex/marketplace/peer/.peerrobots/bridge-capability.json")), &doc); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(doc.Seats, roster.AskNames()) {
		t.Errorf("Codex capability document lists seats %v, want %v", doc.Seats, roster.AskNames())
	}
}
