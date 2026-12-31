package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

const fakeToken = "sk-ant-oat01-fake-fake-fake-fake-fake"

func withToken(value string, more ...string) func() []string {
	return func() []string {
		return append([]string{"PATH=/usr/bin", "HOME=/h", "USER=tester", setupTokenName + "=" + value}, more...)
	}
}

var answered = []byte(fmt.Sprintf(okEnvelopeFmt, "sess-1", "claude-opus-4-5-20260101", "sess-1", "claude-opus-4-5-20260101", "sess-1"))

func TestClaudeSignsInWithItsSetupTokenAndNothingElse(t *testing.T) {
	runner := &fakeRunner{stdout: answered}
	var told bytes.Buffer
	d := New(Config{Runner: runner, BlobRoot: t.TempDir(), Stderr: &told, Environ: withToken(fakeToken,
		"ANTHROPIC_API_KEY=a", "ANTHROPIC_AUTH_TOKEN=b", "CLAUDE_CODE_MESSAGING_TOKEN=c", "GH_TOKEN=d", "OPENAI_API_KEY=e", "CLAUDE_CODE_OAUTH_TOKEN_FILE_DESCRIPTOR=3")})
	env, err := d.Invoke(context.Background(), testEngagement(), "review this")
	if err != nil || env.Status != envelope.StatusSuccess {
		t.Fatalf("Invoke = %+v, %v", env, err)
	}
	if !containsEnv(runner.gotEnv, setupTokenName+"="+fakeToken) {
		t.Error("Claude did not get its setup token")
	}
	for _, kv := range runner.gotEnv {
		name, _, _ := strings.Cut(kv, "=")
		if name != setupTokenName && (strings.Contains(name, "TOKEN") || strings.Contains(name, "KEY")) {
			t.Errorf("Claude also got %s", name)
		}
	}
	if got := d.SeatIdentity().AuthSource; got != "env_oauth_token" {
		t.Errorf("auth source = %q", got)
	}
	if strings.Contains(strings.Join(runner.gotArgs, " "), fakeToken) || strings.Contains(told.String(), setupTokenName) || len(env.Warnings) != 0 {
		t.Errorf("args %q, told %q, warnings %+v", runner.gotArgs, told.String(), env.Warnings)
	}
	if v := d.secretsVerdict(); !v.Verified {
		t.Errorf("the secrets limit is no longer claimed: %s", v.Reason)
	}
}

func TestPeerIgnoresAnythingButAWholeSetupTokenAndSaysSo(t *testing.T) {
	for _, value := range []string{
		"sk-ant-api03-planted-planted-planted", "sk-ant-admin01-planted-planted-planted", "SK-ANT-API03-planted-planted", "sk-ant-ort01-planted-planted-planted",
		`"sk-ant-api03-planted-planted"`, "\ufeffsk-ant-api03-planted-planted", "\u00a0sk-ant-api03-planted-planted", "\vsk-ant-api03-planted-planted", "Bearer sk-ant-api03-planted-planted",
		"sk-proj-planted-planted-planted-planted", "planted-in-another-shape-planted",
		"sk-ant-oat01-planted-planted\nplanted-planted", "sk-ant-oat01-planted planted-planted-planted", `'sk-ant-oat01-planted-planted-planted'`, "sk-ant-oat01-planted",
	} {
		runner := &fakeRunner{stdout: answered}
		var told bytes.Buffer
		d := New(Config{Runner: runner, BlobRoot: t.TempDir(), Stderr: &told, Environ: withToken(value),
			StatusProbe: func(_ context.Context, _ string, _ []string, _ string, env []string) ([]byte, error) {
				if strings.Contains(strings.Join(env, "\n"), "planted") {
					t.Errorf("%q reached the sign-in check", value)
				}
				return []byte(`{"loggedIn":false}`), nil
			}})
		signIn := d.PreflightSignIn(context.Background(), testEngagement())
		env, err := d.Invoke(context.Background(), testEngagement(), "review this")
		if err != nil || signIn == nil {
			t.Fatal(err, signIn)
		}
		if strings.Contains(strings.Join(runner.gotEnv, "\n"), setupTokenName) || d.SeatIdentity().AuthSource != "claude_config_login" {
			t.Errorf("%q reached Claude", value)
		}
		judge, err := JudgeEnv(withToken(value)())
		if err != nil || strings.Contains(strings.Join(judge, "\n"), setupTokenName) {
			t.Errorf("%q reached the judge, %v", value, err)
		}
		if verifyEnvAllowlist([]string{"SHLVL=1", setupTokenName + "=" + value}) == nil {
			t.Errorf("the last check let %q through", value)
		}
		if len(env.Warnings) != 1 || env.Warnings[0].Code != envelope.WarningCodeSetupTokenIgnored {
			t.Fatalf("warnings = %+v", env.Warnings)
		}
		for where, text := range map[string]string{"stderr": told.String(), "answer": env.Warnings[0].Message, "sign-in": signIn.Error()} {
			if !strings.Contains(text, setupTokenName) || !strings.Contains(text, "claude setup-token") || strings.Contains(strings.ToLower(text), "planted") {
				t.Errorf("%s says %q", where, text)
			}
			if kept := string(driver.RedactVendorLog([]byte(text))); kept != text {
				t.Errorf("saving the text of %s changes it to %q", where, kept)
			}
		}
	}
}

func TestSpacesAroundTheSetupTokenAreNotSent(t *testing.T) {
	for _, value := range []string{" " + fakeToken, fakeToken + "\n", "\t" + fakeToken + " "} {
		if env := buildSecretsEnv(withToken(value)()); !containsEnv(env, setupTokenName+"="+fakeToken) {
			t.Errorf("%q: Claude would get %q", value, env)
		}
	}
}

func TestAnEmptySetupTokenCountsAsNotSet(t *testing.T) {
	for _, value := range []string{"", "  ", "\n"} {
		env := buildSecretsEnv(withToken(value)())
		if strings.Contains(strings.Join(env, "\n"), setupTokenName) || claudeAuthSource(env) != "claude_config_login" || IgnoredSetupToken(withToken(value)()) != "" {
			t.Errorf("%q: %q", value, env)
		}
	}
}

func TestOnlyWindowsReadsTheTokensNameInAnyCase(t *testing.T) {
	env := buildSecretsEnv([]string{"claude_code_oauth_token=" + fakeToken})
	if got := sentToken(env) != ""; got != (runtime.GOOS == "windows") {
		t.Errorf("passed = %t on %s", got, runtime.GOOS)
	}
}

func TestARefusedSetupTokenIsNamed(t *testing.T) {
	refused := []byte(`[{"type":"system","subtype":"init"},{"type":"assistant","message":{"model":"<synthetic>","content":[{"type":"text","text":"401"}]},"error":"authentication_failed","is_api_error_message":true},{"type":"result","is_error":true,"result":"401"}]`)
	for name, runErr := range map[string]error{"exit 0": nil, "exit 1": errors.New("exit status 1")} {
		for value, named := range map[string]bool{fakeToken: true, "": false} {
			d := New(Config{Runner: &fakeRunner{stdout: refused, err: runErr}, BlobRoot: t.TempDir(), Environ: withToken(value)})
			env, err := d.Invoke(context.Background(), testEngagement(), "x")
			if err != nil || env.Error == nil {
				t.Fatal(name, env, err)
			}
			if got := strings.Contains(env.Error.Message, "claude setup-token"); got != named || named && !strings.Contains(env.Error.Message, setupTokenName) {
				t.Errorf("%s, token %t: %q", name, named, env.Error.Message)
			}
		}
	}
}

func TestTheSetupTokenIsNotKeptWhenClaudePrintsIt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is a shell script")
	}
	for _, token := range []string{fakeToken} {
		env := []string{"PATH=/usr/bin:/bin", setupTokenName + "=" + token + "\n"}
		t.Run("runner", func(t *testing.T) {
			var stderr bytes.Buffer
			out, err := ExecRunner{}.Run(t.Context(), "/bin/sh", []string{"-c", `echo '{"type":"system","subtype":"init","tools":["Glob","Grep","Read"],"mcp_servers":[]}'
echo "{\"type\":\"result\",\"result\":\"it is $CLAUDE_CODE_OAUTH_TOKEN\"}"`}, "", env, &stderr, nil)
			if err != nil || !json.Valid(out) || !bytes.Contains(out, []byte("it is [REDACTED]")) {
				t.Errorf("%s, %v", out, err)
			}
			_, err = ExecRunner{}.Run(t.Context(), "/bin/sh", []string{"-c", `echo "bad $CLAUDE_CODE_OAUTH_TOKEN" >&2; echo '{"type":"result","errors":["'$CLAUDE_CODE_OAUTH_TOKEN'"]}'`}, "", env, &stderr, nil)
			var roster *RosterMismatchError
			if !errors.As(err, &roster) || strings.TrimSpace(roster.Said) != "[REDACTED]" || strings.Contains(err.Error()+roster.Stderr, token) {
				t.Errorf("%v", err)
			}
		})
		t.Run("sign-in check", func(t *testing.T) {
			_, err := execStatusProbe(t.Context(), "/bin/sh", []string{"-c", `echo "bad $CLAUDE_CODE_OAUTH_TOKEN" >&2; exit 1`}, "", env)
			if err == nil || !strings.Contains(err.Error(), "bad [REDACTED]") || strings.Contains(err.Error(), token) {
				t.Error(err)
			}
		})
		t.Run("error output", func(t *testing.T) {
			var stderr bytes.Buffer
			d := New(Config{Runner: &fakeRunner{stderr: "bad " + token}, Environ: withToken(token)})
			if _, _, err := d.run(t.Context(), testEngagement(), nil, &stderr); err != nil || stderr.String() != "bad [REDACTED]" {
				t.Errorf("%q, %v", &stderr, err)
			}
		})
		t.Run("records", func(t *testing.T) {
			root := t.TempDir()
			d := New(Config{Runner: &fakeRunner{stderr: "bad " + token, err: errors.New("exit status 1")}, BlobRoot: root, Environ: withToken(token)})
			got, err := d.Invoke(t.Context(), testEngagement(), "x")
			if err != nil || got.VendorLog == nil {
				t.Fatal(got, err)
			}
			saved, _ := json.Marshal(got)
			_ = filepath.WalkDir(root, func(path string, e fs.DirEntry, _ error) error {
				if !e.IsDir() {
					raw, _ := os.ReadFile(path)
					saved = append(saved, raw...)
				}
				return nil
			})
			if bytes.Contains(saved, []byte(token)) || !bytes.Contains(saved, []byte("REDACTED")) {
				t.Errorf("kept %s", saved)
			}
		})
	}
}

func TestAnAskRefusesToStartWithAnotherKeyInTheTokensPlace(t *testing.T) {
	scrub := scrubSpawnWSLInteropEnvFn
	t.Cleanup(func() { scrubSpawnWSLInteropEnvFn = scrub })
	scrubSpawnWSLInteropEnvFn = func(env []string) []string { return append(env, setupTokenName+"=sk-ant-api03-planted-planted") }
	runner := &fakeRunner{stdout: answered}
	_, err := New(Config{Runner: runner, BlobRoot: t.TempDir(), Stderr: &bytes.Buffer{}, Environ: withToken("")}).Invoke(t.Context(), testEngagement(), "x")
	var refused *driver.SecretEnvError
	if !errors.As(err, &refused) || runner.gotName != "" || strings.Contains(err.Error(), "planted") {
		t.Errorf("started %q, %v", runner.gotName, err)
	}
}

func TestPeersOwnCheckNeverHoldsTheSetupToken(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is a shell script")
	}
	dir := t.TempDir()
	program := filepath.Join(dir, "claude")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nenv >> '"+dir+"/env'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	d := New(Config{Environ: withToken(fakeToken)})
	for _, limited := range []bool{true, false} {
		_, _ = d.tryJob(t.Context(), program, limited)
	}
	seen, err := os.ReadFile(filepath.Join(dir, "env"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(seen), fakeToken) || strings.Count(string(seen), setupTokenName+"="+madeUpToken) != 2 {
		t.Errorf("the check's Claude saw:\n%s", seen)
	}
}

func TestTheSignInCheckAndTheJudgeGetTheSetupToken(t *testing.T) {
	var asked []string
	d := New(Config{Runner: &fakeRunner{}, BlobRoot: t.TempDir(), Environ: withToken(fakeToken), StatusProbe: func(_ context.Context, _ string, args []string, _ string, env []string) ([]byte, error) {
		asked = env
		if strings.Contains(strings.Join(args, " "), fakeToken) {
			t.Error("the token is on the command line")
		}
		return []byte(`{"loggedIn":true,"authMethod":"oauth_token"}`), nil
	}})
	if err := d.PreflightSignIn(t.Context(), testEngagement()); err != nil {
		t.Fatal(err)
	}
	judge, err := JudgeEnv(withToken(fakeToken)())
	if err != nil {
		t.Fatal(err)
	}
	for name, env := range map[string][]string{"sign-in check": asked, "judge": judge, "doctor": ScopedEnv(withToken(fakeToken)())} {
		if !slices.Contains(env, setupTokenName+"="+fakeToken) {
			t.Errorf("%s got no token", name)
		}
	}
}
