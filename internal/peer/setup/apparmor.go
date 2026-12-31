package setup

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/lockfile"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
)

const (
	AppArmorProfileName = "peerrobots-userns"
	appArmorDir         = "/etc/apparmor.d"
	appArmorProfileFile = appArmorDir + "/" + AppArmorProfileName
	restrictSysctl      = "/proc/sys/kernel/apparmor_restrict_unprivileged_userns"
)

type AppArmorEnv struct {
	GOOS          string
	Root          string
	EUID          int
	AgyPath       string
	Getenv        func(string) string
	LookPath      func(string) (string, error)
	Lstat         func(string) (AppArmorPathInfo, error)
	Run           func(name string, args ...string) ([]byte, error)
	profileLocked bool
}

type AppArmorPathInfo struct {
	UID  uint32
	Mode os.FileMode
}

func DefaultAppArmorEnv(goos string) AppArmorEnv {
	return AppArmorEnv{
		GOOS: goos, EUID: os.Geteuid(), Getenv: os.Getenv, LookPath: exec.LookPath, Lstat: defaultAppArmorLstat,
		Run: func(name string, args ...string) ([]byte, error) { return exec.Command(name, args...).CombinedOutput() },
	}
}

type AppArmorStatus struct {
	Applicable   bool
	Restrict     string
	BwrapPath    string
	AgyPath      string
	BwrapRefusal string
	AgyRefusal   string
	ProfilePath  string
	Installed    bool
	Current      bool
	BwrapStarts  string
	Profile      string
	Notes        []string
	coversAgy    bool
	stale        bool
}

var safeProfilePath = regexp.MustCompile(`^/[A-Za-z0-9._/+-]+$`)

func AppArmorProfile(bwrapPath, agyPath string) (string, error) {
	var b strings.Builder
	b.WriteString(`# Installed by peer-setup apparmor (PeerRobots). Grants user namespaces to
# the binaries below only, so agy's terminal sandbox and peer's bwrap wrapper
# can start on Ubuntu 23.10+. To remove it, see docs/uninstall.md.
abi <abi/4.0>,
include <tunables/global>
`)
	n := 0
	for _, bin := range []struct{ name, path string }{{"peerrobots-bwrap", bwrapPath}, {"peerrobots-agy", agyPath}} {
		if bin.path == "" {
			continue
		}
		if !safeProfilePath.MatchString(bin.path) {
			return "", fmt.Errorf("path %q has characters an AppArmor attachment would need quoting for; refusing", bin.path)
		}
		fmt.Fprintf(&b, "\nprofile %s %s flags=(unconfined) {\n  userns,\n\n  include if exists <local/%s>\n}\n", bin.name, bin.path, bin.name)
		n++
	}
	if n == 0 {
		return "", errors.New("neither bwrap nor agy was found, so there is nothing to grant")
	}
	return b.String(), nil
}

func (e AppArmorEnv) path(p string) string { return filepath.Join(e.Root, p) }

func (e AppArmorEnv) otherBwrapProfile(bwrap string) (file string, blocksNested bool) {
	if bwrap == "" {
		bwrap = seatpaths.SystemBwrap
	}
	if _, err := os.Stat(e.path("/sys/kernel/security/apparmor")); err != nil {
		return "", false
	}
	covers := regexp.MustCompile(`(?m)^[ \t]*(?:profile[ \t]+\S+[ \t]+)?"?` + regexp.QuoteMeta(bwrap) + `"?(?:\s+(?:(?:flags|xattrs)=)?\([^)]*\))*\s*\{`)
	files, _ := os.ReadDir(e.path(appArmorDir))
	for _, f := range files {
		name := f.Name()
		if _, err := os.Lstat(e.path(filepath.Join(appArmorDir, "disable", name))); err == nil || f.IsDir() || name == AppArmorProfileName || strings.HasPrefix(name, ".") || strings.Contains(name, ".dpkg-") || strings.HasSuffix(name, "~") {
			continue
		}
		if text, err := os.ReadFile(e.path(filepath.Join(appArmorDir, name))); err == nil && covers.Match(text) {
			return filepath.Join(appArmorDir, name), bytes.Contains(text, []byte("unpriv_bwrap"))
		}
	}
	return "", false
}

func (e AppArmorEnv) loaded(profile string) bool {
	dir := e.path("/sys/kernel/security/apparmor/policy/profiles")
	if _, err := os.ReadDir(dir); err != nil {
		return true
	}
	found, _ := filepath.Glob(filepath.Join(dir, profile+".*"))
	return len(found) > 0
}

func (e AppArmorEnv) findAgy() string {
	p := e.AgyPath
	if p == "" && e.Getenv != nil {
		p = e.Getenv("PEER_AGY_BIN")
	}
	if p == "" {
		if lp, err := e.LookPath("agy"); err == nil {
			p = lp
		}
	}
	if p == "" {
		return ""
	}
	return p
}

func (e AppArmorEnv) refuseAttachmentPath(name, p string) error {
	if !path.IsAbs(p) {
		return fmt.Errorf("refusing %s path %q: it is not absolute", name, p)
	}
	if path.Clean(p) != p {
		return fmt.Errorf("refusing %s path %q: it is not a clean path", name, p)
	}
	lstat := e.Lstat
	if lstat == nil {
		lstat = defaultAppArmorLstat
	}
	for at := p; ; at = path.Dir(at) {
		info, err := lstat(at)
		if err != nil {
			return fmt.Errorf("refusing %s path %q: lstat %q: %w", name, p, at, err)
		}
		switch {
		case info.Mode&os.ModeSymlink != 0:
			return fmt.Errorf("refusing %s path %q: %q is a symlink", name, p, at)
		case at == p && !info.Mode.IsRegular():
			return fmt.Errorf("refusing %s path %q: %q is not a regular file", name, p, at)
		case info.UID != 0:
			return fmt.Errorf("refusing %s path %q: %q is owned by uid %d, not root", name, p, at, info.UID)
		case info.Mode.Perm()&0o022 != 0:
			return fmt.Errorf("refusing %s path %q: %q is group- or world-writable (mode %04o)", name, p, at, info.Mode.Perm())
		}
		if at == "/" {
			return nil
		}
	}
}

func (e AppArmorEnv) refuseDestination(name, p string) error {
	lstat := e.Lstat
	if lstat == nil {
		lstat = defaultAppArmorLstat
	}
	e.Lstat = func(at string) (AppArmorPathInfo, error) {
		info, err := lstat(at)
		if errors.Is(err, os.ErrNotExist) {
			return AppArmorPathInfo{Mode: map[bool]os.FileMode{true: 0o755, false: os.ModeDir | 0o755}[at == p]}, nil
		}
		return info, err
	}
	return e.refuseAttachmentPath(name, p)
}

func AppArmorCheck(e AppArmorEnv) AppArmorStatus {
	st := AppArmorStatus{ProfilePath: e.path(appArmorProfileFile)}
	if e.GOOS != "linux" {
		st.Notes = append(st.Notes, "not Linux: nothing to do")
		return st
	}
	if b, err := os.ReadFile(e.path(restrictSysctl)); err == nil {
		st.Restrict = strings.TrimSpace(string(b))
	}
	st.Applicable = st.Restrict == "1"
	if bw, err := e.LookPath("bwrap"); err == nil {
		st.BwrapPath = bw
		if err := e.refuseAttachmentPath("bwrap", st.BwrapPath); err != nil {
			st.BwrapRefusal = err.Error()
			st.Notes = append(st.Notes, "warning: "+st.BwrapRefusal)
		}
	} else {
		st.Notes = append(st.Notes, "bwrap is not installed; Codex, and peer when a Docker or Podman socket exists, need it: sudo apt install bubblewrap")
	}
	chosen := e.AgyPath != "" || e.Getenv != nil && e.Getenv("PEER_AGY_BIN") != ""
	st.AgyPath = e.findAgy()
	if st.AgyPath == "" {
		st.Notes = append(st.Notes, "agy was not found, so the profile leaves it out; for Gemini, install it and run peer-setup ubuntu")
	} else if err := e.refuseAttachmentPath("agy", st.AgyPath); err != nil && !chosen {
		st.Notes = append(st.Notes, "the profile leaves agy out ("+strings.TrimPrefix(err.Error(), "refusing ")+"); for Gemini, run peer-setup ubuntu")
		st.AgyPath = ""
	} else if err != nil {
		st.AgyRefusal = err.Error()
		st.Notes = append(st.Notes, "warning: "+st.AgyRefusal)
	}
	grantBwrap := st.BwrapPath
	if file, noNested := e.otherBwrapProfile(st.BwrapPath); file != "" {
		grantBwrap = ""
		st.Notes = append(st.Notes, file+" already covers bwrap, so the profile leaves it out; two profiles for it stop bwrap")
		if _, err := os.Lstat(e.path(seatpaths.BwrapCopy)); noNested && err == nil {
			grantBwrap = seatpaths.BwrapCopy
			if err := e.refuseAttachmentPath("bwrap", grantBwrap); err != nil {
				st.BwrapRefusal = err.Error()
				st.Notes = append(st.Notes, "warning: "+st.BwrapRefusal)
			}
		}
	}
	got, readErr := e.readProfile()
	st.stale = grantBwrap != st.BwrapPath && st.BwrapPath != "" && bytes.Contains(got, []byte("\nprofile peerrobots-bwrap "+st.BwrapPath+" "))
	if grantBwrap == "" && st.AgyPath == "" && st.BwrapPath != "" {
		st.Installed = len(got) > 0
	} else if prof, err := AppArmorProfile(grantBwrap, st.AgyPath); err == nil {
		st.Profile = prof
		if readErr == nil {
			st.Installed = true
			st.coversAgy = bytes.Contains(got, []byte("\nprofile peerrobots-agy "))
			st.Current = bytes.Equal(got, []byte(prof))
		}
	} else {
		st.Notes = append(st.Notes, err.Error())
	}
	if st.BwrapPath != "" && st.BwrapRefusal == "" {
		if e.EUID == 0 {
			st.Notes = append(st.Notes, "run this again without sudo to test bwrap as your own user")
		} else if out, err := e.Run(st.BwrapPath, "--ro-bind", "/", "/", "--dev", "/dev", "--", "/bin/true"); err == nil {
			st.BwrapStarts = "yes"
		} else {
			st.BwrapStarts = "no: " + strings.TrimSpace(string(out))
		}
	}
	if !st.Applicable {
		st.Notes = append(st.Notes, "this kernel does not restrict unprivileged user namespaces; no profile is needed")
	}
	return st
}

var ErrNeedsRoot = errors.New("this writes /etc/apparmor.d and loads the profile into the kernel: run it with sudo")

// LockProfile uses the directory because Ubuntu setup runs as the user and
// cannot create or write the root-owned files its privileged steps replace.
func (e *AppArmorEnv) LockProfile() (func(), error) { return e.lockProfile(30 * time.Second) }

func (e *AppArmorEnv) lockProfile(wait time.Duration) (func(), error) {
	if e.GOOS != "linux" || e.profileLocked {
		return func() {}, nil
	}
	dir := e.path(appArmorDir)
	var unlock func()
	var err error
	if runtime.GOOS == "windows" {
		unlock, err = lockfile.Acquire(filepath.Join(dir, "."+AppArmorProfileName+".lock"), wait)
	} else {
		f, openErr := os.Open(dir)
		if openErr != nil {
			return nil, openErr
		}
		unlock, err = lockfile.AcquireFile(f, wait)
	}
	if err != nil {
		return nil, err
	}
	e.profileLocked = true
	return func() {
		e.profileLocked = false
		unlock()
	}, nil
}

func (e AppArmorEnv) readProfile() ([]byte, error) {
	// Setup holds the lock while it waits for a sudo password, so a reader goes on without it.
	unlock, err := e.lockProfile(time.Second)
	if err == nil {
		defer unlock()
	} else if !errors.Is(err, os.ErrDeadlineExceeded) {
		return nil, err
	}
	return fsutil.ReadFile(e.path(appArmorProfileFile))
}

func AppArmorApply(e AppArmorEnv) (AppArmorStatus, error) {
	unlock, err := e.LockProfile()
	if err != nil {
		return AppArmorStatus{ProfilePath: e.path(appArmorProfileFile)}, err
	}
	defer unlock()
	st := AppArmorCheck(e)
	switch {
	case e.GOOS != "linux":
		return st, errors.New("AppArmor profiles apply to Linux only")
	case st.AgyPath == "" && st.coversAgy:
		return st, errors.New("the installed profile covers agy and this one would not: pass --agy <path>, or run --remove first")
	case st.BwrapRefusal != "":
		return st, errors.New(st.BwrapRefusal)
	case st.AgyRefusal != "":
		return st, errors.New(st.AgyRefusal)
	case st.Profile == "":
		return st, errors.New(strings.Join(st.Notes, "; "))
	case e.EUID != 0:
		return st, ErrNeedsRoot
	}
	if st.stale && e.loaded("peerrobots-bwrap") {
		if out, err := e.Run("apparmor_parser", "-R", st.ProfilePath); err != nil {
			return st, fmt.Errorf("apparmor_parser -R %s failed: %v %s", st.ProfilePath, err, strings.TrimSpace(string(out)))
		}
	}
	if err := fsutil.WriteFile(st.ProfilePath, []byte(st.Profile), 0o644); err != nil {
		return st, fmt.Errorf("write %s: %w", st.ProfilePath, err)
	}
	if out, err := e.Run("apparmor_parser", "-r", st.ProfilePath); err != nil {
		_ = os.Remove(st.ProfilePath)
		return st, fmt.Errorf("apparmor_parser -r %s failed, file removed again: %v %s", st.ProfilePath, err, strings.TrimSpace(string(out)))
	}
	st.Installed, st.Current = true, true
	return st, nil
}

func AppArmorRemove(e AppArmorEnv) (AppArmorStatus, error) {
	unlock, err := e.LockProfile()
	if errors.Is(err, os.ErrNotExist) {
		return AppArmorCheck(e), nil
	}
	if err != nil {
		return AppArmorStatus{ProfilePath: e.path(appArmorProfileFile)}, err
	}
	defer unlock()
	st := AppArmorCheck(e)
	if e.EUID != 0 {
		return st, ErrNeedsRoot
	}
	got, err := fsutil.ReadFile(st.ProfilePath)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if !bytes.Contains(got, []byte("Installed by peer-setup apparmor")) {
		return st, fmt.Errorf("%s was not written by peer-setup; leaving it alone", st.ProfilePath)
	}
	if out, err := e.Run("apparmor_parser", "-R", st.ProfilePath); err != nil {
		return st, fmt.Errorf("apparmor_parser -R %s failed; file kept so you can retry: %v %s", st.ProfilePath, err, strings.TrimSpace(string(out)))
	}
	if err := os.Remove(st.ProfilePath); err != nil {
		return st, err
	}
	st.Installed, st.Current = false, false
	return st, nil
}

func SandboxBlocked(e AppArmorEnv, peerSetup string) (bool, string) {
	st := AppArmorCheck(e)
	if !st.Applicable || e.EUID == 0 || st.BwrapRefusal != "" || st.BwrapStarts == "yes" {
		return false, ""
	}
	return true, ShellArg(peerSetup) + " ubuntu"
}
