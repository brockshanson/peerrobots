package role

import (
	"reflect"
	"strings"
	"testing"
)

func TestAgentToolsDecideTheLimits(t *testing.T) {
	for name, tc := range map[string]struct {
		head  string
		write string
		needs []string
		note  string
	}{
		"reads only":        {"tools: Read, Grep, Glob", "scratch", nil, ""},
		"runs commands":     {"tools: Read, Bash(git log:*, git diff:*)", "scratch", []string{NeedCommands}, ""},
		"edits":             {"tools: [Read, Edit, Bash]", "worktree", []string{NeedCommands, NeedWorktree}, ""},
		"copilot words":     {"tools: ['search', 'edit', 'execute']", "worktree", []string{NeedCommands, NeedWorktree}, ""},
		"a list":            {"tools:\n  - Read\n  - Write", "worktree", []string{NeedWorktree}, ""},
		"no list":           {"color: blue", "worktree", []string{NeedCommands, NeedWorktree}, "needs a hire"},
		"star":              {`tools: ["*"]`, "worktree", []string{NeedCommands, NeedWorktree}, "needs a hire"},
		"denied tools":      {"disallowedTools: Write, Edit, MultiEdit, NotebookEdit, create, apply_patch", "scratch", []string{NeedCommands}, "web stays off"},
		"web":               {"tools: Read, WebFetch", "scratch", nil, "web stays off"},
		"a tool peer lacks": {"tools: Read, mcp__x__y", "scratch", nil, "mcp__x__y"},
		"a dropped setting": {"tools: Read\nmodel: some-model", "scratch", nil, "settings left out: model"},
		"not quite YAML":    {"note: a: b: c\ntools: Read, Edit", "worktree", []string{NeedWorktree}, "note"},
	} {
		t.Run(name, func(t *testing.T) {
			d, notes, err := agentRole("---\nname: Code Fixer\ndescription: Fixes.\n"+tc.head+"\n---\nFix it.\n", "x.md", "")
			if err != nil {
				t.Fatal(err)
			}
			if d.Name != "code-fixer" || d.Limits["write"] != tc.write || !reflect.DeepEqual(d.Needs, tc.needs) {
				t.Fatalf("got %+v", d)
			}
			if got := Limits(d.Limits).Within(UnstatedLimits()); got != "" {
				t.Fatalf("the role opens %s past a plain launch", got)
			}
			if !strings.Contains(strings.Join(notes, "\n"), tc.note) || (tc.note == "" && len(notes) > 0) {
				t.Fatalf("notes = %q, want %q", notes, tc.note)
			}
			if _, err := Parse([]byte(d.Text())); err != nil {
				t.Fatalf("the role does not load: %v\n%s", err, d.Text())
			}
		})
	}
}

func TestAgentNameAndDescriptionFitARole(t *testing.T) {
	long := strings.Repeat("é words: ", 60)
	d, notes, err := agentRole("---\ntools: Read\ndescription: >\n  "+long+"\n---\nLook.\n", "/x/My Reviewer.agent.md", "")
	if err != nil {
		t.Fatal(err)
	}
	if d.Name != "my-reviewer" || len(d.Description) > maxDescriptionBytes || len(notes) != 1 {
		t.Fatalf("name %q, %d-byte description, notes %q", d.Name, len(d.Description), notes)
	}
	if _, err := Parse([]byte(d.Text())); err != nil {
		t.Fatal(err)
	}
	if d, _, err := agentRole("---\nname: critic\n---\nLook.\n", "x.md", "skeptic"); err != nil || d.Name != "skeptic" {
		t.Fatalf("--name: %q, %v", d.Name, err)
	}
	for _, bad := range []string{"no settings\n", "---\nname: x\n", "---\nname: 9\n---\nLook.\n"} {
		if _, _, err := agentRole(bad, "9.md", ""); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
