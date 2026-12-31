package status

import (
	"errors"
	"os"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

// WaitReadiness omits the event scan. Only a full report can end a wait.
func WaitReadiness(opts Options) (Snapshot, error) {
	opts.setReadDefaults()
	row, err := opts.readRow(opts.RegistryRoot, opts.EngagementID)
	if err != nil {
		return Snapshot{}, readFailure(opts.EngagementID, err)
	}
	lease, err := supervisor.LoadLease(opts.LeaseDir, opts.EngagementID)
	if err != nil {
		return Snapshot{}, err
	}

	snapshot := Snapshot{
		State:      row.State,
		LeaseState: opts.leaseState(row, lease, opts.Now()),
	}
	if lease != nil {
		snapshot.LeasePresent = true
		snapshot.LeasePID = lease.Pid
		snapshot.LeaseHost = lease.Host
		snapshot.LeaseExpiresAt = lease.LeaseExpiresAt
	}
	return snapshot, nil
}

func readFailure(id string, err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return &ErrNotFound{EngagementID: id}
	}
	return err
}

func (opts Options) leaseState(row *registry.Row, lease *supervisor.Lease, now time.Time) supervisor.LeaseState {
	state := supervisor.Evaluate(row, lease, now, opts.Probe, opts.Host)
	if row.State != registry.StateInvoking || lease != nil || row.GateClaimedBy != nil {
		return state
	}
	lost := false
	for _, id := range row.VoiceEngagementIDs {
		child, err := opts.readRow(opts.RegistryRoot, id)
		if err != nil {
			return state
		}
		if child.State.Terminal() {
			continue
		}
		childLease, err := supervisor.LoadLease(opts.LeaseDir, id)
		if err != nil || supervisor.Evaluate(child, childLease, now, opts.Probe, opts.Host) != supervisor.StateAbandoned {
			return state
		}
		lost = true
	}
	if lost {
		return supervisor.StateAbandoned
	}
	return state
}
