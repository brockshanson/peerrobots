package gemini

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/driver/procwall"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

type usernsProbe struct {
	Ran    bool
	OK     bool
	Detail string
}

var (
	usernsProbeOnce   sync.Once
	usernsProbeCached usernsProbe
)

var linuxUsernsProber = func() usernsProbe {
	usernsProbeOnce.Do(func() { usernsProbeCached = runUsernsProbe() })
	return usernsProbeCached
}

func runUsernsProbe() usernsProbe {
	unshare, err := exec.LookPath("unshare")
	if err != nil {
		return usernsProbe{}
	}
	out, err := exec.Command(unshare, "--user", "--map-root-user", "/bin/true").CombinedOutput()
	if err == nil {
		return usernsProbe{Ran: true, OK: true}
	}
	if _, ok := err.(*exec.ExitError); !ok {
		return usernsProbe{}
	}
	return usernsProbe{Ran: true, Detail: strings.TrimSpace(string(out))}
}

const usernsRemedy = "on Ubuntu 23.10+ run `peer-setup ubuntu`, which grants user " +
	"namespaces to agy and bwrap only; " +
	"see docs/install.md, \"Linux: set up the sandboxes\""

var bwrapStarted atomic.Bool

var linuxBwrapProber = func() usernsProbe {
	if bwrapStarted.Load() {
		return usernsProbe{Ran: true, OK: true}
	}
	p := runBwrapProbe()
	bwrapStarted.Store(p.OK)
	return p
}

func runBwrapProbe() usernsProbe {
	bwrap, err := bwrapLookPath()
	if err != nil {
		return usernsProbe{}
	}
	out, err := exec.Command(bwrap, "--ro-bind", "/", "/", "--dev", "/dev", "--", "/bin/true").CombinedOutput()
	if err == nil {
		return usernsProbe{Ran: true, OK: true}
	}
	if _, ok := err.(*exec.ExitError); !ok {
		return usernsProbe{}
	}
	return usernsProbe{Ran: true, Detail: strings.TrimSpace(string(out))}
}

var linuxNestedCheck = sync.OnceValue(func() error {
	if runtime.GOOS != "linux" {
		return nil
	}
	return outerfence.NestingProblem("Gemini")
})

var linuxWallCheck = func() error {
	if runtime.GOOS == "linux" && !linuxBwrapProber().OK {
		return errors.New("bubblewrap is missing or cannot start here")
	}
	return nil
}

func linuxSecretsClaim(p fence.SlatProfile) fence.SlatProfile {
	if err := linuxWallCheck(); err != nil && p.Enforcement == fence.Enforced {
		return procwall.Withdraw(p, err)
	}
	return p
}

const appArmorGrantFile = "/etc/apparmor.d/peerrobots-userns"

var readAppArmorGrant = func() ([]byte, error) { return os.ReadFile(appArmorGrantFile) }

// Non-root cannot list loaded profiles; bwrap starting proves the whole file loaded.
func appArmorGrantCovers(agyPath string) (bool, string) {
	if agyPath == "" {
		return false, "the agy path is unknown"
	}
	if real, err := filepath.EvalSymlinks(agyPath); err == nil {
		agyPath = real
	}
	body, err := readAppArmorGrant()
	if err != nil {
		return false, "no " + appArmorGrantFile
	}
	text := string(body)
	if !strings.Contains(text, "Installed by peer-setup apparmor") {
		return false, appArmorGrantFile + " was not written by peer-setup"
	}
	if !strings.Contains(text, AppArmorGrantEntry("peerrobots-agy", agyPath)) {
		return false, fmt.Sprintf("%s does not grant %s", appArmorGrantFile, agyPath)
	}
	bwrap, err := bwrapLookPath()
	if err != nil || !strings.Contains(text, AppArmorGrantEntry("peerrobots-bwrap", bwrap)) && !appArmorLoaded("peerrobots-agy") {
		return false, appArmorGrantFile + " has no entry for this bwrap, so peer cannot prove it is loaded"
	}
	if b := linuxBwrapProber(); !b.Ran || !b.OK {
		return false, appArmorGrantFile + " is on disk but bwrap still cannot start, so it is not loaded"
	}
	return true, ""
}

var appArmorLoaded = func(profile string) bool {
	found, _ := filepath.Glob("/sys/kernel/security/apparmor/policy/profiles/" + profile + ".*")
	return len(found) > 0
}

func AppArmorGrantEntry(name, path string) string {
	return fmt.Sprintf("profile %s %s flags=(unconfined) {\n  userns,", name, path)
}

func verifyLinuxUserns(platform, agyPath string) fenceVerdict {
	if platform != "linux" {
		return fenceVerdict{Verified: true}
	}
	if err := linuxNestedCheck(); err != nil {
		return fenceVerdict{Reason: err.Error()}
	}
	p := linuxUsernsProber()
	if !p.Ran || p.OK {
		return fenceVerdict{Verified: true}
	}
	granted, why := appArmorGrantCovers(agyPath)
	if granted {
		return fenceVerdict{Verified: true}
	}
	return fenceVerdict{Reason: fmt.Sprintf("this host blocks unprivileged user namespaces (unshare --user --map-root-user: %q), "+
		"which agy's terminal sandbox needs: without a grant agy refuses every shell command, and peer cannot see "+
		"a grant for this agy (%s), so no boundary is claimed; %s", p.Detail, why, usernsRemedy)}
}

func verifyLinuxWrapperCanStart(platform string, spawn outerSpawn) fenceVerdict {
	if platform != "linux" || spawn.wrapper != outerWrapperLinuxBwrap {
		return fenceVerdict{Verified: true}
	}
	p := linuxBwrapProber()
	if !p.Ran || p.OK {
		return fenceVerdict{Verified: true}
	}
	return fenceVerdict{HardRefuse: true, Reason: fmt.Sprintf("peer must run agy inside bwrap to mask sockets %v and protect read-only paths %v, but bwrap cannot "+
		"start on this host (%q); %s", spawn.bwrapMasks, spawn.bwrapReadOnly, p.Detail, usernsRemedy)}
}
