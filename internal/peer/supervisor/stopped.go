package supervisor

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
)

// WorkerStopped is the positive, durable fact that a worker's supervisor
// handle has stopped. It lives beside the lease as <id>.worker-stopped, a
// name no registry lister reads as a row.
type WorkerStopped struct {
	EngagementID string `json:"engagement_id"`
	StoppedAt    string `json:"stopped_at"`
	Host         string `json:"host"`
	Pid          int    `json:"pid"`
}

func workerStoppedPath(dir, engagementID string) string {
	return filepath.Join(dir, engagementID+".worker-stopped")
}

// RecordWorkerStopped durably publishes that engagementID's worker stopped
// its supervisor handle at now.
func RecordWorkerStopped(dir, engagementID string, now time.Time) error {
	host, _ := os.Hostname()
	data, err := json.Marshal(WorkerStopped{EngagementID: engagementID, StoppedAt: now.UTC().Format(time.RFC3339), Host: host, Pid: os.Getpid()})
	if err != nil {
		return err
	}
	return fsutil.WriteFile(workerStoppedPath(dir, engagementID), data, 0o644)
}

// LoadWorkerStopped returns the recorded stop fact, or nil when none exists.
func LoadWorkerStopped(dir, engagementID string) (*WorkerStopped, error) {
	data, err := fsutil.ReadFile(workerStoppedPath(dir, engagementID))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var stopped WorkerStopped
	if err := json.Unmarshal(data, &stopped); err != nil || stopped.EngagementID != engagementID {
		return nil, fmt.Errorf("supervisor: worker-stopped record for %s is unreadable", engagementID)
	}
	return &stopped, nil
}
