package selfcheck

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
)

func programOnPath(name string) string {
	path, err := exec.LookPath(name)
	if err != nil {
		return "none"
	}
	if sum, err := agyfreeze.SHA256File(path); err == nil {
		return path + " " + sum
	}
	info, err := os.Stat(path)
	if err != nil {
		return path
	}
	return fmt.Sprintf("%s %d %s", path, info.Size(), info.ModTime().UTC().Format(time.RFC3339Nano))
}

func ThisSystem(helpers map[string]string, policies ...string) (System, error) {
	s := System{OS: runtime.GOOS, Helpers: helpers, Settings: map[string]string{}}
	if err := s.measure(); err != nil {
		return System{}, fmt.Errorf("read this system's version: %w", err)
	}
	s.Settings["bwrap"] = programOnPath("bwrap")
	s.Settings["bwrap copy"] = programOnPath(seatpaths.BwrapCopy)
	for _, path := range policies {
		target, err := filepath.EvalSymlinks(path)
		if errors.Is(err, fs.ErrNotExist) {
			s.Settings[path] = "none"
			continue
		}
		if err == nil {
			s.Settings[path], err = HashInstall(target)
		}
		if err != nil {
			return System{}, fmt.Errorf("read a managed policy: %w", err)
		}
	}
	return s, nil
}
