package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

type attentionClass string

const (
	attentionNone        attentionClass = ""
	attentionNeedsYou    attentionClass = "needs-you"
	attentionFailed      attentionClass = "failed"
	attentionResultReady attentionClass = "result-ready"
)

const (
	attentionNamedLimit = 3
	attentionReadEvery  = 30 * time.Second
)

type attentionRow struct {
	EngagementID string `json:"engagement_id"`
	DelegationID string `json:"delegation_id"`
	State        string `json:"state"`
	Disposition  string `json:"disposition"`
	HarvestedAt  string `json:"harvested_at"`
}

func (r attentionRow) class() attentionClass {
	unharvested := r.HarvestedAt == ""
	switch {
	case r.State == "error" && unharvested:
		return attentionFailed
	case r.Disposition == "needs-you":
		return attentionNeedsYou
	case r.State == "idle" && r.Disposition == "recent" && unharvested:
		return attentionResultReady
	}
	return attentionNone
}

func (r attentionRow) handle() string {
	if r.DelegationID != "" {
		return r.DelegationID
	}
	return r.EngagementID
}

type attentionTracker struct {
	mu       sync.Mutex
	now      func() time.Time
	every    time.Duration
	baseline map[string]map[string]attentionClass
	lastRead map[string]time.Time
	touched  map[string]map[string]bool
}

func newAttentionTracker() *attentionTracker {
	return &attentionTracker{
		now:      time.Now,
		every:    attentionReadEvery,
		baseline: map[string]map[string]attentionClass{},
		lastRead: map[string]time.Time{},
		touched:  map[string]map[string]bool{},
	}
}

// Handles accumulate across skipped calls, so a delegation answered between reads never returns as news.
func (t *attentionTracker) due(dir string, touched map[string]bool, force bool) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.touched[dir] == nil {
		t.touched[dir] = map[string]bool{}
	}
	for h := range touched {
		t.touched[dir][h] = true
	}
	last, read := t.lastRead[dir]
	return force || !read || t.now().Sub(last) >= t.every
}

var peerHandlePattern = regexp.MustCompile(`\b(?:eng|dlg)_[0-9abcdefghjkmnpqrstvwxyz]{26}\b`)

func touchedHandles(args json.RawMessage, res *toolResult) map[string]bool {
	touched := map[string]bool{}
	for _, m := range peerHandlePattern.FindAllString(string(args), -1) {
		touched[m] = true
	}
	if res != nil {
		if b, err := json.Marshal(res); err == nil {
			for _, m := range peerHandlePattern.FindAllString(string(b), -1) {
				touched[m] = true
			}
		}
	}
	return touched
}

func (t *attentionTracker) observe(dir string, rows []attentionRow, silent bool) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	touched := t.touched[dir]
	delete(t.touched, dir)
	t.lastRead[dir] = t.now()
	prev, seen := t.baseline[dir]
	next := make(map[string]attentionClass, len(rows))
	changed := map[string]attentionClass{}
	for _, r := range rows {
		c := r.class()
		next[r.EngagementID] = c
		if !seen || silent || c == attentionNone || prev[r.EngagementID] == c {
			continue
		}
		if touched[r.EngagementID] || (r.DelegationID != "" && touched[r.DelegationID]) {
			continue
		}
		h := r.handle()
		if old, ok := changed[h]; !ok || attentionRank(c) < attentionRank(old) {
			changed[h] = c
		}
	}
	t.baseline[dir] = next
	return formatAttentionFooter(changed)
}

func attentionRank(c attentionClass) int {
	switch c {
	case attentionFailed:
		return 0
	case attentionNeedsYou:
		return 1
	}
	return 2
}

func formatAttentionFooter(changed map[string]attentionClass) string {
	if len(changed) == 0 {
		return ""
	}
	handles := make([]string, 0, len(changed))
	for h := range changed {
		handles = append(handles, h)
	}
	sort.Slice(handles, func(i, j int) bool {
		ri, rj := attentionRank(changed[handles[i]]), attentionRank(changed[handles[j]])
		if ri != rj {
			return ri < rj
		}
		return handles[i] < handles[j]
	})
	named := handles
	if len(named) > attentionNamedLimit {
		named = named[:attentionNamedLimit]
	}
	parts := make([]string, 0, len(named)+1)
	for _, h := range named {
		parts = append(parts, fmt.Sprintf("%s %s", h, changed[h]))
	}
	if extra := len(handles) - len(named); extra > 0 {
		parts = append(parts, fmt.Sprintf("+%d more", extra))
	}
	noun := "delegation"
	if len(handles) > 1 {
		noun = "delegations"
	}
	return fmt.Sprintf("peer: %d other %s changed: %s. Call peer_status for details.", len(handles), noun, strings.Join(parts, "; "))
}

func (s *Server) withAttention(ctx context.Context, name string, args json.RawMessage, res *toolResult) *toolResult {
	if !s.cfg.AttentionFooter || res == nil || s.cfg.RunCLI == nil || ctx.Err() != nil {
		return res
	}
	dir := CLIDir(ctx)
	if !s.attention.due(dir, touchedHandles(args, res), name == peerStatusTool.Name) {
		return res
	}
	out, _, err := s.cfg.RunCLI(ctx, []string{"status", "--json", "--all"})
	if err != nil {
		return res
	}
	var report struct {
		Rows []attentionRow `json:"rows"`
	}
	if json.Unmarshal(out, &report) != nil {
		return res
	}
	footer := s.attention.observe(dir, report.Rows, name == peerStatusTool.Name)
	if footer != "" {
		res.Content = append(res.Content, contentBlock{Type: "text", Text: footer})
	}
	return res
}
