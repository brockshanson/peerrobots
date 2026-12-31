package bead

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/testutil/beadtest"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

func envOf(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestResolveActor(t *testing.T) {
	owner := map[string]string{"USER": "ann", "LOGNAME": "ann", "BD_ACTOR": "annbd"}
	git := func() string { return "annlee" }
	for _, c := range []struct {
		name, flag string
		env        map[string]string
		want, code string
	}{
		{"missing", "", owner, "", ActorRequiredCode},
		{"env", "", map[string]string{ActorEnv: "lane/peer-hire"}, "lane/peer-hire", ""},
		{"flag beats env", "flag/x", map[string]string{ActorEnv: "env/y"}, "flag/x", ""},
		{"bare USER", "ann", owner, "", ActorIsOperatorCode},
		{"bare USER any case", "Ann", owner, "", ActorIsOperatorCode},
		{"bare BD_ACTOR", "annbd", owner, "", ActorIsOperatorCode},
		{"bare git user.name", "annlee", owner, "", ActorIsOperatorCode},
		{"qualified owner", "ann/peer-hire", owner, "ann/peer-hire", ""},
		{"distinct bare name", "peer-hire", owner, "peer-hire", ""},
		{"whitespace", "a b", owner, "", ActorRequiredCode},
		{"flag-shaped", "--unclaim", owner, "", ActorRequiredCode},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := ResolveActor(c.flag, envOf(c.env), git)
			var ae *ActorError
			if c.code != "" {
				if !errors.As(err, &ae) || ae.Code != c.code || got != "" {
					t.Fatalf("got %q, %v; want refusal %s", got, err, c.code)
				}
				return
			}
			if err != nil || got != c.want {
				t.Fatalf("got %q, %v; want %q", got, err, c.want)
			}
		})
	}
}

func TestCLIRunnerPassesActorOnEveryHireWrite(t *testing.T) {
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	capture := filepath.Join(root, "argv.txt")
	exe := fakecli.Install(t, t.TempDir(), "fake-bd", fakecli.Config{Stdout: `{"id":"fixture-bead"}`, Record: &fakecli.Record{Path: capture, Append: true, Args: "space"},
		Responses: []fakecli.Response{fakecli.ForArg(2, "show", `[{"id":"fixture-bead","status":"in_progress","assignee":"lane/peer-hire"}]`, 0)}})
	r, e := trustedRunner(t, exe, root)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	if _, e := r.Create(ctx, "t", "d", "fixture-parent", "lane/peer-hire"); e != nil {
		t.Fatal(e)
	}
	if e := r.Claim(ctx, "fixture-bead", "lane/peer-hire"); e != nil {
		t.Fatal(e)
	}
	if e := r.Release(ctx, "fixture-bead", "lane/peer-hire", "c"); e != nil {
		t.Fatal(e)
	}
	b, _ := os.ReadFile(capture)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 6 || !strings.Contains(lines[5], "update fixture-bead --status open --assignee") {
		t.Fatalf("want create, dep add, claim, show, comment, release; got %q", lines)
	}
	for _, l := range lines {
		if !strings.Contains(l, "--actor lane/peer-hire") {
			t.Fatalf("tracker write without the launcher actor: %q", l)
		}
	}
	for _, op := range []func() error{
		func() error { _, e := r.Create(ctx, "t", "d", "", ""); return e },
		func() error { return r.Claim(ctx, "fixture-bead", "") },
		func() error { return r.Release(ctx, "fixture-bead", "", "c") },
	} {
		if e := op(); e == nil || e.Error() != ActorRequiredCode {
			t.Fatalf("empty actor reached the tracker: %v", e)
		}
	}
}

func TestReleaseLeavesABeadThatSomeoneElseHolds(t *testing.T) {
	for name, shown := range map[string]string{
		"claimed since": `[{"id":"fixture-bead","status":"in_progress","assignee":"ann/other"}]`,
		"closed since":  `[{"id":"fixture-bead","status":"closed","assignee":"lane/peer-hire"}]`,
		"unreadable":    `{"error":"no issues found"}`,
	} {
		t.Run(name, func(t *testing.T) {
			root, e := filepath.EvalSymlinks(t.TempDir())
			if e != nil {
				t.Fatal(e)
			}
			capture := filepath.Join(root, "argv.txt")
			exe := fakecli.Install(t, t.TempDir(), "fake-bd", fakecli.Config{Record: &fakecli.Record{Path: capture, Append: true, Args: "space"},
				Responses: []fakecli.Response{fakecli.ForArg(2, "show", shown, 0)}})
			r, e := trustedRunner(t, exe, root)
			if e != nil {
				t.Fatal(e)
			}
			if e := r.Release(context.Background(), "fixture-bead", "lane/peer-hire", "c"); e == nil {
				t.Fatal("a release that did nothing reported success")
			}
			if argv, _ := os.ReadFile(capture); strings.Contains(string(argv), "update") || strings.Contains(string(argv), "comments") {
				t.Fatalf("changed a bead this hire no longer holds: %s", argv)
			}
		})
	}
}

func TestEveryWriteWithTheRealBd(t *testing.T) {
	bd, e := exec.LookPath("bd")
	if e != nil {
		t.Skip("bd is not installed, so peer's bd commands were not run against it")
	}
	outside, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	root, home := filepath.Join(outside, "project"), filepath.Join(outside, "home")
	for _, dir := range []string{root, home} {
		if e := os.Mkdir(dir, 0o700); e != nil {
			t.Fatal(e)
		}
	}
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if upper := strings.ToUpper(name); strings.HasPrefix(upper, "BEADS_") || strings.HasPrefix(upper, "BD_") || strings.HasPrefix(upper, "DOLT_") || strings.HasPrefix(upper, "XDG_") || strings.HasPrefix(upper, "GIT_") {
			t.Setenv(name, "")
			os.Unsetenv(name)
		}
	}
	for _, name := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_HOME"} {
		t.Setenv(name, home)
	}
	run := func(name string, args ...string) string {
		t.Helper()
		cmd := exec.Command(name, args...)
		cmd.Dir = root
		out, e := cmd.CombinedOutput()
		if e != nil {
			t.Fatalf("%s %v: %v: %s", name, args, e, out)
		}
		return string(out)
	}
	run("git", "init", "-q")
	run("git", "config", "user.email", "t@example.invalid")
	run("git", "config", "user.name", "t")
	run(bd, "metrics", "off")
	run(bd, "init", "--prefix", "throwaway", "--skip-agents", "--skip-hooks", "--non-interactive", "--quiet")
	var where struct {
		BeadsDir string `json:"beads_dir"`
		Mode     string `json:"dolt_mode"`
	}
	if out := run(bd, "context", "--json"); json.Unmarshal([]byte(out), &where) != nil || where.Mode != "embedded" || !strings.HasPrefix(where.BeadsDir, root) {
		t.Fatalf("refusing to write: bd did not open the throwaway database: %s", out)
	}
	beadtest.Trust(t, SetTrust, root)
	runner, e := NewBoundCLIRunner(bd, root)
	if e != nil {
		t.Fatal(e)
	}
	r, ctx := runner.(CLIRunner), context.Background()
	must := func(e error) {
		t.Helper()
		if e != nil {
			t.Fatal(e)
		}
	}
	must(r.ProbeLedger(ctx))
	parent, e := r.Create(ctx, "parent", "d", "", "lane/peer-hire")
	must(e)
	must(r.CheckParent(ctx, parent))
	id, e := r.Create(ctx, "--unclaim", "--file=x", parent, "lane/peer-hire")
	must(e)
	must(r.Claim(ctx, id, "lane/peer-hire"))
	must(r.Release(ctx, id, "lane/peer-hire", "failed"))
	must(r.Claim(ctx, id, "ann/other"))
	if r.Release(ctx, id, "lane/peer-hire", "late") == nil {
		t.Fatal("took the bead from its new holder")
	}
	if r.Claim(ctx, id, "third/x") == nil {
		t.Fatal("the new holder lost the bead")
	}
	private := filepath.Join(outside, "private.txt")
	must(os.WriteFile(private, []byte("private words"), 0o600))
	must(r.Comment(ctx, id, "--file="+private))
	if shown := run(bd, "comments", id, "--json"); strings.Contains(shown, "private words") || !strings.Contains(shown, "--file=") {
		t.Fatalf("a comment was read as a flag: %s", shown)
	}
	must(r.Close(ctx, parent, "--force"))
}

func TestACommentIsNeverReadAsAFlag(t *testing.T) {
	root, e := filepath.EvalSymlinks(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	exe := fakecli.Install(t, t.TempDir(), "fake-bd", fakecli.Config{Responses: []fakecli.Response{fakecli.ForArg(2, "show", `[{"status":"in_progress","assignee":"a/x"}]`, 0)}})
	r, e := trustedRunner(t, exe, root)
	if e != nil {
		t.Fatal(e)
	}
	if e := r.Comment(context.Background(), "fixture-bead", "--file=/private"); e != nil {
		t.Fatal(e)
	}
	if e := r.Release(context.Background(), "fixture-bead", "a/x", "--file=/private"); e != nil {
		t.Fatal(e)
	}
}

func TestABeadIDThatIsAFlagNeverReachesBd(t *testing.T) {
	exe := fakecli.Install(t, t.TempDir(), "bd", fakecli.Config{Responses: []fakecli.Response{{Stdout: `{"id":"x-1"}`}}})
	t.Setenv("PATH", filepath.Dir(exe)+string(os.PathListSeparator)+os.Getenv("PATH"))
	var r CLIRunner
	ctx := context.Background()
	_, created := r.Create(ctx, "t", "d", "--force", "a/x")
	for name, e := range map[string]error{"create": created, "claim": r.Claim(ctx, "--force", "a/x"), "release": r.Release(ctx, "--force", "a/x", "c"), "comment": r.Comment(ctx, "--force", "c"), "close": r.Close(ctx, "--force", "r")} {
		if e == nil || e.Error() != "ledger_identity_invalid" {
			t.Errorf("%s = %v", name, e)
		}
	}
}
