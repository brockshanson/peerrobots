package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/askbudget"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultjson"
)

func receiptRun(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	dir := t.TempDir()
	out, errout := withFakeStdio(t, dir, "")
	code = run(args, out, errout)
	out.Close()
	errout.Close()
	return code, readFile(t, filepath.Join(dir, "stdout")), readFile(t, filepath.Join(dir, "stderr"))
}

func TestReceiptNeverOpensTheResponseBlob(t *testing.T) {
	// The cost estimate depends on the read date; pin it.
	restoreNow := resultjson.Now
	resultjson.Now = func() time.Time { return time.Date(2026, 11, 7, 12, 0, 0, 0, time.UTC) }
	t.Cleanup(func() { resultjson.Now = restoreNow })
	_, _, _ = resultFixture(t, "eng_receipt", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "UNSAFE_PROVIDER_BODY"})
	blockedBlobRoot := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blockedBlobRoot, []byte("blocked"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PEER_BLOB_ROOT", blockedBlobRoot)

	code, stdout, stderr := receiptRun(t, "receipt", "eng_receipt", "--json")
	if code != exitOK {
		t.Fatalf("peer receipt exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if strings.Contains(stdout, "UNSAFE_PROVIDER_BODY") || strings.Contains(stdout, "blob_path") || strings.Contains(stdout, blockedBlobRoot) {
		t.Fatalf("receipt leaked body or local locator: %s", stdout)
	}
	var got struct {
		EngagementID string `json:"engagement_id"`
		Turn         int    `json:"turn"`
		Status       string `json:"status"`
		Usage        struct {
			Availability string `json:"availability"`
			Input        *int64 `json:"input"`
		} `json:"usage"`
		Response struct {
			SHA256 string `json:"sha256"`
			Bytes  int64  `json:"bytes"`
		} `json:"response"`
		DigestVerified *bool   `json:"digest_verified"`
		ResponseText   *string `json:"response_text"`
		Trust          string  `json:"trust"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("receipt stdout is not JSON: %v\n%s", err, stdout)
	}
	if got.EngagementID != "eng_receipt" || got.Turn != 1 || got.Status != "success" || got.Usage.Availability != "reported" || got.Usage.Input == nil || *got.Usage.Input != 1200 {
		t.Fatalf("receipt lost envelope metadata: %#v", got)
	}
	if got.Response.SHA256 == "" || got.Response.Bytes != int64(len("UNSAFE_PROVIDER_BODY")) || got.DigestVerified != nil || got.ResponseText != nil || got.Trust != "metadata" {
		t.Fatalf("receipt made or lost an integrity claim: %#v", got)
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stdout), &raw); err != nil {
		t.Fatalf("receipt JSON object: %v\n%s", err, stdout)
	}
	for _, field := range []string{"digest_verified", "response_text"} {
		value, present := raw[field]
		if !present || string(value) != "null" {
			t.Fatalf("receipt %s=%s present=%t, want explicit null", field, value, present)
		}
	}
	var budget struct {
		Source    string `json:"source"`
		Uncertain bool   `json:"uncertain"`
		CountUnit string `json:"count_unit"`
		PoolScope string `json:"pool_scope"`
	}
	if err := json.Unmarshal(raw["budget"], &budget); err != nil || budget.Source != "uncertain" || !budget.Uncertain || budget.CountUnit != "admitted_planned_provider_start" || budget.PoolScope != "workspace_initial_starts" {
		t.Fatalf("receipt budget = %+v, err=%v; want explicit uncertain custody", budget, err)
	}
	var warnings []string
	if err := json.Unmarshal(raw["warnings"], &warnings); err != nil || !reflect.DeepEqual(warnings, []string{"ask admission record unavailable; budget is uncertain"}) {
		t.Fatalf("receipt warnings = %#v, err=%v", warnings, err)
	}
	assertReceiptJSONKeySet(t, stdout, []string{
		"budget.count_unit", "budget.pool_scope", "budget.source", "budget.uncertain",
		"cost.billing.evidence", "cost.billing.mode", "cost.billing.observed",
		"cost.charged_micros", "cost.estimate_withheld", "cost.list_basis", "cost.list_equivalent_micros",
		"cost.pricebook.model", "cost.pricebook.rates_as_of", "cost.pricebook.source", "cost.tokens",
		"digest_verified", "driver_tier", "elapsed_ms", "engagement_id", "harvested_at", "model.observed",
		"model.requested", "model.verification",
		"receipt.allowance", "receipt.answerer", "receipt.record_location",
		"response.bytes", "response.sha256",
		"response_text", "seat", "state", "status", "trust", "turn", "usage.availability",
		"usage.billing.evidence", "usage.billing.mode", "usage.billing.observed",
		"usage.cache_read", "usage.cache_write", "usage.charged_micros", "usage.input",
		"usage.list_basis", "usage.list_equivalent_micros",
		"usage.output", "usage.provider_billed", "usage.thinking", "verb", "warnings",
	})

	code, stdout, stderr = receiptRun(t, "receipt", "eng_receipt")
	if code != exitOK || stderr != "" {
		t.Fatalf("human peer receipt exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	if !strings.Contains(stdout, "answer      20 bytes, not checked\nsha256      "+got.Response.SHA256) || strings.Contains(stdout, "UNSAFE_PROVIDER_BODY") {
		t.Fatalf("human receipt did not safely render recorded response metadata: %q", stdout)
	}
	if !strings.Contains(stdout, "total       1,540 tokens") {
		t.Fatalf("human receipt lost the seat-specific cost composition label: %q", stdout)
	}
	if !strings.Contains(stdout, "(unconfirmed)") || !strings.Contains(stdout, "not checked") {
		t.Fatalf("human receipt omitted its model verification or trust: %q", stdout)
	}

	code, stdout, stderr = receiptRun(t, "result", "eng_receipt", "--json")
	if code != exitTransactionError || !strings.Contains(stdout, "response blob unreadable") || strings.Contains(stdout, "UNSAFE_PROVIDER_BODY") {
		t.Fatalf("peer result did not exercise the blocked blob root: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
}

func TestReceiptShowsPathFreeSourceAndAttachmentIdentities(t *testing.T) {
	registryRoot, _, _ := resultFixture(t, "eng_receipt_source", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "answer"})
	head := strings.Repeat("a", 40)
	diff := strings.Repeat("b", 64)
	if _, err := registry.Update(registryRoot, "eng_receipt_source", func(row *registry.Row) error {
		row.Source = &registry.Source{Head: &head, Dirty: true, DiffSHA256: diff}
		row.Attachments = []envelope.Attachment{
			{Name: "notes.md", Size: 12, SHA256: strings.Repeat("c", 64)},
			{Name: registryRoot, Size: 7, SHA256: strings.Repeat("d", 64)},
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := receiptRun(t, "receipt", "eng_receipt_source", "--json")
	if code != exitOK || stderr != "" {
		t.Fatalf("receipt JSON exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	var got struct {
		Source struct {
			Head       string `json:"head"`
			Dirty      bool   `json:"dirty"`
			DiffSHA256 string `json:"diff_sha256"`
		} `json:"source"`
		Attachments []struct {
			Name   string `json:"name"`
			SHA256 string `json:"sha256"`
			Bytes  int64  `json:"bytes"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatal(err)
	}
	if got.Source.Head != head || !got.Source.Dirty || got.Source.DiffSHA256 != diff || len(got.Attachments) != 2 || got.Attachments[0].Name != "notes.md" || got.Attachments[0].SHA256 != strings.Repeat("c", 64) || got.Attachments[0].Bytes != 12 || got.Attachments[1].Name != "" || got.Attachments[1].SHA256 != strings.Repeat("d", 64) || got.Attachments[1].Bytes != 7 {
		t.Fatalf("receipt source/attachments=%+v", got)
	}
	if strings.Contains(stdout, registryRoot) {
		t.Fatalf("receipt JSON leaked a local path: %s", stdout)
	}

	code, stdout, stderr = receiptRun(t, "receipt", "eng_receipt_source")
	if code != exitOK || stderr != "" || !strings.Contains(flatText(stdout), "source "+head+" with changes diff sha256 "+diff) || !strings.Contains(flatText(stdout), "attached notes.md 12 bytes "+strings.Repeat("c", 64)) || !strings.Contains(flatText(stdout), "attached file 2 7 bytes "+strings.Repeat("d", 64)) || strings.Contains(stdout, registryRoot) {
		t.Fatalf("receipt text lost identity or leaked local path: exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
}

func TestReceiptJSONProjectsResultMetadataOnly(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	if _, err := (askbudget.Service{}).Admit(context.Background(), registryRoot, askbudget.Request{ID: "eng_projection", Kind: askbudget.KindAsk, Units: 1}, askbudget.Policy{Limit: 24, WindowSeconds: 3600}); err != nil {
		t.Fatalf("create stored ask ticket: %v", err)
	}
	resultFixtureAtRoot(t, root, "eng_projection", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "recorded but not read"})
	resultFixtureAtRoot(t, root, "eng_projection_error", registry.StateError,
		fixtureTurn{turn: 1, status: envelope.StatusError, errMsg: "UNSAFE_PROVIDER_DIAGNOSTIC"})
	resultFixtureAtRoot(t, root, "eng_projection_no_response", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusRefused, errMsg: "UNSAFE_REFUSAL_DIAGNOSTIC"})

	for _, tc := range []struct {
		name                               string
		id                                 string
		receiptCode, resultCode            int
		receiptOnly, resultOnly, differing []string
	}{
		{
			name: "success", id: "eng_projection", receiptCode: exitOK, resultCode: exitOK,
			resultOnly: []string{"response.store", "response.blob_path"},
		},
		{
			name: "provider_error", id: "eng_projection_error", receiptCode: exitOK, resultCode: exitProviderFailed,
			receiptOnly: []string{"error_code"},
			resultOnly:  []string{"error.code", "error.message"},
			differing:   []string{"warnings"},
		},
		{
			name: "no_response", id: "eng_projection_no_response", receiptCode: exitOK, resultCode: exitRefused,
			receiptOnly: []string{"error_code"},
			resultOnly:  []string{"error.code", "error.message"},
			differing:   []string{"warnings"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			receiptCode, receiptText, receiptErr := receiptRun(t, "receipt", tc.id, "--json")
			if receiptCode != tc.receiptCode || receiptErr != "" {
				t.Fatalf("receipt exit=%d stderr=%q stdout=%q", receiptCode, receiptErr, receiptText)
			}
			resultCode, resultText, _ := resultRun(t, tc.id, "--json", "--metadata-only")
			if resultCode != tc.resultCode {
				t.Fatalf("metadata-only result exit=%d stdout=%q", resultCode, resultText)
			}
			assertReceiptProjection(t, receiptText, resultText, tc.receiptOnly, tc.resultOnly, tc.differing)
			if tc.name == "success" {
				var receipt struct {
					Budget *struct {
						Source string `json:"source"`
						Ticket *struct {
							ID string `json:"engagement_id"`
						} `json:"ticket"`
					} `json:"budget"`
				}
				if err := json.Unmarshal([]byte(receiptText), &receipt); err != nil {
					t.Fatal(err)
				}
				if receipt.Budget == nil || receipt.Budget.Source != "stored_ticket" || receipt.Budget.Ticket == nil || receipt.Budget.Ticket.ID != tc.id {
					t.Fatalf("receipt did not project stored ask ticket: %+v", receipt.Budget)
				}
			}
		})
	}
}

func receiptJSONPaths(t *testing.T, text string) map[string]json.RawMessage {
	t.Helper()
	var root map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &root); err != nil {
		t.Fatalf("decode JSON: %v\n%s", err, text)
	}
	out := map[string]json.RawMessage{}
	var visit func(string, map[string]json.RawMessage)
	visit = func(prefix string, object map[string]json.RawMessage) {
		for key, value := range object {
			path := key
			if prefix != "" {
				path = prefix + "." + key
			}
			var child map[string]json.RawMessage
			if json.Unmarshal(value, &child) == nil && child != nil {
				visit(path, child)
				continue
			}
			out[path] = value
		}
	}
	visit("", root)
	return out
}

// assertReceiptJSONKeySet is deliberately an exact wire-shape golden. Receipt
// embeds Output for canonical construction, so a future Output field is unsafe
// by default until this list makes its receipt eligibility an explicit choice.
func assertReceiptJSONKeySet(t *testing.T, text string, want []string) {
	t.Helper()
	paths := receiptJSONPaths(t, text)
	got := make([]string, 0, len(paths))
	for path := range paths {
		got = append(got, path)
	}
	sort.Strings(got)
	sort.Strings(want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("receipt JSON keys = %v, want exact safe projection %v", got, want)
	}
}

func assertReceiptProjection(t *testing.T, receiptText, resultText string, receiptOnly, resultOnly, differing []string) {
	t.Helper()
	receiptPaths := receiptJSONPaths(t, receiptText)
	resultPaths := receiptJSONPaths(t, resultText)
	for _, path := range receiptOnly {
		if _, present := receiptPaths[path]; !present {
			t.Fatalf("expected receipt-only safety field %q: %s", path, receiptText)
		}
		delete(receiptPaths, path)
	}
	for _, path := range resultOnly {
		if _, present := resultPaths[path]; !present {
			t.Fatalf("expected result-only unsafe field %q: %s", path, resultText)
		}
		delete(resultPaths, path)
	}
	for _, path := range differing {
		if _, present := receiptPaths[path]; !present {
			t.Fatalf("expected receipt value that differs for safety at %q: %s", path, receiptText)
		}
		if _, present := resultPaths[path]; !present {
			t.Fatalf("expected result value that differs for safety at %q: %s", path, resultText)
		}
		if path == "warnings" {
			assertWarningSubset(t, receiptPaths[path], resultPaths[path])
		}
		delete(receiptPaths, path)
		delete(resultPaths, path)
	}
	if !reflect.DeepEqual(receiptPaths, resultPaths) {
		t.Fatalf("receipt keys/values differ from metadata-only result beyond safety projection\nreceipt=%s\nresult=%s", receiptText, resultText)
	}
}

func assertWarningSubset(t *testing.T, receiptRaw, resultRaw json.RawMessage) {
	t.Helper()
	var receiptWarnings, resultWarnings []string
	if err := json.Unmarshal(receiptRaw, &receiptWarnings); err != nil {
		t.Fatalf("receipt warnings are not a string array: %v (%s)", err, receiptRaw)
	}
	if err := json.Unmarshal(resultRaw, &resultWarnings); err != nil {
		t.Fatalf("result warnings are not a string array: %v (%s)", err, resultRaw)
	}
	available := make(map[string]int, len(resultWarnings))
	for _, warning := range resultWarnings {
		available[warning]++
	}
	for _, warning := range receiptWarnings {
		if available[warning] == 0 {
			t.Fatalf("receipt warning %q is not present in metadata-only result warnings %v", warning, resultWarnings)
		}
		available[warning]--
	}
}

func TestReceiptDoesNotFabricateAnInFlightEnvelope(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	envelopeRoot := filepath.Join(root, "envelopes")
	if err := registry.Create(registryRoot, statusTestRow("eng_receipt_in_flight", registry.StateInvoking)); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEER_ENVELOPE_ROOT", envelopeRoot)
	t.Setenv("PEER_BLOB_ROOT", filepath.Join(root, "blobs"))

	code, stdout, stderr := receiptRun(t, "receipt", "eng_receipt_in_flight", "--json")
	if code != exitTransactionError || stderr == "" || strings.Contains(stdout, `"status"`) {
		t.Fatalf("receipt fabricated an in-flight envelope: exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, _, resultErr := resultRun(t, "eng_receipt_in_flight", "--json", "--metadata-only")
	if code != exitTransactionError || !strings.Contains(resultErr, "is still running") {
		t.Fatalf("metadata-only result did not retain in-flight refusal: exit=%d stderr=%q", code, resultErr)
	}
}

func TestResultJSONPreservesEmptyResponseLocators(t *testing.T) {
	_, envelopeRoot, _ := resultFixture(t, "eng_empty_locators", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "response remains readable from the canonical root"})
	env, err := envelope.ReadTurn(envelopeRoot, "eng_empty_locators", 1)
	if err != nil {
		t.Fatal(err)
	}
	env.Response.Store, env.Response.BlobPath = "", ""
	if _, _, err = envelope.Store(envelopeRoot, env); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := resultRun(t, "eng_empty_locators", "--json")
	if code != exitOK || stderr == "" {
		t.Fatalf("result exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	var got struct {
		Response map[string]json.RawMessage `json:"response"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("decode result JSON: %v\n%s", err, stdout)
	}
	for _, field := range []string{"store", "blob_path"} {
		raw, present := got.Response[field]
		if !present || string(raw) != `""` {
			t.Fatalf("result --json omitted empty response.%s: %s", field, stdout)
		}
	}
}

func TestReceiptUnknownEngagementFails(t *testing.T) {
	resultFixture(t, "eng_real", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "x"})

	code, stdout, stderr := receiptRun(t, "receipt", "eng_nope")
	if code != exitTransactionError || stdout != "" || !strings.Contains(stderr, "receipt unavailable") {
		t.Fatalf("human unknown receipt exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}

	code, stdout, stderr = receiptRun(t, "receipt", "eng_nope", "--json")
	if code != exitTransactionError || stderr == "" {
		t.Fatalf("JSON unknown receipt exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	var got struct {
		Kind         string `json:"kind"`
		EngagementID string `json:"engagement_id"`
		Error        struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("unknown receipt JSON is malformed: %v\n%s", err, stdout)
	}
	if got.Kind != "cli_error" || got.Error.Code != "transaction_failed" || got.EngagementID != "eng_nope" {
		t.Fatalf("unknown receipt JSON=%s, want cli_error transaction_failed for eng_nope", stdout)
	}
}

func TestReceiptHumanOutputExcludesProviderDiagnostics(t *testing.T) {
	resultFixture(t, "eng_receipt_error", registry.StateError,
		fixtureTurn{turn: 1, status: envelope.StatusError, errMsg: "UNSAFE_PROVIDER_DIAGNOSTIC"})

	code, stdout, stderr := receiptRun(t, "receipt", "eng_receipt_error")
	if code != exitOK || stderr != "" {
		t.Fatalf("peer receipt exit=%d stderr=%q", code, stderr)
	}
	if !strings.Contains(stdout, " failed ") || !strings.Contains(stdout, "error       provider_failed") || strings.Contains(stdout, "UNSAFE_PROVIDER_DIAGNOSTIC") {
		t.Fatalf("human receipt did not safely render terminal metadata: %q", stdout)
	}

	code, stdout, stderr = receiptRun(t, "receipt", "eng_receipt_error", "--json")
	if code != exitOK || stderr != "" {
		t.Fatalf("JSON peer receipt exit=%d stderr=%q stdout=%q", code, stderr, stdout)
	}
	var receipt map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stdout), &receipt); err != nil {
		t.Fatalf("JSON receipt stdout is not JSON: %v\n%s", err, stdout)
	}
	var errorCode string
	if err := json.Unmarshal(receipt["error_code"], &errorCode); err != nil || errorCode != "provider_failed" {
		t.Fatalf("JSON receipt omitted safe provider failure code: %v %#v", err, receipt)
	}
	if strings.Contains(stdout, "UNSAFE_PROVIDER_DIAGNOSTIC") {
		t.Fatalf("JSON receipt leaked provider diagnostic: %q", stdout)
	}
}
