package driver

import (
	"context"
	"errors"
	"io/fs"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestSignInCheckFailureNamesMissingAndUnfinishedChecks(t *testing.T) {
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	fallback := &SignInError{Seat: "claude", Code: SignInContract, Message: "unrecognised"}
	for _, c := range []struct {
		name       string
		ctx        context.Context
		cause      error
		code, text string
	}{
		{"not on PATH", context.Background(), &exec.Error{Name: "claude", Err: exec.ErrNotFound}, SignInSeatMissing, "not installed"},
		{"a helper is missing", context.Background(), &exec.Error{Name: "bwrap", Err: exec.ErrNotFound}, SignInSeatMissing, "needs bwrap"},
		{"absolute path gone", context.Background(), &fs.PathError{Op: "fork/exec", Path: "/x/claude", Err: fs.ErrNotExist}, SignInSeatMissing, "not installed"},
		{"missing workdir", context.Background(), &fs.PathError{Op: "chdir", Path: "/x", Err: fs.ErrNotExist}, SignInContract, "unrecognised"},
		{"ran out of time", expired, errors.New("signal: killed"), SignInTimedOut, "did not finish"},
		{"answered oddly", context.Background(), nil, SignInContract, "unrecognised"},
	} {
		if got := SignInCheckFailure(c.ctx, "claude", c.cause, fallback); got.Code != c.code || !strings.Contains(got.Message, c.text) {
			t.Errorf("%s = %+v, want %s", c.name, got, c.code)
		}
	}
}

func TestAnUnreadableStatusSaysWhatTheSeatSaid(t *testing.T) {
	got := StatusUnreadable("claude auth status", errors.New("exit status 1: bwrap: setting up uid map: Permission denied"))
	if !strings.Contains(got, "bwrap: setting up uid map") {
		t.Error(got)
	}
	if got := StatusUnreadable("claude auth status", nil); strings.Contains(got, "(") {
		t.Error(got)
	}
}
