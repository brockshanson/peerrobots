package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestPeersOwnGitRunsNoHooks(t *testing.T) {
	call := regexp.MustCompile(`(?:exec\.Command(?:Context)?\([^"\n]*"git"|standin\.Git\().*`)
	reads := regexp.MustCompile(`"(rev-parse|rev-list|config|symbolic-ref|diff)"`)
	readers := map[string]bool{"hireauth/runtime.go": true, "engage/hire_planned.go": true, "worktree/lanepin.go": true, "worktree/lanegit.go": true}
	seen := 0
	for _, root := range []string{".", "../../internal/peer"} {
		if err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
			if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.Contains(path, "hostilerepo") {
				return err
			}
			raw, err := os.ReadFile(path)
			for _, line := range call.FindAllString(string(raw), -1) {
				seen++
				name := filepath.ToSlash(filepath.Join(filepath.Base(filepath.Dir(path)), filepath.Base(path)))
				bare := strings.Contains(line, `, args...)`) && readers[name]
				if strings.Contains(line, "--git-dir\"") != (name == "seatfile/gitdir.go" || name == "bead/trust.go") || strings.Contains(line, "--git-dir=") {
					t.Errorf("%s: call seatfile.GitAt, which also stops Git from fetching through a program the repository names:\n%s", path, line)
				}
				if !strings.Contains(line, "NoHooks") && !reads.MatchString(line) && !bare {
					t.Errorf("%s: this Git call can run a hook that a hire committed; pass -c seatfile.NoHooks:\n%s", path, line)
				}
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	if seen < 15 {
		t.Fatalf("found only %d Git calls, so the search itself is broken", seen)
	}
}
