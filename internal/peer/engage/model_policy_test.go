package engage

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

func setPolicy(t *testing.T, getenv func(string) string, text string) {
	t.Helper()
	dir, err := role.Dir(getenv)
	if err == nil {
		err = os.WriteFile(filepath.Join(dir, "policy.yaml"), []byte(text), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func TestPolicyCapsTheModelOfEveryLaunch(t *testing.T) {
	const cap, other = "model: {codex: [good]}\neffort: {codex: [high]}\n", "model: {codex: [another]}\n"
	t.Run("an ask, its worker and its follow-up", func(t *testing.T) {
		opts := testOpts(t, "question")
		opts.BudgetGetenv = policyEnv(t, nil)
		setPolicy(t, opts.BudgetGetenv, cap)
		for _, tc := range []struct{ model, effort, subject string }{{"bad", "high", "model"}, {"", "high", "model"}, {"good", "low", "effort"}} {
			opts.ModelRequested, opts.EffortRequested = tc.model, tc.effort
			launcher := newRoleLauncher(t)
			_, err := Ask(context.Background(), opts, launcher)
			wantRefusal(t, err, role.CodeModelOverPolicy, tc.subject)
			wantAbsent(t, opts.RegistryRoot, opts.BlobRoot, opts.ScratchRoot, opts.LogDir)
			if launcher.starts != 0 {
				t.Fatal("a refused ask started the peer")
			}
		}
		opts.ModelRequested, opts.EffortRequested = "good", "high"
		if _, err := Ask(context.Background(), opts, newRoleLauncher(t)); err != nil {
			t.Fatal(err)
		}
		minted, err := MintAsk(opts, newRoleLauncher(t))
		if err != nil {
			t.Fatal(err)
		}
		setPolicy(t, opts.BudgetGetenv, other)
		worker := newRoleLauncher(t)
		refused, err := ResumeAsk(context.Background(), minted.EngagementID, opts, worker)
		if err != nil || worker.starts != 0 || refused.Envelope.Status != envelope.StatusRefused || !strings.Contains(refused.Envelope.Error.Message, "allows another") {
			t.Fatalf("a worker started %d times under a policy changed since: %+v %v", worker.starts, refused, err)
		}
	})
	t.Run("a hire", func(t *testing.T) {
		opts := testHireOpts(t, gitTestRepo(t))
		opts.Getenv = policyEnv(t, nil)
		setPolicy(t, opts.Getenv, cap)
		opts.ModelRequested, opts.EffortRequested = "bad", "high"
		_, err := MintHire(context.Background(), opts, newRoleLauncher(t))
		wantRefusal(t, err, role.CodeModelOverPolicy, "model")
		wantAbsent(t, opts.RegistryRoot, opts.WorktreeRoot, opts.LogDir)
	})
	t.Run("a hire's judge", func(t *testing.T) {
		opts := testHireOpts(t, gitTestRepo(t))
		opts.Getenv, opts.Voices = policyEnv(t, nil), 2
		check := func(text string) error {
			setPolicy(t, opts.Getenv, text)
			_, err := checkHireLaunch(opts, newRoleLauncher(t))
			return err
		}
		wantRefusal(t, check("model: {claude: [opus]}\n"), role.CodeModelOverPolicy, "model")
		if err := check("model: {claude: [opus, sonnet]}\n"); err != nil {
			t.Error(err)
		}
		opts.JudgeChoice = &HireJudge{Seat: "claude", Model: "opus"}
		if err := check("model: {claude: [opus]}\n"); err != nil {
			t.Error(err)
		}
		if opts.Voices, opts.JudgeChoice = 1, nil; check("model: {claude: [opus]}\n") != nil {
			t.Error("a hire of one attempt has no judge to cap")
		}
	})
	t.Run("a follow-up", func(t *testing.T) {
		root := t.TempDir()
		opts := testNudgeOptions(root)
		id, workdir := "before", filepath.Join(root, "scratch")
		row := nudgeTestRow("eng_nudge_model", "codex", &registry.ContinuationRef{Kind: "conversation", ID: &id, Scope: envelope.ScopeAnySession}, &workdir)
		row.FenceRequest, row.ModelRequested, row.EffortRequested = DefaultAskRequest(), "good", "high"
		if err := registry.Create(opts.RegistryRoot, row); err != nil {
			t.Fatal(err)
		}
		launcher := newRoleLauncher(t)
		opts.ResolveLauncher = func(_, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
			return launcher, model, effort, nil
		}
		opts.Getenv = policyEnv(t, nil)
		setPolicy(t, opts.Getenv, other)
		_, err := Nudge(context.Background(), row.EngagementID, "go on", opts)
		wantRefusal(t, err, role.CodeModelOverPolicy, "model")
		if after, err := registry.Load(opts.RegistryRoot, row.EngagementID); err != nil || after.Turns != row.Turns || launcher.calls != 0 {
			t.Fatalf("a refused nudge changed the row: %+v %v", after, err)
		}
		setPolicy(t, opts.Getenv, cap)
		if _, err := Nudge(context.Background(), row.EngagementID, "go on", opts); err != nil || launcher.calls != 1 {
			t.Fatalf("a listed model: %v, %d calls", err, launcher.calls)
		}
	})
}

func TestABorrowedSearchFollowsThePolicysModels(t *testing.T) {
	works := func() (driver.Launcher, error) { return webLauncher(t, true), nil }
	searchSeatsFor(t, works, func() (driver.Launcher, error) { return nil, errors.New("not installed") })
	open := openSearchSeat
	openSearchSeat = func(name string) (driver.Launcher, string, string, error) {
		l, _, _, err := open(name)
		return l, "small", "", err
	}
	dir, err := role.Dir(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	setPolicy(t, os.Getenv, "model: {codex: [big]}\n")
	if _, err := findSearcher(); err == nil || !strings.Contains(err.Error(), "policy.yaml allows big") {
		t.Errorf("a helper outside the list was borrowed: %v", err)
	}
	setPolicy(t, os.Getenv, "model: {codex: [small]}\n")
	if _, err := findSearcher(); err != nil {
		t.Errorf("a listed helper: %v", err)
	}
}

func TestAPatternHoldsOnlyWhereReadsStayInTheProject(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("patterns do not work on native Windows")
	}
	repo := projectRepo(t)
	getenv := policyEnv(t, nil)
	for _, tc := range []struct {
		name, policy         string
		cannot, asked, hired bool
	}{
		{"no pattern", "hidden: {also: [~/keys]}\n", false, true, true},
		{"a name", "hidden: {also: [\"*.crt\"]}\n", false, true, true},
		{"a name, reads open", "read: anything\nhidden: {also: [\"*.crt\"]}\n", false, false, false},
		{"a name, reads kept", "read: project\nhidden: {also: [\"*.crt\"]}\n", false, true, true},
		{"a name, an agent that cannot", "hidden: {also: [\"*.crt\"]}\n", true, false, false},
		{"a folder, reads open", "read: anything\nhidden: {also: [\"~/keys/*.crt\"]}\n", false, true, true},
	} {
		setPolicy(t, getenv, tc.policy)
		asker := &projectLauncher{roleLauncher: newRoleLauncher(t), cannot: tc.cannot}
		_, askErr := checkAskLaunch(AskOptions{BudgetGetenv: getenv, ProjectDir: repo, Stderr: io.Discard, FenceRequest: DefaultAskRequest()}, hidingProject{asker})
		hirer := &jobLimitLauncher{readLimitLauncher: &readLimitLauncher{roleLauncher: newRoleLauncher(t), holds: !tc.cannot}}
		_, hireErr := checkHireLaunch(HireOptions{Getenv: getenv, RepoRoot: repo}, hidingJob{hirer})
		for verb, got := range map[string]struct {
			err  error
			runs bool
		}{"ask": {askErr, tc.asked}, "hire": {hireErr, tc.hired}} {
			var refusal *role.Refusal
			if refused := errors.As(got.err, &refusal) && refusal.Code == role.CodePolicyNotHeld; refused == got.runs || !refused && got.err != nil {
				t.Errorf("%s, %s: %v, want it to run=%t", tc.name, verb, got.err, got.runs)
			}
		}
	}
}

type hidingProject struct{ *projectLauncher }

func (hidingProject) HidesFiles() bool { return true }

type hidingJob struct{ *jobLimitLauncher }

func (hidingJob) HidesFiles() bool { return true }

func TestAHiddenFileIsNotAttached(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("patterns do not work on native Windows")
	}
	root := projectRepo(t)
	for _, name := range []string{"plain.txt", "k.crt", "store/a.txt"} {
		if err := errors.Join(os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o700), os.WriteFile(filepath.Join(root, name), []byte("x"), 0o600)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink("k.crt", filepath.Join(root, "alias.txt")); err != nil {
		t.Fatal(err)
	}
	getenv := policyEnv(t, nil)
	for _, name := range []string{"HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(name, getenv(name))
	}
	setPolicy(t, getenv, "hidden: {also: [\"*.crt\", '"+filepath.Join(root, "store")+"']}\n")
	for name, entry := range map[string]string{"plain.txt": "", "k.crt": "*.crt", "alias.txt": "*.crt", "store/a.txt": "store"} {
		_, attached := FreezeAttachments([]string{name}, root, root)
		for how, err := range map[string]error{"attached": attached, "in a review": CheckReviewPaths(root, []string{"sub/main.go", name})} {
			if name == "alias.txt" && how == "in a review" {
				continue
			}
			if refused := err != nil && strings.Contains(err.Error(), "policy.yaml"); refused != (entry != "") || refused && !strings.Contains(err.Error(), entry) {
				t.Errorf("%s %s: %v", name, how, err)
			}
		}
	}
}
