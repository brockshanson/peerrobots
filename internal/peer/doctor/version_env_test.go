package doctor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/claude"
	"github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	"github.com/peerrobots/peerrobots/internal/peer/driver/copilot"
	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestLocalChecksNeverSeeExportedVariables(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake CLIs are shell scripts")
	}
	dir, home := t.TempDir(), t.TempDir()
	log := filepath.Join(dir, "calls")
	for name, version := range map[string]string{"codex": "codex-cli 9.9.9", "claude": "9.9.9 (Claude Code)", "agy": "9.9.9", "copilot": "GitHub Copilot CLI 9.9.9."} {
		script := "#!/bin/sh\necho \"" + name + " $1 ${PEER_CANARY_VARIABLE:-clean}\" >> '" + log + "'\necho '" + version + "'\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("PEER_AGY_BIN", "")
	t.Setenv("PEER_CANARY_VARIABLE", "LEAKED")

	req := fence.Request{fence.SlatFS: "worktree"}
	_, _ = codex.New(codex.Config{}).Fence(req)
	_, _ = claude.New(claude.Config{}).Fence(req)
	_, _ = gemini.New(gemini.Config{}).Fence(req)
	_, _ = copilot.New(copilot.Config{}).Fence(req)
	codex.DetectCodexVersion()
	copilot.DetectCopilotVersion()
	runs := strings.Count(readCalls(t, log), "--version")
	Collect(context.Background(), Dependencies{GeminiFence: func(string) gemini.FenceCheck { return gemini.FenceCheck{} }})

	calls := readCalls(t, log)
	for _, name := range []string{"codex", "claude", "agy", "copilot"} {
		if !strings.Contains(calls, name+" --version clean") {
			t.Errorf("%s was never asked for its version:\n%s", name, calls)
		}
	}
	if runs < 5 || strings.Count(calls, "--version") < runs+4 {
		t.Errorf("driver or doctor checks are missing:\n%s", calls)
	}
	for _, line := range strings.Split(calls, "\n") {
		if strings.Contains(line, "LEAKED") {
			t.Errorf("a check saw an exported variable: %s", line)
		}
	}
}

func readCalls(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestCollectSaysWhenLinuxStopsCodexsSandbox(t *testing.T) {
	for _, platform := range []string{"linux", "darwin"} {
		r := Collect(context.Background(), Dependencies{Roster: []string{"codex"}, Platform: platform,
			Home: func() (string, error) { return t.TempDir(), nil }, Getenv: func(string) string { return "" },
			LookPath: func(string) (string, error) { return "/bin/codex", nil },
			Probe:    func(context.Context, string, ...string) (string, error) { return "codex-cli 0.175.0", nil },
			CodexSandbox: func() (bool, string) {
				return true, "sudo apt install bubblewrap\nsudo /p/peer-setup apparmor --apply"
			}})
		warned := strings.Contains(r.Seats[0].Warning, "sudo apt install bubblewrap && sudo /p/peer-setup apparmor --apply")
		if warned != (platform == "linux") || (r.Seats[0].SandboxFix != "") != (platform == "linux") {
			t.Errorf("%s: %+v", platform, r.Seats[0])
		}
	}
}

func TestCollectSaysWhenTheAgyPeerRunsIsNotCovered(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	agy := filepath.Join(dir, "agy")
	if err := os.WriteFile(agy, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := Collect(context.Background(), Dependencies{Roster: []string{"gemini"}, Platform: "linux",
		Home: func() (string, error) { return t.TempDir(), nil }, Getenv: func(string) string { return "" },
		LookPath:     func(string) (string, error) { return agy, nil },
		Probe:        func(context.Context, string, ...string) (string, error) { return "1.6.3", nil },
		GeminiFence:  func(string) gemini.FenceCheck { return gemini.FenceCheck{Verified: true} },
		GeminiSignIn: func(context.Context, string, string) error { return nil },
		AgyUncovered: func(p string) (bool, string) { return p == agy, "one\ntwo" }})
	if s := r.Seats[0]; s.SandboxFix != "one\ntwo" || !strings.Contains(s.Warning, agy) || !strings.Contains(s.Warning, "one && two") {
		t.Fatalf("%+v", s)
	}
}

func TestCollectSaysWhenGitIsTooOldToHire(t *testing.T) {
	for _, err := range []error{nil, errors.New("installed Git is 2.39.5; capture requires Git 2.40 or newer")} {
		r := Collect(context.Background(), Dependencies{Roster: []string{"codex"}, Platform: "linux",
			Home: func() (string, error) { return t.TempDir(), nil }, Getenv: func(string) string { return "" },
			LookPath: func(string) (string, error) { return "", os.ErrNotExist },
			Probe:    func(context.Context, string, ...string) (string, error) { return "", nil },
			HireGit:  func(context.Context) error { return err }})
		if (err != nil) != strings.Contains(r.GitWarning, "2.39.5") || (err != nil) != strings.Contains(r.PlatformNote, "2.39.5") {
			t.Errorf("%v: warning %q note %q", err, r.GitWarning, r.PlatformNote)
		}
	}
}

func TestCollectSaysWhenASeatsSandboxCannotStartOnLinux(t *testing.T) {
	collect := func(platform, seat, version string, d Dependencies) Seat {
		d.Roster, d.Platform = []string{seat}, platform
		d.Home = func() (string, error) { return t.TempDir(), nil }
		d.Getenv = func(string) string { return "" }
		d.LookPath = func(string) (string, error) { return "/bin/" + seat, nil }
		d.Probe = func(context.Context, string, ...string) (string, error) { return version, nil }
		return Collect(context.Background(), d).Seats[0]
	}
	missing := func() (string, string) { return "Claude can't start here:", "/p/peer-setup ubuntu" }
	nested := func(program string) error { return errors.New(program + " can't work here") }
	for _, platform := range []string{"linux", "darwin"} {
		linux := platform == "linux"
		s := collect(platform, "claude", "2.1.352 (Claude Code)", Dependencies{ClaudeBlocked: missing})
		if got := s.SandboxFix == "/p/peer-setup ubuntu" && s.SandboxWhy == "Claude can't start here:" && s.Status != "ready"; got != linux {
			t.Errorf("%s claude: %+v", platform, s)
		}
		s = collect(platform, "copilot", "GitHub Copilot CLI 1.0.121.", Dependencies{NestedBlocked: nested})
		if got := s.Status == "not ready" && s.Warning == "Copilot can't work here"; got != linux {
			t.Errorf("%s copilot: %+v", platform, s)
		}
	}
}
