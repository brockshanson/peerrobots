package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestOnlyHireAsksForBeads(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	gated := map[string]bool{}
	for _, path := range files {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				ident, ok := call.Fun.(*ast.Ident)
				if !ok || ident.Name != "hireLedgerGate" {
					return true
				}
				if !strings.HasPrefix(fn.Name.Name, "run") {
					t.Fatalf("unclassified ledger gate caller %s", fn.Name.Name)
				}
				verb := strings.ToLower(strings.TrimPrefix(fn.Name.Name, "run"))
				if _, ok := helpTopics[verb]; !ok {
					t.Fatalf("ledger gate caller %s has no verb topic", fn.Name.Name)
				}
				gated[verb] = true
				return true
			})
		}
	}
	if !gated["hire"] {
		t.Fatal("positive control: hire dispatch must call the ledger gate")
	}
	if want := map[string]bool{"hire": true}; !reflect.DeepEqual(gated, want) {
		t.Fatalf("ledger gate callers = %v, want %v", gated, want)
	}
	out, errout := withFakeStdio(t, t.TempDir(), "")
	if code := run([]string{"help"}, out, errout); code != exitOK {
		t.Fatalf("help exit=%d", code)
	}
	if text := readFile(t, out.Name()); strings.Contains(text, "needs beads") {
		t.Fatalf("help says a verb needs beads; only a tracked hire does:\n%s", text)
	}
}

func TestCapabilityTiersCoverEveryVerbOnce(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "docs", "reference", "capabilities.md"))
	if err != nil {
		t.Fatal(err)
	}
	section := string(data)
	start := strings.Index(section, "\n## Capability tiers\n")
	if start < 0 {
		t.Fatal("capabilities.md lost its Capability tiers section")
	}
	section = section[start+1:]
	if end := strings.Index(section[1:], "\n## "); end >= 0 {
		section = section[:end+1]
	}
	tiers := map[string][]string{}
	for _, line := range strings.Split(section, "\n") {
		if !strings.HasPrefix(line, "| **") {
			continue
		}
		cols := strings.Split(line, "|")
		if len(cols) < 4 {
			t.Fatalf("bad tier row %q", line)
		}
		tier := strings.TrimSpace(cols[1])
		parts := strings.Split(cols[3], "`")
		for i := 1; i < len(parts); i += 2 {
			tiers[parts[i]] = append(tiers[parts[i]], tier)
		}
	}
	for _, verb := range helpVerbNames() {
		got := tiers[verb]
		if len(got) != 1 {
			t.Errorf("%s appears in %v tiers, want exactly one", verb, got)
			continue
		}
		want := "**Core**"
		if verb == "harness" {
			want = "**Optional**"
		}
		if got[0] != want {
			t.Errorf("%s tier=%s want=%s", verb, got[0], want)
		}
	}
	names := helpVerbNames()
	t.Logf("classified verbs: %s", strings.Join(names, ", "))
}

func TestTrackedHireRefusalNamesTheGuide(t *testing.T) {
	setStamp(t, "v1.0.0", "abc123def", "false")
	t.Setenv("PATH", t.TempDir())
	_, errout := withFakeStdio(t, t.TempDir(), "")
	if code := hireLedgerGate(errout, false); code != exitRefused {
		t.Fatalf("exit=%d want 3", code)
	}
	const guide = "docs/guides/tracked-work.md"
	if text := readFile(t, errout.Name()); !strings.Contains(text, guide) {
		t.Fatalf("refusal does not name %s: %s", guide, text)
	}
	if _, err := os.Stat(filepath.Join("..", "..", filepath.FromSlash(guide))); err != nil {
		t.Fatal(err)
	}
}
