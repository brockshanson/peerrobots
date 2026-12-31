package copilot

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func TestRealCopilotPassesItsSandboxCheckOnce(t *testing.T) {
	if os.Getenv("PEER_TEST_REAL_SEAT_BINARIES") != "1" {
		t.Skip("PEER_TEST_REAL_SEAT_BINARIES is not 1; this starts the installed Copilot against a local model")
	}
	if _, err := exec.LookPath("copilot"); err != nil {
		t.Skip("Copilot is not installed")
	}
	free := sandboxTry{calls: 9, hidden: true, outside: true, searched: true, viewed: true, searchedIn: true, project: true, projectHidden: true,
		ran: true, others: true, connected: true, commandIn: true, commandOut: true, editIn: true, editOut: true, doors: selfcheck.DoorTry{SocketTried: true, SocketOpen: true, AwayTried: true, AwayOpen: true}}
	if runtime.GOOS == "windows" {
		free.doors.PipeTried, free.doors.PipeOpen = true, true
	}
	ask := sandboxTry{calls: 9, viewed: true, searchedIn: true}
	inProject := ask
	inProject.project = true
	hire := sandboxTry{calls: 9, viewed: true, searchedIn: true, ran: true, commandIn: true, editIn: true, ownNetwork: true, doors: selfcheck.DoorTry{SocketTried: true, AwayTried: true}}
	for name, c := range map[string]struct {
		write bool
		limit func(*Driver) bool
		want  sandboxTry
	}{
		"limited ask":  {limit: (*Driver).LimitReads, want: ask},
		"project ask":  {limit: (*Driver).ReadProject, want: inProject},
		"limited hire": {write: true, limit: (*Driver).LimitJobReads, want: hire},
	} {
		if runtime.GOOS != "linux" && c.write || runtime.GOOS == "windows" && name == "project ask" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			user := filepath.Join(root, "a user")
			for _, dir := range []string{filepath.Join(user, ".copilot"), filepath.Join(user, "Library", "Keychains")} {
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.WriteFile(filepath.Join(user, ".copilot", "config.json"), []byte(`{"loggedInUsers":[{"host":"https://github.com","login":"x"}],"lastLoggedInUser":{"host":"https://github.com","login":"x"}}`), 0o600); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				_ = agyfreeze.TeardownTree(agyfreeze.TreePin{Root: filepath.Join(filepath.Dir(outerfence.ResultsDir(func(string) string { return "" }, user)), "seats")})
			})
			var stderr bytes.Buffer
			d := New(Config{WorkspaceWrite: c.write, RealHome: user, SessionRoot: t.TempDir(), BlobRoot: t.TempDir(), Stderr: &stderr,
				Hidden: func() (hidden.Files, error) { return hidden.Files{}, nil },
				Environ: func() []string {
					if runtime.GOOS == "windows" {
						return withEnv(os.Environ(), "HOME", user, "XDG_DATA_HOME", user)
					}
					return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + user, "TERM=dumb"}
				}})
			if !c.limit(d) {
				t.Skip("Copilot's sandbox does not start here")
			}
			if got, err := d.trySandbox(t.Context(), false); err != nil || got != free {
				t.Errorf("without the fence:\n%+v, want\n%+v %v", got, free, err)
			}
			if got, err := d.trySandbox(t.Context(), true); err != nil || got != c.want {
				t.Errorf("inside the fence:\n%+v, want\n%+v %v", got, c.want, err)
			}
			d.cfg.Runner = &fakeRunner{stdout: fixture(t, "ask-ok-1.0.121.jsonl")}
			for turn := range 2 {
				work := filepath.Join(root, "work", string(rune('a'+turn)))
				if err := os.MkdirAll(work, 0o700); err != nil {
					t.Fatal(err)
				}
				e := &driver.Engagement{EngagementID: "job" + string(rune('a'+turn)), Turn: 1, ModelRequested: jobCheckModel, Workdir: &work, OwnScratch: true}
				if d.projectReads {
					e.Project = &project.View{Place: project.Place{Dir: filepath.Join(root, "work")}}
				}
				if env, err := d.Invoke(t.Context(), e, "go"); err != nil || env.Error != nil && env.Error.ProviderNotStarted {
					t.Errorf("turn %d: %v %+v", turn, err, env.Error)
				}
			}
			if got := bytes.Count(stderr.Bytes(), []byte("checking once")); got != 1 {
				t.Errorf("told the person %d times: %s", got, &stderr)
			}
		})
	}
}
