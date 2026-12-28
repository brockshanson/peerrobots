package mcpserver

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

const (
	lifecycleBaseOID  = "1111111111111111111111111111111111111111"
	lifecycleVoiceOID = "2222222222222222222222222222222222222222"
	lifecycleDigest   = "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
)

type lifecycleExitError int

func (e lifecycleExitError) Error() string { return fmt.Sprintf("exit status %d", e) }
func (e lifecycleExitError) ExitCode() int { return int(e) }

type lifecycleFakeCLI struct {
	calls          [][]string
	previewRefusal bool
	reviewFailure  bool
	previewCount   int
	harvestCount   int
	previewResult  []byte
	harvestResults [][]byte
	landResult     []byte
	abandonResult  []byte
}

func (f *lifecycleFakeCLI) run(_ context.Context, args []string) ([]byte, []byte, error) {
	f.calls = append(f.calls, append([]string(nil), args...))
	switch {
	case reflect.DeepEqual(args[:min(3, len(args))], []string{"hire", "land", "eng_plan"}) && hasArg(args, "--preview"):
		if f.previewRefusal {
			return lifecycleCLIError("base_moved", "base changed after review"), nil, lifecycleExitError(exitCLIRefused)
		}
		f.previewCount++
		if f.previewResult != nil {
			return f.previewResult, nil, nil
		}
		return lifecyclePreview(fmt.Sprintf("lnd_%032x", f.previewCount)), nil, nil
	case len(args) >= 4 && args[0] == "hire" && args[1] == "land" && hasArg(args, "--apply"):
		previewID := args[argIndex(args, "--apply")+1]
		if f.landResult != nil {
			return f.landResult, nil, nil
		}
		return lifecycleReceipt(previewID), nil, nil
	case len(args) >= 3 && args[0] == "hire" && args[1] == "harvest":
		if f.reviewFailure {
			return lifecycleCLIError("transaction_failed", "review unavailable"), []byte("private diagnostic"), lifecycleExitError(5)
		}
		if len(f.harvestResults) > 0 {
			index := min(f.harvestCount, len(f.harvestResults)-1)
			f.harvestCount++
			return f.harvestResults[index], nil, nil
		}
		f.harvestCount++
		return lifecycleHarvest(), nil, nil
	case len(args) >= 3 && args[0] == "hire" && args[1] == "kill":
		if f.abandonResult != nil {
			return f.abandonResult, nil, nil
		}
		return lifecycleAbandonReceipt(), nil, nil
	default:
		return lifecycleCLIError("transaction_failed", "unexpected fake command"), nil, lifecycleExitError(5)
	}
}

func argIndex(args []string, want string) int {
	for i, arg := range args {
		if arg == want {
			return i
		}
	}
	return -1
}

func lifecyclePreview(id string) []byte {
	winner := "eng_winner"
	bead := "PeerRobots-closeout"
	value := map[string]interface{}{
		"kind": "hire_land_preview", "preview_id": id, "family_engagement_id": "eng_plan",
		"voice_engagement_id": "eng_voice", "voice_source": "override", "recorded_winner_engagement_id": winner,
		"repository_root": "/repo", "base_ref": "refs/heads/main", "recorded_base_oid": lifecycleBaseOID,
		"base_oid": lifecycleBaseOID, "voice_oid": lifecycleVoiceOID, "ref_move": "update_ref", "bead_id": bead,
		"diffstat":    map[string]interface{}{"files": 3, "insertions": 21, "deletions": 5},
		"bead_action": "close", "effects_digest": lifecycleDigest, "created_at": "2026-12-07T01:00:00Z", "expires_at": "2026-12-07T01:10:00Z",
		"worktrees": []interface{}{
			map[string]interface{}{"engagement_id": "eng_voice", "branch": "peer/codex-eng_voice", "path": "/repo/.peer/eng_voice", "disposition": "archive_and_remove"},
			map[string]interface{}{"engagement_id": "eng_winner", "branch": "peer/codex-eng_winner", "path": "/repo/.peer/eng_winner", "disposition": "archive_and_keep"},
		},
		"effects": []interface{}{
			map[string]interface{}{"kind": "move_ref", "target": "refs/heads/main", "detail": lifecycleBaseOID + ".." + lifecycleVoiceOID + " via update_ref"},
			map[string]interface{}{"kind": "close_bead", "target": bead, "detail": "through the bound bead runner"},
			map[string]interface{}{"kind": "archive_worktree", "target": "eng_voice", "detail": "archive_and_keep"},
			map[string]interface{}{"kind": "archive_worktree", "target": "eng_winner", "detail": "archive_and_keep"},
		},
	}
	out, _ := json.Marshal(value)
	return out
}

func lifecycleHarvest() []byte {
	bead := "PeerRobots-closeout"
	winner := "eng_winner"
	value := map[string]interface{}{
		"parent_engagement_id": "eng_plan", "family_engagement_id": "eng_plan", "family_kind": "parent", "parent_state": "idle",
		"winner_engagement_id": winner, "gate_source": "judge", "bead_id": bead, "base_ref": "refs/heads/main", "base_oid": lifecycleBaseOID,
		"base_error": nil, "base_source": "recorded", "errors": false, "diff": nil,
		"voices": []interface{}{
			map[string]interface{}{"engagement_id": "eng_voice", "state": "idle", "terminal": true, "healthy": true, "branch": "peer/codex-eng_voice", "head_oid": lifecycleVoiceOID, "commits_ahead_of_base": 2, "diffstat": map[string]interface{}{"files": 3, "insertions": 21, "deletions": 5}, "worktree_missing": false, "has_response": true, "envelope_status": "success", "error": nil},
			map[string]interface{}{"engagement_id": "eng_winner", "state": "idle", "terminal": true, "healthy": true, "branch": "peer/codex-eng_winner", "head_oid": "3333333333333333333333333333333333333333", "commits_ahead_of_base": 1, "diffstat": map[string]interface{}{"files": 1, "insertions": 2, "deletions": 0}, "worktree_missing": false, "has_response": true, "envelope_status": "success", "error": nil},
		},
	}
	out, _ := json.Marshal(value)
	return out
}

func lifecycleReceipt(previewID string) []byte {
	value := map[string]interface{}{
		"kind": "hire_land_receipt", "outcome": "landed", "preview_id": previewID, "family_engagement_id": "eng_plan",
		"voice_engagement_id": "eng_voice", "voice_source": "override", "base_ref": "refs/heads/main", "base_oid_before": lifecycleBaseOID,
		"base_oid_after": lifecycleVoiceOID, "ref_move": "update_ref", "effects_digest": lifecycleDigest, "landed_at": "2026-12-07T01:05:00Z",
		"bead":      map[string]interface{}{"id": "PeerRobots-closeout", "status": "closed", "error": nil},
		"worktrees": []interface{}{map[string]interface{}{"engagement_id": "eng_voice", "status": "removed", "proof": "archived", "branch": "branch_deleted", "reason": nil, "archive": nil}},
	}
	out, _ := json.Marshal(value)
	return out
}

func lifecycleAbandonReceipt() []byte {
	value := map[string]interface{}{
		"kind": "hire_abandon", "parent_engagement_id": "eng_plan", "bead_id": "PeerRobots-closeout", "outcome": "error", "no_op": false, "warnings": []interface{}{},
		"voices": []interface{}{
			map[string]interface{}{"engagement_id": "eng_voice", "signalled": false, "state_before": "idle", "state_after": "error", "worktree": map[string]interface{}{"removed": true, "archived_at": "/archive/eng_voice", "preserved_dirty": false, "already_gone": false}},
		},
	}
	out, _ := json.Marshal(value)
	return out
}

func lifecycleCLIError(code, message string) []byte {
	out, _ := json.Marshal(map[string]interface{}{"kind": "cli_error", "budget": nil, "engagement_id": "eng_plan", "error": map[string]interface{}{"code": code, "message": message}})
	return out
}

func mutateLifecycleJSON(raw []byte, mutate func(map[string]interface{})) []byte {
	var value map[string]interface{}
	_ = json.Unmarshal(raw, &value)
	mutate(value)
	out, _ := json.Marshal(value)
	return out
}

func lifecycleServer(t *testing.T, fake *lifecycleFakeCLI, experimental, land bool) (*Server, *bytes.Buffer) {
	t.Helper()
	srv, out, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.Getenv = func(key string) string {
		switch key {
		case experimentalEnv:
			if experimental {
				return "1"
			}
		case hireLandEnv:
			if land {
				return "1"
			}
		}
		return ""
	}
	srv.cfg.HireAvailable = func() bool { return true }
	srv.cfg.RunCLI = fake.run
	return srv, out
}

func lifecycleCallLine(t *testing.T, id, name string, args map[string]interface{}, state string, action DecisionAction, capable bool) string {
	t.Helper()
	capabilities := map[string]interface{}{}
	if capable {
		capabilities["elicitation"] = map[string]interface{}{"form": map[string]interface{}{}}
	}
	params := map[string]interface{}{
		"_meta": map[string]interface{}{metaProtocolVersion: versionModern, metaClientCapabilities: capabilities},
		"name":  name, "arguments": args,
	}
	if state != "" {
		content := map[string]interface{}{}
		if action == DecisionAccept {
			content[confirmInputID] = true
		}
		params["requestState"] = state
		params["inputResponses"] = map[string]interface{}{confirmInputID: map[string]interface{}{"action": action, "content": content}}
	}
	raw, err := json.Marshal(map[string]interface{}{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": params})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func lifecycleStart(t *testing.T, srv *Server, out *bytes.Buffer, tool string, args map[string]interface{}, capable bool) (string, string) {
	t.Helper()
	response := oneResponse(t, srv, out, lifecycleCallLine(t, "first", tool, args, "", "", capable))
	result := resultObject(t, response)
	if result["resultType"] != resultTypeInputRequired {
		t.Fatalf("%s did not request confirmation: %#v", tool, result)
	}
	state, _ := result["requestState"].(string)
	requests, _ := result["inputRequests"].(map[string]interface{})
	request, _ := requests[confirmInputID].(map[string]interface{})
	message, _ := request["message"].(string)
	return state, message
}

func countLifecycleCalls(fake *lifecycleFakeCLI, subcommand, flag string) int {
	n := 0
	for _, args := range fake.calls {
		if len(args) >= 2 && args[0] == "hire" && args[1] == subcommand && (flag == "" || hasArg(args, flag)) {
			n++
		}
	}
	return n
}

func TestHireReviewHappyPathAndErrorEnvelope(t *testing.T) {
	fake := &lifecycleFakeCLI{}
	srv, _ := lifecycleServer(t, fake, true, false)
	result := srv.callHireReview(context.Background(), json.RawMessage(`{"plan_id":"eng_plan","diff_voice":"eng_voice","max_bytes":4096,"offset":12}`))
	if result.IsError || result.StructuredContent.(map[string]interface{})["family_engagement_id"] != "eng_plan" {
		t.Fatalf("review result = %+v", result)
	}
	want := []string{"hire", "harvest", "eng_plan", "--json", "--diff-voice", "eng_voice", "--max-bytes", "4096", "--offset", "12"}
	if !reflect.DeepEqual(fake.calls[0], want) {
		t.Fatalf("review argv = %q, want %q", fake.calls[0], want)
	}

	fake.reviewFailure = true
	result = srv.callHireReview(context.Background(), json.RawMessage(`{"plan_id":"eng_plan"}`))
	structured, _ := result.StructuredContent.(map[string]interface{})
	if !result.IsError || structured["kind"] != "cli_error" || strings.Contains(result.Content[0].Text, "private diagnostic") {
		t.Fatalf("review error envelope = %+v", result)
	}
}

func TestHireReviewPagingSendsABoundedDefault(t *testing.T) {
	argv, err := hireReviewArgv(json.RawMessage(`{"plan_id":"eng_plan","diff_voice":"eng_voice"}`))
	if err != nil || !reflect.DeepEqual(argv, []string{"hire", "harvest", "eng_plan", "--json", "--diff-voice", "eng_voice", "--max-bytes", "65536"}) {
		t.Fatalf("default page argv = %q, err=%v", argv, err)
	}
	argv, err = hireReviewArgv(json.RawMessage(`{"plan_id":"eng_plan","diff_voice":"eng_voice","offset":33554431}`))
	if err != nil || !reflect.DeepEqual(argv, []string{"hire", "harvest", "eng_plan", "--json", "--diff-voice", "eng_voice", "--max-bytes", "1", "--offset", "33554431"}) {
		t.Fatalf("tail page argv = %q, err=%v", argv, err)
	}
}

func TestHireLandAcceptUsesSealedPreviewID(t *testing.T) {
	fake := &lifecycleFakeCLI{}
	srv, out := lifecycleServer(t, fake, true, true)
	args := map[string]interface{}{"plan_id": "eng_plan", "voice": "eng_voice"}
	state, message := lifecycleStart(t, srv, out, peerHireLandTool.Name, args, true)
	for _, fact := range []string{"eng_voice", "override", "eng_winner", "refs/heads/main", lifecycleBaseOID, lifecycleVoiceOID, "3 files", "+21", "-5", "PeerRobots-closeout", "archived and kept", "its worktree removed (ignored files included) and its branch deleted"} {
		if !strings.Contains(message, fact) {
			t.Errorf("confirmation omits %q: %s", fact, message)
		}
	}
	response := oneResponse(t, srv, out, lifecycleCallLine(t, "accept", peerHireLandTool.Name, args, state, DecisionAccept, true))
	result := resultObject(t, response)
	structured, _ := result["structuredContent"].(map[string]interface{})
	if result["isError"] == true || structured["kind"] != "hire_land_receipt" || structured["preview_id"] != "lnd_00000000000000000000000000000001" {
		t.Fatalf("accepted land = %#v", result)
	}
	if countLifecycleCalls(fake, "land", "--apply") != 1 {
		t.Fatalf("apply calls = %q", fake.calls)
	}
	if fake.previewCount != 1 {
		t.Fatalf("modern retry created %d previews, want one: %q", fake.previewCount, fake.calls)
	}
	apply := fake.calls[len(fake.calls)-1]
	if got := apply[argIndex(apply, "--apply")+1]; got != "lnd_00000000000000000000000000000001" {
		t.Fatalf("applied model-derived preview %q", got)
	}
}

func TestHireLandDeclineCancelAndUnavailableNeverApply(t *testing.T) {
	for _, action := range []DecisionAction{DecisionDecline, DecisionCancel} {
		t.Run(string(action), func(t *testing.T) {
			fake := &lifecycleFakeCLI{}
			srv, out := lifecycleServer(t, fake, true, true)
			args := map[string]interface{}{"plan_id": "eng_plan"}
			state, _ := lifecycleStart(t, srv, out, peerHireLandTool.Name, args, true)
			result := resultObject(t, oneResponse(t, srv, out, lifecycleCallLine(t, "answer", peerHireLandTool.Name, args, state, action, true)))
			if result["isError"] == true || !strings.Contains(result["content"].([]interface{})[0].(map[string]interface{})["text"].(string), "not landed") {
				t.Fatalf("%s result = %#v", action, result)
			}
			if countLifecycleCalls(fake, "land", "--apply") != 0 {
				t.Fatalf("%s applied: %q", action, fake.calls)
			}
			if fake.previewCount != 1 {
				t.Fatalf("%s retry created %d previews, want one: %q", action, fake.previewCount, fake.calls)
			}
		})
	}

	t.Run("elicitation unavailable", func(t *testing.T) {
		fake := &lifecycleFakeCLI{}
		srv, out := lifecycleServer(t, fake, true, true)
		response := oneResponse(t, srv, out, lifecycleCallLine(t, "first", peerHireLandTool.Name, map[string]interface{}{"plan_id": "eng_plan"}, "", "", false))
		requireLifecycleError(t, resultObject(t, response), confirmCodeUnavailable)
		if len(fake.calls) != 0 {
			t.Fatalf("unavailable host crossed the CLI boundary: %q", fake.calls)
		}
	})
}

func requireLifecycleError(t *testing.T, result map[string]interface{}, code string) {
	t.Helper()
	content, _ := result["content"].([]interface{})
	text, _ := content[0].(map[string]interface{})["text"].(string)
	if result["isError"] != true || !strings.Contains(text, code) {
		t.Fatalf("result = %#v, want error %s", result, code)
	}
}

func TestHireLandPreviewRefusalPassesThrough(t *testing.T) {
	fake := &lifecycleFakeCLI{previewRefusal: true}
	srv, out := lifecycleServer(t, fake, true, true)
	response := oneResponse(t, srv, out, lifecycleCallLine(t, "first", peerHireLandTool.Name, map[string]interface{}{"plan_id": "eng_plan"}, "", "", true))
	result := resultObject(t, response)
	structured, _ := result["structuredContent"].(map[string]interface{})
	if result["isError"] != true || structured["kind"] != "cli_error" || structured["error"].(map[string]interface{})["code"] != "base_moved" {
		t.Fatalf("preview refusal = %#v", result)
	}
	if len(fake.calls) != 1 || countLifecycleCalls(fake, "land", "--apply") != 0 {
		t.Fatalf("preview refusal continued: %q", fake.calls)
	}
}

func TestHireLandModernStateRejectsTamperAndReplay(t *testing.T) {
	t.Run("tamper", func(t *testing.T) {
		fake := &lifecycleFakeCLI{}
		srv, out := lifecycleServer(t, fake, true, true)
		args := map[string]interface{}{"plan_id": "eng_plan"}
		state, _ := lifecycleStart(t, srv, out, peerHireLandTool.Name, args, true)
		raw, err := base64.RawURLEncoding.DecodeString(state)
		if err != nil {
			t.Fatal(err)
		}
		raw[len(raw)/2] ^= 1
		state = base64.RawURLEncoding.EncodeToString(raw)
		result := resultObject(t, oneResponse(t, srv, out, lifecycleCallLine(t, "tamper", peerHireLandTool.Name, args, state, DecisionAccept, true)))
		requireLifecycleError(t, result, confirmCodeStateInvalid)
		if countLifecycleCalls(fake, "land", "--apply") != 0 {
			t.Fatalf("tampered state applied: %q", fake.calls)
		}
	})

	t.Run("replay", func(t *testing.T) {
		fake := &lifecycleFakeCLI{}
		srv, out := lifecycleServer(t, fake, true, true)
		args := map[string]interface{}{"plan_id": "eng_plan"}
		state, _ := lifecycleStart(t, srv, out, peerHireLandTool.Name, args, true)
		oneResponse(t, srv, out, lifecycleCallLine(t, "accept", peerHireLandTool.Name, args, state, DecisionAccept, true))
		result := resultObject(t, oneResponse(t, srv, out, lifecycleCallLine(t, "replay", peerHireLandTool.Name, args, state, DecisionAccept, true)))
		requireLifecycleError(t, result, confirmCodeReplay)
		if countLifecycleCalls(fake, "land", "--apply") != 1 {
			t.Fatalf("replay applied twice: %q", fake.calls)
		}
	})
}

func TestHireLandModernRetryRejectsChangedArgumentsBeforeCLI(t *testing.T) {
	fake := &lifecycleFakeCLI{}
	srv, out := lifecycleServer(t, fake, true, true)
	args := map[string]interface{}{"plan_id": "eng_plan", "voice": "eng_voice"}
	state, _ := lifecycleStart(t, srv, out, peerHireLandTool.Name, args, true)
	changed := map[string]interface{}{"plan_id": "eng_plan", "voice": "eng_winner"}
	result := resultObject(t, oneResponse(t, srv, out, lifecycleCallLine(t, "changed", peerHireLandTool.Name, changed, state, DecisionAccept, true)))
	requireLifecycleError(t, result, confirmCodeArgumentsMismatch)
	if fake.previewCount != 1 || len(fake.calls) != 1 {
		t.Fatalf("changed arguments crossed the CLI boundary: %q", fake.calls)
	}
}

func TestLegacyLifecycleIgnoresModernRequestState(t *testing.T) {
	srv, _ := lifecycleServer(t, &lifecycleFakeCLI{}, true, true)
	binding, continuing, err := srv.continuationBinding(ConfirmationCall{Era: eraLegacy, Params: json.RawMessage(`{"requestState":"attacker-controlled"}`)})
	if err != nil || continuing || binding != nil {
		t.Fatalf("legacy requestState was consumed: binding=%q continuing=%t err=%v", binding, continuing, err)
	}
}

func TestHireLandRefusesUnknownPreviewSemantics(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(map[string]interface{})
	}{
		{name: "voice source", mutate: func(value map[string]interface{}) { value["voice_source"] = "mystery" }},
		{name: "bead action", mutate: func(value map[string]interface{}) { value["bead_action"] = "archive" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &lifecycleFakeCLI{previewResult: mutateLifecycleJSON(lifecyclePreview("lnd_00000000000000000000000000000001"), tc.mutate)}
			srv, out := lifecycleServer(t, fake, true, true)
			result := resultObject(t, oneResponse(t, srv, out, lifecycleCallLine(t, "first", peerHireLandTool.Name, map[string]interface{}{"plan_id": "eng_plan"}, "", "", true)))
			requireLifecycleError(t, result, "peer hire land returned unknown")
			if countLifecycleCalls(fake, "land", "--apply") != 0 {
				t.Fatalf("invalid preview applied: %q", fake.calls)
			}
		})
	}
}

func TestHireLifecycleReceiptsFlagPartialEffects(t *testing.T) {
	partialLand := mutateLifecycleJSON(lifecycleReceipt("lnd_00000000000000000000000000000001"), func(value map[string]interface{}) {
		bead := value["bead"].(map[string]interface{})
		bead["status"] = "close_unconfirmed"
		bead["error"] = "connection reset after write"
	})
	fake := &lifecycleFakeCLI{landResult: partialLand}
	srv, _ := lifecycleServer(t, fake, true, true)
	result, _ := srv.callHireLifecycleCLI(context.Background(), peerHireLandTool.Name, []string{"hire", "land", "eng_plan", "--apply", "lnd_00000000000000000000000000000001", "--json"}, true)
	if !result.IsError {
		t.Fatalf("unconfirmed bead close reported success: %+v", result)
	}
	wrongWorktree := mutateLifecycleJSON(lifecycleReceipt("lnd_00000000000000000000000000000001"), func(value map[string]interface{}) {
		worktree := value["worktrees"].([]interface{})[0].(map[string]interface{})
		worktree["status"] = "kept"
		worktree["proof"] = "none"
		worktree["branch"] = "branch_kept"
	})
	fake = &lifecycleFakeCLI{landResult: wrongWorktree}
	srv, _ = lifecycleServer(t, fake, true, true)
	result, _ = srv.callHireLifecycleCLI(context.Background(), peerHireLandTool.Name, []string{"hire", "land", "eng_plan", "--apply", "lnd_00000000000000000000000000000001", "--json"}, true)
	if !result.IsError {
		t.Fatalf("a kept worktree without an archive reported success: %+v", result)
	}
	deletedButKept := mutateLifecycleJSON(lifecycleReceipt("lnd_00000000000000000000000000000001"), func(value map[string]interface{}) {
		worktree := value["worktrees"].([]interface{})[0].(map[string]interface{})
		worktree["status"] = "kept"
	})
	fake = &lifecycleFakeCLI{landResult: deletedButKept}
	srv, _ = lifecycleServer(t, fake, true, true)
	result, _ = srv.callHireLifecycleCLI(context.Background(), peerHireLandTool.Name, []string{"hire", "land", "eng_plan", "--apply", "lnd_00000000000000000000000000000001", "--json"}, true)
	if !result.IsError {
		t.Fatalf("a deleted branch with a kept worktree reported success: %+v", result)
	}

	fake = &lifecycleFakeCLI{}
	srv, _ = lifecycleServer(t, fake, true, true)
	result, _ = srv.callHireLifecycleCLI(context.Background(), peerHireAbandonTool.Name, []string{"hire", "kill", "eng_plan", "--remove-worktrees", "--json"}, true)
	if result.IsError {
		t.Fatalf("normal abandon outcome=error was treated as a CLI failure: %+v", result)
	}

	partialAbandon := mutateLifecycleJSON(lifecycleAbandonReceipt(), func(value map[string]interface{}) {
		value["warnings"] = []interface{}{"worktree is dirty; archived and preserved"}
		voice := value["voices"].([]interface{})[0].(map[string]interface{})
		voice["worktree"] = map[string]interface{}{"removed": false, "archived_at": "/archive/eng_voice", "preserved_dirty": true, "already_gone": false}
	})
	fake = &lifecycleFakeCLI{abandonResult: partialAbandon}
	srv, _ = lifecycleServer(t, fake, true, true)
	result, _ = srv.callHireLifecycleCLI(context.Background(), peerHireAbandonTool.Name, []string{"hire", "kill", "eng_plan", "--remove-worktrees", "--json"}, true)
	if !result.IsError {
		t.Fatalf("preserved dirty worktree reported success: %+v", result)
	}
}

func TestHireLifecycleGatesHideAndRefuseBeforeCLI(t *testing.T) {
	for _, tc := range []struct {
		name                string
		experimental, land  bool
		available           bool
		wantReview, wantMut bool
	}{
		{"unset", false, false, true, false, false},
		{"no hire authority", true, true, false, false, false},
		{"review only", true, false, true, true, false},
		{"both gates", true, true, true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &lifecycleFakeCLI{}
			srv, _ := lifecycleServer(t, fake, tc.experimental, tc.land)
			srv.cfg.HireAvailable = func() bool { return tc.available }
			names := listedTools(t, srv)
			if hasTool(names, peerHireReviewTool.Name) != tc.wantReview || hasTool(names, peerHireLandTool.Name) != tc.wantMut || hasTool(names, peerHireAbandonTool.Name) != tc.wantMut {
				t.Fatalf("listed tools = %v", names)
			}
			if !tc.wantReview {
				if r := srv.callHireReview(context.Background(), json.RawMessage(`{"plan_id":"eng_plan"}`)); !r.IsError {
					t.Fatal("hidden review callable")
				}
			}
			if !tc.wantMut {
				for _, name := range []string{peerHireLandTool.Name, peerHireAbandonTool.Name} {
					params, _ := json.Marshal(map[string]interface{}{"name": name, "arguments": map[string]interface{}{"plan_id": "eng_plan"}})
					res, rpcErr := srv.handleToolsCall(context.Background(), params, eraLegacy)
					if rpcErr != nil || !res.(*toolResult).IsError {
						t.Fatalf("hidden %s call = %#v, %v", name, res, rpcErr)
					}
				}
			}
			if !tc.wantReview || !tc.wantMut {
				if len(fake.calls) != 0 {
					t.Fatalf("gate crossed CLI boundary: %q", fake.calls)
				}
			}
		})
	}
}

func TestHireAbandonAcceptAndDecline(t *testing.T) {
	for _, action := range []DecisionAction{DecisionAccept, DecisionDecline} {
		t.Run(string(action), func(t *testing.T) {
			fake := &lifecycleFakeCLI{}
			srv, out := lifecycleServer(t, fake, true, true)
			args := map[string]interface{}{"plan_id": "eng_plan"}
			state, message := lifecycleStart(t, srv, out, peerHireAbandonTool.Name, args, true)
			for _, fact := range []string{"peer/codex-eng_voice", "peer/codex-eng_winner", lifecycleVoiceOID, "removed if it remains safe and clean", "Dirty worktrees are archived and preserved", "PeerRobots-closeout", "released, not closed"} {
				if !strings.Contains(message, fact) {
					t.Errorf("abandon confirmation omits %q: %s", fact, message)
				}
			}
			result := resultObject(t, oneResponse(t, srv, out, lifecycleCallLine(t, "answer", peerHireAbandonTool.Name, args, state, action, true)))
			killCalls := countLifecycleCalls(fake, "kill", "")
			if action == DecisionAccept {
				structured, _ := result["structuredContent"].(map[string]interface{})
				if result["isError"] == true || structured["kind"] != "hire_abandon" || killCalls != 1 {
					t.Fatalf("accepted abandon = %#v calls=%q", result, fake.calls)
				}
				want := []string{"hire", "kill", "eng_plan", "--remove-worktrees", "--json"}
				if !reflect.DeepEqual(fake.calls[len(fake.calls)-1], want) {
					t.Fatalf("abandon argv = %q, want %q", fake.calls[len(fake.calls)-1], want)
				}
			} else if result["isError"] == true || killCalls != 0 {
				t.Fatalf("declined abandon = %#v calls=%q", result, fake.calls)
			}
		})
	}
}

func TestHireAbandonRequiresAConcretePlanSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(map[string]interface{})
	}{
		{name: "voice id input", mutate: func(value map[string]interface{}) {
			value["parent_engagement_id"] = "eng_plan"
			value["family_engagement_id"] = "eng_plan"
		}},
		{name: "no voices", mutate: func(value map[string]interface{}) { value["voices"] = []interface{}{} }},
		{name: "missing branch", mutate: func(value map[string]interface{}) {
			delete(value["voices"].([]interface{})[0].(map[string]interface{}), "branch")
		}},
		{name: "missing head", mutate: func(value map[string]interface{}) {
			value["voices"].([]interface{})[0].(map[string]interface{})["head_oid"] = nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			harvest := mutateLifecycleJSON(lifecycleHarvest(), tc.mutate)
			planID := "eng_plan"
			if tc.name == "voice id input" {
				planID = "eng_voice"
			}
			fake := &lifecycleFakeCLI{harvestResults: [][]byte{harvest}}
			srv, out := lifecycleServer(t, fake, true, true)
			result := resultObject(t, oneResponse(t, srv, out, lifecycleCallLine(t, "first", peerHireAbandonTool.Name, map[string]interface{}{"plan_id": planID}, "", "", true)))
			if result["isError"] != true || countLifecycleCalls(fake, "kill", "") != 0 {
				t.Fatalf("unsafe abandon snapshot = %#v calls=%q", result, fake.calls)
			}
		})
	}
}

func TestHireAbandonCancelUnavailableAndBindingChange(t *testing.T) {
	t.Run("cancel", func(t *testing.T) {
		fake := &lifecycleFakeCLI{}
		srv, out := lifecycleServer(t, fake, true, true)
		args := map[string]interface{}{"plan_id": "eng_plan"}
		state, _ := lifecycleStart(t, srv, out, peerHireAbandonTool.Name, args, true)
		result := resultObject(t, oneResponse(t, srv, out, lifecycleCallLine(t, "cancel", peerHireAbandonTool.Name, args, state, DecisionCancel, true)))
		if result["isError"] == true || countLifecycleCalls(fake, "kill", "") != 0 {
			t.Fatalf("cancelled abandon = %#v calls=%q", result, fake.calls)
		}
	})

	t.Run("unavailable", func(t *testing.T) {
		fake := &lifecycleFakeCLI{}
		srv, out := lifecycleServer(t, fake, true, true)
		result := resultObject(t, oneResponse(t, srv, out, lifecycleCallLine(t, "first", peerHireAbandonTool.Name, map[string]interface{}{"plan_id": "eng_plan"}, "", "", false)))
		requireLifecycleError(t, result, confirmCodeUnavailable)
		if len(fake.calls) != 0 {
			t.Fatalf("unavailable abandon crossed the CLI boundary: %q", fake.calls)
		}
	})

	t.Run("binding changed", func(t *testing.T) {
		changed := mutateLifecycleJSON(lifecycleHarvest(), func(value map[string]interface{}) {
			value["voices"].([]interface{})[0].(map[string]interface{})["head_oid"] = "4444444444444444444444444444444444444444"
		})
		fake := &lifecycleFakeCLI{harvestResults: [][]byte{lifecycleHarvest(), changed}}
		srv, out := lifecycleServer(t, fake, true, true)
		args := map[string]interface{}{"plan_id": "eng_plan"}
		state, _ := lifecycleStart(t, srv, out, peerHireAbandonTool.Name, args, true)
		result := resultObject(t, oneResponse(t, srv, out, lifecycleCallLine(t, "accept", peerHireAbandonTool.Name, args, state, DecisionAccept, true)))
		requireLifecycleError(t, result, confirmCodeBindingMismatch)
		if countLifecycleCalls(fake, "kill", "") != 0 || fake.harvestCount != 2 {
			t.Fatalf("changed binding killed or skipped revalidation: %q", fake.calls)
		}
	})
}

func TestAbandonBindingCoversRemovalSnapshot(t *testing.T) {
	base := abandonSnapshot{PlanID: "eng_plan", Voices: []abandonVoiceSnapshot{{EngagementID: "eng_voice", Branch: "peer/codex-eng_voice", HeadOID: lifecycleVoiceOID, State: "idle"}}}
	want := string(abandonBinding(base))
	mutations := []abandonSnapshot{base, base, base}
	mutations[0].Voices = append([]abandonVoiceSnapshot(nil), base.Voices...)
	mutations[0].Voices[0].HeadOID = lifecycleBaseOID
	mutations[1].Voices = append([]abandonVoiceSnapshot(nil), base.Voices...)
	mutations[1].Voices[0].State = "error"
	mutations[2].Voices = append([]abandonVoiceSnapshot(nil), base.Voices...)
	mutations[2].Voices[0].WorktreeAbsent = true
	for i, mutation := range mutations {
		if got := string(abandonBinding(mutation)); got == want {
			t.Fatalf("snapshot mutation %d left abandon binding unchanged", i)
		}
	}
}

func lifecycleLegacyToolCall(id, name string, args map[string]interface{}) map[string]interface{} {
	return map[string]interface{}{"jsonrpc": "2.0", "id": id, "method": "tools/call", "params": map[string]interface{}{"name": name, "arguments": args}}
}

func TestHireLifecycleLegacyConfirmation(t *testing.T) {
	for _, toolName := range []string{peerHireLandTool.Name, peerHireAbandonTool.Name} {
		for _, action := range []DecisionAction{DecisionAccept, DecisionDecline} {
			t.Run(toolName+"/"+string(action), func(t *testing.T) {
				fake := &lifecycleFakeCLI{}
				srv, _ := lifecycleServer(t, fake, true, true)
				client := startConfirmWireClient(t, srv)
				client.send(t, legacyInit(true))
				_ = client.receive(t)
				client.send(t, lifecycleLegacyToolCall("call", toolName, map[string]interface{}{"plan_id": "eng_plan"}))
				request := client.receive(t)
				if request["method"] != "elicitation/create" {
					t.Fatalf("legacy confirmation request = %#v", request)
				}
				content := map[string]interface{}{}
				if action == DecisionAccept {
					content[confirmInputID] = true
				}
				client.send(t, map[string]interface{}{"jsonrpc": "2.0", "id": responseID(request), "result": map[string]interface{}{"action": action, "content": content}})
				result := resultObject(t, client.receive(t))
				effects := countLifecycleCalls(fake, "kill", "") + countLifecycleCalls(fake, "land", "--apply")
				if action == DecisionAccept && (result["isError"] == true || effects != 1) {
					t.Fatalf("legacy accept = %#v calls=%q", result, fake.calls)
				}
				if action == DecisionDecline && (result["isError"] == true || effects != 0) {
					t.Fatalf("legacy decline = %#v calls=%q", result, fake.calls)
				}
				client.close(t)
			})
		}

		t.Run(toolName+"/unavailable", func(t *testing.T) {
			fake := &lifecycleFakeCLI{}
			srv, _ := lifecycleServer(t, fake, true, true)
			client := startConfirmWireClient(t, srv)
			client.send(t, legacyInit(false))
			_ = client.receive(t)
			client.send(t, lifecycleLegacyToolCall("call", toolName, map[string]interface{}{"plan_id": "eng_plan"}))
			result := resultObject(t, client.receive(t))
			requireLifecycleError(t, result, confirmCodeUnavailable)
			if len(fake.calls) != 0 {
				t.Fatalf("legacy unavailable crossed the CLI boundary: %q", fake.calls)
			}
			client.close(t)
		})
	}
}

func TestHireLandLegacyCancellationStillCancelsConfirmation(t *testing.T) {
	fake := &lifecycleFakeCLI{}
	srv, _ := lifecycleServer(t, fake, true, true)
	client := startConfirmWireClient(t, srv)
	client.send(t, legacyInit(true))
	_ = client.receive(t)
	client.send(t, lifecycleLegacyToolCall("call", peerHireLandTool.Name, map[string]interface{}{"plan_id": "eng_plan"}))
	request := client.receive(t)
	if request["method"] != "elicitation/create" {
		t.Fatalf("legacy confirmation request = %#v", request)
	}
	client.send(t, map[string]interface{}{"jsonrpc": "2.0", "method": "notifications/cancelled", "params": map[string]interface{}{"requestId": "call"}})
	cancelled := client.receive(t)
	if cancelled["method"] != "notifications/cancelled" || countLifecycleCalls(fake, "land", "--apply") != 0 {
		t.Fatalf("legacy cancellation = %#v calls=%q", cancelled, fake.calls)
	}
	client.close(t)
}

func TestHireLifecycleToolsListGolden(t *testing.T) {
	srv, out := lifecycleServer(t, &lifecycleFakeCLI{}, true, true)
	responses := runLines(t, srv, out, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	actual, err := json.MarshalIndent(responses[0]["result"], "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile("hire_lifecycle_tools_list.golden.json", append(actual, '\n'), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	expected, err := os.ReadFile("hire_lifecycle_tools_list.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.TrimSpace(hireLifecycleGoldenForPlatform(strings.ReplaceAll(string(expected), "\r\n", "\n")))
	if strings.TrimSpace(string(actual)) != want {
		t.Fatalf("experimental hire lifecycle tools/list contract drift:\n%s", actual)
	}
	for _, tool := range responses[0]["result"].(map[string]interface{})["tools"].([]interface{}) {
		item := tool.(map[string]interface{})
		name, _ := item["name"].(string)
		if name == peerHireTool.Name && (!strings.Contains(item["description"].(string), peerHireReviewTool.Name) || strings.Contains(item["description"].(string), hireCloseoutSteps)) {
			t.Fatalf("listed lifecycle left stale peer_hire description: %s", item["description"])
		}
		if name == peerHireLandTool.Name || name == peerHireAbandonTool.Name {
			annotations := item["annotations"].(map[string]interface{})
			meta := item["_meta"].(map[string]interface{})
			if annotations["destructiveHint"] != true || annotations["idempotentHint"] != false || annotations["openWorldHint"] != false || meta["anthropic/requiresUserInteraction"] != true {
				t.Errorf("%s surface = %#v", name, item)
			}
		}
	}
}

func hireLifecycleGoldenForPlatform(golden string) string {
	if runtime.GOOS != "windows" {
		return golden
	}
	return strings.ReplaceAll(golden,
		"Current eligible examples are codex, gemini, copilot;",
		"Current eligible examples are codex, gemini;")
}
