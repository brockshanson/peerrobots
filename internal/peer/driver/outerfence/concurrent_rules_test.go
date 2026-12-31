package outerfence

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/proctest"
)

func TestConcurrentJobRuleInputs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Darwin probe creates a symlink and this stand-in uses bash")
	}
	const probe = `#!/usr/bin/env bash
set -eu
[[ "$1" == -f && -s "$2" ]] || exit 2
root="${2%/*}"
[[ -L "$root/work/.agents/mcp_config.json" ]] || exit 3
for file in home/f work/f work/hidden work/.agents/hooks.json work/.agents/mcp_config.json work/.agents/skills/s; do
    [[ "$(<"$root/$file")" == peer-job-canary ]] || exit 4
done
: > "$root.checked"
exit 71
`
	const count = 3
	proctest.Run(t, count, func(dir string) {
		if err := os.WriteFile(filepath.Join(dir, "inspect"), []byte(probe), 0o700); err != nil {
			t.Fatal(err)
		}
	}, func(p *proctest.Process) {
		err := CheckDarwinJobRules(t.Context(), filepath.Join(p.Dir, "inspect"), p.Dir, false, false)
		if err == nil || !strings.Contains(err.Error(), "exit status 71") {
			t.Fatalf("expected the stand-in to stop after checking all inputs: %v", err)
		}
	}, func(dir string) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		checked := 0
		for _, entry := range entries {
			if entry.IsDir() {
				t.Errorf("probe left %s behind", entry.Name())
			}
			if strings.HasSuffix(entry.Name(), ".checked") {
				checked++
			}
		}
		if checked != count {
			t.Fatalf("checked %d roots, want %d", checked, count)
		}
	})
}
