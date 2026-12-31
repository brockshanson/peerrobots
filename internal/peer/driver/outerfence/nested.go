package outerfence

import (
	"bytes"
	"cmp"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"syscall"

	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
)

var (
	ErrBwrapOutdated = errors.New("Gemini, Copilot and Claude hires can't work here, because Ubuntu updated bubblewrap and peer's copy of it is older. Run peer-setup ubuntu again")
	ErrBwrapBack     = errors.New("bubblewrap was missing when this job was prepared and is there now, so the job would run without its sandbox. Ask again")
	ErrBwrapBlocked  = errors.New("Gemini, Copilot and Claude hires can't work here, because bubblewrap is installed but doesn't start. On Ubuntu, run peer-setup ubuntu")
)

// BwrapRefused reports whether err means a bubblewrap that is there but must not be skipped.
func BwrapRefused(err error) bool { return err != nil && !errors.Is(err, exec.ErrNotFound) }

var systemBwrap, bwrapCopy = seatpaths.SystemBwrap, seatpaths.BwrapCopy

// NestingBwrap finds the bubblewrap that lets another sandbox start inside it.
func NestingBwrap() (string, error) {
	path, err := exec.LookPath("bwrap")
	if errors.Is(err, exec.ErrNotFound) && bwrapWasThere() {
		return "", ErrBwrapBlocked
	}
	if err != nil {
		return "", err
	}
	bwrapSeen.Store(os.Getenv("PATH"), true)
	ours, unusable := os.ReadFile(bwrapCopy)
	if real, err := filepath.EvalSymlinks(path); err != nil || real != systemBwrap && real != bwrapCopy || unusable != nil {
		return starting(path)
	}
	if system, err := os.ReadFile(systemBwrap); err != nil || !bytes.Equal(ours, system) {
		return "", ErrBwrapOutdated
	}
	return starting(bwrapCopy)
}

var bwrapSeen sync.Map

// LookPath also says "not found" for a file that this user may not run.
func bwrapWasThere() bool {
	path := os.Getenv("PATH")
	if _, seen := bwrapSeen.Load(path); seen {
		return true
	}
	return slices.ContainsFunc(filepath.SplitList(path), func(dir string) bool {
		info, err := os.Stat(cmp.Or(dir, ".") + "/bwrap")
		gone := errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.ENOTDIR)
		return !gone && (err != nil || info.Mode().IsRegular())
	})
}

func starting(bwrap string) (string, error) {
	if exec.Command(bwrap, LinuxBwrapArgv(nil, nil, "/bin/true")...).Run() != nil {
		return "", ErrBwrapBlocked
	}
	return bwrap, nil
}

type nestedError struct{ program string }

func (e nestedError) Error() string {
	return e.program + " can't work here yet, because this computer lets no sandbox start inside bubblewrap. On Ubuntu, run peer-setup ubuntu"
}

func NestingProblem(program string) error {
	bwrap, err := NestingBwrap()
	if BwrapRefused(err) {
		return err
	}
	return NestedBlocked(bwrap, program)
}

func NestedBlocked(bwrap, program string) error {
	outer := LinuxBwrapArgv(nil, nil, bwrap)
	if bwrap == "" || exec.Command(bwrap, append(outer[:len(outer)-1:len(outer)-1], "/bin/true")...).Run() != nil {
		return nil
	}
	err := exec.Command(bwrap, append(outer, "--ro-bind", "/", "/", "--", "/bin/true")...).Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return nestedError{program}
	}
	return nil
}
