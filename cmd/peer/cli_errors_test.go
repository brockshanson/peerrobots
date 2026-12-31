package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

func TestUnknownEngagementDiagnosticsAcrossVerbs(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PEER_REGISTRY_ROOT", filepath.Join(root, "registry"))
	t.Setenv("PEER_ENVELOPE_ROOT", filepath.Join(root, "envelopes"))
	t.Setenv("PEERROBOTS_LOG_DIR", writeRawLog(t, root, rawLine("eng_orphan", "start", "2026-10-14T00:00:00Z", "positive control")))
	t.Setenv("PEER_DEBUG", "")
	tests := []struct {
		verb string
		args []string
		json bool
	}{
		{"status", []string{"status", "eng_absent"}, true},
		{"result", []string{"result", "eng_absent"}, true},
		{"wait", []string{"wait", "eng_absent"}, true},
		{"watch", []string{"watch", "eng_absent"}, false},
		{"events", []string{"events", "eng_absent"}, true},
		{"ack", []string{"ack", "eng_absent"}, false},
		{"promote", []string{"promote", "eng_absent"}, false},
		{"nudge", []string{"nudge", "eng_absent", "message"}, false},
		{"hire finish", []string{"hire", "finish", "eng_absent"}, false},
		{"hire kill", []string{"hire", "kill", "eng_absent"}, false},
		{"hire harvest", []string{"hire", "harvest", "eng_absent"}, true},
		{"hire redispatch", []string{"hire", "redispatch", "eng_absent"}, true},
	}
	for _, tc := range tests {
		for _, machine := range []bool{false, true} {
			if machine && !tc.json {
				continue
			}
			t.Run(fmt.Sprintf("%s/json=%v", tc.verb, machine), func(t *testing.T) {
				args := append([]string{}, tc.args...)
				if machine {
					args = append(args, "--json")
				}
				out, errout := withFakeStdio(t, t.TempDir(), "")
				got := run(args, out, errout)
				message := "no engagement eng_absent (peer status lists them)"
				want := "peer " + tc.verb + ": " + message + "\n"
				if got != exitTransactionError || readFile(t, errout.Name()) != want {
					t.Fatalf("exit=%d stderr=%q want=%q", got, readFile(t, errout.Name()), want)
				}
				body := readFile(t, out.Name())
				if machine {
					var problem askCLIError
					if err := json.Unmarshal([]byte(body), &problem); err != nil || problem.Kind != "cli_error" || problem.Error.Message != message {
						t.Fatalf("JSON=%s err=%v", body, err)
					}
				} else if body != "" {
					t.Fatalf("failure wrote stdout=%q", body)
				}
			})
		}
	}
	out, errout := withFakeStdio(t, t.TempDir(), "")
	if code := run([]string{"events", "eng_orphan"}, out, errout); code != exitOK || !strings.Contains(readFile(t, out.Name()), "positive control") {
		t.Fatalf("orphan positive control exit=%d stderr=%s", code, readFile(t, errout.Name()))
	}
	t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(root, "absent-log"))
	out, errout = withFakeStdio(t, t.TempDir(), "")
	if code := run([]string{"events", "eng_absent"}, out, errout); code != 5 || readFile(t, errout.Name()) != "peer events: no engagement eng_absent (peer status lists them)\n" {
		t.Fatalf("missing-log precedence exit=%d stderr=%s", code, readFile(t, errout.Name()))
	}
}

func TestErrorPrefixAndAskJSONMessage(t *testing.T) {
	t.Setenv("PEER_DEBUG", "")
	for _, tc := range []struct {
		name, verb string
		args       []string
		want       string
	}{
		{"bad-net", "ask", []string{"ask", "codex", "brief", "--net", "bogus"}, "--net is not a flag"},
		{"unknown agent", "hire", []string{"hire", "nonesuch", "brief"}, "can't hire"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, errout := withFakeStdio(t, t.TempDir(), "")
			if code := run(tc.args, out, errout); code != 2 {
				t.Fatalf("exit=%d", code)
			}
			text := strings.Split(readFile(t, errout.Name()), "\n")[0]
			if !strings.HasPrefix(text, "peer "+tc.verb+": ") || strings.Contains(strings.TrimPrefix(text, "peer "+tc.verb+": "), "peer "+tc.verb+":") || strings.Contains(text, "peer:") || !strings.Contains(text, tc.want) {
				t.Fatalf("bad diagnostic %q", text)
			}
			if tc.verb == "ask" {
				args := append(append([]string{}, tc.args...), "--json")
				out, errout = withFakeStdio(t, t.TempDir(), "")
				if code := run(args, out, errout); code != 2 {
					t.Fatalf("JSON exit=%d", code)
				}
				var problem askCLIError
				if err := json.Unmarshal([]byte(readFile(t, out.Name())), &problem); err != nil {
					t.Fatal(err)
				}
				if want := strings.TrimPrefix(strings.Split(readFile(t, errout.Name()), "\n")[0], "peer ask: "); problem.Error.Message != want {
					t.Fatalf("JSON message=%q stderr message=%q", problem.Error.Message, want)
				}
			}
		})
	}
}

func TestMissingResultFilesAreNotUnknownEngagement(t *testing.T) {
	for _, shape := range []string{"envelope", "blob"} {
		t.Run(shape, func(t *testing.T) {
			reg, envRoot, _ := resultFixture(t, "eng_known", registry.StateIdle, fixtureTurn{1, envelope.StatusSuccess, "positive control", ""})
			t.Setenv("PEER_REGISTRY_ROOT", reg)
			t.Setenv("PEER_ENVELOPE_ROOT", envRoot)
			if code, body, stderr := resultRun(t, "eng_known"); code != 0 || !strings.Contains(body, "positive control") {
				t.Fatalf("positive control exit=%d body=%s stderr=%s", code, body, stderr)
			}
			envPath := filepath.Join(envRoot, "eng_known", "1.json")
			if shape == "envelope" {
				if err := os.Remove(envPath); err != nil {
					t.Fatal(err)
				}
			} else {
				data, err := os.ReadFile(envPath)
				if err != nil {
					t.Fatal(err)
				}
				var env envelope.Envelope
				if err := json.Unmarshal(data, &env); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(env.Response.BlobPath); err != nil {
					t.Fatal(err)
				}
			}
			for _, debug := range []string{"", "1"} {
				t.Setenv("PEER_DEBUG", debug)
				code, _, stderr := resultRun(t, "eng_known")
				if code != 5 || strings.Contains(stderr, "no engagement") {
					t.Fatalf("missing %s mislabeled: exit=%d stderr=%s", shape, code, stderr)
				}
				// Result headers intentionally contain stored metadata paths. Check
				// the failing diagnostic line, not that successful metadata receipt.
				var diagnostic string
				for _, line := range strings.Split(stderr, "\n") {
					if strings.HasPrefix(line, "peer result:") {
						diagnostic = line
					}
				}
				if diagnostic == "" {
					t.Fatalf("no public error diagnostic: %s", stderr)
				}
				if debug == "" && (strings.Contains(diagnostic, "open ") || strings.Contains(diagnostic, "registry:") || strings.Contains(diagnostic, "no such file")) {
					t.Fatalf("raw cause leaked: %s", diagnostic)
				}
				if debug == "1" && !strings.Contains(diagnostic, "no such file") && !strings.Contains(diagnostic, "looked in") && !strings.Contains(diagnostic, "canonical path") {
					t.Fatalf("debug omitted cause: %s", diagnostic)
				}
			}
		})
	}
}

func TestPublicErrorFormattingKeepsContextAndDebugBoundary(t *testing.T) {
	cause := fmt.Errorf("registry: read: %w", errors.New("private chain"))
	for _, err := range []error{cause, errors.Join(errors.New("registry: private"), errors.New("OS private"))} {
		t.Setenv("PEER_DEBUG", "")
		if got := cliErrorMessage("cannot read engagement", err); got != "cannot read engagement (set PEER_DEBUG=1 for details)" {
			t.Fatalf("public=%q", got)
		}
		t.Setenv("PEER_DEBUG", "1")
		if got := cliErrorMessage("cannot read engagement", err); !strings.Contains(got, err.Error()) {
			t.Fatalf("debug=%q", got)
		}
	}
	t.Setenv("PEER_DEBUG", "")
	for _, message := range []string{`C:\work\brief.txt: input unavailable`, "user: preserve this punctuation"} {
		if got := cliErrorMessage("", errors.New(message)); got != message {
			t.Fatalf("arbitrary colon text rewritten: %q", got)
		}
	}
	if got := cliErrorMessage("", errors.New("promote: no continuation")); got != "no continuation" {
		t.Fatalf("domain namespace duplicated: %q", got)
	}
}

func TestNudgeDomainResolutionFailureKeepsRemedy(t *testing.T) {
	root := t.TempDir()
	id := "eng_obsolete"
	row := statusTestRow(id, registry.StateIdle)
	continuation := "prior-turn"
	row.Seat = "obsolete-seat"
	row.Continuation = &registry.ContinuationRef{Kind: "thread", ID: &continuation, Scope: envelope.ScopeAnySession}
	if err := registry.Create(root, row); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PEER_REGISTRY_ROOT", root)
	t.Setenv("PEER_DEBUG", "")
	out, errout := withFakeStdio(t, t.TempDir(), "")
	if code := run([]string{"nudge", id, "follow up"}, out, errout); code != 5 {
		t.Fatalf("exit=%d", code)
	}
	text := readFile(t, errout.Name())
	for _, want := range []string{"peer nudge:", "obsolete-seat", "supported:"} {
		if !strings.Contains(text, want) {
			t.Fatalf("lost resolution remedy %q: %s", want, text)
		}
	}
	if strings.Contains(text, "resolve agent") || strings.Contains(text, "peer:") {
		t.Fatalf("wrapper chain leaked: %s", text)
	}
}

func TestAckMixedIDsRetainsSuccessfulChanges(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PEER_REGISTRY_ROOT", root)
	t.Setenv("PEER_DEBUG", "")
	if err := registry.Create(root, statusTestRow("eng_known", registry.StateIdle)); err != nil {
		t.Fatal(err)
	}
	out, errout := withFakeStdio(t, t.TempDir(), "")
	if code := run([]string{"ack", "eng_absent", "eng_known"}, out, errout); code != 5 {
		t.Fatalf("exit=%d", code)
	}
	row, err := registry.Load(root, "eng_known")
	if err != nil || row.HarvestedAt == nil {
		t.Fatalf("known ID was not acknowledged: row=%+v err=%v", row, err)
	}
	if readFile(t, errout.Name()) != "peer ack: no engagement eng_absent (peer status lists them)\n" {
		t.Fatalf("stderr=%s", readFile(t, errout.Name()))
	}
}
func TestMissingWinnerNamesTheWinner(t *testing.T) {
	root := t.TempDir()
	t.Setenv("PEER_REGISTRY_ROOT", root)
	t.Setenv("PEER_DEBUG", "")
	winner := "eng_missing_winner"
	row := statusTestRow("eng_parent", registry.StateIdle)
	row.FenceBasis = "no_invocation"
	row.WinnerEngagementID = &winner
	if err := registry.Create(root, row); err != nil {
		t.Fatal(err)
	}
	out, errout := withFakeStdio(t, t.TempDir(), "")
	if code := run([]string{"result", "eng_parent", "--json"}, out, errout); code != 5 {
		t.Fatalf("exit=%d", code)
	}
	want := "no engagement eng_missing_winner (peer status lists them)"
	var problem askCLIError
	if err := json.Unmarshal([]byte(readFile(t, out.Name())), &problem); err != nil || problem.Error.Message != want {
		t.Fatalf("JSON=%s err=%v", readFile(t, out.Name()), err)
	}
	if !strings.Contains(readFile(t, errout.Name()), "peer result: "+want+"\n") {
		t.Fatalf("stderr=%s", readFile(t, errout.Name()))
	}
}

func TestHireLedgerFailureSaysWhatToDo(t *testing.T) {
	trustedProject(t, t.TempDir())
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	withGit := func(dir string) string { return dir + string(os.PathListSeparator) + filepath.Dir(git) }
	for _, tc := range []struct{ name, stderr, want string }{
		{"no database", "Error: no beads database found\nHint: /private/path", "hire transaction failed: this repository has no Beads database; run bd init here first"},
		{"other failure", "dial /private/path", "hire transaction failed: bd create failed (set PEER_DEBUG=1 for details)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			fakecli.Install(t, dir, "bd", fakecli.Config{Stderr: tc.stderr, ExitCode: 1})
			t.Setenv("PATH", withGit(dir))
			t.Setenv("PEER_DEBUG", "")
			_, err := (bead.CLIRunner{}).Create(context.Background(), "title", "brief", "", "tester")
			if got := cliErrorMessage("hire transaction failed", fmt.Errorf("engage: hire: create bead: %w", err)); got != tc.want {
				t.Fatalf("message = %q, want %q", got, tc.want)
			}
			t.Setenv("PEER_DEBUG", "1")
			if got := cliErrorMessage("hire transaction failed", err); !strings.Contains(got, "/private/path") {
				t.Fatalf("PEER_DEBUG hid the cause: %q", got)
			}
		})
	}
	t.Setenv("PATH", withGit(t.TempDir()))
	_, err = (bead.CLIRunner{}).Create(context.Background(), "title", "brief", "", "tester")
	if got := cliErrorMessage("hire transaction failed", err); !strings.Contains(got, "bd is not on PATH") {
		t.Fatalf("message = %q", got)
	}
}
