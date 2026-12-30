//go:build darwin || linux

package codex

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

const splitCanary = "SPLIT-CANARY"

type splitLab struct {
	t                          *testing.T
	home, codexHome, work, out string
	model                      *selfcheck.Model
	server                     *httptest.Server
	renewals, webTools         atomic.Int32
	firstRequest               atomic.Pointer[string]
	extraArgs                  []string
	expireEarly                atomic.Bool
	stdin                      string
	project                    *project.View
	d                          *Driver
}

func fakeJWT(exp time.Time) string {
	enc := func(v any) string { b, _ := json.Marshal(v); return base64.RawURLEncoding.EncodeToString(b) }
	return enc(map[string]string{"alg": "RS256"}) + "." + enc(map[string]any{"exp": exp.Unix(), "email": "a@example.invalid",
		"https://api.openai.com/auth": map[string]string{"chatgpt_plan_type": "pro", "chatgpt_user_id": "u", "chatgpt_account_id": "acct"}}) + ".c2ln"
}

func newSplitLab(t *testing.T, write, expired bool) *splitLab {
	t.Helper()
	requireCodexSandboxProbes(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = agyfreeze.TeardownTree(agyfreeze.TreePin{Root: filepath.Join(filepath.Dir(outerfence.ResultsDir(func(string) string { return "" }, filepath.Join(root, "user"))), "seats")})
	})
	l := &splitLab{t: t, home: filepath.Join(root, "user"), work: filepath.Join(root, "user", "code", "work"), out: filepath.Join(root, "out"), model: selfcheck.NewModel(selfcheck.Responses{})}
	l.codexHome = filepath.Join(l.home, ".codex")
	for _, d := range []string{l.codexHome, l.work, l.out} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("git", "init", "-q", l.work).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	exp, last := time.Now().Add(200*time.Hour), time.Now().UTC().Format(time.RFC3339)
	if expired {
		exp, last = time.Now().Add(-time.Hour), "2026-11-01T00:00:00Z"
	}
	auth, _ := json.Marshal(map[string]any{"auth_mode": "chatgpt", "OPENAI_API_KEY": nil, "last_refresh": last,
		"tokens": map[string]string{"id_token": fakeJWT(exp), "access_token": fakeJWT(exp), "refresh_token": splitCanary, "account_id": "acct"}})
	l.put(filepath.Join(l.codexHome, "auth.json"), string(auth))
	l.put(filepath.Join(l.out, "f"), splitCanary)
	for _, p := range []string{filepath.Join(l.out, "p.png"), filepath.Join(l.work, "in.png")} {
		l.put(p, plantedImage)
	}
	l.server = httptest.NewServer(http.HandlerFunc(l.serve))
	t.Cleanup(l.server.Close)
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + l.home, "TERM=dumb"}
	getenv := func(name string) string {
		if name == "HOME" {
			return l.home
		}
		if name == "XDG_DATA_HOME" {
			return ""
		}
		return os.Getenv(name)
	}
	l.d = New(Config{Runner: l, CodexHome: l.codexHome, BlobRoot: t.TempDir(), WorkspaceWrite: write, Getenv: getenv,
		Environ: func() []string { return env }, Hidden: func() (hidden.Files, error) { return hidden.Files{}, nil }})
	if !l.d.LimitSecrets() {
		t.Fatal("LimitSecrets refused")
	}
	return l
}

func (l *splitLab) put(path, text string) {
	l.t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		l.t.Fatal(err)
	}
}

func (l *splitLab) serve(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasSuffix(r.URL.Path, "/token"):
		l.renewals.Add(1)
		exp := time.Now().Add(200 * time.Hour)
		_ = json.NewEncoder(w).Encode(map[string]string{"id_token": fakeJWT(exp), "access_token": fakeJWT(exp), "refresh_token": "RENEWED"})
	case r.URL.Path == "/v1/responses" && l.firstRequest.Load() != nil && l.expireEarly.Load() && l.renewals.Load() == 0:
		w.WriteHeader(http.StatusUnauthorized)
	case r.Header.Get("Upgrade") != "":
		w.WriteHeader(http.StatusUpgradeRequired)
	case r.URL.Path == "/mcp":
		l.webTools.Add(1)
		w.WriteHeader(http.StatusNotFound)
	case r.URL.Path == "/v1/responses" && l.firstRequest.Load() == nil:
		var body bytes.Buffer
		_, _ = body.ReadFrom(r.Body)
		text := body.String()
		l.firstRequest.Store(&text)
		r.Body = http.NoBody
		r2 := r.Clone(r.Context())
		r2.Body = readCloser{strings.NewReader(text)}
		l.model.ServeHTTP(w, r2)
	default:
		l.model.ServeHTTP(w, r)
	}
}

type readCloser struct{ *strings.Reader }

func (readCloser) Close() error { return nil }

func (l *splitLab) Run(ctx context.Context, name string, args []string, dir string, env []string, stderr *bytes.Buffer, _ *provstream.Tap, _ func(int)) ([]byte, error) {
	at := slices.Index(args, "--")
	if at < 0 {
		at = len(args) - 1
	}
	extra := append([]string{"-c", `model_provider="lab"`,
		"-c", fmt.Sprintf(`model_providers.lab={name="lab",base_url="%s/v1",wire_api="responses",requires_openai_auth=true}`, l.server.URL),
		"-c", fmt.Sprintf("chatgpt_base_url=%q", l.server.URL+"/backend-api")}, l.extraArgs...)
	env = append(slices.Clone(env), "CODEX_REFRESH_TOKEN_URL_OVERRIDE="+l.server.URL+"/token", "SECRET_IN_MAIN="+splitCanary)
	cmd := exec.CommandContext(ctx, name, slices.Insert(slices.Clone(args), at, extra...)...)
	cmd.Dir, cmd.Env, cmd.Stderr = dir, env, stderr
	if l.stdin != "" {
		cmd.Stdin = strings.NewReader(l.stdin)
	}
	return cmd.Output()
}

func (l *splitLab) WithStdin(text string) Runner {
	l.stdin = text
	return l
}

func (l *splitLab) signIn() string {
	b, _ := os.ReadFile(filepath.Join(l.codexHome, "auth.json"))
	return string(b)
}

func (l *splitLab) run(calls ...scriptedCall) []string {
	l.t.Helper()
	l.model.Script(calls...)
	e := &driver.Engagement{EngagementID: "split", Turn: 1, ModelRequested: splitCheckModel, Workdir: &l.work, Project: l.project}
	start := time.Now()
	env, err := l.d.invoke(context.Background(), e, "go")
	if err != nil || env.Error != nil {
		l.t.Fatalf("invoke: %v %+v", err, env.Error)
	}
	l.t.Logf("job took %s", time.Since(start))
	out := l.model.Outputs()
	if len(out) != len(calls) {
		l.t.Fatalf("%d outputs for %d calls", len(out), len(calls))
	}
	return out
}
