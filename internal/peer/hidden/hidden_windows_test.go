package hidden

import (
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
)

func windowsWorld(t *testing.T) (string, func(string) string) {
	t.Helper()
	home, err := seatfile.RealPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{"USERPROFILE": home, "APPDATA": filepath.Join(home, "AppData", "Roaming"), "LOCALAPPDATA": filepath.Join(home, "AppData", "Local")}
	return home, func(k string) string { return vars[k] }
}

func TestAPlaceBehindAJunctionIsHiddenWhereItReallyIs(t *testing.T) {
	home, getenv := windowsWorld(t)
	real, place := filepath.Join(home, "dotfiles", "ssh"), filepath.Join(home, ".ssh")
	write(t, filepath.Join(real, "id"), "")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", place, real).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v\n%s", err, out)
	}
	files, err := Load(getenv, "windows")
	if err != nil || !slices.Contains(files.Paths, place) || !slices.Contains(files.Paths, real) {
		t.Fatalf("%v\n%q", err, files.Paths)
	}
	for _, dir := range []string{real, place, strings.ToUpper(real), filepath.Join(place, "sub")} {
		if files.Holds(dir) == "" {
			t.Errorf("a job in %s would start", dir)
		}
	}
	if held := files.Holds(filepath.Join(home, "project")); held != "" {
		t.Errorf("an ordinary folder counts as hidden by %s", held)
	}
}

func TestToolSignInsAreHiddenOnWindows(t *testing.T) {
	home, usual := windowsWorld(t)
	node, link, venv := filepath.Join(home, "nvm", "v24"), filepath.Join(home, "nodejs"), filepath.Join(home, "venv")
	write(t, filepath.Join(node, "node.exe"), "")
	write(t, filepath.Join(venv, "Scripts", "python.exe"), "")
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, node).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v\n%s", err, out)
	}
	vars := map[string]string{"PATH": link + ";" + filepath.Join(venv, "Scripts"), "CARGO_HOME": filepath.Join(home, "cargo")}
	files, err := Load(func(k string) string {
		if v := vars[k]; v != "" {
			return v
		}
		return usual(k)
	}, "windows")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`nodejs\etc\npmrc`, `nvm\v24\etc\npmrc`, `venv\pip.ini`, `venv\Scripts\pip.ini`, `pip\pip.ini`, `AppData\Roaming\pip\pip.ini`,
		`AppData\Roaming\npm\etc\npmrc`, `.npmrc`, `.pypirc`, `cargo\credentials.toml`, `cargo\credentials`, `.cargo\credentials.toml`,
	} {
		if !slices.Contains(files.Paths, filepath.Join(home, want)) {
			t.Errorf("not hidden: %s", want)
		}
	}
	if _, err := files.Rules(""); err != nil {
		t.Error(err)
	}
}
