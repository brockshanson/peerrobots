package main

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestHonorFenceDisclosureSurvivesAskAndResultJSON(t *testing.T) {
	_, out, errout, _ := askJSONHarness(t, "honor-disclosure")
	if code := runAsk([]string{"codex", "show fence disclosure", "--json"}, out, errout); code != exitOK {
		t.Fatalf("ask exit=%d stderr=%s", code, readFile(t, errout.Name()))
	}
	ask := oneAskJSONObject(t, readFile(t, out.Name()))
	id, _ := ask["engagement_id"].(string)
	if id == "" {
		t.Fatalf("ask omitted engagement id: %#v", ask)
	}
	assertHonorFenceDisclosure(t, ask)

	replayOut, replayErr := withFakeStdio(t, t.TempDir(), "")
	if code := runResult([]string{id, "--json"}, replayOut, replayErr); code != exitOK {
		t.Fatalf("result exit=%d stderr=%s", code, readFile(t, replayErr.Name()))
	}
	var replay map[string]interface{}
	if err := json.Unmarshal([]byte(readFile(t, replayOut.Name())), &replay); err != nil {
		t.Fatalf("result JSON: %v", err)
	}
	assertHonorFenceDisclosure(t, replay)

	if got, want := ask["fence"], replay["fence"]; !sameJSON(t, got, want) {
		t.Fatalf("ask/result fence disclosure differs:\nask=%#v\nresult=%#v", got, want)
	}

	humanOut, humanErr := withFakeStdio(t, t.TempDir(), "")
	if code := runResult([]string{id}, humanOut, humanErr); code != exitOK {
		t.Fatalf("human result exit=%d stderr=%s", code, readFile(t, humanErr.Name()))
	}
	if header := readFile(t, humanErr.Name()); !strings.Contains(header, "not enforced  net") {
		t.Fatalf("human result header omitted honor slat: %q", header)
	}
}

func TestEnforcedFenceDoesNotPadResultJSON(t *testing.T) {
	_, out, errout, _ := askJSONHarness(t, "fully-enforced")
	if code := runAsk([]string{"codex", "fully enforced fence", "--json"}, out, errout); code != exitOK {
		t.Fatalf("ask exit=%d stderr=%s", code, readFile(t, errout.Name()))
	}
	output := oneAskJSONObject(t, readFile(t, out.Name()))
	if _, present := output["fence"]; present {
		t.Fatalf("fully enforced profile emitted fence summary: %#v", output["fence"])
	}
	for _, warning := range output["warnings"].([]interface{}) {
		if strings.Contains(warning.(string), "fence limit not enforced: ") {
			t.Fatalf("fully enforced profile emitted honor warning: %#v", output["warnings"])
		}
	}
}

func assertHonorFenceDisclosure(t *testing.T, output map[string]interface{}) {
	t.Helper()
	summary, ok := output["fence"].(map[string]interface{})
	if !ok {
		t.Fatalf("missing structured fence summary: %#v", output)
	}
	honor, ok := summary["honor"].([]interface{})
	if !ok || len(honor) != 1 {
		t.Fatalf("fence honor = %#v, want exactly the downgraded net slat", summary["honor"])
	}
	slat, ok := honor[0].(map[string]interface{})
	if !ok || slat["slat"] != string(fence.SlatNet) || slat["honor_reason"] != string(fence.ReasonUnmeasured) ||
		slat["detail"] != "fixture version gate prevented the network fence probe" {
		t.Fatalf("honor disclosure = %#v", honor[0])
	}
	warnings, ok := output["warnings"].([]interface{})
	if !ok {
		t.Fatalf("warnings missing: %#v", output)
	}
	for _, warning := range warnings {
		text, _ := warning.(string)
		if strings.Contains(text, "fence limit not enforced: net") && strings.Contains(text, "reason=unmeasured") && strings.Contains(text, "fixture version gate") {
			return
		}
	}
	t.Fatalf("warnings do not disclose the honor downgrade: %#v", warnings)
}

func sameJSON(t *testing.T, got, want interface{}) bool {
	t.Helper()
	gotJSON, gotErr := json.Marshal(got)
	wantJSON, wantErr := json.Marshal(want)
	if gotErr != nil || wantErr != nil {
		t.Fatalf("marshal comparison: got=%v want=%v", gotErr, wantErr)
	}
	return string(gotJSON) == string(wantJSON)
}
