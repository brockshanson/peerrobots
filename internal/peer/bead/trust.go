package bead

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
	"github.com/peerrobots/peerrobots/internal/peer/standin"
)

// TrustCommand records the user's yes for the project they are in.
const TrustCommand = "peer trust beads"

// UntrustedError means the user hasn't said that bd may run in this project. bd runs hooks and reads settings that the project's own files supply, outside every sandbox.
type UntrustedError struct{ Project string }

func (e *UntrustedError) Error() string {
	return "Beads isn't turned on for " + e.Project + ": " + e.Why()
}

// Why says what is at stake and what to run.
func (e *UntrustedError) Why() string {
	return "bd can run this project's own scripts outside the sandbox. If you trust the project, run this once in it: " + TrustCommand
}

func trustFile() (string, error) {
	seats, err := seatpaths.ConfigPath(nil, nil)
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(seats), "beads-projects.json"), nil
}

func trusted() ([]string, string, error) {
	path, err := trustFile()
	if err != nil {
		return nil, "", err
	}
	raw, err := fsutil.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, path, nil
	}
	if err != nil {
		return nil, path, err
	}
	var projects []string
	if err := json.Unmarshal(raw, &projects); err != nil {
		return nil, path, fmt.Errorf("%s is damaged: %w", path, err)
	}
	return projects, path, nil
}

// project names the repository dir is in. Every linked worktree has the repository's name, but only when the repository lists it, because a folder's own .git file can point anywhere.
func project(ctx context.Context, dir string) (key, top string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := standin.Git(ctx, "-c", "core.fsmonitor=false", "-c", seatfile.NoHooks, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-dir", "--git-common-dir")
	cmd.Dir, cmd.WaitDelay = dir, time.Second
	cmd.Env = seatfile.WithoutGitEnv(os.Environ())
	out, err := cmd.Output()
	if err != nil {
		return "", "", fmt.Errorf("find the project for Beads: %w", err)
	}
	lines := strings.Split(strings.TrimRight(string(out), "\r\n"), "\n")
	if len(lines) != 3 {
		return "", "", errors.New("find the project for Beads: Git named no project folder")
	}
	for i, line := range lines {
		if lines[i], err = seatfile.RealPath(filepath.FromSlash(strings.TrimSuffix(line, "\r"))); err != nil {
			return "", "", fmt.Errorf("find the project for Beads: %w", err)
		}
	}
	top, admin, common := lines[0], lines[1], lines[2]
	if own, err := seatfile.RealPath(filepath.Join(top, ".git")); err == nil && own == common {
		return common, top, nil
	}
	if back, err := fsutil.ReadFile(filepath.Join(admin, "gitdir")); err == nil && filepath.Dir(admin) == filepath.Join(common, "worktrees") {
		link := filepath.FromSlash(strings.TrimSpace(string(back)))
		if !filepath.IsAbs(link) {
			link = filepath.Join(admin, link)
		}
		if home, err := seatfile.RealPath(filepath.Dir(link)); err == nil && home == top {
			return common, top, nil
		}
	}
	return top + "\n" + common, top, nil
}

// CheckTrust returns an *UntrustedError until the user has turned Beads on for the project that holds dir.
func CheckTrust(ctx context.Context, dir string) error {
	key, top, err := project(ctx, dir)
	if err != nil {
		return err
	}
	projects, _, err := trusted()
	if err != nil {
		return err
	}
	if !slices.Contains(projects, key) {
		return &UntrustedError{Project: top}
	}
	return nil
}

func SetTrust(ctx context.Context, dir string, on bool) (top string, changed bool, err error) {
	key, top, err := project(ctx, dir)
	if err != nil {
		return "", false, err
	}
	path, err := trustFile()
	if err != nil {
		return "", false, err
	}
	unlock, err := seatpaths.Lock(path)
	if err != nil {
		return "", false, err
	}
	defer unlock()
	projects, _, err := trusted()
	if err != nil {
		return "", false, err
	}
	if slices.Contains(projects, key) == on {
		return top, false, nil
	}
	if on {
		projects = append(projects, key)
	} else {
		projects = slices.DeleteFunc(projects, func(p string) bool { return p == key })
	}
	raw, err := json.MarshalIndent(projects, "", "  ")
	if err != nil {
		return "", false, err
	}
	return top, true, fsutil.WriteFile(path, append(raw, '\n'), 0o600)
}
