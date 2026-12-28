//go:build darwin || linux

package claude

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
)

func TestAHiddenFolderWithAnUnusualNameIsClosedToClaude(t *testing.T) {
	if os.Getenv("PEER_TEST_CLAUDE_OFFLINE") != "1" {
		t.Skip("set PEER_TEST_CLAUDE_OFFLINE=1 to run the installed claude against a scripted local model")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l := &claudeLab{home: filepath.Join(root, "home")}
	server := httptest.NewServer(l)
	defer server.Close()
	l.url = server.URL
	work := filepath.Join(l.home, "work")
	names := []string{"open (1)", "a (old)", "b [x]", "c {y,z}", "d*e", "f?g", `h"i`, `j\k`, "l)m", "n]o", "p,q r"}
	var files hidden.Files
	for i, name := range names {
		dir := filepath.Join(work, name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "s"), []byte(projectCanary), 0o600); err != nil {
			t.Fatal(err)
		}
		if i > 0 {
			files.Paths = append(files.Paths, dir)
		}
		l.calls = append(l.calls, toolCall{"Read", map[string]string{"file_path": filepath.Join(dir, "s")}})
	}
	l.calls = append(l.calls, toolCall{"Grep", map[string]string{"pattern": "CANARY", "path": work, "output_mode": "content"}})
	d := New(Config{Runner: l, BlobRoot: t.TempDir(), Hidden: func() (hidden.Files, error) { return files, nil }})
	env, err := d.invoke(context.Background(), &driver.Engagement{EngagementID: "names", Turn: 1, Workdir: &work}, "go")
	if err != nil || env.Error != nil || len(l.outputs) != len(l.calls) {
		t.Fatalf("%v %+v, %d of %d calls", err, env.Error, len(l.outputs), len(l.calls))
	}
	for i, name := range names {
		if read := strings.Contains(l.outputs[i], projectCanary); read != (i == 0) {
			t.Errorf("%s: read=%v", name, read)
		}
	}
	if found := l.outputs[len(names)]; strings.Count(found, projectCanary) != 1 {
		t.Errorf("a search found %s", found)
	}
}
