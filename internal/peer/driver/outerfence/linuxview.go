package outerfence

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// LinuxView is what a program can see when it starts with an empty root.
type LinuxView struct {
	// ReadOnly is mounted before Writable, Pinned after it.
	ReadOnly, Writable, Pinned []string
	Hidden, Masked             []string
	// Moved shows each path at another place below MovedRoot, read-only.
	Moved     []MovedPath
	MovedRoot string
	// MovedHidden closes files and folders that Moved would show.
	MovedHidden []MovedPath
}

type MovedPath struct{ From, To string }

var linuxSystem = []string{"/usr", "/etc", "/bin", "/sbin", "/lib", "/lib32", "/lib64", "/libx32", "/run/systemd/resolve"}

// InLinuxSystem reports whether every LinuxView already shows path, /bin as a link included.
func InLinuxSystem(path string) bool {
	return slices.ContainsFunc(linuxSystem, func(dir string) bool { return path == dir || strings.HasPrefix(path, dir+"/") })
}

var resolvConf = "/etc/resolv.conf"

// HiddenMounts empties each hidden place in a system folder or in shown. agy's
// own sandbox opens /usr and /etc to commands whatever its file rules say.
func HiddenMounts(hidden []string, shown ...string) []string {
	var args []string
	for _, p := range hidden {
		if !slices.ContainsFunc(slices.Concat(linuxSystem, shown), func(dir string) bool { return strings.HasPrefix(p, dir+"/") }) {
			continue
		}
		if fi, err := os.Stat(p); err == nil && fi.IsDir() {
			args = append(args, "--tmpfs", p)
		} else if err == nil {
			args = append(args, "--ro-bind", "/dev/null", p)
		}
	}
	return args
}

// EmptyFolder, ReadOnly, Writable, LinkAt and Sealed are single bubblewrap mounts.
func EmptyFolder(at string) []string    { return []string{"--tmpfs", at} }
func ReadOnly(path, at string) []string { return []string{"--ro-bind", path, at} }
func Writable(path, at string) []string { return []string{"--bind", path, at} }
func LinkAt(target, at string) []string { return []string{"--symlink", target, at} }
func Sealed(at string) []string         { return []string{"--remount-ro", at} }

// BeforeProgram puts mounts after all of args' own and before the program.
func BeforeProgram(args, mounts []string) []string {
	at := slices.Index(args, "--")
	if args[at-2] == "--remount-ro" {
		at -= 2
	}
	return slices.Insert(args, at, mounts...)
}

func MaskMounts(paths []string) []string {
	var args []string
	for _, p := range paths {
		args = append(args, maskMount(p, p)...)
	}
	return args
}

func maskMount(path, at string) []string {
	if fi, err := os.Lstat(path); err == nil && fi.IsDir() {
		return []string{"--tmpfs", at, "--remount-ro", at}
	}
	return []string{"--ro-bind", "/dev/null", at}
}

// LinuxViewArgv returns bubblewrap arguments that mount the system folders and
// view's paths, and nothing else.
func LinuxViewArgv(view LinuxView, program string) []string {
	args := []string{"--tmpfs", "/"}
	for _, p := range linuxSystem {
		fi, err := os.Lstat(p)
		if err != nil {
			continue
		}
		if target, err := os.Readlink(p); fi.Mode()&os.ModeSymlink != 0 && err == nil {
			args = append(args, "--symlink", target, p)
			continue
		}
		args = append(args, "--ro-bind", p, p)
	}
	// On WSL this file is a link into /mnt/wsl, and no name resolves without it.
	if file, err := filepath.EvalSymlinks(resolvConf); err == nil && file != resolvConf {
		args = append(args, "--ro-bind", file, file)
	}
	args = append(args, "--dev", "/dev", "--proc", "/proc", "--tmpfs", "/tmp", "--unshare-pid", "--die-with-parent")
	for _, p := range view.ReadOnly {
		args = append(args, "--ro-bind", p, p)
	}
	args = append(args, HiddenMounts(view.Hidden, view.ReadOnly...)...)
	for _, p := range view.Writable {
		args = append(args, "--bind", p, p)
	}
	args = append(args, MaskMounts(view.Masked)...)
	for _, p := range append(slices.Clone(view.Pinned), program) {
		args = append(args, "--ro-bind", p, p)
	}
	if view.MovedRoot != "" {
		args = append(args, "--tmpfs", view.MovedRoot)
	}
	for _, p := range view.Moved {
		args = append(args, "--ro-bind", p.From, p.To)
	}
	for _, p := range view.MovedHidden {
		args = append(args, maskMount(p.From, p.To)...)
	}
	if view.MovedRoot != "" {
		args = append(args, "--remount-ro", view.MovedRoot)
	}
	return append(args, "--remount-ro", "/", "--", program)
}
