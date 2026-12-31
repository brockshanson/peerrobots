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
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

type hidingLauncher struct {
	*roleLauncher
	hides bool
}

func (l hidingLauncher) HidesFiles() bool { return l.hides }

func TestHiddenFilesAreCheckedBeforeALaunch(t *testing.T) {
	home := t.TempDir()
	inside := filepath.Join(home, ".aws", "job")
	if err := os.MkdirAll(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	getenv := func(k string) string {
		return map[string]string{"HOME": home, "USERPROFILE": home, "XDG_CONFIG_HOME": filepath.Join(home, "cfg")}[k]
	}
	dir, err := role.Dir(getenv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, policy, folder string
		hides                bool
		want                 string
	}{
		{"plain", "", home, false, ""},
		{"job inside a hidden place", "", inside, true, role.CodeFolderHidden},
		{"job inside an opened place", "hidden: {open: [~/.aws]}\n", inside, true, ""},
		{"more places, seat hides", "hidden: {also: [~/keys]}\n", home, true, ""},
		{"more places, seat cannot hide", "hidden: {also: [~/keys]}\n", home, false, role.CodePolicyNotHeld},
	} {
		if err := os.WriteFile(filepath.Join(dir, "policy.yaml"), []byte(tc.policy), 0o600); err != nil {
			t.Fatal(err)
		}
		if tc.policy == "" {
			if err := os.Remove(filepath.Join(dir, "policy.yaml")); err != nil {
				t.Fatal(err)
			}
		}
		launcher := hidingLauncher{newRoleLauncher(t), tc.hides}
		_, askErr := checkAskLaunch(AskOptions{BudgetGetenv: getenv, Workdir: tc.folder}, launcher)
		_, hireErr := checkHireLaunch(HireOptions{Getenv: getenv, RepoRoot: tc.folder}, launcher)
		for verb, err := range map[string]error{"ask": askErr, "hire": hireErr} {
			got := ""
			var refusal *role.Refusal
			if errors.As(err, &refusal) {
				got = refusal.Code
			} else if err != nil {
				got = err.Error()
			}
			if got != tc.want {
				t.Errorf("%s, %s: %q, want %q", tc.name, verb, got, tc.want)
			}
		}
	}
}

type mountLauncher struct {
	hidingLauncher
	mounts bool
}

func (l mountLauncher) HidesWithMounts() bool { return l.mounts }

func TestAJobInsideACoveredFolderIsRefused(t *testing.T) {
	home := t.TempDir()
	folder := filepath.Join(home, ".claude", "job")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	files, err := hidden.Load(func(k string) string {
		return map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "cfg")}[k]
	}, "linux")
	if err != nil {
		t.Fatal(err)
	}
	for _, mounts := range []bool{true, false} {
		err := launchRules{hidden: files}.checkHidden("ask", mountLauncher{hidingLauncher{newRoleLauncher(t), true}, mounts}, folder)
		var refusal *role.Refusal
		if refused := errors.As(err, &refusal) && refusal.Code == role.CodeFolderHidden; refused != mounts || !mounts && err != nil {
			t.Errorf("mounts %v: %v", mounts, err)
		}
	}
}

type untestedLauncher struct{ hidingLauncher }

func (l untestedLauncher) Fence(req fence.Request) (fence.Profile, error) {
	granted, err := l.hidingLauncher.Fence(req)
	fs := granted[fence.SlatFS]
	fs.Enforcement, fs.HonorReason = fence.Honor, fence.ReasonUnmeasured
	granted[fence.SlatFS] = fs
	return granted, err
}

func TestAnUntestedVersionCannotHoldAnAddedHiddenPlace(t *testing.T) {
	home := t.TempDir()
	getenv := func(k string) string {
		return map[string]string{"HOME": home, "USERPROFILE": home, "XDG_CONFIG_HOME": filepath.Join(home, "cfg")}[k]
	}
	dir, err := role.Dir(getenv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	launcher := untestedLauncher{hidingLauncher{newRoleLauncher(t), true}}
	for text, want := range map[string]string{"hidden: {also: [~/keys]}\n": role.CodePolicyNotHeld, "hidden: {open: [~/.npmrc]}\n": ""} {
		if err := os.WriteFile(filepath.Join(dir, "policy.yaml"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		_, askErr := checkAskLaunch(AskOptions{BudgetGetenv: getenv}, launcher)
		_, hireErr := checkHireLaunch(HireOptions{Getenv: getenv, RepoRoot: home}, launcher)
		for verb, err := range map[string]error{"ask": askErr, "hire": hireErr} {
			got := ""
			var refusal *role.Refusal
			if errors.As(err, &refusal) {
				got = refusal.Code
			}
			if got != want {
				t.Errorf("%s with %q: %v, want %q", verb, text, err, want)
			}
		}
	}
}

func TestAnAskWhoseScratchFolderIsHiddenIsRefused(t *testing.T) {
	opts := testOpts(t, "question")
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	opts.BudgetGetenv = func(k string) string {
		return map[string]string{"HOME": home, "USERPROFILE": home, "XDG_CONFIG_HOME": filepath.Join(home, "cfg")}[k]
	}
	launcher := hidingLauncher{newRoleLauncher(t), true}
	opts.ScratchRoot = filepath.Join(home, ".aws", "scratch")
	if err := os.Mkdir(filepath.Join(home, ".aws"), 0o700); err != nil {
		t.Fatal(err)
	}
	res, err := Ask(context.Background(), opts, launcher)
	if err != nil || !res.Refused || res.Envelope.Error == nil || res.Envelope.Error.Code != role.CodeFolderHidden || launcher.starts != 0 {
		t.Fatalf("started %d times, result %+v, err %v", launcher.starts, res, err)
	}
	opts.ScratchRoot = filepath.Join(home, "scratch")
	if _, err := Ask(context.Background(), opts, launcher); err != nil || launcher.starts != 1 {
		t.Fatalf("the control started %d times, err %v", launcher.starts, err)
	}
}

func TestAFollowUpIsRefusedWhenItsOwnFolderHoldsAHiddenFile(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	getenv := policyEnv(t, nil)
	dir, err := role.Dir(getenv)
	if err != nil {
		t.Fatal(err)
	}
	policy := filepath.Join(dir, "policy.yaml")
	folder := filepath.Join(root, "eng_own")
	if err := errors.Join(os.MkdirAll(dir, 0o700), os.Mkdir(folder, 0o700)); err != nil {
		t.Fatal(err)
	}
	noLink := os.Symlink(root, filepath.Join(root, "link"))
	if noLink != nil && runtime.GOOS != "windows" {
		t.Fatal(noLink)
	}
	if err := os.WriteFile(filepath.Join(folder, "Made.CRT"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	launcher := hidingLauncher{newRoleLauncher(t), true}
	for _, tc := range []struct {
		name, verb, id, also string
		refused              bool
	}{
		{"a hire", "hire", "eng_other", filepath.Join(folder, "keep", "secret"), true},
		{"a hire, named through a link", "hire", "eng_other", filepath.Join(root, "link", "eng_own", "secret"), true},
		{"an ask in its own folder", "ask", "eng_own", filepath.Join(folder, "secret"), true},
		{"an ask in the person's folder", "ask", "eng_other", filepath.Join(folder, "secret"), false},
		{"a file beside it", "hire", "eng_other", filepath.Join(root, "eng_own.secret"), false},
		{"a pattern", "ask", "eng_own", root + "/**/*.crt", true},
		{"a pattern, named through a link", "ask", "eng_own", root + "/link/*/*.crt", true},
		{"a pattern without a match", "ask", "eng_own", root + "/**/*.jwk", false},
	} {
		if runtime.GOOS == "windows" && strings.Contains(tc.name, "pattern") {
			continue
		}
		if noLink != nil && strings.Contains(tc.name, "link") {
			continue
		}
		if err := os.WriteFile(policy, []byte("hidden: {also: ['"+tc.also+"']}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		opts := testNudgeOptions(t.TempDir())
		id := "before"
		row := nudgeTestRow(tc.id, "codex", &registry.ContinuationRef{Kind: "conversation", ID: &id, Scope: envelope.ScopeAnySession}, &folder)
		row.FenceRequest = DefaultAskRequest()
		if err := registry.Create(opts.RegistryRoot, row); err != nil {
			t.Fatal(err)
		}
		opts.Getenv = getenv
		opts.ResolveLauncher = func(_, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
			return launcher, model, effort, nil
		}
		row.Verb = tc.verb
		_, background := recheckLaunch(getenv, row, launcher, root)
		errs := []error{background}
		if tc.verb == "ask" {
			before := launcher.calls
			_, followUp := Nudge(context.Background(), row.EngagementID, "go on", opts)
			if (launcher.calls > before) == tc.refused {
				t.Errorf("%s: the seat ran %d times", tc.name, launcher.calls-before)
			}
			errs = append(errs, followUp)
		}
		for _, err := range errs {
			var refusal *role.Refusal
			if refused := errors.As(err, &refusal) && refusal.Code == role.CodePolicyNotHeld; refused != tc.refused || !refused && err != nil {
				t.Errorf("%s: %v", tc.name, err)
			}
		}
	}
}

func TestAHireIsRefusedWhenACommitHoldsAHiddenFile(t *testing.T) {
	repo := gitTestRepo(t)
	for _, name := range []string{".npmrc", ".env.example", "keys/deploy.txt"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(repo, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		commitInWorktree(t, repo, name)
	}
	other := filepath.Join(t.TempDir(), "other")
	gitOutputForHarvest(t, repo, "worktree", "add", "-q", "--detach", other)
	for _, tc := range []struct {
		name, also string
		refused    bool
	}{
		{"an ordinary project without a policy", "", false},
		{"a policy about another folder", "~/keys", false},
		{"a file that was never committed", filepath.Join(repo, "loose.txt"), false},
		{"a committed file", filepath.Join(repo, "keys", "deploy.txt"), true},
		{"a committed folder, named in another checkout", filepath.Join(other, "keys"), true},
		{"a pattern for a committed file", filepath.ToSlash(repo) + "/**/DEPLOY.*", true},
		{"a pattern for another checkout", filepath.ToSlash(other) + "/k?ys", true},
		{"a pattern without a match", filepath.ToSlash(repo) + "/*.crt", false},
	} {
		if runtime.GOOS == "windows" && strings.Contains(tc.name, "pattern") {
			continue
		}
		getenv := policyEnv(t, nil)
		tighten := func() {
			if tc.also == "" {
				return
			}
			dir, err := role.Dir(getenv)
			if err == nil {
				err = os.WriteFile(filepath.Join(dir, "policy.yaml"), []byte("hidden: {also: ['"+tc.also+"']}\n"), 0o600)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		check := func(when string, err error) {
			t.Helper()
			var refusal *role.Refusal
			if refused := errors.As(err, &refusal) && refusal.Code == role.CodePolicyNotHeld; refused != tc.refused || !refused && err != nil {
				t.Errorf("%s, %s: %v", tc.name, when, err)
			}
		}
		opts := testHireOptsWithResolvedBase(t, repo)
		opts.Getenv = getenv
		launcher := hidingLauncher{newRoleLauncher(t), true}
		launcher.invokeEnv = successEnvelope(t)
		id := "before"
		launcher.invokeEnv.Continuation = envelope.Continuation{Kind: "conversation", ID: &id, Scope: envelope.ScopeAnySession}
		minted, err := MintHire(context.Background(), opts, launcher)
		if err != nil {
			t.Fatal(err)
		}
		first, err := Hire(context.Background(), opts, launcher)
		if err != nil {
			t.Fatal(err)
		}
		tighten()
		starts := launcher.starts
		_, err = Hire(context.Background(), opts, launcher)
		check("a new hire", err)
		resumed, err := ResumeHire(context.Background(), minted.EngagementID, opts, launcher)
		if err != nil || resumed.Voices[0].Refused != tc.refused {
			t.Errorf("%s, a background start: %+v %v", tc.name, resumed, err)
		}
		if tc.refused != (launcher.starts == starts) {
			t.Errorf("%s: the seat started %d times", tc.name, launcher.starts-starts)
		}
		nudge := NudgeOptions{RegistryRoot: opts.RegistryRoot, BlobRoot: opts.BlobRoot, EnvelopeRoot: opts.EnvelopeRoot, LogDir: opts.LogDir, SessionID: "s", RunID: "r", RepoRoot: repo, Getenv: getenv,
			ResolveLauncher: func(_, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
				return launcher, model, effort, nil
			}}
		_, err = Nudge(context.Background(), first.Voices[0].EngagementID, "go on", nudge)
		check("a follow-up", err)
	}
}

func TestABackgroundJobReportsTheLimitsOfTheProgramThatRuns(t *testing.T) {
	for _, slat := range []fence.Slat{fence.SlatNet, fence.SlatFS} {
		getenv := policyEnv(t, nil)
		ask := testOpts(t, "question")
		ask.BudgetGetenv = getenv
		asked, err := MintAsk(ask, newRoleLauncher(t))
		if err != nil {
			t.Fatal(err)
		}
		hire := testHireOptsWithResolvedBase(t, gitTestRepo(t))
		hire.Getenv = getenv
		hired, err := MintHire(context.Background(), hire, newRoleLauncher(t))
		if err != nil {
			t.Fatal(err)
		}
		updated := newRoleLauncher(t)
		updated.honour = map[fence.Slat]bool{slat: true}
		answer, askErr := ResumeAsk(context.Background(), asked.EngagementID, ask, updated)
		work, hireErr := ResumeHire(context.Background(), hired.EngagementID, hire, updated)
		if askErr != nil || hireErr != nil {
			t.Fatal(askErr, hireErr)
		}
		wantStarts := map[fence.Slat]int{fence.SlatNet: 2, fence.SlatFS: 0}[slat]
		if updated.starts != wantStarts {
			t.Errorf("%s: the seat started %d times", slat, updated.starts)
		}
		for verb, env := range map[string]*envelope.Envelope{"ask": answer.Envelope, "hire": work.Voices[0].Envelope} {
			if wantStarts > 0 && env.Fence[slat].Enforcement != fence.Honor || wantStarts == 0 && (env.Error == nil || env.Error.Code != "fence_unenforced") {
				t.Errorf("%s %s: %+v, error %+v", verb, slat, env.Fence[slat], env.Error)
			}
		}
		for root, id := range map[string]string{ask.RegistryRoot: asked.EngagementID, hire.RegistryRoot: hired.EngagementID} {
			if row, err := registry.Load(root, id); err != nil || wantStarts > 0 && row.Fence[slat].Enforcement != fence.Honor {
				t.Errorf("%s %s: the record says %+v, err %v", slat, id, row.Fence[slat], err)
			}
		}
	}
}
