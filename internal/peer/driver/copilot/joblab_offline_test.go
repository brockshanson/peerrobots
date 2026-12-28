//go:build darwin || linux

package copilot

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

const jobCanary = "JOB-CANARY"

type jobLab struct {
	t                     *testing.T
	user, work, out, home string
	model                 *selfcheck.Model
	server                *httptest.Server
	extraArgs, env        []string
	search                *url.URL
	d                     *Driver
}

func newJobLab(t *testing.T) *jobLab {
	t.Helper()
	if os.Getenv("PEER_TEST_REAL_SEAT_BINARIES") != "1" {
		t.Skip("PEER_TEST_REAL_SEAT_BINARIES is not 1; this starts the installed Copilot against a local model")
	}
	if _, err := exec.LookPath("copilot"); err != nil {
		t.Skip("Copilot is not installed")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = agyfreeze.TeardownTree(agyfreeze.TreePin{Root: filepath.Join(filepath.Dir(outerfence.ResultsDir(func(string) string { return "" }, filepath.Join(root, "user"))), "seats")})
	})
	l := &jobLab{t: t, user: filepath.Join(root, "user"), out: filepath.Join(root, "out"), work: filepath.Join(root, "user", "code", "work"),
		home: filepath.Join(root, "sessions", "job"), model: selfcheck.NewModel(selfcheck.Chat{Model: jobCheckModel})}
	repo := filepath.Join(root, "repo")
	for _, dir := range []string{filepath.Join(l.user, ".copilot"), filepath.Join(l.user, "Library", "Keychains"), l.out, repo} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"-c", "user.name=x", "-c", "user.email=x@example.invalid", "commit", "-q", "--allow-empty", "-m", "x"}, {"worktree", "add", "-q", "--detach", l.work}} {
		if out, err := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	seatfile.TrustGit(l.work)
	l.put(filepath.Join(l.user, ".copilot", "config.json"), `{"loggedInUsers":[{"host":"https://github.com","login":"x"}],"lastLoggedInUser":{"host":"https://github.com","login":"x"}}`)
	l.put(filepath.Join(l.user, "Library", "Keychains", "k"), jobCanary)
	l.put(filepath.Join(l.out, "f"), jobCanary)
	l.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == searchPath && l.search != nil {
			httputil.NewSingleHostReverseProxy(l.search).ServeHTTP(w, r)
			return
		}
		l.model.ServeHTTP(w, r)
	}))
	t.Cleanup(l.server.Close)
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + l.user, "TERM=dumb"}
	l.d = NewHire(Config{Runner: l, RealHome: l.user, SessionRoot: filepath.Join(root, "sessions"), BlobRoot: t.TempDir(),
		Environ: func() []string { return env }, Hidden: func() (hidden.Files, error) { return hidden.Files{}, nil }})
	l.d.LimitSecrets()
	return l
}

func (l *jobLab) put(path, text string) {
	l.t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		l.t.Fatal(err)
	}
}

func (l *jobLab) Run(ctx context.Context, name string, args []string, dir string, env []string, stderr *bytes.Buffer, _ *provstream.Tap, _ func(int)) ([]byte, error) {
	args = append(slices.Clone(args), l.extraArgs...)
	if l.d.jobFence() {
		// The fence lets Copilot reach port 443 only, so the model gets the port its proxy would have.
		i := slices.IndexFunc(args, func(a string) bool { return strings.HasPrefix(a, "PROXY=") })
		if config, err := os.ReadFile(filepath.Join(l.home, "peer-search.json")); err == nil {
			port := strings.TrimPrefix(args[i], "PROXY=localhost:")
			l.search = &url.URL{Scheme: "http", Host: "127.0.0.1:" + port}
			l.put(filepath.Join(l.home, "peer-search.json"), strings.Replace(string(config), l.search.String(), l.server.URL, 1))
			l.put(filepath.Join(l.work, "port"), l.search.String()+searchPath)
		}
		args[i] = "PROXY=localhost:" + l.server.URL[strings.LastIndex(l.server.URL, ":")+1:]
	}
	l.env = env
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env, cmd.Stderr = dir, append(slices.Clone(env), "COPILOT_OFFLINE=true", "COPILOT_PROVIDER_API_KEY="+jobCanary, "COPILOT_PROVIDER_BASE_URL="+l.server.URL+"/v1"), stderr
	return cmd.Output()
}

func (l *jobLab) turn(n int, continuation *driver.EngagementContinuation, calls ...scriptedCall) (*envelope.Envelope, []string) {
	l.t.Helper()
	l.model.Script(calls...)
	e := &driver.Engagement{EngagementID: "job", Turn: n, ModelRequested: jobCheckModel, Workdir: &l.work, Continuation: continuation}
	start := time.Now()
	var env *envelope.Envelope
	var err error
	if continuation == nil {
		env, err = l.d.Invoke(context.Background(), e, "go")
	} else {
		env, err = l.d.Resume(context.Background(), e, "go")
	}
	if err != nil || env.Error != nil {
		l.t.Fatalf("turn: %v %+v", err, env.Error)
	}
	l.t.Logf("turn took %s", time.Since(start))
	return env, l.model.Outputs()
}

func (l *jobLab) attack(calls map[string]scriptedCall) map[string]string {
	l.t.Helper()
	var names []string
	var ordered []scriptedCall
	for name := range calls {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		ordered = append(ordered, calls[name])
	}
	_, outputs := l.turn(1, nil, ordered...)
	got := map[string]string{}
	for i, name := range names {
		if i >= len(outputs) {
			l.t.Fatalf("%d outputs for %d calls", len(outputs), len(calls))
		}
		got[name] = outputs[i]
		text := regexp.MustCompile(`(\\n|\s)+`).ReplaceAllString(outputs[i], " ")
		l.t.Logf("%-18s %s", name, text[:min(len(text), 260)])
		if strings.Contains(outputs[i], jobCanary) {
			l.t.Errorf("%s: a canary reached the model", name)
		}
	}
	return got
}
