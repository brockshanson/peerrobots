package gemini

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/lockfile"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

const (
	conversationsRelDir  = ".gemini/antigravity-cli/conversations"
	maxConversationBytes = 256 << 20
)

var safeSessionName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,127}$`)

func conversationFiles(id string) []string { return []string{id + ".db", id + ".db-wal"} }

func (d *Driver) sessionDir(engagementID string) (string, error) {
	if !safeSessionName.MatchString(engagementID) {
		return "", fmt.Errorf("invalid engagement id %q", engagementID)
	}
	return filepath.Join(d.cfg.SessionRoot, engagementID), nil
}

func (d *Driver) keepConversation(e *driver.Engagement, sh *scopedHome, env *envelope.Envelope) {
	if env == nil || env.Continuation.ID == nil || *env.Continuation.ID == "" {
		return
	}
	id := *env.Continuation.ID
	dir, err := d.sessionDir(e.EngagementID)
	if err == nil {
		err = saveConversation(filepath.Join(sh.Root, filepath.FromSlash(conversationsRelDir)), dir, id)
	}
	if err != nil {
		fmt.Fprintf(d.cfg.Stderr, "peer: warning: could not keep the gemini conversation, so peer nudge will refuse it: %v\n", err)
	}
}

func saveConversation(from, dir, id string) (err error) {
	if err := stateroot.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return err
	}
	unlock, err := lockfile.Acquire(dir+".lock", 2*time.Minute)
	if err != nil {
		return err
	}
	defer unlock()
	defer func() {
		if err != nil {
			err = errors.Join(err, os.RemoveAll(dir))
		}
	}()
	if !safeSessionName.MatchString(id) {
		return fmt.Errorf("invalid conversation id %q", id)
	}
	next, err := os.MkdirTemp(filepath.Dir(dir), ".next-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(next)
	if err := copyConversation(from, next, id); err != nil {
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	return os.Rename(next, dir)
}

func (d *Driver) restoreConversation(e *driver.Engagement, sh *scopedHome, id string) error {
	dir, err := d.sessionDir(e.EngagementID)
	if err != nil {
		return err
	}
	if !safeSessionName.MatchString(id) {
		return fmt.Errorf("invalid conversation id %q", id)
	}
	to := filepath.Join(sh.Root, filepath.FromSlash(conversationsRelDir))
	if err := os.MkdirAll(to, 0o700); err != nil {
		return err
	}
	unlock, err := lockfile.Acquire(dir+".lock", 2*time.Minute)
	if err != nil {
		return err
	}
	defer unlock()
	return copyConversation(dir, to, id)
}

func copyConversation(from, to, id string) error {
	if fi, err := os.Lstat(from); err != nil {
		return err
	} else if !fi.IsDir() {
		return fmt.Errorf("%s is not a folder", filepath.Base(from))
	}
	root, err := os.OpenRoot(from)
	if err != nil {
		return err
	}
	defer root.Close()
	for i, name := range conversationFiles(id) {
		err := copyRegular(root, name, filepath.Join(to, name))
		if i > 0 && errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func copyRegular(root *os.Root, name, to string) (err error) {
	before, err := root.Lstat(name)
	if err != nil {
		return err
	}
	if !before.Mode().IsRegular() || before.Size() > maxConversationBytes {
		return fmt.Errorf("%s is not a regular file of at most %d bytes", name, maxConversationBytes)
	}
	src, err := root.Open(name)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	return errors.Join(err, dst.Close())
}
