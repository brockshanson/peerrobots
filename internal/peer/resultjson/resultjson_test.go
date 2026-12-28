package resultjson

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/seats"
)

func TestReceiptForSeatNamesKnownProvidersWithoutGuessingAccounts(t *testing.T) {
	for _, tc := range []struct {
		seat, want string
	}{
		{"codex", "OpenAI Codex; account: unknown; plan: unknown"},
		{"gemini", "Google Gemini; account: unknown; plan: unknown"},
		{"claude", "Anthropic Claude; account: unknown; plan: unknown"},
		{"copilot", "GitHub Copilot; account: unknown; plan: unknown"},
		{"unrecognised", "unknown; account: unknown; plan: unknown"},
	} {
		t.Run(tc.seat, func(t *testing.T) {
			if got := ReceiptForSeat(tc.seat).Answerer; got != tc.want {
				t.Fatalf("answerer = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestEveryRegisteredSeatHasAnAttributedReceipt(t *testing.T) {
	for _, seat := range seats.Default() {
		if got := ReceiptForSeat(seat.Name).Answerer; got == "unknown; account: unknown; plan: unknown" {
			t.Errorf("registered seat %q has no receipt attribution", seat.Name)
		}
	}
}

func TestHonorSummaryNormalizesEmptyReasonsAndBoundsDetail(t *testing.T) {
	detail := strings.Repeat("x", maxFenceDetailLength+1)
	profile := fence.Profile{
		fence.SlatFS: {
			Mode:        fence.ModeUnknown,
			Enforcement: fence.Honor,
		},
		fence.SlatNet: {
			Mode:        "restricted",
			Enforcement: fence.Honor,
			Detail:      &detail,
		},
	}
	summary := HonorSummary(profile)
	if summary == nil || len(summary.Honor) != 1 {
		t.Fatalf("honor summary = %#v, want only the requested net slat", summary)
	}
	got := summary.Honor[0]
	if got.Slat != fence.SlatNet || got.HonorReason != fence.ReasonUnset || got.Detail == nil || len(*got.Detail) != maxFenceDetailLength {
		t.Fatalf("honor slat = %#v", got)
	}
	out := Output{}
	out.Finish(&envelope.Envelope{Fence: profile})
	if len(out.Warnings) != 1 || !strings.Contains(out.Warnings[0], "fence limit not enforced: net reason=unset") {
		t.Fatalf("honor warning = %#v", out.Warnings)
	}
	if empty := boundedDetail(ptr("")); empty != nil {
		t.Fatalf("empty detail = %q, want omitted", *empty)
	}
}

func ptr(value string) *string { return &value }

func TestBaseReceiptDistinguishesCapturedAndUncapturedTurns(t *testing.T) {
	row := &registry.Row{Verb: "ask", State: registry.StateIdle}
	captured := Base("eng_test", row, &envelope.Envelope{Seat: "codex", Response: &envelope.Response{}}, 1, false)
	if captured.Receipt.Answerer != "OpenAI Codex; account: unknown; plan: unknown" {
		t.Fatalf("captured receipt = %#v", captured.Receipt)
	}
	uncaptured := Base("eng_test", row, &envelope.Envelope{Seat: "codex"}, 1, false)
	if uncaptured.Receipt.Answerer != "No answer was captured." {
		t.Fatalf("uncaptured receipt names an answerer: %#v", uncaptured.Receipt)
	}
}

func TestBaseProjectsSeatIdentityAndRedactedVendorLogOntoResultWire(t *testing.T) {
	sha := strings.Repeat("a", 64)
	version := "0.175.0"
	logSHA := strings.Repeat("b", 64)
	env := &envelope.Envelope{
		Seat: "codex", DriverTier: "process", SeatSHA256: &sha, SeatVersion: &version, AuthSource: "codex_home_login",
		VendorLog: &envelope.VendorLog{SHA256: logSHA, Store: "peerrobots-blobs", BlobPath: ".peerrobots/blobs/sha256/" + logSHA + ".raw", Bytes: 42},
	}
	raw, err := json.Marshal(Base("eng_test", &registry.Row{Verb: "ask", State: registry.StateIdle}, env, 1, false))
	if err != nil {
		t.Fatalf("marshal result wire: %v", err)
	}
	var wire map[string]interface{}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("decode result wire: %v", err)
	}
	if wire["driver_tier"] != "process" || wire["seat_sha256"] != sha || wire["seat_version"] != version || wire["auth_source"] != "codex_home_login" {
		t.Fatalf("seat identity wire = %s", raw)
	}
	log, ok := wire["vendor_log"].(map[string]interface{})
	if !ok || log["sha256"] != logSHA || log["bytes"] != float64(42) {
		t.Fatalf("vendor log wire = %s", raw)
	}
}

func TestBaseOmitsUnavailableSeatIdentityFromHistoricalEnvelope(t *testing.T) {
	raw, err := json.Marshal(Base("eng_test", &registry.Row{Verb: "ask", State: registry.StateIdle}, &envelope.Envelope{Seat: "codex"}, 1, false))
	if err != nil {
		t.Fatalf("marshal historical result wire: %v", err)
	}
	var wire map[string]interface{}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatalf("decode historical result wire: %v", err)
	}
	for _, key := range []string{"driver_tier", "seat_sha256", "seat_version", "auth_source"} {
		if _, present := wire[key]; present {
			t.Fatalf("historical result wire fabricated %s: %s", key, raw)
		}
	}
}

func TestSafeMetadataKeepsVendorLogIdentityWithoutLocalLocator(t *testing.T) {
	out := Output{VendorLog: &envelope.VendorLog{
		SHA256:   strings.Repeat("b", 64),
		Store:    "peerrobots-blobs",
		BlobPath: ".peerrobots/blobs/sha256/private.raw",
		Bytes:    42,
	}}
	data, err := json.Marshal(SafeMetadata(out))
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatal(err)
	}
	log, ok := wire["vendor_log"].(map[string]any)
	if !ok || log["sha256"] != strings.Repeat("b", 64) || log["bytes"] != float64(42) {
		t.Fatalf("vendor log receipt = %s", data)
	}
	if _, leaked := log["store"]; leaked {
		t.Fatalf("vendor log receipt leaks store: %s", data)
	}
	if _, leaked := log["blob_path"]; leaked {
		t.Fatalf("vendor log receipt leaks blob path: %s", data)
	}
}

func TestSafeMetadataProjectsOnlySafeResponseAndDiagnostics(t *testing.T) {
	seatSHA := strings.Repeat("a", 64)
	seatVersion := "0.175.0"
	out := Output{
		SeatSHA256:  &seatSHA,
		SeatVersion: &seatVersion,
		AuthSource:  "env_api_key",
		Response: &Response{
			SHA256:   "digest",
			Store:    "local-store",
			BlobPath: "/private/provider-response",
			Bytes:    42,
		},
		Error: &envelope.Error{Code: "provider_failed", Message: "provider-authored diagnostic"},
		Warnings: []string{
			"provider_authored warning upstream: provider-authored warning",
			"peer refused seat_unavailable: detail a receipt leaves out",
			"recorded warning: digest has not been read",
		},
	}

	receipt := SafeMetadata(out)
	if receipt.Response == nil || receipt.Response.SHA256 != "digest" || receipt.Response.Bytes != 42 {
		t.Fatalf("safe response = %#v", receipt.Response)
	}
	if receipt.Output.Response != nil {
		t.Fatalf("receipt retained unsafe response locator: %#v", receipt.Output.Response)
	}
	if receipt.Output.Error != nil || receipt.ErrorCode != "provider_failed" {
		t.Fatalf("receipt error projection = error:%#v code:%q", receipt.Output.Error, receipt.ErrorCode)
	}
	if len(receipt.Warnings) != 1 || receipt.Warnings[0] != "recorded warning: digest has not been read" {
		t.Fatalf("receipt warnings = %#v", receipt.Warnings)
	}
	data, err := json.Marshal(receipt)
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]any
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatal(err)
	}
	if wire["seat_sha256"] != seatSHA || wire["seat_version"] != seatVersion || wire["auth_source"] != "env_api_key" {
		t.Fatalf("receipt discarded observed seat identity: %s", data)
	}
}
