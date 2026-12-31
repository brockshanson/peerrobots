package engage

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

type secretsLauncher struct {
	*roleLauncher
	limited bool
	open    int
}

func newSecretsLauncher(t *testing.T) *secretsLauncher {
	return &secretsLauncher{roleLauncher: newRoleLauncher(t)}
}

func (l *secretsLauncher) LimitSecrets() bool { l.limited = true; return true }

func (l *secretsLauncher) ResetLimits() {
	l.roleLauncher.ResetLimits()
	l.limited = false
}

func (l *secretsLauncher) Fence(req fence.Request) (fence.Profile, error) {
	l.honour = map[fence.Slat]bool{fence.SlatSecrets: !l.limited}
	return l.roleLauncher.Fence(req)
}

func (l *secretsLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	if !l.limited {
		l.open++
	}
	return l.roleLauncher.Invoke(ctx, e, brief)
}

func (l *secretsLauncher) Resume(ctx context.Context, e *driver.Engagement, msg string) (*envelope.Envelope, error) {
	if !l.limited {
		l.open++
	}
	return l.roleLauncher.Resume(ctx, e, msg)
}

func TestTheSecretsLimitReachesEveryTurn(t *testing.T) {
	none := map[string]string{"secrets": "none"}
	for name, set := range map[string]func(*AskOptions, *HireOptions){
		"role":   func(a *AskOptions, h *HireOptions) { a.Role, h.Role = testRole(t, none, ""), testRole(t, none, "") },
		"policy": func(a *AskOptions, h *HireOptions) { a.BudgetGetenv = policyEnv(t, none); h.Getenv = a.BudgetGetenv },
	} {
		t.Run(name, func(t *testing.T) {
			ask, hire := testOpts(t, "question"), testHireOptsWithResolvedBase(t, gitTestRepo(t))
			set(&ask, &hire)
			direct := newSecretsLauncher(t)
			if _, err := Ask(context.Background(), ask, direct); err != nil || direct.starts != 1 || direct.open != 0 {
				t.Errorf("ask: starts %d open %d err %v", direct.starts, direct.open, err)
			}
			minted, err := MintAsk(ask, newSecretsLauncher(t))
			if err != nil {
				t.Fatal(err)
			}
			job, err := MintHire(context.Background(), hire, newSecretsLauncher(t))
			if err != nil {
				t.Fatal(err)
			}
			asked, hired := newSecretsLauncher(t), newSecretsLauncher(t)
			if _, err := ResumeAsk(context.Background(), minted.EngagementID, ask, asked); err != nil || asked.starts != 1 || asked.open != 0 {
				t.Errorf("background ask: starts %d open %d err %v", asked.starts, asked.open, err)
			}
			if _, err := ResumeHire(context.Background(), job.EngagementID, hire, hired); err != nil || hired.starts != 1 || hired.open != 0 {
				t.Errorf("background hire: starts %d open %d err %v", hired.starts, hired.open, err)
			}
			for root, id := range map[string]string{ask.RegistryRoot: minted.EngagementID, hire.RegistryRoot: job.EngagementID} {
				if row, err := registry.Load(root, id); err != nil || row.SecretsLimit != "none" {
					t.Errorf("row %+v err %v", row, err)
				}
			}
		})
	}
	plain := newSecretsLauncher(t)
	if _, err := Ask(context.Background(), testOpts(t, "question"), plain); err != nil || plain.limited {
		t.Errorf("an ask with no limit was limited=%v err=%v", plain.limited, err)
	}
}

type versionLauncher struct {
	*roleLauncher
	checked, sent bool
}

func (l *versionLauncher) Fence(req fence.Request) (fence.Profile, error) {
	l.checked = true
	return l.roleLauncher.Fence(req)
}

func (l *versionLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	l.sent = l.checked
	return l.roleLauncher.Invoke(ctx, e, brief)
}

func TestABackgroundJobChecksTheSeatsVersionWithNoRoleOrPolicy(t *testing.T) {
	ask, hire := testOpts(t, "question"), testHireOptsWithResolvedBase(t, gitTestRepo(t))
	launcher := func() *versionLauncher { return &versionLauncher{roleLauncher: newRoleLauncher(t)} }
	minted, err := MintAsk(ask, launcher())
	if err != nil {
		t.Fatal(err)
	}
	job, err := MintHire(context.Background(), hire, launcher())
	if err != nil {
		t.Fatal(err)
	}
	asked, hired := launcher(), launcher()
	if _, err := ResumeAsk(context.Background(), minted.EngagementID, ask, asked); err != nil || !asked.sent {
		t.Errorf("ask: version checked first=%v err %v", asked.sent, err)
	}
	if _, err := ResumeHire(context.Background(), job.EngagementID, hire, hired); err != nil || !hired.sent {
		t.Errorf("hire: version checked first=%v err %v", hired.sent, err)
	}
}

func TestAFollowUpKeepsTheSecretsLimit(t *testing.T) {
	for name, tc := range map[string]struct {
		row    string
		policy map[string]string
		want   bool
	}{
		"recorded":           {row: "none", want: true},
		"policy added since": {policy: map[string]string{"secrets": "none"}, want: true},
		"no limit":           {},
	} {
		t.Run(name, func(t *testing.T) {
			opts := testNudgeOptions(t.TempDir())
			opts.Getenv = policyEnv(t, tc.policy)
			id, workdir := "before", filepath.Join(t.TempDir(), "scratch")
			row := nudgeTestRow("eng_nudge_secrets", "codex", &registry.ContinuationRef{Kind: "conversation", ID: &id, Scope: envelope.ScopeAnySession}, &workdir)
			row.FenceRequest, row.SecretsLimit, row.ReadLimit = DefaultAskRequest(), tc.row, ""
			if err := registry.Create(opts.RegistryRoot, row); err != nil {
				t.Fatal(err)
			}
			l := newSecretsLauncher(t)
			opts.ResolveLauncher = func(_, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
				return l, model, effort, nil
			}
			if _, err := Nudge(context.Background(), row.EngagementID, "follow up", opts); err != nil || (l.open == 0) != tc.want {
				t.Errorf("open turns %d err %v", l.open, err)
			}
		})
	}
}

func statedPolicyEnv(t *testing.T, text string) func(string) string {
	t.Helper()
	getenv := policyEnv(t, nil)
	dir, err := role.Dir(getenv)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "policy.yaml")
	if err = os.Remove(path); err == nil && text != "" {
		err = os.WriteFile(path, []byte(text), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	return getenv
}

type ownFenceLauncher struct {
	*secretsLauncher
	here, fenced, sent bool
}

func (l *ownFenceLauncher) UseOwnFence() bool { l.fenced = l.here; return l.here }

func (l *ownFenceLauncher) ResetLimits() {
	l.secretsLauncher.ResetLimits()
	l.fenced = false
}

func (l *ownFenceLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	l.sent = l.fenced
	return l.secretsLauncher.Invoke(ctx, e, brief)
}

func (l *ownFenceLauncher) Resume(ctx context.Context, e *driver.Engagement, msg string) (*envelope.Envelope, error) {
	l.sent = l.fenced
	return l.secretsLauncher.Resume(ctx, e, msg)
}

func newOwnFenceLauncher(t *testing.T, here bool) *ownFenceLauncher {
	return &ownFenceLauncher{secretsLauncher: newSecretsLauncher(t), here: here}
}

func TestPeersOwnFenceIsTheDefault(t *testing.T) {
	for name, tc := range map[string]struct {
		policy    string
		role      map[string]string
		elsewhere bool
		row       string
	}{
		"nothing stated":           {row: ownFence},
		"policy states only reads": {policy: "read: anything\n", row: ownFence},
		"role says anything":       {role: map[string]string{"secrets": "anything"}, row: ownFence},
		"policy says anything":     {policy: "secrets: anything\n"},
		"policy says none":         {policy: "secrets: none\n", row: "none"},
		"no fence here":            {elsewhere: true},
	} {
		t.Run(name, func(t *testing.T) {
			ask, hire := testOpts(t, "question"), testHireOptsWithResolvedBase(t, gitTestRepo(t))
			if tc.role != nil {
				ask.Role, hire.Role = testRole(t, tc.role, ""), testRole(t, tc.role, "")
			}
			ask.BudgetGetenv = statedPolicyEnv(t, tc.policy)
			hire.Getenv = ask.BudgetGetenv
			launcher := func() *ownFenceLauncher { return newOwnFenceLauncher(t, !tc.elsewhere) }
			want := tc.row == ownFence
			direct := launcher()
			if _, err := Ask(context.Background(), ask, direct); err != nil || direct.sent != want {
				t.Errorf("ask: in the fence=%v err %v", direct.sent, err)
			}
			minted, err := MintAsk(ask, launcher())
			if err != nil {
				t.Fatal(err)
			}
			job, err := MintHire(context.Background(), hire, launcher())
			if err != nil {
				t.Fatal(err)
			}
			asked, hired := launcher(), launcher()
			if _, err := ResumeAsk(context.Background(), minted.EngagementID, ask, asked); err != nil || asked.sent != want {
				t.Errorf("background ask: in the fence=%v err %v", asked.sent, err)
			}
			if _, err := ResumeHire(context.Background(), job.EngagementID, hire, hired); err != nil || hired.sent != want {
				t.Errorf("background hire: in the fence=%v err %v", hired.sent, err)
			}
			for root, id := range map[string]string{ask.RegistryRoot: minted.EngagementID, hire.RegistryRoot: job.EngagementID} {
				if row, err := registry.Load(root, id); err != nil || row.SecretsLimit != tc.row {
					t.Errorf("row %+v err %v", row, err)
				}
			}
		})
	}
}

func TestAnUnfencedHireDoesNotStartInPeersFence(t *testing.T) {
	opts := testHireOptsWithResolvedBase(t, gitTestRepo(t))
	opts.Getenv = statedPolicyEnv(t, "")
	for _, unfenced := range []bool{false, true} {
		l := newOwnFenceLauncher(t, true)
		opts.Unfenced = unfenced
		if rules, err := checkHireLaunch(opts, l); err != nil || (rules.secretsLimit() == ownFence) == unfenced || l.fenced == unfenced {
			t.Errorf("unfenced=%v: limit %q fenced=%v err %v", unfenced, rules.secretsLimit(), l.fenced, err)
		}
	}
}

func TestAFollowUpKeepsPeersFenceUntilThePolicyTurnsItOff(t *testing.T) {
	for name, tc := range map[string]struct {
		row    string
		policy string
		want   bool
	}{
		"started in it":    {row: ownFence, want: true},
		"turned off since": {row: ownFence, policy: "secrets: anything\n"},
		"started without":  {},
	} {
		t.Run(name, func(t *testing.T) {
			opts := testNudgeOptions(t.TempDir())
			opts.Getenv = statedPolicyEnv(t, tc.policy)
			id, workdir := "before", filepath.Join(t.TempDir(), "scratch")
			row := nudgeTestRow("eng_nudge_own_fence", "codex", &registry.ContinuationRef{Kind: "conversation", ID: &id, Scope: envelope.ScopeAnySession}, &workdir)
			row.FenceRequest, row.SecretsLimit, row.ReadLimit = DefaultAskRequest(), tc.row, ""
			if err := registry.Create(opts.RegistryRoot, row); err != nil {
				t.Fatal(err)
			}
			l := newOwnFenceLauncher(t, true)
			opts.ResolveLauncher = func(_, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
				return l, model, effort, nil
			}
			if _, err := Nudge(context.Background(), row.EngagementID, "follow up", opts); err != nil || l.sent != tc.want {
				t.Errorf("in the fence=%v err %v", l.sent, err)
			}
		})
	}
}

func TestRoleCheckTurnsTheSecretsLimitOn(t *testing.T) {
	for word, want := range map[string]bool{"none": true, "anything": false} {
		l := newSecretsLauncher(t)
		reach := LaunchReach("hire", l, testRole(t, map[string]string{"secrets": word}, ""), role.Limits{}, nil)
		if reach.Bounds["secrets"].Held != want {
			t.Errorf("%s: %+v", word, reach.Bounds["secrets"])
		}
	}
}

type movedLauncher struct{ *ownFenceLauncher }

func (l movedLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	env, err := l.ownFenceLauncher.Invoke(ctx, e, brief)
	if err != nil {
		return env, err
	}
	env.Fence = make(fence.Profile, len(e.Fence))
	for slat, p := range e.Fence {
		env.Fence[slat] = p
	}
	env.Fence[fence.SlatSecrets] = fence.SlatProfile{Mode: e.Fence[fence.SlatSecrets].Mode, Enforcement: fence.Honor, HonorReason: fence.ReasonUnmeasured}
	env.FenceDowngrade = &envelope.FenceDowngrade{Reason: envelope.FenceDowngradeReasonCompanyPolicy}
	return env, nil
}

func TestAJobThatACompanyPolicyMovedIsRecordedWithoutTheSecretsLimit(t *testing.T) {
	ask, hire := testOpts(t, "question"), testHireOptsWithResolvedBase(t, gitTestRepo(t))
	ask.BudgetGetenv = statedPolicyEnv(t, "")
	hire.Getenv = ask.BudgetGetenv
	asked, err := Ask(context.Background(), ask, movedLauncher{newOwnFenceLauncher(t, true)})
	if err != nil {
		t.Fatal(err)
	}
	job, err := MintHire(context.Background(), hire, newOwnFenceLauncher(t, true))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ResumeHire(context.Background(), job.EngagementID, hire, movedLauncher{newOwnFenceLauncher(t, true)}); err != nil {
		t.Fatal(err)
	}
	for root, id := range map[string]string{ask.RegistryRoot: asked.EngagementID, hire.RegistryRoot: job.EngagementID} {
		row, err := registry.Load(root, id)
		if err != nil || row.SecretsLimit != "" || row.Fence[fence.SlatSecrets].Enforcement != fence.Honor || row.Fence[fence.SlatFS].Enforcement != fence.Enforced || row.PostRunFenceDowngrade != nil {
			t.Errorf("row %+v err %v", row, err)
		}
	}
}
