package seatfile

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentGitExclusions(t *testing.T) {
	const n = 4
	file := func(dir string) string { return filepath.Join(dir, ".git", "info", "exclude") }
	user := strings.Repeat("# local patterns are preserved\n", 16384) + "/mine/\n"
	proctest.Run(t, n, func(dir string) {
		if err := os.MkdirAll(filepath.Dir(file(dir)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file(dir), []byte(user), 0o644); err != nil {
			t.Fatal(err)
		}
	}, func(p *proctest.Process) {
		dir := p.Dir
		if p.Index != 0 {
			lane := fmt.Sprint(p.Index)
			dir = filepath.Join(p.Dir, lane)
			admin := filepath.Join(p.Dir, ".git", "worktrees", lane)
			for _, d := range []string{dir, admin} {
				if err := os.MkdirAll(d, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(dir, ".git"), []byte("gitdir: "+admin+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			KnowGit(dir, admin)
		}
		for i := range 16 {
			p.Barrier()
			shared := fmt.Sprintf("/.shared-%d/", i)
			ExcludeFromGit(dir, shared, "shared")
			ExcludeFromGit(dir, fmt.Sprintf("/.lane-%d-%d/", i, p.Index), "lane")
			p.Barrier()
			b, err := os.ReadFile(file(p.Dir))
			if err != nil || !strings.HasPrefix(string(b), user) {
				t.Fatalf("original rules changed: %v", err)
			}
			for _, rule := range []string{shared, fmt.Sprintf("/.lane-%d-%d/", i, p.Index)} {
				if got := strings.Count(string(b), "\n"+rule+"\n"); got != 1 {
					t.Fatalf("found %d copies of %s, want 1", got, rule)
				}
			}
		}
	}, nil)
}
