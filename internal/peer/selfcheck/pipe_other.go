//go:build !windows

package selfcheck

import "sync/atomic"

func openPipe(*atomic.Bool) (string, func() error, error) { return "", nil, nil }
