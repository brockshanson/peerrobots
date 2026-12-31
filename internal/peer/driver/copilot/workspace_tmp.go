package copilot

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
)

const workspaceTmpDirName = ".peer-tmp"

func workspaceGoBuildDir(worktree string) string {
	return filepath.Join(worktree, workspaceTmpDirName, "go-build")
}

func workspaceGoTmpDir(worktree string) string {
	return filepath.Join(worktree, workspaceTmpDirName, "go-tmp")
}

func prepareWorkspaceGoCache(worktree string) (func(), error) {
	root := filepath.Join(worktree, workspaceTmpDirName)
	paths := []string{root, workspaceGoBuildDir(worktree), workspaceGoTmpDir(worktree)}
	existing := make(map[string]bool, len(paths))
	for _, path := range paths {
		fi, err := os.Lstat(path)
		switch {
		case err == nil:
			if fi.Mode()&os.ModeSymlink != 0 {
				return nil, fmt.Errorf("copilot: refusing workspace Go cache symlink: %s", path)
			}
			if !fi.IsDir() {
				return nil, fmt.Errorf("copilot: workspace Go cache path is not a directory: %s", path)
			}
			existing[path] = true
		case os.IsNotExist(err):
			// Check every path before creating one so a planted descendant symlink cannot be followed.
		default:
			return nil, fmt.Errorf("copilot: inspect workspace Go cache directory: %w", err)
		}
	}

	created := make([]string, 0, len(paths))
	for _, path := range paths {
		if existing[path] {
			continue
		}
		rel, err := filepath.Rel(worktree, path)
		if err == nil {
			err = seatfile.MkdirAll(worktree, rel, 0o700)
		}
		if err != nil {
			for i := len(created) - 1; i >= 0; i-- {
				_ = os.RemoveAll(created[i])
			}
			return nil, fmt.Errorf("copilot: create workspace Go cache directory: %w", err)
		}
		created = append(created, path)
	}
	seatfile.ExcludeFromGit(worktree, "/"+workspaceTmpDirName+"/", "peer: copilot seat Go caches")
	return func() {
		if !existing[root] {
			_ = os.RemoveAll(root)
			return
		}
		top, err := os.OpenRoot(worktree)
		if err != nil {
			return
		}
		defer top.Close()
		for i := len(created) - 1; i >= 0; i-- {
			_ = top.RemoveAll(filepath.Join(workspaceTmpDirName, filepath.Base(created[i])))
		}
	}, nil
}
