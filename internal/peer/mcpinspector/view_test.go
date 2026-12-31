package mcpinspector

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultjson"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
)

func emitViewResultFixture(id string, turn int, body, tail string, offset int64, seat string, model envelope.Model, usage envelope.Usage) resultjson.Output {
	fullBody := body + tail
	sum := sha256.Sum256([]byte(fullBody))
	shaHex := hex.EncodeToString(sum[:])
	env := &envelope.Envelope{
		Seat:   seat,
		Status: envelope.StatusSuccess,
		Model:  model,
		Usage:  usage,
		Response: &envelope.Response{
			SHA256:   shaHex,
			Store:    "peerrobots-blobs",
			BlobPath: "/fixture",
			Bytes:    int64(len(fullBody)),
		},
	}
	row := &registry.Row{EngagementID: id, Verb: "hire", State: registry.StateIdle}
	out := resultjson.Base(id, row, env, turn, false)
	pageText := body
	if offset > 0 {
		pageText = tail
	}
	endOffset := offset + int64(len(pageText))
	var nextOffset *int64
	if endOffset < int64(len(fullBody)) {
		nextOffset = &endOffset
	}
	page := &resultread.Page{
		Snapshot: &resultread.Snapshot{
			EngagementID:   id,
			Row:            row,
			Envelope:       env,
			Turn:           turn,
			Body:           []byte(fullBody),
			DigestVerified: true,
		},
		Text:       pageText,
		Offset:     offset,
		EndOffset:  endOffset,
		NextOffset: nextOffset,
		MaxBytes:   4096,
		TotalBytes: int64(len(fullBody)),
	}
	out.ApplyPage(page)
	out.Finish(env)
	return out
}

func emitViewResultFixtureUnavailable(id string, turn int, seat string, model envelope.Model, usage envelope.Usage) resultjson.Output {
	env := &envelope.Envelope{
		Seat:   seat,
		Status: envelope.StatusRefused,
		Model:  model,
		Usage:  usage,
		Error:  &envelope.Error{Code: "refused", Message: "fixture refusal"},
	}
	row := &registry.Row{EngagementID: id, Verb: "hire", State: registry.StateIdle}
	out := resultjson.Base(id, row, env, turn, false)
	out.Finish(env)
	return out
}

func TestViewBridgeSafetyAndPaging(t *testing.T) {
	prevNow := resultjson.Now
	resultjson.Now = func() time.Time { return time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC) }
	defer func() { resultjson.Now = prevNow }()

	const (
		body = "<script>attack()</script> é☃"
		tail = " second page é"
	)
	fullSum := sha256.Sum256([]byte(body + tail))
	shaHex := hex.EncodeToString(fullSum[:])

	inTok, outTok, zero := int64(10000), int64(2000), int64(0)
	pricedModel := envelope.Model{Requested: "gpt-5.6-terra"}
	unpricedModel := envelope.Model{Requested: "gpt-9-unpriced"}

	unknownUsage := envelope.Usage{Availability: envelope.UsageUnreported, Billing: envelope.UnknownBilling()}
	subUsage := envelope.Usage{
		Availability:  envelope.UsageReported,
		Input:         &inTok,
		Output:        &outTok,
		Billing:       envelope.Billing{Mode: envelope.BillingSubscription, Evidence: envelope.EvidenceInitAPIKeySource, Observed: "apiKeySource=none"},
		ChargedMicros: &zero,
	}
	pricedUsage := envelope.Usage{
		Availability: envelope.UsageReported,
		Input:        &inTok,
		Output:       &outTok,
		Billing:      envelope.UnknownBilling(),
	}
	meteredCharged, meteredListEquivalent := int64(15000), int64(15000)
	meteredBasis := envelope.BasisProviderReported
	meteredUsage := envelope.Usage{
		Availability:         envelope.UsageReported,
		Input:                &inTok,
		Output:               &outTok,
		Billing:              envelope.Billing{Mode: envelope.BillingMetered, Evidence: envelope.EvidenceInitAPIKeySource, Observed: "apiKeySource=sk-x"},
		ChargedMicros:        &meteredCharged,
		ListEquivalentMicros: &meteredListEquivalent,
		ListBasis:            &meteredBasis,
	}

	payload := struct {
		Body   string                       `json:"body"`
		Tail   string                       `json:"tail"`
		SHA256 string                       `json:"sha256"`
		Paged  [2]resultjson.Output         `json:"paged"`
		Cases  map[string]resultjson.Output `json:"cases"`
	}{
		Body:   body,
		Tail:   tail,
		SHA256: shaHex,
		Paged: [2]resultjson.Output{
			emitViewResultFixture("eng_fixture_a", 1, body, tail, 0, "codex", pricedModel, pricedUsage),
			emitViewResultFixture("eng_fixture_a", 1, body, tail, int64(len(body)), "codex", pricedModel, pricedUsage),
		},
		Cases: map[string]resultjson.Output{
			"unknown_charge":    emitViewResultFixture("eng_fixture_a", 1, body, "", 0, "codex", pricedModel, unknownUsage),
			"subscription_zero": emitViewResultFixture("eng_fixture_a", 1, body, "", 0, "codex", unpricedModel, subUsage),
			"priced_estimate":   emitViewResultFixture("eng_fixture_a", 1, body, "", 0, "codex", pricedModel, pricedUsage),
			"metered_charged":   emitViewResultFixture("eng_fixture_a", 1, body, "", 0, "codex", pricedModel, meteredUsage),
			"refused_with_cost": emitViewResultFixtureUnavailable("eng_fixture_a", 1, "codex", pricedModel, pricedUsage),
		},
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal result fixtures: %v", err)
	}
	if strings.Contains(string(raw), "cost_micros") {
		t.Fatalf("real serializer emitted retired cost_micros field")
	}
	if strings.Contains(View, "cost_micros") {
		t.Fatalf("inspector view still references retired cost_micros field")
	}

	fixturePath := filepath.Join(t.TempDir(), "result-fixtures.json")
	if err := os.WriteFile(fixturePath, raw, 0600); err != nil {
		t.Fatalf("write result fixtures: %v", err)
	}

	cmd := exec.Command("node", "../../../tools/mcp-inspector/view-check.cjs", "view.html", fixturePath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("simulated Apps View: %v %s", err, out)
	}
}

func TestViewImmutableBudgetAndNoExternalAssets(t *testing.T) {
	b, err := json.Marshal(map[string]interface{}{"jsonrpc": "2.0", "id": 1, "result": map[string]interface{}{"contents": []interface{}{map[string]interface{}{"uri": ResourceURI, "mimeType": MIMEType, "text": View}}}})
	if err != nil || len(b) > 65536 || len(View) > 49152 {
		t.Fatal("complete default asset exceeds serialized policy", len(b), len(View), err)
	}
	for _, bad := range []string{"localStorage", "sessionStorage", "fetch(", "XMLHttpRequest", "innerHTML", "<iframe", "https://", "http://", "ui/message", "ui/update-model-context"} {
		if strings.Contains(View, bad) {
			t.Fatalf("unexpected asset/storage/control surface %s", bad)
		}
	}
	if !strings.Contains(View, "[hidden]{display:none!important}") {
		t.Fatal("hidden panels visible")
	}
}
