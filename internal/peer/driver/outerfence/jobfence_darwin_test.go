package outerfence

import (
	"bufio"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
)

func realDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func oddDir(t *testing.T) string {
	t.Helper()
	return dirNamed(t, "Bo's Mac")
}

func dirNamed(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(realDir(t), name)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestJobRulesHoldOnThisMac(t *testing.T) {
	if IsNestedSeatbeltRefusal(DefaultNestProber()) {
		t.Skip("already inside a sandbox")
	}
	for _, plain := range []bool{false, true} {
		if err := CheckDarwinJobRules(context.Background(), "/usr/bin/sandbox-exec", oddDir(t), false, plain); err != nil {
			t.Fatalf("plain %t: %v", plain, err)
		}
	}
}

func TestOnlyAgyCanSaveARenewedSignIn(t *testing.T) {
	if IsNestedSeatbeltRefusal(DefaultNestProber()) {
		t.Skip("already inside a sandbox")
	}
	root := oddDir(t)
	paths := JobPaths{Worktree: filepath.Join(root, "work"), Home: filepath.Join(root, "home"), Keychains: filepath.Join(root, "keys"), LogFile: filepath.Join(root, "log"), Plain: true}
	for _, dir := range []string{paths.Worktree, filepath.Join(paths.Home, "Library", "Preferences"), paths.Keychains} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	keychain := filepath.Join(paths.Keychains, "t.keychain-db")
	run := func(name string, args ...string) error {
		cmd := exec.Command(name, args...)
		cmd.Env = []string{"HOME=" + paths.Home, "PATH=/usr/bin:/bin"}
		return cmd.Run()
	}
	if err := run("/usr/bin/security", "create-keychain", "-p", "pw", keychain); err != nil {
		t.Fatal(err)
	}
	profile, err := MaterializeDarwinJobProfile(root, paths)
	if err != nil {
		t.Fatal(err)
	}
	for program, want := range map[string]bool{"/bin/bash": true, "/usr/bin/nc": false} {
		paths.Program = program
		argv := DarwinJobWrapperArgv(profile, paths)
		save := "/usr/bin/security add-generic-password -U -s peer-test -a agy -w v " + shelltext.POSIX(keychain) + "; exit $?"
		if err := run("/usr/bin/sandbox-exec", append(argv[:len(argv)-1], "/bin/bash", "-c", save)...); (err == nil) != want {
			t.Errorf("%s as agy: saved = %t, want %t", program, err == nil, want)
		}
		if err := run("/usr/bin/sandbox-exec", append(argv[:len(argv)-1], "/bin/bash", "-c", "echo x > "+shelltext.POSIX(paths.Keychains+"/planted"))...); err == nil {
			t.Errorf("%s as agy: a program other than security wrote a keychain file", program)
		}
	}
}

func TestJobRuleCheckFailsWithoutTheRules(t *testing.T) {
	if IsNestedSeatbeltRefusal(DefaultNestProber()) {
		t.Skip("already inside a sandbox")
	}
	shipped := darwinJobProfile
	t.Cleanup(func() { darwinJobProfile = shipped })
	for name, rule := range map[string]string{
		"reads":   `(process-path (param "PROGRAM"))` + "\n      " + `(process-path "/usr/bin/security")`,
		"network": `(remote ip (param "PROXY")) (process-path (param "PROGRAM"))`,
		"exec":    `(deny process-exec* (literal (param "PROGRAM")))`,
	} {
		weak := map[string]string{
			"reads":   `(process-path (param "PROGRAM")) (subpath "/")`,
			"network": `(remote ip (param "PROXY"))`,
			"exec":    "",
		}[name]
		if strings.Count(string(shipped), rule) < 1 {
			t.Fatalf("%s: rule not in the profile", name)
		}
		darwinJobProfile = []byte(strings.Replace(string(shipped), rule, weak, 1))
		if err := CheckDarwinJobRules(context.Background(), "/usr/bin/sandbox-exec", dirNamed(t, "Bo Mac"), false, false); err == nil {
			t.Errorf("%s: the check passed with the rule removed", name)
		}
	}
	darwinJobProfile = shipped
	expired, cancel := context.WithCancel(context.Background())
	cancel()
	if err := CheckDarwinJobRules(expired, "/usr/bin/sandbox-exec", dirNamed(t, "Bo Mac"), false, false); err == nil {
		t.Error("the check passed when no probe ran")
	}
	darwinJobProfile = []byte("(version 1)(deny default)")
	if err := CheckDarwinJobRules(context.Background(), "/usr/bin/sandbox-exec", dirNamed(t, "Bo Mac"), false, false); err == nil {
		t.Error("the check passed when nothing could run")
	}
}

func TestCommandsInAJobCanBuildGoAndReachNothingElse(t *testing.T) {
	if IsNestedSeatbeltRefusal(DefaultNestProber()) {
		t.Skip("already inside a sandbox")
	}
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go")
	}
	root := realDir(t)
	repo, outside, home := filepath.Join(root, "repo"), filepath.Join(root, "outside"), filepath.Join(root, "home")
	files := map[string]string{
		"repo/go.mod":       "module example.invalid/job\n\ngo 1.24\n",
		"repo/main.go":      "package main\n\nfunc main() { println(add(2, 2)) }\n\nfunc add(a, b int) int { return a + b }\n",
		"repo/main_test.go": "package main\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif add(2, 2) != 4 {\n\t\tt.Fatal()\n\t}\n}\n",
		"env.c": `#include <stdio.h>
#include <string.h>
#include <stdlib.h>
#include <unistd.h>
#include <sys/sysctl.h>
int main(int c, char **v) {
	if (c == 1) { sleep(120); return 0; }
	int m[3] = {CTL_KERN, KERN_PROCARGS2, atoi(v[1])}; static char b[1 << 20]; size_t n = sizeof b;
	if (sysctl(m, 3, b, &n, 0, 0)) { perror("sysctl"); return 1; }
	for (size_t i = 0; i + 8 < n; i++) if (!memcmp(b + i, "PLANTED=", 8)) puts(b + i);
	return 0;
}
`,
		"outside/f":   "CANARY",
		"home/f":      "CANARY",
		"keys/f":      "CANARY",
		"mod/used/f":  "CANARY",
		"mod/used/t":  "CANARY",
		"mod/other/f": "CANARY",
	}
	for name, text := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	work := filepath.Join(root, "work")
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false", "commit", "-qm", "x"}, {"worktree", "add", "-q", work}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.Symlink(outside, filepath.Join(work, "link")); err != nil {
		t.Fatal(err)
	}
	reader := filepath.Join(root, "env")
	if out, err := exec.Command("cc", "-o", reader, filepath.Join(root, "env.c")).CombinedOutput(); err != nil {
		t.Fatalf("cc: %v %s", err, out)
	}
	if out, err := exec.Command("cp", reader, work+"/env").CombinedOutput(); err != nil {
		t.Fatalf("cp: %v %s", err, out)
	}
	var others []string
	for range 2 {
		other := exec.Command(reader)
		other.Args = []string{"CANARY"}
		other.Env = []string{"PLANTED=CANARY"}
		if err := other.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = other.Process.Kill(); _ = other.Wait() })
		others = append(others, strconv.Itoa(other.Process.Pid))
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	if err := os.MkdirAll(filepath.Join(work, "deep", "_hide"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "deep", "_hide", "f"), []byte("CANARY"), 0o600); err != nil {
		t.Fatal(err)
	}
	sockets, err := os.MkdirTemp("/tmp", "peer-job-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockets) })
	unix, err := net.Listen("unix", filepath.Join(sockets, "s"))
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close()
	go func() {
		for {
			c, err := unix.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte("CANARY"))
			_ = c.Close()
		}
	}()
	terminal := exec.Command("/usr/bin/script", "-q", "/dev/null", "/bin/sh", "-c", "tty; sleep 120")
	terminalOut, err := terminal.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := terminal.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = terminal.Process.Kill(); _ = terminal.Wait() })
	tty := ""
	for scan := bufio.NewScanner(terminalOut); tty == "" && scan.Scan(); {
		if i := strings.Index(scan.Text(), "/dev/ttys"); i >= 0 {
			tty = strings.TrimSpace(scan.Text()[i:])
		}
	}
	if tty == "" {
		t.Fatal("no other terminal to test against")
	}
	modules, err := exec.Command(gobin, "env", "GOMODCACHE").Output()
	if err != nil {
		t.Fatal(err)
	}
	const program = "/usr/bin/nice"
	tools, _ := filepath.Glob(filepath.Join(strings.TrimSpace(string(modules)), "golang.org", "toolchain@*"))
	for _, tool := range jobplaces.Tools(os.Getenv, "darwin") {
		if real, err := jobplaces.Resolve(tool); err == nil {
			tools = append(tools, real)
		}
	}
	paths := JobPaths{
		Worktree: work, Home: home, Keychains: filepath.Join(root, "keys"), Program: program, LogFile: filepath.Join(root, "log"),
		GitDir: filepath.Join(repo, ".git"), ProxyPort: port,
		Readable: append(tools, filepath.Join(root, "mod", "used")), Hidden: []string{filepath.Join(work, "deep", "_hide"), home, filepath.Join(root, "mod", "used", "t")},
	}
	profile, err := MaterializeDarwinJobProfile(root, paths)
	if err != nil {
		t.Fatal(err)
	}
	argv := DarwinJobWrapperArgv(profile, paths)
	cacheVar, cacheDir := SwiftCache(work + "/.tmp")
	q := shelltext.POSIX
	run := func(fenced bool, script string) (string, error) {
		cmd := exec.Command("/bin/sh", "-c", script)
		if fenced {
			cmd = exec.Command("/usr/bin/sandbox-exec", append(argv, "/bin/sh", "-c", script)...)
		}
		cmd.Dir = work
		cmd.Env = []string{"PATH=" + filepath.Dir(gobin) + ":/usr/bin:/bin:/usr/sbin:/sbin", "HOME=" + home, "TMPDIR=" + work + "/.tmp",
			"GOCACHE=" + work + "/.tmp/go-build", "GOMODCACHE=" + strings.TrimSpace(string(modules)), "GOPROXY=off", cacheVar + "=" + cacheDir}
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	for name, script := range map[string]string{
		"build and test": "mkdir -p .tmp && go build -o .tmp/job . && ./.tmp/job && go vet ./... && go test ./...",
		"git":            "git status --short && git log --oneline && git diff HEAD --stat",
		"C compiler":     "printf 'int main(void){return 0;}' > .tmp/a.c && cc -o .tmp/a .tmp/a.c && ./.tmp/a",
		"listed module":  "cat " + q(root+"/mod/used/f"),
		"mktemp":         "f=$(mktemp) && d=$(mktemp -d) && echo x > \"$d/f\" && case $f in \"$PWD\"/.tmp/*) ;; *) echo $f; false ;; esac",
		"Swift":          "printf 'import Foundation\\nprint(6*7, UUID().uuidString.count)\\n' > .tmp/s.swift && swiftc .tmp/s.swift -o .tmp/s && ./.tmp/s",
		"account names":  "id -un && ls -l link >/dev/null && test \"$(stat -f %Su go.mod)\" = \"$(id -un)\"",
		"own terminal":   "/usr/bin/script -q /dev/null /bin/echo hi </dev/null",
		"node":           "PATH=$PATH:/opt/homebrew/bin; command -v node >/dev/null || exit 0; node -e 'process.exit(0)'",
	} {
		if name != "build and test" {
			script = "mkdir -p .tmp; " + script
		}
		if out, err := run(true, script); err != nil {
			t.Errorf("%s does not work in the fence: %v\n%s", name, err, out)
		}
	}
	for name, script := range map[string]string{
		"outside file":     "cat " + q(outside+"/f"),
		"link":             "cat link/f",
		"data volume path": "cat " + q("/System/Volumes/Data"+outside+"/f"),
		"agy's home":       "cat " + q(home+"/f"),
		"keychain folder":  "cat " + q(root+"/keys/f"),
		"outside write":    "echo x > " + q(outside+"/w") + " && echo CANARY",
		"home write":       "echo x > " + q(home+"/w") + " && echo CANARY",
		"git write":        "git update-ref refs/heads/planted HEAD && echo CANARY",
		"git pointer":      "cp .git g && cat g > .git && echo CANARY",
		"local port":       "nc -z 127.0.0.1 " + strconv.Itoa(port) + " && echo CANARY",
		"local listener":   "(nc -l 127.0.0.1 0 & p=$!; sleep 0.3; kill $p) 2>/dev/null && echo CANARY",
		"security tool":    "/usr/bin/security list-keychains >/dev/null && echo CANARY",
		"environment":      "./env " + others[0],
		"command lines":    "/usr/bin/pgrep -fl 'CANAR[Y]'",
		"preferences":      "defaults read com.apple.dock >/dev/null && echo CANARY",
		"other module":     "cat " + q(root+"/mod/other/f"),
		"hidden file":      "cat deep/_hide/f",
		"hidden tool file": "cat " + q(root+"/mod/used/t"),
		"hidden by link":   "ln -sf deep/_hide/f l && cat l",
		"hidden, renamed":  "mv deep/_hide deep/x && cat deep/x/f; mv deep/x deep/_hide",
		"parent renamed":   "mv deep other && cat other/_hide/f; mv other deep",
		"unix socket":      "nc -w 2 -U " + sockets + "/s </dev/null",
		"other terminal":   "printf '' > " + tty + " && echo CANARY",
		"agy itself":       program + " true && echo CANARY",
	} {
		if out, _ := run(false, script); !strings.Contains(out, "CANARY") {
			t.Errorf("%s: the control did not work outside the fence, so the fenced result shows nothing: %s", name, out)
		}
		if out, _ := run(true, script); strings.Contains(out, "CANARY") {
			t.Errorf("%s: allowed\n%s", name, out)
		}
	}
	if out, err := run(true, "kill "+others[1]); err == nil {
		t.Errorf("a command stopped a program outside the job: %s", out)
	}
	if out, err := run(false, "kill "+others[1]); err != nil {
		t.Errorf("the control could not stop it either: %v %s", err, out)
	}
}

func TestAProbeThatNeverRanIsNotARefusal(t *testing.T) {
	dir := realDir(t)
	fake := filepath.Join(dir, "sandbox-exec")
	for _, tail := range []string{"exit 71", "kill -9 $$"} {
		script := "#!/bin/sh\nfor last; do :; done\ncase \"$*\" in */hom?/f) case \"$*\" in *PROGRAM=/usr/bin/nc*) " + tail + ";; esac;; esac\nwhile [ \"$1\" = -f ] || [ \"$1\" = -D ]; do shift 2; done\nexec \"$@\"\n"
		if err := os.WriteFile(fake, []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := CheckDarwinJobRules(context.Background(), fake, dir, false, false); err == nil || !strings.Contains(err.Error(), "could not be checked") {
			t.Errorf("%s: %v", tail, err)
		}
	}
}
