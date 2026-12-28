package main

import (
	"os"
	"strings"
	"testing"
)

func TestAskAttachMissingUsesProjectFolderWording(t *testing.T) {
	dir := t.TempDir()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	t.Setenv("PEER_REGISTRY_ROOT", t.TempDir())
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	code := runAsk([]string{"codex", "hello", "--attach", "missing-notes.md"}, stdout, stderr)
	diag := readFile(t, stderr.Name())
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d (usage); stderr=%s", code, exitUsage, diag)
	}
	const want = `attachment 1 ("missing-notes.md") not found in the project folder`
	if !strings.Contains(diag, want) || strings.Contains(diag, "lstat") || strings.Contains(diag, "no such file") {
		t.Fatalf("stderr = %q, want %q and no raw lstat text", diag, want)
	}

	jsonOut, jsonErr := withFakeStdio(t, t.TempDir(), "")
	if code := runAsk([]string{"codex", "hello", "--attach", "missing-notes.md", "--json"}, jsonOut, jsonErr); code != exitUsage {
		t.Fatalf("--json exit = %d, want %d", code, exitUsage)
	}
	if out := readFile(t, jsonOut.Name()); !strings.Contains(out, "not found in the project folder") || strings.Contains(out, "lstat") {
		t.Fatalf("--json = %s, want the project-folder wording and no lstat text", out)
	}
}
