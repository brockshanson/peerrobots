// Package askbudget admits new ask attempts against a local workspace cap.
// It counts admissions, including failed preparation, not tokens or paid calls.
// No provider or lifecycle front end lives in this package.
package askbudget

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const DefaultLimit = 24
const DefaultWindowSeconds = 3600
const MaxWindowSeconds = 604800
const KindAsk = "ask"
const ModeEnforced = "enforced"
const ModeOff = "off"

type Error struct {
	Code      string
	Uncertain bool
	Job       string
	Cause     error
}

func (e *Error) Unwrap() error { return e.Cause }

func (e *Error) Error() string {
	if e.Job != "" {
		return "ask admission: " + e.Code + " by job " + e.Job
	}
	return "ask admission: " + e.Code
}
func fail(code string) error { return &Error{Code: code} }
func Code(err error) string {
	if e, ok := err.(*Error); ok {
		return e.Code
	}
	return "budget_io_error"
}

type Policy struct {
	Limit         int  `json:"limit"`
	WindowSeconds int  `json:"window_seconds"`
	Off           bool `json:"off"`
}

func ParseConfig(getenv func(string) string) (Policy, error) {
	p := Policy{Limit: DefaultLimit, WindowSeconds: DefaultWindowSeconds}
	parse := func(raw string, fallback, max int) (int, error) {
		raw = strings.TrimSpace(raw)
		if raw == "" || raw == "0" {
			return fallback, nil
		}
		for _, c := range raw {
			if c < '0' || c > '9' {
				return 0, fail("budget_config_invalid")
			}
		}
		n, e := strconv.Atoi(raw)
		if e != nil || n < 1 || n > max {
			return 0, fail("budget_config_invalid")
		}
		return n, nil
	}
	raw := strings.TrimSpace(getenv("PEER_ASK_LIMIT"))
	var err error
	if raw == "off" {
		p.Off = true
	} else if p.Limit, err = parse(raw, DefaultLimit, 100000); err != nil {
		return Policy{}, err
	}
	p.WindowSeconds, err = parse(getenv("PEER_ASK_WINDOW_SECONDS"), DefaultWindowSeconds, MaxWindowSeconds)
	return p, err
}
func (p Policy) validate() error {
	if p.Limit < 1 || p.Limit > 100000 || p.WindowSeconds < 1 || p.WindowSeconds > MaxWindowSeconds {
		return fail("budget_config_invalid")
	}
	return nil
}

var identifier = regexp.MustCompile(`^eng_[A-Za-z0-9_-]+$`)

func validID(id string) bool   { return len(id) <= 160 && identifier.MatchString(id) }
func stamp(t time.Time) string { return t.UTC().Truncate(time.Second).Format(time.RFC3339) }
func parseStamp(s string) (time.Time, error) {
	t, e := time.Parse(time.RFC3339, s)
	if e != nil || stamp(t) != s {
		return time.Time{}, fail("budget_evidence_invalid")
	}
	return t, nil
}

type Request struct {
	ID    string
	Kind  string
	Units int
}
type Row struct {
	ID        string `json:"engagement_id"`
	Verb      string `json:"verb"`
	CreatedAt string `json:"created_at"`
}
type Ticket struct {
	PlanID        string `json:"plan_id,omitempty"`
	Role          string `json:"role,omitempty"`
	ID            string `json:"engagement_id"`
	AdmittedAt    string `json:"admitted_at"`
	Kind          string `json:"kind"`
	Units         int    `json:"units"`
	Mode          string `json:"mode"`
	Limit         int    `json:"limit"`
	WindowSeconds int    `json:"window_seconds"`
	CountBefore   int    `json:"count_before"`
	CountAfter    int    `json:"count_after"`
}
type Evidence struct {
	Plans      []PlanGrant
	Admissions map[string]RowAdmission
	HighWater  string
	Rows       []Row
	Tickets    []Ticket
}
type Decision struct {
	replay        bool
	original      *PlanGrant
	CountUnit     string `json:"count_unit"`
	PoolScope     string `json:"pool_scope"`
	ChargedUnits  int    `json:"charged_units"`
	Admitted      bool   `json:"admitted"`
	ID            string `json:"engagement_id,omitempty"`
	Mode          string `json:"mode"`
	Enforced      bool   `json:"enforced"`
	Unit          string `json:"unit"`
	Limit         int    `json:"limit"`
	WindowSeconds int    `json:"window_seconds"`
	CountBefore   int    `json:"count_before"`
	CountAfter    int    `json:"count_after"`
	CheckedAt     string `json:"checked_at"`
	EffectiveNow  string `json:"effective_now"`
	ClockClamped  bool   `json:"clock_clamped"`
	RetryAt       string `json:"retry_at,omitempty"`
}

// LookupRecord has no admission-authority field. Reading it never grants a permit.
type LookupRecord struct {
	Ticket Ticket `json:"ticket"`
}

// Evaluate is pure. A caller must not treat its result as durable authorization;
// only Service.Admit returns after the reservation has been durably recorded.
func Evaluate(p Policy, now time.Time, q Request, e Evidence) (Decision, error) {
	return evaluate(p, now, q, e, func() error { return nil })
}
func evaluate(p Policy, now time.Time, q Request, e Evidence, check func() error) (Decision, error) {
	if !validID(q.ID) || q.Kind != KindAsk || q.Units != 1 {
		return Decision{}, fail("budget_config_invalid")
	}
	return evaluatePool(p, now, q.ID, nil, e, check)
}
func (d Decision) ticket() Ticket {
	return Ticket{ID: d.ID, AdmittedAt: d.EffectiveNow, Kind: KindAsk, Units: 1, Mode: d.Mode, Limit: d.Limit, WindowSeconds: d.WindowSeconds, CountBefore: d.CountBefore, CountAfter: d.CountAfter}
}
func (d Decision) String() string {
	return fmt.Sprintf("workspace admission pool %s: %d/%d planned-start units per %ds", d.Mode, d.CountAfter, d.Limit, d.WindowSeconds)
}
