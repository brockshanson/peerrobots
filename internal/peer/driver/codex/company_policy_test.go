package codex

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

const policyText = "Error: `approval_policy = \"never\"` cannot be used because requirements do not allow `sandbox_mode = \"danger-full-access\"`; Codex would fall back to read-only permissions with approvals disabled."

type policyRunner struct {
	*fakeRunner
	refuses bool
	runs    [][]string
}

func (r *policyRunner) Run(ctx context.Context, name string, args []string, dir string, env []string, stderr *bytes.Buffer, tap *provstream.Tap, started func(int)) ([]byte, error) {
	r.runs = append(r.runs, slices.Clone(args))
	if r.refuses && slices.Contains(args, "danger-full-access") {
		stderr.WriteString(policyText)
		return nil, errors.New("exit status 1")
	}
	return r.fakeRunner.Run(ctx, name, args, dir, env, stderr, tap, started)
}

func TestACompanyPolicyMovesADefaultJobToCodexsOwnSandbox(t *testing.T) {
	thread := "t1"
	request := fence.Request{fence.SlatFS: "readonly", fence.SlatLedger: "none", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"}
	other := errors.New("codex: peer did not start this job because its check failed")
	for name, tc := range map[string]struct {
		limit func(*Driver) bool
		check error
		moved bool
		says  string
	}{
		"found by the check":   {check: errors.New("the check ended early: " + policyText), moved: true},
		"found by the job":     {moved: true},
		"secrets none, check":  {limit: (*Driver).LimitSecrets, check: errors.New(policyText), says: "`secrets: none`"},
		"secrets none, job":    {limit: (*Driver).LimitSecrets, says: "`secrets: none`"},
		"web search":           {limit: (*Driver).SearchWeb, says: "web search"},
		"another failed check": {check: other, says: "secrets: anything"},
	} {
		for _, resume := range []bool{false, true} {
			var stderr bytes.Buffer
			fr := &policyRunner{fakeRunner: &fakeRunner{stdout: []byte(`{"type":"thread.started","thread_id":"t1"}` + "\n" + `{"type":"turn.started"}` + "\n" + `{"type":"item.completed","item":{"type":"agent_message","text":"done"}}` + "\n")}, refuses: true}
			d := New(Config{Runner: fr, BlobRoot: t.TempDir(), CodexHome: t.TempDir(), Stderr: &stderr, VersionProbe: func() string { return "codex-cli " + codexVersionMeasured }})
			d.platform = "darwin"
			d.UseOwnFence()
			if tc.limit != nil && !tc.limit(d) {
				t.Fatal("limit refused")
			}
			d.startSplit = func(_ context.Context, _ *Driver, p launchPlan) (launch, error) {
				return launch{path: "/fence", args: p.args, env: p.env, stop: func() {}}, tc.check
			}
			granted, err := d.Fence(request)
			if err != nil {
				t.Fatal(err)
			}
			e := &driver.Engagement{EngagementID: "e1", Turn: 1, Fence: granted, Continuation: &driver.EngagementContinuation{Kind: "thread", ID: &thread}}
			run := d.Invoke
			if resume {
				run = d.Resume
			}
			env, err := run(context.Background(), e, "q")
			if err != nil {
				t.Fatal(err)
			}
			if !tc.moved {
				if env.Error == nil || !strings.Contains(env.Error.Message, tc.says) || env.FenceDowngrade != nil || strings.Contains(env.Error.Message, "company policy") == (tc.check == other) {
					t.Errorf("%s resume=%v: %+v", name, resume, env.Error)
				}
				if slices.ContainsFunc(fr.runs, func(a []string) bool { return !slices.Contains(a, "danger-full-access") }) || stderr.Len() > 0 && strings.Contains(stderr.String(), "own sandbox instead") {
					t.Errorf("%s resume=%v: ran without the fence that it asked for: %q", name, resume, fr.runs)
				}
				continue
			}
			if env.Status != envelope.StatusSuccess || env.Fence[fence.SlatSecrets].Enforcement == fence.Enforced || env.Fence[fence.SlatFS].Enforcement != fence.Enforced {
				t.Errorf("%s resume=%v: %s %+v %+v", name, resume, env.Status, env.Error, env.Fence)
			}
			want := []envelope.FenceSlatDowngrade{{Slat: fence.SlatSecrets, Preflight: fence.Enforced, Invoke: fence.Honor}}
			if env.FenceDowngrade == nil || env.FenceDowngrade.Reason != envelope.FenceDowngradeReasonCompanyPolicy || !slices.Equal(env.FenceDowngrade.Slats, want) {
				t.Errorf("%s resume=%v: %+v", name, resume, env.FenceDowngrade)
			}
			if last := fr.runs[len(fr.runs)-1]; slices.Contains(last, "--sandbox") || !slices.Contains(last, `default_permissions="peer"`) {
				t.Errorf("%s resume=%v: %q", name, resume, last)
			}
			if got := stderr.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "company policy") || !strings.Contains(got, "not enforced") {
				t.Errorf("%s resume=%v: said %q", name, resume, got)
			}
		}
	}
}
