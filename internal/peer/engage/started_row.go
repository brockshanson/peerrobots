package engage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

var workerStartGrace = 10 * time.Second

var errWorkerStarting = errors.New("the worker is still starting; try again in a few seconds")

// updateStartedRow is registry.Update for stopping a row's worker. A worker says
// invoking just before it writes its lease, so a row without one is read again
// until the lease is there or the row is too old to be starting.
func updateStartedRow(root, id string, change func(*registry.Row, *supervisor.Lease) error) (*registry.Row, error) {
	deadline := time.Now().Add(workerStartGrace + time.Second)
	for {
		row, err := registry.Update(root, id, func(current *registry.Row) error {
			lease, err := supervisor.LoadLease(root, id)
			if err != nil {
				return fmt.Errorf("load lease: %w", err)
			}
			if lease == nil && current.State == registry.StateInvoking {
				info, err := os.Stat(filepath.Join(root, id+".json"))
				if err == nil && time.Since(info.ModTime()) < workerStartGrace {
					return errWorkerStarting
				}
			}
			return change(current, lease)
		})
		if !errors.Is(err, errWorkerStarting) && !errors.Is(err, registry.ErrLocked) || time.Now().After(deadline) {
			return row, err
		}
		time.Sleep(20 * time.Millisecond)
	}
}
