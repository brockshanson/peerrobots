package engage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

// AskKillResult is the durable outcome of an explicit `peer ask kill`.
// Outcome is cancelled after this call terminalizes a live row,
// not_signalled when a stale lease cannot safely authorize a signal, and
// otherwise names the terminal state that made the call an idempotent no-op.
type AskKillResult struct {
	EngagementID string
	Outcome      string
	NoOp         bool
	Signaled     bool
	// ConfirmedStranded means an operator used the explicit escape hatch
	// after normal kill could not safely signal a worker. It is error, not
	// retired: the command has cleared a stranded row, not claimed to have
	// cancelled a process it could not reach.
	ConfirmedStranded bool
	Warnings          []string
}

// KillAsk cancels one detached ask. It holds the row's lock from the check to
// the record, and saves its receipt before it signals. So the worker can't
// start meanwhile, record the cancel as a failure, or die with the lock.
func KillAsk(opts AskOptions, events *pevent.Writer, engagementID string) (*AskKillResult, error) {
	if engagementID == "" {
		return nil, fmt.Errorf("engage: ask kill: empty engagement id")
	}
	opts = normalizeAskOptions(opts)
	row, err := registry.Load(opts.RegistryRoot, engagementID)
	if err != nil {
		return nil, fmt.Errorf("engage: ask kill: load %s: %w", engagementID, err)
	}
	if row.Verb != "ask" {
		return nil, fmt.Errorf("engage: ask kill: %s is not an ask engagement", engagementID)
	}
	if row.State.Terminal() {
		return stopOutlivedAsk(opts, row)
	}
	if row.ParentKind == "ask" {
		if open := settleAskPanel(opts.RegistryRoot, engagementID, true); len(open) > 0 {
			return nil, fmt.Errorf("this panel still has work running; stop each part with peer ask kill <id>: %s", strings.Join(open, ", "))
		}
		if row, err = registry.Load(opts.RegistryRoot, engagementID); err != nil {
			return nil, fmt.Errorf("engage: ask kill: reload %s: %w", engagementID, err)
		}
		return &AskKillResult{EngagementID: engagementID, Outcome: string(row.State), NoOp: true}, nil
	}
	if opts.afterKillLoad != nil {
		opts.afterKillLoad()
	}

	result := &AskKillResult{EngagementID: engagementID, Outcome: askCancelled}
	var receipt askCancelReceipt
	updated, err := updateStartedRow(opts.RegistryRoot, engagementID, func(current *registry.Row, lease *supervisor.Lease) error {
		if current.State.Terminal() {
			return errAskEnded
		}
		if lease == nil && current.State == registry.StateInvoking {
			return fmt.Errorf("%s is invoking with no local lease; refusing to claim cancellation without a signalable worker pid", engagementID)
		}
		if lease != nil {
			if err := askLeaseSignalable(lease); err != nil {
				return err
			}
		}
		now, reason := time.Now().UTC().Format(time.RFC3339), askCancelled
		receipt = storeAskCancellation(opts, current, now)
		if lease != nil {
			// The mechanism that hire kill uses, because a direct sendKill would strand a provider child.
			var err error
			if result.Signaled, _, err = signalVoiceProcess(opts.RegistryRoot, engagementID, supervisor.DefaultPidProbe, killGraceTerminate); err != nil {
				receipt.withdraw()
				return fmt.Errorf("terminate process tree: %w", err)
			}
		}
		current.State, current.RetiredAt, current.RetireReason = registry.StateRetired, &now, &reason
		return nil
	})
	dropStoppedHomes()
	switch {
	case errors.Is(err, errAskEnded):
		if row, err = registry.Load(opts.RegistryRoot, engagementID); err != nil {
			return nil, fmt.Errorf("engage: ask kill: reload %s: %w", engagementID, err)
		}
		return stopOutlivedAsk(opts, row)
	case errors.Is(err, errAskLeaseExpired):
		result.Outcome = "not_signalled"
		result.Warnings = append(result.Warnings, "lease expired; no signal sent and engagement remains invoking")
		return result, nil
	case err != nil:
		return nil, fmt.Errorf("engage: ask kill: %w", err)
	}
	if result.Signaled {
		_ = registry.RecordTurnEnded(opts.RegistryRoot, engagementID, 0, time.Now())
	}
	// The worker's late harvest never reaches finalizeAskParent, so settle the plan parent here or it stays invoking forever.
	finalizeAskParent(opts.RegistryRoot, updated)
	if receipt.err != nil {
		result.Warnings = append(result.Warnings, receipt.err.Error())
	} else if err := emitAskCancellation(events, engagementID, updated.Seat, receipt.turn, receipt.path, receipt.sha, askCancelledMessage); err != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf("emit cancellation event: %v", err))
	}
	supervisor.ReleaseLease(opts.RegistryRoot, engagementID)
	return result, nil
}

type askCancelReceipt struct {
	turn      int
	path, sha string
	err       error
}

func (r askCancelReceipt) withdraw() {
	if r.path != "" {
		_ = os.Remove(r.path)
	}
}

// storeAskCancellation never replaces a receipt: a partial result that the worker managed to write wins.
func storeAskCancellation(opts AskOptions, row *registry.Row, now string) askCancelReceipt {
	hasReceipt, err := hasAskReceipt(opts.EnvelopeRoot, row.EngagementID, row.Turns+1)
	if err != nil {
		return askCancelReceipt{err: fmt.Errorf("inspect existing receipt: %w", err)}
	}
	if hasReceipt {
		return askCancelReceipt{turn: row.Turns}
	}
	receipt := askCancelReceipt{turn: row.Turns + 1}
	path, sha, stored, err := envelope.StoreIfAbsent(opts.EnvelopeRoot, &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		EngagementID:    row.EngagementID,
		Turn:            receipt.turn,
		Seat:            row.Seat,
		DriverTier:      row.DriverTier,
		Status:          envelope.StatusCancelled,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel(row.ModelRequested),
		Usage:           envelope.CaptureFailedUsage(),
		Fence:           row.Fence,
		FenceBasis:      row.FenceBasis,
		Error:           &envelope.Error{Code: "cancelled", Message: askCancelledMessage},
		StartedAt:       now,
		EndedAt:         now,
	})
	if err != nil {
		receipt.err = fmt.Errorf("store cancellation receipt: %w", err)
	} else if stored {
		receipt.path, receipt.sha = path, sha
	}
	return receipt
}

const (
	askCancelled        = "cancelled"
	askCancelledMessage = "ask cancelled by operator"
)

var (
	errAskEnded        = errors.New("the ask has ended")
	errAskLeaseExpired = errors.New("lease expired")
)

func askLeaseSignalable(lease *supervisor.Lease) error {
	host, err := os.Hostname()
	if err != nil {
		return fmt.Errorf("resolve local host: %w", err)
	}
	if lease.Host == "" || lease.Host != host {
		return fmt.Errorf("refusing to signal %s lease from host %q", lease.EngagementID, lease.Host)
	}
	if lease.Pid <= 0 {
		return fmt.Errorf("lease has no worker pid")
	}
	if expiresAt, err := lease.ExpiresAt(); err != nil || !time.Now().Before(expiresAt) {
		return errAskLeaseExpired
	}
	return nil
}

// stopOutlivedAsk ends a cancelled ask's worker that still runs. Before v1.1.0 an early cancel could leave one.
func stopOutlivedAsk(opts AskOptions, row *registry.Row) (*AskKillResult, error) {
	result := &AskKillResult{EngagementID: row.EngagementID, Outcome: string(row.State), NoOp: true}
	if row.State != registry.StateRetired || row.RetireReason == nil || *row.RetireReason != askCancelled {
		return result, nil
	}
	lease, err := supervisor.LoadLease(opts.RegistryRoot, row.EngagementID)
	if err != nil || lease == nil || askLeaseSignalable(lease) != nil || !supervisor.DefaultPidProbe(lease.Pid) {
		return result, nil
	}
	if result.Signaled, err = killVoiceProcess(opts.RegistryRoot, row.EngagementID, supervisor.DefaultPidProbe, killGraceTerminate); err != nil {
		return nil, fmt.Errorf("engage: ask kill: stop the worker of a cancelled ask: %w", err)
	}
	supervisor.ReleaseLease(opts.RegistryRoot, row.EngagementID)
	result.Outcome, result.NoOp = askCancelled, false
	return result, nil
}

// ConfirmStrandedAsk is the explicit operator escape hatch for an in-flight
// ask whose worker cannot be safely signalled. It never signals a PID, never
// invokes the provider, and preserves any envelope already written by the
// provider. The confirmation lives in the CLI flag; this function keeps the
// resulting error state honest rather than calling an unverified cancellation
// "retired".
func ConfirmStrandedAsk(opts AskOptions, events *pevent.Writer, engagementID string) (*AskKillResult, error) {
	if engagementID == "" {
		return nil, fmt.Errorf("engage: confirm stranded ask: empty engagement id")
	}
	opts = normalizeAskOptions(opts)
	row, err := registry.Load(opts.RegistryRoot, engagementID)
	if err != nil {
		return nil, fmt.Errorf("engage: confirm stranded ask: load %s: %w", engagementID, err)
	}
	if row.Verb != "ask" {
		return nil, fmt.Errorf("engage: confirm stranded ask: %s is not an ask engagement", engagementID)
	}
	if row.State.Terminal() {
		return &AskKillResult{EngagementID: engagementID, Outcome: string(row.State), NoOp: true}, nil
	}
	if row.State != registry.StateMinting && row.State != registry.StateInvoking {
		return nil, fmt.Errorf("engage: confirm stranded ask: %s is state=%s, not in flight", engagementID, row.State)
	}

	lease, err := supervisor.LoadLease(opts.RegistryRoot, engagementID)
	if err != nil {
		return nil, fmt.Errorf("engage: confirm stranded ask: load lease: %w", err)
	}
	if lease != nil && leaseSignalAuthority(lease, time.Now()) == nil {
		return nil, fmt.Errorf("engage: confirm stranded ask: %s has a live local lease; run peer ask kill without --confirm-stranded to signal it", engagementID)
	}

	// Re-check under lock prevents terminalizing a reclaimed row.
	if opts.afterConfirmStrandedLeaseCheck != nil {
		opts.afterConfirmStrandedLeaseCheck()
	}
	snapTurns := row.Turns
	result := &AskKillResult{EngagementID: engagementID, Outcome: "stranded", ConfirmedStranded: true}
	updated, err := updateStartedRow(opts.RegistryRoot, engagementID, func(current *registry.Row, currentLease *supervisor.Lease) error {
		if current.State.Terminal() {
			result.NoOp = true
			result.Outcome = string(current.State)
			return nil
		}
		if current.State != registry.StateMinting && current.State != registry.StateInvoking {
			return fmt.Errorf("state changed to %s", current.State)
		}
		if current.Turns != snapTurns {
			return fmt.Errorf("turn count changed from %d to %d", snapTurns, current.Turns)
		}
		if currentLease != nil && leaseSignalAuthority(currentLease, time.Now()) == nil {
			return fmt.Errorf("engagement has a live local lease; run peer ask kill without --confirm-stranded to signal it")
		}
		current.State = registry.StateError
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("engage: confirm stranded ask: record terminal error: %w", err)
	}
	if result.NoOp {
		return result, nil
	}
	recoverConfirmedStrandedOutput(opts, updated, result)
	finalizeAskParent(opts.RegistryRoot, updated)
	if eventErr := emitAskStranding(events, engagementID, updated.Seat, updated.Turns+1); eventErr != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf("emit stranded-invocation event: %v", eventErr))
	}
	return result, nil
}

func emitAskCancellation(events *pevent.Writer, engagementID, seat string, turn int, path, sha, message string) error {
	if events == nil {
		return nil
	}
	data := map[string]interface{}{
		"turn":   turn,
		"status": string(envelope.StatusCancelled),
		"error":  map[string]interface{}{"code": "cancelled", "message": message},
	}
	if path != "" && sha != "" {
		data["envelope_ref"] = pevent.EnvelopeRef{Path: path, SHA256: sha}
	}
	_, err := events.Append(engagementID, pevent.EngagementFailed, "peer", seat, data)
	return err
}

func emitAskStranding(events *pevent.Writer, engagementID, seat string, turn int) error {
	if events == nil {
		return nil
	}
	_, err := events.Append(engagementID, pevent.EngagementFailed, "peer", seat, map[string]interface{}{
		"turn":   turn,
		"status": string(envelope.StatusError),
		"error": map[string]interface{}{
			"code":    "stranded_invocation",
			"message": "operator confirmed a stranded invoking row after normal kill could not safely signal a worker",
		},
	})
	return err
}

func askWorkdir(row *registry.Row) string {
	if row.Workdir == nil {
		return ""
	}
	return *row.Workdir
}

func recoverConfirmedStrandedOutput(opts AskOptions, row *registry.Row, result *AskKillResult) {
	if _, err := envelope.RecoverStaged(opts.EnvelopeRoot, row.EngagementID); err != nil {
		// A recovery warning must not block terminalizing a confirmed stranded row.
		result.Warnings = append(result.Warnings, fmt.Sprintf("publish staged receipt: %v", err))
	}
	if _, err := envelope.RecoverAssignedArtifact(opts.EnvelopeRoot, envelope.ArtifactRecovery{
		EngagementID: row.EngagementID, Turn: row.Turns + 1, Seat: row.Seat, DriverTier: row.DriverTier,
		ModelRequested: row.ModelRequested, Fence: row.Fence, FenceBasis: row.FenceBasis, Attachments: row.Attachments,
		Workdir: askWorkdir(row), BlobRoot: opts.BlobRoot,
	}); err != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf("publish assigned artifact: %v", err))
	}
}

func hasAskReceipt(root, engagementID string, turn int) (bool, error) {
	_, err := os.Stat(filepath.Join(root, engagementID, fmt.Sprintf("%d.json", turn)))
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, err
}
