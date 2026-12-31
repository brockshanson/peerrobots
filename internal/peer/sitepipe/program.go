package sitepipe

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/lockfile"
)

const (
	programName = "peer.exe"
	keepOld     = 7 * 24 * time.Hour
)

func placeProgram(root string, want []byte, mkdir func(string) error) (string, error) {
	folder := filepath.Join(root, fmt.Sprintf("%.12x", sha256.Sum256(want)))
	program := filepath.Join(folder, programName)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	unlock, err := lockfile.Acquire(filepath.Join(root, ".place.lock"), 30*time.Second)
	if err != nil {
		return "", err
	}
	defer unlock()
	if have, err := fsutil.ReadFile(program); err == nil && bytes.Equal(have, want) {
		now := time.Now()
		_ = os.Chtimes(folder, now, now)
		return program, nil
	}
	sweep(root)
	if err := mkdir(folder); err != nil {
		return "", err
	}
	if err := fsutil.WriteFile(program, want, 0o700); err != nil {
		if have, readErr := fsutil.ReadFile(program); readErr != nil || !bytes.Equal(have, want) {
			return "", err
		}
	}
	return program, nil
}

func sweep(root string) {
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && e.IsDir() && time.Since(info.ModTime()) > keepOld {
			_ = os.RemoveAll(filepath.Join(root, e.Name()))
		}
	}
}
