package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/hireauth"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestRunHireKill_JSONConformsOnSuccessAndError(t *testing.T) {
	root := t.TempDir()
	row := lifecycleFixtureRow(t, root, "eng_01m97skilljson0000000001", registry.LedgerSkippedDevBuild)
	t.Setenv("PEER_REGISTRY_ROOT", filepath.Join(root, "registry"))
	t.Setenv("PEER_BLOB_ROOT", filepath.Join(root, "blobs"))
	t.Setenv("PEER_ENVELOPE_ROOT", filepath.Join(root, "envelopes"))
	t.Setenv("PEER_ARCHIVE_ROOT", filepath.Join(root, "archive"))
	t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(root, "events"))

	old := killParentHire
	t.Cleanup(func() { killParentHire = old })
	killParentHire = func(_ context.Context, _ engage.HireOptions, _ *pevent.Writer, id string, remove bool) (*engage.KillResult, error) {
		if id != row.EngagementID || !remove {
			t.Fatalf("kill id=%q remove=%t", id, remove)
		}
		archivedAt := "2026-12-07T00:00:00Z"
		return &engage.KillResult{
			ParentEngagementID: id,
			BeadID:             row.BeadID,
			Outcome:            "error",
			VoicesKilled:       []string{id},
			Voices: []engage.KillVoiceResult{{
				EngagementID: id,
				Signalled:    true,
				StateBefore:  "invoking",
				StateAfter:   "error",
				Worktree: engage.KillWorktreeResult{
					Removed:    true,
					ArchivedAt: &archivedAt,
				},
			}},
		}, nil
	}

	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runHireKill([]string{"--json", "--remove-worktrees", row.EngagementID}, stdout, stderr); got != exitOK {
		t.Fatalf("success exit=%d stderr=%s", got, readFile(t, stderr.Name()))
	}
	validateHireAbandon(t, readFile(t, stdout.Name()))

	for _, tc := range []struct {
		args      []string
		exitCode  int
		errorCode string
	}{
		{args: []string{"--json"}, exitCode: exitUsage, errorCode: "usage_error"},
		{args: []string{"--json", "--json", row.EngagementID}, exitCode: exitUsage, errorCode: "usage_error"},
		{args: []string{"--json", "eng_01m97skillmissing000000000"}, exitCode: exitTransactionError, errorCode: "transaction_failed"},
	} {
		stdout, stderr := withFakeStdio(t, t.TempDir(), "")
		if got := runHireKill(tc.args, stdout, stderr); got != tc.exitCode {
			t.Fatalf("error args=%v exit=%d stderr=%s", tc.args, got, readFile(t, stderr.Name()))
		}
		raw := readFile(t, stdout.Name())
		validateHireAbandon(t, raw)
		var decoded struct {
			Kind  string `json:"kind"`
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(raw), &decoded); err != nil || decoded.Kind != "cli_error" || decoded.Error.Code != tc.errorCode {
			t.Fatalf("error args=%v JSON=%s decoded=%+v err=%v", tc.args, raw, decoded, err)
		}
	}
}

func TestRunHireKill_JSONConformsWithRealEngineAndPartialRefusal(t *testing.T) {
	root := t.TempDir()
	row := lifecycleFixtureRow(t, root, "eng_01m97killrealjson000001", registry.LedgerSkippedDevBuild)
	t.Setenv("PEER_REGISTRY_ROOT", filepath.Join(root, "registry"))
	t.Setenv("PEER_BLOB_ROOT", filepath.Join(root, "blobs"))
	t.Setenv("PEER_ENVELOPE_ROOT", filepath.Join(root, "envelopes"))
	t.Setenv("PEER_ARCHIVE_ROOT", filepath.Join(root, "archive"))
	t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(root, "events"))

	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runHireKill([]string{"--json", row.EngagementID}, stdout, stderr); got != exitOK {
		t.Fatalf("real JSON success exit=%d stderr=%s", got, readFile(t, stderr.Name()))
	}
	validateHireAbandon(t, readFile(t, stdout.Name()))

	old := killParentHire
	t.Cleanup(func() { killParentHire = old })
	killParentHire = func(_ context.Context, _ engage.HireOptions, _ *pevent.Writer, id string, _ bool) (*engage.KillResult, error) {
		return &engage.KillResult{
			ParentEngagementID: id,
			Outcome:            "error",
			Voices: []engage.KillVoiceResult{{
				EngagementID: id, StateBefore: "invoking", StateAfter: "error",
			}},
		}, hireauth.Refuse("hire_authority_invalid")
	}
	stdout, stderr = withFakeStdio(t, t.TempDir(), "")
	if got := runHireKill([]string{"--json", row.EngagementID}, stdout, stderr); got != exitRefused {
		t.Fatalf("partial refusal exit=%d stderr=%s", got, readFile(t, stderr.Name()))
	}
	raw := readFile(t, stdout.Name())
	validateHireAbandon(t, raw)
	var decoded struct {
		Kind  string `json:"kind"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
		Partial *hireKillOutput `json:"partial"`
	}
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil || decoded.Kind != "cli_error" || decoded.Error.Code != "refused" || decoded.Partial == nil || len(decoded.Partial.Voices) != 1 {
		t.Fatalf("partial refusal dropped result: JSON=%s decoded=%+v err=%v", raw, decoded, err)
	}

	killParentHire = func(_ context.Context, _ engage.HireOptions, _ *pevent.Writer, id string, _ bool) (*engage.KillResult, error) {
		return &engage.KillResult{ParentEngagementID: id, Outcome: "error"}, errors.New("family reload failed")
	}
	stdout, stderr = withFakeStdio(t, t.TempDir(), "")
	if got := runHireKill([]string{"--json", row.EngagementID}, stdout, stderr); got != exitTransactionError {
		t.Fatalf("empty partial failure exit=%d stderr=%s", got, readFile(t, stderr.Name()))
	}
	raw = readFile(t, stdout.Name())
	validateHireAbandon(t, raw)
	var emptyPartial struct {
		Partial json.RawMessage `json:"partial"`
	}
	if err := json.Unmarshal([]byte(raw), &emptyPartial); err != nil || len(emptyPartial.Partial) != 0 {
		t.Fatalf("empty result should not emit an invalid partial report: JSON=%s err=%v", raw, err)
	}
}

func TestRunHireKill_JSONConformsForStoredLedgerGate(t *testing.T) {
	root := t.TempDir()
	row := lifecycleFixtureRow(t, root, "eng_01m97killledgerjson0001", registry.LedgerSharedBeads)
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := storedLedgerGate("kill", true, row, stdout, stderr, true); got != exitUsage {
		t.Fatalf("stored ledger gate exit=%d want %d", got, exitUsage)
	}
	raw := readFile(t, stdout.Name())
	validateHireAbandon(t, raw)
	var decoded struct {
		Kind  string `json:"kind"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil || decoded.Kind != "cli_error" || decoded.Error.Code != "transaction_failed" {
		t.Fatalf("stored ledger JSON=%s decoded=%+v err=%v", raw, decoded, err)
	}
}

func validateHireAbandon(t *testing.T, raw string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("node is required for published schema conformance in CI: %v", err)
		}
		t.Skip("node unavailable for schema validation")
	}
	script := `const fs=require('fs');const Ajv=require('ajv/dist/2020');const ajv=new Ajv({strict:false});const v=ajv.compile(JSON.parse(fs.readFileSync('schemas/peer-hire-abandon.v1.json')));const r=JSON.parse(fs.readFileSync(0,'utf8'));if(!v(r))throw Error(JSON.stringify(v.errors));`
	cmd := exec.Command(node, "-e", script)
	cmd.Dir = hireHarvestCheckout
	cmd.Stdin = strings.NewReader(raw)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("hire kill object violates schemas/peer-hire-abandon.v1.json: %v %s\n%s", err, out, raw)
	}
}
