package codex

import (
	"errors"
	"fmt"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

const (
	policyStopsFence = "a company policy for Codex does not allow the mode `danger-full-access`, which peer's own sandbox needs"
	policyFallback   = policyStopsFence + ". This job runs in Codex's own sandbox instead, so the secrets limit is not enforced: its commands could read the environment variables of your other programs"
)

var errPolicyStopsFence = errors.New(policyStopsFence)

func policyRefused(text string) bool {
	return strings.Contains(text, "requirements do not allow") && strings.Contains(text, "danger-full-access")
}

func (d *Driver) onlyDefaultFence() bool { return d.ownFence && !d.limitSecrets && !d.web }

func (d *Driver) statedLimitError() error {
	var asked, setting string
	switch {
	case d.limitSecrets:
		asked, setting = "`secrets: none`", "drop that limit from the role or policy.yaml"
	case d.web:
		asked, setting = "web search, which peer holds only in that sandbox", "leave web search out"
	default:
		return fmt.Errorf("codex: this job did not start: %w, and peer could not start it in Codex's own sandbox. Use another seat, or ask whoever manages the policy to allow that mode", errPolicyStopsFence)
	}
	return fmt.Errorf("codex: this job did not start: %w, and this job asks for %s. Use another seat, %s, or ask whoever manages the policy to allow that mode", errPolicyStopsFence, asked, setting)
}

func (d *Driver) underPolicy(e *driver.Engagement, run func() (*envelope.Envelope, error)) (*envelope.Envelope, error) {
	d.policyStopped = false
	env, err := run()
	if !d.policyStopped || !d.onlyDefaultFence() || d.request == nil {
		return env, err
	}
	d.DropProblem()
	before := e.Fence
	d.ownFence = false
	granted, fenceErr := d.Fence(d.request)
	if fenceErr != nil {
		d.ownFence = true
		return env, errors.Join(err, fenceErr)
	}
	fmt.Fprintf(d.cfg.Stderr, "peer: warning: %s\n", policyFallback)
	d.announceUntested()
	e.Fence = granted
	env, err = run()
	if env == nil || env.FenceDowngrade != nil {
		return env, err
	}
	env.Fence, env.FenceBasis = granted, fence.BasisApplied
	env.FenceDowngrade = &envelope.FenceDowngrade{Reason: envelope.FenceDowngradeReasonCompanyPolicy}
	for _, slat := range fence.AllSlats {
		if was, now := before[slat].Enforcement, granted[slat].Enforcement; was != "" && was != now {
			env.FenceDowngrade.Slats = append(env.FenceDowngrade.Slats, envelope.FenceSlatDowngrade{Slat: slat, Preflight: was, Invoke: now})
		}
	}
	env.Warnings = append(env.Warnings, envelope.Warning{Code: envelope.WarningCodeCompanyPolicy, Message: policyFallback})
	return env, err
}
