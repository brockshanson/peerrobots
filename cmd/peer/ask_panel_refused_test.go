package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type signedOutLauncher struct{ multiTestLauncher }

func (l *signedOutLauncher) PreflightSignIn(context.Context, *driver.Engagement) error {
	return &driver.SignInError{Code: driver.SignInNotSignedIn, Message: "not signed in"}
}

func savedPanelRows(root string) ([]registry.Row, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var rows []registry.Row
	for _, entry := range entries {
		if !registry.IsRowFileName(entry.Name()) {
			continue
		}
		row, err := registry.Load(root, strings.TrimSuffix(entry.Name(), ".json"))
		if err != nil {
			return nil, err
		}
		rows = append(rows, *row)
	}
	return rows, nil
}

func refusedPanel(t *testing.T, signedIn string, args ...string) (root string, parent *registry.Row, stderr string) {
	t.Helper()
	_, stdout, errout, state := briefHarness(t, true, "")
	resolveAskLauncher = func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		l := multiTestLauncher{seat: driver.SeatID(seat)}
		if seat == signedIn {
			return &l, model, effort, nil
		}
		return &signedOutLauncher{l}, model, effort, nil
	}
	run(append([]string{"ask", "gemini,codex", "question"}, args...), stdout, errout)
	root = filepath.Join(state, "registry")
	rows, err := savedPanelRows(root)
	if err != nil {
		t.Fatal(err)
	}
	for i := range rows {
		if rows[i].ParentKind == "ask" {
			parent = &rows[i]
		}
	}
	if parent == nil {
		t.Fatalf("no panel was recorded: %s", readTestFile(t, errout))
	}
	return root, parent, readTestFile(t, errout)
}

func TestAskPanel_EndsWhenItsSeatsAreRefused(t *testing.T) {
	for _, tc := range []struct {
		name, signedIn string
		args           []string
		want           registry.State
	}{
		{"every seat refused", "", nil, registry.StateError},
		{"one seat refused", "gemini", nil, registry.StateIdle},
		{"last seat answers", "codex", nil, registry.StateIdle},
		{"synthesis never starts", "", []string{"--synthesize", "codex"}, registry.StateError},
		{"synthesis is one answer short", "gemini", []string{"--synthesize", "codex"}, registry.StateIdle},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, parent, stderr := refusedPanel(t, tc.signedIn, tc.args...)
			if parent.State != tc.want {
				t.Fatalf("panel state = %s, want %s\n%s", parent.State, tc.want, stderr)
			}
			for _, args := range [][]string{{"wait", parent.EngagementID, "--timeout", "2s"}, {"status", "--all"}, {"ack", "--all"}} {
				out, errout := newTestOutput(t), newTestOutput(t)
				if code := run(args, out, errout); code != exitOK {
					t.Errorf("peer %s: exit=%d %s", args[0], code, readTestFile(t, errout))
				}
			}
		})
	}
}

func TestAskPanel_AStuckPanelCanBeCleared(t *testing.T) {
	for _, args := range [][]string{nil, {"--synthesize", "codex"}} {
		for _, clear := range [][]string{{"ask", "kill"}, {"reap"}} {
			t.Run(strings.Join(append(clear, args...), " "), func(t *testing.T) {
				root, parent, _ := refusedPanel(t, "", args...)
				if _, err := registry.Update(root, parent.EngagementID, func(r *registry.Row) error { r.State = registry.StateInvoking; return nil }); err != nil {
					t.Fatal(err)
				}
				command := clear
				if clear[0] == "ask" {
					command = append(append([]string{}, clear...), parent.EngagementID)
				}
				out, errout := newTestOutput(t), newTestOutput(t)
				code := run(command, out, errout)
				row, err := registry.Load(root, parent.EngagementID)
				if err != nil || code != exitOK || row.State != registry.StateError {
					t.Fatalf("exit=%d state=%v err=%v\n%s%s", code, row, err, readTestFile(t, out), readTestFile(t, errout))
				}
			})
		}
	}
}

func TestAskPanel_KillNamesTheSeatsStillRunning(t *testing.T) {
	root, parent, _ := refusedPanel(t, "")
	running := parent.VoiceEngagementIDs[1]
	for _, id := range []string{parent.EngagementID, running} {
		if _, err := registry.Update(root, id, func(r *registry.Row) error { r.State = registry.StateInvoking; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	out, errout := newTestOutput(t), newTestOutput(t)
	code := run([]string{"ask", "kill", parent.EngagementID}, out, errout)
	got := readTestFile(t, errout)
	if code == exitOK || !strings.Contains(got, running) || strings.Contains(got, parent.VoiceEngagementIDs[0]) {
		t.Fatalf("exit=%d, want only %s named:\n%s", code, running, got)
	}
}

func TestAskPanel_TheHourlyLimitNamesItsSetting(t *testing.T) {
	_, stdout, stderr, root := briefHarness(t, false, "")
	t.Setenv("PEER_ASK_LIMIT", "1")
	resolveAskLauncher = func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return &multiTestLauncher{seat: driver.SeatID(seat)}, model, effort, nil
	}
	code := run([]string{"ask", "gemini,codex", "question"}, stdout, stderr)
	if got := readTestFile(t, stderr); code != exitRefused || !strings.Contains(got, "PEER_ASK_LIMIT") {
		t.Fatalf("exit=%d: %s", code, got)
	}
	rows, err := savedPanelRows(filepath.Join(root, "registry"))
	if err != nil && !os.IsNotExist(err) || len(rows) != 0 {
		t.Fatalf("a panel over the limit left rows behind: %v %v", rows, err)
	}
}

type stopsPanelLauncher struct {
	multiTestLauncher
	stop    func()
	invoked *bool
}

func (l *stopsPanelLauncher) Fence(r fence.Request) (fence.Profile, error) {
	l.stop()
	return l.multiTestLauncher.Fence(r)
}

func (l *stopsPanelLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	*l.invoked = true
	return l.multiTestLauncher.Invoke(ctx, e, brief)
}

func TestAskPanel_AStoppedPanelNeverStartsItsSynthesis(t *testing.T) {
	_, stdout, stderr, state := briefHarness(t, false, "")
	root := filepath.Join(state, "registry")
	stopped, invoked := false, false
	stop := func() {
		rows, _ := savedPanelRows(root)
		for _, row := range rows {
			if row.ParentKind != "ask" {
				continue
			}
			for _, id := range row.VoiceEngagementIDs[:2] {
				if child, err := registry.Load(root, id); err != nil || !child.State.Terminal() && child.State != registry.StateIdle {
					return
				}
			}
			out, errout := newTestOutput(t), newTestOutput(t)
			if code := run([]string{"ask", "kill", row.EngagementID}, out, errout); code != exitOK {
				t.Errorf("ask kill: exit=%d %s", code, readTestFile(t, errout))
			}
			stopped = true
		}
	}
	resolveAskLauncher = func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		l := multiTestLauncher{seat: driver.SeatID(seat)}
		if seat == "claude" {
			return &stopsPanelLauncher{l, stop, &invoked}, model, effort, nil
		}
		return &l, model, effort, nil
	}
	code := run([]string{"ask", "gemini,codex", "question", "--synthesize", "claude"}, stdout, stderr)
	if !stopped || invoked || code == exitOK || !strings.Contains(readTestFile(t, stderr), "panel was stopped") {
		t.Fatalf("stopped=%v invoked=%v exit=%d\n%s", stopped, invoked, code, readTestFile(t, stderr))
	}
	rows, err := savedPanelRows(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.State == registry.StateMinting || row.State == registry.StateInvoking {
			t.Errorf("%s was left %s", row.EngagementID, row.State)
		}
	}
}

func statusRow(t *testing.T, id string) statusJSONRow {
	t.Helper()
	out, errout := newTestOutput(t), newTestOutput(t)
	if code := run([]string{"status", id, "--json"}, out, errout); code != exitOK {
		t.Fatalf("status exit=%d %s", code, readTestFile(t, errout))
	}
	var got struct {
		Rows []statusJSONRow `json:"rows"`
	}
	if err := json.Unmarshal([]byte(readTestFile(t, out)), &got); err != nil || len(got.Rows) != 1 {
		t.Fatalf("rows=%d err=%v", len(got.Rows), err)
	}
	return got.Rows[0]
}

type statusJSONVoice struct {
	State         string  `json:"state"`
	FailureReason *string `json:"failure_reason"`
}

type statusJSONRow struct {
	State         string `json:"state"`
	FailureReason string `json:"failure_reason"`
	Disposition   string `json:"disposition"`
	Panel         struct {
		Voices []statusJSONVoice `json:"voices"`
	} `json:"panel"`
	HireParent struct {
		VoiceDetail []statusJSONVoice `json:"voice_detail"`
	} `json:"hire_parent"`
}

func voiceFailures(voices []statusJSONVoice) string {
	var out []string
	for _, v := range voices {
		reason := "-"
		if v.FailureReason != nil {
			reason = *v.FailureReason
		}
		out = append(out, v.State+" "+reason)
	}
	return strings.Join(out, "; ")
}

func TestAskPanel_StatusJSONSaysWhyItFailed(t *testing.T) {
	const short = "synthesis requires at least two successful provider voices; external testimony does not count"
	for _, tc := range []struct {
		name, signedIn string
		args           []string
		state, failure string
		disposition    string
		voices         string
	}{
		{"every seat refused", "", nil, "error", "no agent answered", "needs-you", "error sign_in_required; error sign_in_required"},
		{"synthesis never starts", "", []string{"--synthesize", "codex"}, "error", "no agent answered", "needs-you", "error sign_in_required; error sign_in_required; error " + short},
		{"one seat refused", "gemini", nil, "idle", "", "recent", "idle -; error sign_in_required"},
		{"one answer short", "gemini", []string{"--synthesize", "codex"}, "idle", "", "recent", "idle -; error sign_in_required; error " + short},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, parent, _ := refusedPanel(t, tc.signedIn, tc.args...)
			got := statusRow(t, parent.EngagementID)
			if got.State != tc.state || got.FailureReason != tc.failure || got.Disposition != tc.disposition || voiceFailures(got.Panel.Voices) != tc.voices {
				t.Fatalf("state=%s failure=%q disposition=%s voices=%s", got.State, got.FailureReason, got.Disposition, voiceFailures(got.Panel.Voices))
			}
		})
	}
}

func TestOverviewAndStatusKeepRefusalsDistinctFromSkippedWork(t *testing.T) {
	_, parent, _ := refusedPanel(t, "gemini", "--synthesize", "codex")
	for _, args := range [][]string{
		{"status", parent.EngagementID},
		{"wait", parent.EngagementID, "--timeout", "5s"},
		{"result", parent.EngagementID, "--overview"},
	} {
		out, diag := newTestOutput(t), newTestOutput(t)
		if code := run(args, out, diag); code != exitOK {
			t.Fatalf("peer %s exited %d: %s", args, code, readTestFile(t, diag))
		}
		text := readTestFile(t, out)
		for _, label := range []string{"Gemini · Answered", "Codex · Sign-in failed", "Synthesis · Codex · Did not run"} {
			if !strings.Contains(text, label) {
				t.Errorf("peer %s lost %q:\n%s", args, label, text)
			}
		}
	}
}
