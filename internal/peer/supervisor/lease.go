// Package supervisor implements a lease heartbeat: an in-process renewal
// goroutine that owns the provider call, and a sidecar lease file it
// renews on a timer. State is never stored — Evaluate (evaluator.go)
// derives liveness from (row, lease, now, pid probe) on every read, so a
// dead writer writes nothing and nothing stale can be believed.
//
// This package introduces no second writer to registry.Save: the lease
// lives in its own file, keyed by engagement_id, disjoint from the
// registry row's single-writer transaction. It also introduces no new
// event-log writer — callers are expected to pass the SAME *event.Writer
// their launch transaction already constructed, so lease events share that
// writer's run_id and sequence space.
package supervisor

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/lockfile"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

// LeaseSchemaVersion is the schemas/lease.v1.json version this package
// writes.
//
// 1.2.0: MINOR bump for the additive nullable ProviderStartedAt and
// FirstOutputAt fields. Every 1.0.0/1.1.0 lease validates unchanged.
const LeaseSchemaVersion = "1.2.0"

// Lease mirrors schemas/lease.v1.json — the sidecar record, one file per
// engagement, disjoint from the registry row.
type Lease struct {
	LeaseSchemaVersion string `json:"lease_schema_version"`
	EngagementID       string `json:"engagement_id"`
	Pid                int    `json:"pid"`
	Host               string `json:"host"`
	ClockSource        string `json:"clock_source"`
	RenewedAt          string `json:"renewed_at"`
	LeaseExpiresAt     string `json:"lease_expires_at"`
	LeaseTTLSeconds    int    `json:"lease_ttl_seconds"`
	RenewalCount       int    `json:"renewal_count"`

	// ProviderPid / ProviderChildSeenAt are a third clock tracking the
	// provider CHILD process, as opposed to Pid above, which is peer's
	// own (see Pid's field comment
	// and schemas/lease.v1.json's field descriptions for the full
	// rationale). Both are omitempty: absent means "no provider pid has
	// been recorded yet", which is also exactly what a pre-1.1.0 lease
	// means, so an old writer and a not-yet-spawned provider are the same
	// honest shape on the wire.
	ProviderPid         *int   `json:"provider_pid,omitempty"`
	ProviderStartedAt   string `json:"provider_started_at,omitempty"`
	ProviderChildSeenAt string `json:"provider_child_seen_at,omitempty"`
	FirstOutputAt       string `json:"first_output_at,omitempty"`
}

// ExpiresAt parses LeaseExpiresAt. Malformed timestamps are treated as
// already-expired by ParseExpiresAt's caller (Evaluate) — a lease record
// that cannot be understood is not evidence of liveness.
func (l *Lease) ExpiresAt() (time.Time, error) {
	return time.Parse(time.RFC3339, l.LeaseExpiresAt)
}

func leasePath(dir, engagementID string) string {
	return filepath.Join(dir, engagementID+".lease.json")
}

func HasLease(dir, engagementID string) bool {
	_, err := os.Lstat(leasePath(dir, engagementID))
	return !errors.Is(err, fs.ErrNotExist)
}

// LoadLease reads the sidecar for engagementID. A missing file is NOT an
// error — it returns (nil, nil), because "no lease yet" (a pre-lease or
// tier-2 row) is a legitimate, common state the evaluator must distinguish
// from "lease read failed".
func LoadLease(dir, engagementID string) (*Lease, error) {
	path := leasePath(dir, engagementID)
	file, err := fsutil.OpenShared(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("supervisor: read lease %s: %w", engagementID, err)
	}
	data, err := io.ReadAll(file)
	closeErr := file.Close()
	if err != nil {
		return nil, fmt.Errorf("supervisor: read lease %s: %w", engagementID, err)
	}
	if closeErr != nil {
		return nil, fmt.Errorf("supervisor: close lease %s: %w", engagementID, closeErr)
	}
	var l Lease
	if err := json.Unmarshal(data, &l); err != nil {
		return nil, fmt.Errorf("supervisor: unmarshal lease %s: %w", engagementID, err)
	}
	return &l, nil
}

func lockLease(dir, id string) (func(), error) {
	return lockfile.Acquire(leasePath(dir, id)+".lock", 5*time.Second)
}

var leaseOwners sync.Map

// The next turn can start before this worker stops. A missing lease is still ours, because an older peer removes one without checking.
func (s *supervisor) ownsSidecar() bool {
	dir, id := s.opts.LeaseDir, s.opts.EngagementID
	if owner, _ := leaseOwners.Load(leasePath(dir, id)); owner != s {
		return false
	}
	l, err := LoadLease(dir, id)
	return err == nil && (l == nil || l.Pid == s.opts.Pid && l.Host == s.opts.Host)
}

func (s *supervisor) publishSidecar(l *Lease) error {
	dir, id := s.opts.LeaseDir, s.opts.EngagementID
	if !s.published {
		if err := stateroot.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("supervisor: mkdir %s: %w", dir, err)
		}
	}
	unlock, err := lockLease(dir, id)
	if err != nil {
		return err
	}
	defer unlock()
	if s.published && !s.ownsSidecar() {
		return fmt.Errorf("supervisor: lease for %s has changed owners", id)
	}
	if err := writeLease(dir, l); err != nil {
		return err
	}
	if !s.published {
		s.published = true
		leaseOwners.Store(leasePath(dir, id), s)
	}
	return nil
}

func (s *supervisor) releaseSidecar() {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	dir, id := s.opts.LeaseDir, s.opts.EngagementID
	defer leaseOwners.CompareAndDelete(leasePath(dir, id), s)
	unlock, err := lockLease(dir, id)
	if err != nil {
		return
	}
	defer unlock()
	if s.ownsSidecar() {
		_ = os.Remove(leasePath(dir, id))
	}
}

var leaseTmpNonce uint64

func writeLease(dir string, l *Lease) error {
	data, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return fmt.Errorf("supervisor: marshal lease: %w", err)
	}
	data = append(data, '\n')
	path := leasePath(dir, l.EngagementID)
	// Unique per write, not per process: two writers in one process (the
	// renewal tick and SetProviderPid) sharing one temp name could
	// publish a torn lease.
	tmp := fmt.Sprintf("%s.tmp.%d.%d", path, os.Getpid(), atomic.AddUint64(&leaseTmpNonce, 1))
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("supervisor: write %s: %w", tmp, err)
	}
	if err := fsutil.RenameReplace(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("supervisor: rename %s -> %s: %w", tmp, path, err)
	}
	return nil
}

// ReleaseLease best-effort deletes the sidecar. Release is best-effort by
// design: a stale un-released lease next to a terminal row is harmless
// because the row always wins over the lease. Errors other than "already
// gone" are swallowed for the same reason — nothing durable depends on
// this succeeding.
func ReleaseLease(dir, engagementID string) {
	unlock, err := lockLease(dir, engagementID)
	if err != nil {
		return
	}
	defer unlock()
	_ = os.Remove(leasePath(dir, engagementID))
}

// DefaultLeaseDir mirrors registry.DefaultRoot: the sidecar lives in the
// same root as the row it accompanies, one file per engagement, keyed by
// the same engagement_id — same root, same key, same lifetime, which is
// why this is not a second store.
const DefaultLeaseDir = registry.DefaultRoot
