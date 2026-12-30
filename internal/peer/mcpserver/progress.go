package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"
)

var progressInterval = 10 * time.Second

type progressReporter struct {
	s     *Server
	token json.RawMessage
	mu    sync.Mutex
	n     int
}

type progressKey struct{}

func (s *Server) withProgress(ctx context.Context, params json.RawMessage) context.Context {
	var p struct {
		Meta struct {
			ProgressToken json.RawMessage `json:"progressToken"`
		} `json:"_meta"`
	}
	if json.Unmarshal(params, &p) != nil {
		return ctx
	}
	tok := p.Meta.ProgressToken
	if len(tok) == 0 || string(tok) == "null" {
		return ctx
	}
	// The spec allows a string or an integer token.
	var probe interface{}
	if json.Unmarshal(tok, &probe) != nil {
		return ctx
	}
	switch probe.(type) {
	case string, float64:
	default:
		return ctx
	}
	return context.WithValue(ctx, progressKey{}, &progressReporter{s: s, token: tok})
}

func (s *Server) progress(ctx context.Context, message string) {
	r, ok := ctx.Value(progressKey{}).(*progressReporter)
	if !ok || s.cancelledByClient(ctx) {
		return
	}
	r.mu.Lock()
	r.n++
	n := r.n
	r.mu.Unlock()
	s.writeNotification("notifications/progress", map[string]interface{}{
		"progressToken": r.token,
		"progress":      n,
		"message":       message,
	})
}

func (s *Server) wantsProgress(ctx context.Context) bool {
	_, ok := ctx.Value(progressKey{}).(*progressReporter)
	return ok
}

func (s *Server) progressWhile(ctx context.Context, id string, started time.Time) (stop func()) {
	if !s.wantsProgress(ctx) {
		return func() {}
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		t := time.NewTicker(progressInterval)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				elapsed := time.Since(started).Round(time.Second)
				if id == "" {
					s.progress(ctx, fmt.Sprintf("Still starting the ask after %s; the disk may be slow, or another ask is being counted.", elapsed))
					continue
				}
				s.progress(ctx, fmt.Sprintf("Still working after %s (engagement %s, %s).", elapsed, id, s.statusState(ctx, id)))
			}
		}
	}()
	return func() { close(done); wg.Wait() }
}

func (s *Server) statusState(ctx context.Context, id string) string {
	if s.cfg.RunCLI == nil {
		return "state unavailable"
	}
	out, _, err := s.cfg.RunCLI(ctx, []string{"status", "--json", id})
	report, decodeErr := decodeCLIJSON(out)
	if err != nil || decodeErr != nil {
		return "state unavailable"
	}
	rows, _ := report["rows"].([]interface{})
	if len(rows) != 1 {
		return "state unavailable"
	}
	row, _ := rows[0].(map[string]interface{})
	state, _ := row["state"].(string)
	if state == "" {
		return "state unavailable"
	}
	return "state " + state
}

func (s *Server) writeNotification(method string, params interface{}) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := json.Marshal(map[string]interface{}{"jsonrpc": "2.0", "method": method, "params": params})
	if err != nil {
		fmt.Fprintf(s.cfg.Stderr, "mcpserver: marshal notification: %v\n", err)
		return
	}
	data = append(data, '\n')
	if _, err := s.cfg.Stdout.Write(data); err != nil {
		fmt.Fprintf(s.cfg.Stderr, "mcpserver: write notification: %v\n", err)
	}
}
