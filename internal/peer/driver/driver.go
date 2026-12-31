// Package driver defines the interface every seat implements (contracts
// §2.2): Driver at the base, segregated into Launcher (tier 1,
// process-scoped: codex, gemini) and Adopter (tier 2, session-scoped:
// harness). This slice implements only the codex Launcher
// (internal/peer/driver/codex); the interface is shaped for three seats so
// gemini and claude slot in later without a redesign.
package driver

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

// SeatID names a seat (codex, gemini, claude, ...). Deliberately a string,
// not an enum: seats are configuration (engagement.v1.json's own "seat"
// property comment), and hard-coding the list here would make adding one a
// schema change.
type SeatID string

// Tier is process (tier 1, CLI-launchable) or session (tier 2,
// natively-launched and adopted).
type Tier string

const (
	TierProcess Tier = "process"
	TierSession Tier = "session"
)

type AgentsLink struct{ Outer, Inner string }

// Engagement is the minimal view of a registry row a driver needs to act:
// enough to invoke, capture, and fence, without giving the driver write
// access to the registry itself (that stays the launch transaction's job).
type Engagement struct {
	EngagementID   string
	Seat           SeatID
	ModelRequested string
	// Fence is the exact preflight grant for this provider turn. Launchers
	// may only lower this profile after execution: retaining it on the
	// engagement avoids reconstructing a result fence from mutable Driver
	// state when a post-run check invalidates a claim.
	Fence fence.Profile
	// EffortRequested is the codex seat's per-call reasoning-effort override
	// (askseat.ResolveEffort's result), mirroring ModelRequested's shape: a
	// driver reads it per call rather than at construction so a detached
	// worker that reconstructs its Launcher from a stored registry row
	// (resolveAskLauncher(row.Seat, row.ModelRequested, ...)) can carry the
	// originally-resolved effort forward the same way. Empty for every seat
	// but codex, which has no equivalent knob.
	EffortRequested string
	// Turn is the turn number the caller is about to produce (1-based once
	// a provider is invoked; 0 is reserved for a preflight refusal that
	// never reached the provider — contracts §3).
	Turn int
	// Workdir is the absolute path the seat executes in for this turn, when
	// the engagement is worktree- or live-scoped. Nil means
	// "the driver's own default" (ask's read-only, no-cwd-override path).
	// REGISTRY STATE when set — the caller (engage.Hire) is responsible for
	// persisting it on the row, not just handing it to the driver for one
	// call (delegation-surface.md §4: containment must survive a resume).
	Workdir *string
	// OwnScratch marks Workdir as the private folder peer made for this ask,
	// not a git worktree: a driver may write its own control files there.
	OwnScratch bool
	Caller     role.Caller
	// BaseCommit is the commit a hire's worktree started from. The job cannot
	// change what it lists. Empty for an ask.
	BaseCommit string
	AgentsLink AgentsLink
	// Project is what an ask may read outside Workdir, or nil. A launcher set
	// to read the project must not start without it.
	Project *project.View
	// ReadAlso can hold links and hidden files. Drivers follow the first and close the second.
	ReadAlso      []string
	CloseAlso     []string
	CommandOutput func(string)
	// Continuation is the prior turn's handle, when this call is a Resume
	// rather than a fresh Invoke. Nil for a first turn. A Launcher's Resume
	// implementation reads this to address the provider's own thread/
	// conversation id.
	Continuation *EngagementContinuation
	// MaxAICredits is Copilot's optional cap; nil leaves it uncapped and values below its floor are rejected.
	MaxAICredits *int
	// FirstOutput records the first raw stdout observation made at
	// a streaming parser. Engage supplies the live supervisor callback; nil
	// keeps direct driver callers on their existing capture path.
	FirstOutput func(time.Time)
}

// EngagementContinuation is the minimal continuation handle a Launcher's
// Resume needs — kind plus id, mirroring envelope.Continuation /
// registry.ContinuationRef without importing either package here (driver is
// the lower layer both of those build on).
type EngagementContinuation struct {
	Kind string
	ID   *string
}

// Driver is what every seat implements, in every tier (contracts §2.2).
type Driver interface {
	Seat() SeatID
	Tier() Tier
	// Capture normalizes one turn of raw provider output into an Envelope.
	Capture(ctx context.Context, raw io.Reader, e *Engagement) (*envelope.Envelope, error)
	// Fence reports the profile this driver can actually enforce for a
	// request, marking each slat enforced or honor. Never an aspirational
	// profile (contracts §2.2).
	Fence(req fence.Request) (fence.Profile, error)
}

// Launcher is implemented by TIER 1 (process-scoped) drivers only: codex, gemini.
type Launcher interface {
	Driver
	Invoke(ctx context.Context, e *Engagement, brief string) (*envelope.Envelope, error)
	Resume(ctx context.Context, e *Engagement, msg string) (*envelope.Envelope, error)
}

type SignInPreflighter interface {
	PreflightSignIn(ctx context.Context, e *Engagement) error
}

type SignInError struct {
	Seat    SeatID
	Code    string
	Message string
	// Fix is a trusted, human-readable local remedy.
	Fix string
}

const (
	SignInNotSignedIn    = "not_signed_in"
	SignInFenceSetupFail = "fence_setup_failed"
	SignInContract       = "driver_contract_violation"
	// SignInUnmeasured means the descriptor table has no measured location for
	// this platform. It is distinct from an observed signed-out state so a
	// caller does not prescribe a login that the driver did not test.
	SignInUnmeasured  = "unmeasured"
	SignInSeatMissing = "seat_missing"
	SignInTimedOut    = "timed_out"
)

// SignInCode preserves the legacy treatment of an untyped preflight error as
// a signed-out refusal while allowing production drivers to distinguish a
// failed scoped-leg construction from missing credentials.
func SignInCode(err error) string {
	var signInErr *SignInError
	if errors.As(err, &signInErr) && signInErr.Code != "" {
		return signInErr.Code
	}
	return SignInNotSignedIn
}

func (e *SignInError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// ResumeIncapable marks a launcher whose Resume entry point is deliberately
// unavailable. It is a negative capability, not a claim that an unmarked
// launcher will complete: call-time provider failures retain normal custody.
type ResumeIncapable interface {
	ResumeUnsupported() bool
}

// Adopter is implemented by TIER 2 (session-scoped) drivers only: harness.
// Not implemented in this slice; declared here so the interface
// segregation contracts §2.2 specifies is visible at the type level from
// the first seat onward.
type Adopter interface {
	Driver
	Adopt(ctx context.Context, e *Engagement, h HarnessHandle) error
}

// HarnessHandle is a placeholder for the tier-2 native-launch handle
// defines. Not filled in by this slice.
type HarnessHandle struct {
	SessionID string
}

// FenceAdvisor is implemented by drivers whose sandbox denies operations
// the fence's slat vocabulary cannot express. A
// driver that implements it returns prose to prepend to every hire brief
// so the seat is TOLD, structurally, rather than left to infer a denial it
// cannot distinguish from a genuine regression. A driver that does not
// implement it contributes nothing — no seat-specific knowledge leaks into
// the seat-agnostic hire transaction for seats with no such gap.
type FenceAdvisor interface {
	FenceAdvisory(req fence.Request) string
}

// UntestedVersionWarner is a launcher that starts on a CLI version whose
// limits were never tested. After Fence, UntestedVersionWarning is the notice
// to show, or "" when the version is tested or anything else is also wrong.
type UntestedVersionWarner interface {
	UntestedVersionWarning() string
}

// LimitAdvisor says, after Fence, how to get limits that are not held, or "".
type LimitAdvisor interface {
	LimitAdvice() string
}

// UntestedVersionAdvice is the shared wording behind LimitAdvice.
func UntestedVersionAdvice(program, installed, tested, fix string) string {
	return fmt.Sprintf("this machine has %s %s, and peer tested its sandbox on %s. %s", program, installed, tested, fix)
}

// LaunchReach is what a launch can do before any limit is applied to it.
type LaunchReach struct {
	WritesWorkdir bool
	RunsCommands  bool
	OpensNoFiles  bool
	TextInPrompt  bool
}

// ReadLimiter is a launcher that can keep file reads to the engagement's
// folder. CanLimitReads changes nothing. LimitReads turns that on for every later launch and reports whether
// it will hold. After true, a launch that cannot apply it must not start.
type ReadLimiter interface {
	CanLimitReads() bool
	LimitReads() bool
}

// ProjectReader is a launcher that can keep an ask's file reads to its own
// folder and Engagement.Project. Its methods work like ReadLimiter's.
type ProjectReader interface {
	CanReadProject() bool
	ReadProject() bool
}

// ProjectOpener opens Engagement.Project to the file tools of an ask without a read limit. False means they cannot open it.
type ProjectOpener interface{ OpenProject() bool }

// JobReadLimiter is ReadLimiter for a hire, which also writes and runs
// commands. After LimitJobReads returns true, a launch that cannot hold the
// limit must not start.
type JobReadLimiter interface {
	CanLimitJobReads() bool
	LimitJobReads() bool
}

// BuildReader keeps a hire to its worktree and build tools without LimitJobReads, which also changes its network rules.
type BuildReader interface{ KeepsJobReads() bool }

// BuildOpener is a launcher that may leave ReadAlso out, because the program's own sandbox runs the job.
type BuildOpener interface{ OpensBuildReads() bool }

type SecretsLimiter interface {
	LimitSecrets() bool
}

// OwnFencer is a launcher that can run its jobs in peer's own fence instead of
// the vendor's. UseOwnFence reports whether later launches will.
type OwnFencer interface {
	UseOwnFence() bool
}

// OwnFenceOff ends the reason a job did not start in peer's fence, when nothing asked for that fence.
const OwnFenceOff = ". To use the agent's own sandbox instead, set `secrets: anything` in policy.yaml. Its commands could then read the environment variables of your other programs"

type LimitResetter interface {
	ResetLimits()
}

// SiteOpener is a launcher that can hold the commands its peer runs to a list
// of sites. OpenSites says why it cannot, or nil when every later launch is.
type SiteOpener interface {
	OpenSites(sites []string) error
}

type WebSearcher interface {
	CanSearchWeb() bool
	SearchWeb() bool
}

type SearchHelper struct {
	Seat, Provider string
	Search         func(ctx context.Context, question string) (answer, engagementID string, err error)
}

type SearchBorrower interface {
	BorrowSearch(find func() (SearchHelper, error))
}

// ReachReporter reports a launch's reach from the same configuration that
// builds its arguments. A fence request can ask for less than the launch does,
// so the request is not evidence of reach.
type ReachReporter interface {
	LaunchReach() LaunchReach
}
