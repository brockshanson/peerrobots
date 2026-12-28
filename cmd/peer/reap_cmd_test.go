package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

func validateReapCLI(t *testing.T, raw string) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable for schema validation")
	}
	script := `const fs=require('fs');const Ajv=require('ajv/dist/2020');const ajv=new Ajv({strict:false});const v=ajv.compile(JSON.parse(fs.readFileSync('schemas/peer-reap.v1.json')));const r=JSON.parse(fs.readFileSync(0,'utf8'));if(!v(r))throw Error(JSON.stringify(v.errors));`
	cmd := exec.Command(node, "-e", script)
	cmd.Dir = hireHarvestCheckout
	cmd.Stdin = strings.NewReader(raw)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("reap object violates schemas/peer-reap.v1.json: %v %s\n%s", err, out, raw)
	}
}

func reapCLIGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com", "GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func TestRunReap_DryRunThenReapMatchSchema(t *testing.T) {
	repo := t.TempDir()
	reapCLIGit(t, repo, "init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reapCLIGit(t, repo, "add", "README.md")
	reapCLIGit(t, repo, "commit", "-qm", "initial")
	state := t.TempDir()
	t.Setenv("PEERROBOTS_DIR", state)
	t.Setenv("PEER_HIRE_NO_BEAD", "1")
	t.Chdir(repo)
	id := "eng_01m30reapclifixture"
	branch := worktree.BranchName("codex", id)
	path, err := worktree.Create(context.Background(), repo, filepath.Join(state, "worktrees"), id, branch, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	row := statusTestRow(id, registry.StateIdle)
	row.Verb = "hire"
	row.Workdir = &path
	if err := registry.Create(filepath.Join(state, "registry"), row); err != nil {
		t.Fatal(err)
	}
	run := func(args ...string) map[string]interface{} {
		stdout, stderr := withFakeStdio(t, t.TempDir(), "")
		if got := runReap("reap", args, stdout, stderr); got != exitOK {
			t.Fatalf("exit=%d stderr=%s", got, readFile(t, stderr.Name()))
		}
		raw := readFile(t, stdout.Name())
		validateReapCLI(t, raw)
		var decoded map[string]interface{}
		if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
			t.Fatal(err)
		}
		return decoded
	}
	dry := run("--dry-run", "--json")
	totals := dry["totals"].(map[string]interface{})
	if totals["would_remove"] != float64(1) || totals["reclaimable_bytes"].(float64) <= 0 || dry["parent_sweep"] != nil {
		t.Fatalf("dry run = %v", dry)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("dry run removed the worktree: %v", err)
	}
	real := run("--json")
	totals = real["totals"].(map[string]interface{})
	if totals["removed"] != float64(1) || totals["reclaimed_bytes"] != dry["totals"].(map[string]interface{})["reclaimable_bytes"] {
		t.Fatalf("reap = %v", real)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("worktree survived reap: %v", err)
	}
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runHireReap([]string{"--json", "--bogus"}, stdout, stderr); got != exitUsage {
		t.Fatalf("usage exit = %d", got)
	}
	validateReapCLI(t, readFile(t, stdout.Name()))
}

func TestRunReap_JSONIncludesUnreadableSweepRows(t *testing.T) {
	repo := t.TempDir()
	reapCLIGit(t, repo, "init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reapCLIGit(t, repo, "add", "README.md")
	reapCLIGit(t, repo, "commit", "-qm", "initial")
	state := t.TempDir()
	t.Setenv("PEERROBOTS_DIR", state)
	t.Setenv("PEER_HIRE_NO_BEAD", "1")
	t.Chdir(repo)
	const unreadableID = "eng_reap_unreadable"
	registryRoot := filepath.Join(state, "registry")
	if err := os.MkdirAll(registryRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(registryRoot, unreadableID+".json"), []byte("not JSON"), 0o644); err != nil {
		t.Fatal(err)
	}

	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runReap("reap", []string{"--json"}, stdout, stderr); got != exitTransactionError {
		t.Fatalf("exit=%d, want transaction failure; stderr=%s", got, readFile(t, stderr.Name()))
	}
	raw := readFile(t, stdout.Name())
	validateReapCLI(t, raw)
	var decoded struct {
		Errors []reapJSONError `json:"errors"`
	}
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Errors) == 0 {
		t.Fatalf("reap JSON concealed unreadable row: %s", raw)
	}
	for _, finding := range decoded.Errors {
		if finding.EngagementID == unreadableID && strings.Contains(finding.Detail, "load:") {
			return
		}
	}
	t.Fatalf("reap JSON omitted the unreadable row detail: %+v", decoded.Errors)
}

func TestRunReap_StrandedInvocationAppearsOnJSONAndHumanSurfaces(t *testing.T) {
	repo := t.TempDir()
	reapCLIGit(t, repo, "init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	reapCLIGit(t, repo, "add", "README.md")
	reapCLIGit(t, repo, "commit", "-qm", "initial")
	state := t.TempDir()
	t.Setenv("PEERROBOTS_DIR", state)
	t.Setenv("PEER_HIRE_NO_BEAD", "1")
	t.Chdir(repo)
	registryRoot := filepath.Join(state, "registry")
	host, err := os.Hostname()
	if err != nil {
		t.Fatal(err)
	}
	addStranded := func(id string) {
		t.Helper()
		row := statusTestRow(id, registry.StateInvoking)
		row.Verb = "ask"
		if err := registry.Create(registryRoot, row); err != nil {
			t.Fatal(err)
		}
		lease := supervisor.Lease{
			LeaseSchemaVersion: supervisor.LeaseSchemaVersion, EngagementID: id, Pid: 999999, Host: host,
			ClockSource: "test", RenewedAt: time.Now().Add(-2 * time.Hour).UTC().Format(time.RFC3339),
			LeaseExpiresAt: time.Now().Add(-time.Hour).UTC().Format(time.RFC3339), LeaseTTLSeconds: 60, RenewalCount: 1,
		}
		body, err := json.Marshal(lease)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(registryRoot, id+".lease.json"), body, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	const jsonID = "eng_reap_stranded_json"
	addStranded(jsonID)
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if got := runReap("reap", []string{"--json"}, stdout, stderr); got != exitOK {
		t.Fatalf("JSON reap exit=%d stderr=%s", got, readFile(t, stderr.Name()))
	}
	raw := readFile(t, stdout.Name())
	validateReapCLI(t, raw)
	var jsonResult struct {
		StrandedSweep reapJSONStrandedSweep `json:"stranded_sweep"`
	}
	if err := json.Unmarshal([]byte(raw), &jsonResult); err != nil {
		t.Fatal(err)
	}
	if jsonResult.StrandedSweep.Visited != 1 || len(jsonResult.StrandedSweep.Terminalized) != 1 || jsonResult.StrandedSweep.Terminalized[0].EngagementID != jsonID || !strings.Contains(jsonResult.StrandedSweep.Terminalized[0].Reason, "stranded invoking") {
		t.Fatalf("stranded JSON = %s", raw)
	}

	const humanID = "eng_reap_stranded_human"
	addStranded(humanID)
	stdout, stderr = withFakeStdio(t, t.TempDir(), "")
	if got := runReap("reap", nil, stdout, stderr); got != exitOK {
		t.Fatalf("human reap exit=%d stderr=%s", got, readFile(t, stderr.Name()))
	}
	if text := readFile(t, stdout.Name()); !containsAll(text, "closed "+humanID, "stranded invoking") {
		t.Fatalf("human reap omitted stranded terminalization: %q", text)
	}
}
