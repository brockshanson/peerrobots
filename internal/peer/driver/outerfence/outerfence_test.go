package outerfence

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const geminiOuterProfileGoldenSHA256 = "17d5cba58ada09a73aedb64395a5b655509394394fed112339398118b1ed5b99"

func TestDarwinProfileRenderingMatchesGeminiGolden(t *testing.T) {
	path, err := MaterializeDarwinProfile(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if got := DarwinProfileSHA256(); got != geminiOuterProfileGoldenSHA256 {
		t.Fatalf("embedded profile SHA-256 = %s, want pre-extraction golden %s", got, geminiOuterProfileGoldenSHA256)
	}
	if same, err := DarwinProfileMatches(path); err != nil || !same {
		t.Fatalf("materialized profile match = %t, %v; want true, nil", same, err)
	}
	if got, want := filepath.Base(path), "gemini_outer_fs.sb"; got != want {
		t.Fatalf("materialized profile basename = %q, want %q", got, want)
	}
	want := []string{
		"-f", path,
		"-D", "WORKTREE=/worktree",
		"-D", "HOME_DIR=/scoped-home",
		"-D", "TMPDIR_REAL=/private/tmp/peer",
		"/usr/local/bin/copilot",
	}
	if got := DarwinWrapperArgv(path, "/worktree", "/scoped-home", "/private/tmp/peer", "/usr/local/bin/copilot"); !reflect.DeepEqual(got, want) {
		t.Fatalf("DarwinWrapperArgv() = %#v, want %#v", got, want)
	}
}

func TestLinuxBwrapArgvMatchesGeminiGolden(t *testing.T) {
	masks := []string{"/var/run/docker.sock", "/run/user/501/podman.sock"}
	want := []string{
		"--dev-bind", "/", "/", "--unshare-pid", "--proc", "/proc", "--die-with-parent",
		"--ro-bind", "/dev/null", "/var/run/docker.sock",
		"--ro-bind", "/dev/null", "/run/user/501/podman.sock",
		"--", "/usr/local/bin/copilot",
	}
	if got := LinuxBwrapArgv(masks, nil, "/usr/local/bin/copilot"); !reflect.DeepEqual(got, want) {
		t.Fatalf("LinuxBwrapArgv() = %#v, want %#v", got, want)
	}
}

func TestScopedHomeSweepsDeadOwnerButPreservesLiveOwner(t *testing.T) {
	dir := t.TempDir()
	makeHome := func(name, pid string) string {
		root := filepath.Join(dir, "peer-test-home-"+name)
		if err := os.Mkdir(root, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, ownerPIDFile), []byte(pid), 0o600); err != nil {
			t.Fatal(err)
		}
		return root
	}
	dead, live := makeHome("dead", "41"), makeHome("live", "42")
	SweepStaleHomes(dir, "peer-test-home-", func(pid int) bool { return pid == 42 })
	if _, err := os.Stat(dead); !os.IsNotExist(err) {
		t.Fatalf("dead scoped HOME survives sweep: %v", err)
	}
	if _, err := os.Stat(live); err != nil {
		t.Fatalf("live scoped HOME removed by sweep: %v", err)
	}
}

func TestLinuxWriteFenceArgvMasksAfterWritableBinds(t *testing.T) {
	got := strings.Join(LinuxWriteFenceArgv([]string{"/w"}, []string{"/w/.git"}, []string{"/run/user/1000/bus"}, "prog"), " ")
	want := "--bind /w /w --ro-bind /w/.git /w/.git --ro-bind /dev/null /run/user/1000/bus -- prog"
	if !strings.HasSuffix(got, want) {
		t.Fatalf("argv = %q, want suffix %q (a mask must follow the binds or a writable bind could re-expose it)", got, want)
	}
}

func TestLinuxBwrapArgvWSLInteropGuardsOnlyAppearOnWSL(t *testing.T) {
	oldPathExists := WSLGuardPathExists
	t.Cleanup(func() { WSLGuardPathExists = oldPathExists })
	for _, tc := range []struct {
		name         string
		wsl          bool
		runWSLExists bool
	}{
		{"ordinary Linux", false, true},
		{"WSL mountpoint exists", true, true},
		{"WSL kernel container without mountpoint", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			WSLGuardPathExists = func(path string) bool { return path == "/run/WSL" && tc.runWSLExists }
			args := LinuxWriteFenceArgvWithWSL([]string{"/w"}, nil, nil, "/bin/seat", tc.wsl)
			got := strings.Join(args, " ")
			hasRunMask := strings.Contains(got, "--tmpfs /run/WSL")
			if want := tc.wsl && tc.runWSLExists; hasRunMask != want {
				t.Fatalf("WSL=%t mountpoint=%t argv=%q; /run/WSL=%t", tc.wsl, tc.runWSLExists, got, hasRunMask)
			}
			if strings.Contains(got, "--ro-bind /dev/null /init") {
				t.Fatalf("argv retains ineffective /init bind: %q", got)
			}
			if hasRunMask && !(strings.Index(got, "--bind /w /w") < strings.Index(got, "--tmpfs /run/WSL")) {
				t.Fatalf("WSL guards precede writable binds and can be re-exposed: %q", got)
			}
		})
	}
}

func TestSessionBusCandidatesParsesBusAddress(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/tmp/fb-bus,guid=x;unix:abstract=/y")
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/fb")
	if got := SessionBusCandidates(); !slices.Contains(got, "/tmp/fb-bus") {
		t.Fatalf("candidates %q miss the bus address path", got)
	}
	for _, c := range SessionBusCandidates() {
		if strings.Contains(c, "/-1") || strings.Contains(c, `\`) {
			t.Fatalf("candidate %q is not a Linux path", c)
		}
	}
}

func TestLinuxViewArgvOpensTheResolverFileALinkNames(t *testing.T) {
	was := resolvConf
	t.Cleanup(func() { resolvConf = was })
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "real")
	resolvConf = filepath.Join(dir, "resolv.conf")
	if err := errors.Join(os.WriteFile(file, nil, 0o600), os.Symlink(file, resolvConf)); err != nil {
		t.Skip(err)
	}
	if got := strings.Join(LinuxViewArgv(LinuxView{}, "/opt/agy"), " "); !strings.Contains(got, "--ro-bind "+file+" "+file) {
		t.Errorf("got %q", got)
	}
}

func TestLinuxViewArgvMountsWritableBeforeWhatStaysClosed(t *testing.T) {
	got := LinuxViewArgv(LinuxView{
		ReadOnly: []string{"/tools"}, Writable: []string{"/job"}, Pinned: []string{"/job/.git"},
		Masked:    []string{"/job/.agents/hooks.json"},
		MovedRoot: "/usr/src", Moved: []MovedPath{{From: "/repo/.git", To: "/usr/src/git"}},
	}, "/opt/agy")
	if !slices.Equal(got[:2], []string{"--tmpfs", "/"}) || slices.Contains(got, "--dev-bind") {
		t.Fatalf("the root is not empty: %q", got)
	}
	tail := []string{
		"--ro-bind", "/tools", "/tools", "--bind", "/job", "/job",
		"--ro-bind", "/dev/null", "/job/.agents/hooks.json", "--ro-bind", "/job/.git", "/job/.git", "--ro-bind", "/opt/agy", "/opt/agy",
		"--tmpfs", "/usr/src", "--ro-bind", "/repo/.git", "/usr/src/git", "--remount-ro", "/usr/src", "--remount-ro", "/", "--", "/opt/agy",
	}
	if len(got) < len(tail) || !slices.Equal(got[len(got)-len(tail):], tail) {
		t.Errorf("got %q\nwant it to end with %q", got, tail)
	}
}

func TestMaskedFilesCannotBeReadOrWritten(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file, dir := root+"/hooks.json", root+"/plugins"
	for _, p := range []string{file, dir + "/hooks.json"} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p, []byte("MADE-UP"), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	mounts := MaskMounts([]string{file, dir})
	if want := []string{"--ro-bind", "/dev/null", file, "--tmpfs", dir, "--remount-ro", dir}; !slices.Equal(mounts, want) {
		t.Fatalf("got %q, want %q", mounts, want)
	}
	bwrap, err := exec.LookPath("bwrap")
	if err != nil || exec.Command(bwrap, LinuxBwrapArgv(nil, nil, "/bin/true")...).Run() != nil {
		t.Skip("bubblewrap cannot start here")
	}
	argv := LinuxBwrapArgv(nil, nil, "/bin/sh")
	end := slices.Index(argv, "--")
	argv = append(slices.Insert(argv, end, mounts...), "-c", `cat "$0" "$1"/*; echo changed > "$0"; echo changed > "$1/hooks.json"; rm -rf "$0" "$1"; true`, file, dir)
	if out, err := exec.Command(bwrap, argv...).Output(); err != nil || strings.Contains(string(out), "MADE-UP") {
		t.Errorf("a masked file was read: %q %v", out, err)
	}
	for _, p := range []string{file, dir + "/hooks.json"} {
		if got, err := os.ReadFile(p); err != nil || string(got) != "MADE-UP" {
			t.Errorf("%s changed: %q %v", p, got, err)
		}
	}
}

func TestHiddenMountsEmptyWhatASystemFolderHolds(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	was := linuxSystem
	t.Cleanup(func() { linuxSystem = was })
	linuxSystem = append(slices.Clone(was), root+"/usr")
	file, dir, tool, other := root+"/usr/etc/npmrc", root+"/usr/keys", root+"/tool/npmrc", root+"/elsewhere/npmrc"
	for _, p := range []string{file, dir + "/id", tool, other} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(p), 0o700), os.WriteFile(p, []byte("MADE-UP"), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	mounts := HiddenMounts([]string{file, dir, tool, other, root + "/usr/missing"}, root+"/tool")
	if want := []string{"--ro-bind", "/dev/null", file, "--tmpfs", dir, "--ro-bind", "/dev/null", tool}; !slices.Equal(mounts, want) {
		t.Fatalf("got %q, want %q", mounts, want)
	}
	bwrap, err := NestingBwrap()
	if err != nil || exec.Command(bwrap, LinuxBwrapArgv(nil, nil, "/bin/true")...).Run() != nil {
		t.Skip("bubblewrap cannot start here")
	}
	inner := append(LinuxBwrapArgv(nil, nil, bwrap), "--ro-bind", "/", "/", "--", "/bin/true")
	out, err := exec.Command(bwrap, inner...).CombinedOutput()
	if refused := NestedBlocked(bwrap, "Gemini"); (refused != nil) != (err != nil) {
		t.Fatalf("peer says %v, but a sandbox inside bubblewrap gave %v: %s", refused, err, out)
	}
	if err != nil {
		t.Skipf("no sandbox starts inside bubblewrap here: %s", out)
	}
	for _, hide := range []bool{false, true} {
		argv := LinuxBwrapArgv(nil, nil, bwrap)
		if hide {
			argv = slices.Insert(argv, slices.Index(argv, "--"), mounts...)
		}
		argv = append(argv, "--ro-bind", "/", "/", "--", "/bin/sh", "-c", "cat "+file+" "+dir+"/id "+tool)
		out, _ := exec.Command(bwrap, argv...).CombinedOutput()
		if n := strings.Count(string(out), "MADE-UP"); (n == 0) != hide || !hide && n != 3 {
			t.Errorf("hide=%v: a sandbox inside read %d files: %s", hide, n, out)
		}
	}
}
