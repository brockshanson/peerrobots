package codex

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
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
		return fmt.Errorf("codex: this job did not start: %w, and peer could not start it in Codex's own sandbox. Use another agent, or ask whoever manages the policy to allow that mode", errPolicyStopsFence)
	}
	return fmt.Errorf("codex: this job did not start: %w, and this job asks for %s. Use another agent, %s, or ask whoever manages the policy to allow that mode", errPolicyStopsFence, asked, setting)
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

const (
	companyPolicyFile = "/etc/codex/requirements.toml"
	noComparison      = "the company policy in %s stops the run that peer compares Codex's limits with, so peer checked the limits without it: what the job may do worked, and nothing got out"
	maxPolicyLine     = 64 << 10
)

type policyEffect int

const (
	policyAllows policyEffect = iota
	policyRefuses
	policyReadOnly
)

func (p policyEffect) hides(limit selfcheck.Limit) bool {
	return p == policyRefuses || p == policyReadOnly && limit != selfcheck.Files
}

func hasCompanyPolicy(path string) (bool, error) {
	_, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func comparisonUnder(stdout []byte, stderr string, err error) policyEffect {
	if err != nil {
		if policyRefused(stderr) {
			return policyRefuses
		}
		return policyAllows
	}
	for line := range bytes.Lines(stdout) {
		if said := replacedLimits(line); strings.Contains(said, "`DangerFullAccess` is not in the allowed set") {
			return policyReadOnly
		}
	}
	return policyAllows
}

func (d *Driver) noteCheck(note string) {
	d.checkNote = note
	fmt.Fprintf(d.cfg.Stderr, "peer: warning: %s\n", note)
}

func (d *Driver) policyFix() string {
	return "Use another agent, or ask whoever manages the company policy for Codex (" + d.companyPolicy + " on Linux) to change it"
}

var errLimitsReplaced = errors.New("a company policy for Codex replaced peer's limits with its own")

func replacedLimits(line []byte) string {
	if !bytes.Contains(line, []byte("disallowed by requirements")) {
		return ""
	}
	var event struct {
		Type string `json:"type"`
		Item struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"item"`
	}
	if json.Unmarshal(line, &event) != nil || event.Type != "item.completed" || event.Item.Type != "error" ||
		!strings.HasPrefix(event.Item.Message, "Configured value for `permission_profile` is disallowed by requirements") &&
			!strings.HasPrefix(event.Item.Message, "Configured value for `web_search_mode` is disallowed by requirements") {
		return ""
	}
	return event.Item.Message
}

type limitWatch struct {
	stop func()
	line []byte
	long bool
	said string
}

func watchLimits(args []string, stop func()) *limitWatch {
	if !slices.Contains(args, `default_permissions="peer"`) {
		stop = nil
	}
	return &limitWatch{stop: stop}
}

func (w *limitWatch) Write(p []byte) (int, error) {
	if w.stop == nil || w.said != "" {
		return len(p), nil
	}
	for part := range bytes.Lines(p) {
		w.long = w.long || len(w.line)+len(part) > maxPolicyLine
		if !w.long {
			w.line = append(w.line, part...)
		}
		if part[len(part)-1] != '\n' {
			continue
		}
		if w.said = replacedLimits(w.line); w.said != "" {
			w.stop()
			break
		}
		w.line, w.long = w.line[:0], false
	}
	return len(p), nil
}

func (w *limitWatch) result(err error) error {
	if w.stop != nil && w.said == "" && !w.long {
		w.said = replacedLimits(w.line)
	}
	switch {
	case w.said == "":
		return err
	case strings.Contains(w.said, "`web_search_mode`"):
		return fmt.Errorf("%w, because its setting `allowed_web_search_modes` leaves out the mode that this job needs", errLimitsReplaced)
	case strings.Contains(w.said, "falling back from `peer`"):
		return fmt.Errorf("%w, because its setting `allowed_permission_profiles` leaves peer's out. Adding `peer` to that list doesn't help", errLimitsReplaced)
	case strings.Contains(w.said, "`sandbox_mode`"):
		return fmt.Errorf("%w, because its setting `allowed_sandbox_modes` leaves out the mode that this job needs", errLimitsReplaced)
	}
	return fmt.Errorf("%w (%s)", errLimitsReplaced, truncate(w.said, 300))
}
