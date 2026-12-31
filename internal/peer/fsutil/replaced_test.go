package fsutil

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestOpenTriesAgainWhileAFileIsReplaced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "record")
	if err := os.WriteFile(path, []byte("whole"), 0o600); err != nil {
		t.Fatal(err)
	}
	gone := &os.PathError{Op: "statat", Path: "record", Err: os.ErrNotExist}
	unsafe := errors.New("reparse point")
	held, denied := errors.New("held open"), errors.New("access denied")
	var waited time.Duration
	openSleep = func(d time.Duration) { waited += d }
	t.Cleanup(func() { openSleep = time.Sleep })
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
		"always replaced":        {slices.Repeat([]error{ErrReplaced}, 75), ErrReplaced, 75},
		"held 74 times":          {slices.Repeat([]error{held}, 74), nil, 75},
		"always held":            {slices.Repeat([]error{held}, 75), held, 75},
		"denied for a moment":    {[]error{denied, denied}, nil, 3},
		"always denied":          {slices.Repeat([]error{denied}, 20), denied, 20},
		"unsafe":                 {[]error{unsafe}, unsafe, 1},
		"replaced, then unsafe":  {[]error{ErrReplaced, unsafe}, unsafe, 2},
	} {
		tries := 0
		waited = 0
		f, err := openReplaced(func() (*os.File, error) {
			tries++
			if tries <= len(tc.first) {
				return nil, tc.first[tries-1]
			}
			return os.Open(path)
		}, func(err error) bool { return errors.Is(err, held) }, func(err error) bool { return errors.Is(err, denied) })
		if !errors.Is(err, tc.want) || tries != tc.tries {
			t.Errorf("%s: %v after %d tries, want %v after %d", name, err, tries, tc.want, tc.tries)
		}
		if tries == openTries && (waited < 8*time.Second || waited > 12*time.Second) {
			t.Errorf("%s: gave up after %s, want about 10 seconds", name, waited)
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

func TestReadLimitedRefusesWhatIsNoFileOrTooLarge(t *testing.T) {
	path := filepath.Join(t.TempDir(), "saved")
	if err := os.WriteFile(path, []byte("four"), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, err := ReadLimited(path, 4); err != nil || string(data) != "four" {
		t.Errorf("%q %v", data, err)
	}
	if data, err := ReadLimited(path, 3); err == nil || data != nil {
		t.Errorf("too large: %q %v", data, err)
	}
	if _, err := ReadLimited(filepath.Dir(path), 4); err == nil || !strings.Contains(err.Error(), "is not a file") {
		t.Errorf("a folder: %v", err)
	}
}
