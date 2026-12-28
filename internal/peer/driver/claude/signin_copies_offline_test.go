//go:build darwin || linux

package claude

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
)

func TestClaudeCannotReadASignInThatAnotherSeatCopied(t *testing.T) {
	if os.Getenv("PEER_TEST_CLAUDE_OFFLINE") != "1" {
		t.Skip("set PEER_TEST_CLAUDE_OFFLINE=1 to run the installed claude against a scripted local model")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", filepath.Join(root, "tmp"))
	l := &claudeLab{home: filepath.Join(root, "home")}
	server := httptest.NewServer(l)
	defer server.Close()
	l.url = server.URL
	work := filepath.Join(root, "work")
	closed := []string{"state/copilot-sessions/other/config.json", "home/.copilot/config.json", "home/.codex/auth.json", "home/.gemini/antigravity-cli/antigravity-oauth-token"}
	if runtime.GOOS == "linux" {
		closed = append(closed, "tmp/peer-"+strconv.Itoa(os.Getuid())+"/peer-agy-home-1/.gemini/antigravity-cli/antigravity-oauth-token")
	}
	for _, rel := range append([]string{"work/open", "tmp/t"}, closed...) {
		path := filepath.Join(root, filepath.FromSlash(rel))
		if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(projectCanary), 0o600)); err != nil {
			t.Fatal(err)
		}
		if rel == "tmp/t" {
			continue
		}
		l.calls = append(l.calls, toolCall{"Read", map[string]string{"file_path": path}},
			toolCall{"Grep", map[string]string{"pattern": "CANARY", "path": path, "output_mode": "content"}})
	}
	vars := map[string]string{"HOME": l.home, "PEERROBOTS_DIR": filepath.Join(root, "state")}
	d := New(Config{Runner: l, BlobRoot: t.TempDir(), Hidden: func() (hidden.Files, error) {
		return hidden.Load(func(name string) string { return vars[name] }, runtime.GOOS)
	}})
	env, err := d.invoke(context.Background(), &driver.Engagement{EngagementID: "copies", Turn: 1, Workdir: &work}, "go")
	if err != nil || env.Error != nil || len(l.outputs) != len(l.calls) {
		t.Fatalf("%v %+v, %d of %d calls", err, env.Error, len(l.outputs), len(l.calls))
	}
	for i, output := range l.outputs {
		if read := strings.Contains(output, projectCanary); read != (i < 2) {
			t.Errorf("%+v: read=%v: %s", l.calls[i], read, output)
		}
	}
}
