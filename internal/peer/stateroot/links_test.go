package stateroot

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func linkTo(t *testing.T, target, link string) {
	t.Helper()
	if err := errors.Join(os.MkdirAll(filepath.Dir(link), 0o700), os.Symlink(target, link)); err != nil {
		if runtime.GOOS == "windows" {
			t.Skip("links need a Windows setting")
		}
		t.Fatal(err)
	}
}

func linked(err error) bool {
	var e *LinkedError
	return errors.As(err, &e)
}

func inProject(t *testing.T) (project, root string) {
	t.Helper()
	project = t.TempDir()
	t.Setenv("PEERROBOTS_DIR", "")
	t.Chdir(project)
	return project, Resolve()
}

func TestRecordsAreNotWrittenThroughALink(t *testing.T) {
	for _, name := range []string{".", "registry", "blobs/sha256", "a/b/c/d"} {
		for _, below := range []string{"", "e/f/g/h"} {
			t.Run(name+" "+below, func(t *testing.T) {
				_, root := inProject(t)
				outside := t.TempDir()
				at := filepath.Join(root, filepath.FromSlash(name))
				linkTo(t, outside, at)
				if err := MkdirAll(filepath.Join(at, filepath.FromSlash(below)), 0o700); !linked(err) {
					t.Errorf("got %v", err)
				}
				if left, err := os.ReadDir(outside); err != nil || len(left) != 0 {
					t.Errorf("outside holds %v, %v", left, err)
				}
			})
		}
	}
}

func TestARecordFileThatIsALinkIsRefused(t *testing.T) {
	_, root := inProject(t)
	outside := filepath.Join(t.TempDir(), "none")
	path := filepath.Join(root, "events", "events.jsonl")
	if err := RefuseLinks(path); err != nil {
		t.Fatal(err)
	}
	linkTo(t, outside, path)
	if err := RefuseLinks(path); !linked(err) {
		t.Errorf("got %v", err)
	}
}

func TestRecordsMayStandBehindTheUsersOwnLinks(t *testing.T) {
	project, root := inProject(t)
	if err := MkdirAll(filepath.Join(root, "registry"), 0o700); err != nil {
		t.Fatal(err)
	}
	chosen := filepath.Join(t.TempDir(), ".peerrobots")
	linkTo(t, t.TempDir(), chosen)
	projectLink := filepath.Join(t.TempDir(), "project")
	linkTo(t, project, projectLink)
	for _, dir := range []string{chosen, filepath.Join(projectLink, ".peerrobots")} {
		t.Setenv("PEERROBOTS_DIR", dir)
		if err := errors.Join(MkdirAll(filepath.Join(dir, "events"), 0o700), RefuseLinks(filepath.Join(dir, "events", "events.jsonl"))); err != nil {
			t.Errorf("%s: %v", dir, err)
		}
	}
	t.Setenv("PEERROBOTS_DIR", "")
	t.Chdir(projectLink)
	if err := MkdirAll(filepath.Join(Resolve(), "blobs"), 0o700); err != nil {
		t.Error(err)
	}
	other := filepath.Join(t.TempDir(), "other")
	linkTo(t, t.TempDir(), other)
	if err := MkdirAll(filepath.Join(other, "logs"), 0o700); err != nil {
		t.Error(err)
	}
}
