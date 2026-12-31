// Package signin contains the process-boundary defence against an
// interactive browser sign-in. A seat may emit an OAuth URL before it blocks
// waiting for a callback; preserving that process only turns a missing login
// into a hung engagement.
package signin

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
)

// Code is the machine-visible classification shared by every process seat.
const Code = "seat_signed_out"

// Message deliberately omits the URL: OAuth URLs can carry one-time state.
const Message = "the agent requested an interactive browser sign-in; sign in outside peer, then retry"

// BrowserNoop is the Linux-only extra guard for CLIs that honour BROWSER.
// macOS LaunchServices and Windows ShellExecute do not honour it, so they
// rely on URL detection rather than a pretend cross-platform control.
const BrowserNoop = "/bin/true"

// LoginURLError means stderr contained an interactive sign-in URL and the
// runner cancelled the provider before it could wait for the browser flow.
type LoginURLError struct{}

func (*LoginURLError) Error() string { return Message }

// IsLoginURLError is intentionally type-based: URL text is evidence for the
// runner, not durable error detail that callers should have to re-parse.
func IsLoginURLError(err error) bool {
	var loginErr *LoginURLError
	return errors.As(err, &loginErr)
}

// BrowserNoopEnv removes an ambient BROWSER from every seat environment. On
// Linux it replaces it with the driver-authored no-op; elsewhere it stays
// absent because those platform launchers ignore the variable anyway.
func BrowserNoopEnv(env []string, platform string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		name, _, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(name, "BROWSER") {
			continue
		}
		out = append(out, kv)
	}
	if platform == "linux" {
		out = append(out, "BROWSER="+BrowserNoop)
	}
	return out
}

// IsBrowserNoop reports whether an allowlist verifier is looking at the one
// BROWSER value peer itself may author for this platform.
func IsBrowserNoop(name, value, platform string) bool {
	return platform == "linux" && strings.EqualFold(name, "BROWSER") && value == BrowserNoop
}

// Watch derives a context which is cancelled as soon as stderr becomes a
// bounded login-URL-shaped prompt. The returned writer preserves stderr in
// dst exactly as before while inspecting only a rolling, non-durable window.
func Watch(ctx context.Context, dst *bytes.Buffer) (context.Context, context.CancelFunc, io.Writer, *Watcher) {
	runCtx, cancel := context.WithCancel(ctx)
	w := &Watcher{dst: dst, cancel: cancel}
	return runCtx, cancel, w, w
}

// Watcher is safe for os/exec's concurrent stderr copy path.
type Watcher struct {
	dst    *bytes.Buffer
	cancel context.CancelFunc

	mu      sync.Mutex
	tail    string
	matched bool
}

const maxEvidenceBytes = 16 * 1024

func (w *Watcher) Write(p []byte) (int, error) {
	w.mu.Lock()
	n := len(p)
	var err error
	if w.dst != nil {
		n, err = w.dst.Write(p)
	}
	matched := false
	if n > 0 && !w.matched {
		w.tail += string(p[:n])
		if len(w.tail) > maxEvidenceBytes {
			w.tail = w.tail[len(w.tail)-maxEvidenceBytes:]
		}
		w.matched = looksLikeLoginURL(w.tail)
		matched = w.matched
	}
	w.mu.Unlock()
	if matched {
		w.cancel()
	}
	return n, err
}

// Release stops writes to dst, so a caller that gave up waiting can read it.
func (w *Watcher) Release() {
	w.mu.Lock()
	w.dst = nil
	w.mu.Unlock()
}

// Result substitutes the typed outcome only after the child has exited, so
// callers can still consume all stdout that os/exec captured before cancel.
func (w *Watcher) Result(runErr error) error {
	w.mu.Lock()
	matched := w.matched
	w.mu.Unlock()
	if matched {
		return &LoginURLError{}
	}
	return runErr
}

func looksLikeLoginURL(stderr string) bool {
	lower := strings.ToLower(stderr)
	if !strings.Contains(lower, "http://") && !strings.Contains(lower, "https://") {
		return false
	}
	for _, marker := range []string{
		"log in", "login", "sign in", "signin", "sign-in",
		"authenticate", "authentication", "authorize", "authorization", "oauth",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}
