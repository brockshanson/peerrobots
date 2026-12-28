package gemini

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOnlyRootCanReplace(t *testing.T) {
	system, err := filepath.EvalSymlinks("/usr/bin/env")
	if err != nil {
		t.Fatal(err)
	}
	if onlyRootCanReplace(system) != (os.Geteuid() != 0) {
		t.Errorf("%s was judged wrongly for user %d", system, os.Geteuid())
	}
	t.Chdir(filepath.Dir(system))
	for _, odd := range []string{filepath.Base(system), filepath.Dir(system) + "/../" + filepath.Base(filepath.Dir(system)) + "/" + filepath.Base(system)} {
		if onlyRootCanReplace(odd) {
			t.Errorf("%s was accepted, though its folders were not all checked", odd)
		}
	}
	mine := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(mine, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if onlyRootCanReplace(mine) || onlyRootCanReplace("/usr/bin/no-such-agy") {
		t.Error("a file in a shared folder, or a missing one, was treated as root's alone")
	}
}
