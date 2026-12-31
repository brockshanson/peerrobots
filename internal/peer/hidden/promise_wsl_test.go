package hidden

import (
	"runtime"
	"slices"
	"testing"
)

func TestPromiseWSLgsSecondMountIsHidden(t *testing.T) {
	const mount = "/mnt/wslg/distro"
	none := func(string) string { return "" }
	if !slices.Contains(places("/srv/me", "linux", none), mount) {
		t.Errorf("the list for Linux leaves %s open", mount)
	}
	if slices.Contains(places("/srv/me", "darwin", none), mount) {
		t.Errorf("the list for macOS names %s", mount)
	}
	files := Files{Paths: []string{mount}}
	if runtime.GOOS != "windows" && (files.Holds(mount+"/srv/me/.ssh/id_ed25519") == "" || files.Holds("/srv/me/project/main.go") != "" || files.Holds("/mnt/wslg/runtime-dir") != "") {
		t.Error("the mount must cover the files under it, and nothing beside it")
	}
}
