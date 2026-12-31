//go:build linux

package procwall

import (
	"context"
	"encoding/binary"
	"fmt"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

type method int

const (
	none method = iota
	landlock
	bubblewrap
)

var choose = sync.OnceValues(func() (method, string) {
	return pick(landlockABI(), exec.LookPath, func(path string) bool {
		return exec.Command(path, outerfence.LinuxBwrapArgv(nil, nil, "/bin/true")...).Run() == nil
	})
})

func pick(abi int, look func(string) (string, error), starts func(string) bool) (method, string) {
	if abi >= 2 {
		return landlock, ""
	}
	if path, err := look("bwrap"); err == nil && starts(path) {
		return bubblewrap, path
	}
	return none, ""
}

func landlockABI() int {
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if errno != 0 {
		return 0
	}
	return int(abi)
}

func check() error {
	if m, _ := choose(); m == none {
		return ErrUnavailable
	}
	return nil
}

// Start starts cmd behind the wall, or plainly when the host has none; Check
// tells the caller which. A command that is already bwrap brings its own PID
// namespace, and Landlock would stop it from mounting. The thread that takes
// the restriction cannot lift it, so it ends with its goroutine: the seat could
// read peer's environment through a thread that stayed. So it is never the main
// thread, nor one that has started a program: a bwrap dies with the thread that
// started it, not with the process.
func Start(cmd *exec.Cmd) error {
	if filepath.Base(cmd.Path) == "bwrap" {
		return cmd.Start()
	}
	m, bwrap := choose()
	if err := quickCheck(m, bwrap); err != nil {
		return err
	}
	return start(cmd, m, bwrap)
}

func quickCheck(m method, bwrap string) error {
	if m == none {
		return nil
	}
	quick := selfcheck.Quick{Environ: true, Fence: func(self string, args ...string) *exec.Cmd {
		cmd := exec.Command(self, args...)
		cmd.Env = []string{"PATH=/usr/bin:/bin"}
		return cmd
	}, Start: func(cmd *exec.Cmd) error { return start(cmd, m, bwrap) }}
	return selfcheck.Check(context.Background(), quick.Run, selfcheck.Environment)
}

func start(cmd *exec.Cmd, m method, bwrap string) error {
	switch m {
	case landlock:
		return startLandlocked(cmd)
	case bubblewrap:
		if cmd.Err != nil {
			return cmd.Err
		}
		var rest []string
		if len(cmd.Args) > 1 {
			rest = cmd.Args[1:]
		}
		cmd.Args = append(append([]string{bwrap}, outerfence.LinuxBwrapArgv(nil, nil, cmd.Path)...), rest...)
		cmd.Path = bwrap
	}
	return cmd.Start()
}

func startLandlocked(cmd *exec.Cmd) error {
	done := make(chan error)
	go func() {
		runtime.LockOSThread()
		if unix.Gettid() == unix.Getpid() || threadHasChildren() {
			done <- startLandlocked(cmd)
			runtime.UnlockOSThread()
			return
		}
		if err := restrictThread(); err != nil {
			done <- fmt.Errorf("keep the agent from reading other programs' environment: %w", err)
			return
		}
		done <- cmd.Start()
	}()
	return <-done
}

func threadHasChildren() bool {
	for {
		err := unix.Waitid(unix.P_ALL, 0, nil, unix.WEXITED|unix.WNOHANG|unix.WNOWAIT|unix.WNOTHREAD|unix.WALL, nil)
		if err != unix.EINTR {
			return err != unix.ECHILD
		}
	}
}

func restrictThread() error {
	attr := unix.LandlockRulesetAttr{Handled_access_fs: unix.LANDLOCK_ACCESS_FS_REFER}
	ruleset, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr.Handled_access_fs), 0)
	if errno != 0 {
		return fmt.Errorf("landlock_create_ruleset: %w", errno)
	}
	defer unix.Close(int(ruleset))
	root, err := unix.Open("/", unix.O_PATH|unix.O_CLOEXEC, 0)
	if err != nil {
		return fmt.Errorf("open /: %w", err)
	}
	defer unix.Close(root)
	var rule [12]byte
	binary.NativeEndian.PutUint64(rule[:8], unix.LANDLOCK_ACCESS_FS_REFER)
	binary.NativeEndian.PutUint32(rule[8:], uint32(root))
	if _, _, errno := unix.Syscall6(unix.SYS_LANDLOCK_ADD_RULE, ruleset, unix.LANDLOCK_RULE_PATH_BENEATH, uintptr(unsafe.Pointer(&rule[0])), 0, 0, 0); errno != 0 {
		return fmt.Errorf("landlock_add_rule: %w", errno)
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("set no_new_privs: %w", err)
	}
	if _, _, errno := unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, ruleset, 0, 0); errno != 0 {
		return fmt.Errorf("landlock_restrict_self: %w", errno)
	}
	return nil
}
