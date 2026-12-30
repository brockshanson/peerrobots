package fsutil

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestOpenTriesAgainWhileAFileIsReplaced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "record")
	if err := os.WriteFile(path, []byte("whole"), 0o600); err != nil {
		t.Fatal(err)
	}
	gone := &os.PathError{Op: "statat", Path: "record", Err: os.ErrNotExist}
	unsafe := errors.New("reparse point")
	for name, tc := range map[string]struct {
		first []error
		want  error
		tries int
	}{
		"there":                  {nil, nil, 1},
		"missing once":           {[]error{gone}, nil, 2},
		"missing three times":    {[]error{gone, gone, gone}, nil, 4},
		"missing":                {[]error{gone, gone, gone, gone}, os.ErrNotExist, 4},
		"replaced, then missing": {[]error{ErrReplaced, gone, ErrReplaced, gone}, nil, 5},
		"replaced 19 times":      {slices.Repeat([]error{ErrReplaced}, 19), nil, 20},
		"always replaced":        {slices.Repeat([]error{ErrReplaced}, 20), ErrReplaced, 20},
		"unsafe":                 {[]error{unsafe}, unsafe, 1},
		"replaced, then unsafe":  {[]error{ErrReplaced, unsafe}, unsafe, 2},
	} {
		tries := 0
		f, err := OpenReplaced(func() (*os.File, error) {
			tries++
			if tries <= len(tc.first) {
				return nil, tc.first[tries-1]
			}
			return os.Open(path)
		})
		if !errors.Is(err, tc.want) || tries != tc.tries {
			t.Errorf("%s: %v after %d tries, want %v after %d", name, err, tries, tc.want, tc.tries)
		}
		if err != nil {
			continue
		}
		if text, err := io.ReadAll(f); err != nil || string(text) != "whole" {
			t.Errorf("%s: read %q, %v", name, text, err)
		}
		f.Close()
	}
}
