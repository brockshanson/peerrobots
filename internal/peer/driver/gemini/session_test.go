package gemini

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func TestKeepConversationTakesOnlyTheConversation(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("SECRET"), 0o600); err != nil {
		t.Fatal(err)
	}
	id := "conv-1"
	for _, tc := range []struct {
		name  string
		plant func(home, dir string) error
		id    string
		kept  bool
	}{
		{"regular file", func(_, dir string) error { return os.WriteFile(filepath.Join(dir, "conv-1.db"), []byte("new"), 0o600) }, id, true},
		{"file link", func(_, dir string) error { return os.Symlink(secret, filepath.Join(dir, "conv-1.db")) }, id, false},
		{"link inside the folder", func(_, dir string) error {
			if err := os.WriteFile(filepath.Join(dir, "other.db"), []byte("OTHER"), 0o600); err != nil {
				return err
			}
			return os.Symlink("other.db", filepath.Join(dir, "conv-1.db"))
		}, id, false},
		{"journal link", func(_, dir string) error {
			if err := os.WriteFile(filepath.Join(dir, "conv-1.db"), []byte("new"), 0o600); err != nil {
				return err
			}
			return os.Symlink(secret, filepath.Join(dir, "conv-1.db-wal"))
		}, id, false},
		{"folder link", func(_, dir string) error {
			real := filepath.Join(filepath.Dir(secret), "real")
			if err := os.MkdirAll(real, 0o700); err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(real, "conv-1.db"), []byte("SECRET"), 0o600); err != nil {
				return err
			}
			if err := os.Remove(dir); err != nil {
				return err
			}
			return os.Symlink(real, dir)
		}, id, false},
		{"path as id", func(home, _ string) error {
			return os.WriteFile(filepath.Join(home, "x.db"), []byte("SECRET"), 0o600)
		}, "../../../x", false},
		{"no file", func(_, _ string) error { return nil }, id, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sh := &scopedHome{Root: t.TempDir()}
			dir := filepath.Join(sh.Root, filepath.FromSlash(conversationsRelDir))
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			token := filepath.Join(sh.Root, filepath.FromSlash(oauthTokenRelPath))
			if err := os.WriteFile(token, []byte("TOKEN"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := tc.plant(sh.Root, dir); err != nil {
				t.Skipf("cannot plant this case here: %v", err)
			}
			var stderr strings.Builder
			d := newTestDriver(Config{SessionRoot: filepath.Join(t.TempDir(), "sessions"), Stderr: &stderr})
			e := testEngagement()
			old := filepath.Join(d.cfg.SessionRoot, e.EngagementID)
			if err := os.MkdirAll(old, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(old, "conv-1.db"), []byte("old"), 0o600); err != nil {
				t.Fatal(err)
			}
			d.keepConversation(e, sh, &envelope.Envelope{Continuation: envelope.Continuation{Kind: continuationKind, ID: &tc.id}})
			var kept []string
			_ = filepath.WalkDir(d.cfg.SessionRoot, func(path string, entry os.DirEntry, err error) error {
				if err == nil && !entry.IsDir() {
					data, _ := os.ReadFile(path)
					kept = append(kept, entry.Name()+"="+string(data))
				}
				return err
			})
			want := e.EngagementID + ".lock="
			if tc.kept {
				want = "conv-1.db=new," + want
			}
			if got := strings.Join(kept, ","); got != want {
				t.Fatalf("kept %q, want %q", got, want)
			}
			if warned := strings.Contains(stderr.String(), "peer nudge will refuse it"); warned == tc.kept {
				t.Fatalf("kept=%t but stderr = %q", tc.kept, stderr.String())
			}
		})
	}
}
