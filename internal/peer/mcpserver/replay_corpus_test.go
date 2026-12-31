package mcpserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultjson"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
	"github.com/peerrobots/peerrobots/internal/peer/status"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

var updateReplayCorpus = flag.Bool("update", false, "update checked-in replay corpus fixtures")

const replayCorpusVersion = "peer-replay.v1"

var replayClock = time.Date(2026, 12, 12, 16, 0, 0, 0, time.UTC)

type replayDocument struct {
	ReplayVersion string       `json:"replay_version"`
	Case          string       `json:"case"`
	Summary       string       `json:"summary"`
	Steps         []replayStep `json:"steps"`
}

type replayStep struct {
	Name                 string          `json:"name"`
	PermittedNextActions []string        `json:"permitted_next_actions"`
	Wire                 json.RawMessage `json:"wire"`
	Human                string          `json:"human"`
}

type replayStatusPayload struct {
	wire  []byte
	human string
}

func TestReplayCorpusRegeneratesByteIdentically(t *testing.T) {
	previousNow := resultjson.Now
	resultjson.Now = func() time.Time { return replayClock }
	t.Cleanup(func() { resultjson.Now = previousNow })

	for _, document := range replayDocuments(t) {
		t.Run(document.Case, func(t *testing.T) {
			data, err := json.MarshalIndent(document, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			data = append(data, '\n')
			assertReplayContinuationCalls(t, document.Case, data)
			path := filepath.Join(replayCorpusRoot(), document.Case, "payload.v1.json")
			if *updateReplayCorpus {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, data, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			stored, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read generated corpus %s: %v (run go test ./internal/peer/mcpserver/... -run TestReplayCorpusRegeneratesByteIdentically -update)", path, err)
			}
			if !bytes.Equal(stored, data) {
				t.Fatalf("replay corpus drifted: %s (run the named test with -update after reviewing the wire change)", path)
			}
			assertReplayContinuationCalls(t, document.Case, stored)
		})
	}
}

func replayCorpusRoot() string {
	return filepath.Join("..", "..", "..", "testdata", "replay")
}

func assertReplayContinuationCalls(t *testing.T, name string, raw []byte) {
	t.Helper()
	var document interface{}
	if err := json.Unmarshal(raw, &document); err != nil {
		t.Fatal(err)
	}
	srv := &Server{cfg: Config{Getenv: func(string) string { return "" }}}
	walkAdvertisedCalls(t, srv, "replay corpus "+name, document)
}

func replayDocuments(t *testing.T) []replayDocument {
	t.Helper()
	fast := replayResult(t, "eng_01hzy8v2q3r4s5t6v7w8x9y0za", "The short answer is ready.", 0, 26, nil)

	deadlineReport := &status.Report{
		Snapshots: []status.Snapshot{{
			EngagementID: "eng_01hzy8v2q3r4s5t6v7w8x9y0zb", Name: "ask-codex-deadline", Verb: "ask", Seat: "codex", DriverTier: "cli",
			State: registry.StateIdle, LeaseState: supervisor.StateInvoking, Disposition: status.DispositionActive,
			LeasePresent: true, LeasePID: 42, LeaseHost: "replay-host", LeaseRenewedAt: replayClock.Add(-time.Second).Format(time.RFC3339), LeaseExpiresAt: replayClock.Add(time.Minute).Format(time.RFC3339), LeaseRenewalCount: 4,
		}},
		EventLogMissing: false, StatusVersion: "v1:deadline-before-publication", Freshness: status.Freshness{CheckedAt: replayClock.Format(time.RFC3339), LeaseExpiresAt: replayClock.Add(time.Minute).Format(time.RFC3339), NextCheckAfterSeconds: 1},
	}
	deadline := replayStatus(t, deadlineReport, &resultjson.WaitOutcome{Ended: "deadline", WaitedMS: 1000})

	mixedPanel := replayMixedPanel(t)
	overviewPanel := replayMetadataOverview(t)
	missingLog := replayMissingLogWithRenewedLease(t)
	attention := replayUnrelatedAttention(t)

	firstDigest := replayDigest("first page changes")
	nextOffset := int64(6)
	pageOne := replayResult(t, "eng_01hzy8v2q3r4s5t6v7w8x9y0zf", "first page changes", 0, 6, &nextOffset)
	pageTwoChanged := replayChangedContinuation(t, "eng_01hzy8v2q3r4s5t6v7w8x9y0zf", firstDigest)

	childOnlyBefore, childOnlyAfter := replayHireParentChildOnlyChange(t)
	clockTickBefore, clockTickAfter := replayClockTickOnlyRefresh(t)

	return []replayDocument{
		{
			ReplayVersion: replayCorpusVersion,
			Case:          "fast-single-answer",
			Summary:       "One completed answer; no continuation or extra action is advertised.",
			Steps:         []replayStep{replayResultStep(t, "read completed answer", fast, []string{"none"})},
		},
		{
			ReplayVersion: replayCorpusVersion,
			Case:          "deadline-before-publication",
			Summary:       "A wait deadline records a live lease without manufacturing provider text before publication.",
			Steps:         []replayStep{replayStatusStep(t, "deadline receipt", deadline, []string{"peer_status id eng_01hzy8v2q3r4s5t6v7w8x9y0zb", "peer_result id eng_01hzy8v2q3r4s5t6v7w8x9y0zb"})},
		},
		{
			ReplayVersion: replayCorpusVersion,
			Case:          "mixed-panel-repeated-seat-refusal",
			Summary:       "A three-voice panel retains two distinct codex personas and one refusal instead of collapsing either into a single seat result.",
			Steps:         []replayStep{mixedPanel},
		},
		{
			ReplayVersion: replayCorpusVersion,
			Case:          "metadata-overview-64-voices",
			Summary:       "A 64-voice overview keeps stable slot identities and recorded answer evidence without opening or serializing any answer body.",
			Steps:         []replayStep{overviewPanel},
		},
		{
			ReplayVersion: replayCorpusVersion,
			Case:          "missing-log-renewed-lease",
			Summary:       "An absent event log is disclosed separately from a renewed live lease; neither fact is turned into a stale or terminal claim.",
			Steps:         []replayStep{replayStatusStep(t, "status with missing event log", missingLog, []string{"peer_status id eng_01hzy8v2q3r4s5t6v7w8x9y0ze"})},
		},
		{
			ReplayVersion: replayCorpusVersion,
			Case:          "two-projects-unrelated-alert",
			Summary:       "A read for project alpha carries an attention footer only for changed project beta; the requested delegation is not reintroduced as unrelated news.",
			Steps:         []replayStep{attention},
		},
		{
			ReplayVersion: replayCorpusVersion,
			Case:          "changed-answer-page-two",
			Summary:       "The first page advertises a digest-bound continuation. A changed response has a new digest and must be restarted rather than joined to the first page.",
			Steps: []replayStep{
				replayResultStep(t, "page one", pageOne, []string{"peer_result id eng_01hzy8v2q3r4s5t6v7w8x9y0zf turn 1 offset 6 expected_sha256 " + firstDigest}),
				pageTwoChanged,
			},
		},
		{
			ReplayVersion: replayCorpusVersion,
			Case:          "hire-parent-child-only-change-moves-version",
			Summary:       "A detached hire parent's reported revision moves when only a voice resolves (stuck -> not stuck), even though the parent's own registry row never changed.",
			Steps: []replayStep{
				replayStatusStep(t, "baseline parent read", childOnlyBefore, []string{"peer_status id eng_rp1 if_version " + childOnlyBefore.wireStatusVersion(t)}),
				replayStatusStep(t, "resolved voice read with if_version", childOnlyAfter, []string{"peer_result id eng_rv1"}),
			},
		},
		{
			ReplayVersion: replayCorpusVersion,
			Case:          "status-clock-tick-only-refresh-unchanged",
			Summary:       "Polling the same detached hire parent again after wall-clock time alone, with no voice or lease transition, reports unchanged with the same version.",
			Steps: []replayStep{
				replayStatusStep(t, "baseline parent read", clockTickBefore, []string{"peer_status id eng_parent if_version " + clockTickBefore.wireStatusVersion(t)}),
				replayStatusStep(t, "unchanged re-poll after wall clock alone", clockTickAfter, []string{"none"}),
			},
		},
	}
}

func (p replayStatusPayload) wireStatusVersion(t *testing.T) string {
	t.Helper()
	var decoded struct {
		StatusVersion string `json:"status_version"`
	}
	if err := json.Unmarshal(p.wire, &decoded); err != nil {
		t.Fatalf("decode status_version from replay wire: %v", err)
	}
	return decoded.StatusVersion
}

func replayHireParentChildOnlyChange(t *testing.T) (before, after replayStatusPayload) {
	t.Helper()
	root := t.TempDir()
	created := replayClock.Add(-90 * time.Minute).Format(time.RFC3339)

	parent := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion, EngagementID: "eng_rp1", Name: "hire-codex-eng_rp1",
		Verb: "hire", Seat: "codex", DriverTier: "cli", Tenure: "bounded", Integration: "none",
		State: registry.StateInvoking, Fence: fence.DegenerateProfile(), FenceBasis: fence.BasisNoInvocation,
		Voices: 1, VoiceEngagementIDs: []string{"eng_rv1"}, CreatedAt: created,
	}
	if err := registry.Create(root, parent); err != nil {
		t.Fatal(err)
	}
	voice := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion, EngagementID: "eng_rv1", Name: "hire-codex-eng_rv1",
		Verb: "hire", Seat: "codex", DriverTier: "cli", Tenure: "bounded", Integration: "none",
		State: registry.StateMinting, Fence: fence.DegenerateProfile(), FenceBasis: fence.BasisApplied,
		ParentEngagementID: strPtrReplay("eng_rp1"), CreatedAt: created,
	}
	if err := registry.Create(root, voice); err != nil {
		t.Fatal(err)
	}

	beforeReport, err := status.Query(status.Options{
		RegistryRoot: root, LeaseDir: root, Host: "replay-host", LogDir: filepath.Join(root, "no-events"),
		EngagementID: "eng_rp1", Now: func() time.Time { return replayClock }, IncludeTerminal: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(beforeReport.Snapshots) != 1 || beforeReport.Snapshots[0].HireParent == nil || !beforeReport.Snapshots[0].HireParent.Stuck {
		t.Fatalf("replay fixture did not start stuck: %+v", beforeReport)
	}
	before = replayStatus(t, beforeReport, nil)

	if _, err := registry.Update(root, "eng_rv1", func(row *registry.Row) error {
		row.State = registry.StateIdle
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	afterReport, err := status.Query(status.Options{
		RegistryRoot: root, LeaseDir: root, Host: "replay-host", LogDir: filepath.Join(root, "no-events"),
		EngagementID: "eng_rp1", Now: func() time.Time { return replayClock }, IncludeTerminal: true,
		IfVersion: beforeReport.StatusVersion,
	})
	if err != nil {
		t.Fatal(err)
	}
	if afterReport.Unchanged || len(afterReport.Snapshots) != 1 || afterReport.Snapshots[0].HireParent.Stuck {
		t.Fatalf("replay fixture did not resolve: %+v", afterReport)
	}
	if afterReport.StatusVersion == beforeReport.StatusVersion {
		t.Fatalf("replay fixture's child-only change did not move the version: %q", beforeReport.StatusVersion)
	}
	after = replayStatus(t, afterReport, nil)
	return before, after
}

func replayClockTickOnlyRefresh(t *testing.T) (before, after replayStatusPayload) {
	t.Helper()
	root := t.TempDir()
	created := replayClock.Add(-10 * time.Minute).Format(time.RFC3339)

	parent := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion, EngagementID: "eng_parent", Name: "hire-codex-eng_parent",
		Verb: "hire", Seat: "codex", DriverTier: "cli", Tenure: "bounded", Integration: "none",
		State: registry.StateInvoking, Fence: fence.DegenerateProfile(), FenceBasis: fence.BasisNoInvocation,
		Voices: 1, VoiceEngagementIDs: []string{"eng_rv2"}, CreatedAt: created,
	}
	if err := registry.Create(root, parent); err != nil {
		t.Fatal(err)
	}
	voice := &registry.Row{
		EngagementSchemaVersion: registry.SchemaVersion, EngagementID: "eng_rv2", Name: "hire-codex-eng_rv2",
		Verb: "hire", Seat: "codex", DriverTier: "cli", Tenure: "bounded", Integration: "none",
		State: registry.StateInvoking, Fence: fence.DegenerateProfile(), FenceBasis: fence.BasisApplied,
		ParentEngagementID: strPtrReplay("eng_parent"), CreatedAt: created,
	}
	if err := registry.Create(root, voice); err != nil {
		t.Fatal(err)
	}
	voiceLease := supervisor.Lease{
		LeaseSchemaVersion: supervisor.LeaseSchemaVersion, EngagementID: "eng_rv2", Pid: 4343, Host: "replay-host",
		ClockSource: "monotonic", RenewalCount: 1, LeaseTTLSeconds: 7200,
		RenewedAt: replayClock.Add(-time.Minute).Format(time.RFC3339), LeaseExpiresAt: replayClock.Add(2 * time.Hour).Format(time.RFC3339),
	}
	leaseRaw, err := json.Marshal(voiceLease)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "eng_rv2.lease.json"), leaseRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	queryAt := func(now time.Time, ifVersion string) *status.Report {
		report, err := status.Query(status.Options{
			RegistryRoot: root, LeaseDir: root, Host: "replay-host", LogDir: filepath.Join(root, "no-events"),
			EngagementID: "eng_parent", Now: func() time.Time { return now }, IncludeTerminal: true,
			Probe: func(int) bool { return true }, IfVersion: ifVersion,
		})
		if err != nil {
			t.Fatal(err)
		}
		return report
	}

	beforeReport := queryAt(replayClock, "")
	if len(beforeReport.Snapshots) != 1 || beforeReport.Snapshots[0].HireParent == nil || beforeReport.Snapshots[0].HireParent.Stuck {
		t.Fatalf("replay fixture started stuck or empty: %+v", beforeReport)
	}
	before = replayStatus(t, beforeReport, nil)

	laterReport := queryAt(replayClock.Add(45*time.Minute), beforeReport.StatusVersion)
	if !laterReport.Unchanged || len(laterReport.Snapshots) != 0 {
		t.Fatalf("replay fixture churned on wall clock alone: %+v", laterReport)
	}
	if laterReport.StatusVersion != beforeReport.StatusVersion {
		t.Fatalf("unchanged response carried a different version (%q -> %q)", beforeReport.StatusVersion, laterReport.StatusVersion)
	}
	after = replayStatus(t, laterReport, nil)
	return before, after
}

func strPtrReplay(s string) *string { return &s }

func replayResultStep(t *testing.T, name string, structured map[string]interface{}, actions []string) replayStep {
	t.Helper()
	raw, err := json.Marshal(structured)
	if err != nil {
		t.Fatal(err)
	}
	result := replayCLITool(t, peerResultTool.Name, json.RawMessage(`{"id":"`+structured["engagement_id"].(string)+`"}`), raw)
	return replayStep{Name: name, PermittedNextActions: actions, Wire: replayWire(t, result), Human: result.Content[0].Text}
}

func replayStatusStep(t *testing.T, name string, payload replayStatusPayload, actions []string) replayStep {
	t.Helper()
	result := replayCLITool(t, peerStatusTool.Name, json.RawMessage(`{"all":true}`), payload.wire)
	return replayStep{Name: name, PermittedNextActions: actions, Wire: replayWire(t, result), Human: payload.human}
}

func replayCLITool(t *testing.T, toolName string, args json.RawMessage, raw []byte) *toolResult {
	t.Helper()
	srv := New(Config{
		Getenv: func(string) string { return "" },
		RunCLI: func(context.Context, []string) ([]byte, []byte, error) {
			return raw, nil, nil
		},
	})
	result := srv.callCLITool(context.Background(), toolName, args)
	if result.IsError {
		t.Fatalf("%s rendered an error: %+v", toolName, result)
	}
	return result
}

func replayWire(t *testing.T, result *toolResult) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func replayResult(t *testing.T, id, body string, offset int64, maxBytes int, nextOffset *int64) map[string]interface{} {
	t.Helper()
	digest := replayDigest(body)
	observed := "gpt-6.2-sol"
	row := &registry.Row{EngagementID: id, Name: "replay-" + id, Verb: "ask", Seat: "codex", DriverTier: "cli", State: registry.StateIdle}
	env := &envelope.Envelope{
		EngagementID: id, Turn: 1, Seat: "codex", Status: envelope.StatusSuccess,
		Model: envelope.Model{Requested: observed, Observed: &observed, Verification: envelope.Observed}, Usage: envelope.UnreportedUsage(),
		Response: &envelope.Response{SHA256: digest, Store: "replay", BlobPath: "/replay/" + id + ".result", Bytes: int64(len(body))},
	}
	end := offset + int64(maxBytes)
	if end > int64(len(body)) {
		end = int64(len(body))
	}
	text := body[offset:end]
	page := &resultread.Page{
		Snapshot: &resultread.Snapshot{EngagementID: id, Row: row, Envelope: env, Turn: 1, DigestVerified: true},
		Text:     text, Offset: offset, EndOffset: end, NextOffset: nextOffset, MaxBytes: maxBytes, TotalBytes: int64(len(body)),
	}
	out := resultjson.Base(id, row, env, 1, false)
	out.ApplyPage(page)
	out.Finish(env)
	structured, err := resultjson.Map(out)
	if err != nil {
		t.Fatal(err)
	}
	return structured
}

func replayDigest(body string) string {
	digest := sha256.Sum256([]byte(body))
	return hex.EncodeToString(digest[:])
}

func replayMixedPanel(t *testing.T) replayStep {
	t.Helper()
	first := replayResult(t, "eng_01hzy8v2q3r4s5t6v7w8x9y0zc", "First codex perspective.", 0, 24, nil)
	second := replayResult(t, "eng_01hzy8v2q3r4s5t6v7w8x9y0zd", "Second codex perspective.", 0, 25, nil)
	panel := map[string]interface{}{
		"parent_engagement_id": "eng_01hzy8v2q3r4s5t6v7w8x9y0zp",
		"state":                "idle",
		"voices": []interface{}{
			map[string]interface{}{"voice": float64(0), "seat": "codex", "persona": "skeptic", "status": "success", "engagement_id": "eng_01hzy8v2q3r4s5t6v7w8x9y0zc", "result": first},
			map[string]interface{}{"voice": float64(1), "seat": "codex", "persona": "builder", "status": "success", "engagement_id": "eng_01hzy8v2q3r4s5t6v7w8x9y0zd", "result": second},
			map[string]interface{}{"voice": float64(2), "seat": "claude", "persona": "dissenter", "status": "refused", "engagement_id": "eng_01hzy8v2q3r4s5t6v7w8x9y0zg", "result": map[string]interface{}{"turn": float64(1), "status": "refused"}},
		},
		"total": map[string]interface{}{
			"answered": float64(2), "running": float64(0), "failed": float64(1),
			"tokens": map[string]interface{}{"input": float64(0), "output": float64(0), "complete": false},
		},
		"hint": "Read each voice by its own engagement id; a refusal has no answer to recover.",
	}
	raw, err := json.Marshal(panel)
	if err != nil {
		t.Fatal(err)
	}
	srv := New(Config{Getenv: func(string) string { return "" }, RunCLI: func(context.Context, []string) ([]byte, []byte, error) { return raw, nil, nil }})
	result := srv.callPanelAsk(context.Background(), []string{"ask", "--json", "--detach"}, true, 1)
	if result.IsError {
		t.Fatalf("panel = %+v", result)
	}
	return replayStep{
		Name: "detached panel result", PermittedNextActions: []string{"peer_result id eng_01hzy8v2q3r4s5t6v7w8x9y0zc", "peer_result id eng_01hzy8v2q3r4s5t6v7w8x9y0zd"},
		Wire: replayWire(t, result), Human: result.Content[0].Text,
	}
}

func replayMetadataOverview(t *testing.T) replayStep {
	t.Helper()
	const parent = "eng_01hzy8v2q3r4s5t6v7w8x9y0zo"
	raw := overviewFixtureWire(t, parent, 64)
	result := replayCLITool(t, peerResultTool.Name, json.RawMessage(`{"id":"`+parent+`","overview":true}`), raw)
	return replayStep{
		Name: "64-voice metadata overview", PermittedNextActions: []string{"peer_result id <slot engagement_id>"},
		Wire: replayWire(t, result), Human: result.Content[0].Text,
	}
}

func replayMissingLogWithRenewedLease(t *testing.T) replayStatusPayload {
	t.Helper()
	root := t.TempDir()
	id := "eng_01hzy8v2q3r4s5t6v7w8x9y0ze"
	row := &registry.Row{
		EngagementSchemaVersion: "3.0.0", EngagementID: id, Name: "replay-missing-log", Verb: "ask", Seat: "codex", DriverTier: "cli", Tenure: "bounded", Integration: "none",
		State: registry.StateInvoking, CreatedAt: replayClock.Add(-2 * time.Minute).Format(time.RFC3339),
	}
	if err := registry.Create(root, row); err != nil {
		t.Fatal(err)
	}
	lease := supervisor.Lease{
		LeaseSchemaVersion: supervisor.LeaseSchemaVersion, EngagementID: id, Pid: 4242, Host: "replay-host", ClockSource: "monotonic", RenewalCount: 7, LeaseTTLSeconds: 60,
		RenewedAt: replayClock.Add(-time.Second).Format(time.RFC3339), LeaseExpiresAt: replayClock.Add(59 * time.Second).Format(time.RFC3339),
	}
	leaseRaw, err := json.Marshal(lease)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, id+".lease.json"), leaseRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	zero := time.Duration(0)
	report, err := status.Query(status.Options{
		RegistryRoot: root, LeaseDir: root, LogDir: filepath.Join(root, "missing-events"), IncludeTerminal: true,
		Now: func() time.Time { return replayClock }, Host: "replay-host", Probe: func(int) bool { return true }, FirstOutputDeadline: &zero,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !report.EventLogMissing || len(report.Snapshots) != 1 || report.Snapshots[0].LeaseRenewalCount != 7 {
		t.Fatalf("missing-log replay lost one of its observations: %+v", report)
	}
	raw, err := status.FormatJSON(report)
	if err != nil {
		t.Fatal(err)
	}
	return replayStatusPayload{wire: []byte(raw), human: status.FormatTable(report)}
}

func replayStatus(t *testing.T, report *status.Report, wait *resultjson.WaitOutcome) replayStatusPayload {
	t.Helper()
	report.Wait = wait
	raw, err := status.FormatJSON(report)
	if err != nil {
		t.Fatal(err)
	}
	return replayStatusPayload{wire: []byte(raw), human: status.FormatTable(report)}
}

func replayChangedContinuation(t *testing.T, id, expectedDigest string) replayStep {
	t.Helper()
	root := t.TempDir()
	reader := resultread.Reader{RegistryRoot: filepath.Join(root, "registry"), EnvelopeRoot: filepath.Join(root, "envelopes"), BlobRoot: filepath.Join(root, "blobs")}
	body := []byte("revised answer after the first page")
	ref, err := blob.Write(reader.BlobRoot, body)
	if err != nil {
		t.Fatal(err)
	}
	writeReplayJSON(t, filepath.Join(reader.RegistryRoot, id+".json"), &registry.Row{EngagementID: id, State: registry.StateIdle, CreatedAt: replayClock.Format(time.RFC3339), Verb: "ask"})
	writeReplayJSON(t, filepath.Join(reader.EnvelopeRoot, id, "1.json"), &envelope.Envelope{
		EngagementID: id, Turn: 1, Status: envelope.StatusSuccess, Model: envelope.UnverifiedModel("gpt-6.2-sol"), Usage: envelope.UnreportedUsage(),
		Response: &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes},
	})
	_, err = reader.ReadPage(resultread.PageQuery{Selection: resultread.Selection{ID: id, Turn: 1}, Offset: 6, MaxBytes: 6, ExpectedSHA256: expectedDigest})
	if err == nil || !strings.Contains(err.Error(), "stale continuation: response digest changed") {
		t.Fatalf("changed continuation error = %v", err)
	}
	result := errorResult("peer_result: " + err.Error())
	return replayStep{
		Name:                 "response changed before page two",
		PermittedNextActions: []string{"restart peer_result id " + id + " turn 1"},
		Wire:                 replayWire(t, result),
		Human:                result.Content[0].Text,
	}
}

func writeReplayJSON(t *testing.T, path string, value interface{}) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func replayUnrelatedAttention(t *testing.T) replayStep {
	t.Helper()
	fake := &attnFake{rows: []attentionRow{
		{EngagementID: "eng_01hzy8v2q3r4s5t6v7w8x9y0zh", DelegationID: "dlg_01hzy8v2q3r4s5t6v7w8x9y0zh", State: "invoking", Disposition: "active"},
		{EngagementID: "eng_01hzy8v2q3r4s5t6v7w8x9y0zj", DelegationID: "dlg_01hzy8v2q3r4s5t6v7w8x9y0zj", State: "invoking", Disposition: "active"},
	}}
	srv := attnServer(fake, true)
	srv.attention.now = func() time.Time { return replayClock }
	srv.attention.every = 0
	attnCall(t, srv, "peer_doctor", `{}`)
	fake.rows[1].State, fake.rows[1].Disposition = "idle", "recent"
	result := attnCall(t, srv, "peer_result", `{"id":"dlg_01hzy8v2q3r4s5t6v7w8x9y0zh"}`)
	if len(result.Content) < 2 || !strings.Contains(result.Content[len(result.Content)-1].Text, "dlg_01hzy8v2q3r4s5t6v7w8x9y0zj result-ready") {
		t.Fatalf("unrelated alert = %+v", result)
	}
	return replayStep{
		Name: "project beta changes while project alpha is read", PermittedNextActions: []string{"peer_status id dlg_01hzy8v2q3r4s5t6v7w8x9y0zj"},
		Wire: replayWire(t, result), Human: result.Content[len(result.Content)-1].Text,
	}
}
