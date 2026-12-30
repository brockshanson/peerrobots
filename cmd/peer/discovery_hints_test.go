package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestOldFailureFooterThresholdAndEligibility(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	oldClock := statusFooterNow
	statusFooterNow = func() time.Time { return now }
	t.Cleanup(func() { statusFooterNow = oldClock })
	stamp := func(age time.Duration) *string { s := now.Add(-age).Format(time.RFC3339Nano); return &s }
	invalid := "invalid"
	acked := now.Add(-time.Hour).Format(time.RFC3339)
	for _, tc := range []struct {
		name                string
		state               registry.State
		finished, harvested *string
		want                bool
	}{
		{"exact-24h", registry.StateError, stamp(24 * time.Hour), nil, true},
		{"before-24h", registry.StateError, stamp(24*time.Hour - time.Nanosecond), nil, false},
		{"old-failure", registry.StateError, stamp(25 * time.Hour), nil, true},
		{"recent-failure-old-dispatch", registry.StateError, stamp(time.Hour), nil, false},
		{"missing-date", registry.StateError, nil, nil, false},
		{"invalid-date", registry.StateError, &invalid, nil, false},
		{"future-date", registry.StateError, stamp(-time.Hour), nil, false},
		{"acked", registry.StateError, stamp(25 * time.Hour), &acked, false},
		{"stranded-hire", registry.StateInvoking, stamp(25 * time.Hour), nil, false},
		{"successful-terminal", registry.StateIdle, stamp(25 * time.Hour), nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("PEER_REGISTRY_ROOT", root)
			t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(root, "absent-log"))
			row := statusTestRow("eng_footer", tc.state)
			row.CreatedAt = now.Add(-30 * 24 * time.Hour).Format(time.RFC3339)
			row.LastTurnAt = tc.finished
			row.HarvestedAt = tc.harvested
			if tc.name == "stranded-hire" {
				row.Verb = "hire"
			}
			if err := registry.Create(root, row); err != nil {
				t.Fatal(err)
			}
			storeFooterEvidence(t, root, row, envelope.StatusError)
			out, errout := withFakeStdio(t, t.TempDir(), "")
			if code := run([]string{"status", "--all"}, out, errout); code != 0 {
				t.Fatalf("exit=%d stderr=%s", code, readFile(t, errout.Name()))
			}
			text := readFile(t, out.Name())
			if !strings.Contains(text, row.EngagementID) {
				t.Fatalf("row positive control missing: %s", text)
			}
			want := "1 failure older than a day  peer ack <id> --turn=<n>\n"
			if tc.want {
				if strings.Count(text, want) != 1 || !strings.HasSuffix(text, want) {
					t.Fatalf("missing/duplicated footer: %s", text)
				}
			} else if strings.Contains(text, "older than a day") {
				t.Fatalf("ineligible row got footer: %s", text)
			}
		})
	}
}

func TestOldFailureFooterOnlyHumanListingAndClearsAfterAck(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	oldClock := statusFooterNow
	statusFooterNow = func() time.Time { return now }
	t.Cleanup(func() { statusFooterNow = oldClock })
	root := t.TempDir()
	t.Setenv("PEER_REGISTRY_ROOT", root)
	t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(root, "absent-log"))
	for _, id := range []string{"eng_old_a", "eng_old_b"} {
		row := statusTestRow(id, registry.StateError)
		s := now.Add(-25 * time.Hour).Format(time.RFC3339)
		row.LastTurnAt = &s
		if err := registry.Create(root, row); err != nil {
			t.Fatal(err)
		}
		storeFooterEvidence(t, root, row, envelope.StatusError)
	}
	if err := registry.Create(root, statusTestRow("eng_unrelated", registry.StateIdle)); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"status"}, {"status", "--all"}, {"status", "--json"}, {"status", "eng_old_a"}, {"status", "--reconcile-line"}, {"status", "--session-hook"}} {
		out, errout := withFakeStdio(t, t.TempDir(), "")
		if code := run(args, out, errout); code != 0 {
			t.Fatalf("%v exit=%d stderr=%s", args, code, readFile(t, errout.Name()))
		}
		text := readFile(t, out.Name())
		listing := len(args) == 1 || (len(args) == 2 && args[1] == "--all")
		if strings.Contains(text, "peer ack --all") {
			t.Fatalf("a reminder about two failures would acknowledge unrelated runs: %s", text)
		}
		if listing {
			if !strings.Contains(text, "2 failures older than a day  peer ack <id> --turn=<n>") {
				t.Fatalf("listing missing count: %s", text)
			}
		} else if strings.Contains(text, "older than a day") {
			t.Fatalf("footer polluted %v: %s", args, text)
		}
		if len(args) == 2 && args[1] == "--json" {
			var data any
			if err := json.Unmarshal([]byte(text), &data); err != nil {
				t.Fatalf("JSON polluted: %v", err)
			}
		}
	}
	out, errout := withFakeStdio(t, t.TempDir(), "")
	if code := run([]string{"ack", "eng_old_a", "eng_old_b"}, out, errout); code != 0 {
		t.Fatalf("prescribed ack exit=%d stderr=%s", code, readFile(t, errout.Name()))
	}
	untouched, err := registry.Load(root, "eng_unrelated")
	if err != nil || untouched.HarvestedAt != nil {
		t.Fatalf("unrelated run changed: %+v, %v", untouched, err)
	}
	out, errout = withFakeStdio(t, t.TempDir(), "")
	if code := run([]string{"status"}, out, errout); code != 0 || strings.Contains(readFile(t, out.Name()), "older than a day") {
		t.Fatalf("ack did not clear hint: exit=%d stdout=%s", code, readFile(t, out.Name()))
	}
}

func TestAskSuccessFollowupExactlyOnceAndStdoutUnchanged(t *testing.T) {
	for _, machine := range []bool{false, true} {
		t.Run(map[bool]string{false: "human", true: "json"}[machine], func(t *testing.T) {
			_, out, errout, _ := askJSONHarness(t, "success")
			args := []string{"ask", "codex", "brief"}
			if machine {
				args = append(args, "--json")
			}
			if code := run(args, out, errout); code != 0 {
				t.Fatalf("exit=%d stderr=%s", code, readFile(t, errout.Name()))
			}
			entries, err := os.ReadDir(os.Getenv("PEER_REGISTRY_ROOT"))
			if err != nil {
				t.Fatal(err)
			}
			id := ""
			for _, entry := range entries {
				if strings.HasSuffix(entry.Name(), ".json") {
					if id != "" {
						t.Fatal("multiple fixture engagements")
					}
					id = strings.TrimSuffix(entry.Name(), ".json")
				}
			}
			if id == "" {
				t.Fatal("successful engagement positive control missing")
			}
			row, err := registry.Load(os.Getenv("PEER_REGISTRY_ROOT"), id)
			if err != nil || !strings.HasPrefix(row.DelegationID, "dlg_") {
				t.Fatalf("fixture row has no delegation id: %+v err=%v", row, err)
			}
			hint := "peer ask: read again: peer result " + row.DelegationID + "\npeer ask: when done: peer ack " + row.DelegationID + " --turn=1\n"
			if text := readFile(t, errout.Name()); strings.Count(text, hint) != 1 || strings.Count(text, "read again: peer result") != 1 || !strings.HasSuffix(text, hint) {
				t.Fatalf("missing or duplicated followup: %s", text)
			}
			body := readFile(t, out.Name())
			if machine {
				var result resultJSONOutput
				if err := json.Unmarshal([]byte(body), &result); err != nil || result.ResponseText == nil || *result.ResponseText != "answer:brief" {
					t.Fatalf("JSON answer changed: %s err=%v", body, err)
				}
			} else if body != "answer:brief\n" {
				t.Fatalf("human answer changed: %q", body)
			}
		})
	}
	for _, mode := range []string{"provider-failure", "provider-refusal", "fence-refusal"} {
		t.Run(mode, func(t *testing.T) {
			_, out, errout, _ := askJSONHarness(t, mode)
			if code := run([]string{"ask", "codex", "brief"}, out, errout); code == 0 {
				t.Fatal("failure fixture succeeded")
			}
			if strings.Contains(readFile(t, errout.Name()), "read again: peer result") {
				t.Fatalf("failure got success hint: %s", readFile(t, errout.Name()))
			}
		})
	}
}

func TestSeatsHelpEndsWithTheWhyCommand(t *testing.T) {
	installOfflineNestForHelp(t)
	out, errout := withFakeStdio(t, t.TempDir(), "")
	if code := run([]string{"help", "seats"}, out, errout); code != 0 {
		t.Fatalf("exit=%d", code)
	}
	if body := readFile(t, out.Name()); !strings.HasSuffix(body, "peer help seats --why\n") {
		t.Fatalf("seats help does not end with the --why command:\n%s", body)
	}
}

func TestOldFailureFooterUsesFreshestKnownObservation(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	oldClock := statusFooterNow
	statusFooterNow = func() time.Time { return now }
	t.Cleanup(func() { statusFooterNow = oldClock })
	for _, tc := range []struct {
		name, observed string
		want           bool
	}{
		{"recent-terminalization", now.Add(-time.Hour).Format(time.RFC3339), false},
		{"old-observation", now.Add(-24 * time.Hour).Format(time.RFC3339), true},
		{"invalid-observation", "unparseable-date", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			regRoot := filepath.Join(root, "registry")
			t.Setenv("PEER_REGISTRY_ROOT", regRoot)
			t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(root, "events"))
			row := statusTestRow("eng_terminalized", registry.StateError)
			oldTurn := now.Add(-25 * time.Hour).Format(time.RFC3339)
			row.LastTurnAt = &oldTurn
			if err := registry.Create(regRoot, row); err != nil {
				t.Fatal(err)
			}
			storeFooterEvidence(t, regRoot, row, envelope.StatusError)
			out, errout := withFakeStdio(t, t.TempDir(), "")
			if code := run([]string{"status"}, out, errout); code != 0 || !strings.Contains(readFile(t, out.Name()), "older than a day") {
				t.Fatalf("old-row control exit=%d body=%s", code, readFile(t, out.Name()))
			}
			writeRawLog(t, root, rawLine(row.EngagementID, "engagement_failed", tc.observed, "terminalized"))
			out, errout = withFakeStdio(t, t.TempDir(), "")
			if code := run([]string{"status", "--json"}, out, errout); code != 0 {
				t.Fatalf("observation control exit=%d", code)
			}
			var document struct {
				Rows []struct {
					LastEventAt string `json:"last_event_at"`
				} `json:"rows"`
			}
			if err := json.Unmarshal([]byte(readFile(t, out.Name())), &document); err != nil || len(document.Rows) != 1 || document.Rows[0].LastEventAt == "" {
				t.Fatalf("event observation was not read: %s err=%v", readFile(t, out.Name()), err)
			}
			out, errout = withFakeStdio(t, t.TempDir(), "")
			if code := run([]string{"status"}, out, errout); code != 0 {
				t.Fatalf("exit=%d", code)
			}
			if got := strings.Contains(readFile(t, out.Name()), "older than a day"); got != tc.want {
				t.Fatalf("hint=%v want=%v body=%s", got, tc.want, readFile(t, out.Name()))
			}
		})
	}
}

func storeFooterEvidence(t *testing.T, registryRoot string, row *registry.Row, capturedStatus envelope.Status) {
	t.Helper()
	root := filepath.Join(registryRoot, "footer-envelopes")
	t.Setenv("PEER_ENVELOPE_ROOT", root)
	captured := &envelope.Envelope{EnvelopeVersion: envelope.Version, EngagementID: row.EngagementID, Turn: 1, Seat: "codex", DriverTier: "cli", Status: capturedStatus, Continuation: envelope.NoneContinuation(), Model: envelope.UnverifiedModel("fixture"), Usage: envelope.UnreportedUsage(), Fence: fence.Profile{}, FenceBasis: fence.BasisApplied, StartedAt: row.CreatedAt, EndedAt: row.CreatedAt}
	if capturedStatus != envelope.StatusSuccess {
		captured.Error = &envelope.Error{Code: "fixture_failure", Message: "captured failure"}
	} else {
		ref, err := blob.Write(filepath.Join(root, "blobs"), []byte("prior success"))
		if err != nil {
			t.Fatal(err)
		}
		captured.Response = &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes}
	}
	if _, _, err := envelope.Store(root, captured); err != nil {
		t.Fatal(err)
	}
}
func TestOldFailureFooterRequiresCapturedFailureEvidence(t *testing.T) {
	now := time.Date(2026, 10, 14, 12, 0, 0, 0, time.UTC)
	oldClock := statusFooterNow
	statusFooterNow = func() time.Time { return now }
	t.Cleanup(func() { statusFooterNow = oldClock })
	for _, shape := range []string{"old-success-then-terminalized", "old-captured-success-event", "missing-envelope"} {
		t.Run(shape, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("PEER_REGISTRY_ROOT", root)
			t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(root, "events"))
			row := statusTestRow("eng_recovery", registry.StateError)
			old := now.Add(-25 * time.Hour).Format(time.RFC3339)
			row.LastTurnAt = &old
			if err := registry.Create(root, row); err != nil {
				t.Fatal(err)
			}
			storeFooterEvidence(t, root, row, envelope.StatusError)
			runStatusText := func() string {
				out, errout := withFakeStdio(t, t.TempDir(), "")
				if code := run([]string{"status"}, out, errout); code != 0 {
					t.Fatalf("exit=%d", code)
				}
				return readFile(t, out.Name())
			}
			if text := runStatusText(); !strings.Contains(text, "older than a day") {
				t.Fatalf("captured failure control missing: %s", text)
			}
			switch shape {
			case "old-success-then-terminalized":
				storeFooterEvidence(t, root, row, envelope.StatusSuccess)
			case "old-captured-success-event":
				writeRawLog(t, root, rawLine(row.EngagementID, "engagement_captured", old, "old success"))
			case "missing-envelope":
				if err := os.Remove(filepath.Join(os.Getenv("PEER_ENVELOPE_ROOT"), row.EngagementID, "1.json")); err != nil {
					t.Fatal(err)
				}
			}
			if text := runStatusText(); strings.Contains(text, "older than a day") {
				t.Fatalf("unproven failure age got hint: %s", text)
			}
		})
	}
}
