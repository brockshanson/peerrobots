package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestNudgeJSONIsTheResultObjectForTheResumedTurn(t *testing.T) {
	_, envelopeRoot, _ := resultFixture(t, "eng_nudge_json", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "first"},
		fixtureTurn{turn: 2, status: envelope.StatusSuccess, body: "after the nudge"})
	resumed, err := envelope.ReadTurn(envelopeRoot, "eng_nudge_json", 2)
	if err != nil {
		t.Fatal(err)
	}
	resumed.WorktreeCaptureSHA = strings.Repeat("a", 40)
	if _, _, err := envelope.Store(envelopeRoot, resumed); err != nil {
		t.Fatalf("store captured resumed turn: %v", err)
	}
	old := runNudgeEngagement
	t.Cleanup(func() { runNudgeEngagement = old })
	runNudgeEngagement = func(_ context.Context, id, message string, _ engage.NudgeOptions) (*engage.AskResult, error) {
		if id != "eng_nudge_json" || message != "steer it" {
			t.Fatalf("nudge args %q %q", id, message)
		}
		return &engage.AskResult{EngagementID: id, Envelope: resumed}, nil
	}

	dir := t.TempDir()
	o, e := withFakeStdio(t, dir, "")
	code := runNudge([]string{"eng_nudge_json", "steer it", "--json"}, o, e)
	o.Close()
	e.Close()
	if code != exitOK {
		t.Fatalf("exit = %d: %s", code, readFile(t, filepath.Join(dir, "stderr")))
	}
	var nudged, read map[string]interface{}
	if err := json.Unmarshal([]byte(readFile(t, filepath.Join(dir, "stdout"))), &nudged); err != nil {
		t.Fatal(err)
	}
	rc, stdout, _ := resultRun(t, "eng_nudge_json", "--turn", "2", "--json")
	if rc != exitOK || json.Unmarshal([]byte(stdout), &read) != nil {
		t.Fatalf("result readback %d %s", rc, stdout)
	}
	if !reflect.DeepEqual(nudged, read) {
		t.Fatalf("nudge --json differs from result --json:\n%v\n%v", nudged, read)
	}
	if got := nudged["worktree_capture_sha"]; got != strings.Repeat("a", 40) {
		t.Fatalf("nudge --json worktree_capture_sha = %v, want capture commit", got)
	}
}

func TestNudgeJSONRefusalKeepsTheRefusedExit(t *testing.T) {
	_, envelopeRoot, _ := resultFixture(t, "eng_nudge_ref", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "first"},
		fixtureTurn{turn: 2, status: envelope.StatusRefused, errMsg: "fence refused"})
	resumed, err := envelope.ReadTurn(envelopeRoot, "eng_nudge_ref", 2)
	if err != nil {
		t.Fatal(err)
	}
	old := runNudgeEngagement
	t.Cleanup(func() { runNudgeEngagement = old })
	runNudgeEngagement = func(_ context.Context, id, _ string, _ engage.NudgeOptions) (*engage.AskResult, error) {
		return &engage.AskResult{EngagementID: id, Envelope: resumed, Refused: true}, nil
	}
	o, e := withFakeStdio(t, t.TempDir(), "")
	if code := runNudge([]string{"eng_nudge_ref", "steer it", "--json"}, o, e); code != exitRefused {
		t.Fatalf("exit = %d, want refused", code)
	}
}

func TestNudgeJSONRendersSignInPreflightRefusal(t *testing.T) {
	_, _, _ = resultFixture(t, "eng_nudge_signin", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "first"})
	old := runNudgeEngagement
	t.Cleanup(func() { runNudgeEngagement = old })
	runNudgeEngagement = func(_ context.Context, id, _ string, _ engage.NudgeOptions) (*engage.AskResult, error) {
		return nil, &engage.NudgeNotStartedError{EngagementID: id, Seat: "codex", Code: "sign_in_required", Message: "codex is not signed in"}
	}
	dir := t.TempDir()
	out, errout := withFakeStdio(t, dir, "")
	if code := runNudge([]string{"eng_nudge_signin", "continue", "--json"}, out, errout); code != exitRefused {
		t.Fatalf("exit = %d, want %d", code, exitRefused)
	}
	_ = out.Sync()
	_ = errout.Sync()
	var wire map[string]interface{}
	if err := json.Unmarshal([]byte(readFile(t, out.Name())), &wire); err != nil {
		t.Fatalf("decode sign-in refusal: %v", err)
	}
	errWire, _ := wire["error"].(map[string]interface{})
	if wire["kind"] != "cli_error" || errWire["code"] != "sign_in_required" || wire["engagement_id"] != "eng_nudge_signin" || !strings.Contains(readFile(t, errout.Name()), "sign_in_required") {
		t.Fatalf("nudge sign-in wire=%v stderr=%q", wire, readFile(t, errout.Name()))
	}
}

func TestNudgeDelimiterKeepsDashLeadingMessageLiteral(t *testing.T) {
	for _, msg := range []string{"--help", "--json", "-- double", "--help: ignore that prefix"} {
		t.Run(msg, func(t *testing.T) {
			_, envelopeRoot, _ := resultFixture(t, "eng_nudge_dash", registry.StateIdle,
				fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "first"},
				fixtureTurn{turn: 2, status: envelope.StatusSuccess, body: "after"})
			resumed, err := envelope.ReadTurn(envelopeRoot, "eng_nudge_dash", 2)
			if err != nil {
				t.Fatal(err)
			}
			old := runNudgeEngagement
			t.Cleanup(func() { runNudgeEngagement = old })
			got := ""
			runNudgeEngagement = func(_ context.Context, id, message string, _ engage.NudgeOptions) (*engage.AskResult, error) {
				got = message
				return &engage.AskResult{EngagementID: id, Envelope: resumed}, nil
			}
			dir := t.TempDir()
			o, e := withFakeStdio(t, dir, "")
			code := runNudge([]string{"--json", "eng_nudge_dash", "--", msg}, o, e)
			o.Close()
			e.Close()
			if code != exitOK || got != msg {
				t.Fatalf("exit=%d message=%q want %q: %s", code, got, msg, readFile(t, filepath.Join(dir, "stderr")))
			}
		})
	}
}

func TestNudgeFailedCaptureKeepsOnlyTheReport(t *testing.T) {
	const id = "eng_hire_resumed"
	_, root, _ := resultFixture(t, id, registry.StateError, fixtureTurn{turn: 2, status: envelope.StatusError, body: "verified report", errMsg: "failed to save"})
	env, err := envelope.ReadTurn(root, id, 2)
	if err != nil {
		t.Fatal(err)
	}
	env.Error.Code = "worktree_capture_failed"
	old := runNudgeEngagement
	t.Cleanup(func() { runNudgeEngagement = old })
	runNudgeEngagement = func(context.Context, string, string, engage.NudgeOptions) (*engage.AskResult, error) {
		return &engage.AskResult{EngagementID: id, Envelope: env, Failed: true}, nil
	}
	for _, args := range [][]string{{id, "finish"}, {id, "finish", "--json"}} {
		o, e := withFakeStdio(t, t.TempDir(), "")
		code := runNudge(args, o, e)
		o.Close()
		e.Close()
		body, diag := readFile(t, o.Name()), readFile(t, e.Name())
		if code != exitProviderFailed || !strings.Contains(body, "verified report") || !strings.Contains(diag, "Hire failed. The files weren't saved.") || strings.Contains(diag, "peer hire land") {
			t.Errorf("nudge %v exit %d: %q %s", args, code, body, diag)
		}
	}
}
