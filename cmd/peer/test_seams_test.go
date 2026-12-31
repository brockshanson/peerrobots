package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

const (
	seamClockNow     = "2026-08-21T09:44:07Z"
	seamEngagementID = "eng_01k7m4h0000000000000000ask"
)

func TestStatusClockSeamsReachHumanAndJSONOutput(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	logDir := filepath.Join(root, "events")
	row := statusTestRow("eng_clock_seam", registry.StateInvoking)
	row.CreatedAt = "2026-08-21T09:41:07Z"
	if err := registry.Create(registryRoot, row); err != nil {
		t.Fatalf("create row: %v", err)
	}
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatalf("make log dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(logDir, "events.jsonl"), []byte(`{"engagement_id":"eng_clock_seam","event_type":"engagement_started","timestamp":"2026-08-21T09:43:07Z"}`+"\n"), 0o644); err != nil {
		t.Fatalf("write event: %v", err)
	}
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEERROBOTS_LOG_DIR", logDir)
	t.Setenv("PEER_NOW", seamClockNow)

	code, human := statusRun(t, "eng_clock_seam")
	if code != exitOK {
		t.Fatalf("human status exit = %d, want %d; output=%s", code, exitOK, human)
	}
	for _, want := range []string{
		"age     3m\n",
		"time    3m00s\n",
	} {
		if !strings.Contains(human, want) {
			t.Errorf("human output lacks %q:\n%s", want, human)
		}
	}

	code, rawJSON := statusRun(t, "eng_clock_seam", "--json")
	if code != exitOK {
		t.Fatalf("JSON status exit = %d, want %d; output=%s", code, exitOK, rawJSON)
	}
	var got struct {
		Rows []struct {
			ElapsedSeconds        *int `json:"elapsed_seconds"`
			SecondsSinceLastEvent *int `json:"seconds_since_last_event"`
		} `json:"rows"`
		Freshness struct {
			CheckedAt string `json:"checked_at"`
		} `json:"freshness"`
	}
	if err := json.Unmarshal([]byte(rawJSON), &got); err != nil {
		t.Fatalf("status --json is not JSON: %v\n%s", err, rawJSON)
	}
	if len(got.Rows) != 1 || got.Rows[0].ElapsedSeconds == nil || *got.Rows[0].ElapsedSeconds != 180 || got.Rows[0].SecondsSinceLastEvent == nil || *got.Rows[0].SecondsSinceLastEvent != 60 || got.Freshness.CheckedAt != seamClockNow {
		t.Fatalf("status --json clock cells = %#v, want checked_at=%q elapsed_seconds=180 seconds_since_last_event=60", got, seamClockNow)
	}
}

// The old-failure reminder is part of the human table, not the detail view
// exercised above. Keep its age calculation on the same fixture clock as the
// status projection: a fixture time after the actual wall clock makes a
// statusFooterNow regression observable rather than merely eventually true.
func TestStatusClockSeamReachesTableFooter(t *testing.T) {
	const footerNow = "2100-08-21T09:44:07Z"
	now, err := time.Parse(time.RFC3339, footerNow)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	row := statusTestRow("eng_clock_footer", registry.StateError)
	finished := now.Add(-25 * time.Hour).Format(time.RFC3339)
	row.LastTurnAt = &finished
	if err := registry.Create(registryRoot, row); err != nil {
		t.Fatalf("create row: %v", err)
	}
	storeFooterEvidence(t, registryRoot, row, envelope.StatusError)
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(root, "events"))
	t.Setenv("PEER_NOW", footerNow)

	code, human := statusRun(t)
	if code != exitOK {
		t.Fatalf("table status exit = %d, want %d; output=%s", code, exitOK, human)
	}
	if !strings.Contains(human, "1 failure older than a day  peer ack <id> --turn=<n>") {
		t.Fatalf("table footer ignored PEER_NOW=%q:\n%s", footerNow, human)
	}
}

func TestStatusNowFlagOverridesEnvironmentAndInvalidClockFailsClosed(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	if err := registry.Create(registryRoot, statusTestRow("eng_clock_precedence", registry.StateInvoking)); err != nil {
		t.Fatalf("create row: %v", err)
	}
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(root, "events"))
	t.Setenv("PEER_NOW", "not-a-timestamp")

	code, rawJSON := statusRun(t, "eng_clock_precedence", "--json", "--now", seamClockNow)
	if code != exitOK {
		t.Fatalf("--now did not override PEER_NOW: exit=%d output=%s", code, rawJSON)
	}
	var got struct {
		Freshness struct {
			CheckedAt string `json:"checked_at"`
		} `json:"freshness"`
	}
	if err := json.Unmarshal([]byte(rawJSON), &got); err != nil {
		t.Fatalf("status --json is not JSON: %v\n%s", err, rawJSON)
	}
	if got.Freshness.CheckedAt != seamClockNow {
		t.Fatalf("--now checked_at = %q, want %q", got.Freshness.CheckedAt, seamClockNow)
	}

	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if code := runStatus([]string{"eng_clock_precedence"}, stdout, stderr); code != exitUsage {
		t.Fatalf("invalid PEER_NOW exit = %d, want exitUsage (%d)", code, exitUsage)
	}
	if got := readFile(t, stderr.Name()); !strings.Contains(got, "PEER_NOW") {
		t.Fatalf("invalid PEER_NOW diagnostic does not name its source: %q", got)
	}

	stdout, stderr = withFakeStdio(t, t.TempDir(), "")
	if code := runStatus([]string{"eng_clock_precedence", "--now", "not-a-timestamp"}, stdout, stderr); code != exitUsage {
		t.Fatalf("invalid --now exit = %d, want exitUsage (%d)", code, exitUsage)
	}
	if got := readFile(t, stderr.Name()); !strings.Contains(got, "--now") {
		t.Fatalf("invalid --now diagnostic does not name its source: %q", got)
	}
}

func TestEngagementIDOverrideReachesAskHumanAndJSONOutput(t *testing.T) {
	const id = "eng_01k7m4h0000000000000000ask"
	t.Setenv("PEER_ENGAGEMENT_ID", id)

	_, jsonOut, jsonErr, _ := askJSONHarness(t, "success")
	if code := runAsk([]string{"codex", "fixture request", "--json"}, jsonOut, jsonErr); code != exitOK {
		t.Fatalf("JSON ask exit = %d; stderr=%s", code, readFile(t, jsonErr.Name()))
	}
	jsonResult := oneAskJSONObject(t, readFile(t, jsonOut.Name()))
	if got := jsonResult["engagement_id"]; got != id {
		t.Fatalf("JSON engagement_id = %#v, want %q", got, id)
	}

	_, humanOut, humanErr, _ := askJSONHarness(t, "success")
	if code := runAsk([]string{"codex", "fixture request"}, humanOut, humanErr); code != exitOK {
		t.Fatalf("human ask exit = %d; stderr=%s", code, readFile(t, humanErr.Name()))
	}
	if got := readFile(t, humanErr.Name()); !strings.Contains(got, id) {
		t.Fatalf("human ask receipt does not contain PEER_ENGAGEMENT_ID %q:\n%s", id, got)
	}
}

func TestMalformedEngagementIDOverrideFailsBeforeAskEffects(t *testing.T) {
	launcher, stdout, stderr, root := askJSONHarness(t, "success")
	t.Setenv("PEER_ENGAGEMENT_ID", "not-an-engagement-id")

	if code := runAsk([]string{"codex", "fixture request", "--json"}, stdout, stderr); code == exitOK {
		t.Fatalf("malformed PEER_ENGAGEMENT_ID exit = %d, want non-zero", code)
	}
	if launcher.calls != 0 {
		t.Fatalf("malformed PEER_ENGAGEMENT_ID reached provider %d time(s)", launcher.calls)
	}
	for _, path := range []string{
		filepath.Join(root, "registry"),
		filepath.Join(root, "events"),
	} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("malformed PEER_ENGAGEMENT_ID left a durable side effect at %s: %v", path, err)
		}
	}
}

func TestEngagementIDOverrideDuplicateAskPreservesFirstArtifacts(t *testing.T) {
	const id = seamEngagementID
	launcher, stdout, stderr, root := askJSONHarness(t, "success")
	t.Setenv("PEER_ENGAGEMENT_ID", id)

	if code := runAsk([]string{"codex", "first fixture request", "--json"}, stdout, stderr); code != exitOK {
		t.Fatalf("first fixture ask exit = %d; stderr=%s", code, readFile(t, stderr.Name()))
	}
	paths := []string{
		filepath.Join(root, "events", "events.jsonl"),
		filepath.Join(root, "envelopes", id, "1.json"),
		filepath.Join(root, "registry", id+".json"),
	}
	before := make([][]byte, len(paths))
	for i, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read first ask artifact %s: %v", path, err)
		}
		before[i] = data
	}

	secondOut, secondErr := withFakeStdio(t, t.TempDir(), "")
	if code := runAsk([]string{"codex", "second fixture request", "--json"}, secondOut, secondErr); code != exitTransactionError {
		t.Fatalf("duplicate fixture ask exit = %d, want %d; stderr=%s", code, exitTransactionError, readFile(t, secondErr.Name()))
	}
	if launcher.calls != 1 {
		t.Fatalf("duplicate fixture ask reached provider %d times, want one first-run call", launcher.calls)
	}
	for i, path := range paths {
		after, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read artifact after duplicate ask %s: %v", path, err)
		}
		if string(after) != string(before[i]) {
			t.Fatalf("duplicate fixture ask changed first artifact %s:\nbefore=%s\nafter=%s", path, before[i], after)
		}
	}
}

func TestWorkerStateEnvDoesNotInheritFixtureSeams(t *testing.T) {
	root := t.TempDir()
	env := workerStateEnv([]string{
		"PATH=/fixture/bin",
		"PEER_ENGAGEMENT_ID=eng_01k7m4h0000000000000000ask",
		"PEER_NOW=" + seamClockNow,
	}, filepath.Join(root, "registry"), filepath.Join(root, "blobs"), filepath.Join(root, "envelopes"), filepath.Join(root, "events"))
	got := strings.Join(env, "\n")
	for _, leaked := range []string{"PEER_ENGAGEMENT_ID=", "PEER_NOW="} {
		if strings.Contains(got, leaked) {
			t.Fatalf("worker environment leaked fixture seam %q:\n%s", leaked, got)
		}
	}
	if !strings.Contains(got, "PATH=/fixture/bin") {
		t.Fatalf("worker environment discarded ordinary child state:\n%s", got)
	}
	planned := strings.Join(inheritedWorkerEnv([]string{
		"PATH=/fixture/bin",
		"PEER_ENGAGEMENT_ID=" + seamEngagementID,
		"PEER_NOW=" + seamClockNow,
		"PEER_HIRE_NO_BEAD=1",
	}, map[string]string{"PEER_REGISTRY_ROOT": filepath.Join(root, "registry")}, "PEER_HIRE_NO_BEAD"), "\n")
	for _, absent := range []string{"PEER_ENGAGEMENT_ID=", "PEER_NOW=", "PEER_HIRE_NO_BEAD="} {
		if strings.Contains(planned, absent) {
			t.Fatalf("planned-hire worker environment leaked parent-only setting %q:\n%s", absent, planned)
		}
	}
	if !strings.Contains(planned, "PATH=/fixture/bin") {
		t.Fatalf("planned-hire worker environment discarded ordinary child state:\n%s", planned)
	}
}

func TestAWorkerKnowsWhoChoseItsStateFolder(t *testing.T) {
	root := t.TempDir()
	own := filepath.Join(root, "own")
	for name, tc := range map[string]struct {
		env    map[string]string
		chosen bool
	}{
		"nobody":                    {},
		"the user":                  {env: map[string]string{"PEERROBOTS_DIR": own}, chosen: true},
		"peer, for a worker":        {env: map[string]string{"PEERROBOTS_DIR": own, stateroot.WorkerDir: own}},
		"the user, inside a worker": {env: map[string]string{"PEERROBOTS_DIR": own, stateroot.WorkerDir: root}, chosen: true},
	} {
		t.Run(name, func(t *testing.T) {
			for _, key := range []string{"PEERROBOTS_DIR", stateroot.WorkerDir} {
				t.Setenv(key, tc.env[key])
			}
			got := map[string]string{}
			for _, kv := range workerStateEnv(os.Environ(), root, root, root, root) {
				key, value, _ := strings.Cut(kv, "=")
				got[key] = value
			}
			if got["PEERROBOTS_DIR"] == "" || stateroot.Chosen(func(key string) string { return got[key] }) != tc.chosen {
				t.Errorf("PEERROBOTS_DIR %q, %s %q", got["PEERROBOTS_DIR"], stateroot.WorkerDir, got[stateroot.WorkerDir])
			}
		})
	}
}
