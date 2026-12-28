package driftwatch

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func driftwatchRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func writeDriftwatchFile(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

func runDriftwatch(t *testing.T, dir, script string, args ...string) ([]byte, error) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("driftwatch is a Bash tool; native Windows support is not implemented")
	}
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is required to exercise driftwatch")
	}
	if err := os.MkdirAll(filepath.Join(dir, "tmp"), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", append([]string{script}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TMPDIR="+filepath.Join(dir, "tmp"))
	return cmd.CombinedOutput()
}

func testPlatform() string {
	osName := runtime.GOOS
	arch := runtime.GOARCH
	return osName + "/" + arch
}

func fakeAgy(t *testing.T, root string, failMCP bool) string {
	t.Helper()
	mcpHelp := `printf '%s\n' 'Commands:' '  add            Add an MCP server'`
	if failMCP {
		mcpHelp = "exit 23"
	}
	path := filepath.Join(root, "agy")
	writeDriftwatchFile(t, path, `#!/usr/bin/env bash
set -eu
case "$*" in
  "--version") printf '%s\n' 'agy 1.5.25' ;;
  "--help") printf '%s\n' 'Available subcommands:' '  agent          Manage agents' '  mcp            Manage MCP servers' ;;
  "agent --help") printf '%s\n' 'Commands:' '  list           List agents' ;;
  "agent list --help") printf '%s\n' 'Usage: agy agent list' ;;
  "mcp --help") `+mcpHelp+` ;;
  "mcp add --help") printf '%s\n' 'Usage: agy mcp add' ;;
  *) printf '%s\n' "unexpected arguments: $*" >&2; exit 64 ;;
esac
`, 0o755)
	return path
}

func TestFingerprintCapturesAvailableSubcommandsWithIdentity(t *testing.T) {
	root := t.TempDir()
	binary := fakeAgy(t, root, false)
	script := filepath.Join(driftwatchRoot(t), "tools", "driftwatch", "fingerprint")
	out, err := runDriftwatch(t, root, script, "agy", binary)
	if err != nil {
		t.Fatalf("fingerprint failed: %v\n%s", err, out)
	}
	text := string(out)
	for _, want := range []string{
		"# version-id: 1.5.25",
		"# platform: " + testPlatform(),
		"## agy agent",
		"## agy agent list",
		"## agy mcp",
		"## agy mcp add",
		"# complete: true",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("fingerprint omitted %q:\n%s", want, text)
		}
	}
}

func TestFingerprintRejectsPartialCapture(t *testing.T) {
	root := t.TempDir()
	binary := fakeAgy(t, root, true)
	script := filepath.Join(driftwatchRoot(t), "tools", "driftwatch", "fingerprint")
	out, err := runDriftwatch(t, root, script, "agy", binary)
	if err == nil {
		t.Fatalf("fingerprint accepted a failed subcommand capture:\n%s", out)
	}
	if strings.Contains(string(out), "# driftwatch fingerprint") {
		t.Fatalf("fingerprint emitted a partial snapshot after failure:\n%s", out)
	}
	if !strings.Contains(string(out), "could not capture agy mcp help") {
		t.Fatalf("fingerprint did not identify the failed capture:\n%s", out)
	}
}

func writeCheckFixture(t *testing.T, root string, complete, matchingPlatform bool) string {
	t.Helper()
	checkSource, err := os.ReadFile(filepath.Join(driftwatchRoot(t), "tools", "driftwatch", "check"))
	if err != nil {
		t.Fatal(err)
	}
	check := filepath.Join(root, "tools", "driftwatch", "check")
	writeDriftwatchFile(t, check, string(checkSource), 0o755)
	pins := []struct {
		seat, file, constant, version string
	}{
		{"codex", "internal/peer/driver/codex/versioncheck.go", "codexVersionMeasured", "9.0.1"},
		{"claude", "internal/peer/driver/claude/ceiling_text.go", "claudeVersionMeasured", "9.0.2"},
		{"copilot", "internal/peer/driver/copilot/versioncheck.go", "copilotVersionMeasured", "9.0.3"},
		{"agy", "internal/peer/driver/gemini/ceiling.go", "agyVersionMeasured", "9.0.4"},
	}
	for _, pin := range pins {
		writeDriftwatchFile(t, filepath.Join(root, pin.file), "const "+pin.constant+" = \""+pin.version+"\"\n", 0o644)
		platform := "linux/amd64"
		if pin.seat == "codex" && !matchingPlatform {
			platform = "darwin/arm64"
		}
		body := "# driftwatch fingerprint\n# seat: " + pin.seat + "\n# version-id: " + pin.version + "\n# platform: " + platform + "\n"
		if complete {
			body += "# complete: true\n"
		}
		writeDriftwatchFile(t, filepath.Join(root, "docs", "reference", "seat-surfaces", pin.seat+"-"+pin.version+"-linux-amd64.txt"), body, 0o644)
	}
	return check
}

func TestCheckRejectsPartialAndMislabeledPlatformSnapshots(t *testing.T) {
	for _, tc := range []struct {
		name, want string
		complete   bool
		matching   bool
	}{
		{"partial", "# complete: true", false, true},
		{"mislabeled platform", "# platform: linux/amd64", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			check := writeCheckFixture(t, root, tc.complete, tc.matching)
			out, err := runDriftwatch(t, root, check)
			if err == nil {
				t.Fatalf("check accepted %s snapshot:\n%s", tc.name, out)
			}
			if !strings.Contains(string(out), "PARTIAL codex 9.0.1 linux-amd64") || !strings.Contains(string(out), tc.want) {
				t.Fatalf("check did not reject %s with its missing identity field:\n%s", tc.name, out)
			}
		})
	}
}
