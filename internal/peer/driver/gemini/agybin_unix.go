//go:build !windows

package gemini

import (
	"os"
	"syscall"
)

func statIdentity(p string) (fileIdentity, error) {
	fi, err := os.Stat(p)
	if err != nil {
		return fileIdentity{}, err
	}
	id := fileIdentity{Size: fi.Size(), ModTime: fi.ModTime().UnixNano()}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		id.Dev, id.Ino = uint64(st.Dev), uint64(st.Ino) // Dev is int32 on darwin
	}
	return id, nil
}
