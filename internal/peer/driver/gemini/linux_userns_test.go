package gemini

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"

	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
)

func withLinuxWall(t *testing.T, err error) {
	t.Helper()
	old := linuxWallCheck
	linuxWallCheck = func() error { return err }
	t.Cleanup(func() { linuxWallCheck = old })
}

func withUsernsProbe(t *testing.T, p usernsProbe) {
	t.Helper()
	old, oldB, oldNested := linuxUsernsProber, linuxBwrapProber, linuxNestedCheck
	linuxNestedCheck = func() error { return nil }
	linuxUsernsProber = func() usernsProbe { return p }
	linuxBwrapProber = func() usernsProbe { return p }
	t.Cleanup(func() { linuxUsernsProber, linuxBwrapProber, linuxNestedCheck = old, oldB, oldNested })
}

func TestVerifyLinuxWrapperCanStart_ProfileClearsTheWrapperOnly(t *testing.T) {
	withUsernsProbe(t, ubuntu2404Blocked)
	linuxBwrapProber = func() usernsProbe { return usernsProbe{Ran: true, OK: true} }
	wrapped := outerSpawn{wrapper: outerWrapperLinuxBwrap, bwrapMasks: []string{"/var/run/docker.sock"}}
	if v := verifyLinuxWrapperCanStart("linux", wrapped); !v.Verified {
		t.Fatalf("bwrap starts, so the wrapper must not refuse: %+v", v)
	}
	if v := verifyLinuxUserns("linux", ""); v.Verified || !strings.Contains(v.Reason, "cannot see") {
		t.Fatalf("agy's own sandbox is still unproven: %+v", v)
	}
}

var ubuntu2404Blocked = usernsProbe{Ran: true, Detail: "unshare: write failed /proc/self/uid_map: Operation not permitted"}

func TestVerifyLinuxUserns_BlockedHostDegradesNotRefuses(t *testing.T) {
	withUsernsProbe(t, ubuntu2404Blocked)
	v := verifyLinuxUserns("linux", "")
	if v.Verified || v.HardRefuse {
		t.Fatalf("blocked userns must degrade to honor (so --unfenced still runs), got %+v", v)
	}
	for _, want := range []string{"user namespaces", "uid_map", "agy's terminal sandbox"} {
		if !strings.Contains(v.Reason, want) {
			t.Errorf("reason missing %q: %s", want, v.Reason)
		}
	}
}

func TestVerifyLinuxUserns_OnlyAMeasuredFailureDegrades(t *testing.T) {
	for name, p := range map[string]usernsProbe{"ok": {Ran: true, OK: true}, "absent": {}} {
		withUsernsProbe(t, p)
		if v := verifyLinuxUserns("linux", ""); !v.Verified {
			t.Errorf("%s: want verified, got %+v", name, v)
		}
	}
	withUsernsProbe(t, ubuntu2404Blocked)
	if v := verifyLinuxUserns("darwin", ""); !v.Verified {
		t.Errorf("darwin must not consult the Linux probe, got %+v", v)
	}
}

func TestVerifyLinuxWrapperCanStart_RefusesWhenTheSocketWrapperCannotRun(t *testing.T) {
	withUsernsProbe(t, ubuntu2404Blocked)
	wrapped := outerSpawn{wrapper: outerWrapperLinuxBwrap, bwrapMasks: []string{"/var/run/docker.sock"}}
	v := verifyLinuxWrapperCanStart("linux", wrapped)
	if v.Verified || !v.HardRefuse || !strings.Contains(v.Reason, "/var/run/docker.sock") {
		t.Fatalf("want a hard refusal naming the socket, got %+v", v)
	}
	if v := verifyLinuxWrapperCanStart("linux", outerSpawn{}); !v.Verified {
		t.Errorf("an unwrapped spawn has no wrapper to start, got %+v", v)
	}
	withUsernsProbe(t, usernsProbe{Ran: true, OK: true})
	if v := verifyLinuxWrapperCanStart("linux", wrapped); !v.Verified {
		t.Errorf("a host that allows userns must not refuse, got %+v", v)
	}
}

func withAppArmorGrant(t *testing.T, body string, bwrapStarts bool) {
	t.Helper()
	withUsernsProbe(t, ubuntu2404Blocked)
	linuxBwrapProber = func() usernsProbe { return usernsProbe{Ran: true, OK: bwrapStarts} }
	oldRead, oldLook := readAppArmorGrant, bwrapLookPath
	readAppArmorGrant = func() ([]byte, error) {
		if body == "" {
			return nil, os.ErrNotExist
		}
		return []byte(body), nil
	}
	bwrapLookPath = func() (string, error) { return "/usr/bin/bwrap", nil }
	oldLoaded := appArmorLoaded
	appArmorLoaded = func(string) bool { return false }
	t.Cleanup(func() { readAppArmorGrant, bwrapLookPath, appArmorLoaded = oldRead, oldLook, oldLoaded })
}

func grantFile(agy string) string {
	return "# Installed by peer-setup apparmor (PeerRobots).\n" +
		"\nprofile peerrobots-bwrap /usr/bin/bwrap flags=(unconfined) {\n  userns,\n\n  include if exists <local/peerrobots-bwrap>\n}\n" +
		"\nprofile peerrobots-agy " + agy + " flags=(unconfined) {\n  userns,\n\n  include if exists <local/peerrobots-agy>\n}\n"
}

func TestVerifyLinuxUserns_LoadedGrantForThisAgyVerifies(t *testing.T) {
	const agy = "/usr/local/libexec/peerrobots/agy"
	withAppArmorGrant(t, grantFile(agy), true)
	if v := verifyLinuxUserns("linux", agy); !v.Verified {
		t.Fatalf("a loaded grant naming this agy must verify, got %+v", v)
	}
}

func TestVerifyLinuxUserns_GrantThatDoesNotProveItselfDegrades(t *testing.T) {
	const agy = "/usr/local/libexec/peerrobots/agy"
	for name, tc := range map[string]struct {
		body, agy   string
		bwrapStarts bool
		want        string
	}{
		"no file":       {"", agy, true, "no /etc/apparmor.d/peerrobots-userns"},
		"foreign file":  {"profile peerrobots-agy " + agy + " flags=(unconfined) {\n  userns,", agy, true, "not written by peer-setup"},
		"other agy":     {grantFile("/opt/agy"), agy, true, "does not grant " + agy},
		"not loaded":    {grantFile(agy), agy, false, "not loaded"},
		"unknown agy":   {grantFile(agy), "", true, "agy path is unknown"},
		"no bwrap line": {strings.Replace(grantFile(agy), "/usr/bin/bwrap", "/opt/bwrap", 1), agy, true, "no entry for this bwrap"},
	} {
		withAppArmorGrant(t, tc.body, tc.bwrapStarts)
		v := verifyLinuxUserns("linux", tc.agy)
		if v.Verified || v.HardRefuse || !strings.Contains(v.Reason, tc.want) {
			t.Errorf("%s: want a degrade naming %q, got %+v", name, tc.want, v)
		}
	}
}

func TestLinuxAskAlwaysUsesBwrapWhenItStarts(t *testing.T) {
	prevMasks, prevLook, prevWSL := linuxSocketMasksFn, bwrapLookPath, linuxWSLInfo
	t.Cleanup(func() { linuxSocketMasksFn, bwrapLookPath, linuxWSLInfo = prevMasks, prevLook, prevWSL })
	linuxSocketMasksFn = func() []string { return nil }
	linuxWSLInfo = func() wsl.Info { return wsl.Info{} }
	agy := filepath.Join(t.TempDir(), "agy")
	withUsernsProbe(t, usernsProbe{})
	for starts, missing := range map[bool]error{true: nil, false: exec.ErrNotFound} {
		bwrapLookPath = func() (string, error) { return "/usr/bin/bwrap", missing }
		sp, err := buildLinuxSpawn(fenceReadOnly, "", agy, []string{"-p"})
		if err != nil {
			t.Fatal(err)
		}
		if sp.wrapped() != starts || starts && !containsSeq(sp.Args, "--unshare-pid", "--proc", "/proc") {
			t.Errorf("bwrap starts=%v: %+v", starts, sp)
		}
	}
}

func TestAFailedBubblewrapCheckIsNotRemembered(t *testing.T) {
	was, started := bwrapLookPath, bwrapStarted.Load()
	t.Cleanup(func() { bwrapLookPath = was; bwrapStarted.Store(started) })
	bwrapStarted.Store(false)
	bwrapLookPath = func() (string, error) { return "", exec.ErrNotFound }
	if linuxBwrapProber().OK {
		t.Error("a missing bubblewrap started")
	}
	script := filepath.Join(t.TempDir(), "bwrap")
	if err := os.WriteFile(script, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	bwrapLookPath = func() (string, error) { return script, nil }
	if runtime.GOOS != "windows" && !linuxBwrapProber().OK {
		t.Error("the next check still goes by the first")
	}
}

func TestLinuxSecretsClaimNeedsBwrap(t *testing.T) {
	for _, c := range []struct {
		err  error
		want fence.Enforcement
	}{{nil, fence.Enforced}, {errors.New("no bwrap"), fence.Honor}} {
		withLinuxWall(t, c.err)
		got := deriveGeminiCeiling(agyVersionMeasuredLinux, fenceVerdict{Verified: true}, false, "linux")[fence.SlatSecrets]
		if got.Enforcement != c.want {
			t.Errorf("wall error %v: secrets %v, want %v", c.err, got.Enforcement, c.want)
		}
	}
}

func TestAComputerThatStopsNestedSandboxesIsNamed(t *testing.T) {
	was := linuxNestedCheck
	t.Cleanup(func() { linuxNestedCheck = was })
	linuxNestedCheck = func() error { return errors.New("no sandbox inside bubblewrap") }
	if v := verifyLinuxUserns("linux", "/x/agy"); v.Verified || v.Reason != "no sandbox inside bubblewrap" {
		t.Errorf("the grant check says %+v", v)
	}
	d := New(Config{WorkspaceWrite: true})
	for _, wrapper := range []outerWrapperKind{outerWrapperLinuxView, outerWrapperLinuxBwrap} {
		if err := d.checkLinux(t.Context(), outerSpawn{wrapper: wrapper}, nil, "", "", nil); err == nil || err.Error() != "no sandbox inside bubblewrap" {
			t.Errorf("a job would start: %v", err)
		}
	}
}

func TestAGrantWithoutBubblewrapMustBeLoaded(t *testing.T) {
	const agy = "/usr/local/libexec/peerrobots/agy"
	text := "# Installed by peer-setup apparmor (PeerRobots).\n\n" + AppArmorGrantEntry("peerrobots-agy", agy) + "\n}\n"
	was := appArmorLoaded
	t.Cleanup(func() { appArmorLoaded = was })
	for _, loaded := range []bool{false, true} {
		withAppArmorGrant(t, text, true)
		appArmorLoaded = func(profile string) bool { return loaded && profile == "peerrobots-agy" }
		if v := verifyLinuxUserns("linux", agy); v.Verified != loaded {
			t.Errorf("loaded=%t: %+v", loaded, v)
		}
	}
}

func TestAnUnusableBubblewrapStopsEveryGeminiJob(t *testing.T) {
	withUsernsProbe(t, usernsProbe{})
	was, masks := bwrapLookPath, linuxSocketMasksFn
	t.Cleanup(func() { bwrapLookPath, linuxSocketMasksFn = was, masks })
	linuxSocketMasksFn = func() []string { return nil }
	for _, want := range []error{outerfence.ErrBwrapOutdated, outerfence.ErrBwrapBlocked} {
		bwrapLookPath = func() (string, error) { return "", want }
		if !canLimitView("linux") {
			t.Errorf("%v: an ask would go on without the read limit", want)
		}
		if _, err := New(Config{}).buildViewSpawn(nil, "", opened{}, "/x/agy", "", nil); err != want {
			t.Errorf("a limited job: %v", err)
		}
		for _, mode := range []fenceMode{fenceReadOnly, fenceWorkspaceWrite} {
			if spawn, err := buildLinuxSpawnWithWSL(mode, t.TempDir(), "/x/agy", nil, false); err != want {
				t.Errorf("mode %v would run %q: %v", mode, spawn.Path, err)
			}
		}
	}
}
