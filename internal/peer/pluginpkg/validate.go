package pluginpkg

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
)

var textExtensions = map[string]bool{
	".json": true,
	".md":   true,
	".sh":   true,
}

// A payload may be an fs.FS whose files are read by name and never
// lstat'd (an embed.FS has no symlinks to begin with, and os.DirFS.Open
// follows them silently), so the symlink refusal lives here, in the one
// walk that sees every entry's type, rather than in a file-copy step that
// could lstat a real path. Losing it would let a payload absorb a link
// resolving outside itself — the same escape the parent-reference check
// exists to prevent, by a different route.
func validatePayload(payload fs.FS) error {
	var symlinks []string
	if err := walkNoParentRefs(payload, func(p string) ([]byte, error) { return fs.ReadFile(payload, p) }, func(p string, d fs.DirEntry) error {
		if d.Type()&fs.ModeSymlink != 0 {
			symlinks = append(symlinks, p)
		}
		return nil
	}); err != nil {
		return err
	}
	if len(symlinks) > 0 {
		return fmt.Errorf("pluginpkg: the payload contains symlink(s), which a plugin must not absorb: %s", strings.Join(symlinks, ", "))
	}
	return nil
}

func validateEmittedNoParentRefs(outDir string) error {
	if _, err := os.Stat(outDir); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	return walkNoParentRefs(os.DirFS(outDir), func(p string) ([]byte, error) { return fsutil.ReadFile(filepath.Join(outDir, filepath.FromSlash(p))) }, nil)
}

func walkNoParentRefs(fsys fs.FS, read func(p string) ([]byte, error), inspect func(p string, d fs.DirEntry) error) error {
	var violations []string
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if inspect != nil {
			if err := inspect(p, d); err != nil {
				return err
			}
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		if !textExtensions[strings.ToLower(path.Ext(p))] {
			return nil
		}
		data, err := read(p)
		if err != nil {
			return err
		}
		if containsParentTraversal(string(data)) {
			violations = append(violations, p)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("pluginpkg: walk: %w", err)
	}
	if len(violations) > 0 {
		return fmt.Errorf("pluginpkg: parent-directory reference(s) found in cached plugin content, which is forbidden: %s", strings.Join(violations, ", "))
	}
	return nil
}

func containsParentTraversal(s string) bool {
	return strings.Contains(s, "../") || strings.Contains(s, "..\\")
}
