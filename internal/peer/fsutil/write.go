package fsutil

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
)

// WriteFile stages a complete replacement on the same filesystem. OpenFile
// with O_EXCL preserves the caller's umask even for non-private files.
func WriteFile(path string, data []byte, perm os.FileMode) error {
	return writeFile(path, data, perm, RenameReplace)
}

// WriteNewFile publishes complete bytes only if path is still absent.
func WriteNewFile(path string, data []byte, perm os.FileMode) error {
	return writeFile(path, data, perm, os.Link)
}

func writeFile(path string, data []byte, perm os.FileMode, publish func(string, string) error) error {
	tmp := filepath.Join(filepath.Dir(path), ".tmp."+rand.Text())
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return publish(tmp, path)
}
