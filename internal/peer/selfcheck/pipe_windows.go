package selfcheck

import (
	"crypto/rand"
	"errors"
	"os"
	"sync/atomic"

	"golang.org/x/sys/windows"
)

const pipePrefix = `\\.\pipe\`

func openPipe(opened *atomic.Bool) (name string, closePipe func() error, err error) {
	name = "peer-door-" + rand.Text()
	path, err := windows.UTF16PtrFromString(pipePrefix + name)
	if err != nil {
		return "", nil, err
	}
	h, err := windows.CreateNamedPipe(path, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_FIRST_PIPE_INSTANCE, windows.PIPE_REJECT_REMOTE_CLIENTS, 1, 512, 512, 0, nil)
	if err != nil {
		return "", nil, err
	}
	var closing atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := windows.ConnectNamedPipe(h, nil); (err == nil || errors.Is(err, windows.ERROR_PIPE_CONNECTED)) && !closing.Load() {
			opened.Store(true)
		}
	}()
	return name, func() error {
		closing.Store(true)
		if !opened.Load() {
			if f, err := os.OpenFile(pipePrefix+name, os.O_RDWR, 0); err == nil {
				_ = f.Close()
			}
		}
		<-done
		return windows.CloseHandle(h)
	}, nil
}
