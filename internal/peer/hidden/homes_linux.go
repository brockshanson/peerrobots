package hidden

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// PrivateHomes is the folder for the temporary homes of seats. agy replaces the
// link to its sign-in with a file there when it renews one, so other seats must
// not read it. A folder can be closed before the job that uses it starts.
func PrivateHomes() (string, error) {
	dir := filepath.Join(os.TempDir(), "peer-"+strconv.Itoa(os.Getuid()))
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", fmt.Errorf("make the folder for temporary homes: %w", err)
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", fmt.Errorf("check the folder for temporary homes: %w", err)
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || !info.IsDir() || info.Mode().Perm()&0o077 != 0 || int(owner.Uid) != os.Getuid() {
		return "", fmt.Errorf("%s is not a private folder of yours, so peer cannot keep sign-ins there; remove it, or set TMPDIR to another folder", dir)
	}
	return filepath.EvalSymlinks(dir)
}
