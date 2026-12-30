package driver

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// SignInCheckTimeout bounds a seat's whole zero-quota sign-in check. Copilot
// unpacks about 330 MB into each new home before it answers, and took 4.2
// seconds on a busy Mac.
const SignInCheckTimeout = 30 * time.Second

// SignInProbe is an injected zero-quota sign-in result. Production drivers
// leave it nil and execute their own scoped status check; tests use it to
// isolate the behavior under test from the test process's credential home.
type SignInProbe func(context.Context, *Engagement) error

func CheckSignIn(ctx context.Context, launcher Launcher, engagement *Engagement) error {
	if preflight, ok := launcher.(SignInPreflighter); ok {
		return preflight.PreflightSignIn(ctx, engagement)
	}
	return nil
}

// SignInCheckFailure names a check that could not run or did not finish, so
// neither reads as signed out. Any other cause returns fallback.
func SignInCheckFailure(checkCtx context.Context, seat SeatID, cause error, fallback *SignInError) *SignInError {
	var pathErr *fs.PathError
	var missing *exec.Error
	switch {
	case errors.As(cause, &missing) && errors.Is(cause, exec.ErrNotFound) && !isSeatProgram(seat, missing.Name):
		return &SignInError{Seat: seat, Code: SignInSeatMissing, Message: fmt.Sprintf("%s needs %s, and peer cannot find it on PATH", seat, missing.Name)}
	case errors.Is(cause, exec.ErrNotFound),
		errors.As(cause, &pathErr) && pathErr.Op == "fork/exec" && errors.Is(cause, fs.ErrNotExist):
		return SeatMissingError(seat, string(seat))
	case errors.Is(checkCtx.Err(), context.DeadlineExceeded):
		return &SignInError{Seat: seat, Code: SignInTimedOut, Message: fmt.Sprintf("%s did not finish its sign-in check within %s, so nothing was sent to the provider; the machine may be busy, try again", seat, SignInCheckTimeout)}
	}
	return fallback
}

func isSeatProgram(seat SeatID, name string) bool {
	base := strings.TrimSuffix(filepath.Base(name), ".exe")
	return base == string(seat) || seat == "gemini" && base == "agy"
}

// SeatMissingError says the seat's CLI could not be found.
func SeatMissingError(seat SeatID, cli string) *SignInError {
	return &SignInError{Seat: seat, Code: SignInSeatMissing, Message: fmt.Sprintf("the %s CLI is not installed, or peer cannot find it on PATH; run `peer doctor`", cli)}
}

// InstallChecker is implemented by seats whose write limit depends on the
// installed version, so a missing CLI is not reported as a missing limit.
type InstallChecker interface {
	CheckInstalled() error
}

func CheckInstalled(launcher Launcher) error {
	if checker, ok := launcher.(InstallChecker); ok {
		return checker.CheckInstalled()
	}
	return nil
}

// StatusUnreadable says that a seat's sign-in check gave no answer, and why.
// Without the cause, a sandbox that cannot start reads as a sign-in problem.
func StatusUnreadable(check string, cause error) string {
	text := check + " was unavailable or unrecognised"
	if cause != nil {
		text += " (" + strings.TrimSpace(cause.Error()) + ")"
	}
	return text + "; refusing to start a provider leg"
}
