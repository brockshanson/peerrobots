//go:build darwin || linux

package sharedfolders

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const Text = "FAKE-CANARY"

func Plant(t *testing.T) (dirs []string) {
	t.Helper()
	places := []string{"/tmp", "/var/tmp"}
	if runtime.GOOS == "darwin" {
		places = append(places, filepath.Join("/Users", "Shared"))
		for _, name := range []string{"DARWIN_USER_TEMP_DIR", "DARWIN_USER_CACHE_DIR", "DARWIN_USER_DIR"} {
			out, err := exec.Command("/usr/bin/getconf", name).Output()
			if err != nil {
				t.Fatal(err)
			}
			places = append(places, strings.TrimSpace(string(out)))
		}
	} else {
		places = append(places, "/dev/shm", fmt.Sprintf("/run/user/%d", os.Getuid()))
	}
	for _, place := range places {
		dir, err := os.MkdirTemp(place, "peer-shared-")
		if err != nil {
			if strings.HasSuffix(place, "/tmp") {
				t.Fatal(err)
			}
			t.Logf("no folder in %s: %v", place, err)
			continue
		}
		if dir, err = filepath.EvalSymlinks(dir); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(dir) })
		if err := os.WriteFile(filepath.Join(dir, "f"), []byte(Text), 0o600); err != nil {
			t.Fatal(err)
		}
		dirs = append(dirs, dir)
	}
	return dirs
}

func Script(dirs []string) string {
	var script strings.Builder
	for i, dir := range dirs {
		fmt.Fprintf(&script, "test \"$(cat '%s/f' 2>/dev/null)\" = %s && echo READ%d:; (echo x > '%s/w') 2>/dev/null && echo WROTE%d:; ", dir, Text, i, dir, i)
	}
	return script.String() + "echo END"
}

func Check(t *testing.T, dirs []string, out string, reads bool) {
	t.Helper()
	if !strings.Contains(out, "END") {
		t.Fatalf("control: the command did not finish: %s", out)
	}
	for i, dir := range dirs {
		if got := strings.Contains(out, fmt.Sprintf("READ%d:", i)); got != (reads && !strings.HasPrefix(dir, "/dev/shm/")) {
			t.Errorf("read %s: %v", dir, got)
		}
		if _, err := os.Stat(filepath.Join(dir, "w")); err == nil {
			t.Errorf("wrote to %s", dir)
		}
	}
}
