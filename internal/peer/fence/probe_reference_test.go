package fence

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var probeCitation = regexp.MustCompile(`probe-verified:\s*(Test[A-Za-z0-9_]+)`)
var testFuncDecl = regexp.MustCompile(`(?m)^func (Test[A-Za-z0-9_]+)\(`)

var adjacentLiterals = regexp.MustCompile(`"\s*\+\s*"`)

func repoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("no go.mod found above the test's working directory")
		}
		dir = parent
	}
}

func TestProbeCitationsNameTestsThatExist(t *testing.T) {
	root := repoRoot(t)

	declared := map[string]bool{}
	citations := map[string][]string{}

	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "vendor", ".agents", ".peer-tmp":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		src := string(b)
		for _, m := range testFuncDecl.FindAllStringSubmatch(src, -1) {
			declared[m[1]] = true
		}
		if strings.HasSuffix(path, "_test.go") {
			return nil
		}
		flat := adjacentLiterals.ReplaceAllString(src, "")
		for _, m := range probeCitation.FindAllStringSubmatch(flat, -1) {
			rel, _ := filepath.Rel(root, path)
			citations[m[1]] = append(citations[m[1]], rel)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}

	if len(citations) == 0 {
		t.Fatal("no `probe-verified: TestX` citations found anywhere in the module. Either the convention has been " +
			"renamed — in which case update probeCitation — or every enforced claim in the tree has stopped naming " +
			"its evidence, which is worse")
	}

	var missing []string
	for name, files := range citations {
		if !declared[name] {
			missing = append(missing, name+" (cited by "+strings.Join(files, ", ")+")")
		}
	}
	if len(missing) > 0 {
		t.Fatalf("these fence Details cite probes that do not exist:\n  %s\n\nA citation is the evidence for an "+
			"enforced claim. If the probe was renamed, update the Detail; if it was deleted, the claim it backed is "+
			"now unmeasured and the enforcement word has to come down with it.", strings.Join(missing, "\n  "))
	}

	t.Logf("%d distinct probe citations, all resolving to declared tests", len(citations))
}
