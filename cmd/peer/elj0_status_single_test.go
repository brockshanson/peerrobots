package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/status"
)

func TestStatusSingleIDReportsChangedPathOverlap(t *testing.T) {
	repo := statusOverlapRepo(t)
	t.Chdir(repo)
	base := strings.TrimSpace(statusOverlapGit(t, repo, "rev-parse", "HEAD"))
	first := filepath.Join(t.TempDir(), "first")
	second := filepath.Join(t.TempDir(), "second")
	statusOverlapGit(t, repo, "worktree", "add", "-q", "-b", "status-overlap-first", first, base)
	statusOverlapGit(t, repo, "worktree", "add", "-q", "-b", "status-overlap-second", second, base)
	t.Cleanup(func() {
		_ = exec.Command("git", "-C", repo, "worktree", "remove", "--force", first).Run()
		_ = exec.Command("git", "-C", repo, "worktree", "remove", "--force", second).Run()
	})

	const changedPath = "internal/peer/seatpaths/configpath_table_test.go"
	for _, workdir := range []string{first, second} {
		path := filepath.Join(workdir, filepath.FromSlash(changedPath))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("package seatpaths\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	registryRoot := t.TempDir()
	for id, workdir := range map[string]string{"eng_status_first": first, "eng_status_second": second} {
		row := statusTestRow(id, registry.StateInvoking)
		row.Verb = "hire"
		row.Workdir = &workdir
		row.BaseCommit = base
		row.CreatedAt = "2026-12-12T10:00:00Z"
		if err := registry.Create(registryRoot, row); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEERROBOTS_LOG_DIR", filepath.Join(registryRoot, "no-events"))

	textOut, textErr := withFakeStdio(t, t.TempDir(), "")
	if code := runStatus([]string{"eng_status_first"}, textOut, textErr); code != exitOK {
		t.Fatalf("text status exit = %d stderr=%s", code, readFile(t, textErr.Name()))
	}
	if body := readFile(t, textOut.Name()); !strings.Contains(flatText(body), "overlap "+changedPath+" also changed by eng_status_second") {
		t.Fatalf("single-id detail omitted cross-hire path overlap:\n%s", body)
	}

	jsonOut, jsonErr := withFakeStdio(t, t.TempDir(), "")
	if code := runStatus([]string{"eng_status_first", "--json"}, jsonOut, jsonErr); code != exitOK {
		t.Fatalf("JSON status exit = %d stderr=%s", code, readFile(t, jsonErr.Name()))
	}
	var wire struct {
		Rows []struct {
			EngagementID string `json:"engagement_id"`
		} `json:"rows"`
		PathOverlaps []struct {
			Path          string   `json:"path"`
			EngagementIDs []string `json:"engagement_ids"`
		} `json:"path_overlaps"`
	}
	if err := json.Unmarshal([]byte(readFile(t, jsonOut.Name())), &wire); err != nil {
		t.Fatal(err)
	}
	if len(wire.Rows) != 1 || wire.Rows[0].EngagementID != "eng_status_first" {
		t.Fatalf("single-id JSON rows = %#v", wire.Rows)
	}
	if len(wire.PathOverlaps) != 1 || wire.PathOverlaps[0].Path != changedPath || strings.Join(wire.PathOverlaps[0].EngagementIDs, ",") != "eng_status_first,eng_status_second" {
		t.Fatalf("single-id JSON path_overlaps = %#v", wire.PathOverlaps)
	}
}

func TestStatusReconcileLineSkipsChangedPathObservation(t *testing.T) {
	saved := queryStatus
	t.Cleanup(func() { queryStatus = saved })
	called := false
	queryStatus = func(opts status.Options) (*status.Report, error) {
		called = true
		if !opts.SkipChangedPaths {
			t.Fatal("--reconcile-line did not suppress changed-path Git observation")
		}
		return &status.Report{}, nil
	}
	stdout, stderr := withFakeStdio(t, t.TempDir(), "")
	if code := runStatus([]string{"--reconcile-line"}, stdout, stderr); code != exitOK {
		t.Fatalf("exit = %d stderr=%s", code, readFile(t, stderr.Name()))
	}
	if !called {
		t.Fatal("--reconcile-line never reached the status query")
	}
}

func statusOverlapRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	statusOverlapGit(t, repo, "init", "-q")
	statusOverlapGit(t, repo, "config", "user.email", "test@example.com")
	statusOverlapGit(t, repo, "config", "user.name", "test")
	statusOverlapGit(t, repo, "config", "core.autocrlf", "false")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	statusOverlapGit(t, repo, "add", "README.md")
	statusOverlapGit(t, repo, "commit", "-q", "-m", "initial")
	return repo
}

func statusOverlapGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git -C %s %v: %v\n%s", dir, args, err, out)
	}
	return string(out)
}
