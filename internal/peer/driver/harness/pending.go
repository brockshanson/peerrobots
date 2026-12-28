package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
)

// DefaultPendingRoot is where per-session pending-mint queues live.
const DefaultPendingRoot = ".peerrobots/harness-pending"

// PendingEntry records a minted-but-not-yet-harvested harness engagement,
// keyed by session so SubagentStop — which carries session_id and
// agent_type but nothing that names the PreToolUse call that launched it
// (the agent_id<->tool_use_id join is UNVERIFIED) — can still correlate
// its payload back to a registry row.
//
// This is a BEST-EFFORT, session-scoped FIFO match on subagent_type, not a
// verified join. Two concurrent launches of the SAME subagent_type in the
// SAME session can theoretically be harvested out of order; that is a
// documented limitation of this implementation, not silently assumed away
// — see the package doc.
type PendingEntry struct {
	EngagementID string `json:"engagement_id"`
	SubagentType string `json:"subagent_type"`
	HarvestPath  string `json:"harvest_path"`
	MintedAt     string `json:"minted_at"`
}

var pendingSeq int64

func pendingSessionDir(root, sessionID string) string {
	if root == "" {
		root = stateroot.Path("harness-pending")
	}
	return filepath.Join(root, sessionID)
}

func pendingEntryFilename(entry PendingEntry) string {
	seq := atomic.AddInt64(&pendingSeq, 1)
	return fmt.Sprintf("%020d-%06d-%s.json", time.Now().UnixNano(), seq, entry.EngagementID)
}

func enqueuePending(root, sessionID string, entry PendingEntry) error {
	return enqueuePendingWithRename(root, sessionID, entry, fsutil.RenameReplace)
}

func enqueuePendingWithRename(root, sessionID string, entry PendingEntry, renameReplace func(oldpath, newpath string) error) error {
	dir := pendingSessionDir(root, sessionID)
	if err := stateroot.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("harness: mkdir %s: %w", dir, err)
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return fmt.Errorf("harness: marshal pending entry: %w", err)
	}
	path := filepath.Join(dir, pendingEntryFilename(entry))
	tmp := pendingTempPath(path)
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return fmt.Errorf("harness: write %s: %w", tmp, err)
	}
	if err := renameReplace(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("harness: rename %s -> %s: %w", tmp, path, err)
	}
	return nil
}

type pendingFile struct {
	path  string
	entry PendingEntry
}

const (
	pendingEntrySuffix = ".json"
	pendingTempPrefix  = "."
	orphanedTempMaxAge = 5 * time.Minute
)

func pendingTempPath(entryPath string) string {
	return filepath.Join(filepath.Dir(entryPath), pendingTempPrefix+filepath.Base(entryPath))
}

func claimMarkerPath(entryPath string) string {
	return entryPath + ".claimed"
}

func gcOrphanedTemps(root, sessionID string, olderThan time.Duration) error {
	dir := pendingSessionDir(root, sessionID)
	names, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("harness: readdir temporary files in %s: %w", dir, err)
	}

	cutoff := time.Now().Add(-olderThan)
	for _, d := range names {
		if d.IsDir() || !strings.HasPrefix(d.Name(), pendingTempPrefix) {
			continue
		}
		info, err := d.Info()
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("harness: stat temporary file %s: %w", filepath.Join(dir, d.Name()), err)
		}
		if !info.ModTime().Before(cutoff) {
			continue
		}
		path := filepath.Join(dir, d.Name())
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("harness: remove orphaned temporary file %s: %w", path, err)
		}
	}
	return nil
}

func listPendingFiles(root, sessionID string) ([]pendingFile, error) {
	dir := pendingSessionDir(root, sessionID)
	_ = gcOrphanedTemps(root, sessionID, orphanedTempMaxAge)
	names, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("harness: readdir %s: %w", dir, err)
	}

	sort.Slice(names, func(i, j int) bool { return names[i].Name() < names[j].Name() })

	var out []pendingFile
	for _, d := range names {
		if d.IsDir() || strings.HasPrefix(d.Name(), pendingTempPrefix) || !strings.HasSuffix(d.Name(), pendingEntrySuffix) {
			continue
		}
		path := filepath.Join(dir, d.Name())
		data, err := fsutil.ReadFile(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("harness: read %s: %w", path, err)
		}
		var e PendingEntry
		if err := json.Unmarshal(data, &e); err != nil {
			return nil, fmt.Errorf("harness: parse pending entry in %s: %w", path, err)
		}
		out = append(out, pendingFile{path: path, entry: e})
	}
	return out, nil
}

func peekPending(root, sessionID string) ([]PendingEntry, error) {
	files, err := listPendingFiles(root, sessionID)
	if err != nil {
		return nil, err
	}
	if files == nil {
		return nil, nil
	}
	entries := make([]PendingEntry, len(files))
	for i, f := range files {
		entries[i] = f.entry
	}
	return entries, nil
}

func popOldestPending(root, sessionID, subagentType string) (*PendingEntry, error) {
	files, err := listPendingFiles(root, sessionID)
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, nil
	}

	var candidates []pendingFile
	for _, pf := range files {
		if pf.entry.SubagentType == subagentType {
			candidates = append(candidates, pf)
		}
	}
	if len(candidates) == 0 {
		candidates = files
	}

	for _, c := range candidates {
		marker, err := os.OpenFile(claimMarkerPath(c.path), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return nil, fmt.Errorf("harness: claim %s: %w", c.path, err)
		}
		marker.Close()
		_ = os.Remove(c.path) // best-effort tidy-up; ownership is already decided
		popped := c.entry
		return &popped, nil
	}
	return nil, nil
}
