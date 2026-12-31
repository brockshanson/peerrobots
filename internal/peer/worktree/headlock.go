package worktree

import (
	"crypto/rand"
	"errors"
	"fmt"
	"os"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/lockfile"
)

const headLockText = "peer is removing this worktree\n"

// headLock is Git's own HEAD.lock, made by peer. Its text appears with the file
// and peer holds the file, so a later command can tell a lock that a killed peer
// left from Git's lock and from one in use.
type headLock struct {
	path string
	file *os.File
	info os.FileInfo
}

func lockHead(path string) (*headLock, error) {
	staged := path + ".peer-" + rand.Text()
	if err := fsutil.WriteNewFile(staged, []byte(headLockText), 0o600); err != nil {
		return nil, err
	}
	defer os.Remove(staged)
	made, err := os.Lstat(staged)
	if err != nil {
		return nil, err
	}
	// Windows reads a file's identity at the first comparison, by a path that the rename below ends.
	os.SameFile(made, made)
	if err := os.Link(staged, path); errors.Is(err, os.ErrExist) {
		if left := replaceLeftHeadLock(staged, path); left != nil {
			return nil, errors.Join(err, left)
		}
	} else if err != nil {
		return nil, err
	}
	l := &headLock{path: path, info: made}
	if l.file, err = holdHeadLock(path, made); err != nil {
		l.release()
		return nil, err
	}
	return l, nil
}

// holdHeadLock opens and holds the lock at path if it is still the file want. A
// file system without such locks lets every caller go on, as Git does there.
func holdHeadLock(path string, want os.FileInfo) (*os.File, error) {
	f, err := fsutil.OpenShared(path)
	if err != nil {
		return nil, err
	}
	free, holdErr := lockfile.Hold(f)
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(want, current) || holdErr == nil && !free {
		_ = f.Close()
		return nil, errors.Join(errors.New("another peer command is using it"), err)
	}
	return f, nil
}

// replaceLeftHeadLock renames staged over a lock that a killed peer left. It
// holds the old file, so only one command can replace it.
func replaceLeftHeadLock(staged, path string) error {
	left, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !left.Mode().IsRegular() || left.Size() != int64(len(headLockText)) {
		return errors.New("another program made it")
	}
	if text, err := fsutil.ReadFile(path); err != nil || string(text) != headLockText {
		return errors.Join(errors.New("another program made it"), err)
	}
	old, err := holdHeadLock(path, left)
	if err != nil {
		return err
	}
	defer old.Close()
	if err := fsutil.RenameReplace(staged, path); err != nil {
		return fmt.Errorf("replace it: %w", err)
	}
	return nil
}

// letGo closes the file, because Windows can't remove a folder with an open file.
// The lock itself stays until release, which holds the file again.
func (l *headLock) letGo() {
	_ = l.file.Close()
	l.file = nil
}

var removeHeadLock = os.Remove

func (l *headLock) release() {
	if l.file == nil {
		held, err := holdHeadLock(l.path, l.info)
		if err != nil {
			return
		}
		l.file = held
	}
	defer l.file.Close()
	if current, err := os.Lstat(l.path); err == nil && os.SameFile(l.info, current) {
		_ = removeHeadLock(l.path)
	}
}
