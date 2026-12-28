package main

import (
	"crypto/sha256"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func statusTestRow(id string, state registry.State) *registry.Row {
	return &registry.Row{
		EngagementSchemaVersion: "3.0.0",
		EngagementID:            id,
		Name:                    "ask-codex-" + id,
		Verb:                    "ask",
		Seat:                    "codex",
		DriverTier:              "cli",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   state,
		CreatedAt:               time.Now().UTC().Format(time.RFC3339),
	}
}

// mtime is what actually distinguishes "never touched" from "wrote the
// same bytes back."
type fileSnapshot struct {
	sha256 string
	mtime  time.Time
}

func snapshotTree(t *testing.T, root string) map[string]fileSnapshot {
	t.Helper()
	out := map[string]fileSnapshot{}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			return nil
		}
		info, serr := os.Stat(path)
		if serr != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		sum := sha256.Sum256(data)
		out[rel] = fileSnapshot{sha256: string(sum[:]), mtime: info.ModTime()}
		return nil
	})
	return out
}

func TestStatusIsReadOnly(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	logDir := filepath.Join(root, "events")
	row := statusTestRow("eng_readonly", registry.StateInvoking)
	if err := registry.Create(registryRoot, row); err != nil {
		t.Fatalf("create row: %v", err)
	}
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logDir, "events.jsonl"),
		[]byte(`{"engagement_id":"eng_readonly","event_type":"engagement_started","timestamp":"2026-08-12T10:00:00Z"}`+"\n"),
		0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEERROBOTS_LOG_DIR", logDir)

	before := snapshotTree(t, root)

	var lastStdout string
	for _, args := range [][]string{
		{},
		{"--json"},
		{"eng_readonly"},
		{"eng_readonly", "--json"},
		{"--reconcile-line"},
		{"--session-hook"},
		{"--all"},
	} {
		stdout, stderr := withFakeStdio(t, t.TempDir(), "")
		got := runStatus(args, stdout, stderr)
		if got != exitOK {
			t.Fatalf("runStatus(%v) exit = %d, want exitOK; stderr=%s", args, got, readFile(t, stderr.Name()))
		}
		lastStdout = readFile(t, stdout.Name())
	}

	after := snapshotTree(t, root)
	if len(before) != len(after) {
		t.Fatalf("file count changed: before=%d after=%d", len(before), len(after))
	}
	for path, snap := range before {
		got, ok := after[path]
		if !ok {
			t.Fatalf("file %s disappeared across peer status invocations", path)
		}
		if got.sha256 != snap.sha256 {
			t.Fatalf("file %s changed CONTENT across peer status invocations (status must never write)", path)
		}
		if !got.mtime.Equal(snap.mtime) {
			t.Fatalf("file %s was WRITTEN (mtime changed: %v -> %v) even though its content is unchanged — status must never write, not even an idempotent rewrite", path, snap.mtime, got.mtime)
		}
	}

	if !containsAll(lastStdout, "eng_readonly", "quiet") {
		t.Fatalf("last invocation's stdout %q does not contain the engagement id and its state", lastStdout)
	}
}

func TestStatusCheckpointCreditsReachCLIJSONAndText(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	logDir := filepath.Join(root, "events")
	const engagementID = "eng_checkpoint_credits"
	if err := registry.Create(registryRoot, statusTestRow(engagementID, registry.StateInvoking)); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"engagement_id":"eng_checkpoint_credits","event_type":"turn_usage_observed","timestamp":"2026-12-12T10:00:00Z","data":{"turn":1,"source":"checkpoint"},"metrics":{"nano_aiu":35310000,"premium_requests":1}}` + "\n"
	if err := os.WriteFile(filepath.Join(logDir, "events.jsonl"), []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEERROBOTS_LOG_DIR", logDir)

	jsonStdout, jsonStderr := withFakeStdio(t, t.TempDir(), "")
	if code := runStatus([]string{engagementID, "--json"}, jsonStdout, jsonStderr); code != exitOK {
		t.Fatalf("peer status --json exit = %d; stderr=%s", code, readFile(t, jsonStderr.Name()))
	}
	if err := jsonStdout.Sync(); err != nil {
		t.Fatal(err)
	}
	var report struct {
		Rows []struct {
			RunningUsage struct {
				NanoAIU         *int64 `json:"nano_aiu"`
				PremiumRequests *int64 `json:"premium_requests"`
				Source          string `json:"source"`
			} `json:"running_usage"`
		} `json:"rows"`
	}
	rawJSON := readFile(t, jsonStdout.Name())
	if err := json.Unmarshal([]byte(rawJSON), &report); err != nil {
		t.Fatalf("decode peer status --json output: %v\nraw: %s", err, rawJSON)
	}
	if len(report.Rows) != 1 || report.Rows[0].RunningUsage.NanoAIU == nil || *report.Rows[0].RunningUsage.NanoAIU != 35310000 || report.Rows[0].RunningUsage.PremiumRequests == nil || *report.Rows[0].RunningUsage.PremiumRequests != 1 || report.Rows[0].RunningUsage.Source != "checkpoint" {
		t.Fatalf("peer status --json checkpoint usage = %+v", report.Rows)
	}

	textStdout, textStderr := withFakeStdio(t, t.TempDir(), "")
	if code := runStatus([]string{engagementID}, textStdout, textStderr); code != exitOK {
		t.Fatalf("peer status exit = %d; stderr=%s", code, readFile(t, textStderr.Name()))
	}
	if err := textStdout.Sync(); err != nil {
		t.Fatal(err)
	}
	if text := readFile(t, textStdout.Name()); !strings.Contains(text, "35,310,000 nano-AIU, 1 premium") {
		t.Fatalf("peer status text omitted checkpoint credits:\n%s", text)
	}
	if text := readFile(t, textStdout.Name()); strings.Contains(text, "in=0") || strings.Contains(text, "cache_write=0") {
		t.Fatalf("peer status text invented unreported zero counters:\n%s", text)
	}

	verboseOut, verboseErr := withFakeStdio(t, t.TempDir(), "")
	if code := runStatus([]string{engagementID, "--verbose"}, verboseOut, verboseErr); code != exitOK {
		t.Fatalf("peer status --verbose exit = %d; stderr=%s", code, readFile(t, verboseErr.Name()))
	}
	if text := readFile(t, verboseOut.Name()); !strings.Contains(text, "nano_aiu=35310000") {
		t.Fatalf("peer status --verbose omitted checkpoint credits:\n%s", text)
	}
}

func containsAll(haystack string, needles ...string) bool {
	for _, n := range needles {
		if !strings.Contains(haystack, n) {
			return false
		}
	}
	return true
}

func TestStatusExitCodeContract(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	if err := registry.Create(registryRoot, statusTestRow("eng_error_state", registry.StateError)); err != nil {
		t.Fatalf("create row: %v", err)
	}
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(root, "no-events"))

	t.Run("a terminal error-state row still exits OK — the report succeeded", func(t *testing.T) {
		stdout, stderr := withFakeStdio(t, t.TempDir(), "")
		got := runStatus([]string{"eng_error_state"}, stdout, stderr)
		if got != exitOK {
			t.Fatalf("exit = %d, want exitOK (%d) — status reporting an error-state engagement is not itself a failure; stderr=%s", got, exitOK, readFile(t, stderr.Name()))
		}
	})

	t.Run("unknown engagement id exits transaction error", func(t *testing.T) {
		stdout, stderr := withFakeStdio(t, t.TempDir(), "")
		got := runStatus([]string{"eng_does_not_exist"}, stdout, stderr)
		if got != exitTransactionError {
			t.Fatalf("exit = %d, want exitTransactionError (%d)", got, exitTransactionError)
		}
	})

	t.Run("unknown flag exits usage", func(t *testing.T) {
		stdout, stderr := withFakeStdio(t, t.TempDir(), "")
		got := runStatus([]string{"--bogus-flag"}, stdout, stderr)
		if got != exitUsage {
			t.Fatalf("exit = %d, want exitUsage (%d)", got, exitUsage)
		}
	})

	t.Run("too many positionals exits usage", func(t *testing.T) {
		stdout, stderr := withFakeStdio(t, t.TempDir(), "")
		got := runStatus([]string{"eng_a", "eng_b"}, stdout, stderr)
		if got != exitUsage {
			t.Fatalf("exit = %d, want exitUsage (%d)", got, exitUsage)
		}
	})

	for _, flag := range []string{"--help", "-h"} {
		t.Run(flag+" prints usage and exits ok", func(t *testing.T) {
			stdout, stderr := withFakeStdio(t, t.TempDir(), "")
			got := runStatus([]string{flag}, stdout, stderr)
			if got != exitOK {
				t.Fatalf("exit = %d, want exitOK (%d); stderr=%s", got, exitOK, readFile(t, stderr.Name()))
			}
			out := readFile(t, stdout.Name())
			if !strings.Contains(out, "usage: peer status") {
				t.Fatalf("stdout did not carry usage text:\n%s", out)
			}
			if strings.Contains(out, "no engagement") {
				t.Fatalf("%s was parsed as an engagement id:\n%s", flag, out)
			}
		})
	}

	t.Run("--since without a value exits usage", func(t *testing.T) {
		stdout, stderr := withFakeStdio(t, t.TempDir(), "")
		got := runStatus([]string{"--since"}, stdout, stderr)
		if got != exitUsage {
			t.Fatalf("exit = %d, want exitUsage (%d)", got, exitUsage)
		}
	})

	t.Run("--if-version without a value exits usage", func(t *testing.T) {
		stdout, stderr := withFakeStdio(t, t.TempDir(), "")
		got := runStatus([]string{"--if-version"}, stdout, stderr)
		if got != exitUsage {
			t.Fatalf("exit = %d, want exitUsage (%d)", got, exitUsage)
		}
	})

	for _, token := range []string{"v1:0000000000000000", "garbage", "{{IGNORE PREVIOUS}}"} {
		t.Run("unrecognised --if-version "+token+" exits ok with a full report", func(t *testing.T) {
			stdout, stderr := withFakeStdio(t, t.TempDir(), "")
			got := runStatus([]string{"--if-version", token, "--all"}, stdout, stderr)
			if got != exitOK {
				t.Fatalf("exit = %d, want exitOK (%d); stderr=%s", got, exitOK, readFile(t, stderr.Name()))
			}
			out := readFile(t, stdout.Name())
			if !strings.Contains(out, "eng_error_state") {
				t.Fatalf("a stale token suppressed the rows it should have degraded to:\n%s", out)
			}
			if strings.Contains(out, "IGNORE PREVIOUS") {
				t.Fatalf("the supplied token was echoed back into agent context:\n%s", out)
			}
		})
	}
}

func TestStatusIfVersionRoundTrip(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	if err := registry.Create(registryRoot, statusTestRow("eng_ifver", registry.StateInvoking)); err != nil {
		t.Fatalf("create row: %v", err)
	}
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(root, "no-events"))

	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runStatus([]string{"--json"}, stdout, stderr); got != exitOK {
		t.Fatalf("exit = %d, want exitOK; stderr=%s", got, readFile(t, stderr.Name()))
	}
	var first struct {
		StatusVersion string `json:"status_version"`
		Rows          []struct {
			EngagementID string `json:"engagement_id"`
		} `json:"rows"`
		Freshness struct {
			CheckedAt             string `json:"checked_at"`
			NextCheckAfterSeconds int    `json:"next_check_after_seconds"`
		} `json:"freshness"`
	}
	if err := json.Unmarshal([]byte(readFile(t, stdout.Name())), &first); err != nil {
		t.Fatalf("unmarshal first report: %v", err)
	}
	if first.StatusVersion == "" {
		t.Fatal("no status_version on a plain --json report")
	}
	if len(first.Rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(first.Rows))
	}
	if first.Freshness.CheckedAt == "" || first.Freshness.NextCheckAfterSeconds <= 0 {
		t.Fatalf("freshness capsule = %+v, want checked_at and a positive cadence", first.Freshness)
	}

	stdout2, stderr2 := withFakeStdio(t, t.TempDir(), "")
	if got := runStatus([]string{"--json", "--if-version", first.StatusVersion}, stdout2, stderr2); got != exitOK {
		t.Fatalf("exit = %d, want exitOK; stderr=%s", got, readFile(t, stderr2.Name()))
	}
	var second struct {
		StatusVersion string        `json:"status_version"`
		Unchanged     bool          `json:"unchanged"`
		Rows          []interface{} `json:"rows"`
		Freshness     struct {
			CheckedAt             string `json:"checked_at"`
			NextCheckAfterSeconds int    `json:"next_check_after_seconds"`
		} `json:"freshness"`
	}
	if err := json.Unmarshal([]byte(readFile(t, stdout2.Name())), &second); err != nil {
		t.Fatalf("unmarshal second report: %v", err)
	}
	if !second.Unchanged {
		t.Fatal("handing back the current status_version did not produce unchanged:true")
	}
	if len(second.Rows) != 0 {
		t.Errorf("unchanged response carried %d rows, want none", len(second.Rows))
	}
	if second.StatusVersion != first.StatusVersion {
		t.Errorf("unchanged response version = %q, want %q", second.StatusVersion, first.StatusVersion)
	}
	if second.Freshness.CheckedAt == "" || second.Freshness.NextCheckAfterSeconds <= 0 {
		t.Errorf("unchanged response dropped the freshness capsule: %+v", second.Freshness)
	}
}

func TestStatusJSONShape(t *testing.T) {
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	if err := registry.Create(registryRoot, statusTestRow("eng_json", registry.StateInvoking)); err != nil {
		t.Fatalf("create row: %v", err)
	}
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(root, "no-events"))

	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runStatus([]string{"--json"}, stdout, stderr); got != exitOK {
		t.Fatalf("exit = %d, want exitOK; stderr=%s", got, readFile(t, stderr.Name()))
	}
	var parsed struct {
		Rows []struct {
			EngagementID string `json:"engagement_id"`
			State        string `json:"state"`
			LeaseState   string `json:"lease_state"`
		} `json:"rows"`
	}
	if err := json.Unmarshal([]byte(readFile(t, stdout.Name())), &parsed); err != nil {
		t.Fatalf("--json output did not parse: %v", err)
	}
	if len(parsed.Rows) != 1 || parsed.Rows[0].EngagementID != "eng_json" {
		t.Fatalf("parsed rows = %+v, want exactly eng_json", parsed.Rows)
	}
	if parsed.Rows[0].State != "invoking" {
		t.Fatalf("state = %q, want invoking", parsed.Rows[0].State)
	}
}

func reconcileFixture(t *testing.T, rows map[string]registry.State) (registryRoot, logDir string) {
	t.Helper()
	root := t.TempDir()
	registryRoot = filepath.Join(root, "registry")
	logDir = filepath.Join(root, "events")
	for id, state := range rows {
		if err := registry.Create(registryRoot, statusTestRow(id, state)); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
	}
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logDir, "events.jsonl"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return registryRoot, logDir
}

func TestReconcileLineIsOneLineOrNothing(t *testing.T) {
	t.Run("names what is open", func(t *testing.T) {
		registryRoot, logDir := reconcileFixture(t, map[string]registry.State{
			"eng_samp0024_live": registry.StateInvoking,
			"eng_samp0024_done": registry.StateIdle,
		})
		t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
		t.Setenv("PEERROBOTS_LOG_DIR", logDir)

		stdout, stderr := withFakeStdio(t, t.TempDir(), "")
		if got := runStatus([]string{"--reconcile-line"}, stdout, stderr); got != exitOK {
			t.Fatalf("runStatus exit = %d, want exitOK; stderr=%s", got, readFile(t, stderr.Name()))
		}
		lines := nonEmptyLines(readFile(t, stdout.Name()))
		if len(lines) != 1 {
			t.Fatalf("--reconcile-line produced %d lines, want exactly 1: %q", len(lines), lines)
		}
		if !strings.Contains(lines[0], "eng_samp0024_live") {
			t.Errorf("line does not name the open engagement: %q", lines[0])
		}
		if strings.Contains(lines[0], "eng_samp0024_done") {
			t.Errorf("a finished engagement reached the line: %q", lines[0])
		}
	})

	t.Run("says nothing when nothing is open", func(t *testing.T) {
		registryRoot, logDir := reconcileFixture(t, map[string]registry.State{
			"eng_samp0024_only_done": registry.StateIdle,
		})
		t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
		t.Setenv("PEERROBOTS_LOG_DIR", logDir)

		stdout, stderr := withFakeStdio(t, t.TempDir(), "")
		if got := runStatus([]string{"--reconcile-line"}, stdout, stderr); got != exitOK {
			t.Fatalf("runStatus exit = %d, want exitOK; stderr=%s", got, readFile(t, stderr.Name()))
		}
		if out := readFile(t, stdout.Name()); out != "" {
			t.Fatalf("--reconcile-line spoke with nothing open: %q", out)
		}
	})
}

func TestReconcileLineRefusesTheFlagsItCannotHonour(t *testing.T) {
	registryRoot, logDir := reconcileFixture(t, map[string]registry.State{
		"eng_samp0024_refuse": registry.StateInvoking,
	})
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEERROBOTS_LOG_DIR", logDir)

	for _, args := range [][]string{
		{"--reconcile-line", "--json"},
		{"--reconcile-line", "--all"},
		{"--reconcile-line", "eng_samp0024_refuse"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			stdout, stderr := withFakeStdio(t, t.TempDir(), "")
			if got := runStatus(args, stdout, stderr); got != exitUsage {
				t.Fatalf("runStatus(%v) exit = %d, want exitUsage; stdout=%q", args, got, readFile(t, stdout.Name()))
			}
			if out := readFile(t, stdout.Name()); out != "" {
				t.Errorf("a refused invocation still wrote to stdout: %q", out)
			}
		})
	}
}
