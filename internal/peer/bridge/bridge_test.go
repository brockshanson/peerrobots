package bridge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func validCapabilityDoc() CapabilityDoc {
	return CapabilityDoc{
		BridgeCapabilityVersion: "1.0.0",
		BridgeContractVersion:   ContractVersion,
		Host:                    Host{ID: "claude-code", Version: "2.1.34"},
		Capabilities:            Capabilities{InlineResult: true, MCP: true},
		Tools: []Tool{
			{Name: "peer_ask", Intent: IntentConsult, Effect: EffectEngage, NativeAlias: "/peer:ask"},
			{Name: "peer_hire", Intent: IntentDelegate, Effect: EffectLedger},
			{Name: "peer_status", Intent: IntentObserve, Effect: EffectRead},
			{Name: "peer_steer", Intent: IntentSteer, Effect: EffectEngage},
			{Name: "peer_harvest", Intent: IntentHarvest, Effect: EffectRead},
		},
	}
}

func TestCapabilityDocValidates(t *testing.T) {
	d := validCapabilityDoc()
	if err := d.Validate(); err != nil {
		t.Fatalf("valid document rejected: %v", err)
	}
	if !d.MeetsFloor() {
		t.Fatal("document with consult + inline_result must meet the floor")
	}
}

func TestCapabilityDocRejectsEffectRelabel(t *testing.T) {
	d := validCapabilityDoc()
	d.Tools[1].Effect = EffectEngage
	err := d.Validate()
	if err == nil || !strings.Contains(err.Error(), "relabel") {
		t.Fatalf("expected a relabel error, got %v", err)
	}
}

func TestCapabilityDocRejectsUnknownIntentAndBadName(t *testing.T) {
	d := validCapabilityDoc()
	d.Tools[0].Intent = "summon"
	if err := d.Validate(); err == nil {
		t.Fatal("unknown intent accepted")
	}
	d = validCapabilityDoc()
	d.Tools[0].Name = "ask"
	if err := d.Validate(); err == nil {
		t.Fatal("tool name outside peer_* accepted")
	}
}

func TestCapabilityDocSeatsUseTheOpenNamePattern(t *testing.T) {
	d := validCapabilityDoc()
	d.Seats = []string{"codex", "fourth-seat"}
	if err := d.Validate(); err != nil {
		t.Fatalf("open seat name rejected: %v", err)
	}
	for _, bad := range []string{"Fourth", "fourth_seat", "4th-seat"} {
		d.Seats = []string{bad}
		if err := d.Validate(); err == nil {
			t.Fatalf("invalid seat name %q accepted", bad)
		}
	}
	d.Seats = []string{"fourth-seat", "fourth-seat"}
	if err := d.Validate(); err == nil {
		t.Fatal("duplicate seat accepted")
	}
}

func TestFloorIsTheHonestButUselessGuard(t *testing.T) {
	d := validCapabilityDoc()
	d.Capabilities.InlineResult = false
	if d.MeetsFloor() {
		t.Fatal("no inline_result must fail the floor")
	}
	d = validCapabilityDoc()
	d.Tools = []Tool{{Name: "peer_status", Intent: IntentObserve, Effect: EffectRead}}
	if d.MeetsFloor() {
		t.Fatal("no consult tool must fail the floor")
	}
}

func validReceipt() Receipt {
	obs := "gpt-5.6-terra"
	return Receipt{
		ReceiptVersion: ReceiptVersion,
		EngagementID:   "eng_01hzy8v2q3r4s5t6v7w8x9y0za",
		Name:           "bridge-parity-fixture",
		Intent:         IntentDelegate,
		Verb:           "hire",
		Seat:           "codex",
		Status:         envelope.StatusSuccess,
		BeadID:         "sample0044",
		Artifacts: []Artifact{{
			SHA256:   strings.Repeat("ab", 32),
			Kind:     "response",
			BlobPath: "sha256/" + strings.Repeat("ab", 32) + ".raw",
		}},
		Model:     Model{Requested: "gpt-5.6-terra", Observed: &obs, Verification: "observed"},
		StartedAt: "2026-08-19T17:00:04Z",
		EndedAt:   "2026-08-19T17:06:41Z",
		Host:      Host{ID: "claude-code", Version: "2.1.34"},
	}
}

func TestReceiptValidateCrossFieldRules(t *testing.T) {
	r0 := validReceipt()
	if err := r0.Validate(); err != nil {
		t.Fatalf("valid receipt rejected: %v", err)
	}

	r := validReceipt()
	r.TerminalReason = "provider_failed"
	if err := r.Validate(); err == nil {
		t.Fatal("success receipt with terminal_reason accepted")
	}

	r = validReceipt()
	r.Status = envelope.StatusError
	if err := r.Validate(); err == nil {
		t.Fatal("error receipt without terminal_reason accepted")
	}

	r = validReceipt()
	r.Status = envelope.StatusError
	r.TerminalReason = "Provider Error: boom!"
	if err := r.Validate(); err == nil {
		t.Fatal("prose terminal_reason accepted")
	}

	r = validReceipt()
	r.Status = envelope.StatusRefused
	r.TerminalReason = "fence_violation"
	if err := r.Validate(); err != nil {
		t.Fatalf("refused receipt with code terminal_reason rejected: %v", err)
	}

	r = validReceipt()
	r.Intent = IntentConsult
	if err := r.Validate(); err == nil {
		t.Fatal("consult receipt accepted — only delegate/harvest emit receipts in v1")
	}

	r = validReceipt()
	r.Verb = "ask"
	if err := r.Validate(); err == nil {
		t.Fatal("delegate receipt with verb ask accepted")
	}

	r = validReceipt()
	r.Artifacts[0].Kind = "screenshot"
	if err := r.Validate(); err == nil {
		t.Fatal("artifact kind outside the closed set accepted")
	}

	r = validReceipt()
	r.Model.Verification = "unverified"
	if err := r.Validate(); err == nil {
		t.Fatal("observed model under verification=unverified accepted")
	}

	r = validReceipt()
	r.Status = envelope.StatusRefused
	r.TerminalReason = "fence_violation"
	r.Artifacts = nil
	if err := r.Validate(); err != nil {
		t.Fatalf("refused receipt with no artifacts rejected: %v", err)
	}
}

func TestInlineResultValidate(t *testing.T) {
	ir := InlineResult{
		InlineResultVersion: InlineResultVersion,
		EngagementID:        "eng_01hzy8v2q3r4s5t6v7w8x9y0za",
		Seat:                "gemini",
		Model:               Model{Requested: "gemini-3.5-flash-medium", Verification: "unverified"},
		Body:                "the answer",
	}
	if err := ir.Validate(); err != nil {
		t.Fatalf("valid inline result rejected: %v", err)
	}
	ir.DelegationID = "dlg_01hzy8v2q3r4s5t6v7w8x9y0zb"
	if err := ir.Validate(); err != nil {
		t.Fatalf("inline result with delegation_id rejected: %v", err)
	}
	ir.DelegationID = "eng_01hzy8v2q3r4s5t6v7w8x9y0zb"
	if err := ir.Validate(); err == nil {
		t.Fatal("an eng_ handle accepted as delegation_id")
	}
	ir.DelegationID = ""
	ir.Model.Verification = "verified"
	if err := ir.Validate(); err == nil {
		t.Fatal(`verification "verified" accepted — the envelope token is "observed"`)
	}
}

func TestReceiptValidateUsageMatchesCanonicalSchema(t *testing.T) {
	reported := loadReceipt(t, "claude.json")
	if err := reported.Validate(); err != nil {
		t.Fatalf("complete reported fixture rejected: %v", err)
	}

	unreported := loadReceipt(t, "codex.json")
	if err := unreported.Validate(); err != nil {
		t.Fatalf("honestly unreported fixture rejected: %v", err)
	}

	input, output := int64(11), int64(7)
	for _, tc := range []struct {
		name  string
		usage *envelope.Usage
		want  string
	}{
		{
			name:  "reported-missing-input",
			usage: &envelope.Usage{Availability: envelope.UsageReported, Output: &output},
			want:  "reported usage is missing input count",
		},
		{
			name:  "reported-missing-output",
			usage: &envelope.Usage{Availability: envelope.UsageReported, Input: &input},
			want:  "reported usage is missing output count",
		},
		{
			name:  "reported-missing-both-counts",
			usage: &envelope.Usage{Availability: envelope.UsageReported},
			want:  "reported usage is missing input and output counts",
		},
		{
			name:  "reported-negative-counter",
			usage: &envelope.Usage{Availability: envelope.UsageReported, Input: int64Ptr(-1), Output: &output},
			want:  "reported usage input count -1 must not be negative",
		},
		{
			name:  "unreported-counter-would-contradict-the-honest-unknown-state",
			usage: &envelope.Usage{Availability: envelope.UsageUnreported, Input: &input},
			want:  "unreported usage requires input to be null",
		},
		{
			name:  "unknown-availability",
			usage: &envelope.Usage{Availability: "estimated", Input: &input, Output: &output},
			want:  `usage: availability "estimated" outside the closed set`,
		},
		{
			name:  "capture-failed-is-an-honest-unknown",
			usage: usagePtr(envelope.CaptureFailedUsage()),
		},
		{
			name:  "usage-absent-is-allowed-by-the-optional-receipt-field",
			usage: nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := validReceipt()
			r.Usage = tc.usage
			err := r.Validate()
			if tc.want == "" {
				if err != nil {
					t.Fatalf("valid usage rejected: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate() error = %v, want message containing %q", err, tc.want)
			}
		})
	}
}

func TestInlineResultValidateUsageMatchesCanonicalSchema(t *testing.T) {
	input, output := int64(11), int64(7)
	for _, tc := range []struct {
		name  string
		usage *envelope.Usage
		want  string
	}{
		{
			name:  "reported-complete",
			usage: &envelope.Usage{Availability: envelope.UsageReported, Input: &input, Output: &output},
		},
		{
			name:  "reported-missing-input",
			usage: &envelope.Usage{Availability: envelope.UsageReported, Output: &output},
			want:  "reported usage is missing input count",
		},
		{
			name:  "reported-missing-output",
			usage: &envelope.Usage{Availability: envelope.UsageReported, Input: &input},
			want:  "reported usage is missing output count",
		},
		{
			name:  "reported-missing-both-counts",
			usage: &envelope.Usage{Availability: envelope.UsageReported},
			want:  "reported usage is missing input and output counts",
		},
		{
			name:  "reported-negative-counter",
			usage: &envelope.Usage{Availability: envelope.UsageReported, Input: int64Ptr(-1), Output: &output},
			want:  "reported usage input count -1 must not be negative",
		},
		{
			name:  "unreported",
			usage: usagePtr(envelope.UnreportedUsage()),
		},
		{
			name:  "unreported-counter-would-contradict-the-honest-unknown-state",
			usage: &envelope.Usage{Availability: envelope.UsageUnreported, Input: &input},
			want:  "unreported usage requires input to be null",
		},
		{
			name:  "capture-failed",
			usage: usagePtr(envelope.CaptureFailedUsage()),
		},
		{
			name:  "unknown-availability",
			usage: &envelope.Usage{Availability: "estimated", Input: &input, Output: &output},
			want:  `usage: availability "estimated" outside the closed set`,
		},
		{
			name:  "usage-absent-is-allowed-by-the-optional-inline-field",
			usage: nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ir := InlineResult{
				InlineResultVersion: InlineResultVersion,
				EngagementID:        "eng_01hzy8v2q3r4s5t6v7w8x9y0za",
				Seat:                "gemini",
				Model:               Model{Requested: "gemini-3.5-flash-medium", Verification: "unverified"},
				Usage:               tc.usage,
				Body:                "the answer",
			}
			err := ir.Validate()
			if tc.want == "" {
				if err != nil {
					t.Fatalf("valid usage rejected: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate() error = %v, want message containing %q", err, tc.want)
			}
		})
	}
}

func TestReceiptValidateUsageAfterJSONDecode(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("testdata", "receipts", "claude.json"))
	if err != nil {
		t.Fatalf("read Claude receipt fixture: %v", err)
	}

	for _, tc := range []struct {
		name   string
		remove []string
		want   string
	}{
		{
			name:   "reported-missing-input",
			remove: []string{"input"},
			want:   "reported usage is missing input count",
		},
		{
			name:   "reported-missing-output",
			remove: []string{"output"},
			want:   "reported usage is missing output count",
		},
		{
			name:   "reported-missing-both-counts",
			remove: []string{"input", "output"},
			want:   "reported usage is missing input and output counts",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var wire map[string]any
			if err := json.Unmarshal(fixture, &wire); err != nil {
				t.Fatalf("decode Claude receipt fixture: %v", err)
			}
			usage, ok := wire["usage"].(map[string]any)
			if !ok {
				t.Fatal("Claude receipt fixture usage is not an object")
			}
			for _, field := range tc.remove {
				delete(usage, field)
			}
			data, err := json.Marshal(wire)
			if err != nil {
				t.Fatalf("encode altered receipt fixture: %v", err)
			}

			var receipt Receipt
			if err := json.Unmarshal(data, &receipt); err != nil {
				t.Fatalf("unmarshal altered receipt: %v", err)
			}
			err = receipt.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate() error = %v, want message containing %q", err, tc.want)
			}
		})
	}
}

func TestInlineResultValidateUsageAfterJSONDecode(t *testing.T) {
	const rawInlineResult = `{
		"inline_result_version":"1.0.0",
		"engagement_id":"eng_01hzy8v2q3r4s5t6v7w8x9y0za",
		"seat":"gemini",
		"model":{"requested":"gemini-3.5-flash-medium","observed":null,"verification":"unverified"},
		"usage":{"availability":"reported","input":11,"output":7},
		"body":"the answer"
	}`

	for _, tc := range []struct {
		name   string
		remove []string
		want   string
	}{
		{
			name:   "reported-missing-input",
			remove: []string{"input"},
			want:   "reported usage is missing input count",
		},
		{
			name:   "reported-missing-output",
			remove: []string{"output"},
			want:   "reported usage is missing output count",
		},
		{
			name:   "reported-missing-both-counts",
			remove: []string{"input", "output"},
			want:   "reported usage is missing input and output counts",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var wire map[string]any
			if err := json.Unmarshal([]byte(rawInlineResult), &wire); err != nil {
				t.Fatalf("decode inline result JSON: %v", err)
			}
			usage, ok := wire["usage"].(map[string]any)
			if !ok {
				t.Fatal("inline result usage is not an object")
			}
			for _, field := range tc.remove {
				delete(usage, field)
			}
			data, err := json.Marshal(wire)
			if err != nil {
				t.Fatalf("encode altered inline result: %v", err)
			}

			var result InlineResult
			if err := json.Unmarshal(data, &result); err != nil {
				t.Fatalf("unmarshal altered inline result: %v", err)
			}
			err = result.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate() error = %v, want message containing %q", err, tc.want)
			}
		})
	}
}

func TestReceiptValidateUsageNullAfterJSONDecodeCharacterization(t *testing.T) {
	data, err := json.Marshal(validReceipt())
	if err != nil {
		t.Fatalf("marshal valid receipt: %v", err)
	}

	var wire map[string]any
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatalf("decode valid receipt JSON: %v", err)
	}
	wire["usage"] = nil
	data, err = json.Marshal(wire)
	if err != nil {
		t.Fatalf("encode receipt with explicit null usage: %v", err)
	}

	var receipt Receipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		t.Fatalf("unmarshal receipt with explicit null usage: %v", err)
	}
	if receipt.Usage != nil {
		t.Fatalf("usage decoded as %#v, want nil from JSON null", receipt.Usage)
	}
	if err := receipt.Validate(); err != nil {
		t.Fatalf("Validate() error = %v, want success for documented null/absent conflation", err)
	}
}

func TestReceiptUsageWireShape(t *testing.T) {
	for _, tc := range []struct {
		name      string
		usage     *envelope.Usage
		wantUsage bool
	}{
		{name: "unreported", usage: usagePtr(envelope.UnreportedUsage()), wantUsage: true},
		{name: "capture-failed", usage: usagePtr(envelope.CaptureFailedUsage()), wantUsage: true},
		{name: "absent", usage: nil, wantUsage: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := validReceipt()
			r.Usage = tc.usage
			data, err := json.Marshal(r)
			if err != nil {
				t.Fatalf("marshal receipt: %v", err)
			}
			var wire map[string]any
			if err := json.Unmarshal(data, &wire); err != nil {
				t.Fatalf("decode receipt JSON: %v", err)
			}
			value, present := wire["usage"]
			if present != tc.wantUsage {
				t.Fatalf("wire usage present = %t, want %t; JSON: %s", present, tc.wantUsage, data)
			}
			if !tc.wantUsage {
				return
			}
			usage, ok := value.(map[string]any)
			if !ok {
				t.Fatalf("wire usage = %#v, want object", value)
			}
			for _, field := range []string{"input", "output", "thinking", "cache_read", "cache_write", "charged_micros", "list_equivalent_micros", "list_basis"} {
				actual, exists := usage[field]
				if !exists || actual != nil {
					t.Errorf("wire usage.%s = %#v (present=%t), want explicit null", field, actual, exists)
				}
			}
		})
	}
}

func usagePtr(usage envelope.Usage) *envelope.Usage { return &usage }

func int64Ptr(value int64) *int64 { return &value }

func TestValidateRejectsAMalformedPayloadDigest(t *testing.T) {
	doc := CapabilityDoc{
		BridgeCapabilityVersion: "1.0.0",
		BridgeContractVersion:   "1.0.0",
		Host:                    Host{ID: "claude-code", Version: "x"},
		Capabilities:            Capabilities{InlineResult: true},
		Tools:                   []Tool{{Name: "peer_ask", Intent: IntentConsult, Effect: EffectEngage}},
	}
	if err := doc.Validate(); err != nil {
		t.Fatalf("no digest is valid (pre-sample0043 documents): %v", err)
	}
	doc.PayloadDigest = "sha256:" + strings.Repeat("a", 64)
	if err := doc.Validate(); err != nil {
		t.Fatalf("well-formed digest rejected: %v", err)
	}
	for _, bad := range []string{"aaaa", "sha256:XYZ", "md5:" + strings.Repeat("a", 32), "sha256:" + strings.Repeat("A", 64)} {
		doc.PayloadDigest = bad
		if err := doc.Validate(); err == nil {
			t.Errorf("payload_digest %q accepted; schemas/bridge-capability.v1.json requires sha256:<64 lowercase hex>", bad)
		}
	}
}

func TestReceiptValidateDelegationID(t *testing.T) {
	r := validReceipt()
	r.DelegationID = "dlg_01hzy8v2q3r4s5t6v7w8x9y0zb"
	if err := r.Validate(); err != nil {
		t.Fatalf("receipt with delegation_id rejected: %v", err)
	}
	r.DelegationID = "eng_01hzy8v2q3r4s5t6v7w8x9y0zb"
	if err := r.Validate(); err == nil {
		t.Fatal("an eng_ handle accepted as delegation_id")
	}
}
