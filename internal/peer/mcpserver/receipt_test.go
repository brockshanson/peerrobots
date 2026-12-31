package mcpserver

import (
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/resultjson"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
)

func TestAnswerReceiptAllFieldsPresentAndAbsent(t *testing.T) {
	receipt := resultjson.ReceiptForSeat("codex")
	present := receiptFactsFromStructured(map[string]interface{}{
		"elapsed_ms": float64(134200),
		"cost": map[string]interface{}{
			"tokens": float64(48211), "charged_micros": nil,
			"list_equivalent_micros": float64(61300), "list_basis": "pricebook@2026-11-07",
			"estimate_withheld": nil,
		},
		"response": map[string]interface{}{"blob_path": "/private/state/blob"},
		"fence": map[string]interface{}{"honor": []interface{}{
			map[string]interface{}{"slat": "net", "honor_reason": "unbuilt"},
			map[string]interface{}{"slat": "secrets", "honor_reason": "unmeasured"},
		}},
	})
	full := answerReceipt(receipt, "gpt-5.6-terra", "eng_x", 0, present)
	for _, want := range []string{
		"Elapsed: 2m14s ·",
		"Cost: 48211 tokens, $0.0613 list-equivalent (pricebook@2026-11-07, never a charge)\n",
		"Fence: not enforced on net (unbuilt), secrets (unmeasured);",
		"Answer file: saved on this computer",
	} {
		if !strings.Contains(full, want) {
			t.Errorf("full receipt %q lacks %q", full, want)
		}
	}
	if strings.Contains(full, "/private/state") {
		t.Errorf("receipt text leaked the local blob path: %q", full)
	}

	empty := answerReceipt(receipt, "unverified", "eng_x", 0, receiptFactsFromStructured(map[string]interface{}{}))
	for _, want := range []string{"Elapsed: unavailable ·", "Cost: unavailable\n", "Answer file: unavailable ·", "Fence: every requested limit enforced; file reads are limited separately: an ask to the project where peer can hold it there, a hire only by a role or policy\n"} {
		if !strings.Contains(empty, want) {
			t.Errorf("empty receipt %q lacks %q", empty, want)
		}
	}
	for _, bad := range []string{": .", ":  ", "<nil>", "%!"} {
		if strings.Contains(empty, bad) || strings.Contains(full, bad) {
			t.Errorf("receipt renders an empty or broken field %q: %q / %q", bad, full, empty)
		}
	}

	withheld := receiptFactsFromStructured(map[string]interface{}{"cost": map[string]interface{}{"tokens": nil, "charged_micros": nil, "list_equivalent_micros": nil, "list_basis": nil, "estimate_withheld": "no_usage"}})
	if got := withheld.costText(); got != "unavailable (no_usage)" {
		t.Errorf("withheld cost = %q", got)
	}
	reported := receiptFactsFromStructured(map[string]interface{}{"cost": map[string]interface{}{"tokens": float64(10), "charged_micros": float64(1500), "list_equivalent_micros": float64(1500), "list_basis": "provider_reported", "estimate_withheld": nil}})
	if got := reported.costText(); got != "10 tokens, $0.0015 charged, $0.0015 list-equivalent (provider_reported, never a charge)" {
		t.Errorf("reported cost = %q", got)
	}
}

func TestHonorSlatsReachTheTextBlock(t *testing.T) {
	structured := map[string]interface{}{
		"engagement_id": "eng_x", "turn": float64(0), "status": "success", "digest_verified": true,
		"fence": map[string]interface{}{"honor": []interface{}{map[string]interface{}{"slat": "fs", "honor_reason": "unmeasured"}}},
	}
	if got := metadataText(structured); !strings.Contains(got, "not enforced on writes (unmeasured)") {
		t.Fatalf("metadata text drops the honor disclosure: %q", got)
	}
	delete(structured, "fence")
	if got := metadataText(structured); strings.Contains(got, "Fence:") {
		t.Fatalf("metadata text discloses a downgrade that was not recorded: %q", got)
	}
}

func TestUntestedVersionWarningReachesMCPText(t *testing.T) {
	env := &envelope.Envelope{Warnings: []envelope.Warning{
		{Code: "provider_partial_denial", Message: "seat text"},
		{Code: envelope.WarningCodeSeatVersionUntested, Message: "peer has not tested its limits"},
	}}
	var warnings []interface{}
	for _, w := range resultread.Warnings(env) {
		warnings = append(warnings, w)
	}
	structured := map[string]interface{}{"warnings": warnings, "fence": map[string]interface{}{"honor": []interface{}{
		map[string]interface{}{"slat": "fs", "honor_reason": "unmeasured"},
	}}}
	facts := receiptFactsFromStructured(structured)
	for _, text := range []string{answerReceipt(resultjson.ReceiptForSeat("gemini"), "m", "eng_x", 0, facts), metadataText(structured)} {
		if !strings.Contains(text, "not enforced on") || !strings.Contains(text, "Warning: untested version: peer has not tested its limits") || strings.Contains(text, "seat text") {
			t.Fatalf("MCP text lost or mixed the warning: %q", text)
		}
	}
	if strings.HasPrefix(resultread.Warnings(env)[1], "provider_authored") {
		t.Fatal("peer's own warning is labelled provider text")
	}
}

func TestMCPTextSaysAnAnswerHadNoSandbox(t *testing.T) {
	structured := map[string]interface{}{"engagement_id": "eng_x", "turn": float64(0), "status": "success", "digest_verified": true, "warnings": []interface{}{
		resultread.UntestedVersionPrefix + "not tested", resultread.NoSandboxPrefix + "nothing was closed. Install bubblewrap.",
	}}
	facts := receiptFactsFromStructured(structured)
	for _, text := range []string{answerReceipt(resultjson.ReceiptForSeat("copilot"), "m", "eng_x", 0, facts), metadataText(structured)} {
		if !strings.Contains(text, "every requested limit enforced") || !strings.Contains(text, "Warning: untested version: not tested. Warning: no sandbox: nothing was closed. Install bubblewrap") || strings.Contains(text, "..") {
			t.Errorf("MCP text = %q", text)
		}
	}
}

func TestMCPTextSaysTheSetupTokenWasIgnored(t *testing.T) {
	facts := receiptFactsFromStructured(map[string]interface{}{"warnings": []interface{}{resultread.SignInPrefix + "peer ignored it"}})
	if text := answerReceipt(resultjson.ReceiptForSeat("claude"), "m", "eng_x", 0, facts); !strings.Contains(text, "Warning: sign-in: peer ignored it") {
		t.Errorf("MCP text = %q", text)
	}
}

func TestMCPTextSaysThatLimitsWereNotCompared(t *testing.T) {
	structured := map[string]interface{}{"engagement_id": "eng_x", "turn": float64(0), "status": "success", "digest_verified": true, "warnings": []interface{}{resultread.NoComparisonPrefix + "a policy stops it"}}
	for _, text := range []string{answerReceipt(resultjson.ReceiptForSeat("codex"), "m", "eng_x", 0, receiptFactsFromStructured(structured)), metadataText(structured)} {
		if !strings.Contains(text, "Warning: limits not compared: a policy stops it") {
			t.Errorf("MCP text = %q", text)
		}
	}
}

func TestAPanelShowsEachVoicesWarnings(t *testing.T) {
	voice := func(warnings ...interface{}) map[string]interface{} {
		return map[string]interface{}{"seat": "copilot", "status": "success", "result": map[string]interface{}{"response_text": "yes", "warnings": warnings}}
	}
	text := panelText(map[string]interface{}{"voices": []interface{}{
		voice(resultread.NoSandboxPrefix + "nothing was closed."), voice("provider_authored warning x: y"),
	}}, 40000)
	if strings.Count(text, "Fence: ") != 1 || !strings.Contains(text, "Warning: no sandbox: nothing was closed.\n") {
		t.Errorf("panel text = %q", text)
	}
}
