package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultjson"
)

type askJSONTestLauncher struct {
	detachTestLauncher
	mode  string
	calls int
}

func (l *askJSONTestLauncher) NoFSWriteTool() bool { return true }
func (l *askJSONTestLauncher) PreflightSignIn(_ context.Context, _ *driver.Engagement) error {
	if l.mode == "signin-refusal" {
		return &driver.SignInError{Seat: l.Seat(), Code: driver.SignInNotSignedIn, Message: "codex is not signed in"}
	}
	return nil
}
func (l *askJSONTestLauncher) Fence(req fence.Request) (fence.Profile, error) {
	if l.mode == "fence-refusal" {
		return nil, errors.New("fixture fence refusal")
	}
	if l.mode == "fully-enforced" {
		profile := make(fence.Profile, len(fence.AllSlats))
		for _, slat := range fence.AllSlats {
			profile[slat] = fence.SlatProfile{Mode: req[slat], Enforcement: fence.Enforced}
		}
		return profile, nil
	}
	if l.mode == "honor-disclosure" {
		detail := "fixture version gate prevented the network fence probe"
		profile := make(fence.Profile, len(fence.AllSlats))
		for _, slat := range fence.AllSlats {
			profile[slat] = fence.SlatProfile{Mode: req[slat], Enforcement: fence.Enforced}
		}
		profile[fence.SlatNet] = fence.SlatProfile{
			Mode:        req[fence.SlatNet],
			Enforcement: fence.Honor,
			HonorReason: fence.ReasonUnmeasured,
			Detail:      &detail,
		}
		return profile, nil
	}
	return l.detachTestLauncher.Fence(req)
}
func (l *askJSONTestLauncher) Invoke(_ context.Context, e *driver.Engagement, request string) (*envelope.Envelope, error) {
	l.calls++
	if l.mode == "capture-failure" {
		return nil, errors.New("fixture failed capture")
	}
	env := &envelope.Envelope{EnvelopeVersion: envelope.Version, EngagementID: e.EngagementID, Turn: e.Turn, Seat: string(e.Seat), DriverTier: string(l.Tier()), Status: envelope.StatusSuccess, Continuation: envelope.NoneContinuation(), Model: envelope.UnverifiedModel(e.ModelRequested), Usage: envelope.UnreportedUsage(), StartedAt: time.Now().UTC().Format(time.RFC3339), EndedAt: time.Now().UTC().Format(time.RFC3339)}
	body := "answer:" + request
	if l.mode == "reported" {
		observed := "fixture-observed"
		source := "fixture-wire"
		env.Model.Observed = &observed
		env.Model.Source = &source
		env.Model.Verification = envelope.Mismatch
		env.Usage = reportedUsage(17, 9)
	}
	if l.mode == "provider-failure" || l.mode == "provider-partial" {
		env.Status = envelope.StatusError
		env.Error = &envelope.Error{Code: "fixture_provider_error", Message: "fixture failure"}
	}
	if l.mode == "provider-refusal" {
		env.Status = envelope.StatusRefused
		env.Error = &envelope.Error{Code: "provider_refused", Message: "fixture refusal"}
	}
	if l.mode == "truncated" {
		env.Status = envelope.StatusTruncated
		env.Error = &envelope.Error{Code: "fixture_truncated", Message: "fixture truncated"}
	}
	if l.mode != "provider-failure" && l.mode != "provider-refusal" {
		ref, err := blob.Write(os.Getenv("PEER_BLOB_ROOT"), []byte(body))
		if err != nil {
			return nil, err
		}
		env.Response = &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes}
		if l.mode == "corrupt" {
			if err := os.WriteFile(ref.Path, []byte("UNVERIFIED BAD BYTES"), 0600); err != nil {
				return nil, err
			}
		}
		if l.mode == "missing" {
			if err := os.Remove(ref.Path); err != nil {
				return nil, err
			}
		}
	}
	if l.mode == "later-turn" {
		later := *env
		later.Turn = 99
		ref, err := blob.Write(os.Getenv("PEER_BLOB_ROOT"), []byte("wrong later answer"))
		if err != nil {
			return nil, err
		}
		later.Response = &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes}
		granted, _ := l.Fence(engageRequestForJSONFixture())
		later.Fence = granted
		later.FenceBasis = fence.BasisApplied
		if _, _, err := envelope.Store(os.Getenv("PEER_ENVELOPE_ROOT"), &later); err != nil {
			return nil, err
		}
	}
	return env, nil
}
func engageRequestForJSONFixture() fence.Request {
	return fence.Request{fence.SlatFS: "worktree", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatLedger: "none", fence.SlatSecrets: "deny"}
}
func resolveJSONTestLauncher(_ string, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
	return &askJSONTestLauncher{mode: os.Getenv("PEER_TEST_ASK_JSON_MODE")}, model, effort, nil
}

func askJSONHarness(t *testing.T, mode string) (*askJSONTestLauncher, *os.File, *os.File, string) {
	t.Helper()
	_, out, errout, root := briefHarness(t, false, "")
	l := &askJSONTestLauncher{mode: mode}
	resolveAskLauncher = func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		if seat != "codex" {
			return nil, "", "", errors.New("unknown fixture seat")
		}
		return l, model, effort, nil
	}
	return l, out, errout, root
}
func oneAskJSONObject(t *testing.T, raw string) map[string]interface{} {
	t.Helper()
	if !strings.HasSuffix(raw, "\n") {
		t.Fatalf("JSON lacks trailing newline: %q", raw)
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	var got map[string]interface{}
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("invalid JSON: %v %q", err, raw)
	}
	var extra interface{}
	if err := dec.Decode(&extra); err != io.EOF {
		t.Fatalf("stdout has extra content: %v %q", err, raw)
	}
	return got
}
func TestAskJSONCompletedMatchesExactResultReadback(t *testing.T) {
	for _, mode := range []string{"success", "reported", "provider-failure", "provider-partial", "provider-refusal", "capture-failure", "truncated", "fence-refusal", "signin-refusal", "honor-disclosure", "corrupt", "missing", "later-turn"} {
		t.Run(mode, func(t *testing.T) {
			l, out, errout, _ := askJSONHarness(t, mode)
			code := runAsk([]string{"codex", "literal ' $()\n", "--json"}, out, errout)
			want := exitOK
			switch mode {
			case "provider-failure", "provider-partial", "capture-failure":
				want = exitProviderFailed
			case "provider-refusal", "fence-refusal", "signin-refusal":
				want = exitRefused
			case "corrupt", "missing":
				want = exitTransactionError
			}
			if code != want {
				t.Fatalf("exit=%d want=%d stderr=%s", code, want, readFile(t, errout.Name()))
			}
			got := oneAskJSONObject(t, readFile(t, out.Name()))
			if mode == "signin-refusal" {
				errWire, ok := got["error"].(map[string]interface{})
				if !ok || errWire["code"] != "sign_in_required" || l.calls != 0 {
					t.Fatalf("sign-in refusal wire=%#v invoke_calls=%d", got, l.calls)
				}
			}
			if mode == "honor-disclosure" {
				assertHonorFenceDisclosure(t, got)
			}
			model, ok := got["model"].(map[string]interface{})
			if !ok {
				t.Fatalf("missing model metadata: %#v", got)
			}
			usage, ok := got["usage"].(map[string]interface{})
			if !ok {
				t.Fatalf("missing usage metadata: %#v", got)
			}
			if mode == "reported" {
				if model["observed"] != "fixture-observed" || model["verification"] != "mismatch" || model["source"] != "fixture-wire" || usage["availability"] != "reported" || usage["input"] != float64(17) || usage["output"] != float64(9) {
					t.Fatalf("reported metadata lost: %#v", got)
				}
			} else {
				if model["observed"] != nil || model["verification"] != "unverified" {
					t.Fatalf("invented observed model: %#v", got)
				}
				if usage["input"] != nil || usage["output"] != nil || usage["cost_micros"] != nil {
					t.Fatalf("invented usage or price: %#v", got)
				}
			}
			id := got["engagement_id"].(string)
			turn := fmt.Sprint(got["turn"])
			if turn == "0" {
				// Existing result selection excludes turn 0. Verify this refusal
				// at its persisted boundary without broadening replay behavior.
				stored, err := envelope.ReadTurn(os.Getenv("PEER_ENVELOPE_ROOT"), id, 0)
				if err != nil {
					t.Fatal(err)
				}
				row, err := registry.Load(os.Getenv("PEER_REGISTRY_ROOT"), id)
				if err != nil {
					t.Fatal(err)
				}
				modelJSON, _ := json.Marshal(stored.Model)
				usageJSON, _ := json.Marshal(stored.Usage)
				errorJSON, _ := json.Marshal(stored.Error)
				var model, usage, detail interface{}
				json.Unmarshal(modelJSON, &model)
				json.Unmarshal(usageJSON, &usage)
				json.Unmarshal(errorJSON, &detail)
				want := map[string]interface{}{
					"engagement_id": id,
					"delegation_id": row.DelegationID,
					"turn":          float64(0),
					"seat":          stored.Seat,
					"driver_tier":   stored.DriverTier,
					"verb":          row.Verb,
					"state":         string(row.State),
					"status":        string(stored.Status),
					"model":         model,
					"usage":         usage,
					"cost": map[string]interface{}{
						"tokens": nil, "billing": map[string]interface{}{"mode": "unknown", "evidence": "none", "observed": ""},
						"charged_micros": nil, "list_equivalent_micros": nil, "list_basis": nil, "estimate_withheld": "no_usage",
					},
					"error":           detail,
					"digest_verified": nil,
					"response_text":   nil,
					"harvested_at":    nil,
					"receipt": map[string]interface{}{
						"answerer":        "No answer was captured.",
						"record_location": "No provider answer record was captured.",
						"allowance":       "No provider allowance can be attributed to an answer.",
					},
				}
				// Seat identity is a later optional observation. A refusal that
				// could not establish it must retain the historical wire shape,
				// while an observed identity remains visible on both boundaries.
				if stored.SeatSHA256 != nil {
					want["seat_sha256"] = *stored.SeatSHA256
				}
				if stored.SeatVersion != nil {
					want["seat_version"] = *stored.SeatVersion
				}
				if stored.AuthSource != "" {
					want["auth_source"] = stored.AuthSource
				}
				assertLiveAdmissionBudget(t, got["budget"])
				projected := resultjson.Base(id, row, stored, 0, false)
				projected.Finish(stored)
				want["trust"] = projected.Trust
				if projected.ElapsedMS != nil {
					want["elapsed_ms"] = float64(*projected.ElapsedMS)
				} else {
					want["elapsed_ms"] = nil
				}
				warnings := make([]interface{}, 0, len(projected.Warnings))
				for _, warning := range projected.Warnings {
					warnings = append(warnings, warning)
				}
				want["warnings"] = warnings
				if projected.Fence != nil {
					encodedFence, err := json.Marshal(projected.Fence)
					if err != nil {
						t.Fatal(err)
					}
					var wireFence interface{}
					if err := json.Unmarshal(encodedFence, &wireFence); err != nil {
						t.Fatal(err)
					}
					want["fence"] = wireFence
				}
				delete(got, "budget")
				if !reflect.DeepEqual(got, want) {
					t.Fatalf("refusal differs from stored turn0/row: %#v / %#v", got, want)
				}
			} else {
				replayOut, replayErr := withFakeStdio(t, t.TempDir(), "")
				replayCode := runResult([]string{id, "--turn", turn, "--json"}, replayOut, replayErr)
				if (mode == "provider-partial" || mode == "truncated") && replayCode != exitOK {
					t.Fatalf("changed replay exit: %d", replayCode)
				}
				replay := oneAskJSONObject(t, readFile(t, replayOut.Name()))
				assertStoredTicketMatchesLiveAdmission(t, got["budget"], replay["budget"])
				delete(got, "budget")
				delete(replay, "budget")
				if !reflect.DeepEqual(got, replay) {
					t.Fatalf("live/readback differ: %#v / %#v", got, replay)
				}
			}
			if mode == "later-turn" && (got["turn"] != float64(1) || got["response_text"] != "answer:literal ' $()\n") {
				t.Fatalf("substituted later turn: %#v", got)
			}
			if mode == "corrupt" || mode == "missing" {
				if got["response_text"] != nil || strings.Contains(readFile(t, out.Name()), "UNVERIFIED BAD BYTES") {
					t.Fatalf("unverified body escaped: %#v", got)
				}
			}
			if mode == "corrupt" && got["digest_verified"] != false {
				t.Fatalf("digest-mismatched peer ask --json = %#v, want digest_verified:false", got)
			}
			expectedCalls := 1
			if mode == "fence-refusal" || mode == "signin-refusal" {
				expectedCalls = 0
			}
			if l.calls != expectedCalls {
				t.Fatalf("calls=%d", l.calls)
			}
			if dir := os.Getenv("PEER_TEST_JSON_DUMP_DIR"); dir != "" {
				if err := os.WriteFile(filepath.Join(dir, mode+".json"), []byte(readFile(t, out.Name())), 0600); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func assertLiveAdmissionBudget(t *testing.T, value interface{}) {
	t.Helper()
	budget, ok := value.(map[string]interface{})
	if !ok || budget["source"] != "admission" {
		t.Fatalf("budget = %#v, want live admission record", value)
	}
	if _, ok := budget["decision"].(map[string]interface{}); !ok {
		t.Fatalf("budget = %#v, want non-nil live decision", value)
	}
}

func assertStoredTicketMatchesLiveAdmission(t *testing.T, liveValue, storedValue interface{}) {
	t.Helper()
	assertLiveAdmissionBudget(t, liveValue)
	live := liveValue.(map[string]interface{})["decision"].(map[string]interface{})
	stored, ok := storedValue.(map[string]interface{})
	if !ok || stored["source"] != "stored_ticket" {
		t.Fatalf("readback budget = %#v, want stored ticket", storedValue)
	}
	ticket, ok := stored["ticket"].(map[string]interface{})
	if !ok {
		t.Fatalf("stored budget lacks ticket: %#v", stored)
	}
	for _, field := range []string{"mode", "limit", "window_seconds", "count_before", "count_after", "engagement_id"} {
		if live[field] != ticket[field] {
			t.Fatalf("admission %s=%#v differs from stored ticket %#v", field, live[field], ticket[field])
		}
	}
}

func TestAskJSONLegacyTruncatedRemainsExitFour(t *testing.T) {
	_, out, errout, _ := askJSONHarness(t, "truncated")
	if code := runAsk([]string{"codex", "legacy"}, out, errout); code != exitProviderFailed {
		t.Fatalf("legacy truncated exit=%d", code)
	}
	if readFile(t, out.Name()) != "" || !strings.Contains(readFile(t, errout.Name()), "fixture_truncated") {
		t.Fatalf("legacy truncated output moved")
	}
}
func TestAskJSONLegacySuccessUnchanged(t *testing.T) {
	_, out, errout, _ := askJSONHarness(t, "success")
	if code := runAsk([]string{"codex", "legacy"}, out, errout); code != exitOK {
		t.Fatalf("exit=%d", code)
	}
	if readFile(t, out.Name()) != "answer:legacy\n" || !strings.Contains(readFile(t, errout.Name()), "observed=unverified") {
		t.Fatalf("legacy output changed")
	}
}

func TestAskJSONExecutionErrors(t *testing.T) {
	cases := []struct {
		name      string
		args      []string
		code      int
		errorCode string
	}{
		{"empty", []string{"codex", "", "--json"}, exitUsage, "usage_error"},
		{"seat", []string{"invalid", "-", "--json"}, exitUsage, "usage_error"},
		{"model-then-json", []string{"codex", "--model", "--json", "brief"}, exitUsage, "usage_error"},
		{"net-then-json", []string{"codex", "brief", "--net", "--json"}, exitUsage, "usage_error"},
		{"file-then-json", []string{"codex", "--brief-file", "--json"}, exitUsage, "usage_error"},
		{"duplicate", []string{"codex", "brief", "--json", "--json"}, exitUsage, "usage_error"},
		{"earlier-json", []string{"--json", "codex", "brief", "--model"}, exitUsage, "usage_error"},
		{"later-json", []string{"codex", "--model", "", "brief", "--json"}, exitUsage, "usage_error"},
		{"unknown", []string{"codex", "brief", "--unknown", "--json"}, exitUsage, "usage_error"},
		{"unknown-single", []string{"codex", "--unknown", "--json"}, exitUsage, "usage_error"},
		{"stdin-read", []string{"codex", "-", "--json"}, exitTransactionError, "input_read_failed"},
		{"invalid-bytes", []string{"codex", string([]byte{255}), "--json"}, exitUsage, "usage_error"},
		{"missing-file", []string{"codex", "--brief-file=/absent-json-fixture", "--json"}, exitTransactionError, "input_read_failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			l, out, errout, root := askJSONHarness(t, "success")
			if tc.name == "stdin-read" {
				path := filepath.Join(t.TempDir(), "stdin")
				os.WriteFile(path, []byte("input"), 0600)
				f, err := os.Open(path)
				if err != nil {
					t.Fatal(err)
				}
				f.Close()
				old := os.Stdin
				os.Stdin = f
				t.Cleanup(func() { os.Stdin = old })
			}

			if code := runAsk(tc.args, out, errout); code != tc.code {
				t.Fatalf("exit=%d want=%d stderr=%s", code, tc.code, readFile(t, errout.Name()))
			}
			got := oneAskJSONObject(t, readFile(t, out.Name()))
			if got["kind"] != "cli_error" || got["error"].(map[string]interface{})["code"] != tc.errorCode {
				t.Fatalf("bad error %#v", got)
			}
			if _, ok := got["engagement_id"]; ok {
				t.Fatalf("fabricated id: %#v", got)
			}
			if l.calls != 0 {
				t.Fatalf("calls=%d", l.calls)
			}
			entries, err := os.ReadDir(root)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 0 {
				t.Fatalf("created state %v", entries)
			}
			if dir := os.Getenv("PEER_TEST_JSON_DUMP_DIR"); dir != "" {
				os.WriteFile(filepath.Join(dir, "error-"+tc.name+".json"), []byte(readFile(t, out.Name())), 0600)
			}
		})
	}
}
func TestAskJSONTransactionAndDetached(t *testing.T) {
	for _, mode := range []string{"storage", "storage-after", "detached", "spawn-failure", "detached-refusal"} {
		t.Run(mode, func(t *testing.T) {
			launcherMode := "success"
			if mode == "detached-refusal" {
				launcherMode = "fence-refusal"
			}
			l, out, errout, root := askJSONHarness(t, launcherMode)
			oldStart := startAskWorkerProcess
			t.Cleanup(func() { startAskWorkerProcess = oldStart })
			spawns := 0
			startAskWorkerProcess = func(*exec.Cmd) error {
				spawns++
				if mode == "spawn-failure" {
					return errors.New("fixture spawn failed")
				}
				return nil
			}
			args := []string{"codex", "brief", "--json", "--detach"}
			if mode == "storage" || mode == "storage-after" {
				args = args[:3]
				p := filepath.Join(root, "blocked")
				os.WriteFile(p, []byte("file"), 0600)
				if mode == "storage-after" {
					t.Setenv("PEER_ENVELOPE_ROOT", p)
				} else {
					t.Setenv("PEER_BLOB_ROOT", p)
				}
			}
			code := runAsk(args, out, errout)
			want := exitOK
			if mode == "storage" || mode == "storage-after" || mode == "spawn-failure" {
				want = exitTransactionError
			}
			if mode == "detached-refusal" {
				want = exitRefused
			}
			if code != want {
				t.Fatalf("exit=%d want=%d stderr=%s", code, want, readFile(t, errout.Name()))
			}
			got := oneAskJSONObject(t, readFile(t, out.Name()))
			if mode == "detached" {
				hint, _ := got["hint"].(string)
				id, _ := got["engagement_id"].(string)
				if len(got) != 3 || got["budget"] == nil || id == "" || !strings.Contains(hint, "peer_result id "+id) || spawns != 1 {
					t.Fatalf("bad detached %#v spawns=%d", got, spawns)
				}
			}
			if mode == "storage" || mode == "storage-after" {
				if got["kind"] != "cli_error" || got["engagement_id"] == nil || got["budget"] == nil || got["error"].(map[string]interface{})["code"] != "transaction_failed" {
					t.Fatalf("bad storage error %#v", got)
				}
			}
			if mode == "spawn-failure" {
				id := got["engagement_id"].(string)
				if _, err := registry.Load(filepath.Join(root, "registry"), id); err != nil {
					t.Fatalf("id is not persisted: %v", err)
				}
				if got["error"].(map[string]interface{})["code"] != "worker_spawn_failed" {
					t.Fatalf("bad spawn error %#v", got)
				}
			}
			wantCalls := 0
			if mode == "storage-after" {
				wantCalls = 1
			}
			if l.calls != wantCalls {
				t.Fatalf("parent calls=%d want=%d", l.calls, wantCalls)
			}
			if dir := os.Getenv("PEER_TEST_JSON_DUMP_DIR"); dir != "" {
				os.WriteFile(filepath.Join(dir, mode+".json"), []byte(readFile(t, out.Name())), 0600)
			}
		})
	}
}

func TestAskJSONConcurrentProcessesOwnTheirResults(t *testing.T) {
	root := t.TempDir()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	type process struct {
		cmd         *exec.Cmd
		out, stderr bytes.Buffer
		request     string
	}
	processes := make([]*process, 2)
	for i := range processes {
		p := &process{request: fmt.Sprintf("distinct-request-%d", i)}
		p.cmd = exec.Command(bin, "-test.run=^$", "--", "ask", "codex", p.request, "--json")
		p.cmd.Env = append(os.Environ(), detachHelperEnv+"=1", "PEER_TEST_ASK_JSON_MODE=success", "PEER_TEST_BRIEF_CAPTURE=", "PEER_REGISTRY_ROOT="+filepath.Join(root, "registry"), "PEER_BLOB_ROOT="+filepath.Join(root, "blobs"), "PEER_ENVELOPE_ROOT="+filepath.Join(root, "envelopes"), "PEER_SCRATCH_ROOT="+filepath.Join(root, "scratch"), "PEERROBOTS_LOG_DIR="+filepath.Join(root, "events"))
		p.cmd.Stdout = &p.out
		p.cmd.Stderr = &p.stderr
		processes[i] = p
		if err := p.cmd.Start(); err != nil {
			t.Fatal(err)
		}
	}
	ids := map[string]bool{}
	for _, p := range processes {
		if err := p.cmd.Wait(); err != nil {
			t.Fatalf("process: %v %s", err, p.stderr.String())
		}
		got := oneAskJSONObject(t, p.out.String())
		id := got["engagement_id"].(string)
		if ids[id] {
			t.Fatalf("asks returned shared id %s", id)
		}
		ids[id] = true
		if got["response_text"] != "answer:"+p.request {
			t.Fatalf("wrong ask binding: %#v request=%s", got, p.request)
		}
		row, err := registry.Load(filepath.Join(root, "registry"), id)
		if err != nil {
			t.Fatal(err)
		}
		brief, err := os.ReadFile(row.Brief.Path)
		if err != nil {
			t.Fatal(err)
		}
		if string(brief) != p.request {
			t.Fatalf("id not bound to own persisted brief")
		}
	}
	if len(ids) != 2 {
		t.Fatalf("ids=%v", ids)
	}
}
func TestAskJSONFlagValuesRemainData(t *testing.T) {
	for _, mode := range []string{"delimiter", "equals-file", "relative-file", "equals-model"} {
		t.Run(mode, func(t *testing.T) {
			_, out, errout, _ := askJSONHarness(t, "success")
			args := []string{"codex", "--", "--json"}
			want := "answer:--json\n"
			switch mode {
			case "equals-file", "relative-file":
				dir := t.TempDir()
				t.Chdir(dir)
				if err := os.WriteFile("--json", []byte("file bytes"), 0600); err != nil {
					t.Fatal(err)
				}
				args = []string{"codex", "--brief-file=--json"}
				if mode == "relative-file" {
					args = []string{"codex", "--brief-file", "./--json"}
				}
				want = "answer:file bytes\n"
			case "equals-model":
				args = []string{"codex", "brief", "--model=--json"}
				want = "answer:brief\n"
			}
			if code := runAsk(args, out, errout); code != exitOK {
				t.Fatalf("exit=%d stderr=%s", code, readFile(t, errout.Name()))
			}
			if actual := readFile(t, out.Name()); actual != want {
				t.Fatalf("flag value activated JSON: got=%q want=%q", actual, want)
			}
		})
	}
}
