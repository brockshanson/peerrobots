package gemini

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// DefaultPrintTimeout is what an engagement gets when nothing else decides.
//
// It is deliberately well above agy's own 5m default — evidence, not
// taste: 5m was measured to kill ordinary research briefs, and no caller in
// this repo sets a deadline today (nothing in engage/ or cmd/peer/ calls
// context.WithTimeout), so the default is what every engagement actually
// gets. A ceiling still exists — an unbounded wait would turn a hung seat
// into a hung orchestrator — it is simply high enough that reaching it
// means something is wrong rather than that the brief was ambitious.
const DefaultPrintTimeout = 15 * time.Minute

const printTimeoutEnv = "PEER_AGY_PRINT_TIMEOUT"

const printTimeoutMargin = 5 * time.Second

func resolvePrintTimeout(ctx context.Context, getenv func(string) string) time.Duration {
	if ctx != nil {
		if deadline, ok := ctx.Deadline(); ok {
			if remaining := time.Until(deadline) - printTimeoutMargin; remaining > 0 {
				return remaining
			}
			return time.Second
		}
	}
	if getenv != nil {
		if raw := strings.TrimSpace(getenv(printTimeoutEnv)); raw != "" {
			if d, err := time.ParseDuration(raw); err == nil && d > 0 {
				return d
			}
		}
	}
	return DefaultPrintTimeout
}

var errPrintTimeout = errors.New("agy print-mode timeout")

var printTimeoutSignature = regexp.MustCompile(`(?i)print[- ]?timeout|timeout waiting for response|deadline exceeded|context canceled`)

// Deliberately NOT anchored to the trailing "; returning partial output"
// clause — that half of the sentence is exactly the kind of wording a point
// release reflows without notice, where the "[agy] print timeout after
// <dur> with turn in progress" lead-in is the part identifying the
// mechanism, not the prose describing its consequence.
var printTimeoutNilErrSignature = regexp.MustCompile(`(?im)^\[agy\] print timeout after \S+ with turn in progress`)

func classifyPrintTimeout(ctx context.Context, runErr error, stderr string, applied time.Duration) error {
	if runErr == nil {
		if printTimeoutNilErrSignature.MatchString(stderr) {
			return fmt.Errorf("%w after %s (agy exited 0 with partial output): %s",
				errPrintTimeout, applied, strings.TrimSpace(stderr))
		}
		return nil
	}
	hit := printTimeoutSignature.MatchString(stderr) || printTimeoutSignature.MatchString(runErr.Error())
	if ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		hit = true
	}
	if !hit {
		return runErr
	}
	return fmt.Errorf("%w after %s: %v", errPrintTimeout, applied, runErr)
}

func printTimeoutMessage(applied time.Duration, detail string, partialResponse string) string {
	msg := fmt.Sprintf(
		"agy stopped after its %s limit. Raise it with %s (such as %s=30m) or shorten the brief: %s",
		applied, printTimeoutEnv, printTimeoutEnv, detail)
	if partialResponse != "" {
		msg += fmt.Sprintf(" Partial response before the ceiling: %s", truncate(partialResponse, 2000))
	}
	return msg
}
