package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"
)

const maxConcurrentCalls = 8

type inflightCall struct {
	cancel context.CancelFunc
	// cancelled is set when notifications/cancelled named this call. Guarded
	// by inflight.mu.
	cancelled bool
	// uncancellable is set once the call has started work that a cancel
	// must not interrupt (a CLI child, see claimUncancellable). A later
	// cancel is then ignored outright, so the client still gets its answer.
	// Guarded by inflight.mu.
	uncancellable bool
}

type inflight struct {
	mu    sync.Mutex
	calls map[string]*inflightCall
	wg    sync.WaitGroup
	slots chan struct{}
}

func newInflight() *inflight {
	return &inflight{calls: map[string]*inflightCall{}, slots: make(chan struct{}, maxConcurrentCalls)}
}

type inflightKey struct{}

// idKey normalizes a JSON-RPC id so `1`, ` 1 ` and the requestId a
// notifications/cancelled carries compare equal. `1` and `"1"` stay distinct,
// as JSON-RPC requires.
func idKey(raw json.RawMessage) string {
	var buf bytes.Buffer
	if err := json.Compact(&buf, raw); err != nil {
		return string(raw)
	}
	return buf.String()
}

func concurrentCall(line string) (json.RawMessage, bool) {
	var peek struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
	}
	if json.Unmarshal([]byte(line), &peek) != nil {
		return nil, false
	}
	if peek.Method != "tools/call" || len(peek.ID) == 0 || string(peek.ID) == "null" {
		return nil, false
	}
	return peek.ID, true
}

func (s *Server) startCall(ctx context.Context, id json.RawMessage, line string) {
	key := idKey(id)
	callCtx, cancel := context.WithCancel(ctx)
	call := &inflightCall{cancel: cancel}
	s.inflight.mu.Lock()
	if _, dup := s.inflight.calls[key]; !dup {
		s.inflight.calls[key] = call
	}
	s.inflight.mu.Unlock()
	callCtx = context.WithValue(callCtx, inflightKey{}, call)

	s.inflight.wg.Add(1)
	go func() {
		defer s.inflight.wg.Done()
		defer func() {
			s.inflight.mu.Lock()
			if s.inflight.calls[key] == call {
				delete(s.inflight.calls, key)
			}
			s.inflight.mu.Unlock()
			cancel()
		}()
		select {
		case s.inflight.slots <- struct{}{}:
			defer func() { <-s.inflight.slots }()
		case <-callCtx.Done():
			if s.cancelledByClient(callCtx) {
				return
			}
		}
		s.handleLine(callCtx, line)
	}()
}

func (s *Server) cancelRequest(params json.RawMessage) {
	var p struct {
		RequestID json.RawMessage `json:"requestId"`
	}
	if json.Unmarshal(params, &p) != nil || len(p.RequestID) == 0 {
		return
	}
	s.inflight.mu.Lock()
	call, ok := s.inflight.calls[idKey(p.RequestID)]
	if ok && call.uncancellable {
		// The spec lets a receiver ignore a cancel it cannot honour. It must
		// then still answer, so the call is neither marked nor suppressed.
		ok = false
	}
	if ok {
		call.cancelled = true
	}
	s.inflight.mu.Unlock()
	if ok {
		call.cancel()
	}
}

func (s *Server) cancelledByClient(ctx context.Context) bool {
	call, ok := ctx.Value(inflightKey{}).(*inflightCall)
	if !ok {
		return false
	}
	s.inflight.mu.Lock()
	defer s.inflight.mu.Unlock()
	return call.cancelled
}

func (s *Server) claimUncancellable(ctx context.Context) bool {
	call, ok := ctx.Value(inflightKey{}).(*inflightCall)
	if !ok {
		return true
	}
	s.inflight.mu.Lock()
	defer s.inflight.mu.Unlock()
	if call.cancelled {
		return false
	}
	call.uncancellable = true
	return true
}

func (s *Server) notCancelledYet(ctx context.Context) bool {
	return !s.cancelledByClient(ctx)
}
