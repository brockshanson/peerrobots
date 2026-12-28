package engage

import (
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

// KillAsk cancels one detached ask. It is deliberately separate from the
// caller-side --timeout budget: that budget only stops waiting, while this is
// an explicit operator action that signals the tracked worker and retires its
// registry row. A terminal row is a successful no-op, matching hire kill's
// idempotency contract.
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
		return &AskKillResult{EngagementID: engagementID, Outcome: string(row.State), NoOp: true}, nil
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

	lease, err := supervisor.LoadLease(opts.RegistryRoot, engagementID)
	if err != nil {
		return nil, fmt.Errorf("engage: ask kill: load lease: %w", err)
	}
	// A missing lease is not evidence that an invoking worker stopped: it
	// covers both the failed-first-write and pre-lease windows. Refuse rather
	// than retire a row we cannot signal and falsely call cancelled.
	if lease == nil && row.State == registry.StateInvoking {
		return nil, fmt.Errorf("engage: ask kill: %s is invoking with no local lease; refusing to claim cancellation without a signalable worker pid", engagementID)
	}

	result := &AskKillResult{EngagementID: engagementID, Outcome: "cancelled"}
	if lease != nil {
		host, hostErr := os.Hostname()
		if hostErr != nil {
			return nil, fmt.Errorf("engage: ask kill: resolve local host: %w", hostErr)
		}
		if lease.Host == "" || lease.Host != host {
			return nil, fmt.Errorf("engage: ask kill: refusing to signal %s lease from host %q", engagementID, lease.Host)
		}
		if lease.Pid <= 0 {
			return nil, fmt.Errorf("engage: ask kill: lease has no worker pid")
		}
		expiresAt, expiryErr := lease.ExpiresAt()
		if expiryErr != nil || !time.Now().Before(expiresAt) {
			// A stale (or malformed) lease is not authority to signal: its PID
			// may already name an unrelated process. Leave the row invoking so
			// this command never claims a cancellation it could not effect.
			result.Outcome = "not_signalled"
			result.Warnings = append(result.Warnings, "lease expired; no signal sent and engagement remains invoking")
			return result, nil
		}
		// Keep ask kill on the one process-tree termination mechanism that
		// hire kill uses. It reaches Lease.Pid and ProviderPid, process groups
		// on Unix, and the engagement Job Object on Windows; a second direct
		// sendKill path would strand a provider child.
		signaled, killErr := killVoiceProcess(opts.RegistryRoot, engagementID, supervisor.DefaultPidProbe, killGraceTerminate)
		if killErr != nil {
			return nil, fmt.Errorf("engage: ask kill: terminate process tree: %w", killErr)
		}
		result.Signaled = signaled
	}

	now := time.Now().UTC().Format(time.RFC3339)
	retireReason := "cancelled"
	const cancellationMessage = "ask cancelled by operator"
	updated, err := registry.Update(opts.RegistryRoot, engagementID, func(current *registry.Row) error {
		if current.State.Terminal() {
			result.NoOp = true
			result.Outcome = string(current.State)
			return nil
		}
		current.State = registry.StateRetired
		current.RetiredAt = &now
		current.RetireReason = &retireReason
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("engage: ask kill: record cancellation: %w", err)
	}
	if result.NoOp {
		return result, nil
	}
	// A cancelled ask-plan child is a terminal child like any other. The
	// worker's late harvest stops at the terminal row and never reaches
	// finalizeAskParent, so settle the plan parent here or it stays invoking
	// forever.
	finalizeAskParent(opts.RegistryRoot, updated)

	// A durable provider receipt always wins over this terminal receipt. The
	// kill records its own outcome only when no receipt exists at all; it never
	// replaces a partial result that a worker managed to write before dying.
	hasReceipt, err := hasAskReceipt(opts.EnvelopeRoot, engagementID, updated.Turns+1)
	if err != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf("inspect existing receipt: %v", err))
	} else if !hasReceipt {
		env := &envelope.Envelope{
			EnvelopeVersion: envelope.Version,
			EngagementID:    engagementID,
			Turn:            updated.Turns + 1,
			Seat:            updated.Seat,
			DriverTier:      updated.DriverTier,
			Status:          envelope.StatusCancelled,
			Continuation:    envelope.NoneContinuation(),
			Model:           envelope.UnverifiedModel(updated.ModelRequested),
			Usage:           envelope.CaptureFailedUsage(),
			Fence:           updated.Fence,
			FenceBasis:      updated.FenceBasis,
			Error:           &envelope.Error{Code: "cancelled", Message: cancellationMessage},
			StartedAt:       now,
			EndedAt:         now,
		}
		path, sha, stored, storeErr := envelope.StoreIfAbsent(opts.EnvelopeRoot, env)
		if storeErr != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("store cancellation receipt: %v", storeErr))
		} else if stored {
			if eventErr := emitAskCancellation(events, engagementID, updated.Seat, env.Turn, path, sha, cancellationMessage); eventErr != nil {
				result.Warnings = append(result.Warnings, fmt.Sprintf("emit cancellation receipt: %v", eventErr))
			}
		} else if eventErr := emitAskCancellation(events, engagementID, updated.Seat, env.Turn, "", "", cancellationMessage); eventErr != nil {
			result.Warnings = append(result.Warnings, fmt.Sprintf("emit cancellation event: %v", eventErr))
		}
	} else if eventErr := emitAskCancellation(events, engagementID, updated.Seat, updated.Turns, "", "", cancellationMessage); eventErr != nil {
		result.Warnings = append(result.Warnings, fmt.Sprintf("emit cancellation event: %v", eventErr))
	}

	supervisor.ReleaseLease(opts.RegistryRoot, engagementID)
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
	updated, err := registry.Update(opts.RegistryRoot, engagementID, func(current *registry.Row) error {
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
		currentLease, err := supervisor.LoadLease(opts.RegistryRoot, engagementID)
		if err != nil {
			return fmt.Errorf("reload lease under registry lock: %w", err)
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
