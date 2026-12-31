package askbudget

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

const stateName = ".ask-admissions.state"
const lockName = ".ask-admissions.lock"

type limits struct {
	entries                         int
	rowBytes, stateBytes, aggregate int64
	tickets                         int
}

var defaultLimits = limits{100000, 1 << 20, 16 << 20, 32 << 20, 100000}

type state struct {
	Plans     []PlanGrant `json:"plans"`
	Version   int         `json:"version"`
	HighWater string      `json:"high_water"`
	Tickets   []Ticket    `json:"tickets"`
}

// Service has no caller-controlled root resolution or provider dependencies.
// Clock supplies quota time; cancellation/deadlines always use the real clock.
type Service struct {
	Clock          func() time.Time
	bounds         *limits
	duration       time.Duration
	beforeCommit   func()
	afterReplace   func()
	afterReadChunk func()
	diagnostic     func(string)
}

func (s Service) now() time.Time {
	if s.Clock != nil {
		return s.Clock()
	}
	return time.Now()
}
func (s Service) getLimits() limits {
	if s.bounds != nil {
		return *s.bounds
	}
	return defaultLimits
}

const admissionLimit = 30 * time.Second

var slowAfter = 3 * time.Second

func (s Service) limit() time.Duration {
	if s.duration > 0 {
		return s.duration
	}
	return admissionLimit
}
func (s Service) context(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, s.limit())
}
func (s Service) tellIfSlow(message string) (stop func() bool) {
	return time.AfterFunc(slowAfter, func() { s.tell(message) }).Stop
}
func (s Service) ignoredNonEvidence(name string) {
	s.tell(fmt.Sprintf("ask admission: ignored non-evidence JSON file %q (not a canonical engagement row)", name))
}
func (s Service) tell(message string) {
	if s.diagnostic != nil {
		s.diagnostic(message)
		return
	}
	fmt.Fprintln(os.Stderr, message)
}
func check(ctx context.Context) error {
	if ctx.Err() != nil {
		return fail("budget_deadline_exceeded")
	}
	return nil
}
func safeError(err error) error {
	if _, ok := err.(*Error); ok {
		return err
	}
	return fail("budget_io_error")
}
func openRoot(path string, create bool) (*os.Root, string, error) {
	if path == "" {
		return nil, "", fail("budget_config_invalid")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, "", fail("budget_io_error")
	}
	if create {
		var linked *stateroot.LinkedError
		if err = stateroot.MkdirAll(abs, 0700); errors.As(err, &linked) {
			return nil, "", &Error{Code: "budget_io_error", Cause: linked}
		} else if err != nil {
			return nil, "", fail("budget_io_error")
		}
	}
	canonical, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, "", err
	}
	r, err := os.OpenRoot(canonical)
	return r, canonical, err
}
func regular(root *os.Root, name string, flags int) (*os.File, error) {
	info, err := root.Lstat(name)
	if err != nil && !os.IsNotExist(err) {
		return nil, fail("budget_io_error")
	}
	if err == nil && (!info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0) {
		return nil, fail("budget_evidence_invalid")
	}
	f, err := root.OpenFile(name, flags, 0600)
	if err != nil {
		return nil, err
	}
	actual, err := f.Stat()
	current, lerr := root.Lstat(name)
	if err != nil || lerr != nil || !actual.Mode().IsRegular() || !current.Mode().IsRegular() || !os.SameFile(actual, current) {
		f.Close()
		return nil, fail("budget_evidence_invalid")
	}
	return f, nil
}
func acquire(ctx context.Context, r *os.Root, wait time.Duration) (*os.File, error) {
	// Exclusive first creation avoids a measured Darwin concurrent O_CREATE openat
	// ENOENT race. A transient absent-path result is retried within the lock deadline.
	deadline := time.Now().Add(wait)
	var f *os.File
	var err error
	for {
		if err = check(ctx); err != nil {
			return nil, err
		}
		f, err = regular(r, lockName, readFlags()|os.O_CREATE|os.O_EXCL|os.O_RDWR)
		if os.IsExist(err) {
			f, err = regular(r, lockName, readFlags()|os.O_RDWR)
		}
		if err == nil {
			break
		}
		if !os.IsNotExist(err) {
			return nil, safeError(err)
		}
		if !time.Now().Before(deadline) {
			return nil, fail("budget_locked")
		}
	}

	for {
		ok, err := tryLock(f)
		if err != nil {
			f.Close()
			return nil, safeError(err)
		}
		if ok {
			return f, nil
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) || !time.Now().Before(deadline) {
			f.Close()
			return nil, fail("budget_locked")
		}
		if err = check(ctx); err != nil {
			f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Millisecond):
		}
	}
}

type scanBudget struct {
	total          int64
	bounds         limits
	afterReadChunk func()
}

func (b *scanBudget) read(ctx context.Context, r *os.Root, name string, max int64) ([]byte, error) {
	f, err := regular(r, name, readFlags())
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var data []byte
	chunk := make([]byte, 64<<10)
	for {
		if err = check(ctx); err != nil {
			return nil, err
		}
		n, e := f.Read(chunk)
		if n > 0 {
			if b.afterReadChunk != nil {
				b.afterReadChunk()
			}
			b.total += int64(n)
			if int64(len(data))+int64(n) > max || b.total > b.bounds.aggregate {
				return nil, fail("budget_evidence_invalid")
			}
			data = append(data, chunk[:n]...)
		}
		if e == io.EOF {
			return data, nil
		}
		if e != nil {
			return nil, fail("budget_io_error")
		}
	}
}
func decode(data []byte, dst interface{}) error {
	if json.Unmarshal(data, dst) != nil {
		return fail("budget_evidence_invalid")
	}
	return nil
}
func strictState(data []byte, dst *state) error {
	d := json.NewDecoder(bytes.NewReader(data))
	var walk func(int) error
	walk = func(depth int) error {
		if depth > 16 {
			return fail("budget_evidence_invalid")
		}
		t, e := d.Token()
		if e != nil {
			return fail("budget_evidence_invalid")
		}
		if delim, ok := t.(json.Delim); ok {
			switch delim {
			case '{':
				seen := map[string]bool{}
				for d.More() {
					k, e := d.Token()
					if e != nil {
						return fail("budget_evidence_invalid")
					}
					key, ok := k.(string)
					if !ok || seen[key] {
						return fail("budget_evidence_invalid")
					}
					seen[key] = true
					if e = walk(depth + 1); e != nil {
						return e
					}
				}
				end, e := d.Token()
				if e != nil || end != json.Delim('}') {
					return fail("budget_evidence_invalid")
				}
			case '[':
				for d.More() {
					if e = walk(depth + 1); e != nil {
						return e
					}
				}
				end, e := d.Token()
				if e != nil || end != json.Delim(']') {
					return fail("budget_evidence_invalid")
				}
			default:
				return fail("budget_evidence_invalid")
			}
		}
		return nil
	}
	if walk(0) != nil {
		return fail("budget_evidence_invalid")
	}
	if _, e := d.Token(); e != io.EOF {
		return fail("budget_evidence_invalid")
	}
	// Exact sidecar top-level spelling prevents encoding/json case folding.
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil {
		return fail("budget_evidence_invalid")
	}
	for k, v := range fields {
		if k != "version" && k != "high_water" && k != "tickets" && k != "plans" {
			return fail("budget_evidence_invalid")
		}
		if bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
			return fail("budget_evidence_invalid")
		}
	}
	if fields["version"] == nil || fields["high_water"] == nil || fields["tickets"] == nil {
		return fail("budget_evidence_invalid")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(dst) != nil {
		return fail("budget_evidence_invalid")
	}
	var tickets []map[string]json.RawMessage
	if json.Unmarshal(fields["tickets"], &tickets) != nil {
		return fail("budget_evidence_invalid")
	}
	required := []string{"engagement_id", "admitted_at", "kind", "units", "mode", "limit", "window_seconds", "count_before", "count_after"}
	for _, ticket := range tickets {
		for _, k := range required {
			if ticket[k] == nil || bytes.Equal(bytes.TrimSpace(ticket[k]), []byte("null")) {
				return fail("budget_evidence_invalid")
			}
		}
		for k, v := range ticket {
			known := k == "plan_id" || k == "role"
			for _, name := range required {
				known = known || k == name
			}
			if !known || bytes.Equal(bytes.TrimSpace(v), []byte("null")) {
				return fail("budget_evidence_invalid")
			}
		}
	}
	if raw := fields["plans"]; raw != nil {
		var plans []json.RawMessage
		if json.Unmarshal(raw, &plans) != nil {
			return fail("budget_evidence_invalid")
		}
		for _, p := range plans {
			if _, e := admissionrecord.Decode(p); e != nil {
				return fail("budget_evidence_invalid")
			}
		}
	}
	return nil
}
func loadState(ctx context.Context, r *os.Root, b *scanBudget) (state, error) {
	st := state{Version: 2, Tickets: []Ticket{}, Plans: []PlanGrant{}}
	data, err := b.read(ctx, r, stateName, b.bounds.stateBytes)
	if os.IsNotExist(err) {
		return st, nil
	}
	if err != nil {
		return st, safeError(err)
	}
	st = state{}
	if strictState(data, &st) != nil || (st.Version != 1 && st.Version != 2 && st.Version != 3) || st.HighWater == "" || st.Tickets == nil || len(st.Tickets)+len(st.Plans) > b.bounds.tickets || (st.Version == 1 && st.Plans != nil) {
		return st, fail("budget_evidence_invalid")
	}
	if st.Version == 1 {
		for _, t := range st.Tickets {
			if t.Kind != KindAsk || t.PlanID != "" || t.Role != "" {
				return st, fail("budget_evidence_invalid")
			}
		}
	}
	if st.Version < 3 {
		for _, g := range st.Plans {
			if g.Kind == KindAskPlan {
				return st, fail("budget_evidence_invalid")
			}
		}
	}
	if st.Version >= 2 && st.Plans == nil {
		return st, fail("budget_evidence_invalid")
	}
	return st, nil
}
func (s Service) loadRows(ctx context.Context, r *os.Root, b *scanBudget) ([]Row, map[string]RowAdmission, error) {
	dir, err := r.Open(".")
	if err != nil {
		return nil, nil, safeError(err)
	}
	defer dir.Close()
	rows := []Row{}
	admissions := map[string]RowAdmission{}
	count := 0
	for {
		if err = check(ctx); err != nil {
			return nil, nil, err
		}
		names, e := dir.Readdirnames(128)
		for _, name := range names {
			if err = check(ctx); err != nil {
				return nil, nil, err
			}
			if !strings.HasSuffix(name, ".json") || strings.HasSuffix(name, ".lease.json") || strings.HasSuffix(name, ".panel-synthesis.json") {
				continue
			}
			id := strings.TrimSuffix(name, ".json")
			if !validID(id) {
				s.ignoredNonEvidence(name)
				continue
			}
			count++
			if count > b.bounds.entries {
				return nil, nil, fail("budget_evidence_invalid")
			}
			var row *registry.Row
			err := registry.WithAdmissionReadLock(ctx, r, id, func() error {
				data, e := b.read(ctx, r, name, b.bounds.rowBytes)
				if e != nil {
					return e
				}
				row, e = registry.DecodeStoredRowForReading(data)
				if e != nil || row.EngagementID != id {
					return fail("budget_evidence_invalid")
				}
				return nil
			})
			if e := check(ctx); e != nil {
				return nil, nil, e
			}
			if errors.Is(err, registry.ErrLocked) {
				return nil, nil, &Error{Code: "budget_locked", Job: id}
			}
			if err != nil {
				return nil, nil, safeError(err)
			}
			original, hasOriginal := registry.MCPAdmissionOf(row)
			switch row.Verb {
			case KindAsk:
			case "hire", "harness", "council":
				// An MCP hire's immutable original grant is the exception: it
				// is a shared-pool charge and must remain in the evidence set.
				if !hasOriginal {
					continue
				}
			default:
				return nil, nil, fail("budget_evidence_invalid")
			}
			if row.AskPlanGrant != nil {
				admissions[id] = RowAdmission{Grant: *row.AskPlanGrant, Role: row.AskPlanRole}
			}
			rows = append(rows, Row{ID: row.EngagementID, Verb: row.Verb, CreatedAt: row.CreatedAt})
			if hasOriginal {
				role := "parent"
				if original.VoiceIndex != nil {
					role = "voice_" + strconv.Itoa(*original.VoiceIndex)
				}
				admissions[id] = RowAdmission{Grant: original.Grant, Role: role}
			}
		}
		if e == io.EOF {
			return rows, admissions, nil
		}
		if e != nil {
			return nil, nil, safeError(e)
		}
	}
}

func loadRows(ctx context.Context, r *os.Root, b *scanBudget) ([]Row, map[string]RowAdmission, error) {
	return (Service{}).loadRows(ctx, r, b)
}

func (s Service) persist(ctx context.Context, r *os.Root, canonical string, st state, b limits) error {
	if err := check(ctx); err != nil {
		return err
	}
	data, err := json.Marshal(st)
	if err != nil || int64(len(data)) > b.stateBytes {
		return fail("budget_evidence_invalid")
	}
	if s.beforeCommit != nil {
		s.beforeCommit()
	}
	if err = check(ctx); err != nil {
		return err
	}
	nonce := make([]byte, 16)
	if _, err = rand.Read(nonce); err != nil {
		return fail("budget_io_error")
	}
	temp := ".ask-admissions.tmp-" + hex.EncodeToString(nonce)
	f, err := r.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return safeError(err)
	}
	defer r.Remove(temp)
	if _, err = f.Write(data); err != nil {
		f.Close()
		return safeError(err)
	}
	if err = check(ctx); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return safeError(err)
	}
	if err = f.Close(); err != nil {
		return safeError(err)
	}
	if err = check(ctx); err != nil {
		return err
	}
	dir, err := r.Open(".")
	if err != nil {
		return safeError(err)
	}
	defer dir.Close()
	if err = replaceState(ctx, dir, canonical, temp); err != nil {
		return safeError(err)
	}
	if s.afterReplace != nil {
		s.afterReplace()
	}
	if err = syncDirectory(dir); err != nil {
		return &Error{Code: "budget_io_error", Uncertain: true}
	}
	if err = check(ctx); err != nil {
		return &Error{Code: "budget_deadline_exceeded", Uncertain: true}
	}
	return nil
}

// Admit is the only granting API. The kernel lock covers evidence scan and
// durable reservation, not ask preparation or provider execution.
func (s Service) Admit(ctx context.Context, root string, q Request, p Policy) (Decision, error) {
	if !validID(q.ID) || q.Kind != KindAsk || q.Units != 1 {
		return Decision{}, fail("budget_config_invalid")
	}
	return s.admit(ctx, root, q, nil, p)
}
func (s Service) admit(ctx context.Context, root string, q Request, plan *PlanRequest, p Policy) (Decision, error) {
	if err := p.validate(); err != nil {
		return Decision{}, err
	}
	ctx, cancel := s.context(ctx)
	defer cancel()
	if err := check(ctx); err != nil {
		return Decision{}, err
	}
	r, canonical, err := openRoot(root, true)
	if err != nil {
		return Decision{}, safeError(err)
	}
	defer r.Close()
	stop := s.tellIfSlow("peer: waiting for another ask in this project to be counted against the hourly limit")
	lock, err := acquire(ctx, r, s.limit())
	stop()
	if err != nil {
		return Decision{}, err
	}
	defer s.tellIfSlow("peer: still counting this ask against the hourly limit; the disk may be slow")()
	defer lock.Close()
	defer unlock(lock)
	b := scanBudget{bounds: s.getLimits(), afterReadChunk: s.afterReadChunk}
	st, err := loadState(ctx, r, &b)
	if err != nil {
		return Decision{}, err
	}
	rows, admissions, err := s.loadRows(ctx, r, &b)
	if err != nil {
		return Decision{}, err
	}
	id := q.ID
	if plan != nil {
		id = plan.ID
	}
	// Ask-plan tombstones retain identity beyond the rolling charging window.
	if plan != nil && plan.Kind == KindAskPlan {
		for _, g := range st.Plans {
			if g.PlanID == plan.ID {
				if g.Kind != KindAskPlan || g.RequestSHA256 != plan.RequestSHA256 || !reflect.DeepEqual(g.Slots, plan.Slots) {
					return Decision{}, fail("budget_plan_conflict")
				}
				if e := validateSnapshot(ctx, s, st, rows, admissions); e != nil {
					return Decision{}, e
				}
				return Decision{replay: true, original: &g, Admitted: false, ID: g.PlanID, Mode: g.Mode, Limit: g.Limit, WindowSeconds: g.WindowSeconds, CountBefore: g.CountBefore, CountAfter: g.CountAfter, ChargedUnits: g.ChargedUnits, CountUnit: g.CountUnit, PoolScope: g.PoolScope, EffectiveNow: g.AdmittedAt}, nil
			}
		}
	}
	d, evalErr := evaluatePool(p, s.now(), id, plan, Evidence{HighWater: st.HighWater, Rows: rows, Tickets: st.Tickets, Plans: st.Plans, Admissions: admissions}, func() error { return check(ctx) })
	if plan != nil && plan.Kind == KindAskPlan && Code(evalErr) == "budget_already_admitted" {
		return Decision{}, fail("budget_plan_conflict")
	}
	if evalErr != nil && Code(evalErr) != "budget_exceeded" {
		return Decision{}, evalErr
	}
	st.HighWater = d.EffectiveNow
	kept := []Ticket{}
	high, _ := parseStamp(st.HighWater)
	for _, t := range st.Tickets {
		if err = check(ctx); err != nil {
			return Decision{}, err
		}
		at, _ := parseStamp(t.AdmittedAt)
		if t.Kind == KindAskPlan || at.After(high.Add(-time.Duration(MaxWindowSeconds)*time.Second)) {
			kept = append(kept, t)
		}
	}
	st.Tickets = kept
	keptPlans := []PlanGrant{}
	for _, g := range st.Plans {
		at, _ := parseStamp(g.AdmittedAt)
		if g.Kind == KindAskPlan || at.After(high.Add(-time.Duration(MaxWindowSeconds)*time.Second)) {
			keptPlans = append(keptPlans, g)
		}
	}
	st.Plans = keptPlans
	st.Version = 2
	for _, g := range st.Plans {
		if g.Kind == KindAskPlan {
			st.Version = 3
		}
	}
	if plan != nil && plan.Kind == KindAskPlan {
		st.Version = 3
	}
	if d.Admitted {
		needed := 1
		if plan != nil {
			needed = len(plan.Slots) + 1
		}
		if len(st.Tickets)+len(st.Plans)+needed > b.bounds.tickets {
			if plan != nil && plan.Kind == KindAskPlan {
				return Decision{}, fail("budget_store_full")
			}
			return Decision{}, fail("budget_evidence_invalid")
		}
		if plan == nil {
			st.Tickets = append(st.Tickets, d.ticket())
		} else {
			g := grantFor(d, *plan)
			d.original = &g
			st.Plans = append(st.Plans, g)
			for i, slot := range g.Slots {
				st.Tickets = append(st.Tickets, Ticket{ID: slot.ID, AdmittedAt: g.AdmittedAt, Kind: g.Kind, Units: 1, Mode: g.Mode, Limit: g.Limit, WindowSeconds: g.WindowSeconds, CountBefore: g.CountBefore + i, CountAfter: g.CountBefore + i + 1, PlanID: g.PlanID, Role: slot.Role})
			}
		}
	}
	if err = s.persist(ctx, r, canonical, st, b.bounds); err != nil {
		return Decision{}, err
	}
	return d, evalErr
}

const snapshotReads = 5

func (s Service) snapshot(ctx context.Context, root string) (*state, error) {
	r, _, err := openRoot(root, false)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, safeError(err)
	}
	defer r.Close()
	var st state
	for reads := 1; ; reads++ {
		b := scanBudget{bounds: s.getLimits(), afterReadChunk: s.afterReadChunk}
		if st, err = loadState(ctx, r, &b); err == nil {
			break
		}
		if reads == snapshotReads || ctx.Err() != nil {
			return nil, err
		}
		time.Sleep(time.Duration(reads) * time.Millisecond)
	}
	ids := map[string]bool{}
	for _, t := range st.Tickets {
		ids[t.ID] = true
	}
	for _, g := range st.Plans {
		ids[g.PlanID] = true
		for _, slot := range g.Slots {
			ids[slot.ID] = true
		}
	}
	qid := "eng_lookup_0"
	for i := 1; ids[qid]; i++ {
		if err := check(ctx); err != nil {
			return nil, err
		}
		qid = "eng_lookup_" + strconv.Itoa(i)
	}
	_, err = evaluate(Policy{Limit: DefaultLimit, WindowSeconds: DefaultWindowSeconds, Off: true}, s.now(), Request{qid, KindAsk, 1}, Evidence{HighWater: st.HighWater, Tickets: st.Tickets, Plans: st.Plans}, func() error { return check(ctx) })
	if err != nil {
		return nil, err
	}
	return &st, nil
}

// Lookup takes no lock, so it reads again when an admission replaces the file. It grants nothing.
func (s Service) Lookup(ctx context.Context, root, id string) (*LookupRecord, error) {
	if !validID(id) {
		return nil, fail("budget_config_invalid")
	}
	ctx, cancel := s.context(ctx)
	defer cancel()
	if err := check(ctx); err != nil {
		return nil, err
	}
	st, err := s.snapshot(ctx, root)
	if err != nil || st == nil {
		return nil, err
	}
	for _, t := range st.Tickets {
		if t.ID == id {
			return &LookupRecord{Ticket: t}, nil
		}
	}
	return nil, nil
}
func (s Service) LookupPlan(ctx context.Context, root, id string) (*PlanLookupRecord, error) {
	if !validID(id) {
		return nil, fail("budget_config_invalid")
	}
	ctx, cancel := s.context(ctx)
	defer cancel()
	if err := check(ctx); err != nil {
		return nil, err
	}
	st, err := s.snapshot(ctx, root)
	if err != nil || st == nil {
		return nil, err
	}
	for _, g := range st.Plans {
		if g.PlanID == id {
			return &PlanLookupRecord{Grant: g}, nil
		}
	}
	return nil, nil
}
