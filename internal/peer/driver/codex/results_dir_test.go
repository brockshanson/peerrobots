package codex

import (
	"path/filepath"
	"testing"
)

func TestCodexIsSavedInPeersOwnDataFolder(t *testing.T) {
	home, data := t.TempDir(), t.TempDir()
	at := func(xdg string) string {
		getenv := func(name string) string { return map[string]string{"HOME": home, "XDG_DATA_HOME": xdg}[name] }
		d := New(Config{Getenv: getenv, BlobRoot: t.TempDir()})
		return d.resultsDir(launchPlan{env: []string{"HOME=" + home}})
	}
	if got, want := at(data), filepath.Join(data, "peerrobots", "checks"); got != want {
		t.Errorf("with XDG_DATA_HOME: %s, want %s", got, want)
	}
	if got, err := filepath.Rel(home, at("")); err != nil || !filepath.IsLocal(got) {
		t.Errorf("without it: %s is outside the home folder (%v)", got, err)
	}
}
