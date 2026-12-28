package harness

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/jsonl"
	"github.com/peerrobots/peerrobots/internal/peer/lockfile"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

// DefaultAgentBindRoot is where per-session agent_id -> engagement_id
// bindings live, one JSONL file per session.
const DefaultAgentBindRoot = ".peerrobots/harness-agents"

type binding struct {
	AgentID      string `json:"agent_id"`
	AgentType    string `json:"agent_type"`
	EngagementID string `json:"engagement_id"`
}

func scanErr(path string, err error) error {
	if strings.HasPrefix(err.Error(), "harness: agentbind: ") {
		return err
	}
	return fmt.Errorf("harness: agentbind: scan %s: %w", path, err)
}

func agentBindPath(root, sessionID string) string {
	if root == "" {
		root = stateroot.Path("harness-agents")
	}
	return filepath.Join(root, sessionID+".jsonl")
}

func engagementClaimPath(root, sessionID, engagementID string) string {
	if root == "" {
		root = stateroot.Path("harness-agents")
	}
	return filepath.Join(root, sessionID+".claims", engagementID)
}

type engagementClaimOpener func(name string, flag int, perm os.FileMode) (*os.File, error)

const (
	engagementClaimRetryDelay = time.Millisecond
	engagementClaimRetryLimit = 250 * time.Millisecond
)

func claimEngagement(root, sessionID, engagementID string) (bool, error) {
	path := engagementClaimPath(root, sessionID, engagementID)
	if err := stateroot.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return false, fmt.Errorf("harness: agentbind: mkdir %s: %w", filepath.Dir(path), err)
	}
	claimed, err := claimEngagementWithOpener(path, os.OpenFile, lockfile.RetryExclusiveOpen)
	if err != nil {
		return false, fmt.Errorf("harness: agentbind: claim %s: %w", path, err)
	}
	return claimed, nil
}

func claimEngagementWithOpener(path string, open engagementClaimOpener, retryOpenError func(error) bool) (bool, error) {
	deadline := time.Now().Add(engagementClaimRetryLimit)
	for {
		f, err := open(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err != nil {
			if errors.Is(err, os.ErrExist) {
				return false, nil
			}
			if !retryOpenError(err) || !time.Now().Before(deadline) {
				return false, err
			}
			time.Sleep(engagementClaimRetryDelay)
			continue
		}
		if err := f.Close(); err != nil {
			return false, err
		}
		return true, nil
	}
}

func releaseEngagementClaim(root, sessionID, engagementID string) error {
	path := engagementClaimPath(root, sessionID, engagementID)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("harness: agentbind: release %s: %w", path, err)
	}
	return nil
}

// Bind records that agentID (running as agentType) is the engagement
// engagementID, for sessionID. It is idempotent SEQUENTIALLY: binding an
// already-bound agentID again is a no-op success, since the binding is
// immutable once learned (mirrors parent_engagement_id's own immutability).
// It is NOT, by itself, safe against two CONCURRENT callers for the same
// never-yet-bound agentID — both can pass the read at :104 before either
// appends, producing two lines for one agent_id. resolveAgentBinding is
// what closes that gap (its re-Lookup-and-defer, below); a caller that
// invokes Bind directly with a fixed, externally-unique engagementID (as
// this package's own tests do to pre-seed fixtures) does not hit this case.
func Bind(root, sessionID, agentID, agentType, engagementID string) error {
	if agentID == "" {
		return fmt.Errorf("harness: agentbind: empty agent_id")
	}
	existing, err := Lookup(root, sessionID, agentID)
	if err != nil {
		return err
	}
	if existing != "" {
		return nil
	}
	path := agentBindPath(root, sessionID)
	if err := stateroot.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("harness: agentbind: mkdir %s: %w", filepath.Dir(path), err)
	}
	line, err := json.Marshal(binding{AgentID: agentID, AgentType: agentType, EngagementID: engagementID})
	if err != nil {
		return fmt.Errorf("harness: agentbind: marshal: %w", err)
	}
	line = append(line, '\n')
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("harness: agentbind: open %s: %w", path, err)
	}
	defer f.Close()
	if _, err := f.Write(line); err != nil {
		return fmt.Errorf("harness: agentbind: append %s: %w", path, err)
	}
	return nil
}

// Lookup returns the engagement_id bound to agentID in sessionID, or "" if
// no binding exists yet. An empty return with a nil error is the normal
// "not yet resolvable" case — callers distinguish it from a real error, not
// from each other.
func Lookup(root, sessionID, agentID string) (string, error) {
	path := agentBindPath(root, sessionID)
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("harness: agentbind: open %s: %w", path, err)
	}
	defer f.Close()
	found := ""
	if _, err := jsonl.ForEachCommitted(f, func(line []byte) error {
		if found != "" {
			return nil
		}
		var b binding
		if err := json.Unmarshal(line, &b); err != nil {
			return fmt.Errorf("harness: agentbind: parse %s: %w", path, err)
		}
		if b.AgentID == agentID {
			found = b.EngagementID
		}
		return nil
	}); err != nil {
		return "", scanErr(path, err)
	}
	return found, nil
}

func resolveAgentBinding(bindRoot, pendingRoot, sessionID, agentID, agentType string) (string, string, error) {
	diag, err := duplicateBindings(bindRoot, sessionID)
	if err != nil {
		return "", "", err
	}

	if existing, err := Lookup(bindRoot, sessionID, agentID); err != nil {
		return "", diag, err
	} else if existing != "" {
		return existing, diag, nil
	}

	entries, err := peekPending(pendingRoot, sessionID)
	if err != nil {
		return "", diag, err
	}
	already, err := boundEngagementIDs(bindRoot, sessionID)
	if err != nil {
		return "", diag, err
	}
	sawUnboundCandidate := false
	for _, e := range entries {
		if e.SubagentType != agentType {
			continue
		}
		if already[e.EngagementID] {
			continue
		}
		sawUnboundCandidate = true
		claimed, err := claimEngagement(bindRoot, sessionID, e.EngagementID)
		if err != nil {
			return "", diag, err
		}
		if !claimed {
			continue
		}
		if err := Bind(bindRoot, sessionID, agentID, agentType, e.EngagementID); err != nil {
			if relErr := releaseEngagementClaim(bindRoot, sessionID, e.EngagementID); relErr != nil {
				return "", diag, fmt.Errorf("harness: agentbind: bind failed (%w) and claim release also failed: %v", err, relErr)
			}
			return "", diag, err
		}
		winner, err := Lookup(bindRoot, sessionID, agentID)
		if err != nil {
			return "", diag, err
		}
		if winner == "" {
			return "", diag, fmt.Errorf("harness: agentbind: bound %s to %s but re-Lookup returned empty", agentID, e.EngagementID)
		}
		if winner != e.EngagementID {
			if err := releaseEngagementClaim(bindRoot, sessionID, e.EngagementID); err != nil {
				return "", diag, err
			}
		}
		return winner, diag, nil
	}
	if !sawUnboundCandidate {
		return "", diag, nil
	}
	deadline := time.Now().Add(100 * time.Millisecond)
	for {
		bound, err := Lookup(bindRoot, sessionID, agentID)
		if err != nil {
			return "", diag, err
		}
		if bound != "" || time.Now().After(deadline) {
			return bound, diag, nil
		}
		time.Sleep(time.Millisecond)
	}
}

func duplicateBindings(root, sessionID string) (string, error) {
	path := agentBindPath(root, sessionID)
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("harness: agentbind: open %s: %w", path, err)
	}
	defer f.Close()

	canonicalByAgent := map[string]string{}
	agentsByEngagement := map[string][]string{}
	if _, err := jsonl.ForEachCommitted(f, func(line []byte) error {
		var b binding
		if err := json.Unmarshal(line, &b); err != nil {
			return fmt.Errorf("harness: agentbind: parse %s: %w", path, err)
		}
		if _, seen := canonicalByAgent[b.AgentID]; !seen {
			canonicalByAgent[b.AgentID] = b.EngagementID
			agentsByEngagement[b.EngagementID] = append(agentsByEngagement[b.EngagementID], b.AgentID)
		}
		return nil
	}); err != nil {
		return "", scanErr(path, err)
	}

	var diags []string
	for eng, agents := range agentsByEngagement {
		if len(agents) > 1 {
			sorted := append([]string(nil), agents...)
			sort.Strings(sorted)
			diags = append(diags, fmt.Sprintf("engagement_id=%s canonically bound to %d agent_ids (%s)", eng, len(sorted), strings.Join(sorted, ", ")))
		}
	}
	if len(diags) == 0 {
		return "", nil
	}
	sort.Strings(diags)
	return strings.Join(diags, "; "), nil
}

func boundEngagementIDs(root, sessionID string) (map[string]bool, error) {
	path := agentBindPath(root, sessionID)
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return map[string]bool{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("harness: agentbind: open %s: %w", path, err)
	}
	defer f.Close()
	canonical := map[string]string{}
	if _, err := jsonl.ForEachCommitted(f, func(line []byte) error {
		var b binding
		if err := json.Unmarshal(line, &b); err != nil {
			return fmt.Errorf("harness: agentbind: parse %s: %w", path, err)
		}
		if _, seen := canonical[b.AgentID]; !seen {
			canonical[b.AgentID] = b.EngagementID
		}
		return nil
	}); err != nil {
		return nil, scanErr(path, err)
	}
	out := make(map[string]bool, len(canonical))
	for _, eng := range canonical {
		out[eng] = true
	}
	return out, nil
}
