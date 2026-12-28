package main

import (
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

func TestReleaseInstallExcludesAuxBinaries(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the source installer is a darwin/Linux make target")
	}
	if _, err := exec.LookPath("make"); err != nil {
		t.Fatal("make required to measure release install commands")
	}
	root := filepath.Join("..", "..", "..")
	cmd := exec.Command("make", "--no-print-directory", "-n", "install", "TAG=v0.fixture", "DIRTY=false", "GO_LOCAL=100.0.0", "COMMIT=fixture")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("make install dry-run: %v\n%s", err, out)
	}
	text := string(out)
	for _, name := range []string{"peer-tui", "peer-event-adapter"} {
		if strings.Contains(text, name) {
			t.Errorf("development-only binary %s entered release install commands:\n%s", name, text)
		}
	}
	// A broad package pattern could start shipping auxiliaries without naming
	// them. Pin the expanded package operands, not a count of source literals.
	packages := regexp.MustCompile(`go build[^\n]*? (\./cmd/[^ ;\\]+)`).FindAllStringSubmatch(text, -1)
	got := make(map[string]bool)
	for _, match := range packages {
		if match[1] != "./cmd/peer" && match[1] != "./cmd/peer-setup" {
			t.Errorf("unexpected release build package %s", match[1])
		}
		got[match[1]] = true
	}
	if !got["./cmd/peer"] || !got["./cmd/peer-setup"] {
		t.Fatalf("release measurement missed supported binaries: packages=%v\n%s", packages, text)
	}
}
