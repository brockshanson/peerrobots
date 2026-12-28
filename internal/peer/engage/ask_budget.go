package engage

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"github.com/peerrobots/peerrobots/internal/peer/askbudget"
)

// AskBudget is safe admission custody. Stored tickets deliberately omit facts
// (checked_at/clock_clamped) that cannot be reconstructed after process loss.
type AskBudget struct {
	Source       string              `json:"source"`
	Decision     *askbudget.Decision `json:"decision,omitempty"`
	Ticket       *askbudget.Ticket   `json:"ticket,omitempty"`
	Policy       *askbudget.Policy   `json:"policy,omitempty"`
	CountUnit    string              `json:"count_unit,omitempty"`
	PoolScope    string              `json:"pool_scope,omitempty"`
	ChargedUnits *int                `json:"charged_units,omitempty"`
	Uncertain    bool                `json:"uncertain"`
}

// ResultBudget is the admission-custody projection a completed ask carries.
// A synchronous answer retains its live admission Decision; a later result
// read retains the durable ticket. They record the same admission values, but
// a Decision also has observation facts (notably checked_at and clock_clamped)
// which a ticket deliberately does not retain.
type ResultBudget struct {
	Budget  *AskBudget
	Include bool
	Warning string
}

// AskBudgetRecordUnavailableWarning is intentionally bounded and does not
// expose a filesystem error. The response remains useful when custody cannot
// be read; callers receive an explicitly uncertain budget rather than losing
// the answer or silently claiming a null is meaningful.
const AskBudgetRecordUnavailableWarning = "ask admission record unavailable; budget is uncertain"

// AskTransactionError preserves a charged orphan even if preparation made no row.
// Its Cause is local diagnostic evidence; transports classify by typed codes.
type AskTransactionError struct {
	Cause        error
	Budget       *AskBudget
	EngagementID string
}

func (e *AskTransactionError) Error() string { return e.Cause.Error() }
func (e *AskTransactionError) Unwrap() error { return e.Cause }
func wrapAskError(err error, b *AskBudget, id string) error {
	if err == nil {
		return nil
	}
	var existing *AskTransactionError
	if errors.As(err, &existing) {
		return err
	}
	return &AskTransactionError{err, b, id}
}
func budgetEnv(o AskOptions) func(string) string {
	if o.BudgetGetenv != nil {
		return o.BudgetGetenv
	}
	return os.Getenv
}
func admitAsk(ctx context.Context, o AskOptions, id string) (*AskBudget, error) {
	p, err := askbudget.ParseConfig(budgetEnv(o))
	if err != nil {
		return nil, wrapAskError(err, nil, "")
	}
	d, err := (askbudget.Service{Clock: o.BudgetClock}).Admit(ctx, o.RegistryRoot, askbudget.Request{ID: id, Kind: askbudget.KindAsk, Units: 1}, p)
	var b *AskBudget
	if d.Mode != "" {
		b = &AskBudget{Source: "admission", Decision: &d}
	}
	if err != nil {
		var e *askbudget.Error
		if errors.As(err, &e) && e.Uncertain {
			b = &AskBudget{Source: "uncertain", Policy: &p, Uncertain: true, CountUnit: admissionrecord.CountUnit, PoolScope: admissionrecord.PoolScope}
		}
		return b, wrapAskError(err, b, "")
	}
	return b, nil
}
func lookupAskBudget(ctx context.Context, o AskOptions, id string) (*AskBudget, error) {
	ticket, err := (askbudget.Service{Clock: o.BudgetClock}).Lookup(ctx, o.RegistryRoot, id)
	if err != nil {
		return nil, wrapAskError(err, nil, id)
	}
	if ticket == nil {
		return nil, nil
	}
	if ticket.Ticket.Kind != askbudget.KindAsk {
		return nil, nil
	}
	units := ticket.Ticket.Units
	return &AskBudget{Source: "stored_ticket", Ticket: &ticket.Ticket, CountUnit: admissionrecord.CountUnit, PoolScope: admissionrecord.PoolScope, ChargedUnits: &units}, nil
}

// ReadAskBudget is a non-authorizing recovery projection, never a new admission.
func ReadAskBudget(ctx context.Context, root, id string) (*AskBudget, error) {
	return lookupAskBudget(ctx, AskOptions{RegistryRoot: root}, id)
}

// ResultAskBudget projects custody for an ask's first completed turn. A
// synchronous ask passes its live fallback and therefore returns the admission
// decision, including its observation facts. A later peer result read has no
// fallback and returns the durable stored ticket instead. Both retain the same
// admission values. A missing or unreadable later ticket is disclosed as an
// uncertain budget and warning: readback must not discard a captured answer
// or turn an unknown admission into an unexplained null.
func ResultAskBudget(ctx context.Context, registryRoot, id, verb string, turn int, fallback *AskBudget) ResultBudget {
	if verb != "ask" {
		return ResultBudget{}
	}
	if fallback != nil {
		return ResultBudget{Budget: fallback, Include: fallback != nil}
	}
	if turn != 1 {
		return ResultBudget{}
	}
	budget, err := ReadAskBudget(ctx, registryRoot, id)
	if err != nil {
		return unavailableResultBudget()
	}
	if budget != nil {
		return ResultBudget{Budget: budget, Include: true}
	}
	return unavailableResultBudget()
}

func unavailableResultBudget() ResultBudget {
	return ResultBudget{
		Budget: &AskBudget{
			Source:    "uncertain",
			Uncertain: true,
			CountUnit: admissionrecord.CountUnit,
			PoolScope: admissionrecord.PoolScope,
		},
		Include: true,
		Warning: AskBudgetRecordUnavailableWarning,
	}
}
func askCreatedAt(o AskOptions) string {
	now := time.Now()
	if o.BudgetClock != nil {
		now = o.BudgetClock()
	}
	stamp := now.UTC().Truncate(time.Second).Format(time.RFC3339)
	// A root-wide rollback clamp must not make the newly created row predate its ticket.
	if o.budget != nil && o.budget.Decision != nil && stamp < o.budget.Decision.EffectiveNow {
		return o.budget.Decision.EffectiveNow
	}
	return clampToPlanGrant(stamp, o.askPlanGrant)
}

func clampToPlanGrant(stamp string, grant *admissionrecord.PlanGrant) string {
	if grant == nil {
		return stamp
	}
	at, err := time.Parse(time.RFC3339, stamp)
	ga, gerr := time.Parse(time.RFC3339, grant.AdmittedAt)
	if err == nil && gerr == nil && at.Before(ga) {
		return ga.UTC().Truncate(time.Second).Format(time.RFC3339)
	}
	return stamp
}

// ValidateAskBudget validates only the bounded custody projection, not authority.
func ValidateAskBudget(b *AskBudget) error {
	invalid := errors.New("invalid ask admission projection")
	if b == nil {
		return nil
	}
	policyOK := func(p *askbudget.Policy) bool {
		return p != nil && p.Limit >= 1 && p.Limit <= 100000 && p.WindowSeconds >= 1 && p.WindowSeconds <= askbudget.MaxWindowSeconds
	}
	switch b.Source {
	case "uncertain":
		if b.CountUnit != admissionrecord.CountUnit || b.PoolScope != admissionrecord.PoolScope || b.ChargedUnits != nil {
			return invalid
		}
		if !b.Uncertain || b.Decision != nil || b.Ticket != nil || (b.Policy != nil && !policyOK(b.Policy)) {
			return invalid
		}
	case "stored_ticket":
		if b.CountUnit != admissionrecord.CountUnit || b.PoolScope != admissionrecord.PoolScope || b.ChargedUnits == nil || *b.ChargedUnits != 1 {
			return invalid
		}
		if b.Uncertain || b.Ticket == nil || b.Decision != nil || b.Policy != nil {
			return invalid
		}
		t := b.Ticket
		if t.Kind != askbudget.KindAsk || t.Units != 1 || t.PlanID != "" || t.Role != "" {
			return invalid
		}
		at, e := time.Parse(time.RFC3339, t.AdmittedAt)
		if e != nil {
			return invalid
		}
		id := "eng_projection_check"
		if t.ID == id {
			id += "_other"
		}
		if _, e = askbudget.Evaluate(askbudget.Policy{Limit: 24, WindowSeconds: 3600, Off: true}, at, askbudget.Request{ID: id, Kind: askbudget.KindAsk, Units: 1}, askbudget.Evidence{HighWater: t.AdmittedAt, Tickets: []askbudget.Ticket{*t}}); e != nil {
			return invalid
		}
	case "admission":
		if b.CountUnit != "" || b.PoolScope != "" || b.ChargedUnits != nil {
			return invalid
		}
		d := b.Decision
		if b.Uncertain || d == nil || b.Ticket != nil || b.Policy != nil {
			return invalid
		}
		if !policyOK(&askbudget.Policy{Limit: d.Limit, WindowSeconds: d.WindowSeconds}) || d.Unit != "admitted_ask_attempt" || d.CountUnit != admissionrecord.CountUnit || d.PoolScope != admissionrecord.PoolScope || d.CountBefore < 0 || d.CountBefore > 200000 || d.CountAfter < 0 || d.CountAfter > 200016 {
			return invalid
		}
		if (d.Mode != "enforced" && d.Mode != "off") || d.Enforced != (d.Mode == "enforced") {
			return invalid
		}
		checked, e := time.Parse(time.RFC3339, d.CheckedAt)
		if e != nil {
			return invalid
		}
		effective, e := time.Parse(time.RFC3339, d.EffectiveNow)
		if e != nil || effective.Before(checked) || d.ClockClamped != effective.After(checked) {
			return invalid
		}
		if checked.UTC().Truncate(time.Second).Format(time.RFC3339) != d.CheckedAt || effective.UTC().Truncate(time.Second).Format(time.RFC3339) != d.EffectiveNow {
			return invalid
		}
		if d.RetryAt != "" {
			retry, e := time.Parse(time.RFC3339, d.RetryAt)
			if e != nil || retry.UTC().Truncate(time.Second).Format(time.RFC3339) != d.RetryAt || !retry.After(effective) {
				return invalid
			}
		}
		if d.Admitted {
			if d.ChargedUnits != 1 || d.RetryAt != "" {
				return invalid
			}
			if _, e := askbudget.Evaluate(askbudget.Policy{Limit: 24, WindowSeconds: 3600}, effective, askbudget.Request{ID: d.ID, Kind: askbudget.KindAsk, Units: 1}, askbudget.Evidence{}); e != nil {
				return invalid
			}
			if d.ID == "" || d.CountAfter != d.CountBefore+1 || (d.Enforced && d.CountAfter > d.Limit) {
				return invalid
			}
		} else if d.ChargedUnits != 0 || d.ID != "" || d.CountAfter != d.CountBefore || !d.Enforced || d.CountBefore < d.Limit || d.RetryAt == "" {
			return invalid
		}
	default:
		return invalid
	}
	return nil
}

// budgetLockedRetryFor bounds how long a worker waits out contention on the
// global ask-admission lock. Each attempt already waits up to 2s for the
// lock; this covers a burst of admissions, not a wedged lock.
var budgetLockedRetryFor = 30 * time.Second

func retryBudgetLocked(ctx context.Context, fn func() error) error {
	deadline := time.Now().Add(budgetLockedRetryFor)
	backoff := 50 * time.Millisecond
	for {
		err := fn()
		var be *askbudget.Error
		if err == nil || !errors.As(err, &be) || be.Code != "budget_locked" || !time.Now().Before(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(backoff):
		}
		if backoff < time.Second {
			backoff *= 2
		}
	}
}
