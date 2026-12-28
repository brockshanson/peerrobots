package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestCommentCountWithinBaseline(t *testing.T) {
	root := filepath.Join("..", "..")
	res, err := Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ReadBaseline(root)
	if err != nil {
		t.Fatal(err)
	}
	if res.Total > b.Total {
		t.Fatalf("%d non-functional comment lines, baseline allows %d. Delete comments the code can say for itself (see go run ./tools/commentlint -list), or record the rationale in docs/adr/.", res.Total, b.Total)
	}
	if res.Total < b.Total {
		t.Logf("count %d is below baseline %d; lower it with go run ./tools/commentlint -write", res.Total, b.Total)
	}
}

func writeFile(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestScanClassifiesFunctionalComments(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "internal/a/a.go", `//go:build linux

// Package a is documented.
package a

// Exported is API documentation and does not count.
func Exported() {}

// unexported counts.
func unexported() {}

// T is documented.
type T struct {
	// Field is documented.
	Field int
	// hidden counts.
	hidden int
}

func body() {
	//nolint:errcheck // reason
	x := 1 // trailing counts
	/* block
	   counts */
	_ = x
}
`)
	writeFile(t, root, "internal/a/a_test.go", `package a

// TestX counts: test files are not API.
func TestX() {}
`)
	writeFile(t, root, "scripts/run.sh", "#!/usr/bin/env bash\n# shellcheck disable=SC2086\n# counts\necho hi # not a comment line\n")
	writeFile(t, root, "internal/a/testdata/f.go", "package f\n// fixture, skipped\n")

	res, err := Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	if res.ByLang[langGo] != 6 || res.ByLang[langShell] != 1 || res.Total != 7 {
		t.Fatalf("got %+v, want go=6 shell=1 total=7; lines=%v", res.ByLang, res.Lines)
	}
}

func TestScanExemptsProtectedSafetyCommentFiles(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "tools/floor/protected-comments.json", `{"files":[{"pattern":"internal/peer/driver/*/secrets*.go"}]}`)
	writeFile(t, root, "internal/peer/driver/claude/secrets.go", "package claude\n\n// This safety rationale is retained by lane certification.\nfunc secret() {}\n")
	writeFile(t, root, "internal/peer/driver/claude/other.go", "package claude\n\n// This ordinary comment still counts.\nfunc other() {}\n")
	res, err := Scan(root)
	if err != nil {
		t.Fatal(err)
	}
	if res.Total != 1 || res.ByLang[langGo] != 1 {
		t.Fatalf("protected comment file was counted: %+v", res)
	}
}

func TestScanAllowsAnotherTestsFilesToDisappear(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not move a folder that is being read")
	}
	root := t.TempDir()
	writeFile(t, root, "internal/a.go", "package a\n")
	writeFile(t, root, "outside/a.go", "package a\n")
	outside, inside := filepath.Join(root, "outside"), filepath.Join(root, "internal", "fixture")
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				_ = os.Rename(outside, inside)
				_ = os.Rename(inside, outside)
			}
		}
	}()
	defer func() { close(stop); <-done }()
	for i := 0; i < 2000; i++ {
		if _, err := Scan(root); err != nil {
			t.Fatal(err)
		}
	}
}
