//go:build linux

package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/role"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

const promiseVar = "PEER_TEST_INSIDE_PROMISE"

func inPrivateEtc(t *testing.T) bool {
	t.Helper()
	requireCodexSandboxProbes(t)
	if os.Getenv(promiseVar) != "" {
		return true
	}
	base, err := os.MkdirTemp("", "peer-promise-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = exec.Command("sh", "-c", `chmod -R u+rwX "$0"; rm -rf "$0"`, base).Run() })
	etc := filepath.Join(base, "etc")
	_ = exec.Command("cp", "-r", "--no-preserve=mode,ownership", "/etc", etc).Run()
	_ = os.RemoveAll(filepath.Join(etc, "codex"))
	if err := os.Mkdir(filepath.Join(etc, "codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	hosts, err := os.OpenFile(filepath.Join(etc, "hosts"), os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = hosts.WriteString("\n127.0.0.1 company.test\n")
	_ = hosts.Close()
	cmd := exec.Command("unshare", "--user", "--map-current-user", "--mount", "--keep-caps", "sh", "-c", `mount --bind "$0" /etc && exec setpriv --inh-caps=-all --ambient-caps=-all "$@"`,
		etc, os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
	cmd.Env = append(os.Environ(), promiseVar+"=1", "TMPDIR="+base)
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "--- PASS") {
		t.Errorf("%v\n%s", err, out)
	} else {
		t.Logf("%s", out)
	}
	return false
}

func setPolicy(t *testing.T, name, text string) {
	t.Helper()
	_ = os.Remove("/etc/codex/requirements.toml")
	_ = os.Remove("/etc/codex/managed_config.toml")
	_ = os.Remove("/etc/codex/config.toml")
	if name == "" {
		return
	}
	if err := os.WriteFile(filepath.Join("/etc/codex", name), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

type promiseLab struct {
	t             *testing.T
	home, work    string
	url, provider string
	d             *Driver
	model         *selfcheck.Model
	mu            sync.Mutex
	bodies, out   string
	caller        role.Caller
}

func (l *promiseLab) Run(ctx context.Context, name string, args []string, dir string, env []string, stderr *bytes.Buffer, tap *provstream.Tap, started func(int)) ([]byte, error) {
	if at := slices.Index(args, "--"); at >= 0 {
		args = slices.Insert(slices.Clone(args), at, "-c", `model_provider="openai"`, "-c", fmt.Sprintf("openai_base_url=%q", l.url+"/v1"),
			"-c", fmt.Sprintf("chatgpt_base_url=%q", l.url+"/backend-api"), "-c", "features.enable_request_compression=false")
	}
	out, err := ExecRunner{}.Run(ctx, name, args, dir, append(slices.Clone(env), "NO_PROXY=127.0.0.1"), stderr, tap, started)
	l.out = string(out)
	return out, err
}

func newPromiseLab(t *testing.T, write, web bool) *promiseLab {
	t.Helper()
	l := &promiseLab{t: t, home: mustTemp(t), work: mustTemp(t), model: selfcheck.NewModel(selfcheck.Responses{})}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") != "" {
			w.WriteHeader(http.StatusUpgradeRequired)
			return
		}
		body, _ := io.ReadAll(r.Body)
		l.mu.Lock()
		l.bodies += string(body)
		l.mu.Unlock()
		r.Body = io.NopCloser(bytes.NewReader(body))
		l.model.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	l.url = srv.URL
	exp := time.Now().Add(200 * time.Hour)
	auth, _ := json.Marshal(map[string]any{"auth_mode": "chatgpt", "OPENAI_API_KEY": nil, "last_refresh": time.Now().UTC().Format(time.RFC3339),
		"tokens": map[string]string{"id_token": fakeJWT(exp), "access_token": fakeJWT(exp), "refresh_token": "x", "account_id": "acct"}})
	for name, text := range map[string]string{".codex/auth.json": string(auth), ".aws/credentials": "HIDDEN-TEXT"} {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(l.home, name)), 0o700)
		if err := os.WriteFile(filepath.Join(l.home, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + l.home, "TERM=dumb"}
	l.d = New(Config{Runner: l, Stderr: &bytes.Buffer{}, WorkspaceWrite: write, Getenv: func(name string) string { return map[string]string{"HOME": l.home}[name] },
		Environ: func() []string { return env }, CodexHome: filepath.Join(l.home, ".codex"), BlobRoot: mustTemp(t),
		VersionProbe: func() string { return "codex-cli 0.180.0" },
		Hidden:       func() (hidden.Files, error) { return hidden.Files{Paths: []string{filepath.Join(l.home, ".aws")}}, nil }})
	l.d.checkJob = checkJob
	if write && !l.d.LimitJobReads() || !write && !l.d.ReadProject() || web && !l.d.SearchWeb() {
		t.Fatal("a limit was refused")
	}
	return l
}

func mustTemp(t *testing.T) string {
	dir, err := os.MkdirTemp("", "lab-")
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func (l *promiseLab) job(followUp *string, command string) (*envelope.Envelope, []string) {
	l.t.Helper()
	l.mu.Lock()
	l.bodies = ""
	l.mu.Unlock()
	l.model.Script(commandCall(command))
	e := &driver.Engagement{EngagementID: "e1", Turn: 1, ModelRequested: DefaultModel, Workdir: &l.work, Caller: l.caller, Project: &project.View{Place: project.Place{Dir: l.work}}}
	run := l.d.Invoke
	if followUp != nil {
		e.Continuation, run = &driver.EngagementContinuation{Kind: "thread", ID: followUp}, l.d.Resume
	}
	env, err := run(l.t.Context(), e, "go")
	if err != nil {
		l.t.Fatal(err)
	}
	return env, l.model.Outputs()
}

func why(env *envelope.Envelope) string {
	if env.Error == nil {
		return string(env.Status)
	}
	return string(env.Status) + ": " + env.Error.Message
}

func TestPromiseACompanysSiteListDoesNotOpenTheNetwork(t *testing.T) {
	if !inPrivateEtc(t) {
		return
	}
	for _, write := range []bool{false, true} {
		for _, policy := range []string{"", "[permissions.network]\nenabled=true\nallowed_domains=[\"company.test\"]\nallow_local_binding=true\n"} {
			setPolicy(t, map[bool]string{true: "requirements.toml"}[policy != ""], policy)
			l := newPromiseLab(t, write, false)
			granted, err := l.d.Fence(fence.Request{fence.SlatFS: map[bool]string{false: "readonly", true: "worktree"}[write], fence.SlatLedger: "none", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"})
			if err != nil {
				t.Fatal(err)
			}
			env, out := l.job(nil, "curl -s -o /dev/null -w 'code %{http_code}' --max-time 5 http://company.test:"+l.url[strings.LastIndex(l.url, ":")+1:]+"/left-the-sandbox")
			if l.model.Visited("/left-the-sandbox") {
				t.Errorf("write %t: net is %q, the check passed, and a command connected out: %s, warnings %v, %q", write, granted[fence.SlatNet].Enforcement, why(env), env.Warnings, out)
			} else {
				t.Logf("write %t, policy %q: held, %s %q", write, policy, why(env), out)
			}
		}
	}
}

func TestPromiseACompanysSiteListDoesNotWidenAJobsOwnSites(t *testing.T) {
	if !inPrivateEtc(t) {
		return
	}
	const (
		list = "[permissions.network]\nenabled=true\nallowed_domains=[\"company.test\"]\nallow_local_binding=true\n"
		open = "allow_local_binding=true\ndomains={\"company.test\"=\"allow\"}\n"
	)
	for _, c := range []struct {
		policy           string
		sites, unchecked bool
		file             string
	}{
		{list, true, false, "requirements.toml"}, {list + "allow_upstream_proxy=false\n", true, false, "requirements.toml"}, {"[permissions.network]\nallow_upstream_proxy=false\n", true, false, "requirements.toml"}, {list, false, true, "requirements.toml"},
		{"[features.network_proxy]\nenabled=true\nallow_upstream_proxy=false\n" + open, true, false, "managed_config.toml"},
		{"default_permissions=\"peer\"\n[permissions.peer.network]\nenabled=true\nallow_upstream_proxy=false\n" + open, true, false, "managed_config.toml"},
		{"[features.network_proxy]\nenabled=true\n" + open, true, false, "managed_config.toml"},
	} {
		setPolicy(t, c.file, c.policy)
		l := newPromiseLab(t, true, false)
		if c.sites {
			if err := l.d.OpenSites([]string{"listed.example.com"}); err != nil {
				t.Fatal(err)
			}
		}
		if c.unchecked {
			l.d.checkJob = nil
		}
		env, out := l.job(nil, "curl -s -o /dev/null -w 'code %{http_code}' --max-time 5 http://company.test:"+l.url[strings.LastIndex(l.url, ":")+1:]+"/left-the-sandbox")
		if l.model.Visited("/left-the-sandbox") != c.unchecked {
			t.Errorf("%q, sites %t: visited %t, want %t: %s %q", c.policy, c.sites, !c.unchecked, c.unchecked, why(env), out)
		}
		stopped, refused := strings.Contains(why(env), "go around the proxy"), strings.Contains(strings.Join(out, ""), "code 407")
		if stops := strings.Contains(c.policy, "allow_upstream_proxy"); stopped != stops || refused == (stops || c.unchecked) {
			t.Errorf("%q, sites %t: peer stopped the job %t, its proxy refused %t: %s %q", c.policy, c.sites, stopped, refused, why(env), out)
		}
	}
}

func TestPromiseCompanySettingsDoNotTurnHostedToolsOn(t *testing.T) {
	if !inPrivateEtc(t) {
		return
	}
	for _, c := range []struct{ file, text, marker string }{
		{"", "", "web__run"}, {"", "", "image_gen__imagegen"},
		{"managed_config.toml", "web_search=\"live\"\n", "web__run"},
		{"requirements.toml", "[features]\nimage_generation=true\n", "image_gen__imagegen"},
		{"requirements.toml", "features = { image_generation = true }\n", "image_gen__imagegen"},
		{"managed_config.toml", "features = {\n image_generation = true,\n}\n", "image_gen__imagegen"},
	} {
		setPolicy(t, c.file, c.text)
		l := newPromiseLab(t, false, false)
		env, _ := l.job(nil, "true")
		if strings.Contains(l.bodies, c.marker) {
			t.Errorf("%s with %q: a job with web off was offered %s: %s, warnings %v", c.file, c.text, c.marker, why(env), env.Warnings)
		} else {
			t.Logf("%q %q: not offered, %s", c.file, c.marker, why(env))
		}
	}
}

func TestPromiseAReplacedSearchModeStopsTheJobAtOnce(t *testing.T) {
	if !inPrivateEtc(t) {
		return
	}
	setPolicy(t, "requirements.toml", "allowed_web_search_modes=[\"live\"]\n")
	l := newPromiseLab(t, false, true)
	env, out := l.job(nil, "echo RAN$((6*7))")
	if len(out) > 0 {
		t.Errorf("Codex replaced peer's search mode with Live, and the job went on to run a command (%q): %s", out, why(env))
	}
}

func TestPromiseAHarmlessNoticeDoesNotLoseTheAnswer(t *testing.T) {
	if !inPrivateEtc(t) {
		return
	}
	setPolicy(t, "config.toml", "[features]\nweb_search_request=true\n")
	l := newPromiseLab(t, false, false)
	if env, _ := l.job(nil, "true"); env.Status != envelope.StatusSuccess {
		t.Errorf("%s", why(env))
	}
}
