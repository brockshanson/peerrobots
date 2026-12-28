package setup

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
)

type fakeAA struct {
	calls   []string
	bwrapOK bool
	parseOK bool
}

func (f *fakeAA) env(t *testing.T, euid int) AppArmorEnv {
	root := t.TempDir()
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(filepath.Join(root, "proc/sys/kernel"), 0o755))
	must(os.MkdirAll(filepath.Join(root, "etc/apparmor.d"), 0o755))
	must(os.WriteFile(filepath.Join(root, restrictSysctl), []byte("1\n"), 0o644))
	return AppArmorEnv{
		GOOS: "linux", Root: root, EUID: euid,
		LookPath: func(n string) (string, error) {
			if n == "bwrap" {
				return "/usr/bin/bwrap", nil
			}
			return "", errors.New("not found")
		},
		AgyPath: "/home/u/.local/bin/agy",
		Lstat: func(string) (AppArmorPathInfo, error) {
			return AppArmorPathInfo{UID: 0, Mode: 0o755}, nil
		},
		Run: func(name string, args ...string) ([]byte, error) {
			f.calls = append(f.calls, name+" "+strings.Join(args, " "))
			ok := f.bwrapOK
			if name == "apparmor_parser" {
				ok = f.parseOK
			}
			if ok {
				return nil, nil
			}
			return []byte("bwrap: setting up uid map: Permission denied"), errors.New("exit 1")
		},
	}
}

func TestAppArmorCheck_PreviewChangesNothing(t *testing.T) {
	f := &fakeAA{}
	e := f.env(t, 1000)
	st := AppArmorCheck(e)
	if !st.Applicable || st.Installed || !strings.HasPrefix(st.BwrapStarts, "no:") {
		t.Fatalf("preview on a restricted host: %+v", st)
	}
	if !strings.Contains(st.Profile, "profile peerrobots-bwrap /usr/bin/bwrap flags=(unconfined)") ||
		!strings.Contains(st.Profile, "profile peerrobots-agy /home/u/.local/bin/agy flags=(unconfined)") || strings.Count(st.Profile, "userns,") != 2 {
		t.Fatalf("profile text:\n%s", st.Profile)
	}
	if _, err := os.Stat(st.ProfilePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("preview wrote %s", st.ProfilePath)
	}
}

func TestAppArmorApply_NeedsRootThenWritesAndLoads(t *testing.T) {
	f := &fakeAA{parseOK: true}
	if _, err := AppArmorApply(f.env(t, 1000)); !errors.Is(err, ErrNeedsRoot) {
		t.Fatalf("non-root apply: %v", err)
	}
	e := f.env(t, 0)
	st, err := AppArmorApply(e)
	if err != nil || !st.Installed || !st.Current {
		t.Fatalf("apply: %v %+v", err, st)
	}
	if last := f.calls[len(f.calls)-1]; last != "apparmor_parser -r "+st.ProfilePath {
		t.Fatalf("last call %q", last)
	}
	if st, err = AppArmorRemove(e); err != nil || st.Installed {
		t.Fatalf("remove: %v %+v", err, st)
	}
	if _, err := os.Stat(st.ProfilePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("remove left the file")
	}
}

func TestAppArmorApply_RefusesUserWritableAgyPath(t *testing.T) {
	f := &fakeAA{parseOK: true}
	e := f.env(t, 0)
	e.AgyPath = "/home/u/.local/bin/agy"
	offender := "/home/u"
	e.Lstat = func(path string) (AppArmorPathInfo, error) {
		info := AppArmorPathInfo{UID: 0, Mode: 0o755}
		if path == offender {
			info.UID = 1000
		}
		return info, nil
	}
	preview := AppArmorCheck(e)
	_, err := AppArmorApply(e)
	if err == nil || !strings.Contains(err.Error(), offender) {
		t.Fatalf("apply against a user-writable path must name and refuse %s: %v", offender, err)
	}
	if !strings.Contains(strings.Join(preview.Notes, "\n"), "warning: "+err.Error()) {
		t.Fatalf("preview did not print the apply refusal as a warning: notes=%q error=%v", preview.Notes, err)
	}
	if strings.Contains(strings.Join(f.calls, "\n"), "apparmor_parser") {
		t.Fatalf("refused path reached apparmor_parser: %v", f.calls)
	}
}

func TestAppArmorApply_RefusesSymlinkInAgyPath(t *testing.T) {
	f := &fakeAA{parseOK: true}
	e := f.env(t, 0)
	e.AgyPath = "/usr/local/libexec/peerrobots/agy"
	link := "/usr/local/libexec"
	e.Lstat = func(path string) (AppArmorPathInfo, error) {
		info := AppArmorPathInfo{UID: 0, Mode: 0o755}
		if path == link {
			info.Mode |= os.ModeSymlink
		}
		return info, nil
	}
	if _, err := AppArmorApply(e); err == nil || !strings.Contains(err.Error(), link) {
		t.Fatalf("apply through a symlink must name and refuse %s: %v", link, err)
	}
}

func TestAppArmorApply_RefusesWritableAgyPath(t *testing.T) {
	f := &fakeAA{parseOK: true}
	e := f.env(t, 0)
	e.AgyPath = "/usr/local/libexec/peerrobots/agy"
	offender := "/usr/local/libexec/peerrobots"
	e.Lstat = func(path string) (AppArmorPathInfo, error) {
		info := AppArmorPathInfo{UID: 0, Mode: 0o755}
		if path == offender {
			info.Mode = 0o775
		}
		return info, nil
	}
	if _, err := AppArmorApply(e); err == nil || !strings.Contains(err.Error(), offender) || !strings.Contains(err.Error(), "mode 0775") {
		t.Fatalf("apply must name and refuse writable path %s: %v", offender, err)
	}
}

func TestAppArmorApply_RefusesUnsafeBwrapPath(t *testing.T) {
	f := &fakeAA{parseOK: true}
	e := f.env(t, 0)
	e.AgyPath = "/usr/local/libexec/peerrobots/agy"
	offender := "/home/u"
	e.LookPath = func(name string) (string, error) {
		if name == "bwrap" {
			return "/home/u/bin/bwrap", nil
		}
		return "", os.ErrNotExist
	}
	e.Lstat = func(path string) (AppArmorPathInfo, error) {
		info := AppArmorPathInfo{UID: 0, Mode: 0o755}
		if path == offender {
			info.UID = 1000
		}
		return info, nil
	}
	if _, err := AppArmorApply(e); err == nil || !strings.Contains(err.Error(), "bwrap") || !strings.Contains(err.Error(), offender) {
		t.Fatalf("apply must name and refuse unsafe bwrap path %s: %v", offender, err)
	}
	if strings.Contains(strings.Join(f.calls, "\n"), "bwrap") {
		t.Fatalf("preview executed refused bwrap: %v", f.calls)
	}
}

func TestAppArmorApply_RefusesNonRegularTarget(t *testing.T) {
	f := &fakeAA{parseOK: true}
	e := f.env(t, 0)
	e.AgyPath = "/usr/local/libexec/peerrobots/agy"
	e.Lstat = func(path string) (AppArmorPathInfo, error) {
		mode := os.FileMode(0o755)
		if path == e.AgyPath {
			mode |= os.ModeDir
		}
		return AppArmorPathInfo{UID: 0, Mode: mode}, nil
	}
	if _, err := AppArmorApply(e); err == nil || !strings.Contains(err.Error(), e.AgyPath) || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("apply must refuse a non-regular target: %v", err)
	}
}

func TestAppArmorApply_RefusesMalformedOrUninspectableAgyPath(t *testing.T) {
	tests := []struct {
		name  string
		path  string
		lstat func(string) (AppArmorPathInfo, error)
		want  string
	}{
		{name: "relative", path: "agy", want: "not absolute"},
		{name: "trailing slash", path: "/x/agy/", want: "not a clean path"},
		{name: "dot dot", path: "/x/../agy", want: "not a clean path"},
		{
			name: "world writable", path: "/x/agy", want: "mode 0757",
			lstat: func(string) (AppArmorPathInfo, error) {
				return AppArmorPathInfo{UID: 0, Mode: 0o757}, nil
			},
		},
		{
			name: "lstat error", path: "/x/agy", want: `lstat "/x/agy": permission denied`,
			lstat: func(string) (AppArmorPathInfo, error) {
				return AppArmorPathInfo{}, errors.New("permission denied")
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakeAA{parseOK: true}
			e := f.env(t, 0)
			e.AgyPath = tt.path
			e.LookPath = func(string) (string, error) { return "", os.ErrNotExist }
			if tt.lstat != nil {
				e.Lstat = tt.lstat
			}
			if _, err := AppArmorApply(e); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("apply error = %v, want it to contain %q", err, tt.want)
			}
			if strings.Contains(strings.Join(f.calls, "\n"), "apparmor_parser") {
				t.Fatalf("refused path reached apparmor_parser: %v", f.calls)
			}
		})
	}
}

func TestAppArmorApply_AcceptsRootOwnedReadOnlyChain(t *testing.T) {
	f := &fakeAA{parseOK: true}
	e := f.env(t, 0)
	e.AgyPath = "/usr/local/libexec/peerrobots/agy"
	e.LookPath = func(string) (string, error) { return "", os.ErrNotExist }
	var inspected []string
	e.Lstat = func(path string) (AppArmorPathInfo, error) {
		inspected = append(inspected, path)
		return AppArmorPathInfo{UID: 0, Mode: 0o755}, nil
	}
	st, err := AppArmorApply(e)
	if err != nil || !st.Installed {
		t.Fatalf("root-owned 0755 chain: %v %+v", err, st)
	}
	want := []string{
		"/usr/local/libexec/peerrobots/agy",
		"/usr/local/libexec/peerrobots",
		"/usr/local/libexec",
		"/usr/local",
		"/usr",
		"/",
	}
	if strings.Join(inspected, "\n") != strings.Join(want, "\n") {
		t.Fatalf("inspected paths:\n%s\nwant:\n%s", strings.Join(inspected, "\n"), strings.Join(want, "\n"))
	}
}

func TestAppArmorApply_ParserFailureLeavesNoFile(t *testing.T) {
	f := &fakeAA{}
	st, err := AppArmorApply(f.env(t, 0))
	if err == nil {
		t.Fatal("want an error when apparmor_parser fails")
	}
	if _, serr := os.Stat(st.ProfilePath); !errors.Is(serr, os.ErrNotExist) {
		t.Fatal("a profile the kernel rejected must not stay on disk")
	}
}

func TestAppArmorRemove_LeavesForeignFileAlone(t *testing.T) {
	f := &fakeAA{parseOK: true}
	e := f.env(t, 0)
	p := filepath.Join(e.Root, appArmorDir, AppArmorProfileName)
	if err := os.WriteFile(p, []byte("profile someone-else {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := AppArmorRemove(e); err == nil {
		t.Fatal("must refuse to remove a profile it did not write")
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatal("foreign profile was removed")
	}
}

func TestAppArmorProfile_RejectsUnquotablePath(t *testing.T) {
	if _, err := AppArmorProfile("/opt/my bwrap", ""); err == nil {
		t.Fatal("a path with a space must be refused")
	}
	if _, err := AppArmorProfile("", ""); err == nil {
		t.Fatal("nothing to grant must be an error")
	}
	if p, err := AppArmorProfile("", "/a/agy"); err != nil || strings.Contains(p, "peerrobots-bwrap ") {
		t.Fatalf("agy-only host: %v\n%s", err, p)
	}
	if _, err := AppArmorProfile("/usr/bin/bwrap", "/opt/my agy"); err == nil {
		t.Fatal("a path with a space must be refused")
	}
}

func TestAppArmorApply_AgyIsOptionalButNeverDroppedSilently(t *testing.T) {
	f := &fakeAA{parseOK: true}
	e := f.env(t, 0)
	withAgy := e.AgyPath
	e.AgyPath = ""
	st, err := AppArmorApply(e)
	if err != nil || strings.Contains(st.Profile, "peerrobots-agy") || !strings.Contains(st.Profile, "peerrobots-bwrap") {
		t.Fatalf("Codex-only apply: %v\n%s", err, st.Profile)
	}
	e.AgyPath = withAgy
	if _, err := AppArmorApply(e); err != nil {
		t.Fatal(err)
	}
	e.AgyPath = ""
	if _, err := AppArmorApply(e); err == nil || !strings.Contains(err.Error(), "--agy") {
		t.Fatalf("an apply that would drop agy from the installed profile must refuse: %v", err)
	}
}

func TestAppArmorApply_UserOwnedAgyOnPathIsLeftOutButAChosenOneRefuses(t *testing.T) {
	f := &fakeAA{parseOK: true}
	e := f.env(t, 0)
	e.AgyPath = ""
	const mine = "/home/u/.local/bin/agy"
	look, lstat := e.LookPath, e.Lstat
	e.LookPath = func(name string) (string, error) {
		if name == "agy" {
			return mine, nil
		}
		return look(name)
	}
	e.Lstat = func(p string) (AppArmorPathInfo, error) {
		if p == mine {
			return AppArmorPathInfo{UID: 1000, Mode: 0o755}, nil
		}
		return lstat(p)
	}
	st, err := AppArmorApply(e)
	if err != nil || strings.Contains(st.Profile, mine) || !strings.Contains(strings.Join(st.Notes, "\n"), "owned by uid 1000") {
		t.Fatalf("err %v notes %q\n%s", err, st.Notes, st.Profile)
	}
	e.AgyPath = mine
	if _, err := AppArmorApply(e); err == nil || !strings.Contains(err.Error(), "owned by uid 1000") {
		t.Fatalf("a chosen user-owned agy must refuse: %v", err)
	}
}

func TestSandboxBlocked(t *testing.T) {
	for _, tc := range []struct {
		name, sysctl string
		bwrap, runs  bool
		want         bool
		fix          string
	}{
		{"restricted", "1", true, false, true, "/p/peer-setup ubuntu"},
		{"restricted without bwrap", "1", false, false, true, "/p/peer-setup ubuntu"},
		{"profile loaded", "1", true, true, false, ""},
		{"not restricted", "0", true, false, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeAA{}
			e := f.env(t, 1000)
			if err := os.WriteFile(filepath.Join(e.Root, restrictSysctl), []byte(tc.sysctl+"\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			e.LookPath = func(name string) (string, error) {
				if name == "bwrap" && tc.bwrap {
					return "/usr/bin/bwrap", nil
				}
				return "", os.ErrNotExist
			}
			e.Run = func(string, ...string) ([]byte, error) {
				if tc.runs {
					return nil, nil
				}
				return []byte("bwrap: setting up uid map: Permission denied"), os.ErrPermission
			}
			if got, fix := SandboxBlocked(e, "/p/peer-setup"); got != tc.want || fix != tc.fix {
				t.Fatalf("got %v %q", got, fix)
			}
		})
	}
}

func TestAppArmorProfile_CarriesTheEntriesTheGeminiDriverLooksFor(t *testing.T) {
	prof, err := AppArmorProfile("/usr/bin/bwrap", "/usr/local/libexec/peerrobots/agy")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"Installed by peer-setup apparmor",
		gemini.AppArmorGrantEntry("peerrobots-bwrap", "/usr/bin/bwrap"),
		gemini.AppArmorGrantEntry("peerrobots-agy", "/usr/local/libexec/peerrobots/agy"),
	} {
		if !strings.Contains(prof, want) {
			t.Errorf("profile lacks %q, so the driver would never see the grant:\n%s", want, prof)
		}
	}
}

func TestAgyUncoveredNamesTheCopyPeerRuns(t *testing.T) {
	e := (&fakeAA{}).env(t, 1000)
	write := func(rel, body string) {
		t.Helper()
		p := filepath.Join(e.Root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(restrictSysctl, "1\n")
	prof, err := AppArmorProfile("/usr/bin/bwrap", agyRootCopy)
	if err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(appArmorDir, AppArmorProfileName), prof)
	if got, _ := AgyUncovered(e, agyRootCopy, "/p/peer-setup"); got {
		t.Error("the covered copy was reported as uncovered")
	}
	got, fix := AgyUncovered(e, "/home/u/.local/bin/agy", "/p/peer-setup")
	if !got || fix != "/p/peer-setup ubuntu" {
		t.Errorf("an uncovered agy: %v %q", got, fix)
	}
	write(restrictSysctl, "0\n")
	if got, _ := AgyUncovered(e, "/home/u/.local/bin/agy", "/p/peer-setup"); got {
		t.Error("reported on a host that does not restrict user namespaces")
	}
}

func TestPrintedCommandsQuoteWhatAShellWouldInterpret(t *testing.T) {
	for in, want := range map[string]string{
		"/usr/local/bin/peer-setup": "/usr/local/bin/peer-setup",
		"/a b/$(touch x)/peer":      `'/a b/$(touch x)/peer'`,
		"/it's":                     `'/it'\''s'`,
	} {
		if got := ShellArg(in); got != want {
			t.Errorf("ShellArg(%q) = %s, want %s", in, got, want)
		}
	}
}
