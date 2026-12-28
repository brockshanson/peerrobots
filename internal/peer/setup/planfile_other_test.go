//go:build !windows

package setup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func refusedPlan(t *testing.T, path, why string) {
	t.Helper()
	_, err := ReadPlanFile(path)
	if !errors.Is(err, ErrPlanFileUnsafe) || !strings.Contains(err.Error(), why) {
		t.Errorf("ReadPlanFile(%s) = %v, want a refusal saying it %q", path, err, why)
	}
}

func TestReadPlanFileRefusesWhatOthersControl(t *testing.T) {
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		why  string
		make func(dir, plan string) string
	}{
		"group can write":  {"changed by other users", func(_, plan string) string { must(os.Chmod(plan, 0o620)); return plan }},
		"anyone can write": {"changed by other users", func(_, plan string) string { must(os.Chmod(plan, 0o602)); return plan }},
		"symbolic link": {"is a link", func(dir, plan string) string {
			link := filepath.Join(dir, "link.json")
			must(os.Symlink(plan, link))
			return link
		}},
		"hard link": {"is a hard link", func(dir, plan string) string {
			link := filepath.Join(dir, "hard.json")
			must(os.Link(plan, link))
			return link
		}},
		"named pipe": {"not a regular file", func(dir, _ string) string {
			pipe := filepath.Join(dir, "pipe")
			must(unix.Mkfifo(pipe, 0o600))
			return pipe
		}},
		"folder anyone can change": {"any user can change", func(dir, plan string) string { must(os.Chmod(dir, 0o777)); return plan }},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			plan := filepath.Join(dir, "plan.json")
			planFile(t, testEnv(t, dir, nil, nil), plan)
			refusedPlan(t, c.make(dir, plan), c.why)
		})
	}
}

func TestReadPlanFileRefusesAnotherUsersFile(t *testing.T) {
	if os.Geteuid() == 0 {
		dir := t.TempDir()
		plan := filepath.Join(dir, "plan.json")
		planFile(t, testEnv(t, dir, nil, nil), plan)
		if err := os.Chown(plan, 65534, -1); err != nil {
			t.Fatal(err)
		}
		refusedPlan(t, plan, "belongs to another user")
		return
	}
	hosts, err := filepath.EvalSymlinks("/etc/hosts")
	if err != nil {
		t.Skip(err)
	}
	refusedPlan(t, hosts, "belongs to another user")
}

func TestReadPlanFileRefusesAnotherUsersFolder(t *testing.T) {
	dir := t.TempDir()
	plan := filepath.Join(dir, "plan.json")
	planFile(t, testEnv(t, dir, nil, nil), plan)
	orig := planUID
	t.Cleanup(func() { planUID = orig })
	planUID = func() int { return orig() + 1 }
	if orig() == 0 {
		t.Skip("root owns the folder, and a folder root owns is trusted")
	}
	refusedPlan(t, plan, "folder that belongs to another user")
}

func TestReadPlanFileAcceptsAPrivatePlanInASharedFolder(t *testing.T) {
	for _, mode := range []os.FileMode{0o775, 0o777 | os.ModeSticky} {
		dir := t.TempDir()
		plan := filepath.Join(dir, "plan.json")
		planFile(t, testEnv(t, dir, nil, nil), plan)
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadPlanFile(plan); err != nil {
			t.Errorf("mode %v: %v", mode, err)
		}
	}
}

func TestReadPlanFileReadsTheFileItChecked(t *testing.T) {
	dir := t.TempDir()
	plan := filepath.Join(dir, "plan.json")
	planFile(t, testEnv(t, dir, nil, nil), plan)
	f, err := openPlanFile(plan)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	swapped := filepath.Join(dir, "swapped.json")
	if err := os.WriteFile(swapped, []byte("planted"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(swapped, plan); err != nil {
		t.Fatal(err)
	}
	head := make([]byte, 1)
	if _, err := f.Read(head); err != nil || head[0] != '{' {
		t.Fatalf("read %q, %v after a swap; want the checked plan", head, err)
	}
}
