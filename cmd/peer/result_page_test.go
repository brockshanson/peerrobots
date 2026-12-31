package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type pagedResult struct {
	Truncated      bool    `json:"truncated"`
	Hint           string  `json:"hint"`
	ResponseText   *string `json:"response_text"`
	DigestVerified *bool   `json:"digest_verified"`
	Trust          string  `json:"trust"`
	Warnings       []string
	RetrievalURI   string `json:"retrieval_uri"`
	Page           *struct {
		Offset     int64 `json:"offset"`
		EndOffset  int64 `json:"end_offset"`
		MaxBytes   int   `json:"max_bytes"`
		TotalBytes int64 `json:"total_bytes"`
	} `json:"page"`
	Next *struct {
		ID             string `json:"id"`
		Turn           int    `json:"turn"`
		Offset         int64  `json:"offset"`
		MaxBytes       int    `json:"max_bytes"`
		ExpectedSHA256 string `json:"expected_sha256"`
		URI            string `json:"uri"`
	} `json:"next"`
}

func decodePaged(t *testing.T, stdout string) pagedResult {
	t.Helper()
	var got pagedResult
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	return got
}

func TestResultPagesReassembleTheVerifiedBody(t *testing.T) {
	body := "first page of the answer — then the second — and a tail"
	resultFixture(t, "eng_paged", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: body})

	args := []string{"eng_paged", "--json", "--max-bytes", "16"}
	var assembled strings.Builder
	for pages := 0; ; pages++ {
		if pages > 10 {
			t.Fatal("paging did not terminate")
		}
		code, stdout, stderr := resultRun(t, args...)
		if code != exitOK {
			t.Fatalf("page %d exit = %d (stderr=%q)", pages, code, stderr)
		}
		got := decodePaged(t, stdout)
		if got.Page == nil || got.ResponseText == nil || got.DigestVerified == nil || !*got.DigestVerified {
			t.Fatalf("page %d lacks verified page facts: %s", pages, stdout)
		}
		if got.Trust != "provider_authored" || !strings.HasPrefix(got.RetrievalURI, "peer://engagements/eng_paged/turns/1/result?") {
			t.Fatalf("page %d trust/locator: %q %q", pages, got.Trust, got.RetrievalURI)
		}
		if int64(len(*got.ResponseText)) != got.Page.EndOffset-got.Page.Offset || got.Page.TotalBytes != int64(len(body)) {
			t.Fatalf("page %d bounds disagree with its text: %+v %q", pages, got.Page, *got.ResponseText)
		}
		assembled.WriteString(*got.ResponseText)
		// A host that shows only the object still sees that this page is
		// not the whole answer, and the signal leads the object.
		if got.Truncated != (got.Next != nil) || (got.Hint != "") != (got.Next != nil) {
			t.Fatalf("page %d: truncated/hint must accompany next exactly: %s", pages, stdout)
		}
		if got.Next != nil && (strings.Index(stdout, `"truncated"`) > strings.Index(stdout, `"engagement_id"`) ||
			!strings.Contains(got.Hint, "peer_result id "+got.Next.ID) || !strings.Contains(got.Hint, got.Next.ExpectedSHA256) ||
			!strings.Contains(got.Hint, "--offset "+strconv.FormatInt(got.Next.Offset, 10))) {
			t.Fatalf("page %d: hint must lead and name the exact continuation: %s", pages, stdout)
		}
		if got.Next == nil {
			break
		}
		if got.Next.ID != "eng_paged" || got.Next.Turn != 1 || got.Next.Offset != got.Page.EndOffset || len(got.Next.ExpectedSHA256) != 64 {
			t.Fatalf("next is not the exact continuation: %+v", got.Next)
		}
		args = []string{got.Next.ID, "--json", "--turn", strconv.Itoa(got.Next.Turn), "--offset", strconv.FormatInt(got.Next.Offset, 10),
			"--max-bytes", strconv.Itoa(got.Next.MaxBytes), "--expected-sha256", got.Next.ExpectedSHA256}
	}
	if assembled.String() != body {
		t.Fatalf("pages reassemble to %q, want %q", assembled.String(), body)
	}
}

func TestResultContinuationRefusesAChangedOrUnnamedDigest(t *testing.T) {
	resultFixture(t, "eng_stale", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "0123456789abcdefghij"})

	wrong := strings.Repeat("0", 64)
	if code, stdout, _ := resultRun(t, "eng_stale", "--json", "--turn", "1", "--offset", "4", "--max-bytes", "4", "--expected-sha256", wrong); code != exitTransactionError {
		t.Fatalf("stale continuation exit = %d, want refusal (%s)", code, stdout)
	}
	if code, _, _ := resultRun(t, "eng_stale", "--json", "--turn", "1", "--offset", "4", "--max-bytes", "4"); code != exitUsage {
		t.Fatalf("continuation without --expected-sha256 exit = %d, want usage", code)
	}
	if code, _, _ := resultRun(t, "eng_stale", "--max-bytes", "4"); code != exitUsage {
		t.Fatalf("paging without --json exit = %d, want usage", code)
	}
	if code, _, _ := resultRun(t, "eng_stale", "--json", "--metadata-only", "--max-bytes", "4"); code != exitUsage {
		t.Fatalf("--metadata-only with paging exit = %d, want usage", code)
	}
}

func TestResultMetadataOnlyOpensNoBlob(t *testing.T) {
	_, envelopeRoot, _ := resultFixture(t, "eng_meta", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "recorded but not opened"})
	env, err := envelope.ReadTurn(envelopeRoot, "eng_meta", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(env.Response.BlobPath); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := resultRun(t, "eng_meta", "--json", "--metadata-only")
	if code != exitOK {
		t.Fatalf("exit = %d (stderr=%q)", code, stderr)
	}
	got := decodePaged(t, stdout)
	if got.ResponseText != nil || got.DigestVerified != nil || got.Trust != "metadata" || got.Page != nil {
		t.Fatalf("metadata-only claimed a read: %s", stdout)
	}
	if strings.Contains(stderr, "RAW response") {
		t.Fatalf("metadata-only printed the raw-response boundary warning: %q", stderr)
	}
}

func TestResultJSONLabelsProviderErrorsAsWarnings(t *testing.T) {
	resultFixture(t, "eng_warn", registry.StateError,
		fixtureTurn{turn: 1, status: envelope.StatusError, errMsg: "upstream said no"})
	_, stdout, _ := resultRun(t, "eng_warn", "--json", "--metadata-only")
	var got struct {
		Trust    string   `json:"trust"`
		Warnings []string `json:"warnings"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	if got.Trust != "metadata" || len(got.Warnings) != 2 || !strings.HasPrefix(got.Warnings[0], "provider_authored error provider_failed: upstream said no") || got.Warnings[1] != "ask admission record unavailable; budget is uncertain" {
		t.Fatalf("warnings = %#v", got)
	}
}

func TestResultMetadataOnlyHireParentRejectsIncompatibleFlags(t *testing.T) {
	root := t.TempDir()
	parentID := "eng_hire_overview_parent"
	childID := "eng_hire_overview_child"
	registryRoot := filepath.Join(root, "registry")
	envelopeRoot := filepath.Join(root, "envelopes")
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEER_ENVELOPE_ROOT", envelopeRoot)
	t.Setenv("PEER_BLOB_ROOT", filepath.Join(root, "blobs"))
	parent := statusTestRow(parentID, registry.StateIdle)
	parent.VoiceEngagementIDs = []string{childID}
	if err := registry.Create(registryRoot, parent); err != nil {
		t.Fatal(err)
	}
	child := statusTestRow(childID, registry.StateIdle)
	child.ParentEngagementID = &parentID
	if err := registry.Create(registryRoot, child); err != nil {
		t.Fatal(err)
	}
	childEnvelope := &envelope.Envelope{EnvelopeVersion: envelope.Version, EngagementID: childID, Turn: 1, Seat: "codex", DriverTier: "cli", Status: envelope.StatusSuccess, Continuation: envelope.NoneContinuation(), Model: envelope.UnverifiedModel("fixture"), Usage: reportedUsage(1, 1), FenceBasis: fence.BasisApplied, Response: &envelope.Response{SHA256: strings.Repeat("b", 64), Store: "test", BlobPath: "not-opened", Bytes: 17}}
	if _, _, err := envelope.Store(envelopeRoot, childEnvelope); err != nil {
		t.Fatal(err)
	}
	for _, extra := range [][]string{{"--turn", "1"}, {"--ack"}} {
		args := append([]string{parentID, "--json", "--overview"}, extra...)
		code, _, stderr := resultRun(t, args...)
		if code != exitUsage {
			t.Fatalf("args=%q exit=%d (want usage), stderr=%q", extra, code, stderr)
		}
	}
	if code, _, stderr := resultRun(t, parentID, "--json", "--overview"); code != exitOK {
		t.Fatalf("hire parent --overview alone exit=%d stderr=%q", code, stderr)
	}
}

func TestResultMetadataOnlyAskParentReturnsBoundedOverview(t *testing.T) {
	root := t.TempDir()
	parentID := "eng_overview_parent"
	firstID := "eng_overview_first"
	refusedID := "eng_overview_refused"
	missingID := "eng_overview_missing"
	registryRoot := filepath.Join(root, "registry")
	envelopeRoot := filepath.Join(root, "envelopes")
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEER_ENVELOPE_ROOT", envelopeRoot)
	t.Setenv("PEER_BLOB_ROOT", filepath.Join(root, "blobs"))
	grant := admissionrecord.PlanGrant{
		RequestSHA256: strings.Repeat("a", 64), GrantVersion: 2, PlanID: parentID, Kind: admissionrecord.KindAskPlan,
		AdmittedAt: "2026-12-12T00:00:00Z", Mode: "enforced", Limit: 16, WindowSeconds: 60, CountBefore: 0, CountAfter: 3,
		CountUnit: admissionrecord.CountUnit, PoolScope: admissionrecord.PoolScope, ChargedUnits: 3,
		Slots: []admissionrecord.Slot{{ID: firstID, Role: "ask_0"}, {ID: refusedID, Role: "ask_1"}, {ID: missingID, Role: "ask_2"}},
	}
	parent := statusTestRow(parentID, registry.StateIdle)
	parent.ParentKind, parent.DelegationID, parent.VoiceEngagementIDs, parent.AskPlanGrant, parent.AskPlanRole, parent.FenceBasis = "ask", "dlg_overview", []string{firstID, refusedID, missingID}, &grant, "parent", fence.BasisNoInvocation
	if err := registry.Create(registryRoot, parent); err != nil {
		t.Fatal(err)
	}
	for _, child := range []*registry.Row{
		func() *registry.Row {
			row := statusTestRow(firstID, registry.StateIdle)
			row.ParentEngagementID, row.AskPlanGrant, row.AskPlanRole = &parentID, &grant, "ask_0"
			return row
		}(),
		func() *registry.Row {
			row := statusTestRow(refusedID, registry.StateError)
			row.ParentEngagementID, row.AskPlanGrant, row.AskPlanRole = &parentID, &grant, "ask_1"
			return row
		}(),
	} {
		if err := registry.Create(registryRoot, child); err != nil {
			t.Fatal(err)
		}
	}
	firstEnvelope := &envelope.Envelope{EnvelopeVersion: envelope.Version, EngagementID: firstID, Turn: 1, Seat: "codex", DriverTier: "cli", Status: envelope.StatusSuccess, Continuation: envelope.NoneContinuation(), Model: envelope.UnverifiedModel("fixture"), Usage: reportedUsage(1, 1), FenceBasis: fence.BasisApplied, Response: &envelope.Response{SHA256: strings.Repeat("b", 64), Store: "test", BlobPath: "not-opened", Bytes: 17}}
	refusedEnvelope := &envelope.Envelope{EnvelopeVersion: envelope.Version, EngagementID: refusedID, Turn: 1, Seat: "codex", DriverTier: "cli", Status: envelope.StatusRefused, Continuation: envelope.NoneContinuation(), Model: envelope.UnverifiedModel("fixture"), Usage: reportedUsage(1, 1), FenceBasis: fence.BasisApplied, Error: &envelope.Error{Code: "provider_refusal", Message: "fixture refusal"}}
	for _, env := range []*envelope.Envelope{firstEnvelope, refusedEnvelope} {
		if _, _, err := envelope.Store(envelopeRoot, env); err != nil {
			t.Fatal(err)
		}
	}
	code, stdout, stderr := resultRun(t, parentID, "--json", "--overview")
	if code != exitOK {
		t.Fatalf("metadata overview exit=%d stderr=%q", code, stderr)
	}
	var got struct {
		Kind   string                                      `json:"kind"`
		Counts struct{ Requested, Admitted, Answered int } `json:"counts"`
		Slots  []struct {
			EngagementID  string `json:"engagement_id"`
			ObservedState string `json:"observed_state"`
			State         string `json:"state"`
			Evidence      *struct {
				SHA256 string `json:"sha256"`
			} `json:"evidence"`
		} `json:"slots"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("overview JSON: %v\n%s", err, stdout)
	}
	if got.Kind != "metadata_overview" || got.Counts.Requested != 3 || got.Counts.Admitted != 2 || got.Counts.Answered != 1 || len(got.Slots) != 3 {
		t.Fatalf("overview lost distinct counts or stable slots: %s", stdout)
	}
	if got.Slots[0].EngagementID != firstID || got.Slots[0].Evidence == nil || got.Slots[1].ObservedState != "refused" || got.Slots[2].EngagementID != missingID || got.Slots[2].State != "missing" {
		t.Fatalf("overview collapsed answer/refusal/missing observations: %s", stdout)
	}
	if strings.Contains(stdout, "response_text") || strings.Contains(stdout, "blob_path") {
		t.Fatalf("metadata overview carried answer-body data: %s", stdout)
	}
}
