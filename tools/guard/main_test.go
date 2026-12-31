package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

type sample struct{ file, bad, good string }

const body = "package p\n\nimport (\n%IMPORTS%)\n\nfunc F() {\n%BODY%}\n"

func goText(imports, code string) string {
	list := ""
	for _, name := range strings.Fields(imports) {
		list += "\t\"" + name + "\"\n"
	}
	lines := ""
	for _, line := range strings.Split(code, "\n") {
		lines += "\t" + line + "\n"
	}
	return strings.NewReplacer("%IMPORTS%", list, "%BODY%", lines).Replace(body)
}

const (
	registryImport = "github.com/peerrobots/peerrobots/internal/peer/registry"
	inPeer         = "internal/peer/x/x.go"
)

var samples = map[string][]sample{
	"gofmt":   {{inPeer, "package p\nvar  x = 1\n", "package p\n\nvar x = 1\n"}},
	"scanner": {{inPeer, goText("bufio", "s := bufio.NewScanner(nil)\nfor s.Scan() {\n}\n_ = s.Err()"), goText("bufio", "s := bufio.NewScanner(nil)\ns.Buffer(nil, 1<<20)\n_ = s.Err()")}},
	"private-mode": {
		{inPeer, goText("os", "_ = os.WriteFile(\"a\", nil, 0o644)"), goText("os", "_ = os.WriteFile(\"a\", nil, 0o600)")},
		{inPeer, goText("os", "_ = os.MkdirAll(\"a\", 0755)"), goText("os", "_ = os.MkdirAll(\"a\", 0o700)")},
	},
	"exec-bound": {
		{inPeer, goText("os/exec", "c := exec.Command(\"a\")\nc.WaitDelay = 1"), goText("os/exec", "c := exec.CommandContext(nil, \"a\")\nc.WaitDelay = 1")},
		{inPeer, goText("os/exec", "_ = exec.CommandContext(nil, \"a\")"), goText("os/exec", "c := exec.CommandContext(nil, \"a\")\nc.WaitDelay = 1")},
	},
	"raw-git":    {{inPeer, goText(standIns, "c := standin.Git(nil, \"status\")\nc.WaitDelay = 1"), goText(standIns, "c := standin.Exec(nil, \"bd\")\nc.WaitDelay = 1")}, {inPeer, goText("os/exec", "c := exec.CommandContext(nil, \"git\", \"status\")\nc.WaitDelay = 1"), goText("os/exec", "c := exec.CommandContext(nil, \"tar\")\nc.WaitDelay = 1")}},
	"save-row":   {{inPeer, goText(registryImport, "registry.Save(nil)"), goText(registryImport, "registry.Update(nil)")}},
	"raw-rename": {{inPeer, goText("os", "_ = os.Rename(\"a\", \"b\")"), goText("github.com/peerrobots/peerrobots/internal/peer/fsutil", "_ = fsutil.RenameReplace(\"a\", \"b\")")}},
	"os-literal": {{inPeer, goText("x", "x.Check(\"linux\")"), goText("runtime x", "x.Check(runtime.GOOS)\nif runtime.GOOS == \"linux\" {\n}")}},
	"time-text": {
		{inPeer, goText("time", "_ = time.Now().Format(time.RFC3339)"), goText("time", "_ = time.Now().Format(time.RFC3339Nano)")},
		{inPeer, goText("x", "_ = x.A.StartedAt < x.B.EndedAt"), goText("x", "_ = x.A.StartedAt.Before(x.B.EndedAt)")},
	},
	"json-name": {
		{inPeer, "package p\n\ntype T struct {\n\tA int `json:\"a\"`\n\tB int\n}\n", "package p\n\ntype T struct {\n\tA int `json:\"a\"`\n\tb int\n}\n"},
		{inPeer, "package p\n\ntype T struct {\n\tA []U `json:\"a\"`\n}\n\ntype U struct{ B int }\n", "package p\n\ntype T struct {\n\tA []U `json:\"a\"`\n}\n\ntype U struct {\n\tB int `json:\"b\"`\n}\n"},
	},
	"loose-json": {{"internal/peer/mcpserver/x.go", goText("encoding/json", "_ = json.Unmarshal(nil, nil)"), goText("encoding/json", "_ = decodeStrict(nil, nil)")}},
	"tool-path": {
		{inPeer, goText("x", "x.Run(\"/usr/bin/tr\")"), goText("x", "x.Run(\"tr\", \"/bin/sh\")")},
		{inPeer, goText("x", "x.Run(\"cat a | /usr/bin/grep b\")"), goText("x", "x.Run(\"cat a | grep b\")")},
	},
	"path-compare": {
		{inPeer, goText("path/filepath x", "a := filepath.Clean(\"a\")\n_ = a == x.B"), goText("path/filepath x os", "a := filepath.Clean(\"a\")\n_ = a == x.B || os.SameFile(nil, nil)")},
		{inPeer, goText("path/filepath strings x", "_ = strings.HasPrefix(x.A, x.B+string(filepath.Separator))"), goText("path/filepath x", "_, _ = filepath.Rel(x.A, x.B)")},
	},
	"job-file":      {{"internal/peer/worktree/x.go", goText("os", "_, _ = os.ReadFile(\"a\")"), goText("github.com/peerrobots/peerrobots/internal/peer/seatfile", "_, _ = seatfile.ReadFile(\"a\")")}},
	"nested-module": {{"tools/x/go.mod", "module x\n", ""}},
	"built-file":    {{"scripts/x", "\x7fELF\x02\x01", "#!/bin/sh\n"}},
	"missing-file": {
		{"scripts/x.sh", "bash scripts/gone.sh\n", "bash scripts/x.sh\n"},
		{"scripts/x.sh", "python3 \"$SCRIPT_DIR/gone.py\"\n", "bash \"$SCRIPT_DIR/x.sh\"\n"},
		{"Makefile", "all:\n\tgo run tools/gone/main.go\n", "all:\n\techo\n"},
	},
	"shared-tmp":   {{"docs/x.md", "peer result a > /tmp/out.json\n", "peer result a > \"$(mktemp)\"\n"}},
	"missing-test": {{inPeer, "package p\n\n// TestNobodyWroteThis proves it.\nvar x = 1\n", "package p\n\nvar x = 1\n"}},
	"empty-array":  {{"scripts/x.sh", "set -euo pipefail\nargs=()\nrun \"${args[@]}\"\n", "set -euo pipefail\nargs=()\nrun ${args[@]+\"${args[@]}\"}\n"}},
	"text-as-flag": {{inPeer, goText("x", "x.Run(\"-p\", x.Prompt)"), goText("x", "x.Run(\"-p=\"+x.Prompt, \"--\", x.Prompt)")}},
	"private-doc":  {{"cmd/peer/x.go", goText("x", "x.Say(\"see docs/private.md\")"), goText("x", "x.Say(\"see docs/public.md\")")}},
	"cli-flag":     {{"internal/peer/driver/codex/x.go", goText("x", "x.Run(\"--gone\")"), goText("x", "x.Run(\"--json\")")}},
}

func tree(t *testing.T, name, content string) string {
	t.Helper()
	root := t.TempDir()
	for file, text := range map[string]string{
		"docs/reference/seat-surfaces/codex-1.txt": "  -m, --model  a model\n      --json   events\n",
		"tools/snapshot/exclude.txt":               "docs/\n!docs/public.md\n!docs/x.md\n",
		"go.mod":                                   "module p\n\ntoolchain " + runtime.Version() + "\n",
		"docs/private.md":                          "p\n", "docs/public.md": "p\n",
		name: content,
	} {
		path := filepath.Join(root, filepath.FromSlash(file))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func broken(t *testing.T, root, rule string) int {
	t.Helper()
	report, err := Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, f := range report.Findings {
		if f.Rule == rule {
			n++
		}
	}
	return n
}

func TestEveryRuleRefusesTheBugAndAcceptsTheFix(t *testing.T) {
	for _, r := range rules {
		if len(samples[r.Name]) == 0 && r.Name != "bad-link" && r.Name != "ignored-file" {
			t.Errorf("%s has no sample", r.Name)
		}
		for _, s := range samples[r.Name] {
			if broken(t, tree(t, s.file, s.bad), r.Name) == 0 {
				t.Errorf("%s accepts:\n%s", r.Name, s.bad)
			}
			if s.good != "" && broken(t, tree(t, s.file, s.good), r.Name) != 0 {
				t.Errorf("%s refuses:\n%s", r.Name, s.good)
			}
		}
	}
}

func TestTreeRulesOnLinksAndIgnoredFiles(t *testing.T) {
	root := tree(t, ".gitignore", "*.log\n")
	run := func(args ...string) string {
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", args, out)
		}
		return strings.TrimSpace(string(out))
	}
	if err := os.WriteFile(filepath.Join(root, "kept.log"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	run("init", "-q")
	run("add", "-A")
	run("add", "-f", "kept.log")
	targets := map[string]string{"good": "docs/public.md", "gone": "docs/gone.md", "far": filepath.Join(t.TempDir(), "hosts")}
	for name, target := range targets {
		if err := os.WriteFile(filepath.Join(root, name), []byte(target), 0o600); err != nil {
			t.Fatal(err)
		}
		run("update-index", "--add", "--cacheinfo", "120000,"+run("hash-object", "-w", "--no-filters", name)+","+name)
	}
	for want, symlinks := range map[int]string{0: "true", 2: "false"} {
		run("config", "core.symlinks", symlinks)
		if n := broken(t, root, "bad-link"); n != want {
			t.Errorf("with core.symlinks=%s, found %d bad links in plain files, want %d", symlinks, n, want)
		}
	}
	if n := broken(t, root, "ignored-file"); n != 1 {
		t.Errorf("found %d of 1 ignored files", n)
	}
	for name, target := range targets {
		path := filepath.Join(root, name)
		if err := errors.Join(os.Remove(path), os.Symlink(target, path)); err != nil {
			t.Skip(err)
		}
		if _, err := os.Readlink(path); err != nil {
			t.Skip(err)
		}
	}
	if n := broken(t, root, "bad-link"); n != 2 {
		t.Errorf("found %d of 2 bad links", n)
	}
}

func TestANewFindingBesideOldOnesIsRefused(t *testing.T) {
	old := Finding{Rule: "scanner", File: "a.go", Scope: "F", Line: 1}
	allowed := counts([]Finding{old, old})
	if got := Fresh([]Finding{old, old}, allowed); len(got) != 0 {
		t.Errorf("old findings came back: %v", got)
	}
	if got := Fresh([]Finding{old, old, old}, allowed); len(got) != 3 {
		t.Errorf("a third finding passed: %v", got)
	}
	if got := lowered([]Finding{old, {Rule: "scanner", File: "b.go"}}, allowed); len(got) != 1 || got[old.key()] != 1 {
		t.Errorf("-write did more than lower the counts: %v", got)
	}
}

func repoReport(t *testing.T) (*Report, map[string]int) {
	t.Helper()
	root := filepath.Join("..", "..")
	report, err := Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	baseline, err := readBaseline(root)
	if err != nil {
		t.Fatal(err)
	}
	return report, baseline
}

func TestRepositoryHasNoNewFinding(t *testing.T) {
	report, baseline := repoReport(t)
	why := map[string]rule{}
	for _, r := range rules {
		why[r.Name] = r
	}
	for _, f := range Fresh(report.Findings, baseline) {
		t.Errorf("%s\n\t%s; %s", f, why[f.Rule].Why, why[f.Rule].Instead)
	}
}

func TestBaselineOnlyGoesDown(t *testing.T) {
	if _, err := os.Stat("../snapshot/exclude.txt"); err != nil {
		t.Skip("the public copy holds fewer files than the baseline")
	}
	report, baseline := repoReport(t)
	have := counts(report.Findings)
	var stale []string
	for key, allowed := range baseline {
		if have[key] < allowed {
			stale = append(stale, key)
		}
	}
	sort.Strings(stale)
	if len(stale) > 0 {
		t.Errorf("fixed since the baseline was written; run go run ./tools/guard -write:\n%s", strings.Join(stale, "\n"))
	}
}

func TestEveryRuleStillLooksAtTheRepository(t *testing.T) {
	if _, err := os.Stat("../snapshot/exclude.txt"); err != nil {
		t.Skip("the public copy leaves out what some rules read")
	}
	report, _ := repoReport(t)
	for _, r := range rules {
		if report.Seen[r.Name] == 0 && (r.Name != "gofmt" || isPinnedGo("../..")) {
			t.Errorf("%s looked at nothing: a renamed function, folder or file has switched it off", r.Name)
		}
	}
}
