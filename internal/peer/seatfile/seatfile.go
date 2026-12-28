// Package seatfile opens and creates files at paths a seat can rewrite, without following a link out of the seat's folder.
package seatfile

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// MaxBytes is far above any real answer; it only stops a seat from filling memory.
const MaxBytes = 64 << 20

// Read returns the contents of root/rel. It refuses links, folders, pipes, and a second name for a file elsewhere.
func Read(root, rel string) ([]byte, error) {
	f, err := OpenSingle(root, rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxBytes {
		return nil, fmt.Errorf("%s is larger than %d MiB", rel, MaxBytes>>20)
	}
	return data, nil
}

// OpenSingle is Open for a file the seat must have written itself, so a hard link is refused too.
func OpenSingle(root, rel string) (*os.File, error) {
	f, err := Open(root, rel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		return nil, fmt.Errorf("%s is not a plain file inside %s: %w", rel, root, err)
	}
	links, err := linkCount(f)
	if err == nil && links > 1 {
		err = fmt.Errorf("%s has another name (a hard link)", rel)
	}
	if err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// IsJunction reports a Windows link to a folder, which Go shows as irregular and not as a folder.
func IsJunction(mode os.FileMode) bool {
	return mode&os.ModeIrregular != 0 && !mode.IsDir()
}

// MkdirAll creates root/rel, refusing any component that is a link.
func MkdirAll(root, rel string, perm os.FileMode) error {
	r, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer r.Close()
	at := ""
	for _, part := range strings.Split(filepath.Clean(rel), string(filepath.Separator)) {
		at = filepath.Join(at, part)
		if err := r.Mkdir(at, perm); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		info, err := r.Lstat(at)
		if err != nil {
			return err
		}
		if !info.IsDir() || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
			return fmt.Errorf("%s is not a plain folder inside %s", at, root)
		}
	}
	return nil
}

func WriteNew(root, rel string, data []byte, perm os.FileMode) error {
	r, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer r.Close()
	f, err := r.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}
