package setup

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
)

type ubuntuHost struct {
	AppArmorEnv
	t    *testing.T
	home string
	have map[string]string
	runs bool
	vars map[string]string
}

func newUbuntuHost(t *testing.T, seats ...string) *ubuntuHost {
	h := &ubuntuHost{t: t, home: t.TempDir(), have: map[string]string{"apt-get": "/usr/bin/apt-get", "bwrap": "/usr/bin/bwrap"}}
	h.home, _ = filepath.EvalSymlinks(h.home)
	h.vars = map[string]string{"HOME": h.home, "XDG_CONFIG_HOME": filepath.Join(h.home, "cfg")}
	h.AppArmorEnv = (&fakeAA{}).env(t, 1000)
	h.Root, _ = filepath.EvalSymlinks(h.Root)
	h.AgyPath = ""
	h.Getenv = func(k string) string { return h.vars[k] }
	h.LookPath = func(n string) (string, error) {
		if p := h.have[n]; p != "" {
			return p, nil
		}
		return "", errors.New("not found")
	}
	h.Run = func(string, ...string) ([]byte, error) {
		if h.runs {
			return nil, nil
		}
		return []byte("Permission denied"), errors.New("exit 1")
	}
	for _, s := range seats {
		if s == "" {
			continue
		}
		h.have[s] = h.write(filepath.Join(h.home, s), s+" v1")
	}
	return h
}

func (h *ubuntuHost) write(p, body string) string {
	h.t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		h.t.Fatal(err)
	}
	return p
}

func (h *ubuntuHost) commands() []string {
	var out []string
	for _, s := range PlanUbuntu(h.AppArmorEnv, "/p/peer-setup").Steps {
		out = append(out, s.Command())
	}
	return out
}

func (h *ubuntuHost) finish(agy bool) {
	h.t.Helper()
	path := ""
	if agy {
		path = agyRootCopy
	}
	prof, err := AppArmorProfile("/usr/bin/bwrap", path)
	if err != nil {
		h.t.Fatal(err)
	}
	h.write(filepath.Join(h.Root, appArmorDir, AppArmorProfileName), prof)
	h.runs = true
}

func TestUbuntuPlansOnlyWhatIsMissing(t *testing.T) {
	const apt, write, load = "sudo apt-get install bubblewrap", "sudo tee /etc/apparmor.d/peerrobots-userns", "sudo apparmor_parser -r /etc/apparmor.d/peerrobots-userns"
	want := func(t *testing.T, h *ubuntuHost, cmds ...string) {
		t.Helper()
		if got := h.commands(); strings.Join(got, "\n") != strings.Join(cmds, "\n") || len(got) != len(cmds) {
			t.Fatalf("got %q\nwant %q", got, cmds)
		}
	}
	t.Run("codex alone needs no agy", func(t *testing.T) {
		h := newUbuntuHost(t, "codex")
		want(t, h, write, load)
		delete(h.have, "bwrap")
		want(t, h, apt, write, load)
		h.have["bwrap"] = "/usr/bin/bwrap"
		h.finish(false)
		want(t, h)
	})
	t.Run("gemini gets a copy that only root can change", func(t *testing.T) {
		h := newUbuntuHost(t, "agy")
		install := copyAsRoot(h.have["agy"])
		want(t, h, install, write, load, "")
		h.write(h.path(agyRootCopy), "agy v1")
		want(t, h, write, load, "")
		h.finish(true)
		want(t, h, "")
		if err := SaveAgyRootCopy(h.AppArmorEnv); err != nil {
			t.Fatal(err)
		}
		file, _ := seatpaths.ConfigPath(h.Getenv, nil)
		if saved, err := seatpaths.Read(file); err != nil || saved["agy"] != agyRootCopy {
			t.Fatalf("saved %v, %v", saved, err)
		}
	})
	t.Run("an agy update is offered again", func(t *testing.T) {
		h := newUbuntuHost(t, "agy")
		h.finish(true)
		h.write(h.path(agyRootCopy), "agy v1")
		h.vars["PEER_AGY_BIN"] = h.path(agyRootCopy)
		want(t, h)
		h.write(h.have["agy"], "agy v2")
		want(t, h, copyAsRoot(h.have["agy"]))
	})
	t.Run("Homebrew's agy is copied as the program its script starts", func(t *testing.T) {
		h := newUbuntuHost(t, "agy")
		program := h.write(filepath.Join(h.home, "Caskroom", "antigravity"), "\x7fELF agy v1")
		h.write(h.have["agy"], "#!/bin/bash\nAGY_CLI_DISABLE_AUTO_UPDATE=\"true\" exec \""+program+"\"  \"$@\"\n")
		want(t, h, copyAsRoot(program), write, load, "")
		if err := os.Remove(program); err != nil {
			t.Fatal(err)
		}
		if got := PlanUbuntu(h.AppArmorEnv, "/p/peer-setup").Blocked; !strings.Contains(got, h.have["agy"]) {
			t.Fatalf("a script without its program: blocked = %q", got)
		}
	})
	t.Run("nothing to do", func(t *testing.T) {
		want(t, newUbuntuHost(t))
		h := newUbuntuHost(t, "codex", "agy")
		h.write(h.path(restrictSysctl), "0\n")
		want(t, h)
	})
}

func TestUbuntuRefusesToRunAsRoot(t *testing.T) {
	h := newUbuntuHost(t, "codex")
	h.EUID = 0
	if pl := PlanUbuntu(h.AppArmorEnv, "/p/peer-setup"); pl.Blocked == "" || len(pl.Steps) != 0 {
		t.Fatalf("as root: %+v", pl)
	}
}

func TestSavingTheAgyCopyKeepsOtherSeats(t *testing.T) {
	h := newUbuntuHost(t, "agy")
	if err := SaveAgyRootCopy(h.AppArmorEnv); err == nil {
		t.Fatal("recorded a copy that does not exist")
	}
	h.write(h.path(agyRootCopy), "agy v1")
	file, _ := seatpaths.ConfigPath(h.Getenv, nil)
	if err := seatpaths.Write(file, map[string]string{"codex": "/c", "agy": "/old"}); err != nil {
		t.Fatal(err)
	}
	if err := SaveAgyRootCopy(h.AppArmorEnv); err != nil {
		t.Fatal(err)
	}
	if got := seatpaths.KeepStored(file, map[string]string{"codex": "/c2", "agy": "/detected"}); got["agy"] != agyRootCopy || got["codex"] != "/c2" {
		t.Fatalf("a later setup run: %v", got)
	}
	if saved, _ := seatpaths.Read(file); saved["codex"] != "/c" {
		t.Fatalf("lost another seat: %v", saved)
	}
}

func TestUbuntuCopiesOnlyTheAgyItChecked(t *testing.T) {
	h := newUbuntuHost(t, "agy")
	step := PlanUbuntu(h.AppArmorEnv, "/p/peer-setup").Steps[0]
	h.write(h.path(agyRootCopy), "agy v1")
	if err := step.Check(h.AppArmorEnv); err != nil {
		t.Fatal(err)
	}
	h.write(h.path(agyRootCopy), "swapped while the question waited")
	if err := step.Check(h.AppArmorEnv); err == nil {
		t.Fatal("a swapped agy was accepted")
	}
}

func TestUbuntuRunsOnlySystemProgramsAsRootAndShowsTheText(t *testing.T) {
	h := newUbuntuHost(t, "codex", "agy")
	delete(h.have, "bwrap")
	system := map[string]bool{"apt-get": true, "install": true, "tee": true, "apparmor_parser": true}
	for _, s := range PlanUbuntu(h.AppArmorEnv, filepath.Join(h.home, "peer-setup")).Steps {
		if len(s.Argv) > 0 && (s.Argv[0] != "sudo" || !system[s.Argv[1]]) {
			t.Errorf("runs as root: %q", s.Argv)
		}
		if s.Argv == nil || s.Argv[1] != "tee" {
			continue
		}
		if want, err := AppArmorProfile("/usr/bin/bwrap", agyRootCopy); err != nil || s.Input != want {
			t.Errorf("writes %q, want %q", s.Input, want)
		}
		h.write(h.path(appArmorProfileFile), s.Input)
		if err := s.Check(h.AppArmorEnv); err != nil {
			t.Error(err)
		}
		h.write(h.path(appArmorProfileFile), s.Input+"x")
		if s.Check(h.AppArmorEnv) == nil {
			t.Error("accepted a file that holds other text")
		}
	}
}

func TestUbuntuGrantsNothingToAnAgyOthersCanChange(t *testing.T) {
	h := newUbuntuHost(t, "agy")
	h.write(h.path(agyRootCopy), "agy v1")
	h.Lstat = func(p string) (AppArmorPathInfo, error) {
		if p == agyRootCopy {
			return AppArmorPathInfo{UID: 1000, Mode: 0o755}, nil
		}
		return AppArmorPathInfo{Mode: 0o755}, nil
	}
	if pl := PlanUbuntu(h.AppArmorEnv, "/p/peer-setup"); pl.Blocked == "" {
		t.Fatalf("granted: %+v", pl)
	}
}

func TestUbuntuCopiesNothingIntoAFolderOthersCanChange(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("peer-setup ubuntu does not run on Windows")
	}
	for _, seat := range []string{"agy", "copilot"} {
		for _, open := range []bool{false, true} {
			h := newUbuntuHost(t, seat)
			if seat == "copilot" {
				h.ubuntu2604(restrictProfile)
			}
			h.runs = true
			dir := filepath.Dir(seatpaths.BwrapCopy)
			h.Lstat = func(p string) (AppArmorPathInfo, error) {
				if filepath.Dir(p) == dir || p == dir && !open {
					return AppArmorPathInfo{}, &os.PathError{Op: "lstat", Path: p, Err: os.ErrNotExist}
				}
				return AppArmorPathInfo{Mode: map[bool]os.FileMode{true: 0o775, false: 0o755}[p == dir]}, nil
			}
			if pl := PlanUbuntu(h.AppArmorEnv, "/p/peer-setup"); (pl.Blocked != "") != open {
				t.Errorf("%s, folder open to others %t: %q", seat, open, pl.Blocked)
			}
		}
	}
}

func TestUbuntuFindsCopilotWherePeerDoes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("peer-setup ubuntu does not run on Windows")
	}
	h := newUbuntuHost(t)
	h.ubuntu2604(restrictProfile)
	h.runs = true
	h.have["/x/copilot"], h.have["copilot"] = "/x/copilot", "/x/copilot"
	for bin, steps := range map[string]int{"/x/copilot": 3, "/x/gone": 0, "copilot": 0} {
		h.vars["PEER_COPILOT_BIN"] = bin
		if got, _ := h.names(); len(got) != steps {
			t.Errorf("%s: got %q", bin, got)
		}
	}
}

func TestARuleThatRunsBubblewrapIsNotAProfileForIt(t *testing.T) {
	h := newUbuntuHost(t, "codex")
	h.ubuntu2604("profile other /usr/bin/other flags=(attach_disconnected) {\n  /usr/bin/bwrap ix, # {\n  /usr/bin/bwrap Cx -> {a,b},\n}\n")
	h.finish(false)
	if got, _ := h.names(); len(got) != 0 {
		t.Errorf("a working permission would go: %q", got)
	}
	for _, header := range []string{"/usr/bin/bwrap {", "\"/usr/bin/bwrap\" flags=(a,b) { # x", "profile bwrap /usr/bin/bwrap{", "profile bwrap /usr/bin/bwrap flags=(a,\n b)\n{", "/usr/bin/bwrap { userns, }"} {
		h.ubuntu2604(header + "\n}\n")
		if file, _ := h.otherBwrapProfile(""); file == "" {
			t.Errorf("%s is not seen as a profile", header)
		}
	}
}

func TestUbuntuQuotesAndRefusesOddPaths(t *testing.T) {
	h := newUbuntuHost(t)
	h.have["agy"] = h.write(filepath.Join(h.home, "it's $(id) here", "agy"), "agy v1")
	quoted := "'" + strings.ReplaceAll(h.have["agy"], "'", `'\''`) + "'"
	if got := h.commands(); len(got) == 0 || !strings.Contains(got[0], quoted) {
		t.Fatalf("got %q, want %s in it", got, quoted)
	}
	h.vars["PEER_AGY_BIN"] = h.write(filepath.Join(h.home, "a\x1b[2Kb", "agy"), "agy v1")
	if pl := PlanUbuntu(h.AppArmorEnv, "/p/peer-setup"); pl.Blocked == "" || strings.ContainsRune(pl.Blocked, 0x1b) {
		t.Fatalf("a path that hides text was accepted: %+v", pl)
	}
	h.vars["PEER_AGY_BIN"] = filepath.Join(h.home, "gone")
	if pl := PlanUbuntu(h.AppArmorEnv, "/p/peer-setup"); pl.Blocked == "" {
		t.Fatalf("a missing agy was accepted: %+v", pl)
	}
}

func copyAsRoot(from string) string {
	return UbuntuStep{Argv: []string{"sudo", "install", "-D", "-o", "root", "-g", "root", "-m", "0755", from, agyRootCopy}}.Command()
}

const (
	restrictProfile = "profile bwrap /usr/bin/bwrap flags=(attach_disconnected) {\n  allow pix /** -> &bwrap//&unpriv_bwrap,\n}\n"
	openProfile     = "abi <abi/4.0>,\nprofile bwrap /usr/bin/bwrap flags=(unconfined) {\n  userns,\n}\n"
)

func TestUbuntuInstallsWhatClaudeNeeds(t *testing.T) {
	const both = "sudo apt-get install bubblewrap socat"
	for name, tc := range map[string]struct {
		seat, restrict string
		have           []string
		want           string
	}{
		"claude, Ubuntu 24.04":          {"claude", "1\n", nil, both},
		"claude, WSL or Debian":         {"claude", "0\n", nil, both},
		"claude, only bubblewrap":       {"claude", "0\n", []string{"bwrap"}, "sudo apt-get install socat"},
		"claude, both":                  {"claude", "0\n", []string{"bwrap", "socat"}, ""},
		"codex needs no socat":          {"codex", "0\n", nil, "sudo apt-get install bubblewrap"},
		"nothing installed, nothing to": {"", "0\n", nil, ""},
	} {
		h := newUbuntuHost(t, tc.seat)
		delete(h.have, "bwrap")
		for _, p := range tc.have {
			h.have[p] = "/usr/bin/" + p
		}
		h.write(h.path(restrictSysctl), tc.restrict)
		got := h.commands()
		if tc.want == "" && len(got) != 0 || tc.want != "" && (len(got) == 0 || got[0] != tc.want) {
			t.Errorf("%s: got %q, want %q first", name, got, tc.want)
		}
		if tc.restrict == "0\n" && len(got) > 1 {
			t.Errorf("%s: a permission is written where nothing is blocked: %q", name, got)
		}
	}
}

func TestPackagesComeFromTheManagerThisLinuxHas(t *testing.T) {
	for manager, want := range map[string]string{
		"apt-get": "apt-get install", "dnf": "dnf install", "zypper": "zypper install", "pacman": "pacman -S --needed", "apk": "apk add", "": "",
	} {
		h := newUbuntuHost(t, "claude")
		delete(h.have, "bwrap")
		delete(h.have, "apt-get")
		h.write(h.path(restrictSysctl), "0\n")
		if manager != "" {
			h.have[manager] = "/usr/bin/" + manager
		}
		pl := PlanUbuntu(h.AppArmorEnv, "/p/peer-setup")
		if want == "" {
			if len(pl.Steps) != 0 || !strings.Contains(pl.Blocked, "bubblewrap and socat") {
				t.Errorf("no package manager: %+v", pl)
			}
			continue
		}
		if len(pl.Steps) != 1 || pl.Steps[0].Command() != "sudo "+want+" bubblewrap socat" {
			t.Errorf("%s: %+v", manager, pl)
		}
		h.EUID = 0
		if pl := PlanUbuntu(h.AppArmorEnv, "/p/peer-setup"); len(pl.Steps) != 0 || !strings.HasSuffix(pl.Blocked, "with: "+want+" bubblewrap socat") {
			t.Errorf("%s as root: %+v", manager, pl)
		}
	}
}

func (h *ubuntuHost) ubuntu2604(profile string) {
	h.write(h.path("/etc/apparmor.d/bwrap-userns-restrict"), profile)
	h.write(h.path("/sys/kernel/security/apparmor/policy/profiles/bwrap.16/name"), "bwrap")
	h.write(h.path("/etc/passwd"), "root:x:0:0::/root:/bin/sh\nme:x:1000:1001::/h/me:/bin/sh\nyou:x:1002:1002::/h/you:/bin/sh\n")
	h.write(h.path("/etc/group"), "root:x:0:\nsudo:x:27:me,you\nmine:x:1001:\n")
	h.write(h.path(seatpaths.SystemBwrap), "bwrap 1")
	h.have["socat"] = "/usr/bin/socat"
}

func (h *ubuntuHost) names() (names []string, text string) {
	pl := PlanUbuntu(h.AppArmorEnv, "/p/peer-setup")
	if pl.Blocked != "" {
		names = append(names, "blocked: "+pl.Blocked)
	}
	for _, s := range pl.Steps {
		name := strings.TrimPrefix(s.Command(), "sudo ")
		name = strings.ReplaceAll(name, "/etc/apparmor.d/peerrobots-userns", "ours")
		if strings.HasSuffix(name, agyRootCopy) {
			name = "copy agy"
		}
		names, text = append(names, name), text+s.Input
	}
	return names, text + strings.Join(pl.Notes, "\n")
}

func TestUbuntuNeverAddsASecondBubblewrapProfile(t *testing.T) {
	old, err := AppArmorProfile("/usr/bin/bwrap", agyRootCopy)
	if err != nil {
		t.Fatal(err)
	}
	const copyBwrap = "install -D -o root -g mine -m 0750 /usr/bin/bwrap /usr/local/libexec/peerrobots/bwrap"
	for name, tc := range map[string]struct {
		seats          []string
		other, ours    string
		starts, noAuto bool
		want           []string
	}{
		"26.04, codex":                       {seats: []string{"codex"}, other: restrictProfile, starts: true},
		"26.04, claude and codex":            {seats: []string{"claude", "codex"}, other: restrictProfile, starts: true, want: []string{copyBwrap, "tee ours", "apparmor_parser -r ours"}},
		"26.04, gemini":                      {seats: []string{"agy"}, other: restrictProfile, starts: true, want: []string{copyBwrap, "copy agy", "tee ours", "apparmor_parser -r ours", ""}},
		"26.04, copilot":                     {seats: []string{"copilot"}, other: restrictProfile, starts: true, want: []string{copyBwrap, "tee ours", "apparmor_parser -r ours"}},
		"26.04, codex, set up before":        {seats: []string{"codex"}, other: restrictProfile, ours: old, want: []string{"apparmor_parser -R ours", "rm ours"}},
		"26.04, gemini, set up before":       {seats: []string{"codex", "agy"}, other: restrictProfile, ours: old, want: []string{"apparmor_parser -R ours", copyBwrap, "copy agy", "tee ours", "apparmor_parser -r ours", ""}},
		"the person's own profile, gemini":   {seats: []string{"agy"}, other: openProfile, starts: true, want: []string{"copy agy", "tee ours", "apparmor_parser -r ours", ""}},
		"the person's own profile, both now": {seats: []string{"agy"}, other: openProfile, ours: old, want: []string{"apparmor_parser -R ours", "copy agy", "tee ours", "apparmor_parser -r ours", ""}},
		"a profile that is switched off":     {seats: []string{"codex"}, other: restrictProfile, noAuto: true, want: []string{"tee ours", "apparmor_parser -r ours"}},
	} {
		h := newUbuntuHost(t, tc.seats...)
		h.ubuntu2604(tc.other)
		h.runs = tc.starts
		if tc.noAuto {
			h.write(h.path("/etc/apparmor.d/disable/bwrap-userns-restrict"), "")
		}
		if tc.ours != "" {
			h.write(h.path(appArmorProfileFile), tc.ours)
			h.write(h.path("/sys/kernel/security/apparmor/policy/profiles/peerrobots-bwrap.17/name"), "peerrobots-bwrap")
		}
		got, text := h.names()
		if strings.Join(got, "\n") != strings.Join(tc.want, "\n") {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
		if !tc.noAuto && strings.Contains(text, "profile peerrobots-bwrap /usr/bin/bwrap") {
			t.Errorf("%s: writes a second profile for bubblewrap", name)
		}
	}
	h := newUbuntuHost(t, "agy")
	h.ubuntu2604(restrictProfile)
	if err := errors.Join(os.RemoveAll(h.path("/sys/kernel/security/apparmor")), os.Remove(h.path(restrictSysctl))); err != nil {
		t.Fatal(err)
	}
	if got, _ := h.names(); len(got) != 0 {
		t.Errorf("WSL has the file but no AppArmor: %q", got)
	}
}

func TestUbuntuKeepsTheBubblewrapCopyCurrentAndPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("peer-setup ubuntu does not run on Windows")
	}
	const copied = "install -D -o root -g mine -m 0750 /usr/bin/bwrap /usr/local/libexec/peerrobots/bwrap"
	host := func() *ubuntuHost {
		h := newUbuntuHost(t, "copilot")
		h.ubuntu2604(restrictProfile)
		h.runs = true
		prof, err := AppArmorProfile(seatpaths.BwrapCopy, "")
		if err != nil {
			t.Fatal(err)
		}
		h.write(h.path(appArmorProfileFile), prof)
		h.write(h.path("/sys/kernel/security/apparmor/policy/profiles/peerrobots-bwrap.17/name"), "peerrobots-bwrap")
		if err := os.Chmod(h.write(h.path(seatpaths.BwrapCopy), "bwrap 1"), 0o750); err != nil {
			t.Fatal(err)
		}
		return h
	}
	check := func(what string, h *ubuntuHost, want ...string) {
		t.Helper()
		if got, _ := h.names(); strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s: got %q, want %q", what, got, want)
		}
	}
	h := host()
	check("all set up", h)
	if st := AppArmorCheck(h.AppArmorEnv); !st.Current {
		t.Errorf("the profile for the copy is not current: %+v", st)
	}
	h.write(h.path(seatpaths.SystemBwrap), "bwrap 2")
	check("Ubuntu updated bubblewrap", h, copied)
	h = host()
	if err := os.Chmod(h.path(seatpaths.BwrapCopy), 0o755); err != nil {
		t.Fatal(err)
	}
	check("everyone can run the copy", h, copied)
	h = host()
	h.Lstat = func(p string) (AppArmorPathInfo, error) {
		return AppArmorPathInfo{UID: map[bool]uint32{true: 1000}[p == seatpaths.BwrapCopy], Mode: 0o755}, nil
	}
	if st := AppArmorCheck(h.AppArmorEnv); st.BwrapRefusal == "" {
		t.Errorf("peer-setup apparmor would grant another person's program: %+v", st)
	}
	h = host()
	h.write(h.path(restrictSysctl), "0\n")
	h.write(h.path(seatpaths.SystemBwrap), "bwrap 2")
	check("the restriction is off, but not Ubuntu's profile", h, copied)
	h = host()
	if err := os.RemoveAll(h.path("/sys/kernel/security/apparmor/policy/profiles/peerrobots-bwrap.17")); err != nil {
		t.Fatal(err)
	}
	check("not loaded", h, "tee ours", "apparmor_parser -r ours")
	h = host()
	system := h.Run
	h.Run = func(name string, args ...string) ([]byte, error) {
		if name == seatpaths.BwrapCopy {
			return nil, errors.New("exit status 1")
		}
		return system(name, args...)
	}
	check("loaded, but the copy does not start", h, "tee ours", "apparmor_parser -r ours")
	h = host()
	delete(h.have, "copilot")
	h.have["codex"] = "/x/codex"
	check("nothing needs it", h, "rm /usr/local/libexec/peerrobots/bwrap")
	for _, shared := range []struct{ file, text string }{
		{"/etc/group", "mine:x:1001:me,you\n"},
		{"/etc/passwd", "me:x:1000:1001::/:/bin/sh\nyou:x:1002:1001::/:/bin/sh\n"},
	} {
		h = host()
		if err := os.Remove(h.path(seatpaths.BwrapCopy)); err != nil {
			t.Fatal(err)
		}
		h.write(h.path(shared.file), shared.text)
		got, text := h.names()
		if len(got) != 0 || !strings.Contains(text, "your group mine has other people in it") {
			t.Errorf("a group with others in %s: %q %q", shared.file, got, text)
		}
	}
}

func TestUbuntuUnloadsOnlyAPermissionThatIsLoaded(t *testing.T) {
	h := newUbuntuHost(t, "codex")
	h.finish(false)
	h.runs = false
	h.ubuntu2604(restrictProfile)
	profiles := "/sys/kernel/security/apparmor/policy/profiles/"
	if got := h.commands(); len(got) != 1 || got[0] != "sudo rm /etc/apparmor.d/peerrobots-userns" {
		t.Errorf("not loaded: %q", got)
	}
	h.write(h.path(profiles+"peerrobots-bwrap.17/name"), "peerrobots-bwrap")
	if got := h.commands(); len(got) != 2 {
		t.Errorf("loaded: %q", got)
	}
}

func TestUbuntuTakesBackAPermissionThatStopsBubblewrap(t *testing.T) {
	h := newUbuntuHost(t, "codex")
	if got := UndoBwrapGrant(h.AppArmorEnv); len(got) != 0 {
		t.Errorf("took back what was never written: %+v", got)
	}
	h.finish(false)
	if got := UndoBwrapGrant(h.AppArmorEnv); len(got) != 0 {
		t.Errorf("took back a permission that works: %+v", got)
	}
	h.runs = false
	if got := UndoBwrapGrant(h.AppArmorEnv); len(got) != 2 || got[0].Command() != "sudo apparmor_parser -R /etc/apparmor.d/peerrobots-userns" || got[1].Command() != "sudo rm /etc/apparmor.d/peerrobots-userns" {
		t.Errorf("got %+v", got)
	}
}

func TestClaudeBlockedNamesWhatIsMissing(t *testing.T) {
	h := newUbuntuHost(t, "claude")
	check := func(want string) {
		t.Helper()
		why, fix := ClaudeBlocked(h.AppArmorEnv, "/p/peer-setup")
		if (want == "") != (why == "") || !strings.Contains(why, want) || want != "" && fix != "/p/peer-setup ubuntu" {
			t.Errorf("got %q %q, want %q", why, fix, want)
		}
	}
	check("its sandbox needs socat.")
	delete(h.have, "bwrap")
	check("its sandbox needs bubblewrap and socat.")
	h.have["bwrap"], h.have["socat"] = "/usr/bin/bwrap", "/usr/bin/socat"
	check("Ubuntu stops its sandbox")
	h.runs = true
	check("")
	h.GOOS = "darwin"
	delete(h.have, "socat")
	check("")
}
