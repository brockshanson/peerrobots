package peerrobots

import (
	"io/fs"
	"os"
	"path"
	"sort"
	"testing"
)

func TestEmbeddedCodexTreeIsExactlyTheCheckedInFiles(t *testing.T) {
	manifests := []string{
		"marketplace/.agents/plugins/marketplace.json",
		"marketplace/peer/.codex-plugin/plugin.json",
		"marketplace/peer/.mcp.json",
		"marketplace/peer/.peerrobots/bridge-capability.json",
	}
	for _, p := range manifests {
		if _, err := fs.Stat(CodexTreeFS(), p); err != nil {
			t.Errorf("%s is NOT in the embedded Codex tree (%v) — this is the `all:` prefix being missing from the go:embed pattern; codex refuses a marketplace without it", p, err)
		}
	}

	want := append([]string{
		"README.md",
		"ide/README.md",
		"marketplace/peer/skills/peer/SKILL.md",
		"marketplace/peer/skills/peer/agents/openai.yaml",
	}, manifests...)
	assertFileSet(t, CodexTreeFS(), want)
}

func TestEmbeddedPayloadIsExactlyTheCheckedInFiles(t *testing.T) {
	assertFileSet(t, PayloadFS(), []string{
		"commands/ask.md",
		"commands/hire.md",
		"commands/status.md",
		"hooks.json",
		"manifest.json",
		"mcp-servers.json",
		"rules/AGENTS.md",
		"scripts/session-reconcile.sh",
	})
}

func TestEmbeddedTreesMatchTheCheckout(t *testing.T) {
	for _, c := range []struct {
		name string
		fsys fs.FS
		dir  string
	}{
		{"payload", PayloadFS(), "plugin/payload"},
		{"codex", CodexTreeFS(), "integrations/codex"},
	} {
		err := fs.WalkDir(c.fsys, ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			embedded, err := fs.ReadFile(c.fsys, p)
			if err != nil {
				return err
			}
			onDisk, err := os.ReadFile(path.Join(c.dir, p))
			if err != nil {
				return err
			}
			if string(embedded) != string(onDisk) {
				t.Errorf("%s: embedded %s differs from %s/%s", c.name, p, c.dir, p)
			}
			return nil
		})
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func assertFileSet(t *testing.T, fsys fs.FS, want []string) {
	t.Helper()
	var got []string
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			got = append(got, p)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk the embedded tree: %v", err)
	}
	sort.Strings(got)
	sort.Strings(want)
	inWant := map[string]bool{}
	for _, w := range want {
		inWant[w] = true
	}
	inGot := map[string]bool{}
	for _, g := range got {
		inGot[g] = true
	}
	for _, w := range want {
		if !inGot[w] {
			t.Errorf("MISSING from the embedded tree: %s", w)
		}
	}
	for _, g := range got {
		if !inWant[g] {
			t.Errorf("STRAY file embedded in the binary: %s — a whole-directory embed picked up something that is not part of the shipped tree", g)
		}
	}
}
