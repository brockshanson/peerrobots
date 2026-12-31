package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/ledger"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/status"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

func ledgerCLIEnvelope(t *testing.T, root, id, seat string, usage envelope.Usage, beadID string) {
	t.Helper()
	model := "test-price"
	source := "fixture-wire"
	ref, err := blob.Write(filepath.Join(root, "blobs"), []byte("fixture response"))
	if err != nil {
		t.Fatal(err)
	}
	env := &envelope.Envelope{EnvelopeVersion: envelope.Version, EngagementID: id, Turn: 1, Seat: seat, DriverTier: "process", Status: envelope.StatusSuccess, Continuation: envelope.NoneContinuation(), Model: envelope.Model{Requested: model, Observed: &model, Verification: envelope.Observed, Source: &source}, Usage: usage, Response: &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes}, StartedAt: "2026-10-13T00:00:00Z", EndedAt: "2026-10-13T00:01:00Z"}
	if _, _, err := envelope.Store(filepath.Join(root, "envelopes"), env); err != nil {
		t.Fatal(err)
	}
	row := statusTestRow(id, registry.StateIdle)
	row.BeadID = &beadID
	if err := registry.Create(filepath.Join(root, "registry"), row); err != nil {
		t.Fatal(err)
	}
}
func ledgerJSONFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	pricebook := `{"codex":{"test-price":{"multiplier":1.25,"cache_read_weight":0,"cache_write_weight":0,"input_includes_cache":false,"output_includes_thinking":true,"aliases":[]}}}`
	if err := os.WriteFile(filepath.Join(root, "pricebook.json"), []byte(pricebook), 0600); err != nil {
		t.Fatal(err)
	}
	usage := reportedUsage(17, 9)
	r, w, thinking := int64(5), int64(7), int64(3)
	usage.CacheRead = &r
	usage.CacheWrite = &w
	usage.Thinking = &thinking
	ledgerCLIEnvelope(t, root, "eng_measured", "codex", usage, "PeerRobots-target")
	ledgerCLIEnvelope(t, root, "eng_unmeasured", "codex", envelope.UnreportedUsage(), "PeerRobots-target")
	ledgerCLIEnvelope(t, root, "eng_gemini", "gemini", envelope.CaptureFailedUsage(), "PeerRobots-other")
	nano := int64(35310000)
	premium := 1.0
	copilotUsage := envelope.UnreportedUsage()
	copilotUsage.Billing = envelope.Billing{Mode: envelope.BillingCredits, Evidence: envelope.EvidenceUsageReport, Observed: "fixture"}
	copilotUsage.ProviderBilled = &envelope.ProviderBilled{Unit: envelope.BilledUnitAICredit, NanoAmount: nano, Status: envelope.BilledStatusComplete, PremiumRequestCost: &premium}
	ledgerCLIEnvelope(t, root, "eng_copilot", "copilot", copilotUsage, "PeerRobots-target")
	ledgerCLIEnvelope(t, root, "eng_unknown", "unknown-seat", envelope.UnreportedUsage(), "PeerRobots-other")
	return root
}
func ledgerJSONRun(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	out, errout := withFakeStdio(t, t.TempDir(), "")
	code := runLedger(args, out, errout)
	return code, readFile(t, out.Name()), readFile(t, errout.Name())
}
func TestLedgerJSONRowsKeepDenominatorsAndSkipMeter(t *testing.T) {
	root := ledgerJSONFixture(t)
	old := readLedgerMeter
	t.Cleanup(func() { readLedgerMeter = old })
	meterCalls := 0
	readLedgerMeter = func(context.Context) (ledger.Meter, error) { meterCalls++; return nil, errors.New("offline fixture") }
	for _, query := range []string{"seats", "bead"} {
		t.Run(query, func(t *testing.T) {
			args := []string{query, "--dir", root, "--json"}
			if query == "bead" {
				args = append(args, "PeerRobots-target")
			}
			code, out, stderr := ledgerJSONRun(t, args...)
			if code != exitOK {
				t.Fatalf("exit=%d stderr=%s", code, stderr)
			}
			var rows []ledger.Summary
			if err := json.Unmarshal([]byte(out), &rows); err != nil {
				t.Fatal(err)
			}
			if len(rows) != 4 {
				t.Fatalf("rows=%+v", rows)
			}
			for _, row := range rows {
				if row.Flags == nil {
					t.Fatalf("null flags on %s", row.Pool)
				}
			}
			codex := rows[0]
			if codex.Pool != "codex" || codex.Engagements != 2 || codex.Turns != 2 || codex.MeasuredTurns != 1 || codex.UnmeasuredTurns != 1 {
				t.Fatalf("denominators changed: %+v", codex)
			}
			if codex.InputOutput.Value != 26 || codex.InputOutput.Measured != 1 || codex.InputOutput.Unmeasured != 1 || codex.Weighted.Value != 26 || codex.BurnUnits.Value != 32.5 || codex.BurnUnits.Measured != 1 || codex.BurnUnits.Unmeasured != 1 {
				t.Fatalf("quantity floor lost: %+v", codex)
			}
			if query == "seats" {
				gemini := rows[1]
				if gemini.Turns != 1 || gemini.MeasuredTurns != 0 || gemini.UnmeasuredTurns != 1 || gemini.InputOutput.Value != 0 || gemini.InputOutput.Measured != 0 || gemini.InputOutput.Unmeasured != 1 || !gemini.BurnUnitsNA {
					t.Fatalf("unknown flattened: %+v", gemini)
				}
			} else {
				if rows[1].Turns != 0 {
					t.Fatalf("unrelated bead included: %+v", rows[1])
				}
			}
			copilot := rows[3]
			if copilot.Pool != "copilot" || copilot.Engagements != 1 || copilot.Turns != 1 || copilot.MeasuredTurns != 1 || copilot.UnmeasuredTurns != 0 || !copilot.BurnUnitsNA || copilot.AICreditsNano.Value != 35310000 || copilot.PremiumRequestCost.Value != 1 {
				t.Fatalf("copilot billed JSON row = %+v", copilot)
			}
			if meterCalls != 0 {
				t.Fatalf("JSON invoked meter %d", meterCalls)
			}
			if dir := os.Getenv("PEER_TEST_LEDGER_JSON_DUMP_DIR"); dir != "" {
				if err := os.WriteFile(filepath.Join(dir, query+".json"), []byte(out), 0600); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
	code, _, _ := ledgerJSONRun(t, "seats", "--dir", root)
	if code != exitOK || meterCalls != 1 {
		t.Fatalf("legacy meter behavior changed: exit=%d calls=%d", code, meterCalls)
	}
}
func TestLedgerJSONMissingRootEmptyWithoutMutation(t *testing.T) {
	old := readLedgerMeter
	t.Cleanup(func() { readLedgerMeter = old })
	readLedgerMeter = func(context.Context) (ledger.Meter, error) {
		t.Fatal("empty JSON query invoked live meter")
		return nil, nil
	}
	root := filepath.Join(t.TempDir(), "absent")
	for _, args := range [][]string{{"seats", "--dir", root, "--json"}, {"bead", "PeerRobots-empty", "--dir", root, "--json"}} {
		code, out, stderr := ledgerJSONRun(t, args...)
		if code != exitOK || out != "[]\n" {
			t.Fatalf("exit=%d out=%q stderr=%s", code, out, stderr)
		}
		if _, err := os.Stat(root); !os.IsNotExist(err) {
			t.Fatalf("query created root: %v", err)
		}
		if dir := os.Getenv("PEER_TEST_LEDGER_JSON_DUMP_DIR"); dir != "" {
			os.WriteFile(filepath.Join(dir, "empty-"+args[0]+".json"), []byte(out), 0600)
		}
	}
}
func TestLedgerJSONReadFailuresStayErrors(t *testing.T) {
	old := readLedgerMeter
	t.Cleanup(func() { readLedgerMeter = old })
	readLedgerMeter = func(context.Context) (ledger.Meter, error) {
		t.Fatal("failed historical query invoked live meter")
		return nil, nil
	}
	for _, kind := range []string{"corrupt", "malformed", "pricebook", "unreadable", "missing-nested", "root-file"} {
		t.Run(kind, func(t *testing.T) {
			root := ledgerJSONFixture(t)
			path := filepath.Join(root, "envelopes", "eng_measured", "1.json")
			switch kind {
			case "root-file":
				os.RemoveAll(filepath.Join(root, "envelopes"))
				if err := os.WriteFile(filepath.Join(root, "envelopes"), []byte("not a directory"), 0600); err != nil {
					t.Fatal(err)
				}
			case "corrupt":
				os.WriteFile(path, []byte("{"), 0600)
			case "malformed":
				os.WriteFile(path, []byte("{}"), 0600)
			case "pricebook":
				os.WriteFile(filepath.Join(root, "pricebook.json"), []byte("{"), 0600)
			case "unreadable":
				if runtime.GOOS == "windows" {
					t.Skip("Windows does not apply Unix permission-bit read denial; its ACL is host policy")
				}
				if err := os.Chmod(path, 0000); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { os.Chmod(path, 0600) })
			case "missing-nested":
				os.Remove(path)
				requirePeerSymlink(t, filepath.Join(root, "gone"), path)
			}
			code, out, stderr := ledgerJSONRun(t, "seats", "--dir", root, "--json")
			if code != exitTransactionError || out != "" || stderr == "" {
				t.Fatalf("read failure hidden: exit=%d out=%q stderr=%s", code, out, stderr)
			}
		})
	}
}
func TestWaitJSONUsesOneCanonicalReportAndPreservesOutcomes(t *testing.T) {
	for _, kind := range []string{"idle", "error", "retired", "abandoned", "timeout"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			registryRoot := filepath.Join(root, "registry")
			state := registry.StateIdle
			switch kind {
			case "error":
				state = registry.StateError
			case "retired":
				state = registry.StateRetired
			case "abandoned", "timeout":
				state = registry.StateInvoking
			}
			row := statusTestRow("eng_wait_json", state)
			if err := registry.Create(registryRoot, row); err != nil {
				t.Fatal(err)
			}
			now := time.Date(2026, 10, 13, 12, 0, 0, 0, time.UTC)
			if kind == "abandoned" {
				lease := supervisor.Lease{LeaseSchemaVersion: supervisor.LeaseSchemaVersion, EngagementID: row.EngagementID, Pid: 123456, Host: "fixture", ClockSource: "local", RenewedAt: now.Add(-time.Minute).Format(time.RFC3339), LeaseExpiresAt: now.Add(-time.Second).Format(time.RFC3339), LeaseTTLSeconds: 10}
				data, _ := json.Marshal(lease)
				if err := os.WriteFile(filepath.Join(registryRoot, row.EngagementID+".lease.json"), data, 0600); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
			t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(root, "events"))
			oldQuery, oldProbe := queryWaitStatus, queryWaitReadiness
			t.Cleanup(func() { queryWaitStatus, queryWaitReadiness = oldQuery, oldProbe })
			var last *status.Report
			queries, reports := 0, 0
			queryWaitReadiness = func(opts status.Options) (status.Snapshot, error) {
				queries++
				opts.Now = func() time.Time { return now }
				opts.Host = "fixture"
				opts.Probe = func(int) bool { return false }
				return oldProbe(opts)
			}
			queryWaitStatus = func(opts status.Options) (*status.Report, error) {
				opts.Now = func() time.Time { return now }
				opts.Host = "fixture"
				opts.Probe = func(int) bool { return false }
				report, err := status.Query(opts)
				last = report
				reports++
				return report, err
			}
			out, errout := withFakeStdio(t, t.TempDir(), "")
			args := []string{row.EngagementID, "--json", "--timeout=1ms"}
			if kind == "timeout" {
				args[2] = "--timeout=" + (3 * waitPollInterval).String()
			}
			code := runWait(args, out, errout)
			want := exitOK
			if kind == "timeout" {
				want = exitWaitTimeout
			}
			if code != want {
				t.Fatalf("exit=%d want=%d stderr=%s", code, want, readFile(t, errout.Name()))
			}
			if reports != 1 {
				t.Fatalf("wait built %d full reports, want one", reports)
			}
			actual := readFile(t, out.Name())
			oneAskJSONObject(t, actual)
			ended := "terminal"
			if kind == "timeout" {
				ended = "deadline"
			}
			if last.Wait == nil || last.Wait.Ended != ended || last.Wait.WaitedMS < 0 {
				t.Fatalf("wait outcome = %+v, want %s and elapsed time", last.Wait, ended)
			}
			if !strings.Contains(actual, `"wait"`) {
				t.Fatalf("missing wait in %s", actual)
			}
			canonical, err := status.FormatJSON(last)
			if err != nil {
				t.Fatal(err)
			}
			if actual != canonical+"\n" {
				t.Fatalf("wait diverges from canonical status: %q / %q", actual, canonical)
			}
			if kind != "timeout" && last.Snapshots[0].LeaseState != supervisor.LeaseState(kind) {
				t.Fatalf("terminal fixture=%s actual=%s", kind, last.Snapshots[0].LeaseState)
			}
			if kind == "timeout" {
				if queries < 2 || !strings.Contains(readFile(t, errout.Name()), "still running after") {
					t.Fatalf("timeout control not exercised")
				}
				still, err := registry.Load(registryRoot, row.EngagementID)
				if err != nil || still.State != registry.StateInvoking {
					t.Fatalf("observation cancelled provider: %+v %v", still, err)
				}
			}
		})
	}
}
func TestWaitJSONUsageAndUnknownErrors(t *testing.T) {
	for _, args := range [][]string{{"--json"}, {"eng_missing", "--json"}, {"eng_missing", "--json", "--timeout=0s"}} {
		t.Setenv("PEER_REGISTRY_ROOT", t.TempDir())
		out, errout := withFakeStdio(t, t.TempDir(), "")
		code := runWait(args, out, errout)
		want := exitUsage
		if len(args) == 2 {
			want = exitTransactionError
		}
		if code != want || readFile(t, errout.Name()) == "" {
			t.Fatalf("exit=%d stdout=%q stderr=%s", code, readFile(t, out.Name()), readFile(t, errout.Name()))
		}
		if want == exitTransactionError {
			var problem askCLIError
			if err := json.Unmarshal([]byte(readFile(t, out.Name())), &problem); err != nil || problem.Kind != "cli_error" || problem.Error.Message != "no engagement eng_missing (peer status lists them)" {
				t.Fatalf("unknown-ID JSON=%s err=%v", readFile(t, out.Name()), err)
			}
		} else if readFile(t, out.Name()) != "" {
			t.Fatal("usage error emitted a partial response")
		}
	}
}

func TestLedgerJSONSeparatedValuesCannotCrossFormatOption(t *testing.T) {
	root := t.TempDir()
	old := readLedgerMeter
	t.Cleanup(func() { readLedgerMeter = old })
	calls := 0
	readLedgerMeter = func(context.Context) (ledger.Meter, error) { calls++; return nil, errors.New("offline meter") }
	bad := [][]string{
		{"seats", "--since", "--json", "24h", "--dir", root},
		{"seats", "--dir", "--json", root},
		{"seats", "--json", "--since", "--json", "24h", "--dir", root},
		{"bead", "PeerRobots-example", "--dir", "--json", root},
		{"seats", "--since", "", "--json", "24h", "--dir", root},
		{"seats", "--dir", "--json", "--dir", root},
	}
	for _, args := range bad {
		code, out, stderr := ledgerJSONRun(t, args...)
		if code != exitUsage || out != "" || !strings.Contains(stderr, "requires a nonempty immediate value") {
			t.Fatalf("tokens rebound: args=%q exit=%d stdout=%q stderr=%s", args, code, out, stderr)
		}
	}
	if calls != 0 {
		t.Fatalf("malformed query invoked meter %d", calls)
	}
	// If malformed tokens reached the history reader, this invalid pricebook
	// would change the failure from usage (2) to query (5).
	if err := os.WriteFile(filepath.Join(root, "pricebook.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	code, out, stderr := ledgerJSONRun(t, "seats", "--since", "--json", "24h", "--dir", root)
	if code != exitUsage || out != "" {
		t.Fatalf("malformed request reached query: exit=%d out=%q stderr=%s", code, out, stderr)
	}
	if err := os.Remove(filepath.Join(root, "pricebook.json")); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"seats", "--since", "24h", "--json", "--dir", root},
		{"seats", "--json", "--dir", root, "--since=24h"},
		{"seats", "--dir=" + root, "--json"},
	} {
		code, out, stderr := ledgerJSONRun(t, args...)
		if code != exitOK || out != "[]\n" {
			t.Fatalf("valid control refused: args=%q exit=%d out=%q stderr=%s", args, code, out, stderr)
		}
	}
	t.Chdir(root)
	code, out, stderr = ledgerJSONRun(t, "seats", "--dir=--json")
	if code != exitOK || out == "[]\n" || !strings.Contains(out, "agent") {
		t.Fatalf("equals value became a flag: exit=%d out=%q stderr=%s", code, out, stderr)
	}
	if calls != 1 {
		t.Fatalf("legacy control did not exercise meter seam: calls=%d", calls)
	}
}
