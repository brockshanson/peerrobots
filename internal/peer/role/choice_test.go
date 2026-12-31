package role

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func withChoice(lines string) string {
	return strings.Replace(criticText, "needs:", lines+"\nneeds:", 1)
}

func TestARoleNamesAModelForEachAgent(t *testing.T) {
	plain, err := Parse([]byte(criticText))
	if err != nil {
		t.Fatal(err)
	}
	r, err := Parse([]byte(withChoice("model: {codex: gpt-6.1-terra, agy: gemini-4-hydrogen-medium}\neffort: {codex: high}")))
	if err != nil {
		t.Fatal(err)
	}
	if r.ModelFor("codex") != "gpt-6.1-terra" || r.ModelFor("gemini") != "gemini-4-hydrogen-medium" || r.ModelFor("claude") != "" || r.EffortFor("codex") != "high" {
		t.Errorf("model %v effort %v", r.Model, r.Effort)
	}
	if (*Role)(nil).ModelFor("codex") != "" || (*Role)(nil).EffortFor("codex") != "" {
		t.Error("no role named a model")
	}
	other, err := Parse([]byte(withChoice("model: {codex: gpt-6.1-terra, gemini: gemini-4-hydrogen-medium}\neffort: {codex: low}")))
	if err != nil {
		t.Fatal(err)
	}
	if r.SHA256 == plain.SHA256 || r.SHA256 == other.SHA256 {
		t.Error("a changed model or effort keeps the role's hash")
	}
	// Saved runs hold the hash that v1.0.0 made of the role.
	if want := "a7c6fb79790655381b76b8e59b87e7c9dfd83a05a27e12a0c45afe0d822e619a"; plain.SHA256 != want {
		t.Errorf("a role without a model hashes to %s, want %s", plain.SHA256, want)
	}
}

func TestAChoiceThatPeerCannotUseIsRefused(t *testing.T) {
	for lines, want := range map[string]string{
		"model: gpt-6.1-terra":                 "say which agent it is for, such as model: {codex: gpt-6.1-terra}",
		"effort: high":                         "say which agent it is for, such as effort: {codex: high}",
		"model: {}":                            "say which agent",
		"model: {codex: [a, b]}":               "model.codex must be plain text",
		"model: {codex: a b}":                  "one model name without spaces",
		"model: {codex: -m}":                   "one model name without spaces",
		"model: {codex: }":                     "one model name without spaces",
		"model: {llama: x}":                    `unknown agent "llama"`,
		"model: {agy: x, gemini: y}":           "gemini is given twice",
		"model: {codex: x, codex: y}":          "given twice",
		"effort: {codex: High!}":               "one level, such as high",
		"effort: {claude: high}":               "peer cannot set an effort for claude",
		"effort: {gemini: high}":               "a Gemini model's name says its effort",
		"model: {codex: x}\nmodel: {codex: y}": "given twice",
		"model: {codex: \"" + long + "\"}":     "one model name",
	} {
		if r, err := Parse([]byte(withChoice(lines))); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %+v %v, want an error with %q", lines, r, err, want)
		}
	}
}

var long = strings.Repeat("m", 129)

func TestADefinitionKeepsItsModel(t *testing.T) {
	base, err := Parse([]byte(criticText))
	if err != nil {
		t.Fatal(err)
	}
	d := Definition{Name: "one", Description: "d", Persona: "p", Needs: []string{}, Limits: base.Limits, Model: Choice{"codex": "m:1", "claude": "opus"}, Effort: Choice{"codex": "high"}}
	r, err := Parse([]byte(d.Text()))
	if err != nil || r.ModelFor("codex") != "m:1" || r.ModelFor("claude") != "opus" || r.EffortFor("codex") != "high" {
		t.Errorf("%+v %v from\n%s", r, err, d.Text())
	}
	d.Model = Choice{"codex": "m\nlimits: {}"}
	if r, err := Parse([]byte(d.Text())); err == nil {
		t.Errorf("a line break in a model changed the role: %+v", r)
	}
}

func TestPolicyListsModelsAndEfforts(t *testing.T) {
	load := func(text string) (Allowed, Limits, error) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, policyFile), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		allowed, err := LoadAllowed(dir)
		limits, limitsErr := LoadPolicy(dir)
		if (err == nil) != (limitsErr == nil) {
			t.Errorf("%q: %v and %v", text, err, limitsErr)
		}
		return allowed, limits, err
	}
	allowed, limits, err := load("model: {codex: [a, b], claude: opus}\neffort: {codex: [high, medium]}\n")
	if err != nil || limits != nil || !slices.Equal(allowed.Model["codex"], []string{"a", "b"}) || !slices.Equal(allowed.Model["claude"], []string{"opus"}) || len(allowed.Effort["codex"]) != 2 {
		t.Fatalf("%+v %v %v", allowed, limits, err)
	}
	if _, limits, err := load("model: {codex: a}\nread: project\n"); err != nil || limits["read"] != ReadProject {
		t.Errorf("beside a limit: %v %v", limits, err)
	}
	for text, want := range map[string]string{
		"model: {codex: []}\n":        "the list is empty",
		"model: a\n":                  "say which agent",
		"model: {codex: [[a]]}\n":     "plain text",
		"effort: {claude: high}\n":    "cannot set an effort for claude",
		"model: {codex: \"gpt-*\"}\n": "write each name in full",
	} {
		if _, _, err := load(text); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", text, err, want)
		}
	}

	named := &Role{Name: "r", Model: Choice{"codex": "c"}}
	for _, tc := range []struct {
		name, seat, model, effort string
		role                      *Role
		subject, by, reason       string
	}{
		{"a listed model", "codex", "b", "high", nil, "", "", ""},
		{"another model", "codex", "c", "high", nil, keyModel, "", `codex model is "c"; policy.yaml allows a, b`},
		{"another model, from the role", "codex", "c", "high", named, keyModel, "r", "allows a, b"},
		{"another model, not from the role", "codex", "d", "high", named, keyModel, "", "allows a, b"},
		{"a longer name for it", "claude", "claude-opus-5", "", nil, keyModel, "", "allows opus"},
		{"letter case", "codex", "A", "high", nil, keyModel, "", "allows a, b"},
		{"a model nobody knows", "codex", "", "high", nil, keyModel, "", "peer does not know which model"},
		{"another effort", "codex", "a", "low", nil, keyEffort, "", "allows high, medium"},
		{"an agent that is not listed", "gemini", "anything", "", nil, "", "", ""},
	} {
		got := allowed.Check(tc.role, "ask", tc.seat, tc.model, tc.effort)
		if tc.subject == "" {
			if got != nil {
				t.Errorf("%s: %v", tc.name, got)
			}
			continue
		}
		if got == nil || got.Code != CodeModelOverPolicy || got.Subject != tc.subject || got.Role != tc.by || !strings.Contains(got.Error(), tc.reason) {
			t.Errorf("%s: %+v, want %s from %q with %q", tc.name, got, tc.subject, tc.by, tc.reason)
		}
	}
}

func TestAServersLimitsFileTakesOnlyLimits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "limits.yaml")
	for _, line := range []string{"model: {codex: a}", "effort: {codex: high}", "hidden: {also: [~/k]}"} {
		if err := os.WriteFile(path, []byte(line+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadLimits(path); err == nil || !strings.Contains(err.Error(), "belongs in policy.yaml") {
			t.Errorf("%s: %v", line, err)
		}
	}
}
