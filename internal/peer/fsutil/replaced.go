package fsutil

import (
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

var ErrReplaced = errors.New("path changed while opening")

const (
	quickTries = 20
	openTries  = 75
	openDelay  = time.Millisecond
	openSlow   = 200 * time.Millisecond
)

var openSleep = time.Sleep

// OpenReplaced opens a file that another peer may be replacing, or that Windows holds for a moment. Windows can also miss its name, so only a fourth miss counts.
func OpenReplaced(open func() (*os.File, error)) (*os.File, error) {
	return openReplaced(open, heldOpen, transientDenial)
}

func openReplaced(open func() (*os.File, error), held, denied func(error) bool) (*os.File, error) {
	missing, delay := 0, openDelay
	for try := 1; ; try++ {
		f, err := open()
		last := openTries
		switch {
		case errors.Is(err, os.ErrNotExist):
			if missing++; missing == 4 {
				return f, err
			}
		case errors.Is(err, ErrReplaced) || held(err):
		case denied(err):
			last = quickTries
		default:
			return f, err
		}
		if try >= last {
			return f, err
		}
		openSleep(delay)
		if try >= quickTries {
			delay = min(delay*2, openSlow)
		}
	}
}

const MaxSaved = 64 << 20

func ReadLimited(path string, limit int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a file", path)
	}
	f, err := OpenShared(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(data)) > limit {
		return nil, fmt.Errorf("%s is larger than %d bytes", path, limit)
	}
	return data, err
}
