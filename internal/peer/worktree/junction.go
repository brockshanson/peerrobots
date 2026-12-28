package worktree

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"

	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
)

// refuseJunctions stops peer before Git reads a folder outside the hire's: Git for Windows walks through a junction as if it were a plain folder. One that Git ignores stays, because npm makes them.
func refuseJunctions(ctx context.Context, path string) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	return filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !seatfile.IsJunction(d.Type()) {
			return err
		}
		rel, err := filepath.Rel(path, p)
		if err != nil {
			return err
		}
		seen, err := run(ctx, path, "git", "ls-files", "--cached", "--others", "--exclude-standard", "--directory", "-z", "--", ":(top,literal)"+filepath.ToSlash(rel))
		if err != nil || seen == "" {
			return err
		}
		return junctionError(p)
	})
}

// WithoutJunctions runs remove while the links in path are set aside, because Git for Windows deletes the files behind a junction. They come back if remove fails.
func WithoutJunctions(path string, remove func() error) (err error) {
	if runtime.GOOS != "windows" {
		return remove()
	}
	var links []string
	if err := filepath.WalkDir(path, func(p string, d fs.DirEntry, err error) error {
		if err == nil && seatfile.IsJunction(d.Type()) {
			links = append(links, p)
		}
		return err
	}); err != nil {
		return err
	}
	if len(links) == 0 {
		return remove()
	}
	aside, err := os.MkdirTemp(filepath.Dir(path), ".peer-links-")
	if err != nil {
		return err
	}
	moved := map[string]string{}
	defer func() {
		for kept, link := range moved {
			if err == nil {
				err = os.Remove(kept)
			} else if back := os.Rename(kept, link); back != nil {
				err = fmt.Errorf("%w; the link %s is now at %s: %v", err, link, kept, back)
			}
		}
		_ = os.Remove(aside)
	}()
	for i, link := range links {
		kept := filepath.Join(aside, strconv.Itoa(i))
		if err := os.Rename(link, kept); err != nil {
			return err
		}
		moved[kept] = link
	}
	return remove()
}

var ErrJunction = errors.New("a junction, a Windows link to another folder, and Git would read that folder's files; delete the link with rmdir, which keeps the other folder")

func junctionError(p string) error {
	return fmt.Errorf("%s is %w", p, ErrJunction)
}

func stagedFilesAreHere(ctx context.Context, path string) error {
	if runtime.GOOS != "windows" {
		return nil
	}
	staged, err := run(ctx, path, "git", "diff", "--cached", "--name-only", "--diff-filter=d", "-z")
	if err != nil {
		return err
	}
	for _, name := range splitNUL(staged) {
		if _, err := os.Lstat(filepath.Join(path, filepath.FromSlash(name))); err != nil {
			return fmt.Errorf("a staged file is no longer in the hire's folder: %w", err)
		}
	}
	return refuseJunctions(ctx, path)
}
