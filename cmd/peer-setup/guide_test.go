package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/setup"
)

type guideFixture struct {
	home, bin string
	have      map[string]string
	added     map[string]bool
	installs  int
	doctor    int
	refuse    bool
}

func newGuideFixture(t *testing.T, answers string, terminal, waiting bool, agents ...string) *guideFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the guide refuses native Windows; TestGuideRefusesNativeWindows covers that")
	}
	f := &guideFixture{home: isolate(t), have: map[string]string{}, added: map[string]bool{}}
	f.bin = filepath.Join(f.home, ".local", "bin")
	for _, name := range append([]string{"peer"}, agents...) {
		p := filepath.Join(f.bin, name)
		if name != "peer" {
			f.have[name] = p
		}
		if err := os.MkdirAll(f.bin, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	look := func(name string) (string, error) {
		if p := f.have[filepath.Base(name)]; p != "" {
			return p, nil
		}
		return "", os.ErrNotExist
	}
	base := newEnv()
	base.OS = "linux"
	base.LookPath = look
	base.Executable = func() (string, error) { return filepath.Join(f.bin, "peer-setup"), nil }
	base.Run = f.run
	base.AgyInspect = func(func(string) string, func(string) (string, error)) (string, string, string) { return "", "", "" }
	newEnv = func() setup.Env { return base }

	oldApp, oldAsk, oldPending, oldDoctor, oldIn := newAppArmorEnv, ubuntuCanAsk, guidePending, guideDoctor, ubuntuIn
	t.Cleanup(func() {
		newAppArmorEnv, ubuntuCanAsk, guidePending, guideDoctor, ubuntuIn = oldApp, oldAsk, oldPending, oldDoctor, oldIn
	})
	newAppArmorEnv = func() setup.AppArmorEnv {
		return setup.AppArmorEnv{GOOS: "darwin", Root: f.home, EUID: 1000, Getenv: func(string) string { return "" }, LookPath: look}
	}
	ubuntuCanAsk = func() bool { return terminal }
	guidePending = func() bool { return waiting }
	guideDoctor = func(peer string, _, _ io.Writer) error {
		f.doctor++
		if peer != filepath.Join(f.bin, "peer") {
			t.Errorf("doctor ran %s", peer)
		}
		return errors.New("exit status 8")
	}
	ubuntuIn = strings.NewReader(answers)
	return f
}

func (f *guideFixture) run(name string, args ...string) ([]byte, error) {
	host, line := filepath.Base(name), strings.Join(args, " ")
	switch {
	case line == "--version":
		return []byte(host + " 9.8.7\n"), nil
	case strings.HasPrefix(line, "plugin list"):
		if host == "codex" {
			if f.added[host] {
				return []byte(`{"installed":[{"pluginId":"peer@peerrobots","installed":true,"enabled":true}],"available":[]}`), nil
			}
			return []byte(`{"installed":[],"available":[]}`), nil
		}
		if f.added[host] {
			return []byte(`[{"id":"peer@peerrobots","enabled":true}]`), nil
		}
		return []byte(`[]`), nil
	case strings.HasPrefix(line, "plugin install"), strings.HasPrefix(line, "plugin add"):
		if f.refuse {
			return []byte("the app refused"), errors.New("exit status 1")
		}
		f.installs++
		f.added[host] = true
	}
	return nil, nil
}

func (f *guideFixture) receipts() string {
	var names []string
	for _, n := range []string{"claude", "codex", "setup"} {
		if _, err := os.Stat(filepath.Join(f.home, ".peerrobots", n+"-receipt.json")); err == nil {
			names = append(names, n)
		}
	}
	return strings.Join(names, " ")
}

func TestGuideAddsOnlyWhatGotAClearYes(t *testing.T) {
	for _, tc := range []struct{ name, answers, receipts string }{
		{"enter for both", "\n\n", ""},
		{"end of input", "", ""},
		{"unclear", "yep\nsure\n", ""},
		{"only Claude Code", "y\nn\n", "claude"},
		{"only Codex", "n\nYES\n", "codex"},
		{"both", "y\ny\n", "claude codex"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGuideFixture(t, tc.answers, true, false, "claude", "codex")
			code, out, stderr := capture(t)
			if code != exitOK || f.receipts() != tc.receipts || f.installs != len(strings.Fields(tc.receipts)) || f.doctor != 1 {
				t.Fatalf("exit %d, receipts %q, %d installs, doctor ran %d times\n%s%s", code, f.receipts(), f.installs, f.doctor, out, stderr)
			}
			if !strings.Contains(out, "$HOME/.local/bin") {
				t.Errorf("peer is not on PATH and the guide doesn't say so:\n%s", out)
			}
		})
	}
}

func TestGuideAsksNothingTheSecondTime(t *testing.T) {
	f := newGuideFixture(t, "y\ny\n", true, false, "claude", "codex")
	if code, out, stderr := capture(t, "guide"); code != exitOK || f.installs != 2 {
		t.Fatalf("exit %d, %d installs\n%s%s", code, f.installs, out, stderr)
	}
	ubuntuIn = strings.NewReader("y\ny\ny\n")
	code, out, _ := capture(t, "guide")
	if code != exitOK || f.installs != 2 || strings.Contains(out, "[y/N]") {
		t.Fatalf("exit %d, %d installs\n%s", code, f.installs, out)
	}
}

func TestGuideChangesNothingWithoutATerminal(t *testing.T) {
	f := newGuideFixture(t, "y\ny\n", false, false, "claude", "codex")
	code, out, _ := capture(t, "guide")
	if code != 1 || f.receipts() != "" || f.installs != 0 || f.doctor != 0 {
		t.Fatalf("exit %d, receipts %q, %d installs\n%s", code, f.receipts(), f.installs, out)
	}
	if !strings.Contains(out, "Claude Code can use peer") || !strings.Contains(out, "Nothing changed") {
		t.Errorf("the offers are not listed:\n%s", out)
	}
	if code, _, stderr := capture(t); code != exitUsage || !strings.Contains(stderr, "usage: peer-setup") {
		t.Errorf("peer-setup alone in a script: exit %d, %s", code, stderr)
	}
}

func TestGuideWithNothingToOfferSucceedsWithoutATerminal(t *testing.T) {
	newGuideFixture(t, "y\ny\n", true, false, "claude", "codex")
	capture(t, "guide")
	ubuntuCanAsk = func() bool { return false }
	if code, out, stderr := capture(t, "guide"); code != exitOK || !strings.Contains(guideUsage, "exits 1 if there is anything to offer") {
		t.Fatalf("exit %d\n%s%s", code, out, stderr)
	}
}

func TestInstallerOfferStopsWithoutAYes(t *testing.T) {
	for _, tc := range []struct {
		name, answers     string
		terminal, waiting bool
		asks              bool
	}{
		{"enter", "\n", true, false, true},
		{"the rest of a pasted block is waiting", "y\n", true, true, false},
		{"no terminal", "y\n", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newGuideFixture(t, tc.answers, tc.terminal, tc.waiting, "claude")
			code, out, _ := capture(t, "guide", "--after-install")
			if code != exitOK || f.installs != 0 || f.doctor != 0 || strings.Contains(out, "[y/N]") != tc.asks || !strings.Contains(out, "To set up peer later") {
				t.Fatalf("exit %d\n%s", code, out)
			}
		})
	}
	f := newGuideFixture(t, "y\ny\n", true, false, "claude")
	if code, out, _ := capture(t, "guide", "--after-install"); code != exitOK || f.installs != 1 {
		t.Fatalf("a yes did not start the guide: exit %d\n%s", code, out)
	}
}

func TestGuideReportsAPluginThatWasRefused(t *testing.T) {
	f := newGuideFixture(t, "y\ny\n", true, false, "claude")
	f.refuse = true
	code, out, stderr := capture(t, "guide")
	if code != 1 || strings.Contains(out, "Added.") || !strings.Contains(stderr, "the app refused") || f.doctor != 1 {
		t.Fatalf("exit %d, doctor ran %d times\n%s%s", code, f.doctor, out, stderr)
	}
}

func TestARefusedUpdateKeepsTheReceiptThatUninstallNeeds(t *testing.T) {
	f := newGuideFixture(t, "y\ny\n", true, false, "claude")
	if code, out, stderr := capture(t, "guide"); code != exitOK || f.installs != 1 {
		t.Fatalf("exit %d\n%s%s", code, out, stderr)
	}
	receipt := filepath.Join(f.home, ".peerrobots", "claude-receipt.json")
	before := readFile(t, receipt)
	plan := filepath.Join(f.home, "plan.json")
	f.refuse, f.added = true, map[string]bool{}
	for _, args := range [][]string{{"guide"}, {"plan", "--preset", "claude", "--out", plan}, {"apply", "--plan", plan, "--receipt", receipt}} {
		ubuntuIn = strings.NewReader("y\ny\n")
		code, out, stderr := capture(t, args...)
		if (code == exitOK) != (args[0] == "plan") || args[0] != "plan" && !strings.Contains(out+stderr, "the app refused") {
			t.Fatalf("%v: exit %d\n%s%s", args, code, out, stderr)
		}
		if args[0] == "apply" && !strings.Contains(out, "is unchanged") {
			t.Errorf("apply doesn't say that the receipt was kept:\n%s", out)
		}
		if readFile(t, receipt) != before {
			t.Errorf("%s replaced the receipt", args[0])
		}
	}
	if code, out, stderr := capture(t, "uninstall", "--receipt", receipt, "--apply"); code != exitOK {
		t.Errorf("uninstall: exit %d\n%s%s", code, out, stderr)
	}
}

func TestGuideNeedsAnAgent(t *testing.T) {
	f := newGuideFixture(t, "y\n", true, false)
	code, out, _ := capture(t, "guide")
	if code != 1 || f.doctor != 0 || !strings.Contains(out, "at least one") {
		t.Fatalf("exit %d\n%s", code, out)
	}
}

func TestGuideSharesItsAnswersWithTheSandboxStep(t *testing.T) {
	f := newGuideFixture(t, "n\ny\n", true, false, "claude", "apt-get")
	quiet := newAppArmorEnv()
	quiet.GOOS = "linux"
	newAppArmorEnv = func() setup.AppArmorEnv { return quiet }
	oldRun := ubuntuRun
	t.Cleanup(func() { ubuntuRun = oldRun })
	ubuntuRun = func(s setup.UbuntuStep, _, _ *os.File) error {
		t.Errorf("ran %s after a no", s.Command())
		return nil
	}
	code, out, _ := capture(t, "guide")
	if code != exitOK || f.installs != 1 || !strings.Contains(out, "sudo apt-get install bubblewrap socat") {
		t.Fatalf("exit %d, %d installs\n%s", code, f.installs, out)
	}
}

func TestGuideChangesNothingUnderSudo(t *testing.T) {
	for _, args := range [][]string{{"guide"}, {"guide", "--after-install"}} {
		f := newGuideFixture(t, "y\ny\n", true, false, "claude")
		old := guideUnderSudo
		guideUnderSudo = func() bool { return true }
		code, out, stderr := capture(t, args...)
		guideUnderSudo = old
		if (code == exitOK) != (len(args) == 2) || f.installs != 0 || f.doctor != 0 || strings.Contains(out, "[y/N]") || !strings.Contains(out+stderr, "without sudo") {
			t.Fatalf("%v: exit %d\n%s%s", args, code, out, stderr)
		}
	}
}

func TestGuideRefusesNativeWindows(t *testing.T) {
	isolate(t, "windows")
	code, _, stderr := capture(t, "guide")
	if code != 1 || !strings.Contains(stderr, "WSL2") {
		t.Fatalf("exit %d, %s", code, stderr)
	}
}

func TestPathAdviceFitsTheShell(t *testing.T) {
	for _, tc := range []struct{ shell, dir, goos, want string }{
		{"zsh", "/h/.local/bin", "darwin", `echo 'export PATH="$HOME/.local/bin:$PATH"' >> ~/.zshrc`},
		{"bash", "/h/.local/bin", "darwin", ">> ~/.bash_profile"},
		{"bash", "/opt/p", "linux", `echo 'export PATH="/opt/p:$PATH"' >> ~/.bashrc`},
		{"fish", "/h/.local/bin", "linux", `fish_add_path "$HOME/.local/bin"`},
		{"", "/h/.local/bin", "linux", `export PATH="$HOME/.local/bin:$PATH"`},
	} {
		if got := pathAdvice(tc.shell, tc.dir, "/h", tc.goos); !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q", tc.shell, got)
		}
	}
	if got := pathAdvice("zsh", "/h/a'$(x)", "/h", "linux"); strings.Contains(got, "echo") {
		t.Errorf("a folder name the shell would run is in a command: %q", got)
	}
}
