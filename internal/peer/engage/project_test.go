package engage

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

type projectLauncher struct {
	*roleLauncher
	cannot bool
	own    bool
	newer  bool
	asked  bool
	now    string
	turns  []string
	views  []*project.View
	briefs []string
}

func (l *projectLauncher) CanReadProject() bool     { return !l.cannot }
func (l *projectLauncher) ReadsOnlyOwnFolder() bool { return l.own }
func (l *projectLauncher) Fence(request fence.Request) (fence.Profile, error) {
	l.asked = true
	return l.roleLauncher.Fence(request)
}

func (l *projectLauncher) UntestedVersionWarning() string {
	if l.newer && l.asked {
		return "peer has not tested its limits"
	}
	return ""
}

func (l *projectLauncher) ReadProject() bool      { return l.set(role.ReadProject) }
func (l *projectLauncher) CanLimitReads() bool    { return !l.cannot }
func (l *projectLauncher) LimitReads() bool       { return l.set(role.ReadWorktree) }
func (l *projectLauncher) CanLimitJobReads() bool { return !l.cannot }
func (l *projectLauncher) LimitJobReads() bool    { return l.set(role.ReadWorktree) }

func (l *projectLauncher) set(word string) bool {
	if !l.cannot {
		l.now = word
	}
	return !l.cannot
}

func (l *projectLauncher) ResetLimits() {
	l.roleLauncher.ResetLimits()
	l.now = "open"
}

func (l *projectLauncher) PreflightSignIn(_ context.Context, e *driver.Engagement) error {
	if l.now == role.ReadProject && (e.Project == nil || e.Fence == nil) {
		return errors.New("the sign-in check was not told which project this turn reads, or its limits")
	}
	return nil
}

func (l *projectLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	l.turns, l.views, l.briefs = append(l.turns, l.now), append(l.views, e.Project), append(l.briefs, brief)
	return l.roleLauncher.Invoke(ctx, e, brief)
}

func (l *projectLauncher) Resume(ctx context.Context, e *driver.Engagement, msg string) (*envelope.Envelope, error) {
	l.turns, l.views = append(l.turns, l.now), append(l.views, e.Project)
	return l.roleLauncher.Resume(ctx, e, msg)
}

func projectRepo(t *testing.T) string {
	t.Helper()
	repo, err := filepath.EvalSymlinks(gitTestRepo(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{".env", "sub/main.go"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(repo, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return repo
}

func TestWhatAnAskMayRead(t *testing.T) {
	repo := projectRepo(t)
	read := func(word string) map[string]string { return map[string]string{"read": word} }
	for name, tc := range map[string]struct {
		role, policy      map[string]string
		dir               string
		cannot, asks, own bool
		want, note        string
		refused           bool
	}{
		"nothing said":               {want: "project"},
		"role leaves it out":         {role: read(""), want: "project"},
		"left out, policy worktree":  {role: read(""), policy: read("worktree"), want: "worktree"},
		"left out, policy anything":  {role: read(""), policy: read("anything"), want: "open"},
		"from a subfolder":           {dir: "sub", want: "project"},
		"role says anything":         {role: read("anything"), want: "project", note: "only policy.yaml can widen"},
		"role says project":          {role: read("project"), want: "project"},
		"role says worktree":         {role: read("worktree"), want: "worktree"},
		"policy says anything":       {policy: read("anything"), want: "open"},
		"policy says worktree":       {policy: read("worktree"), want: "worktree"},
		"role narrower than policy":  {role: read("worktree"), policy: read("anything"), want: "worktree"},
		"policy narrower than role":  {role: read("project"), policy: read("worktree"), refused: true},
		"seat cannot":                {cannot: true, want: "open", note: "can read files outside it; it starts in this ask's own folder and is not shown your project, so attach the files it needs"},
		"seat is only asked to":      {asks: true, want: "open", note: "can read files outside it; it starts in this ask's own folder and is not shown your project, so attach the files it needs"},
		"seat stays in its folder":   {cannot: true, own: true, want: "open", note: "cannot open your project to it"},
		"seat cannot, role needs it": {cannot: true, role: read("project"), refused: true},
		"home folder":                {dir: "HOME", want: "worktree", note: "not the current folder: your home folder is inside it"},
	} {
		t.Run(name, func(t *testing.T) {
			opts, stderr := testOpts(t, "question"), &bytes.Buffer{}
			opts.Stderr, opts.BudgetGetenv = stderr, policyEnv(t, nil)
			if tc.policy != nil {
				opts.BudgetGetenv = policyEnv(t, tc.policy)
			} else if path, err := role.Dir(opts.BudgetGetenv); err != nil || os.Remove(filepath.Join(path, "policy.yaml")) != nil {
				t.Fatal("could not remove the policy", err)
			}
			if opts.ProjectDir = filepath.Join(repo, tc.dir); tc.dir == "HOME" {
				opts.ProjectDir = opts.BudgetGetenv("HOME")
			}
			if tc.role != nil {
				opts.Role = testRole(t, tc.role, "")
			}
			l := &projectLauncher{roleLauncher: newRoleLauncher(t), cannot: tc.cannot, own: tc.own}
			l.honour = map[fence.Slat]bool{fence.SlatFS: tc.asks}
			opts.Unfenced = tc.asks
			result, err := Ask(context.Background(), opts, l)
			if tc.refused {
				if err == nil || len(l.turns) != 0 {
					t.Fatalf("ran: %v err %v", l.turns, err)
				}
				return
			}
			if err != nil || !slices.Equal(l.turns, []string{tc.want}) {
				t.Fatalf("reads %v err %v, want %s", l.turns, err, tc.want)
			}
			if got := stderr.String(); !strings.Contains(got, tc.note) || tc.note == "" && strings.Contains(got, "read") {
				t.Errorf("notes %q, want %q", got, tc.note)
			}
			row, err := registry.Load(opts.RegistryRoot, result.EngagementID)
			if err != nil {
				t.Fatal(err)
			}
			view := l.views[0]
			if tc.want != "project" {
				if view != nil || row.Project != nil || strings.Contains(l.briefs[0], repo) {
					t.Errorf("an ask without the project was told about it: %+v %+v", view, row.Project)
				}
				return
			}
			if view == nil || view.Dir != repo || view.Git != filepath.Join(repo, ".git") || !slices.Contains(view.Hide, filepath.Join(repo, ".env")) {
				t.Fatalf("view %+v", view)
			}
			if row.ReadLimit != "project" || row.Project == nil || row.Project.Dir != repo || !strings.Contains(l.briefs[0], repo) {
				t.Errorf("row %q %+v brief %q", row.ReadLimit, row.Project, l.briefs[0])
			}
		})
	}
}

func TestAnAskThatStartsInACheckoutIsNotSaidToLackTheProject(t *testing.T) {
	repo := projectRepo(t)
	opts, stderr := testOpts(t, "question"), &bytes.Buffer{}
	opts.Stderr, opts.BudgetGetenv, opts.ProjectDir, opts.Workdir = stderr, policyEnv(t, map[string]string{"read": "project"}), repo, repo
	if path, err := role.Dir(opts.BudgetGetenv); err != nil || os.Remove(filepath.Join(path, "policy.yaml")) != nil {
		t.Fatal("could not remove the policy", err)
	}
	if _, err := Ask(t.Context(), opts, &projectLauncher{roleLauncher: newRoleLauncher(t), cannot: true}); err != nil {
		t.Fatal(err)
	}
	if got := stderr.String(); !strings.Contains(got, "can read files outside it") || strings.Contains(got, "not shown your project") {
		t.Errorf("notes %q", got)
	}
}

func TestAnUntestedSeatIsNotSaidToStayInItsFolder(t *testing.T) {
	repo := projectRepo(t)
	for newer, want := range map[bool]string{false: "it can read only this ask's own folder", true: "so it may read more"} {
		opts, stderr := testOpts(t, "question"), &bytes.Buffer{}
		opts.Stderr, opts.BudgetGetenv, opts.ProjectDir = stderr, policyEnv(t, map[string]string{"read": "project"}), repo
		path, err := role.Dir(opts.BudgetGetenv)
		if err != nil || os.Remove(filepath.Join(path, "policy.yaml")) != nil {
			t.Fatal("could not remove the policy", err)
		}
		l := &projectLauncher{roleLauncher: newRoleLauncher(t), cannot: true, own: true, newer: newer}
		if _, err := Ask(t.Context(), opts, l); err != nil {
			t.Fatal(err)
		}
		if got := stderr.String(); !strings.Contains(got, want) || newer && strings.Contains(got, "it can read only") {
			t.Errorf("newer %v: notes %q, want %q", newer, got, want)
		}
	}
}

func TestLaterTurnsKeepTheProject(t *testing.T) {
	repo := projectRepo(t)
	for name, tc := range map[string]struct {
		since       map[string]string
		start, want string
		role        *role.Role
	}{
		"same policy":                            {want: "project"},
		"policy widened since":                   {since: map[string]string{"read": "anything"}, want: "project"},
		"policy narrowed since":                  {since: map[string]string{"read": "worktree"}, want: "worktree"},
		"role left it out, policy widened since": {role: testRole(t, map[string]string{"read": ""}, ""), start: "worktree", since: map[string]string{"read": "anything"}, want: "worktree"},
	} {
		t.Run(name, func(t *testing.T) {
			opts := testOpts(t, "question")
			opts.Role = tc.role
			opts.BudgetGetenv, opts.ProjectDir = policyEnv(t, map[string]string{"read": cmp.Or(tc.start, "project")}), repo
			l := &projectLauncher{roleLauncher: newRoleLauncher(t)}
			minted, err := MintAsk(opts, l)
			if err != nil {
				t.Fatal(err)
			}
			key := filepath.Join(repo, "later.p12")
			if err := os.WriteFile(key, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			defer os.Remove(key)
			opts.ProjectDir = t.TempDir()
			if tc.since != nil {
				writePolicy(t, opts.BudgetGetenv, tc.since)
			}
			if _, err := ResumeAsk(context.Background(), minted.EngagementID, opts, l); err != nil {
				t.Fatal(err)
			}
			before := "before"
			if _, err := registry.Update(opts.RegistryRoot, minted.EngagementID, func(row *registry.Row) error {
				row.Continuation = &registry.ContinuationRef{Kind: "conversation", ID: &before, Scope: envelope.ScopeAnySession}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			nudge := testNudgeOptions(t.TempDir())
			nudge.RegistryRoot, nudge.BlobRoot, nudge.Getenv = opts.RegistryRoot, opts.BlobRoot, opts.BudgetGetenv
			nudge.ResolveLauncher = func(_, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
				return l, model, effort, nil
			}
			if _, err := Nudge(context.Background(), minted.EngagementID, "more", nudge); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(l.turns, []string{tc.want, tc.want}) {
				t.Fatalf("turns read %v, want %s", l.turns, tc.want)
			}
			for i, view := range l.views {
				if (view != nil) != (tc.want == "project") || view != nil && (view.Dir != repo || !slices.Contains(view.Hide, key)) {
					t.Errorf("turn %d: %+v", i, view)
				}
			}
		})
	}
}

func TestAHireKeepsItsReadsAsTheyWere(t *testing.T) {
	for word, want := range map[string]string{"": "open", "anything": "open", "project": "worktree", "worktree": "worktree"} {
		opts := testHireOptsWithResolvedBase(t, gitTestRepo(t))
		if word != "" {
			opts.Role = testRole(t, map[string]string{"read": word}, "")
		}
		l := &projectLauncher{roleLauncher: newRoleLauncher(t)}
		result, err := Hire(context.Background(), opts, l)
		if err != nil || !slices.Equal(l.turns, []string{want}) || l.views[0] != nil {
			t.Fatalf("%q: %v %v %v, want %s", word, l.turns, l.views, err, want)
		}
		row, err := registry.Load(opts.RegistryRoot, result.Voices[0].EngagementID)
		if err != nil || row.ReadLimit == role.ReadProject {
			t.Errorf("%q: recorded %q, %v", word, row.ReadLimit, err)
		}
	}
}

func TestRoleCheckSaysWhatAnAskReads(t *testing.T) {
	for _, tc := range []struct {
		cannot bool
		policy role.Limits
		want   string
	}{{want: "project"}, {cannot: true, want: "anything"}, {policy: role.Limits{"read": "anything"}, want: "anything"}} {
		l := &projectLauncher{roleLauncher: newRoleLauncher(t), cannot: tc.cannot}
		reach := LaunchReach("ask", l, testRole(t, nil, ""), tc.policy)
		if got := reach.Bounds["read"].Word; got != tc.want {
			t.Errorf("%+v: read is %q", tc, got)
		}
	}
	l := &projectLauncher{roleLauncher: newRoleLauncher(t)}
	l.honour = map[fence.Slat]bool{fence.SlatFS: true}
	if got := LaunchReach("ask", l, testRole(t, nil, ""), role.Limits{}).Bounds["read"].Word; got != "anything" {
		t.Errorf("a limit the seat cannot hold is reported as %q", got)
	}
}
