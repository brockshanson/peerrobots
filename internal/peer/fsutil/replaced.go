package fsutil

import (
	"errors"
	"os"
	"time"
)

var ErrReplaced = errors.New("path changed while opening")

// OpenReplaced opens a file that another peer may be replacing. Windows can miss its name for a moment, so only a fourth miss counts.
func OpenReplaced(open func() (*os.File, error)) (*os.File, error) {
	missing := 0
	for try := 1; ; try++ {
		f, err := open()
		gone := errors.Is(err, os.ErrNotExist)
		if gone {
			missing++
		}
		if !gone && !errors.Is(err, ErrReplaced) || missing == 4 || try == 20 {
			return f, err
		}
		time.Sleep(time.Millisecond)
	}
}
