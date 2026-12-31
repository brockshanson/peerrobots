package agyfreeze

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type TreePin struct {
	Root  string
	Files map[string]string
}

func StageTreeAndFreeze(srcRoot, dirPattern string) (TreePin, error) {
	return stageTreeAndFreeze(srcRoot, dirPattern, "")
}

// StageAppBundleAndFreeze keeps the bundle in its own directory: macOS rejects an app with an unsealed file, such as the owner marker, at its root.
func StageAppBundleAndFreeze(bundle, dirPattern string) (TreePin, error) {
	return stageTreeAndFreeze(bundle, dirPattern, filepath.Base(bundle))
}

func StageFilesAndFreeze(files []string, dirPattern string) (TreePin, error) {
	return stageAndFreeze(dirPattern, "", func(dst string) error {
		for _, src := range files {
			if err := copyTreeFile(src, filepath.Join(dst, filepath.Base(src)), 0o755); err != nil {
				return err
			}
		}
		return nil
	})
}

func stageTreeAndFreeze(srcRoot, dirPattern, subdir string) (TreePin, error) {
	info, err := os.Stat(srcRoot)
	if err != nil {
		return TreePin{}, fmt.Errorf("agyfreeze: stat source tree %s: %w", srcRoot, err)
	}
	if !info.IsDir() {
		return TreePin{}, fmt.Errorf("agyfreeze: source tree %s is not a directory", srcRoot)
	}
	return stageAndFreeze(dirPattern, subdir, func(dst string) error { return copyTreeContents(srcRoot, dst) })
}

func stageAndFreeze(dirPattern, subdir string, fill func(dst string) error) (pin TreePin, err error) {
	root, err := os.MkdirTemp("", dirPattern)
	if err != nil {
		return TreePin{}, fmt.Errorf("agyfreeze: create tree staging dir: %w", err)
	}
	cleanup := true
	defer func() {
		if !cleanup {
			return
		}
		if teardownErr := TeardownTree(TreePin{Root: root}); teardownErr != nil && err != nil {
			err = errors.Join(err, teardownErr)
		}
	}()

	dst := filepath.Join(root, subdir)
	if err := os.MkdirAll(dst, 0o700); err != nil {
		return TreePin{}, fmt.Errorf("agyfreeze: create tree payload dir: %w", err)
	}
	if err := os.WriteFile(filepath.Join(root, ownerPIDFile), []byte(fmt.Sprintf("%d", os.Getpid())), 0o600); err != nil {
		return TreePin{}, fmt.Errorf("agyfreeze: mark tree staging owner: %w", err)
	}
	if err := fill(dst); err != nil {
		return TreePin{}, err
	}
	files, err := hashTree(root)
	if err != nil {
		return TreePin{}, err
	}
	if err := freezeTree(root); err != nil {
		return TreePin{}, err
	}
	after, err := hashTree(root)
	if err != nil {
		return TreePin{}, err
	}
	if !sameTreeHashes(files, after) {
		return TreePin{}, fmt.Errorf("%w: staged tree %s changed while Freeze took effect", ErrFreezeRace, root)
	}
	cleanup = false
	return TreePin{Root: root, Files: files}, nil
}

func (p TreePin) Verify() error {
	if p.Root == "" {
		return errors.New("agyfreeze: verify empty tree pin")
	}
	actual, err := hashTree(p.Root)
	if err != nil {
		return fmt.Errorf("agyfreeze: hash staged tree %s: %w", p.Root, err)
	}
	if !sameTreeHashes(p.Files, actual) {
		return fmt.Errorf("agyfreeze: staged tree SHA-256 set changed under %s", p.Root)
	}
	return nil
}

func TeardownTree(p TreePin) error {
	if p.Root == "" {
		return nil
	}
	paths, err := treeFreezePaths(p.Root)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("agyfreeze: walk tree %s for teardown: %w", p.Root, err)
	}
	sort.Slice(paths, func(i, j int) bool {
		return pathDepth(paths[i].path) < pathDepth(paths[j].path)
	})
	var errs []error
	for _, target := range paths {
		if err := unfreezeTreePath(target.path, target.isDir); err != nil && !errors.Is(err, ErrUnsupportedPlatform) && !os.IsNotExist(err) {
			errs = append(errs, fmt.Errorf("agyfreeze: unfreeze %s: %w", target.path, err))
		}
	}
	if err := removeStagingDir(p.Root); err != nil {
		errs = append(errs, fmt.Errorf("agyfreeze: remove tree staging dir %s: %w", p.Root, err))
	}
	return errors.Join(errs...)
}

type treeFreezeTarget struct {
	path  string
	isDir bool
}

func treeFreezePaths(root string) ([]treeFreezeTarget, error) {
	var files, dirs []treeFreezeTarget
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symbolic link %s", path)
		}
		if entry.IsDir() {
			dirs = append(dirs, treeFreezeTarget{path: path, isDir: true})
			return nil
		}
		files = append(files, treeFreezeTarget{path: path})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return append(files, dirs...), nil
}

// CodexAlias reports the one link that OpenAI's installer adds to a package. A copy
// leaves it out, so nothing follows it.
func CodexAlias(root, path string) bool {
	if rel, err := filepath.Rel(root, path); err != nil || rel != "codex" {
		return false
	}
	target, err := os.Readlink(path)
	return err == nil && target == "bin/codex"
}

func copyTreeContents(srcRoot, dstRoot string) error {
	return filepath.WalkDir(srcRoot, func(src string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if src == srcRoot {
			return nil
		}
		rel, err := filepath.Rel(srcRoot, src)
		if err != nil {
			return fmt.Errorf("agyfreeze: make source-tree path relative: %w", err)
		}
		dst := filepath.Join(dstRoot, rel)
		if CodexAlias(srcRoot, src) {
			return nil
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("agyfreeze: source tree contains symlink %s", src)
		}
		info, err := entry.Info()
		if err != nil {
			return fmt.Errorf("agyfreeze: stat source tree entry %s: %w", src, err)
		}
		switch {
		case info.IsDir():
			if err := os.Mkdir(dst, 0o700); err != nil {
				return fmt.Errorf("agyfreeze: create staged directory %s: %w", dst, err)
			}
		case info.Mode().IsRegular():
			if _, err := os.Lstat(dst); err == nil && rel == OwnerFile {
				return nil
			}
			return copyTreeFile(src, dst, info.Mode().Perm())
		default:
			return fmt.Errorf("agyfreeze: source tree contains unsupported file %s", src)
		}
		return nil
	})
}

func copyTreeFile(src, dst string, mode fs.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return fmt.Errorf("agyfreeze: open source tree file %s: %w", src, err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return fmt.Errorf("agyfreeze: create staged tree file %s: %w", dst, err)
	}
	if _, err = io.Copy(out, in); err != nil {
		_ = out.Close()
		return fmt.Errorf("agyfreeze: copy source tree file %s: %w", src, err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("agyfreeze: close staged tree file %s: %w", dst, err)
	}
	return nil
}

// HashTree returns the SHA-256 of every regular file under root, keyed by its
// slash-separated relative path. A symbolic link anywhere is an error.
func HashTree(root string) (map[string]string, error) { return hashTree(root) }

// FreezeTree makes every file and directory under root, and root itself, hold
// still against an ordinary self-updater.
func FreezeTree(root string) error { return freezeTree(root) }

func hashTree(root string) (map[string]string, error) {
	files := make(map[string]string)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("symbolic link %s", path)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		sha, err := SHA256File(path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = sha
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("agyfreeze: hash tree %s: %w", root, err)
	}
	return files, nil
}

func freezeTree(root string) error {
	targets, err := treeFreezePaths(root)
	if err != nil {
		return fmt.Errorf("agyfreeze: inspect tree %s for freeze: %w", root, err)
	}
	for _, target := range targets {
		if target.isDir {
			continue
		}
		if err := freezeTreePath(target.path, false); err != nil {
			return fmt.Errorf("agyfreeze: freeze tree file %s: %w", target.path, err)
		}
	}
	sort.Slice(targets, func(i, j int) bool {
		return pathDepth(targets[i].path) > pathDepth(targets[j].path)
	})
	for _, target := range targets {
		if !target.isDir {
			continue
		}
		if err := freezeTreePath(target.path, true); err != nil {
			return fmt.Errorf("agyfreeze: freeze tree directory %s: %w", target.path, err)
		}
	}
	return nil
}

func sameTreeHashes(left, right map[string]string) bool {
	if len(left) != len(right) {
		return false
	}
	for path, sha := range left {
		if right[path] != sha {
			return false
		}
	}
	return true
}

func pathDepth(path string) int {
	return strings.Count(filepath.Clean(path), string(filepath.Separator))
}
