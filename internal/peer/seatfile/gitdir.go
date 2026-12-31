package seatfile

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/peerrobots/peerrobots/internal/peer/standin"
)

var adminDirs sync.Map

func adminKey(dir string) string {
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if real, err := RealPath(dir); err == nil {
		dir = real
	}
	return dir
}

// AdminDir is dir's own folder in the repository that made it, as peer learned it before a job could rewrite dir/.git. It is "" for a folder peer was never told about.
func AdminDir(dir string) string {
	admin, _ := adminDirs.Load(adminKey(dir))
	path, _ := admin.(string)
	return path
}

// KnowGit records the admin folder that the caller found from the repository's own side.
func KnowGit(dir, admin string) {
	if real, err := RealPath(admin); err == nil && admin != "" {
		adminDirs.Store(adminKey(dir), real)
	}
}

// TrustGit records what dir/.git names now. Call it only for a folder no job has run in yet.
func TrustGit(dir string) {
	if admin := readAdminDir(dir); admin != "" {
		adminDirs.LoadOrStore(adminKey(dir), admin)
	}
}

// StillPointsHome reports whether dir/.git still names the folder peer recorded.
func StillPointsHome(dir string) bool {
	admin := AdminDir(dir)
	return admin != "" && readAdminDir(dir) == admin
}

// GitAt runs Git on one repository folder. Its settings can name programs, so it runs no hook and fetches nothing for a missing object.
func GitAt(ctx context.Context, gitDir string, args ...string) *exec.Cmd {
	cmd := standin.Git(ctx, append([]string{"--no-optional-locks", "-c", NoHooks, "-c", "core.fsmonitor=false", "--git-dir", gitDir}, args...)...)
	cmd.Env = append(WithoutGitEnv(os.Environ()), NoFetch...)
	return cmd
}

// NoFetch stops Git from starting a remote's program. Git before 2.45 ignores the first.
var NoFetch = []string{"GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=none"}

func WithoutGitEnv(env []string) []string {
	var out []string
	for _, kv := range env {
		if !strings.HasPrefix(strings.ToUpper(kv), "GIT_") {
			out = append(out, kv)
		}
	}
	return out
}
