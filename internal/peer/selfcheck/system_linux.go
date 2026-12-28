package selfcheck

import (
	"errors"
	"io/fs"
	"os"
	"strings"

	"golang.org/x/sys/unix"
)

var sandboxSettings = []string{
	"/proc/sys/kernel/apparmor_restrict_unprivileged_userns",
	"/proc/sys/kernel/unprivileged_userns_clone",
	"/proc/sys/kernel/yama/ptrace_scope",
	"/proc/sys/user/max_user_namespaces",
	"/sys/kernel/security/lsm",
}

func (s *System) measure() error {
	var u unix.Utsname
	if err := unix.Uname(&u); err != nil {
		return err
	}
	s.Kernel = unix.ByteSliceToString(u.Release[:]) + " " + unix.ByteSliceToString(u.Version[:])
	s.CPU = unix.ByteSliceToString(u.Machine[:])
	release, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return err
	}
	s.Build = hashOf(string(release))
	for _, path := range sandboxSettings {
		value, err := os.ReadFile(path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			s.Settings[path] = "none"
		case err != nil:
			return err
		default:
			s.Settings[path] = strings.TrimSpace(string(value))
		}
	}
	return nil
}
