package main

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestApplyRefusesALinkedPlan(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating a link needs extra rights on Windows")
	}
	isolate(t)
	dir := t.TempDir()
	plan, link, receipt := filepath.Join(dir, "plan.json"), filepath.Join(dir, "link.json"), filepath.Join(dir, "receipt.json")
	if code, _, stderr := capture(t, "plan", "--preset", "standalone", "--out", plan); code != exitOK {
		t.Fatalf("plan exit = %d; stderr: %s", code, stderr)
	}
	if err := os.Symlink(plan, link); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := capture(t, "apply", "--plan", link, "--receipt", receipt)
	if code != exitTransactionError || !strings.Contains(stderr, "is a link") {
		t.Errorf("exit = %d, stderr = %q; want a refusal", code, stderr)
	}
	if _, err := os.Stat(receipt); !os.IsNotExist(err) {
		t.Errorf("a refused plan still wrote a receipt: %v", err)
	}
}

func TestGuidesKeepSetupFilesPrivateAndChained(t *testing.T) {
	root := filepath.Join("..", "..")
	pages := []string{filepath.Join(root, "README.md")}
	for _, dir := range []string{"docs/guides", "docs", "integrations/codex", "integrations/claude-desktop"} {
		found, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(dir), "*.md"))
		if err != nil {
			t.Fatal(err)
		}
		pages = append(pages, found...)
	}
	file := regexp.MustCompile(`--(?:out|plan|receipt) +([^\s<]\S*)`)
	plans := 0
	for _, page := range pages {
		raw, err := os.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range strings.Split(string(raw), "\n") {
			if !strings.Contains(line, "peer-setup ") {
				continue
			}
			for _, m := range file.FindAllStringSubmatch(line, -1) {
				if !strings.HasPrefix(m[1], `"$HOME/.peerrobots/`) {
					t.Errorf("%s keeps a setup file outside ~/.peerrobots: %s", page, line)
				}
			}
			if strings.Contains(line, "peer-setup plan ") && strings.Contains(line, "--out ") {
				plans++
				if !strings.HasSuffix(line, " &&") {
					t.Errorf("%s runs apply even when plan fails: %s", page, line)
				}
			}
		}
	}
	if plans == 0 {
		t.Fatal("found no guide that writes a plan, so this checked nothing")
	}
}
