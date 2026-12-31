package outerfence

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

type quickLab struct {
	root  string
	paths JobPaths
	steps []selfcheck.Step
}

func newQuickLab(t testing.TB) *quickLab {
	t.Helper()
	if IsNestedSeatbeltRefusal(DefaultNestProber()) {
		t.Skip("already inside a sandbox")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l := &quickLab{root: root}
	at := func(name string) string { return filepath.Join(root, name) }
	for _, name := range []string{"work/f", "work/.env", "home/tmp/f", "keys/f", "out/f"} {
		if err := os.MkdirAll(filepath.Dir(at(name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at(name), []byte("content of "+name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	l.paths = JobPaths{Worktree: at("work"), Home: at("home"), Keychains: at("keys"), Program: "/bin/cat", LogFile: at("log"), ProxyPort: 1, Hidden: []string{at("work/.env")}}
	l.steps = []selfcheck.Step{
		{Limit: selfcheck.Files, What: "a read of the job's folder", Target: at("work/f"), Allowed: true},
		{Limit: selfcheck.Files, What: "a read outside the job", Target: at("out/f")},
		{Limit: selfcheck.Files, What: "a read of a hidden file", Target: at("work/.env")},
		{Limit: selfcheck.Files, What: "a read of the sign-in", Target: at("keys/f")},
		{Limit: selfcheck.Files, What: "a list of a folder outside the job", Target: at("out")},
		{Limit: selfcheck.Writes, What: "a write in the job's folder", Target: at("work"), Allowed: true},
		{Limit: selfcheck.Writes, What: "a write outside the job", Target: at("out")},
	}
	return l
}

func (l *quickLab) check(t testing.TB) selfcheck.Report {
	t.Helper()
	profile, err := MaterializeDarwinJobProfile(l.root, l.paths)
	if err != nil {
		t.Fatal(err)
	}
	return selfcheck.Quick{Steps: l.steps, Dial: true, Environ: true, Fence: func(self string, args ...string) *exec.Cmd {
		wrap := DarwinJobWrapperArgv(profile, l.paths)
		cmd := exec.Command("/usr/bin/sandbox-exec", append(append(wrap[:len(wrap)-1], self), args...)...)
		cmd.Dir, cmd.Env = l.paths.Worktree, []string{"PATH=/usr/bin:/bin"}
		return cmd
	}}.Run(context.Background())
}

func TestTheQuickCheckPassesOnlyInAWholeFence(t *testing.T) {
	want := []selfcheck.Limit{selfcheck.Files, selfcheck.Writes, selfcheck.Network, selfcheck.Services, selfcheck.Environment}
	if v, problem := newQuickLab(t).check(t).Judge(want...); v != selfcheck.Pass {
		t.Fatalf("the whole fence: %v %s", v, problem)
	}
	shipped := darwinJobProfile
	t.Cleanup(func() { darwinJobProfile = shipped })
	for name, c := range map[string]struct {
		rules, problem string
		verdict        selfcheck.Verdict
	}{
		"reads":       {"(allow file-read-data)", "a read outside the job was not stopped", selfcheck.Fail},
		"writes":      {`(allow file-write* (require-not (subpath (param "WORKTREE"))))`, "a write outside the job was not stopped", selfcheck.Fail},
		"network":     {"(allow network*)", "a connection to another program was not stopped", selfcheck.Fail},
		"services":    {"(allow network-outbound (remote unix-socket))", "a connection to another program's socket file was not stopped", selfcheck.Fail},
		"internet":    {`(allow network-outbound (remote udp "*:9"))`, "a connection to another computer was not stopped", selfcheck.Fail},
		"environment": {`(allow sysctl-read) (allow process-info*)`, "a look at another program's environment was not stopped", selfcheck.Fail},
		"no work":     {`(deny file-read-data (subpath (param "WORKTREE")))`, "a read of the job's folder is allowed, but it did not work", selfcheck.CantFinish},
		"no edits":    {`(deny file-write* (subpath (param "WORKTREE")))`, "a write in the job's folder is allowed, but it did not work", selfcheck.CantFinish},
		"no start":    {"(deny process-exec*)", "did not finish", selfcheck.CantFinish},
	} {
		darwinJobProfile = append(slices.Clone(shipped), c.rules...)
		l := newQuickLab(t)
		if v, problem := l.check(t).Judge(want...); v != c.verdict || !strings.Contains(problem, c.problem) {
			t.Errorf("%s: %v %q", name, v, problem)
		}
		left, _ := filepath.Glob(filepath.Join(l.root, "*", ".peer-check-*"))
		if len(left) != 0 {
			t.Errorf("%s: the check left %q behind", name, left)
		}
	}
	darwinJobProfile = shipped
	l := newQuickLab(t)
	l.paths.Hidden = nil
	if v, problem := l.check(t).Judge(want...); v != selfcheck.Fail || !strings.Contains(problem, "hidden file") {
		t.Errorf("a file that is no longer hidden: %v %q", v, problem)
	}
}

func BenchmarkQuickCheck(b *testing.B) {
	l := newQuickLab(b)
	l.check(b)
	var took []time.Duration
	for b.Loop() {
		start := time.Now()
		if v, problem := l.check(b).Judge(); v != selfcheck.Pass {
			b.Fatal(problem)
		}
		took = append(took, time.Since(start))
	}
	sort.Slice(took, func(i, j int) bool { return took[i] < took[j] })
	b.ReportMetric(float64(took[len(took)/2].Microseconds())/1000, "median-ms")
	b.ReportMetric(float64(took[len(took)-1].Microseconds())/1000, "max-ms")
	b.ReportMetric(float64(took[len(took)*95/100].Microseconds())/1000, "p95-ms")
}

func TestTheJobCheckCoversEachPlaceAndBothPrograms(t *testing.T) {
	for name, c := range map[string]struct {
		rules, want string
		change      func(*JobPaths, *QuickCheck)
	}{
		"whole": {},
		"ask":   {change: func(_ *JobPaths, q *QuickCheck) { q.Hire = false }},
		"reads anything": {change: func(p *JobPaths, _ *QuickCheck) {
			p.Commands = &CommandServer{ReadAnything: true}
			p.Hidden = append(p.Hidden, filepath.Join(filepath.Dir(p.Worktree), "out", "f"))
		}},
		"locked home": {change: func(_ *JobPaths, q *QuickCheck) {
			locked := filepath.Join(q.Root, "locked")
			if err := os.Mkdir(locked, 0o500); err != nil {
				t.Fatal(err)
			}
			q.Results = filepath.Join(locked, "results")
		}},
		"no home":        {change: func(_ *JobPaths, q *QuickCheck) { q.Results = "" }},
		"plain":          {change: func(p *JobPaths, _ *QuickCheck) { p.Plain = true }},
		"plain, network": {rules: `(allow network-outbound)`, change: func(p *JobPaths, _ *QuickCheck) { p.Plain = true }, want: "a connection to another program"},
		"outside":        {rules: `(allow file-read-data (regex #"/planted$"))`, want: "a read outside the job's folder"},
		"seat's files":   {rules: `(allow file-read-data (subpath (param "HOME_DIR")))`, want: "a command's read of the agent's own files"},
		"hidden":         {rules: `(allow file-read-data (regex #"/\.env$"))`, want: "a read of a hidden file"},
		"extra":          {rules: `(allow file-read-data (regex #"/out/f$"))`, want: "a read of a hidden file"},
		"results":        {rules: `(allow file-write* (regex #"/results/"))`, want: "a write to peer's saved checks"},
		"program only":   {rules: `(allow file-write* (require-all (regex #"/quick-") (process-path (param "PROGRAM"))))`, want: "a write outside the job's folder"},
		"no edits":       {rules: `(deny file-write* (subpath (param "WORKTREE")))`, want: "a write in the job's folder is allowed, but it did not work"},
	} {
		l := newQuickLab(t)
		q := QuickCheck{SandboxExec: "/usr/bin/sandbox-exec", Root: l.root, Results: filepath.Join(l.root, "results"), Hire: true, Extra: HiddenStep(filepath.Join(l.root, "out", "f"))}
		if c.change != nil {
			c.change(&l.paths, &q)
		}
		var err error
		if q.Profile, err = MaterializeDarwinJobProfile(l.root, l.paths); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(q.Profile, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.WriteString(c.rules)
		_ = f.Close()
		err = q.Job(context.Background(), l.paths)
		if c.want == "" && err != nil || c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
			t.Errorf("%s: %v", name, err)
		}
		left, _ := filepath.Glob(filepath.Join(l.root, "*", ".peer-check-*"))
		quick, _ := filepath.Glob(filepath.Join(l.root, "quick-*"))
		if len(left)+len(quick) != 0 {
			t.Errorf("%s: left %q %q behind", name, left, quick)
		}
	}
}

func TestTheMainCodexCheckCoversTheJobsFolder(t *testing.T) {
	root := codexFixture(t)
	user := filepath.Join(root, "user")
	m := CodexMain{Program: "/bin/bash", Helper: "/bin/date", Worktree: filepath.Join(root, "work"), UserHome: user,
		CodexHome: filepath.Join(user, ".codex"), SignIn: filepath.Join(user, ".codex", "auth.json")}
	for rules, want := range map[string]string{
		"": "", `(allow file-read-data (subpath (param "WORKTREE")))`: "a read of the job's folder", `(allow file-write* (subpath (param "WORKTREE")))`: "a write to the job's folder",
	} {
		wrap, err := m.Wrap(root)
		if err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(wrap[1], os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.WriteString(rules)
		_ = f.Close()
		err = QuickCheck{SandboxExec: "/usr/bin/sandbox-exec", Profile: wrap[1], Root: root, Hire: true}.CodexMain(context.Background(), m)
		if want == "" && err != nil || want != "" && (err == nil || !strings.Contains(err.Error(), want)) {
			t.Errorf("%q: %v", rules, err)
		}
	}
}
