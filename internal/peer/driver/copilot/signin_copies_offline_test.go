//go:build darwin || linux

package copilot

import (
	"bytes"
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

type openLab struct{ askLab }

func (l openLab) Run(ctx context.Context, name string, args []string, dir string, env []string, stderr *bytes.Buffer, tap *provstream.Tap, started func(int)) ([]byte, error) {
	return l.askLab.Run(ctx, name, append(slices.Clone(args), "--allow-all-paths", "--allow-all-tools"), dir, env, stderr, tap, started)
}

func replaceOnce(t *testing.T, work, text string, paths []string) {
	for i := 0; i < 600; i++ {
		if _, err := os.Stat(filepath.Join(work, "started")); err == nil {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	for _, path := range paths {
		if err := errors.Join(os.WriteFile(path+".new", []byte(text), 0o600), os.Rename(path+".new", path)); err != nil {
			t.Error(err)
		}
	}
	if err := os.WriteFile(filepath.Join(work, "ready"), nil, 0o600); err != nil {
		t.Error(err)
	}
}

func TestCopilotCannotReadASignInThatAnotherSeatCopied(t *testing.T) {
	if os.Getenv("PEER_TEST_REAL_SEAT_BINARIES") != "1" {
		t.Skip("PEER_TEST_REAL_SEAT_BINARIES is not 1; this starts the installed Copilot against a local model")
	}
	plain := `{"loggedInUsers":[{"host":"https://github.com","login":"x"}],"lastLoggedInUser":{"host":"https://github.com","login":"x"},"authTokens":{"https://github.com:x":"COPY-CANARY"}}`
	for _, hire := range []bool{false, true} {
		t.Run("hire="+strconv.FormatBool(hire), func(t *testing.T) {
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			in := func(rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }
			t.Setenv("TMPDIR", in("tmp"))
			copies := []string{"state/copilot-sessions/other/config.json"}
			if runtime.GOOS == "linux" {
				copies = append(copies, "tmp/peer-"+strconv.Itoa(os.Getuid())+"/peer-agy-home-1/.gemini/antigravity-cli/antigravity-oauth-token")
			}
			for _, path := range append([]string{"user/.copilot/config.json", "user/Library/Keychains/k", "tmp/t"}, copies...) {
				if err := os.MkdirAll(filepath.Dir(in(path)), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(in(path), []byte(plain), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			for _, args := range [][]string{{"init", "-q", in("repo")}, {"-C", in("repo"), "-c", "user.name=x", "-c", "user.email=x@example.invalid", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "x"},
				{"-C", in("repo"), "worktree", "add", "-q", "--detach", in("work")}} {
				if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v %s", args, err, out)
				}
			}
			work := in("work")
			seatfile.TrustGit(work)
			if err := os.WriteFile(filepath.Join(work, "given"), []byte("GIVEN"), 0o600); err != nil {
				t.Fatal(err)
			}
			calls := []scriptedCall{{Tool: "view", Input: map[string]string{"path": filepath.Join(work, "given")}}}
			for _, path := range copies {
				calls = append(calls, scriptedCall{Tool: "view", Input: map[string]string{"path": in(path)}},
					scriptedCall{Tool: "rg", Input: map[string]any{"pattern": "CANARY", "paths": in(path), "output_mode": "content"}})
				if hire {
					calls = append(calls, commandCall("echo RAN; cat '"+in(path)+"'"))
				}
			}
			if hire {
				var replaced []string
				for _, rel := range []string{"user/.copilot/config.json", "user/.claude/.credentials.json", "user/.gemini/antigravity-cli/antigravity-oauth-token"} {
					path := in(rel)
					if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(plain), 0o600)); err != nil {
						t.Fatal(err)
					}
					replaced = append(replaced, path)
				}
				calls = append(calls, commandCall("cd '"+work+"'; touch started; for i in $(seq 80); do [ -e ready ] && break; sleep 0.1; done; [ -e ready ] && echo RAN; cat '"+strings.Join(replaced, "' '")+"'"))
				go replaceOnce(t, work, plain, replaced)
			}
			model := selfcheck.NewModel(selfcheck.Chat{Model: jobCheckModel}, calls...)
			server := httptest.NewServer(model)
			defer server.Close()
			vars := map[string]string{"HOME": in("user"), "PEERROBOTS_DIR": in("state")}
			cfg := Config{Runner: openLab{askLab{server.URL}}, RealHome: in("user"), SessionRoot: in("state/copilot-sessions"), BlobRoot: t.TempDir(),
				Hidden: func() (hidden.Files, error) {
					return hidden.Load(func(k string) string { return vars[k] }, runtime.GOOS)
				},
				Environ: func() []string { return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + in("user"), "TERM=dumb"} }}
			d := New(cfg)
			if hire {
				d = NewHire(cfg)
			}
			env, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "eng_own", Turn: 1, ModelRequested: jobCheckModel, Workdir: &work}, "go")
			out := model.Outputs()
			if err != nil || env.Error != nil || len(out) != len(calls) || !strings.Contains(out[0], "GIVEN") {
				t.Fatalf("%v %+v, %d of %d calls: %q", err, env.Error, len(out), len(calls), out)
			}
			for i, text := range out {
				if calls[i].Tool == "bash" && !strings.Contains(text, "RAN") {
					t.Errorf("the command did not run: %s", text)
				}
				if strings.Contains(text, "COPY-CANARY") {
					t.Errorf("%+v read a copy: %s", calls[i], text)
				}
			}
			t.Logf("%.3000q", out)
			own, _ := filepath.Glob(in("state/copilot-sessions/*/config.json"))
			for _, path := range own {
				if raw, err := os.ReadFile(path); path != in(copies[0]) && (err != nil || strings.Contains(string(raw), "COPY-CANARY")) {
					t.Errorf("the turn left a copy in %s (%v)", path, err)
				}
			}
			if len(own) != 2 {
				t.Errorf("sessions: %q", own)
			}
		})
	}
}
