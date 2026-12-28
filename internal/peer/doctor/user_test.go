package doctor

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func claudeSeat(t *testing.T, r Report) Seat {
	t.Helper()
	for _, s := range r.Seats {
		if s.Seat == "claude" {
			return s
		}
	}
	t.Fatal("no claude seat")
	return Seat{}
}

func TestClaudeProbeDerivesUserWhenUnset(t *testing.T) {
	d, _ := fixtureDeps(t)
	d.Probe = func(_ context.Context, _ string, _ ...string) (string, error) { return "2.1.1 (Claude Code)", nil }
	var gotEnv []string
	d.ProbeScoped = func(_ context.Context, env []string, p string, args ...string) (string, error) {
		switch filepath.Base(p) + " " + strings.Join(args, " ") {
		case "codex login status":
			return "Logged in using ChatGPT", nil
		case "claude auth status":
			gotEnv = env
			return `{"loggedIn":true,"authMethod":"claude.ai"}`, nil
		default:
			t.Fatalf("scoped status = %q %q", p, args)
		}
		return "", nil
	}
	d.LoginUser = func() (string, error) { return "alice", nil }
	s := claudeSeat(t, Collect(context.Background(), d))
	if s.Status != "ready" || !strings.Contains(strings.Join(gotEnv, "\n"), "USER=alice") {
		t.Fatalf("seat %+v env %v", s, gotEnv)
	}
}

func TestClaudeUndeterminableUserIsNotSignedOut(t *testing.T) {
	d, _ := fixtureDeps(t)
	d.Probe = func(_ context.Context, p string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "auth" {
			t.Fatal("must not probe auth when USER cannot be determined")
		}
		return "2.1.1 (Claude Code)", nil
	}
	d.LoginUser = func() (string, error) { return "", errors.New("no passwd entry") }
	s := claudeSeat(t, Collect(context.Background(), d))
	if s.Status == "not signed in" || strings.Contains(s.Fix, "auth login") || strings.Contains(s.Fix, "''") {
		t.Fatalf("misleading advice: %+v", s)
	}
	if !strings.Contains(s.Note, "cannot determine user (USER unset)") {
		t.Fatalf("note %q", s.Note)
	}
}

func TestClaudeProbeKeepsCallerUser(t *testing.T) {
	d, _ := fixtureDeps(t)
	base := d.Getenv
	d.Getenv = func(k string) string {
		if k == "USER" {
			return "bob"
		}
		return base(k)
	}
	d.Probe = func(_ context.Context, p string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "auth" {
			return `{"loggedIn":true,"authMethod":"claude.ai"}`, nil
		}
		return "2.1.1 (Claude Code)", nil
	}
	d.ProbeEnv = func(context.Context, []string, string, ...string) (string, error) {
		t.Fatal("USER was set; the plain inherited-env probe should run")
		return "", nil
	}
	d.LoginUser = func() (string, error) { t.Fatal("lookup not needed"); return "", nil }
	if s := claudeSeat(t, Collect(context.Background(), d)); s.Status != "ready" {
		t.Fatalf("%+v", s)
	}
}
