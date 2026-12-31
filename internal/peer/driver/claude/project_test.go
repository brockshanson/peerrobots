package claude

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/project"
)

func TestAHiddenFolderAroundTheAskLeavesOnlyTheAskOpen(t *testing.T) {
	state, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	own := state + "/scratch/eng_01abc"
	if err := os.MkdirAll(own, 0o700); err != nil {
		t.Fatal(err)
	}
	patterns, err := closedAround([]string{state, state + "/scratch/eng_01abc/.env", "/elsewhere"}, own)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(patterns, "/elsewhere") || !slices.Contains(patterns, own+"/.env") || slices.Contains(patterns, state) {
		t.Errorf("%q", patterns)
	}
	for name, closed := range map[string]bool{
		"scratch": false, "scratch/eng_01abc": false, "SCRATCH/ENG_01ABC": false,
		"engagements": true, "s": true, "scratchy": true, "blobs": true, "Zed": true, "~x": true, "\u00e9": true,
		"scratch/eng_01abd": true, "scratch/eng_01abcd": true, "scratch/eng_01ab": true, "scratch/xng_01abc": true, "scratch/eng-01abc": true,
	} {
		hit := slices.ContainsFunc(patterns, func(p string) bool {
			for _, name := range []string{name, strings.ToLower(name), strings.ToUpper(name)} {
				if ok, err := path.Match(p, state+"/"+name); err != nil || ok {
					return true
				}
			}
			return false
		})
		if hit != closed {
			t.Errorf("%s: closed %v, want %v", name, hit, closed)
		}
	}
}

func TestAProjectAskNamesTheProjectAndItsClosedFiles(t *testing.T) {
	own := t.TempDir()
	view := &project.View{Place: project.Place{Dir: "/w/repo"}, Hide: []string{"/w/repo/.env"}}
	d := New(Config{Runner: &fakeRunner{}, BlobRoot: t.TempDir(), Platform: "darwin"})
	args := func(e *driver.Engagement) (string, error) {
		out, err := d.turnArgs(e, "m", "--session-id", "s", "q")
		return strings.Join(out, " "), err
	}
	if out, err := args(&driver.Engagement{Workdir: &own, Project: view}); err != nil || strings.Contains(out, "/w/repo") {
		t.Errorf("a plain ask was given the project: %s %v", out, err)
	}
	if !d.ReadProject() {
		t.Fatal("the project limit was refused")
	}
	if out, err := args(&driver.Engagement{Workdir: &own, Project: view}); err != nil || !strings.Contains(out, "--add-dir=/w/repo ") || !strings.Contains(out, "Read(//w/repo/.env)") {
		t.Errorf("%s %v", out, err)
	}
	if out, err := args(&driver.Engagement{Workdir: &own}); err == nil {
		t.Errorf("an ask with no known project started: %s", out)
	}
	if w := New(Config{Platform: "windows"}); w.ReadProject() || !w.ReadsOnlyOwnFolder() {
		t.Error("Windows offers a limit that was not measured there")
	}
}

func TestAnAskThatMayReadAnythingOpensItsProjectButNoHiddenFile(t *testing.T) {
	own := t.TempDir()
	files := func() (hidden.Files, error) { return hidden.Files{Paths: []string{"/w/repo/keys"}}, nil }
	d := New(Config{Runner: &fakeRunner{}, BlobRoot: t.TempDir(), Platform: "darwin", Hidden: files})
	if !d.OpenProject() {
		t.Fatal("the project was refused")
	}
	out, err := d.turnArgs(&driver.Engagement{Workdir: &own, Project: &project.View{Place: project.Place{Dir: "/w/repo"}}}, "m", "--session-id", "s", "q")
	if got := strings.Join(out, " "); err != nil || !strings.Contains(got, "--add-dir=/w/repo ") || !strings.Contains(got, "Read(//w/repo/keys)") {
		t.Errorf("%s %v", got, err)
	}
	if New(Config{Platform: "windows"}).OpenProject() {
		t.Error("Windows opens a project that was not measured there")
	}
}
