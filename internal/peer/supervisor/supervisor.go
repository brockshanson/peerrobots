package supervisor

import (
	"fmt"
	"os"
	"sync"
	"time"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

// DefaultLeaseTTL / DefaultRenewInterval are the production defaults,
// pinned here by name rather than left as magic literals at each call
// site — cheap, and it closes the gap where a typo swapping these two
// would pass every other test in this package.
const (
	DefaultLeaseTTL      = 5 * time.Minute
	DefaultRenewInterval = time.Minute

	// Bounds idle-run effect-observation gaps to eight minutes.
	maxPowerOfTwoBackoffRenewals = 8
)

const tierSession = "session"

// Options configures one Start call. Every field has a documented default
// applied by Start; only EngagementID is required.
type Options struct {
	// EngagementID is the row this lease attests. Required.
	EngagementID string

	// DriverTier is the row's driver_tier. Start refuses "session" with an
	// error and creates no lease file.
	DriverTier string

	// LeaseDir is the sidecar root — same directory as the registry root
	// by convention: same root, same key, same lifetime. Defaults to
	// DefaultLeaseDir (== registry.DefaultRoot).
	LeaseDir string

	// Pid is the renewing process's pid, recorded on the lease and emitted
	// on lease_renewed events. Defaults to os.Getpid(): the lease attests
	// the `peer` process itself, not the provider.
	Pid int

	// Host is the writing host, recorded on the lease. Comparability is
	// host identity: a lease is comparable only on the host that wrote
	// it. Defaults to os.Hostname().
	Host string

	// TTL / RenewInterval override the production defaults — needed for
	// tests that prove the ticker fires and stop() actually stops without
	// a real 5-minute wait.
	TTL           time.Duration
	RenewInterval time.Duration

	// Now overrides the clock used to stamp renewed_at/lease_expires_at.
	// Defaults to time.Now. Injectable so evaluator-facing tests can drive
	// the arithmetic without a real wait.
	Now func() time.Time

	// ClockSource is recorded on the lease and on every lease_renewed
	// event. Defaults to "local" — nothing in this package stamps a
	// server clock.
	ClockSource string

	// Events, when non-nil, is the *pevent.Writer lease_renewed events are
	// appended through. This MUST be the same Writer instance the launch
	// transaction already constructed — sharing it means no new writer,
	// no new sequence space, and no dependency on a separate cross-process
	// writer_id mechanism. A nil Events is legal (no telemetry, lease
	// mechanism still works) — kept nil-safe the same way the driver
	// Runner tap is.
	Events *pevent.Writer

	// AgentID / RoleID label the emitted events (event.v2.json's
	// agent_id/role_id). Defaults to "peer"/"supervisor".
	AgentID string
	RoleID  string

	// EventEvery decides whether renewal number n emits a lease_renewed
	// event (first renewal always emits, then a backoff — the sidecar
	// carries the high-frequency truth, the event log is for consumers).
	// Defaults to PowerOfTwoBackoff.
	EventEvery func(renewalCount int) bool

	// ProviderPidProbe is the renewal-time probe of the provider CHILD pid
	// (Lease.ProviderPid), distinct from any probe a status reader
	// injects at query time (internal/peer/status.Options.Probe) — this
	// one runs inside the renewal goroutine itself, on peer's own clock,
	// so ProviderChildSeenAt can be stamped "child last confirmed alive at
	// renewal N" even if peer is killed before the next status read ever
	// happens. Defaults to DefaultPidProbe. Injectable like Now, for
	// deterministic tests.
	ProviderPidProbe PidProbe
}

type supervisor struct {
	opts Options

	mu                sync.Mutex
	renewalCount      int
	providerPid       *int
	providerStartedAt string
	childSeenAt       string
	firstOutputAt     string
	stopped           bool
	// writeMu serializes sidecar writes so the periodic renewal and an
	// out-of-cycle SetProviderPid rewrite cannot publish out of order.
	writeMu   sync.Mutex
	published bool

	stop func()
}

// Handle is what Start returns in place of a bare stop func(): the
// lease-owning caller needs two capabilities on the SAME running
// supervisor — stop it, and record the provider child's pid once Invoke
// has spawned it — and a bare func() cannot carry a second method. A nil
// *Handle is safe to call either method on (mirrors EnableTelemetry's
// nil-safety discipline elsewhere in this codebase): a failed Start
// returns (nil, nil, err), and a caller that skips the error check gets a
// no-op rather than a nil-pointer panic.
type Handle struct {
	s *supervisor
}

// Stop idempotently stops the renewal goroutine and best-effort removes the
// lease sidecar. See stopFn's construction in Start for the join-before-
// remove ordering this delegates to.
func (h *Handle) Stop() {
	if h == nil || h.s == nil {
		return
	}
	h.s.stop()
}

// SetProviderPid records the provider child's pid and performs one
// immediate out-of-cycle lease rewrite so the on-disk lease carries it
// within milliseconds of spawn rather than up to one RenewInterval later
// (closing a potential one-minute loss window). Nil-safe. Safe to call at
// most once per run in production
// (a Runner captures cmd.Process.Pid exactly once, at cmd.Start()); calling
// it again simply re-stamps a new pid, which is not a case production
// exercises but is not unsafe either.
func (h *Handle) SetProviderPid(pid int) {
	h.SetProviderPidAt(pid, time.Time{})
}

// SetProviderPidAt lets the lease and durable lane share one observation.
func (h *Handle) SetProviderPidAt(pid int, at time.Time) {
	if h == nil || h.s == nil {
		return
	}
	h.s.setProviderPid(pid, at)
}

// SetFirstOutputAt records the first raw stdout/stream observation made by
// the provider parser. It is idempotent: later lines cannot move the first
// observation forward. The out-of-cycle rewrite makes the fact visible to a
// concurrent status reader without waiting for the next lease renewal.
func (h *Handle) SetFirstOutputAt(at time.Time) {
	if h == nil || h.s == nil {
		return
	}
	h.s.setFirstOutputAt(at)
}

// Start begins renewing a lease for opts.EngagementID: it writes the FIRST
// renewal synchronously (renewal_count: 1) before returning, then starts a
// background goroutine that renews every opts.RenewInterval until stop() is
// called. stop() is idempotent, JOINS the renewal goroutine (unbounded —
// see the stopFn doc comment below for why, and for the one hazard that
// join accepts), and only then best-effort removes the sidecar file
// (release-on-exit is best-effort by design — see evaluator.go's ladder
// rung 1 doc comment; "best-effort" describes whether the removal can
// fail, not whether something else is allowed to undo it afterward).
//
// Refuses opts.DriverTier == "session": returns an error and creates no
// lease file — a tier-2 row's lease IS its Workflow session.
//
// Start's first return value is a *Handle rather than a bare stop func()
// — see the Handle doc comment for why.
func Start(opts Options) (handle *Handle, lease *Lease, err error) {
	if opts.EngagementID == "" {
		return nil, nil, fmt.Errorf("supervisor: EngagementID is required")
	}
	if opts.DriverTier == tierSession {
		return nil, nil, fmt.Errorf("supervisor: refuses driver_tier=%q (tier-2 engagements do not heartbeat; their lease is the session's, budget-and-reaper.md §5.2)", tierSession)
	}
	if opts.LeaseDir == "" {
		opts.LeaseDir = DefaultLeaseDir
	}
	if opts.TTL <= 0 {
		opts.TTL = DefaultLeaseTTL
	}
	if opts.RenewInterval <= 0 {
		opts.RenewInterval = DefaultRenewInterval
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Pid == 0 {
		opts.Pid = os.Getpid()
	}
	if opts.Host == "" {
		h, herr := os.Hostname()
		if herr != nil {
			h = "unknown"
		}
		opts.Host = h
	}
	if opts.ClockSource == "" {
		opts.ClockSource = "local"
	}
	if opts.AgentID == "" {
		opts.AgentID = "peer"
	}
	if opts.RoleID == "" {
		opts.RoleID = "supervisor"
	}
	if opts.EventEvery == nil {
		opts.EventEvery = PowerOfTwoBackoff
	}
	if opts.ProviderPidProbe == nil {
		opts.ProviderPidProbe = DefaultPidProbe
	}

	s := &supervisor{opts: opts, renewalCount: 1}

	first, err := s.renew(1)
	if err != nil {
		return nil, nil, err
	}

	done := make(chan struct{})
	exited := make(chan struct{})
	ticker := time.NewTicker(opts.RenewInterval)
	go func() {
		defer close(exited)
		for {
			select {
			case <-ticker.C:
				s.mu.Lock()
				s.renewalCount++
				n := s.renewalCount
				s.mu.Unlock()
				_, _ = s.renew(n)
			case <-done:
				ticker.Stop()
				return
			}
		}
	}()

	var once sync.Once
	stopFn := func() {
		once.Do(func() {
			s.mu.Lock()
			s.stopped = true
			s.mu.Unlock()
			close(done)
			<-exited
			s.releaseSidecar()
		})
	}
	s.stop = stopFn
	return &Handle{s: s}, first, nil
}

func (s *supervisor) renew(n int) (*Lease, error) {
	l, err := s.writeSidecar(n)
	if err != nil {
		return nil, err
	}
	if s.opts.Events != nil && s.opts.EventEvery(n) {
		_, _ = s.opts.Events.Append(s.opts.EngagementID, pevent.LeaseRenewed, s.opts.AgentID, s.opts.RoleID, map[string]interface{}{
			"lease_ttl_seconds": l.LeaseTTLSeconds,
			"renewal_count":     l.RenewalCount,
			"pid":               l.Pid,
			"lease_expires_at":  l.LeaseExpiresAt,
			"clock_source":      l.ClockSource,
		})
	}
	return l, nil
}

func (s *supervisor) writeSidecar(n int) (*Lease, error) {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	now := s.opts.Now()

	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return nil, fmt.Errorf("supervisor: already stopped")
	}
	n = max(n, s.renewalCount)
	var providerPid *int
	if s.providerPid != nil {
		pid := *s.providerPid
		providerPid = &pid
		if s.opts.ProviderPidProbe(pid) {
			s.childSeenAt = now.UTC().Format(time.RFC3339)
		}
	}
	childSeenAt := s.childSeenAt
	providerStartedAt := s.providerStartedAt
	firstOutputAt := s.firstOutputAt
	s.mu.Unlock()

	l := &Lease{
		LeaseSchemaVersion:  LeaseSchemaVersion,
		EngagementID:        s.opts.EngagementID,
		Pid:                 s.opts.Pid,
		Host:                s.opts.Host,
		ClockSource:         s.opts.ClockSource,
		RenewedAt:           now.UTC().Format(time.RFC3339),
		LeaseExpiresAt:      now.Add(s.opts.TTL).UTC().Format(time.RFC3339),
		LeaseTTLSeconds:     int(s.opts.TTL / time.Second),
		RenewalCount:        n,
		ProviderPid:         providerPid,
		ProviderStartedAt:   providerStartedAt,
		ProviderChildSeenAt: childSeenAt,
		FirstOutputAt:       firstOutputAt,
	}
	if err := s.publishSidecar(l); err != nil {
		return nil, err
	}
	return l, nil
}

func (s *supervisor) setProviderPid(pid int, at time.Time) {
	s.mu.Lock()
	if s.stopped {
		s.mu.Unlock()
		return
	}
	p := pid
	s.providerPid = &p
	if s.providerStartedAt == "" {
		if at.IsZero() {
			at = s.opts.Now()
		}
		s.providerStartedAt = at.UTC().Format(time.RFC3339Nano)
	}
	n := s.renewalCount
	s.mu.Unlock()
	_, _ = s.writeSidecar(n)
}

func (s *supervisor) setFirstOutputAt(at time.Time) {
	s.mu.Lock()
	if s.stopped || s.firstOutputAt != "" {
		s.mu.Unlock()
		return
	}
	s.firstOutputAt = at.UTC().Format(time.RFC3339Nano)
	n := s.renewalCount
	s.mu.Unlock()
	_, _ = s.writeSidecar(n)
}

// PowerOfTwoBackoff is the default lease_renewed emission policy: emit on
// renewal 1, 2, 4, 8, then every eighth renewal (16, 24, 32, ...). The
// sidecar carries the high-frequency truth; this cap keeps the event-log
// sample, and thus its effect observation, bounded during idle stretches.
func PowerOfTwoBackoff(renewalCount int) bool {
	if renewalCount <= 0 {
		return false
	}
	return renewalCount&(renewalCount-1) == 0 || renewalCount%maxPowerOfTwoBackoffRenewals == 0
}
