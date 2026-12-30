package main

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/doctor"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func TestDoctorSaysWhatItsChecksCover(t *testing.T) {
	oldPlatform, oldNow := doctorPlatform, doctorNow
	t.Cleanup(func() { doctorPlatform, doctorNow = oldPlatform, oldNow })
	doctorPlatform = "darwin"
	doctorNow = func() time.Time { return time.Date(2026, 12, 25, 18, 0, 0, 0, time.Local) }
	all := []selfcheck.Limit{selfcheck.Files, selfcheck.Writes, selfcheck.Network, selfcheck.Environment, selfcheck.Programs}
	escaped := &selfcheck.Problem{Verdict: selfcheck.Fail, Limit: selfcheck.Network, Why: "x", Seat: "codex", Version: "0.180.0"}
	for name, c := range map[string]struct {
		seat, status, version string
		held                  map[string][]selfcheck.Limit
		err                   error
		says, never, note     string
		ready                 bool
	}{
		"both jobs":       {seat: "codex", held: map[string][]selfcheck.Limit{"ask": all[:4], "hire": all[1:4]}, says: "checked: file changes, network, secrets (2026-12-25)", ready: true},
		"every limit":     {seat: "claude", held: map[string][]selfcheck.Limit{"ask": all}, says: "checked: files, network, secrets, programs (2026-12-25)", ready: true},
		"hires only":      {seat: "copilot", version: "9.9.9", held: map[string][]selfcheck.Limit{"hire": all[:4]}, says: "checked: files, network, secrets (2026-12-25); hires only, asks not checked", ready: true},
		"new version":     {seat: "gemini", version: "9.9.9", held: map[string][]selfcheck.Limit{"ask": all, "hire": all}, says: "checked: files", never: "NOT ENFORCED", ready: true},
		"not compared":    {seat: "codex", held: map[string][]selfcheck.Limit{"ask": all}, note: "a policy stops the comparison", says: "hires not checked; a policy stops the comparison", ready: true},
		"nothing checked": {seat: "codex", held: map[string][]selfcheck.Limit{}, says: "peer doesn't check this seat here yet", never: "checked:", ready: true},
		"escaped":         {seat: "codex", err: escaped, says: "didn't keep this job off the network", never: "checked:"},
		"signed out":      {seat: "codex", status: "not signed in", err: errors.New("must not run"), never: "must not run"},
	} {
		t.Run(name, func(t *testing.T) {
			status := c.status
			if status == "" {
				status = "ready"
			}
			r := doctor.Report{Ready: status == "ready", Seats: []doctor.Seat{{Seat: c.seat, Status: status, Version: c.version, ClaimsUnmeasured: c.version != ""}}}
			selfCheckSeats(context.Background(), &r, func(_ context.Context, verb, seat string) ([]selfcheck.Limit, string, error) {
				if seat == "claude" && verb == "hire" || seat != c.seat {
					t.Errorf("checked %s %s", seat, verb)
				}
				return slices.Clone(c.held[verb]), c.note, c.err
			})
			text := strings.Join(doctorLines(&bytes.Buffer{}, r), "\n")
			if !strings.Contains(strings.Join(strings.Fields(text), " "), c.says) || c.never != "" && strings.Contains(text, c.never) || strings.Contains(text, "verified") {
				t.Errorf("doctor says:\n%s", text)
			}
			if r.Ready != c.ready {
				t.Errorf("ready is %t", r.Ready)
			}
		})
	}
	doctorPlatform = "windows"
	r := doctor.Report{Seats: []doctor.Seat{{Seat: "codex", Status: "ready"}, {Seat: "claude", Status: "ready"}}}
	selfCheckSeats(context.Background(), &r, func(_ context.Context, _, seat string) ([]selfcheck.Limit, string, error) {
		if seat != "claude" {
			t.Errorf("checked %s on Windows", seat)
		}
		return all, "", nil
	})
	if text := strings.Join(doctorLines(&bytes.Buffer{}, r), "\n"); r.Seats[1].SelfCheck == nil || !strings.Contains(strings.Join(strings.Fields(text), " "), "peer tests only claude's limits before a job so far") {
		t.Errorf("doctor on Windows says:\n%s", text)
	}
}

func TestDoctorTellsWhatClaudesSandboxNeeds(t *testing.T) {
	why := "Claude can't start here: its sandbox needs socat. To set it up:"
	for _, status := range []string{"ready", "not ready", "not signed in"} {
		r := doctor.Report{Seats: []doctor.Seat{{Seat: "claude", Status: status, Warning: why + " peer-setup ubuntu", SandboxWhy: why, SandboxFix: "peer-setup ubuntu", Fix: "peer-setup ubuntu"}}}
		text := strings.Join(strings.Fields(strings.Join(doctorLines(&bytes.Buffer{}, r), "\n")), " ")
		if strings.Count(text, "its sandbox needs socat") != 1 || strings.Contains(text, "Ubuntu stops its sandbox") || !strings.Contains(text, "peer-setup ubuntu") {
			t.Errorf("%s: %s", status, text)
		}
	}
	r := doctor.Report{Seats: []doctor.Seat{{Seat: "gemini", Status: "not ready", Warning: "Gemini can't work here"}}}
	if text := strings.Join(doctorLines(&bytes.Buffer{}, r), "\n"); !strings.Contains(text, "can't work here") {
		t.Error(text)
	}
}
