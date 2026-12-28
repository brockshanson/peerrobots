package worktree

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCaptureNeedsNoGitIdentity(t *testing.T) {
	requireCaptureAutoGit(t)
	ctx := context.Background()
	for name, tc := range map[string]struct {
		config, env map[string]string
		want        string
		byPeer      bool
	}{
		"set in Git":     {config: map[string]string{"user.name": "Ada", "user.email": "ada@example.invalid"}, want: "Ada <ada@example.invalid>/Ada <ada@example.invalid>"},
		"no settings":    {want: PeerIdentity + "/" + PeerIdentity, byPeer: true},
		"no address":     {config: map[string]string{"user.name": "Ada"}, want: PeerIdentity + "/" + PeerIdentity, byPeer: true},
		"only an author": {config: map[string]string{"author.name": "Ada", "author.email": "ada@example.invalid"}, want: "Ada <ada@example.invalid>/" + PeerIdentity, byPeer: true},
		"set for the session": {env: map[string]string{"GIT_AUTHOR_NAME": "Ada", "GIT_AUTHOR_EMAIL": "ada@example.invalid", "GIT_COMMITTER_NAME": "Bo", "GIT_COMMITTER_EMAIL": "bo@example.invalid"},
			want: "Ada <ada@example.invalid>/Bo <bo@example.invalid>"},
	} {
		t.Run(name, func(t *testing.T) {
			repo := newTestRepo(t)
			home := t.TempDir()
			for _, name := range []string{"HOME", "USERPROFILE", "XDG_CONFIG_HOME"} {
				t.Setenv(name, home)
			}
			for _, name := range []string{"EMAIL", "GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL"} {
				t.Setenv(name, tc.env[name])
			}
			settings := [][]string{{"--remove-section", "user"}, {"user.useConfigOnly", "true"}}
			for key, value := range tc.config {
				settings = append(settings, []string{key, value})
			}
			for _, args := range settings {
				if _, err := run(ctx, repo, "git", append([]string{"config"}, args...)...); err != nil {
					t.Fatal(err)
				}
			}
			before, err := os.ReadFile(filepath.Join(repo, ".git", "config"))
			if err != nil {
				t.Fatal(err)
			}
			branch := BranchName("codex", "eng_who")
			wt, err := Create(ctx, repo, filepath.Join(t.TempDir(), "worktrees"), "eng_who", branch, "")
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(wt, "new.txt"), []byte("new\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			res, err := Capture(ctx, repo, wt, branch, "", "")
			if err != nil || !res.Captured || res.SignedByPeer != tc.byPeer {
				t.Fatalf("%+v %v", res, err)
			}
			if got, err := run(ctx, repo, "git", "log", "-1", "--format=%an <%ae>/%cn <%ce>", branch); err != nil || got != tc.want+"\n" {
				t.Errorf("committed as %q, want %q (%v)", got, tc.want, err)
			}
			after, _ := os.ReadFile(filepath.Join(repo, ".git", "config"))
			if left, err := os.ReadDir(home); string(after) != string(before) || err != nil || len(left) != 0 {
				t.Errorf("peer changed Git's settings: %s %v", after, left)
			}
		})
	}
}
