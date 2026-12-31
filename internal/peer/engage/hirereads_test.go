package engage

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

type buildLauncher struct {
	*projectLauncher
	prints []string
	also   [][]string
	closed [][]string
	warns  []envelope.Warning
}

func (l *buildLauncher) turn(e *driver.Engagement) {
	l.also, l.closed = append(l.also, e.ReadAlso), append(l.closed, e.CloseAlso)
	if e.CommandOutput != nil {
		for _, text := range l.prints {
			e.CommandOutput(text)
		}
	}
}

func (l *buildLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	l.turn(e)
	env, err := l.projectLauncher.Invoke(ctx, e, brief)
	before := "before"
	env.Continuation = envelope.Continuation{Kind: "conversation", ID: &before, Scope: envelope.ScopeAnySession}
	env.Warnings = append(env.Warnings, l.warns...)
	return env, err
}

func (l *buildLauncher) Resume(ctx context.Context, e *driver.Engagement, msg string) (*envelope.Envelope, error) {
	l.turn(e)
	return l.projectLauncher.Resume(ctx, e, msg)
}

func (l *buildLauncher) HidesFiles() bool { return true }

func newBuildLauncher(t *testing.T) *buildLauncher {
	return &buildLauncher{projectLauncher: &projectLauncher{roleLauncher: newRoleLauncher(t)}}
}

func buildHire(t *testing.T, policy string) (opts HireOptions, home string, said *bytes.Buffer) {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if home = filepath.Join(home, "Ann Example"); os.Mkdir(home, 0o700) != nil {
		t.Fatal("no home folder")
	}
	checkout := filepath.Join(home, "app")
	if err := os.Rename(gitTestRepo(t), checkout); err != nil {
		t.Fatal(err)
	}
	said = &bytes.Buffer{}
	opts = testHireOptsWithResolvedBase(t, checkout)
	opts.Stderr = said
	opts.Getenv = func(name string) string {
		return map[string]string{"HOME": home, "USERPROFILE": home, "XDG_CONFIG_HOME": filepath.Join(home, ".config"), "APPDATA": filepath.Join(home, ".config")}[name]
	}
	if policy != "" {
		setHirePolicy(t, opts.Getenv, policy)
	}
	return opts, home, said
}

func setHirePolicy(t *testing.T, getenv func(string) string, text string) {
	t.Helper()
	dir, err := role.Dir(getenv)
	if err != nil {
		t.Fatal(err)
	}
	plant(t, filepath.Join(dir, "policy.yaml"), text)
}

func gitForReads(t *testing.T, dir string, args ...string) {
	t.Helper()
	gitOutputForHarvest(t, dir, append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
}

func skipWithoutPatterns(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("policy.yaml takes no patterns on native Windows")
	}
}

func plant(t *testing.T, path, text string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAHireReadsItsWorktreeAndWhatBuildsNeed(t *testing.T) {
	wide := func(byCaller bool) *role.Role {
		r := testRole(t, map[string]string{"write": "worktree", "net": "none", "services": "none"}, "")
		r.ByCaller = byCaller
		return r
	}
	for name, tc := range map[string]struct {
		role           *role.Role
		policy         string
		cannot, weak   bool
		unfenced       bool
		recorded, note string
		grant          string
	}{
		"nothing stated":              {recorded: role.ReadBuild, grant: role.ReadBuild},
		"another limit stated":        {policy: "secrets: none\n", recorded: role.ReadBuild, grant: role.ReadBuild},
		"a policy that opens reads":   {policy: "read: anything\n", grant: "anything"},
		"a saved role that opens":     {role: wide(false), grant: "anything"},
		"an agent's role that opens":  {role: wide(true), recorded: role.ReadBuild, grant: role.ReadBuild, note: "an agent wrote it"},
		"a role that says worktree":   {role: testRole(t, map[string]string{"read": role.ReadWorktree}, ""), recorded: role.ReadWorktree, grant: role.ReadWorktree},
		"a policy that says project":  {policy: "read: project\n", recorded: role.ReadWorktree, grant: role.ReadWorktree},
		"an agent that cannot":        {cannot: true, grant: "anything", note: "can read your other files too"},
		"an agent with no tested one": {weak: true, note: "can read your other files too"},
	} {
		t.Run(name, func(t *testing.T) {
			opts, _, said := buildHire(t, tc.policy)
			opts.Role = tc.role
			module := plant(t, filepath.Join(opts.RepoRoot, "node_modules", "a", "index.js"), "")
			l := newBuildLauncher(t)
			l.cannot = tc.cannot
			if tc.weak {
				l.honour = map[fence.Slat]bool{fence.SlatFS: true}
			}
			result, err := Hire(context.Background(), opts, l)
			if err != nil {
				t.Fatal(err)
			}
			row, err := registry.Load(opts.RegistryRoot, result.Voices[0].EngagementID)
			if err != nil || row.ReadLimit != tc.recorded || row.Grant["read"] != tc.grant {
				t.Errorf("recorded %q, grant %q, %v", row.ReadLimit, row.Grant["read"], err)
			}
			if tc.note == "" && strings.Contains(said.String(), "read") || !strings.Contains(said.String(), tc.note) {
				t.Errorf("printed %q", said)
			}
			if result.Voices[0].Refused {
				return
			}
			if limited := l.turns[0] == role.ReadWorktree; limited != (tc.recorded != "") {
				t.Errorf("the agent ran with %q", l.turns[0])
			}
			opened := slices.ContainsFunc(l.also[0], func(dir string) bool { return jobplaces.Within(module, dir) })
			if usual := tc.recorded == role.ReadBuild; opened != usual || strings.Contains(l.briefs[0], buildBrief) != usual {
				t.Errorf("opened %q, brief %q", l.also[0], l.briefs[0])
			}
		})
	}
}

func TestHireReadsOpensAFolderAndNothingHidden(t *testing.T) {
	skipWithoutPatterns(t)
	opts, home, said := buildHire(t, "hidden: {also: [~/vault, ~/.nvm, '*.pem']}\nhire_reads: [~/lib, ~/vault/x, ~/keys, ~/gone, ~/up, ~/app/node_modules, ~/repo]\n")
	plant(t, filepath.Join(home, "repo", "a.pem"), "")
	for _, args := range [][]string{{"init", "-q"}, {"add", "."}, {"commit", "-qm", "add"}, {"rm", "-q", "a.pem"}, {"commit", "-qm", "remove"}} {
		gitForReads(t, filepath.Join(home, "repo"), args...)
	}
	for _, name := range []string{"lib/a.h", "vault/x/y", "keys/a.pem", "app/node_modules/m/test.pem", "app/venv/x", ".nvm/x", ".rbenv/x"} {
		plant(t, filepath.Join(home, name), "")
	}
	if err := os.Symlink(home, filepath.Join(home, "up")); err != nil {
		t.Skip(err)
	}
	l := newBuildLauncher(t)
	result, err := Hire(context.Background(), opts, l)
	if err != nil || len(l.also) != 1 {
		t.Fatalf("%v, %d turns: %s", err, len(l.also), said)
	}
	for name, want := range map[string]bool{"lib/a.h": true, "app/venv/x": true, ".rbenv/x": true, ".nvm/x": false, "vault/x/y": false, "keys/a.pem": false, "app/node_modules/m/test.pem": false, "x": false} {
		if got := slices.ContainsFunc(l.also[0], func(dir string) bool { return jobplaces.Within(filepath.Join(home, name), dir) }); got != want {
			t.Errorf("%s open=%v in %q", name, got, l.also[0])
		}
	}
	for _, want := range []string{"~/vault/x stays closed: it is inside", "~/keys stays closed: policy.yaml hides", "~/repo stays closed: policy.yaml hides a.pem, which Git history there holds", "~/gone stays closed: it does not exist", "~/up stays closed: it holds your whole home folder", "node_modules stays closed to this hire"} {
		if !strings.Contains(said.String(), want) {
			t.Errorf("did not say %q in %q", want, said)
		}
	}
	row, err := registry.Load(opts.RegistryRoot, result.Voices[0].EngagementID)
	if err != nil || !slices.Equal(row.HireReads, []string{"~/lib"}) {
		t.Errorf("recorded %q, %v", row.HireReads, err)
	}
}

func TestAFollowUpSeesWhatThePolicyOpenedSince(t *testing.T) {
	for name, tc := range map[string]struct {
		policy, was, want string
		opens             bool
		widest            string
	}{
		"a folder":          {policy: "hire_reads: [~/lib]\n", was: role.ReadBuild, want: role.ReadWorktree, opens: true, widest: role.ReadBuild},
		"everything":        {policy: "read: anything\n", was: role.ReadBuild, want: "open", widest: "anything"},
		"nothing":           {policy: "read: worktree\n", was: role.ReadBuild, want: role.ReadWorktree},
		"a hire from v1.0":  {was: "", want: "open"},
		"a hire kept in it": {was: role.ReadWorktree, want: role.ReadWorktree},
	} {
		t.Run(name, func(t *testing.T) {
			opts, home, _ := buildHire(t, "")
			lib := filepath.Dir(plant(t, filepath.Join(home, "lib", "a.h"), ""))
			l := newBuildLauncher(t)
			result, err := Hire(context.Background(), opts, l)
			if err != nil {
				t.Fatal(err)
			}
			id := result.Voices[0].EngagementID
			before := "before"
			if _, err := registry.Update(opts.RegistryRoot, id, func(row *registry.Row) error {
				row.ReadLimit = tc.was
				row.Continuation = &registry.ContinuationRef{Kind: "conversation", ID: &before, Scope: envelope.ScopeAnySession}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			setHirePolicy(t, opts.Getenv, tc.policy+"secrets: anything\n")
			nudge := testNudgeOptions(t.TempDir())
			nudge.RegistryRoot, nudge.BlobRoot, nudge.EnvelopeRoot, nudge.RepoRoot, nudge.Getenv = opts.RegistryRoot, opts.BlobRoot, opts.EnvelopeRoot, opts.RepoRoot, opts.Getenv
			nudge.ResolveLauncher = func(_, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
				return l, model, effort, nil
			}
			if _, err := Nudge(context.Background(), id, "more", nudge); err != nil {
				t.Fatal(err)
			}
			if got := l.turns[1]; got != tc.want || slices.Contains(l.also[1], lib) != tc.opens {
				t.Errorf("read %q, opened %q", got, l.also[1])
			}
			row, err := registry.Load(opts.RegistryRoot, id)
			if err != nil {
				t.Fatal(err)
			}
			widest := row.Grant["read"]
			if row.Widest != nil {
				widest = row.Widest.Grant["read"]
			}
			if row.Grant["read"] != role.ReadBuild || tc.widest != "" && widest != tc.widest {
				t.Errorf("the record says %q at first and %q at most, want %q", row.Grant["read"], widest, tc.widest)
			}
		})
	}
}

func TestAHireSaysWhichPathWasClosed(t *testing.T) {
	opts, home, _ := buildHire(t, "")
	plant(t, filepath.Join(home, "lib", "a.h"), "")
	plant(t, filepath.Join(home, ".ssh", "id"), "")
	plant(t, filepath.Join(home, "note"), "")
	plant(t, filepath.Join(home, ".m2", "repository", "x"), "")
	plant(t, filepath.Join(opts.RepoRoot, "packages", "one", "index.js"), "")
	if err := os.MkdirAll(filepath.Join(opts.RepoRoot, "node_modules", "@x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../../packages/one", filepath.Join(opts.RepoRoot, "node_modules", "@x", "one")); err != nil {
		t.Skip(err)
	}
	l := newBuildLauncher(t)
	l.prints = []string{
		"found " + home + "/app/README.md\ncat: " + home + "/lib/a.h: No such file or directory\n",
		"cat: ~/note: Operation not permitted\ncat: " + home + "/.ssh/id: Permission denied\n",
		"cat: " + home + "/typo: No such file or directory\nmkdir: " + home + "/.m2/repository/x: Permission denied\n",
		"Error: Cannot find module '@x/one'\nError: Cannot find module 'left-pad'\n",
	}
	result, err := Hire(context.Background(), opts, l)
	if err != nil {
		t.Fatal(err)
	}
	var said []string
	for _, w := range result.Voices[0].Envelope.Warnings {
		if w.Code == envelope.WarningCodeReadsClosed {
			said = append(said, w.Message)
		}
	}
	id := result.Voices[0].EngagementID
	want := []string{
		"This hire could not load @x/one: node_modules links to that package's folder in your checkout, which is closed to a hire. Install the packages inside the worktree, for example with `npm ci --offline`, so that the links lead to its own copy.",
		"The hire asked for ~/lib/a.h, ~/note, which is closed: a hire reads only its worktree, the Git history, installed programs, package caches and the project's installed dependencies. These paths come from what its commands printed, so check that the task needs them. " +
			"If it does, `hire_reads: [~/lib, ~/note]` in ~/.config/peerrobots/policy.yaml opens them, and `peer nudge " + id + "` continues.",
	}
	if !slices.Equal(said, want) {
		t.Errorf("said\n%s\nwant\n%s", strings.Join(said, "\n"), strings.Join(want, "\n"))
	}
}

func TestAHireWhoseEditsWereRefusedIsNotToldToOpenFiles(t *testing.T) {
	opts, home, _ := buildHire(t, "")
	plant(t, filepath.Join(home, "note"), "x")
	l := newBuildLauncher(t)
	l.prints = []string{"cat: " + home + "/note: Operation not permitted\n"}
	for _, refused := range []bool{false, true} {
		if refused {
			l.warns = []envelope.Warning{{Code: envelope.WarningCodeEditsRefused, Message: "refused"}}
		}
		result, err := Hire(context.Background(), opts, l)
		if err != nil {
			t.Fatal(err)
		}
		hinted := slices.ContainsFunc(result.Voices[0].Envelope.Warnings, func(w envelope.Warning) bool { return w.Code == envelope.WarningCodeReadsClosed })
		if hinted == refused {
			t.Errorf("edits refused %t: told to open a file %t", refused, hinted)
		}
	}
}

func TestAHiresOpenedFoldersKeepTheirSignInsClosed(t *testing.T) {
	opts, home, said := buildHire(t, "hire_reads: [~/lib, ~/.npm-global/etc/npmrc]\n")
	closed := []string{"app/.venv/pip.conf", ".pyenv/versions/3.11.4/pip.conf", "miniconda3/envs/one/pip.conf", "miniconda3/envs/one/.condarc", ".nvm/versions/node/v22/etc/npmrc", "lib/.npmrc"}
	for _, name := range append(slices.Clone(closed), ".npm-global/etc/npmrc", "app/.venv/x", "lib/.env") {
		plant(t, filepath.Join(home, name), "//registry.example/:_authToken=made-up")
	}
	l := newBuildLauncher(t)
	if _, err := Hire(context.Background(), opts, l); err != nil || len(l.closed) != 1 {
		t.Fatalf("%v, %d turns: %s", err, len(l.closed), said)
	}
	var want []string
	for _, name := range closed {
		path := filepath.Join(home, name)
		want = append(want, path)
		if !slices.ContainsFunc(l.also[0], func(dir string) bool { return jobplaces.Within(path, dir) }) {
			t.Errorf("the control failed: %s is in no opened folder", name)
		}
	}
	got := slices.DeleteFunc(slices.Clone(l.closed[0]), func(path string) bool { return !jobplaces.Within(path, home) })
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("closed\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestAChildOfAHireMayNotReadMore(t *testing.T) {
	caller := role.UnstatedLimits()
	caller["read"] = role.ReadBuild
	l := newBuildLauncher(t)
	for name, tc := range map[string]struct {
		verb string
		role *role.Role
		want bool
	}{
		"an ask":                    {verb: "ask", want: true},
		"a hire":                    {verb: "hire", want: true},
		"a role that opens reads":   {verb: "hire", role: testRole(t, map[string]string{"write": "worktree", "net": "none", "services": "none"}, "")},
		"a role kept to its folder": {verb: "hire", role: testRole(t, map[string]string{"read": role.ReadWorktree, "write": "worktree", "net": "none", "services": "none"}, ""), want: true},
	} {
		refusal := role.CheckFor(tc.role, nil, caller, LaunchReach(tc.verb, l, tc.role, nil, caller))
		if (refusal == nil) != tc.want {
			t.Errorf("%s: %v", name, refusal)
		}
	}
}

func TestAHireIsRefusedWhenALenderHoldsAHiddenFile(t *testing.T) {
	skipWithoutPatterns(t)
	for policy, refused := range map[string]bool{"hidden: {also: ['*.pem']}\n": true, "hidden: {also: ['*.none']}\n": false} {
		opts, home, _ := buildHire(t, policy+"hire_reads: ['~/app/.git/objects']\n")
		lender := opts.RepoRoot
		gitForReads(t, lender, "checkout", "-q", "-b", "side")
		plant(t, filepath.Join(lender, "k.pem"), "k")
		gitForReads(t, lender, "add", ".")
		gitForReads(t, lender, "commit", "-qm", "side")
		gitForReads(t, lender, "checkout", "-q", "-")
		clone := filepath.Join(home, "clone")
		gitForReads(t, home, "clone", "-q", "--shared", "--single-branch", lender, clone)
		getenv, stderr := opts.Getenv, opts.Stderr
		opts = testHireOptsWithResolvedBase(t, clone)
		opts.Getenv, opts.Stderr = getenv, stderr
		_, err := checkHireLaunch(opts, newBuildLauncher(t))
		if got := err != nil && strings.Contains(err.Error(), "k.pem"); got != refused || !refused && err != nil {
			t.Errorf("%s: %v, want refused=%v", policy, err, refused)
		}
	}
}

func TestPromiseAHireDoesNotFollowGitIntoAnotherRepository(t *testing.T) {
	for policy, refused := range map[string]bool{"": true, "hire_reads: ['~/app']\n": false, "read: worktree\n": true, "read: anything\n": false} {
		opts, home, _ := buildHire(t, policy)
		clone := filepath.Join(home, "clone")
		gitForReads(t, home, "clone", "-q", "--shared", opts.RepoRoot, clone)
		tree := filepath.Join(home, "tree")
		gitForReads(t, opts.RepoRoot, "worktree", "add", "-q", tree)
		for _, dir := range []string{opts.RepoRoot, tree, clone} {
			next := testHireOptsWithResolvedBase(t, dir)
			next.Getenv, next.Stderr = opts.Getenv, opts.Stderr
			_, err := checkHireLaunch(next, newBuildLauncher(t))
			if want := refused && dir == clone; (err != nil) != want || want && !strings.Contains(err.Error(), "hire_reads: [") {
				t.Errorf("%q in %s: %v, want refused=%v", policy, dir, err, want)
			}
		}
	}
}

func TestAHireThatCannotOpenBorrowedObjectsDoesNotStart(t *testing.T) {
	opts, home, _ := buildHire(t, "hire_reads: ['~/app']\n")
	clone := filepath.Join(home, "clone")
	gitForReads(t, home, "clone", "-q", "--shared", opts.RepoRoot, clone)
	for _, dir := range []string{opts.RepoRoot, clone} {
		for _, kept := range []bool{false, true} {
			next := testHireOptsWithResolvedBase(t, dir)
			next.Getenv, next.Stderr = opts.Getenv, opts.Stderr
			if kept {
				next.Role = &role.Role{Name: "kept", Limits: map[string]string{"read": role.ReadWorktree}}
			}
			_, err := checkHireLaunch(next, newBuildLauncher(t))
			if want := kept && dir == clone; (err != nil) != want || want && !strings.Contains(err.Error(), "read: worktree") {
				t.Errorf("%s, kept to its worktree %t: %v", dir, kept, err)
			}
		}
	}
}

func TestAHireThatBorrowsFromAHiddenFolderDoesNotStart(t *testing.T) {
	for policy, refused := range map[string]bool{"hire_reads: ['~/app']\n": false, "hidden: {also: ['~/app']}\nhire_reads: ['~/app']\n": true} {
		opts, home, _ := buildHire(t, policy)
		clone := filepath.Join(home, "clone")
		gitForReads(t, home, "clone", "-q", "--shared", opts.RepoRoot, clone)
		next := testHireOptsWithResolvedBase(t, clone)
		next.Getenv, next.Stderr = opts.Getenv, opts.Stderr
		_, err := checkHireLaunch(next, newBuildLauncher(t))
		if (err != nil) != refused || refused && !strings.Contains(err.Error(), "hidden.open") {
			t.Errorf("%q: %v", policy, err)
		}
	}
}

func TestTheRecordKeepsTheMostThatAnyTurnHad(t *testing.T) {
	held := func(e fence.Enforcement) fence.Profile {
		return fence.Profile{fence.SlatFS: {Mode: "worktree", Enforcement: e}, fence.SlatServices: {Mode: "deny", Enforcement: e}}
	}
	turn := func(read string, e fence.Enforcement, places ...string) turnReach {
		return turnReach{reach: role.Reach{Bounds: map[string]role.Bound{"read": {Word: read}}}, granted: held(e), hireReads: places}
	}
	first := turn(role.ReadBuild, fence.Enforced, "~/a")
	row := &registry.Row{Grant: first.reach.Grant(), Fence: first.granted}
	first.saveTo(row)
	if row.Widest != nil {
		t.Fatalf("one turn: %+v", row.Widest)
	}
	turn("anything", fence.Honor, "~/b").saveTo(row)
	turn(role.ReadWorktree, fence.Enforced).saveTo(row)
	w := row.Widest
	if w == nil || w.Grant["read"] != "anything" || !slices.Contains(w.NotHeld, "services") || !slices.Equal(w.HireReads, []string{"~/a", "~/b"}) || row.HireReads != nil || row.Grant["read"] != role.ReadBuild {
		t.Fatalf("widest %+v, row %q %q", w, row.HireReads, row.Grant)
	}
}
