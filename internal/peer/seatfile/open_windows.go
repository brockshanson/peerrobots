//go:build windows

package seatfile

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

func Open(root, rel string) (*os.File, error) {
	r, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer r.Close()

	components := strings.Split(filepath.Clean(rel), string(filepath.Separator))
	if len(components) == 0 || components[0] == "." {
		return nil, errors.New("invalid relative path")
	}
	check := func() (os.FileInfo, error) {
		var info os.FileInfo
		for i := range components {
			name := filepath.Join(components[:i+1]...)
			info, err = r.Lstat(name)
			if err != nil || info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
				if err != nil {
					return nil, err
				}
				return nil, errors.New("reparse point")
			}
		}
		return info, nil
	}
	if _, err := check(); err != nil {
		return nil, err
	}
	f, err := r.Open(rel)
	if err != nil {
		return nil, err
	}
	actual, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	current, err := check()
	if err != nil || !actual.Mode().IsRegular() || !os.SameFile(actual, current) {
		f.Close()
		if err != nil {
			return nil, err
		}
		return nil, errors.New("path changed while opening")
	}
	return f, nil
}

func Supported() bool { return true }
