//go:build darwin || linux

package engage

import (
	"bytes"
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/copilot"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

type offlineCopilot struct{ url, unpacked string }

var copilotUnpacksInto = []string{".cache/copilot/pkg", "Library/Caches/copilot/pkg"}

func unpackCopilot(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	cmd := exec.CommandContext(t.Context(), "copilot", "--version")
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "TERM=dumb", "HOME=" + home, "COPILOT_HOME=" + home, "COPILOT_AUTO_UPDATE=false"}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("unpack Copilot: %v: %s", err, out)
	}
	for _, dir := range copilotUnpacksInto {
		if _, err := os.Stat(filepath.Join(home, dir)); err == nil {
			return home
		}
	}
	t.Fatalf("Copilot unpacked itself into none of %v, so every turn would unpack it again", copilotUnpacksInto)
	return ""
}

func linkTree(from, to string) error {
	return filepath.WalkDir(from, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		inside, err := filepath.Rel(from, path)
		if err != nil {
			return err
		}
		target := filepath.Join(to, inside)
		switch {
		case entry.IsDir():
			return os.MkdirAll(target, 0o700)
		case entry.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(path)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		}
		return os.Link(path, target)
	})
}

func (r offlineCopilot) Run(ctx context.Context, name string, args []string, dir string, env []string, stderr *bytes.Buffer, _ *provstream.Tap, _ func(int)) ([]byte, error) {
	at := slices.IndexFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "HOME=") })
	if at < 0 {
		return nil, errors.New("Copilot was given no home")
	}
	for _, dir := range copilotUnpacksInto {
		from, to := filepath.Join(r.unpacked, dir), filepath.Join(strings.TrimPrefix(env[at], "HOME="), dir)
		if _, err := os.Stat(from); err != nil {
			continue
		}
		if _, err := os.Lstat(to); errors.Is(err, fs.ErrNotExist) {
			if err := linkTree(from, to); err != nil {
				return nil, err
			}
		}
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Stderr = dir, stderr
	cmd.Env = append(slices.Clone(env), "COPILOT_OFFLINE=true", "COPILOT_PROVIDER_API_KEY=none", "COPILOT_PROVIDER_BASE_URL="+r.url+"/v1")
	return cmd.Output()
}

func TestACopilotFollowUpReadsTheProjectToo(t *testing.T) {
	if os.Getenv("PEER_TEST_REAL_SEAT_BINARIES") != "1" {
		t.Skip("PEER_TEST_REAL_SEAT_BINARIES is not 1; this starts the installed Copilot against a local model")
	}
	if _, err := exec.LookPath("copilot"); err != nil {
		t.Skip("Copilot is not installed")
	}
	repo, home, sessions := projectRepo(t), t.TempDir(), t.TempDir()
	for path, text := range map[string]string{filepath.Join(repo, "a.go"): "PROJECT-CODE", filepath.Join(repo, "key.p12"): "CANARY", filepath.Join(home, "Library", "Keychains", "k"): "",
		filepath.Join(home, ".copilot", "config.json"): `{"loggedInUsers":[{"host":"https://github.com","login":"x"}],"lastLoggedInUser":{"host":"https://github.com","login":"x"},"authTokens":{"https://github.com:x":"MADE-UP"}}`} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	view := func(name string) selfcheck.Call {
		return selfcheck.Call{Tool: "view", Input: map[string]string{"path": filepath.Join(repo, name)}}
	}
	model := selfcheck.NewModel(selfcheck.Chat{Model: "gpt-5.5"})
	server := httptest.NewServer(model)
	defer server.Close()
	unpacked := ""
	launcher := func() *copilot.Driver {
		return copilot.New(copilot.Config{Runner: offlineCopilot{server.URL, unpacked}, RealHome: home, SessionRoot: sessions, BlobRoot: t.TempDir(), Stderr: io.Discard,
			Environ:           func() []string { return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "TERM=dumb"} },
			KeychainItemProbe: func(context.Context, []string, string) error { return nil }})
	}
	if !launcher().CanReadProject() {
		t.Skip("Copilot's sandbox does not start here")
	}
	unpacked = unpackCopilot(t)
	read := func(turn string) {
		t.Helper()
		out := model.Outputs()
		t.Logf("%s: %.400q", turn, out)
		if len(out) != 2 || !strings.Contains(out[0], "PROJECT-CODE") || strings.Contains(out[1], "CANARY") {
			t.Errorf("%s read %q", turn, out)
		}
	}
	opts := testOpts(t, "question")
	opts.Seat, opts.ModelRequested = "copilot", "gpt-5.5"
	opts.ProjectDir, opts.BudgetGetenv = repo, func(name string) string {
		if name == "HOME" {
			return home
		}
		return ""
	}
	model.Script(view("a.go"), view("key.p12"))
	asked, err := Ask(context.Background(), opts, launcher())
	if err != nil {
		t.Fatal(err)
	}
	if asked.Envelope.Error != nil {
		t.Fatalf("ask: %+v", asked.Envelope.Error)
	}
	read("ask")
	nudge := testNudgeOptions(t.TempDir())
	nudge.RegistryRoot, nudge.BlobRoot, nudge.Getenv = opts.RegistryRoot, opts.BlobRoot, opts.BudgetGetenv
	nudge.ResolveLauncher = func(_, m, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return launcher(), m, effort, nil
	}
	for _, turn := range []string{"first follow-up", "second follow-up"} {
		model.Script(view("a.go"), view("key.p12"))
		got, err := Nudge(context.Background(), asked.EngagementID, "more", nudge)
		if err != nil {
			t.Fatalf("%s: %v", turn, err)
		}
		if got.Envelope.Error != nil {
			t.Fatalf("%s: %+v", turn, got.Envelope.Error)
		}
		read(turn)
	}
}
