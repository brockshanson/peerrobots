package main

import (
	"context"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestExitCodeTopicAndVerbFooters(t *testing.T) {
	out, errout := withFakeStdio(t, t.TempDir(), "")
	if got := run([]string{"help", "exit-codes"}, out, errout); got != exitOK {
		t.Fatalf("topic exit=%d", got)
	}
	text := readFile(t, out.Name())
	var codes []string
	for _, line := range strings.Split(text, "\n") {
		if code, _, ok := strings.Cut(line, "  "); ok && len(code) == 1 {
			codes = append(codes, code)
		}
	}
	if fmt.Sprint(codes) != "[0 2 3 4 5 6 7 8]" {
		t.Fatalf("documented codes=%v", codes)
	}
	for _, verb := range helpVerbNames() {
		t.Run(verb, func(t *testing.T) {
			for _, args := range [][]string{{"help", verb}, {"help", verb, "--long"}} {
				out, errout := withFakeStdio(t, t.TempDir(), "")
				if got := run(args, out, errout); got != exitOK {
					t.Fatalf("%v exit=%d", args, got)
				}
				if body := readFile(t, out.Name()); !strings.HasSuffix(body, exitHelpLine) || strings.Count(body, exitHelpLine) != 1 {
					t.Fatalf("%v must end in one exit-codes pointer: %s", args, body)
				}
			}
		})
	}
}

func TestExitContractAcrossVerbs(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "envelopes"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PEER_REGISTRY_ROOT", filepath.Join(root, "registry"))
	t.Setenv("PEERROBOTS_LOG_DIR", writeRawLog(t, root, rawLine("eng_orphan", "start", "2026-10-14T00:00:00Z", "positive control")))
	t.Setenv("PEER_ENVELOPE_ROOT", filepath.Join(root, "envelopes"))
	t.Setenv("PEER_HIRE_NO_BEAD", "1")
	cases := []struct {
		name string
		args []string
		want int
	}{
		{"usage/ask", []string{"ask"}, 2}, {"usage/hire", []string{"hire"}, 2},
		{"usage/promote", []string{"promote"}, 2}, {"usage/nudge", []string{"nudge"}, 2},
		{"usage/status", []string{"status", "a", "b"}, 2}, {"usage/result", []string{"result"}, 2},
		{"usage/watch", []string{"watch", "a", "b"}, 2}, {"usage/wait", []string{"wait"}, 2},
		{"usage/events", []string{"events"}, 2}, {"usage/ledger", []string{"ledger"}, 2},
		{"usage/ack", []string{"ack"}, 2}, {"usage/install", []string{"install"}, 2},
		{"usage/bridge", []string{"bridge"}, 2}, {"usage/plugin", []string{"plugin"}, 2},
		{"usage/completion", []string{"completion"}, 2}, {"usage/version", []string{"version", "--bad"}, 2},
		{"usage/mcp-serve", []string{"mcp-serve", "--bad"}, 2},
		{"usage/harness", []string{"harness"}, 2}, {"usage/help", []string{"help", "absent"}, 2},
		{"empty/status", []string{"status"}, 0}, {"empty/watch", []string{"watch", "--once"}, 0},
		{"empty/ledger", []string{"ledger", "bead", "bead_absent", "--dir", root}, 0}, {"empty/ack", []string{"ack", "--all"}, 0},
		{"orphan/events", []string{"events", "eng_orphan"}, 0},
		{"cursor/events", []string{"events", "eng_orphan", "--since", "999"}, 0},
	}
	for _, verb := range []string{"status", "result", "watch", "wait", "events", "ack", "promote", "nudge"} {
		args := []string{verb, "eng_absent"}
		if verb == "nudge" {
			args = append(args, "message")
		}
		cases = append(cases, struct {
			name string
			args []string
			want int
		}{"unknown/" + verb, args, 5})
	}
	for _, sub := range []string{"finish", "kill", "harvest", "redispatch"} {
		cases = append(cases, struct {
			name string
			args []string
			want int
		}{"unknown/hire-" + sub, []string{"hire", sub, "eng_absent"}, 5})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, errout := withFakeStdio(t, t.TempDir(), "")
			if got := run(tc.args, out, errout); got != tc.want {
				t.Fatalf("%v exit=%d want=%d stderr=%s", tc.args, got, tc.want, readFile(t, errout.Name()))
			}
		})
	}
	if err := registry.Create(filepath.Join(root, "registry"), statusTestRow("eng_empty", registry.StateInvoking)); err != nil {
		t.Fatal(err)
	}
	out, errout := withFakeStdio(t, t.TempDir(), "")
	if got := run([]string{"events", "eng_empty"}, out, errout); got != 0 {
		t.Fatalf("known empty events=%d", got)
	}
	if err := os.Remove(filepath.Join(os.Getenv("PEERROBOTS_LOG_DIR"), "events.jsonl")); err != nil {
		t.Fatal(err)
	}
	out, errout = withFakeStdio(t, t.TempDir(), "")
	if got := run([]string{"events", "eng_empty"}, out, errout); got != 5 {
		t.Fatalf("missing log=%d", got)
	}
}

func TestNudgeExitDistinguishesRefusalFromFailure(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PEER_REGISTRY_ROOT", root)
	if err := registry.Create(root, statusTestRow("eng_fixture", registry.StateIdle)); err != nil {
		t.Fatal(err)
	}
	old := runNudgeEngagement
	t.Cleanup(func() { runNudgeEngagement = old })
	for _, tc := range []struct {
		name            string
		refused, failed bool
		want            int
	}{
		{"refused", true, true, exitRefused},
		{"provider-failed", false, true, exitProviderFailed},
		{"completed", false, false, exitOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runNudgeEngagement = func(context.Context, string, string, engage.NudgeOptions) (*engage.AskResult, error) {
				return &engage.AskResult{EngagementID: "eng_fixture", Refused: tc.refused, Failed: tc.failed, Envelope: &envelope.Envelope{}}, nil
			}
			out, errout := withFakeStdio(t, t.TempDir(), "")
			if got := runNudge([]string{"eng_fixture", "follow up"}, out, errout); got != tc.want {
				t.Fatalf("exit=%d want=%d stderr=%s", got, tc.want, readFile(t, errout.Name()))
			}
		})
	}
}

func TestHireExitDistinguishesRefusedVoicesFromFailures(t *testing.T) {
	ok := &engage.HireVoice{}
	refused := &engage.HireVoice{Refused: true, Failed: true}
	failed := &engage.HireVoice{Failed: true}
	for _, tc := range []struct {
		name   string
		voices []*engage.HireVoice
		want   int
	}{
		{"success", []*engage.HireVoice{ok}, exitOK},
		{"all-refused", []*engage.HireVoice{refused, refused}, exitRefused},
		{"success-and-refusal", []*engage.HireVoice{ok, refused}, exitRefused},
		{"refusal-and-failure", []*engage.HireVoice{refused, failed}, exitProviderFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := hireExitCode(tc.voices); got != tc.want {
				t.Fatalf("exit=%d want=%d", got, tc.want)
			}
		})
	}
}
