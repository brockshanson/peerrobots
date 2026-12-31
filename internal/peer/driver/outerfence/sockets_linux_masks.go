package outerfence

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// SessionBusCandidates names the sockets of D-Bus, the systemd manager, and Docker or Podman, which run commands outside the fence for this user.
// Through either, `systemd-run --user` has the unfenced user manager run a
// command for the seat: Fencebreak FB-X-12 wrote outside a bwrap fence that way.
// These are Linux paths inside a bwrap argv, so they use slash semantics on every GOOS (Windows: uid -1).
func SessionBusCandidates() []string {
	var out []string
	if uid := os.Getuid(); uid >= 0 {
		run := path.Join("/run/user", strconv.Itoa(uid))
		out = append(out, inRuntimeFolder(run)...)
	}
	if dir := os.Getenv("XDG_RUNTIME_DIR"); path.IsAbs(dir) {
		out = append(out, inRuntimeFolder(dir)...)
	}
	out = append(out, "/run/podman/podman.sock")
	if home, err := os.UserHomeDir(); err == nil {
		out = append(out, path.Join(home, ".docker", "desktop", "docker.sock"), path.Join(home, ".docker", "run", "docker.sock"))
	}
	for _, name := range []string{"DOCKER_HOST", "CONTAINER_HOST"} {
		if p, ok := strings.CutPrefix(os.Getenv(name), "unix://"); ok && path.IsAbs(p) {
			out = append(out, p)
		}
	}
	for _, part := range strings.Split(os.Getenv("DBUS_SESSION_BUS_ADDRESS"), ";") {
		for _, kv := range strings.Split(strings.TrimPrefix(part, "unix:"), ",") {
			if p, ok := strings.CutPrefix(kv, "path="); ok && path.IsAbs(p) {
				out = append(out, p)
			}
		}
	}
	return out
}

func inRuntimeFolder(dir string) []string {
	return []string{path.Join(dir, "bus"), path.Join(dir, "systemd", "private"), path.Join(dir, "docker.sock"), path.Join(dir, "podman", "podman.sock")}
}

// ExistingSockets resolves candidates and keeps each distinct path that is a socket.
func ExistingSockets(candidates []string) []string {
	var out []string
	for _, c := range candidates {
		real, err := filepath.EvalSymlinks(c)
		if err != nil {
			continue
		}
		if fi, err := os.Stat(real); err != nil || fi.Mode()&os.ModeSocket == 0 {
			continue
		}
		if !slices.Contains(out, real) {
			out = append(out, real)
		}
	}
	return out
}

// LaneGitFile names a linked worktree's .git pointer file, the one path
// inside a writable worktree a fence must keep read-only (Fencebreak FB-GIT-01).
func LaneGitFile(worktree string) []string {
	p := filepath.Join(worktree, ".git")
	fi, err := os.Lstat(p)
	if err == nil && fi.Mode().IsRegular() || err != nil && !errors.Is(err, fs.ErrNotExist) {
		return []string{p}
	}
	return nil
}
