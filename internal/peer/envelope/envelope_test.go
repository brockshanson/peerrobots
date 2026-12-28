package envelope

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func strPtr(s string) *string { return &s }

func baseSuccessEnvelope() *Envelope {
	return &Envelope{
		EnvelopeVersion: Version,
		EngagementID:    "eng_test",
		Turn:            1,
		Seat:            "codex",
		DriverTier:      "process",
		Status:          StatusSuccess,
		Continuation:    NoneContinuation(),
		Model:           UnverifiedModel("gpt-5.6-terra"),
		Usage:           UnreportedUsage(),
		Response:        &Response{SHA256: strings.Repeat("0", 64), Store: "test", BlobPath: "blob", Bytes: 4},
		StartedAt:       "2026-08-09T00:00:00Z",
		EndedAt:         "2026-08-09T00:00:01Z",
	}
}

func TestValidate_NoneContinuation_Valid(t *testing.T) {
	e := baseSuccessEnvelope()
	e.Continuation = NoneContinuation()
	if err := e.Validate(); err != nil {
		t.Fatalf("expected NoneContinuation to validate, got: %v", err)
	}
}

func TestMarshalJSON_OmitsUnavailableSeatIdentity(t *testing.T) {
	data, err := json.Marshal(baseSuccessEnvelope())
	if err != nil {
		t.Fatal(err)
	}
	var wire map[string]interface{}
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"seat_sha256", "seat_version", "auth_source"} {
		if _, present := wire[key]; present {
			t.Fatalf("historical envelope fabricated %s: %s", key, data)
		}
	}
}

func TestStoreIfAbsent_FirstWriterWins(t *testing.T) {
	root := t.TempDir()
	first := baseSuccessEnvelope()
	path, _, stored, err := StoreIfAbsent(root, first)
	if err != nil || !stored {
		t.Fatalf("first StoreIfAbsent stored=%t err=%v", stored, err)
	}
	second := *first
	second.Model = UnverifiedModel("different-model")
	_, _, stored, err = StoreIfAbsent(root, &second)
	if err != nil {
		t.Fatalf("second StoreIfAbsent: %v", err)
	}
	if stored {
		t.Fatal("second StoreIfAbsent replaced the first receipt")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read first receipt: %v", err)
	}
	if !strings.Contains(string(data), "gpt-5.6-terra") || strings.Contains(string(data), "different-model") {
		t.Fatalf("first receipt was replaced: %s", data)
	}
}

func TestValidate_ValidNonNoneContinuation(t *testing.T) {
	for _, kind := range []string{"thread", "conversation", "session"} {
		for _, scope := range []ContinuationScope{ScopeAnySession, ScopeOwningSession} {
			e := baseSuccessEnvelope()
			e.Continuation = Continuation{Kind: kind, ID: strPtr("handle-1"), Scope: scope}
			if err := e.Validate(); err != nil {
				t.Fatalf("expected kind=%q scope=%q to validate, got: %v", kind, scope, err)
			}
		}
	}
}

func TestValidate_SessionDriverTierRestrictsContinuationKind(t *testing.T) {
	tests := []struct {
		name         string
		continuation Continuation
		wantErr      string
	}{
		{
			name:         "session continuation is valid",
			continuation: Continuation{Kind: "session", ID: strPtr("session-1"), Scope: ScopeAnySession},
		},
		{
			name:         "none continuation is valid",
			continuation: NoneContinuation(),
		},
		{
			name:         "thread continuation is invalid",
			continuation: Continuation{Kind: "thread", ID: strPtr("thread-1"), Scope: ScopeAnySession},
			wantErr:      "driver_tier \"session\" requires continuation kind \"session\" or \"none\", got \"thread\"",
		},
		{
			name:         "conversation continuation is invalid",
			continuation: Continuation{Kind: "conversation", ID: strPtr("conversation-1"), Scope: ScopeAnySession},
			wantErr:      "driver_tier \"session\" requires continuation kind \"session\" or \"none\", got \"conversation\"",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := baseSuccessEnvelope()
			e.DriverTier = "session"
			e.Continuation = tt.continuation
			err := e.Validate()
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("expected session-tier envelope to validate, got: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected Validate to reject the continuation, got nil error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("expected error %q, got: %v", tt.wantErr, err)
			}
		})
	}
}

func TestValidate_InvalidKindWithNonNilID(t *testing.T) {
	e := baseSuccessEnvelope()
	e.Continuation = Continuation{Kind: "none", ID: strPtr("th_1"), Scope: ScopeAnySession}
	err := e.Validate()
	if err == nil {
		t.Fatal("expected Validate to reject kind \"none\" with a non-nil id, got nil error")
	}
	if !strings.Contains(err.Error(), "nil id") {
		t.Fatalf("expected error to name the nil-id requirement, got: %v", err)
	}
}

func TestValidate_NoneKindWithNonNoneScope(t *testing.T) {
	e := baseSuccessEnvelope()
	e.Continuation = Continuation{Kind: "none", ID: nil, Scope: ScopeAnySession}
	err := e.Validate()
	if err == nil {
		t.Fatal("expected Validate to reject kind \"none\" with scope any_session, got nil error")
	}
	if !strings.Contains(err.Error(), "scope") {
		t.Fatalf("expected error to name the scope mismatch, got: %v", err)
	}
}

func TestValidate_NonNoneKindWithNilID(t *testing.T) {
	e := baseSuccessEnvelope()
	e.Continuation = Continuation{Kind: "thread", ID: nil, Scope: ScopeAnySession}
	err := e.Validate()
	if err == nil {
		t.Fatal("expected Validate to reject kind \"thread\" with a nil id, got nil error")
	}
	if !strings.Contains(err.Error(), "non-nil id") {
		t.Fatalf("expected error to name the non-nil-id requirement, got: %v", err)
	}
}

func TestValidate_NonNoneKindWithNoneScope(t *testing.T) {
	e := baseSuccessEnvelope()
	e.Continuation = Continuation{Kind: "conversation", ID: strPtr("conv-1"), Scope: ScopeNone}
	err := e.Validate()
	if err == nil {
		t.Fatal("expected Validate to reject kind \"conversation\" with scope none, got nil error")
	}
	if !strings.Contains(err.Error(), "non-\"none\" scope") {
		t.Fatalf("expected error to name the scope requirement, got: %v", err)
	}
}

func TestValidate_StatusAndResponseChecksStillFire(t *testing.T) {
	t.Run("non-success without error", func(t *testing.T) {
		e := baseSuccessEnvelope()
		e.Status = StatusError
		e.Error = nil
		if err := e.Validate(); err == nil {
			t.Fatal("expected Validate to require an error object on non-success status")
		}
	})
	t.Run("success without response", func(t *testing.T) {
		e := baseSuccessEnvelope()
		e.Response = nil
		if err := e.Validate(); err == nil {
			t.Fatal("expected Validate to require a response on success status")
		}
	})
}

func TestUsage_UnmarshalJSON_MigratesLegacyCostMicros(t *testing.T) {
	raw := `{"availability":"reported","input":2,"output":5,"thinking":null,"cache_read":20644,"cache_write":38484,"cost_micros":237178}`
	var u Usage
	if err := json.Unmarshal([]byte(raw), &u); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if u.ListEquivalentMicros == nil || *u.ListEquivalentMicros != 237178 {
		t.Fatalf("expected list_equivalent_micros=237178, got %+v", u.ListEquivalentMicros)
	}
	if u.ListBasis == nil || *u.ListBasis != BasisProviderReported {
		t.Fatalf("expected list_basis=%q, got %+v", BasisProviderReported, u.ListBasis)
	}
	if u.ChargedMicros != nil {
		t.Fatalf("legacy cost_micros must never migrate into charged_micros, got %+v", u.ChargedMicros)
	}
	if u.Billing != UnknownBilling() {
		t.Fatalf("expected billing to migrate to unknown (a pre-4.0.0 record never captured it), got %+v", u.Billing)
	}
	if u.Input == nil || *u.Input != 2 || u.CacheWrite == nil || *u.CacheWrite != 38484 {
		t.Fatalf("legacy token counters must survive migration unchanged, got %+v", u)
	}
}

func TestUsage_UnmarshalJSON_LegacyNullCostMicrosStaysNull(t *testing.T) {
	raw := `{"availability":"unreported","input":null,"output":null,"thinking":null,"cache_read":null,"cache_write":null,"cost_micros":null}`
	var u Usage
	if err := json.Unmarshal([]byte(raw), &u); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if u.ListEquivalentMicros != nil || u.ListBasis != nil || u.ChargedMicros != nil {
		t.Fatalf("a null legacy cost_micros must migrate to all-null, got %+v", u)
	}
}

func TestUsage_UnmarshalJSON_CurrentShapePreserved(t *testing.T) {
	raw := `{"availability":"reported","input":2,"output":5,"thinking":null,"cache_read":0,"cache_write":0,` +
		`"billing":{"mode":"subscription","evidence":"init_api_key_source","observed":"apiKeySource=none"},` +
		`"charged_micros":0,"list_equivalent_micros":237178,"list_basis":"provider_reported"}`
	var u Usage
	if err := json.Unmarshal([]byte(raw), &u); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if u.Billing.Mode != BillingSubscription || u.ChargedMicros == nil || *u.ChargedMicros != 0 {
		t.Fatalf("current-shape payload must decode field for field without legacy substitution, got %+v", u)
	}
}

func TestLegacyEnvelopeFixture_MigratesWholeEnvelope(t *testing.T) {
	data, err := os.ReadFile("testdata/legacy-envelope-3.2.0.json")
	if err != nil {
		t.Fatal(err)
	}
	var e Envelope
	if err := json.Unmarshal(data, &e); err != nil {
		t.Fatalf("unmarshal legacy envelope: %v", err)
	}
	if e.Usage.ListEquivalentMicros == nil || *e.Usage.ListEquivalentMicros != 237178 {
		t.Fatalf("expected the fixture's cost_micros=237178 to migrate to list_equivalent_micros, got %+v", e.Usage)
	}
	if e.Usage.ListBasis == nil || *e.Usage.ListBasis != BasisProviderReported || e.Usage.ChargedMicros != nil || e.Usage.Billing != UnknownBilling() {
		t.Fatalf("legacy envelope migrated into a non-honest shape: %+v", e.Usage)
	}
	if err := e.Validate(); err != nil {
		t.Fatalf("migrated legacy envelope should validate, got: %v", err)
	}
}

func TestUsage_MarshalJSON_ZeroValueBillingDefaultsToUnknown(t *testing.T) {
	u := Usage{Availability: UsageUnreported}
	data, err := json.Marshal(u)
	if err != nil {
		t.Fatal(err)
	}
	var round map[string]interface{}
	if err := json.Unmarshal(data, &round); err != nil {
		t.Fatal(err)
	}
	billing, _ := round["billing"].(map[string]interface{})
	if billing["mode"] != "unknown" || billing["evidence"] != "none" {
		t.Fatalf("a zero-value Billing must fail safe to unknown on the wire, got %+v", billing)
	}
}

func TestBilling_MarshalJSON_NormalizesEverywhereItIsMarshaled(t *testing.T) {
	data, err := json.Marshal(Billing{})
	if err != nil {
		t.Fatal(err)
	}
	var round map[string]interface{}
	if err := json.Unmarshal(data, &round); err != nil {
		t.Fatal(err)
	}
	if round["mode"] != "unknown" || round["evidence"] != "none" {
		t.Fatalf("a bare zero-value Billing must fail safe to unknown, got %+v", round)
	}
}

func TestValidate_ChargedZeroRequiresObservedSubscription(t *testing.T) {
	e := baseSuccessEnvelope()
	e.Usage = Usage{Availability: UsageReported, Input: int64p(1), Output: int64p(1),
		Billing:       Billing{Mode: BillingMetered, Evidence: EvidenceInitAPIKeySource, Observed: "apiKeySource=sk-x"},
		ChargedMicros: int64p(0)}
	err := e.Validate()
	if err == nil {
		t.Fatal("expected Validate to reject charged_micros=0 under billing.mode metered_api, got nil error")
	}
	if !strings.Contains(err.Error(), "never stand in") {
		t.Fatalf("expected the fail-open guard's message, got: %v", err)
	}
}

func TestValidate_ChargedZeroWithObservedSubscription_OK(t *testing.T) {
	e := baseSuccessEnvelope()
	e.Usage = Usage{Availability: UsageReported, Input: int64p(1), Output: int64p(1),
		Billing:       Billing{Mode: BillingSubscription, Evidence: EvidenceInitAPIKeySource, Observed: "apiKeySource=none"},
		ChargedMicros: int64p(0)}
	if err := e.Validate(); err != nil {
		t.Fatalf("expected an observed subscription with charged_micros=0 to validate, got: %v", err)
	}
}

func TestProviderBilled_PinsIntegerCreditUnitWithoutRejectingTokens(t *testing.T) {
	premium := 0.5
	e := baseSuccessEnvelope()
	e.Seat = "copilot"
	e.Usage = Usage{
		Availability: UsageReported, Input: int64p(10), Output: int64p(4), CacheRead: int64p(3), CacheWrite: int64p(0), Thinking: int64p(2),
		Billing:        Billing{Mode: BillingCredits, Evidence: EvidenceUsageReport, Observed: "usage report"},
		ProviderBilled: &ProviderBilled{Unit: BilledUnitAICredit, NanoAmount: 35_310_000, Status: BilledStatusComplete, PremiumRequestCost: &premium},
	}
	if err := e.Validate(); err != nil {
		t.Fatalf("credits must retain provider tokens: %v", err)
	}
	wire, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(wire), `"unit":"ai_credit"`) || strings.Contains(string(wire), `"nano_amount":35310000.0`) {
		t.Fatalf("provider billed wire does not pin integer ai credits: %s", wire)
	}

	e.Usage.ProviderBilled.Unit = "tokens"
	if err := e.Validate(); err == nil {
		t.Fatal("unknown provider billed unit validated")
	}
}

func TestOtherSeatWireEmitsNullProviderBilled(t *testing.T) {
	e := baseSuccessEnvelope()
	wire, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(wire), `"provider_billed":null`) {
		t.Fatalf("other seat omitted provider_billed null: %s", wire)
	}
}

func int64p(v int64) *int64 { return &v }
