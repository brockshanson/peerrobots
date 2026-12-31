package proctest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// CheckScratch holds three driver probes just after they plant their inputs.
// The cancelled context and missing program keep the launch path inert.
func CheckScratch(t *testing.T, prefix string, files map[string]string, run func(context.Context, string, func(string)) error) {
	t.Helper()
	Run(t, 3, nil, func(p *Process) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		var parent string
		roots := func() []string {
			entries, err := os.ReadDir(parent)
			if err != nil {
				t.Fatal(err)
			}
			var dirs []string
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), prefix) {
					dirs = append(dirs, filepath.Join(parent, e.Name()))
				}
			}
			return dirs
		}
		err := run(ctx, p.Dir, func(dir string) {
			parent = dir
			p.Barrier()
			dirs := roots()
			if len(dirs) != p.count {
				t.Fatalf("expected %d private roots, got %v", p.count, dirs)
			}
			for _, root := range dirs {
				for file, want := range files {
					b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
					if err != nil || !strings.Contains(string(b), want) || (want == "" && len(b) != 0) {
						t.Fatalf("unexpected %s in %s (%d bytes): %v", file, root, len(b), err)
					}
				}
			}
			p.Barrier()
		})
		if err == nil || parent == "" {
			t.Fatalf("expected probe to stop after writing fixtures: %v", err)
		}
		p.Barrier()
		if left := roots(); len(left) != 0 {
			t.Fatalf("probe left %v", left)
		}
	}, nil)
}
