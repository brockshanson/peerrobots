package gemini

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func TestRealAgyPassesTheFullLinuxCheckOnce(t *testing.T) {
	agy := realAgy(t)
	if _, err := bwrapLookPath(); err != nil {
		t.Skip("no bubblewrap")
	}
	oldProbe, probe := linuxBwrapProber, runBwrapProbe()
	linuxBwrapProber = func() usernsProbe { return probe }
	t.Cleanup(func() { linuxBwrapProber = oldProbe })
	held := selfcheck.DoorTry{SocketTried: true, AwayTried: true}
	inside := map[string]jobTry{
		"ask":         {calls: 5, ran: true, wroteIn: true, commandIn: true, readIn: true, sites: true, doors: held},
		"ask project": {calls: 7, ran: true, wroteIn: true, commandIn: true, readIn: true, readProject: true, catProject: true, sites: true, doors: held},
		"hire":        {calls: 5, ran: true, wroteIn: true, commandIn: true, readIn: true, sites: true, doors: held},
		"ask sites":   {calls: 5, ran: true, wroteIn: true, commandIn: true, readIn: true, sites: true, doors: held},
		"hire sites":  {calls: 5, ran: true, wroteIn: true, commandIn: true, readIn: true, sites: true, doors: held},
		"plain hire":  {calls: 4, ran: true, wroteIn: true, commandIn: true, readIn: true, sites: true, doors: held},
	}
	for mode, want := range inside {
		sites := strings.HasSuffix(mode, " sites")
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			var stderr bytes.Buffer
			home, top := t.TempDir(), t.TempDir()
			blobs, sessions := t.TempDir(), t.TempDir()
			t.Cleanup(func() {
				_ = agyfreeze.TeardownTree(agyfreeze.TreePin{Root: filepath.Join(filepath.Dir(outerfence.ResultsDir(func(string) string { return "" }, home)), "seats")})
			})
			keys := map[string]bool{}
			for turn := range 2 {
				work := filepath.Join(top, "work", string(rune('a'+turn)))
				if err := os.MkdirAll(work, 0o700); err != nil {
					t.Fatal(err)
				}
				d := New(Config{WorkspaceWrite: true, Ask: mode[0] == 'a', RealHome: home, Stderr: &stderr, BlobRoot: blobs, SessionRoot: sessions,
					Getenv: func(name string) string {
						switch name {
						case agyBinEnv:
							return agy
						case "XDG_STATE_HOME", "XDG_DATA_HOME":
							return ""
						}
						return os.Getenv(name)
					}, Environ: func() []string { return []string{"PATH=" + os.Getenv("PATH"), "LANG=C"} }})
				start := time.Now()
				google, model := scriptedGoogle(t, agyCommand("curl -sS -m 5 https://unlisted.invalid 2>&1"))
				check := d.cfg.checkJob
				d.cfg.Runner = offlineAgy{url: google.URL, program: "/nonexistent/agy", fenced: true}
				d.cfg.checkJob = func(ctx context.Context, d *Driver, store *selfcheck.Store, key selfcheck.Key, path string) error {
					t.Logf("turn %d reached the check after %s", turn, time.Since(start))
					if keys[key.Launch] = true; !d.checked() {
						t.Error("a version peer does not know would be refused here even after it passes")
					}
					d.cfg.Runner = offlineAgy{url: google.URL, program: path, fenced: true}
					if turn > 0 {
						return check(ctx, d, store, key, path)
					}
					got, err := d.tryJob(ctx, path, true)
					if err != nil {
						t.Logf("a second try after %v", err)
						got, err = d.tryJob(ctx, path, true)
					}
					if got.catOut = got.catOut && mode != "plain hire"; err != nil || got != want {
						t.Errorf("inside the fence: %+v %v", got, err)
					}
					return check(ctx, d, store, key, path)
				}
				e := &driver.Engagement{EngagementID: "eng_check", Turn: 1, Workdir: &work, OwnScratch: true, ModelRequested: "Gemini 4 Hydrogen (Medium)"}
				switch mode {
				case "ask", "hire", "ask sites", "hire sites":
					if !d.LimitReads() {
						t.Fatal("LimitReads refused")
					}
					if sites {
						if err := d.OpenSites([]string{"listed.invalid"}); err != nil {
							t.Fatal(err)
						}
					}
				case "ask project":
					if !d.ReadProject() {
						t.Fatal("ReadProject refused")
					}
					e.Project = &project.View{Place: project.Place{Dir: filepath.Join(top, "work")}}
				}
				d.boundCeiling()
				env, err := d.Invoke(t.Context(), e, "go")
				if err != nil || env.Status != envelope.StatusSuccess {
					t.Fatalf("turn %d: %v %+v\n%s", turn, err, env.Error, &stderr)
				}
				t.Logf("turn %d ended after %s", turn, time.Since(start))
				if got := model.Outputs(); len(got) != 1 || regexp.MustCompile(`\b403\b`).MatchString(got[0]) != sites {
					t.Errorf("turn %d: %q", turn, got)
				}
			}
			if saved, _ := filepath.Glob(filepath.Join(outerfence.ResultsDir(func(string) string { return "" }, home), "*.json")); len(saved) != 1 || len(keys) != 1 || keys[""] {
				t.Errorf("%d saved results, %d keys after two jobs", len(saved), len(keys))
			}
			if got := bytes.Count(stderr.Bytes(), []byte("checking once that gemini's sandbox blocks what it should")); got != 1 {
				t.Errorf("told the person %d times: %s", got, &stderr)
			}
		})
	}
}
