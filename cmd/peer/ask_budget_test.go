package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/askbudget"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestAskCLIDenialBeforeSpawnAcrossWaitModes(t *testing.T) {
	for _, mode := range []string{"sync", "detach", "timeout", "default_timeout"} {
		t.Run(mode, func(t *testing.T) {
			l, out, errout, root := askJSONHarness(t, "success")
			t.Setenv("PEER_ASK_LIMIT", "1")
			if code := runAsk([]string{"codex", "fixture", "--json"}, out, errout); code != exitOK {
				t.Fatalf("positive control %d", code)
			}
			if l.calls != 1 {
				t.Fatal("positive did not invoke")
			}
			old := startAskWorkerProcess
			t.Cleanup(func() { startAskWorkerProcess = old })
			spawns := 0
			startAskWorkerProcess = func(*exec.Cmd) error { spawns++; return nil }
			args := []string{"codex", "denied", "--json"}
			switch mode {
			case "detach":
				args = append(args, "--detach")
			case "timeout":
				args = append(args, "--timeout", "1ms")
			case "default_timeout":
				t.Setenv("PEER_ASK_TIMEOUT", "1ms")
			}
			out, errout = withFakeStdio(t, t.TempDir(), "")
			if code := runAsk(args, out, errout); code != exitRefused {
				t.Fatalf("denial exit %d stderr=%s", code, readFile(t, errout.Name()))
			}
			got := oneAskJSONObject(t, readFile(t, out.Name()))
			if got["engagement_id"] != nil || got["error"].(map[string]interface{})["code"] != "budget_exceeded" || got["budget"] == nil || spawns != 0 || l.calls != 1 {
				t.Fatalf("denial crossed boundary %#v spawns%d invokes%d", got, spawns, l.calls)
			}
			rows, _ := filepath.Glob(filepath.Join(root, "registry", "eng_*.json"))
			if len(rows) != 1 {
				t.Fatalf("denied mint rows %d", len(rows))
			}
		})
	}
}
func TestAskCLIWrappedCodesAndOffDisclosure(t *testing.T) {
	code, kind, id, _ := askErrorFacts(fmt.Errorf("outer: %w", &engage.AskTransactionError{Cause: &askbudget.Error{Code: "budget_exceeded"}, EngagementID: "eng_unpublished"}))
	if code != exitRefused || kind != "budget_exceeded" || id != "" {
		t.Fatalf("wrapped denial %d %s %s", code, kind, id)
	}
	_, out, errout, _ := askJSONHarness(t, "success")
	t.Setenv("PEER_ASK_LIMIT", "off")
	if code := runAsk([]string{"codex", "fixture"}, out, errout); code != exitOK {
		t.Fatal(code)
	}
	if !strings.Contains(readFile(t, errout.Name()), "admission off") {
		t.Fatal("off not disclosed")
	}
	out, errout = withFakeStdio(t, t.TempDir(), "")
	t.Setenv("PEER_ASK_LIMIT", "invalid")
	if code := runAsk([]string{"codex", "fixture", "--json"}, out, errout); code != exitUsage {
		t.Fatal(code)
	}
	got := oneAskJSONObject(t, readFile(t, out.Name()))
	if got["budget"] != nil || got["error"].(map[string]interface{})["code"] != "budget_config_invalid" {
		t.Fatalf("invalid config misleading %+v", got)
	}
}
func TestAskCLISpawnFailureRetainsOffAdmission(t *testing.T) {
	_, out, errout, root := askJSONHarness(t, "success")
	t.Setenv("PEER_ASK_LIMIT", "off")
	old := startAskWorkerProcess
	t.Cleanup(func() { startAskWorkerProcess = old })
	startAskWorkerProcess = func(*exec.Cmd) error { return errors.New("fixture spawn") }
	if code := runAsk([]string{"codex", "fixture", "--detach", "--json"}, out, errout); code != exitTransactionError {
		t.Fatal(code)
	}
	got := oneAskJSONObject(t, readFile(t, out.Name()))
	b := got["budget"].(map[string]interface{})
	if b["decision"].(map[string]interface{})["mode"] != "off" || got["engagement_id"] == nil {
		t.Fatal(got)
	}
	if _, e := os.Stat(filepath.Join(root, "registry", got["engagement_id"].(string)+".json")); e != nil {
		t.Fatal(e)
	}
}

func TestAskTimeoutCorruptLookupRetainsOriginalCustody(t *testing.T) {
	_, out, errout, root := askJSONHarness(t, "success")
	if code := runAsk([]string{"codex", "fixture", "--json"}, out, errout); code != exitOK {
		t.Fatal(code)
	}
	var prior struct {
		ID     string            `json:"engagement_id"`
		Budget *engage.AskBudget `json:"budget"`
	}
	if e := json.Unmarshal([]byte(readFile(t, out.Name())), &prior); e != nil || prior.Budget == nil {
		t.Fatalf("positive receipt: %v", e)
	}
	if e := os.WriteFile(filepath.Join(root, "registry", ".ask-admissions.state"), []byte("corrupt fixture"), 0600); e != nil {
		t.Fatal(e)
	}
	out, errout = withFakeStdio(t, t.TempDir(), "")
	opts := engage.AskOptions{RegistryRoot: filepath.Join(root, "registry"), EnvelopeRoot: os.Getenv("PEER_ENVELOPE_ROOT")}
	if code := finishTimedAsk(out, errout, true, opts, prior.ID, prior.Budget); code != exitTransactionError {
		t.Fatal(code)
	}
	var got struct {
		Budget *engage.AskBudget `json:"budget"`
		Error  struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if e := json.Unmarshal([]byte(readFile(t, out.Name())), &got); e != nil || got.Error.Code != "budget_evidence_invalid" || !reflect.DeepEqual(got.Budget, prior.Budget) {
		t.Fatalf("lookup error lost known custody %+v %v", got, e)
	}
}
