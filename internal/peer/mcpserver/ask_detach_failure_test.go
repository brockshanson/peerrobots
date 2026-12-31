package mcpserver

import (
	"strings"
	"testing"
)

func assertUniformReceiptFields(t *testing.T, structured map[string]interface{}, wantDelivery string) {
	t.Helper()
	if structured["delivery"] != wantDelivery {
		t.Fatalf("delivery = %v, want %s", structured["delivery"], wantDelivery)
	}
	if code, _ := structured["code"].(string); code == "" {
		t.Fatalf("every delivery class must carry a stable, non-empty code: %+v", structured)
	}
	switch structured["budget_state"] {
	case "none", "unknown", "recorded":
	default:
		t.Fatalf("every delivery class must carry an explicit budget_state (none/unknown/recorded), got %+v", structured)
	}
	if recovery, _ := structured["recovery"].(string); !strings.Contains(recovery, "peer_status") {
		t.Fatalf("every delivery class must carry a safe, read-only peer_status recovery, got %+v", structured)
	}
}

func TestDetachAskFailureAfterAdmissionKeepsReceipt(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := recordingCLI(srv, func(args []string) ([]byte, error) {
		return []byte(`{"kind":"cli_error","budget":{"source":"admission","uncertain":false,"decision":{"mode":"enforced","limit":24,"window_seconds":3600,"count_before":2,"count_after":3,"admitted":true,"enforced":true,"unit":"admitted_ask_attempt","checked_at":"2026-12-11T23:00:00Z","effective_now":"2026-12-11T23:00:00Z","clock_clamped":false,"count_unit":"admitted_planned_provider_start","pool_scope":"workspace_initial_starts","charged_units":1}},"engagement_id":"eng_01m6vq5rb8qv646cmt1g839myg","error":{"code":"worker_spawn_failed","message":"detached engagement could not start: boom"}}`), cliExit(5)
	})
	res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi","detach":true}`)
	if !res.IsError {
		t.Fatalf("a failed launch must be a tool error: %+v", res)
	}
	structured, ok := res.StructuredContent.(map[string]interface{})
	if !ok {
		t.Fatalf("failed-after-admission must return structured content, got %#v", res.StructuredContent)
	}
	assertUniformReceiptFields(t, structured, "failed_after_admission")
	if structured["engagement_id"] != "eng_01m6vq5rb8qv646cmt1g839myg" {
		t.Fatalf("admitted failure lost its engagement id: %+v", structured)
	}
	if structured["code"] != "worker_spawn_failed" {
		t.Fatalf("admitted failure lost its real error code: %+v", structured)
	}
	if structured["budget_state"] != "recorded" {
		t.Fatalf("an admission-sourced, uncertain:false budget must be budget_state=recorded: %+v", structured)
	}
	if budget, ok := structured["budget"].(map[string]interface{}); !ok || budget["source"] != "admission" {
		t.Fatalf("admitted failure lost its raw budget object: %+v", structured)
	}
	recovery, _ := structured["recovery"].(string)
	if !strings.Contains(recovery, "eng_01m6vq5rb8qv646cmt1g839myg") {
		t.Fatalf("admitted failure must point recovery at the specific id, got %q", recovery)
	}
	if !strings.Contains(res.Content[0].Text, "eng_01m6vq5rb8qv646cmt1g839myg") {
		t.Fatalf("admitted failure text dropped the engagement id: %q", res.Content[0].Text)
	}
	if len(*calls) != 1 {
		t.Fatalf("admitted failure must not trigger another dispatch, calls=%v", *calls)
	}
}

func TestDetachAskRefusalBeforeAdmissionCarriesNoID(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := recordingCLI(srv, func(args []string) ([]byte, error) {
		return []byte(`{"kind":"cli_error","budget":{"source":"admission","uncertain":false,"decision":{"mode":"enforced","limit":24,"window_seconds":3600,"count_before":24,"count_after":24,"admitted":false,"enforced":true,"unit":"admitted_ask_attempt","checked_at":"2026-12-11T23:00:00Z","effective_now":"2026-12-11T23:00:00Z","clock_clamped":false,"count_unit":"admitted_planned_provider_start","pool_scope":"workspace_initial_starts","charged_units":0}},"error":{"code":"budget_exceeded","message":"shared workspace admission pool limit reached; wait for the rolling window or adjust PEER_ASK_LIMIT"}}`), cliExit(3)
	})
	res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi","detach":true}`)
	if !res.IsError {
		t.Fatalf("a refused launch must be a tool error: %+v", res)
	}
	structured, ok := res.StructuredContent.(map[string]interface{})
	if !ok {
		t.Fatalf("refusal-before-admission must still return structured content, got %#v", res.StructuredContent)
	}
	assertUniformReceiptFields(t, structured, "refused_before_admission")
	if structured["code"] != "budget_exceeded" {
		t.Fatalf("refusal must carry the documented refusal code, got %+v", structured)
	}
	if structured["budget_state"] != "recorded" {
		t.Fatalf("a non-uncertain budget_exceeded decision must be budget_state=recorded, got %+v", structured)
	}
	if _, has := structured["engagement_id"]; has {
		t.Fatalf("only the admitted case may carry an engagement id, got %+v", structured)
	}
	if len(*calls) != 1 {
		t.Fatalf("a refusal must not trigger another dispatch, calls=%v", *calls)
	}
}

func TestDetachAskUncertainBudgetWithRefusalCodeIsUnknownNotRefused(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := recordingCLI(srv, func(args []string) ([]byte, error) {
		return []byte(`{"kind":"cli_error","budget":{"source":"uncertain","uncertain":true,"policy":{"limit":24,"window_seconds":3600,"off":false},"count_unit":"admitted_planned_provider_start","pool_scope":"workspace_initial_starts"},"error":{"code":"budget_exceeded","message":"shared workspace admission pool limit reached; wait for the rolling window or adjust PEER_ASK_LIMIT"}}`), cliExit(3)
	})
	res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi","detach":true}`)
	if !res.IsError {
		t.Fatalf("a failed launch must be a tool error: %+v", res)
	}
	structured, ok := res.StructuredContent.(map[string]interface{})
	if !ok {
		t.Fatalf("an uncertain-budget reply must still return structured content, got %#v", res.StructuredContent)
	}
	assertUniformReceiptFields(t, structured, "unknown_delivery")
	if structured["delivery"] == "refused_before_admission" {
		t.Fatalf("a documented refusal code with an uncertain budget must never be read as a confirmed refusal: %+v", structured)
	}
	if structured["budget_state"] != "unknown" {
		t.Fatalf("budget.uncertain:true must report budget_state=unknown even with a refusal code, got %+v", structured)
	}
	if _, has := structured["engagement_id"]; has {
		t.Fatalf("an uncertain-budget reply must not invent an engagement id, got %+v", structured)
	}
	if len(*calls) != 1 {
		t.Fatalf("an uncertain-budget reply must not trigger another dispatch, calls=%v", *calls)
	}
}

func TestDetachAskUncertainBudgetWithAdmittedFailureKeepsBudgetStateUnknown(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := recordingCLI(srv, func(args []string) ([]byte, error) {
		return []byte(`{"kind":"cli_error","budget":{"source":"uncertain","uncertain":true,"policy":{"limit":24,"window_seconds":3600,"off":false},"count_unit":"admitted_planned_provider_start","pool_scope":"workspace_initial_starts"},"engagement_id":"eng_01m6vq5rb8qv646cmt1g839myg","error":{"code":"worker_spawn_failed","message":"detached engagement could not start: boom"}}`), cliExit(5)
	})
	res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi","detach":true}`)
	if !res.IsError {
		t.Fatalf("a failed launch must be a tool error: %+v", res)
	}
	structured, ok := res.StructuredContent.(map[string]interface{})
	if !ok {
		t.Fatalf("an admitted, uncertain-budget failure must still return structured content, got %#v", res.StructuredContent)
	}
	assertUniformReceiptFields(t, structured, "failed_after_admission")
	if structured["engagement_id"] != "eng_01m6vq5rb8qv646cmt1g839myg" {
		t.Fatalf("admitted failure lost its engagement id: %+v", structured)
	}
	if structured["budget_state"] != "unknown" {
		t.Fatalf("budget.uncertain:true must report budget_state=unknown even for an id-bearing admitted failure, got %+v", structured)
	}
	if len(*calls) != 1 {
		t.Fatalf("an admitted failure must not trigger another dispatch, calls=%v", *calls)
	}
}

func TestDetachAskExitZeroCorruptStdoutIsUnknownDelivery(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := recordingCLI(srv, func(args []string) ([]byte, error) {
		return []byte(`not json`), nil
	})
	res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi","detach":true}`)
	if !res.IsError {
		t.Fatalf("an exit-0 corrupt reply must still be a tool error: %+v", res)
	}
	structured, ok := res.StructuredContent.(map[string]interface{})
	if !ok {
		t.Fatalf("an exit-0 corrupt reply must still return structured content, got %#v", res.StructuredContent)
	}
	assertUniformReceiptFields(t, structured, "unknown_delivery")
	if _, has := structured["engagement_id"]; has {
		t.Fatalf("an exit-0 corrupt reply must not invent an engagement id, got %+v", structured)
	}
	if structured["budget_state"] != "unknown" {
		t.Fatalf("an exit-0 corrupt reply must report budget_state=unknown, got %+v", structured)
	}
	if !strings.Contains(res.Content[0].Text, "does not mean nothing ran") {
		t.Fatalf("an exit-0 corrupt reply must say explicitly that it does not mean nothing ran: %q", res.Content[0].Text)
	}
	if len(*calls) != 1 {
		t.Fatalf("an exit-0 corrupt reply must not trigger another dispatch, calls=%v", *calls)
	}
}

func TestDetachAskUnknownDisclaimerSurvivesNothingRanSubstring(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	recordingCLI(srv, func(args []string) ([]byte, error) {
		return []byte(`{"kind":"cli_error","budget":null,"error":{"code":"transaction_failed","message":"failed before launch; nothing ran"}}`), cliExit(5)
	})
	res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi","detach":true}`)
	if !res.IsError {
		t.Fatalf("a failed launch must be a tool error: %+v", res)
	}
	structured, ok := res.StructuredContent.(map[string]interface{})
	if !ok {
		t.Fatalf("must still return structured content, got %#v", res.StructuredContent)
	}
	assertUniformReceiptFields(t, structured, "unknown_delivery")
	if !strings.Contains(res.Content[0].Text, "this does not mean nothing ran") {
		t.Fatalf("the disclaimer must survive even when the CLI's own message already contains \"nothing ran\": %q", res.Content[0].Text)
	}
}

func TestDetachAskUnknownDeliveryDoesNotClaimNothingRan(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := recordingCLI(srv, func(args []string) ([]byte, error) {
		return []byte(``), cliExit(1)
	})
	res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi","detach":true}`)
	if !res.IsError {
		t.Fatalf("an undecodable reply must be a tool error: %+v", res)
	}
	structured, ok := res.StructuredContent.(map[string]interface{})
	if !ok {
		t.Fatalf("unknown delivery must still return structured content, got %#v", res.StructuredContent)
	}
	assertUniformReceiptFields(t, structured, "unknown_delivery")
	if structured["budget_state"] != "unknown" {
		t.Fatalf("an undecodable reply must report budget_state=unknown, got %+v", structured)
	}
	if _, has := structured["engagement_id"]; has {
		t.Fatalf("unconfirmed delivery must not invent an engagement id, got %+v", structured)
	}
	if !strings.Contains(res.Content[0].Text, "does not mean nothing ran") {
		t.Fatalf("unknown delivery must say explicitly that it does not mean nothing ran: %q", res.Content[0].Text)
	}
	if len(*calls) != 1 {
		t.Fatalf("an undecodable reply must not trigger another dispatch, calls=%v", *calls)
	}
}

func TestDetachAskNoIDWithoutDocumentedRefusalIsUnknownNotRefused(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := recordingCLI(srv, func(args []string) ([]byte, error) {
		return []byte(`{"kind":"cli_error","budget":null,"error":{"code":"worker_spawn_failed","message":"detached engagement could not start: boom"}}`), cliExit(5)
	})
	res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi","detach":true}`)
	if !res.IsError {
		t.Fatalf("a failed launch must be a tool error: %+v", res)
	}
	structured, ok := res.StructuredContent.(map[string]interface{})
	if !ok {
		t.Fatalf("an id-less reply must still return structured content, got %#v", res.StructuredContent)
	}
	assertUniformReceiptFields(t, structured, "unknown_delivery")
	if structured["delivery"] == "refused_before_admission" {
		t.Fatalf("a missing id alone must never be read as a refusal: %+v", structured)
	}
	if _, has := structured["engagement_id"]; has {
		t.Fatalf("an id-less reply must not invent an engagement id, got %+v", structured)
	}
	if structured["budget_state"] != "none" {
		t.Fatalf("a null budget must report budget_state=none, got %+v", structured)
	}
	if !strings.Contains(res.Content[0].Text, "nothing ran") {
		t.Fatalf("an id-less, undocumented reply must still say it does not mean nothing ran: %q", res.Content[0].Text)
	}
	if len(*calls) != 1 {
		t.Fatalf("an id-less reply must not trigger another dispatch, calls=%v", *calls)
	}
}

func TestEmptyAdmissionObjectIsUnknownDelivery(t *testing.T) {
	for _, args := range []string{`{"seat":"codex","request":"hi","detach":true}`, `{"seat":"codex","request":"hi"}`, `{"seats":["codex","claude"],"request":"hi"}`} {
		srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
		calls := recordingCLI(srv, func([]string) ([]byte, error) { return []byte("{}"), nil })
		res := callTool(t, srv, "peer_ask", args)
		receipt, ok := res.StructuredContent.(map[string]any)
		if !res.IsError || !ok || receipt["delivery"] != "unknown_delivery" || len(*calls) != 1 {
			t.Fatalf("missing id must leave delivery unconfirmed: %v, calls %d", res, len(*calls))
		}
	}
}
