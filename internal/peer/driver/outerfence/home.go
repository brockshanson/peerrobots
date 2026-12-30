// Package outerfence provides OS-level fence pieces shared by peer drivers.
package outerfence

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

const (
	ownerPIDFile      = "peer-owner.pid"
	unownedStaleAfter = 24 * time.Hour
)

// PIDProbe reports whether a process still owns a scoped home.
type PIDProbe func(pid int) bool

// ScopedHome is a driver-owned temporary HOME that is removed at engagement end.
type ScopedHome struct {
	Root string
}

// NewScopedHome creates a temporary HOME after sweeping abandoned homes with prefix.
func NewScopedHome(prefix string) (*ScopedHome, error) {
	return NewScopedHomeAt(os.TempDir(), prefix, supervisor.DefaultPidProbe)
}

// NewScopedHomeAt creates a scoped HOME in tempDir using alive to protect active owners.
func NewScopedHomeAt(tempDir, prefix string, alive PIDProbe) (*ScopedHome, error) {
	SweepStaleHomes(tempDir, prefix, alive)
	root, err := os.MkdirTemp(tempDir, prefix)
	if err != nil {
		return nil, fmt.Errorf("create scoped HOME: %w", err)
	}
	_ = ClaimHome(root)
	return &ScopedHome{Root: root}, nil
}

func ClaimHome(root string) error {
	return fsutil.WriteFile(filepath.Join(root, ownerPIDFile), []byte(strconv.Itoa(os.Getpid())), 0o600)
}

// Close removes the scoped HOME and its driver-authored contents.
func (s *ScopedHome) Close() {
	if s != nil {
		_ = os.RemoveAll(s.Root)
	}
}

// SweepStaleHomes removes abandoned scoped homes bearing prefix without touching live owners.
func SweepStaleHomes(tempDir, prefix string, alive PIDProbe) {
	EachStaleHome(tempDir, prefix, alive, func(dir string) { _ = os.RemoveAll(dir) })
}

func EachStaleHome(tempDir, prefix string, alive PIDProbe, stale func(dir string)) {
	entries, err := os.ReadDir(tempDir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.IsDir() || !strings.HasPrefix(entry.Name(), prefix) {
			continue
		}
		dir := filepath.Join(tempDir, entry.Name())
		if HomeStale(dir, alive) {
			stale(dir)
		}
	}
}

func HomeStale(dir string, alive PIDProbe) bool {
	if alive == nil {
		alive = supervisor.DefaultPidProbe
	}
	if blob, err := fsutil.ReadFile(filepath.Join(dir, ownerPIDFile)); err == nil {
		pid, parseErr := strconv.Atoi(strings.TrimSpace(string(blob)))
		return parseErr != nil || pid <= 0 || (pid != os.Getpid() && !alive(pid))
	}
	info, err := os.Lstat(dir)
	return err == nil && info.IsDir() && time.Since(info.ModTime()) > unownedStaleAfter
}
