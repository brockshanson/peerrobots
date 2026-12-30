package reaper

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

// StrandedInvocationSweepOptions configures the leaf-row recovery pass. It is
// deliberately narrower than the parent and ask-plan collectors: those rows
// have family-level settlement rules that must run before a leaf can be
// terminalized.
type StrandedInvocationSweepOptions struct {
	RegistryRoot string
	LeaseDir     string
	EnvelopeRoot string
	BlobRoot     string
	Probe        supervisor.PidProbe
	Host         string
	Now          func() time.Time
	Stderr       *os.File
	loadRow      func(root, engagementID string) (*registry.Row, error)
}

// StrandedInvocationSweepEntry records a leaf row that this pass moved from
// invoking to error. Reason is deliberately operator-facing: terminalizing a
// run must say why it was stranded rather than pretending it completed.
type StrandedInvocationSweepEntry struct {
	EngagementID string
	Reason       string
}

// StrandedInvocationSweepError records one unreadable row. One bad row must
// not prevent an independent stranded row from converging.
type StrandedInvocationSweepError struct {
	EngagementID string
	Err          string
}

// StrandedInvocationSweepResult summarizes a pass over standalone asks and
// single-voice hires. Family rows are intentionally left to their specialised
// collectors so this pass can neither select a winner nor discard a result.
type StrandedInvocationSweepResult struct {
	Visited      int
	Terminalized []StrandedInvocationSweepEntry
	Errors       []StrandedInvocationSweepError
}

var errStrandedInvocationRaced = errors.New("reaper: invoking row changed since the stranded verdict")

// SweepStrandedInvocations terminalizes a standalone invoking row only after
// the shared lease ladder proves it abandoned: expiry plus no live worker or
// provider process on this host. It never invokes a provider and never writes
// an envelope, so an already durable provider result remains the result.
func SweepStrandedInvocations(opts StrandedInvocationSweepOptions) (*StrandedInvocationSweepResult, error) {
	if opts.RegistryRoot == "" {
		opts.RegistryRoot = registry.DefaultRoot
	}
	if opts.LeaseDir == "" {
		opts.LeaseDir = opts.RegistryRoot
	}
	if opts.EnvelopeRoot == "" {
		opts.EnvelopeRoot = stateroot.Path("envelopes")
	}
	if opts.BlobRoot == "" {
		opts.BlobRoot = stateroot.Path("blobs")
	}
	if opts.Probe == nil {
		opts.Probe = supervisor.DefaultPidProbe
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Stderr == nil {
		opts.Stderr = os.Stderr
	}
	if opts.loadRow == nil {
		opts.loadRow = registry.LoadForReading
	}
	if opts.Host == "" {
		host, err := os.Hostname()
		if err != nil {
			return nil, fmt.Errorf("reaper: stranded invocation sweep: hostname: %w", err)
		}
		opts.Host = host
	}

	entries, err := os.ReadDir(opts.RegistryRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return &StrandedInvocationSweepResult{}, nil
		}
		return nil, fmt.Errorf("reaper: stranded invocation sweep: read %s: %w", opts.RegistryRoot, err)
	}

	result := &StrandedInvocationSweepResult{}
	now := opts.Now()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !registry.IsRowFileName(name) {
			continue
		}
		id := name[:len(name)-len(".json")]
		row, err := opts.loadRow(opts.RegistryRoot, id)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			detail := fmt.Sprintf("load: %v", err)
			result.Errors = append(result.Errors, StrandedInvocationSweepError{EngagementID: id, Err: detail})
			fmt.Fprintf(opts.Stderr, "peer reap: could not read %s: %v\n", id, err)
			continue
		}
		if !standaloneInvokingRow(row) {
			continue
		}
		result.Visited++
		if err := row.RefuseChange(); err != nil {
			fmt.Fprintf(opts.Stderr, "peer reap: kept %s: %v\n", id, err)
			continue
		}

		lease, err := supervisor.LoadLease(opts.LeaseDir, id)
		if err != nil {
			fmt.Fprintf(opts.Stderr, "peer reap: kept %s: lease unreadable: %v\n", id, err)
			continue
		}
		if supervisor.Evaluate(row, lease, now, opts.Probe, opts.Host) != supervisor.StateAbandoned {
			continue
		}

		snapTurns, snapWorkdir := row.Turns, valueOrEmpty(row.Workdir)
		const reason = "stranded invoking row: lease expired and neither worker nor provider process is live"
		updated, err := registry.Update(opts.RegistryRoot, id, func(current *registry.Row) error {
			if !standaloneInvokingRow(current) || current.Turns != snapTurns || valueOrEmpty(current.Workdir) != snapWorkdir {
				return errStrandedInvocationRaced
			}
			currentLease, err := supervisor.LoadLease(opts.LeaseDir, id)
			if err != nil {
				return fmt.Errorf("reload lease under registry lock: %w", err)
			}
			if supervisor.Evaluate(current, currentLease, now, opts.Probe, opts.Host) != supervisor.StateAbandoned {
				return errStrandedInvocationRaced
			}
			current.State = registry.StateError
			return nil
		})
		if err != nil {
			if !errors.Is(err, errStrandedInvocationRaced) {
				detail := fmt.Sprintf("terminalize: %v", err)
				result.Errors = append(result.Errors, StrandedInvocationSweepError{EngagementID: id, Err: detail})
				fmt.Fprintf(opts.Stderr, "peer reap: could not close %s: %v\n", id, err)
			}
			continue
		}
		recoverStrandedOutput(opts, updated)
		result.Terminalized = append(result.Terminalized, StrandedInvocationSweepEntry{EngagementID: id, Reason: reason})
		fmt.Fprintf(opts.Stderr, "peer reap: closed %s as failed: %s\n", id, reason)
	}
	return result, nil
}

func standaloneInvokingRow(row *registry.Row) bool {
	return row.State == registry.StateInvoking && row.ParentKind != "ask" && row.ParentEngagementID == nil && row.FenceBasis != fence.BasisNoInvocation
}

func valueOrEmpty(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func recoverStrandedOutput(opts StrandedInvocationSweepOptions, row *registry.Row) {
	if _, err := envelope.RecoverStaged(opts.EnvelopeRoot, row.EngagementID); err != nil {
		// A corrupt artifact cannot re-strand a row already proved dead.
		fmt.Fprintf(opts.Stderr, "peer reap: could not save the record of %s: %v\n", row.EngagementID, err)
	}
	if _, err := envelope.RecoverAssignedArtifact(opts.EnvelopeRoot, envelope.ArtifactRecovery{
		EngagementID: row.EngagementID, Turn: row.Turns + 1, Seat: row.Seat, DriverTier: row.DriverTier,
		ModelRequested: row.ModelRequested, Fence: row.Fence, FenceBasis: row.FenceBasis, Attachments: row.Attachments,
		Workdir: valueOrEmpty(row.Workdir), BlobRoot: opts.BlobRoot,
	}); err != nil {
		fmt.Fprintf(opts.Stderr, "peer reap: could not save the answer file of %s: %v\n", row.EngagementID, err)
	}
}
