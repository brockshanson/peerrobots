package doctor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/copilot"
)

func TestCollectCopilotStatesUseOnlyItsOwnOfflineEvidence(t *testing.T) {
	root := t.TempDir()
	copilotHome := filepath.Join(root, "copilot-home")
	copilotBin := filepath.Join(root, "copilot")
	securityBin := filepath.Join(root, "security")
	for _, path := range []string{copilotBin, securityBin} {
		if err := os.WriteFile(path, []byte("offline fake"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	installed := true
	version := "1.0.121"
	var calls []string
	var scopedEnvs [][]string
	probe := func(_ context.Context, path string, args ...string) (string, error) {
		calls = append(calls, filepath.Base(path)+" "+strings.Join(args, " "))
		switch filepath.Base(path) {
		case "copilot":
			switch strings.Join(args, " ") {
			case "--version":
				return "GitHub Copilot CLI " + version + ".\nRun 'copilot update' to check for updates.", nil
			case "--help --no-auto-update":
				return "Commands:\n  status  Show signed-in account\n\n", nil
			case "status --no-auto-update":
				if _, err := os.Stat(filepath.Join(copilotHome, "config.json")); err == nil {
					return "Signed in as octocat", nil
				}
				return "Not signed in", exitStatus(1)
			}
		}
		t.Fatalf("unexpected probe %q %q", path, args)
		return "", nil
	}
	d := Dependencies{
		Roster: []string{"copilot"},
		Getenv: func(key string) string {
			switch key {
			case "HOME":
				return root
			case "COPILOT_HOME":
				return copilotHome
			case "GH_TOKEN", "GITHUB_TOKEN", "COPILOT_GITHUB_TOKEN":
				return "MUST_NOT_COUNT_AS_COPILOT_SIGN_IN"
			}
			return ""
		},
		Home: func() (string, error) { return root, nil },
		LookPath: func(name string) (string, error) {
			switch name {
			case "copilot":
				if installed {
					return copilotBin, nil
				}
			case "security":
				return securityBin, nil
			case "gh":
				t.Fatal("doctor must never probe gh for Copilot sign-in")
			}
			return "", os.ErrNotExist
		},
		Probe: probe,
		ProbeScoped: func(ctx context.Context, env []string, path string, args ...string) (string, error) {
			scopedEnvs = append(scopedEnvs, append([]string(nil), env...))
			return probe(ctx, path, args...)
		},
		Platform: "darwin",
	}

	installConfig := func(login string) {
		t.Helper()
		if err := os.MkdirAll(copilotHome, 0o700); err != nil {
			t.Fatal(err)
		}
		raw := "// Copilot config comment\n// still a comment\n{\"loggedInUsers\":[{}],\"lastLoggedInUser\":{\"login\":\"" + login + "\"}}\n"
		if err := os.WriteFile(filepath.Join(copilotHome, "config.json"), []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	removeConfig := func() {
		t.Helper()
		if err := os.Remove(filepath.Join(copilotHome, "config.json")); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}

	installed = false
	r := Collect(context.Background(), d)
	if len(r.Seats) != 1 || r.Seats[0].Status != "not installed" || r.Seats[0].Fix != "open "+copilot.InstallPage || r.Ready {
		t.Fatalf("not installed = %+v", r)
	}

	installed = true
	removeConfig()
	calls = nil
	r = Collect(context.Background(), d)
	if s := r.Seats[0]; s.Status != "not signed in" || s.Fix != ShellCommand("darwin", copilotBin, "login") || r.Ready {
		t.Fatalf("signed out = %+v", s)
	}
	if got := strings.Join(calls, ";"); strings.Contains(got, "security") {
		t.Fatalf("signed-out config absence must stop before keychain lookup: %q", got)
	}

	installConfig("octocat")
	version = "1.0.122"
	calls = nil
	scopedEnvs = nil
	r = Collect(context.Background(), d)
	_, copilotDate, copilotPlatform := copilot.Measurement()
	wantDriftNote := "installed copilot 1.0.122 is newer than measured copilot 1.0.121; fence limits count as not enforced until this version is measured (measured " + copilotDate + " on " + copilotPlatform + ")"
	if s := r.Seats[0]; !r.Ready || s.Status != "ready" || s.Version != version || s.Note != wantDriftNote || !s.ClaimsUnmeasured || s.Caveat != "zero-quota status evidence only; token validity and provider availability unchecked" || s.Fix != "" {
		t.Fatalf("drifted ready = %+v", s)
	}
	if got := strings.Join(calls, ";"); got != "copilot --version;copilot --help --no-auto-update;copilot status --no-auto-update" {
		t.Fatalf("Copilot evidence calls = %q", got)
	}
	if len(scopedEnvs) != 2 || !envHas(scopedEnvs[0], "HOME="+copilotHome) || !envHas(scopedEnvs[0], "COPILOT_HOME="+copilotHome) || !envHas(scopedEnvs[0], "PATH="+filepath.Dir(copilotBin)) || envHasPrefix(scopedEnvs[0], "GH_TOKEN=") || envHasPrefix(scopedEnvs[0], "COPILOT_GITHUB_TOKEN=") {
		t.Fatalf("Copilot doctor status env = %q, want the driver-shaped scoped environment", scopedEnvs)
	}

	version = "1.0.121"
	r = Collect(context.Background(), d)
	if s := r.Seats[0]; !r.Ready || s.Status != "ready" || s.Note != "" || s.Version != version {
		t.Fatalf("ready = %+v", s)
	}

	if err := os.WriteFile(filepath.Join(copilotHome, "config.json"), []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	r = Collect(context.Background(), d)
	if s := r.Seats[0]; r.Ready || s.Status != "unknown" || !strings.Contains(s.Note, "malformed") {
		t.Fatalf("malformed local Copilot evidence must remain unknown even if a status command would claim ready: %+v", s)
	}
	if signedIn, storedToken, _, known := copilotConfigEvidence(os.ReadFile, filepath.Join(copilotHome, "config.json")); signedIn || storedToken || known {
		t.Fatalf("malformed local Copilot evidence must stay unknown: signedIn=%t storedToken=%t known=%t", signedIn, storedToken, known)
	}
}

func TestCopilotLoginConfigNeedsTheUserListTheDriverNeeds(t *testing.T) {
	for raw, want := range map[string]bool{
		`{"loggedInUsers":[{"login":"octo"}],"lastLoggedInUser":{"login":"octo"}}`: true,
		`{"loggedInUsers":null,"lastLoggedInUser":{"login":"octo"}}`:               false,
		`{"lastLoggedInUser":{"login":"octo"}}`:                                    false,
	} {
		read := func(string) ([]byte, error) { return []byte(raw), nil }
		if signedIn, _, _, known := copilotConfigEvidence(read, "config.json"); signedIn != want || !known {
			t.Errorf("%s: signedIn=%t known=%t, want signedIn=%t", raw, signedIn, known, want)
		}
	}
}

func envHas(env []string, want string) bool {
	for _, entry := range env {
		if entry == want {
			return true
		}
	}
	return false
}

func envHasPrefix(env []string, prefix string) bool {
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			return true
		}
	}
	return false
}

func TestCollectCopilotWithoutStatusVerbRefusesBlindProviderLegs(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "copilot")
	if err := os.WriteFile(bin, []byte("offline fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, ".copilot"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".copilot", "config.json"), []byte(`{"loggedInUsers":[{"login":"octo"}],"lastLoggedInUser":{"host":"github.com","login":"octo"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var calls []string
	r := Collect(context.Background(), Dependencies{
		Roster: []string{"copilot"},
		Getenv: func(key string) string {
			if key == "HOME" {
				return root
			}
			return ""
		},
		Home: func() (string, error) { return root, nil },
		LookPath: func(name string) (string, error) {
			if name == "copilot" {
				return bin, nil
			}
			return "", os.ErrNotExist
		},
		Probe: func(_ context.Context, path string, args ...string) (string, error) {
			calls = append(calls, filepath.Base(path)+" "+strings.Join(args, " "))
			switch strings.Join(args, " ") {
			case "--version":
				return "1.0.121", nil
			case "--help --no-auto-update":
				return "Commands:\n  login  Authenticate\n\n", nil
			default:
				t.Fatalf("doctor invented a Copilot command: %q", args)
				return "", nil
			}
		},
		Platform: "freebsd",
	})
	if r.Ready || len(r.Seats) != 1 || r.Seats[0].Status != "not signed in" || !strings.Contains(r.Seats[0].Note, "sign-in was not probed") || !strings.Contains(r.Seats[0].Note, "keyring") {
		t.Fatalf("Copilot doctor report = %+v", r)
	}
	if got := strings.Join(calls, ";"); got != "copilot --version;copilot --help --no-auto-update" {
		t.Fatalf("Copilot preflight calls = %q", got)
	}
}

func TestCollectCopilotOnWindowsChecksCredentialManagerByNameOnly(t *testing.T) {
	root := t.TempDir()
	bin := filepath.Join(root, "copilot")
	if err := os.WriteFile(bin, []byte("offline fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(root, ".copilot"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".copilot", "config.json"), []byte(`{"loggedInUsers":[{"login":"octo"}],"lastLoggedInUser":{"host":"https://github.com","login":"octo"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	const target = "https://github.com:octo:github.copilot-cli"
	heading := "\nCurrently stored credentials for " + target + ":\n\n"
	for _, tc := range []struct {
		name, listing string
		err           error
		status, note  string
	}{
		{"listed", heading + "    Target: LegacyGeneric:target=" + target + "\n    Type: Generic\n", nil, "ready", "sign-in was not probed"},
		{"absent", heading + "* NONE *\n", nil, "not signed in", "Windows Credential Manager lists no copilot-cli entry"},
		{"lookup failed", "", errors.New("exit status 1"), "unknown", "could not be checked"},
		{"lookup timed out", "", context.DeadlineExceeded, "unknown", "did not finish within 10s"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			r := Collect(context.Background(), Dependencies{
				Roster:   []string{"copilot"},
				Getenv:   func(string) string { return "" },
				Home:     func() (string, error) { return root, nil },
				LookPath: func(string) (string, error) { return bin, nil },
				Probe:    func(context.Context, string, ...string) (string, error) { return "1.0.121", nil },
				ProbeScoped: func(_ context.Context, _ []string, path string, args ...string) (string, error) {
					calls = append(calls, filepath.Base(path)+" "+strings.Join(args, " "))
					if filepath.Base(path) == "cmdkey.exe" {
						return tc.listing, tc.err
					}
					return "Commands:\n  login  Authenticate\n\n", nil
				},
				Platform: "windows",
			})
			if s := r.Seats[0]; s.Status != tc.status || !strings.Contains(s.Note, tc.note) {
				t.Fatalf("Copilot doctor report = %+v, want %s naming %q", s, tc.status, tc.note)
			}
			if got := strings.Join(calls, ";"); got != "copilot --help --no-auto-update;cmdkey.exe /list:"+target {
				t.Fatalf("Copilot preflight calls = %q", got)
			}
		})
	}
}

func TestCollectCopilotWithoutStatusVerbRequiresScopedDarwinKeychainItem(t *testing.T) {
	root := t.TempDir()
	copilotBin := filepath.Join(root, "copilot")
	securityBin := filepath.Join(root, "security")
	for _, path := range []string{copilotBin, securityBin} {
		if err := os.WriteFile(path, []byte("offline fake"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, ".copilot"), 0o700); err != nil {
		t.Fatal(err)
	}
	config := `{"loggedInUsers":[{"login":"octo"}],"lastLoggedInUser":{"host":"github.com","login":"octo"},"authTokens":{"github.com:octo:github":{"token":"fixture"}}}`
	if err := os.WriteFile(filepath.Join(root, ".copilot", "config.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	keychainVisible := false
	keychainErr := errors.New("fixture keychain item absent")
	var calls []string
	var keychainEnv []string
	d := Dependencies{
		Roster: []string{"copilot"},
		Getenv: func(key string) string {
			if key == "HOME" {
				return root
			}
			return ""
		},
		Home: func() (string, error) { return root, nil },
		LookPath: func(name string) (string, error) {
			switch name {
			case "copilot":
				return copilotBin, nil
			case "security":
				return securityBin, nil
			}
			return "", os.ErrNotExist
		},
		Probe: func(_ context.Context, _ string, args ...string) (string, error) {
			calls = append(calls, "copilot "+strings.Join(args, " "))
			switch strings.Join(args, " ") {
			case "--version":
				return "1.0.121", nil
			default:
				t.Fatalf("unexpected unscoped Copilot probe: %q", args)
				return "", nil
			}
		},
		ProbeScoped: func(_ context.Context, env []string, path string, args ...string) (string, error) {
			calls = append(calls, filepath.Base(path)+" "+strings.Join(args, " "))
			switch filepath.Base(path) + " " + strings.Join(args, " ") {
			case "copilot --help --no-auto-update":
				return "Commands:\n  login  Authenticate\n\n", nil
			case "security find-generic-password -s copilot-cli":
				keychainEnv = append([]string(nil), env...)
				if keychainVisible {
					return "", nil
				}
				return "", keychainErr
			default:
				t.Fatalf("unexpected scoped Copilot probe %q %q", path, args)
				return "", nil
			}
		},
		Platform: "darwin",
	}

	r := Collect(context.Background(), d)
	if r.Ready || len(r.Seats) != 1 || r.Seats[0].Status != "not signed in" || !strings.Contains(r.Seats[0].Note, "keychain item") {
		t.Fatalf("missing keychain item report = %+v", r)
	}
	if home := lastEnvValue(keychainEnv, "HOME"); home != root {
		t.Fatalf("keychain lookup HOME = %q, want the login home %q: only it holds Library/Keychains", home, root)
	}
	if !envHas(keychainEnv, "COPILOT_HOME="+filepath.Join(root, ".copilot")) {
		t.Fatalf("keychain lookup env = %v, want the scoped Copilot environment", keychainEnv)
	}
	if got := strings.Join(calls, ";"); got != "copilot --version;copilot --help --no-auto-update;security find-generic-password -s copilot-cli" {
		t.Fatalf("Copilot offline evidence calls = %q", got)
	}

	keychainErr = context.DeadlineExceeded
	if s := Collect(context.Background(), d).Seats[0]; s.Status != "unknown" || !strings.Contains(s.Note, "did not finish within 10s") {
		t.Fatalf("a keychain lookup that timed out = %+v, want unknown, never signed out", s)
	}

	keychainVisible = true
	r = Collect(context.Background(), d)
	if !r.Ready || len(r.Seats) != 1 || r.Seats[0].Status != "ready" || !strings.Contains(r.Seats[0].Note, "sign-in was not probed") {
		t.Fatalf("visible keychain item report = %+v", r)
	}
}

func lastEnvValue(env []string, name string) string {
	value := ""
	for _, entry := range env {
		if key, v, ok := strings.Cut(entry, "="); ok && key == name {
			value = v
		}
	}
	return value
}

func exitStatus(code int) error {
	return &fakeExitError{code: code}
}

type fakeExitError struct{ code int }

func (e *fakeExitError) Error() string { return "exit status" }
func (e *fakeExitError) ExitCode() int { return e.code }

func TestCollectCopilotLinuxDoesNotInspectCredentialConfig(t *testing.T) {
	d := Dependencies{
		Roster:   []string{"copilot"},
		Platform: "linux",
		Getenv:   func(string) string { return "" },
		Home: func() (string, error) {
			t.Fatal("Linux Copilot doctor must not resolve a credential home")
			return "", nil
		},
		ReadFile: func(string) ([]byte, error) {
			t.Fatal("Linux Copilot doctor must not read credential config")
			return nil, nil
		},
		LookPath: func(name string) (string, error) {
			if name == "copilot" {
				return "/fake/copilot", nil
			}
			return "", os.ErrNotExist
		},
		Probe: func(context.Context, string, ...string) (string, error) {
			return "GitHub Copilot CLI 1.0.121.", nil
		},
	}
	r := Collect(context.Background(), d)
	if len(r.Seats) != 1 || r.Ready || r.Seats[0].Status != "unknown" || !strings.Contains(r.Seats[0].Note, "does not inspect credential config") {
		t.Fatalf("Linux Copilot credential-free doctor = %+v", r)
	}
}

func TestDoctorLinksToTheVendorsInstallPage(t *testing.T) {
	for _, seat := range []string{"codex", "claude", "gemini", "copilot"} {
		for platform, start := range map[string]string{"darwin": "open https://", "linux": "see https://"} {
			if got := InstallCommand(platform, seat); !strings.HasPrefix(got, start) {
				t.Errorf("%s on %s: %q", seat, platform, got)
			}
		}
	}
	// On native Windows peer's limits hold only on the version it measured.
	if got := InstallCommand("windows", "copilot"); got != copilot.CopilotInstallFix {
		t.Errorf("copilot on windows: %q", got)
	}
}
