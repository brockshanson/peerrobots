package status_test

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/status"
)

func TestElj0ChangedPathsAndOverlapAcrossHireWorktrees(t *testing.T) {
	repo := elj0GitRepo(t)
	t.Chdir(repo)
	base := strings.TrimSpace(elj0Git(t, repo, "rev-parse", "HEAD"))
	first := filepath.Join(t.TempDir(), "first")
	second := filepath.Join(t.TempDir(), "second")
	elj0Git(t, repo, "worktree", "add", "-q", "-b", "elj0-first", first, base)
	elj0Git(t, repo, "worktree", "add", "-q", "-b", "elj0-second", second, base)
	t.Cleanup(func() {
		_ = exec.Command("git", "-C", repo, "worktree", "remove", "--force", first).Run()
		_ = exec.Command("git", "-C", repo, "worktree", "remove", "--force", second).Run()
	})

	const changedPath = "internal/peer/seatpaths/configpath_table_test.go"
	for _, workdir := range []string{first, second} {
		fullPath := filepath.Join(workdir, filepath.FromSlash(changedPath))
		if err := os.MkdirAll(filepath.Dir(fullPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(fullPath, []byte("package seatpaths\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	registryRoot := t.TempDir()
	for id, workdir := range map[string]string{"eng_elj0_first": first, "eng_elj0_second": second} {
		row := &registry.Row{
			EngagementSchemaVersion: "3.0.0",
			EngagementID:            id,
			Name:                    "hire-" + id,
			Verb:                    "hire",
			Seat:                    "codex",
			DriverTier:              "cli",
			Tenure:                  "bounded",
			Integration:             "none",
			State:                   registry.StateInvoking,
			Workdir:                 &workdir,
			BaseCommit:              base,
			CreatedAt:               "2026-12-12T10:00:00Z",
		}
		if err := registry.Create(registryRoot, row); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
	}

	report, err := status.Query(status.Options{
		RegistryRoot:    registryRoot,
		LogDir:          filepath.Join(registryRoot, "no-events"),
		IncludeTerminal: true,
		Now: func() time.Time {
			return time.Date(2026, 12, 12, 10, 1, 0, 0, time.UTC)
		},
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(report.Snapshots) != 2 {
		t.Fatalf("Snapshots = %d, want 2", len(report.Snapshots))
	}
	for _, snapshot := range report.Snapshots {
		if !reflect.DeepEqual(snapshot.ChangedPaths, []status.ChangedPath{{Path: changedPath}}) {
			t.Fatalf("%s ChangedPaths = %#v, want [%q]", snapshot.EngagementID, snapshot.ChangedPaths, changedPath)
		}
	}
	if got, want := report.PathOverlaps, []status.PathOverlap{{
		Path:          changedPath,
		EngagementIDs: []string{"eng_elj0_first", "eng_elj0_second"},
	}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("PathOverlaps = %#v, want %#v", got, want)
	}

	table := status.FormatTable(report)
	if !strings.Contains(table, "warning: overlapping changed path "+changedPath+" (eng_elj0_first, eng_elj0_second)") {
		t.Fatalf("table omitted overlap warning:\n%s", table)
	}
	detail := status.FormatDetail(report)
	if !strings.Contains(detail, "changed_path:   "+changedPath) || !strings.Contains(detail, "warning:        changed path overlaps "+changedPath+" with eng_elj0_second") {
		t.Fatalf("detail omitted changed path or overlap warning:\n%s", detail)
	}

	rawJSON, err := status.FormatJSON(report)
	if err != nil {
		t.Fatalf("FormatJSON: %v", err)
	}
	var wire struct {
		Rows []struct {
			EngagementID string   `json:"engagement_id"`
			ChangedPaths []string `json:"changed_paths"`
		} `json:"rows"`
		PathOverlaps []struct {
			Path          string   `json:"path"`
			EngagementIDs []string `json:"engagement_ids"`
		} `json:"path_overlaps"`
	}
	if err := json.Unmarshal([]byte(rawJSON), &wire); err != nil {
		t.Fatalf("unmarshal status JSON: %v\n%s", err, rawJSON)
	}
	if len(wire.Rows) != 2 || !reflect.DeepEqual(wire.Rows[0].ChangedPaths, []string{changedPath}) || !reflect.DeepEqual(wire.Rows[1].ChangedPaths, []string{changedPath}) {
		t.Fatalf("wire changed_paths = %#v, want the shared path for both rows", wire.Rows)
	}
	if len(wire.PathOverlaps) != 1 || wire.PathOverlaps[0].Path != changedPath || !reflect.DeepEqual(wire.PathOverlaps[0].EngagementIDs, []string{"eng_elj0_first", "eng_elj0_second"}) {
		t.Fatalf("wire path_overlaps = %#v, want one shared-path warning", wire.PathOverlaps)
	}
}

func TestElj0ChangedPathHookMarksIncompleteAndSkipsIneligibleRows(t *testing.T) {
	registryRoot := t.TempDir()
	for id, workdir := range map[string]string{
		"eng_elj0_active":    "active",
		"eng_elj0_peer":      "peer",
		"eng_elj0_harvested": "harvested",
		"eng_elj0_terminal":  "terminal",
		"eng_elj0_captured":  "captured",
	} {
		row := &registry.Row{
			EngagementSchemaVersion: "3.0.0",
			EngagementID:            id,
			Name:                    id,
			Verb:                    "hire",
			Seat:                    "codex",
			DriverTier:              "cli",
			Tenure:                  "bounded",
			Integration:             "none",
			State:                   registry.StateInvoking,
			Workdir:                 &workdir,
			BaseCommit:              "base",
			CreatedAt:               "2026-12-12T10:00:00Z",
		}
		if id == "eng_elj0_terminal" {
			row.State = registry.StateIdle
		}
		if id == "eng_elj0_harvested" {
			stamp := "2026-12-12T10:01:00Z"
			row.HarvestedAt = &stamp
		}
		if id == "eng_elj0_captured" {
			row.State = registry.StateIdle
		}
		if err := registry.Create(registryRoot, row); err != nil {
			t.Fatalf("create %s: %v", id, err)
		}
	}
	if err := registry.Create(registryRoot, &registry.Row{
		EngagementSchemaVersion: "3.0.0",
		EngagementID:            "eng_elj0_ask",
		Name:                    "ask",
		Verb:                    "ask",
		Seat:                    "codex",
		DriverTier:              "cli",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateInvoking,
		CreatedAt:               "2026-12-12T10:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}

	observed := map[string]bool{}
	logDir := filepath.Join(registryRoot, "events")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logDir, "events.jsonl"), []byte(`{"engagement_id":"eng_elj0_captured","event_type":"engagement_captured","timestamp":"2026-12-12T10:01:00Z","writer_id":"w1","sequence_number":1,"data":null}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	report, err := status.Query(status.Options{
		RegistryRoot:    registryRoot,
		LogDir:          logDir,
		IncludeTerminal: true,
		ChangedPaths: func(workdir, _ string) ([]string, error) {
			observed[workdir] = true
			if workdir == "active" {
				return nil, errors.New("bounded observer failed")
			}
			return []string{"untracked-only.go"}, nil
		},
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if !observed["active"] || !observed["peer"] || !observed["captured"] {
		t.Fatalf("ChangedPaths observed = %#v, want active, peer, and captured hires", observed)
	}
	for _, workdir := range []string{"harvested", "terminal"} {
		if observed[workdir] {
			t.Fatalf("ChangedPaths observed terminal/non-active workdir %q: %#v", workdir, observed)
		}
	}
	if !report.PathOverlapsIncomplete {
		t.Fatal("PathOverlapsIncomplete = false with an active hire whose changed paths were unavailable")
	}
	for _, snapshot := range report.Snapshots {
		if snapshot.EngagementID == "eng_elj0_active" && snapshot.ChangedPaths != nil {
			t.Fatalf("active ChangedPaths = %#v, want unavailable nil", snapshot.ChangedPaths)
		}
	}
	if human := status.FormatTable(report); !strings.Contains(human, "overlap check incomplete") {
		t.Fatalf("table did not disclose incomplete overlap comparison:\n%s", human)
	}
	data, err := status.FormatJSON(report)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Rows []struct {
			EngagementID string          `json:"engagement_id"`
			ChangedPaths json.RawMessage `json:"changed_paths"`
		} `json:"rows"`
		PathOverlapsComplete bool `json:"path_overlaps_complete"`
	}
	if err := json.Unmarshal([]byte(data), &wire); err != nil {
		t.Fatalf("unmarshal status JSON: %v\n%s", err, data)
	}
	if wire.PathOverlapsComplete {
		t.Fatalf("path_overlaps_complete = true, want false:\n%s", data)
	}
	for _, row := range wire.Rows {
		if row.EngagementID == "eng_elj0_active" && string(row.ChangedPaths) != "null" {
			t.Fatalf("active changed_paths = %s, want null", row.ChangedPaths)
		}
	}
}

func TestElj0ChangedPathHookDetectsSharedPaths(t *testing.T) {
	registryRoot := t.TempDir()
	for id, workdir := range map[string]string{"eng_elj0_one": "one", "eng_elj0_two": "two"} {
		row := &registry.Row{
			EngagementSchemaVersion: "3.0.0",
			EngagementID:            id,
			Name:                    id,
			Verb:                    "hire",
			Seat:                    "codex",
			DriverTier:              "cli",
			Tenure:                  "bounded",
			Integration:             "none",
			State:                   registry.StateInvoking,
			Workdir:                 &workdir,
			BaseCommit:              "base",
			CreatedAt:               "2026-12-12T10:00:00Z",
		}
		if err := registry.Create(registryRoot, row); err != nil {
			t.Fatal(err)
		}
	}
	report, err := status.Query(status.Options{
		RegistryRoot: registryRoot,
		LogDir:       filepath.Join(registryRoot, "no-events"),
		ChangedPaths: func(_, _ string) ([]string, error) { return []string{"new/untracked.go"}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if report.PathOverlapsIncomplete || !reflect.DeepEqual(report.PathOverlaps, []status.PathOverlap{{
		Path:          "new/untracked.go",
		EngagementIDs: []string{"eng_elj0_one", "eng_elj0_two"},
	}}) {
		t.Fatalf("untracked-only path overlap = %#v (incomplete=%v)", report.PathOverlaps, report.PathOverlapsIncomplete)
	}
}

func TestElj0DefaultListingComparesHiddenCapturedHire(t *testing.T) {
	registryRoot := t.TempDir()
	for id, workdir := range map[string]string{"eng_elj0_active": "active", "eng_elj0_captured": "captured"} {
		row := &registry.Row{
			EngagementSchemaVersion: "3.0.0",
			EngagementID:            id,
			Name:                    id,
			Verb:                    "hire",
			Seat:                    "codex",
			DriverTier:              "cli",
			Tenure:                  "bounded",
			Integration:             "none",
			State:                   registry.StateInvoking,
			Workdir:                 &workdir,
			BaseCommit:              "base",
			CreatedAt:               "2026-12-12T10:00:00Z",
		}
		if id == "eng_elj0_captured" {
			row.State = registry.StateIdle
		}
		if err := registry.Create(registryRoot, row); err != nil {
			t.Fatal(err)
		}
	}
	logDir := filepath.Join(registryRoot, "events")
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(logDir, "events.jsonl"), []byte(`{"engagement_id":"eng_elj0_captured","event_type":"engagement_captured","timestamp":"2026-12-12T10:01:00Z","writer_id":"w1","sequence_number":1,"data":null}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	observed := map[string]bool{}
	report, err := status.Query(status.Options{
		RegistryRoot: registryRoot,
		LogDir:       logDir,
		ChangedPaths: func(workdir, _ string) ([]string, error) {
			observed[workdir] = true
			return []string{"shared.go"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Snapshots) != 1 || report.Snapshots[0].EngagementID != "eng_elj0_active" {
		t.Fatalf("default rows = %#v, want only the active hire", report.Snapshots)
	}
	if !observed["active"] || !observed["captured"] {
		t.Fatalf("ChangedPaths observed = %#v, want the active and hidden captured hires", observed)
	}
	want := []status.PathOverlap{{Path: "shared.go", EngagementIDs: []string{"eng_elj0_active", "eng_elj0_captured"}}}
	if !reflect.DeepEqual(report.PathOverlaps, want) {
		t.Fatalf("PathOverlaps = %#v, want %#v", report.PathOverlaps, want)
	}
}

func TestElj0SingleComparisonReadFailureIsIncomplete(t *testing.T) {
	registryRoot := t.TempDir()
	for id, workdir := range map[string]string{"eng_elj0_selected": "selected", "eng_elj0_unreadable": "unreadable"} {
		row := &registry.Row{
			EngagementSchemaVersion: "3.0.0", EngagementID: id, Name: id,
			Verb: "hire", Seat: "codex", DriverTier: "cli", Tenure: "bounded", Integration: "none",
			State: registry.StateInvoking, Workdir: &workdir, BaseCommit: "base", CreatedAt: "2026-12-12T10:00:00Z",
		}
		if err := registry.Create(registryRoot, row); err != nil {
			t.Fatal(err)
		}
	}
	report, err := status.Query(status.Options{
		RegistryRoot: registryRoot,
		LogDir:       filepath.Join(registryRoot, "no-events"),
		EngagementID: "eng_elj0_selected",
		LoadRow: func(root, id string) (*registry.Row, error) {
			if id == "eng_elj0_unreadable" {
				return nil, errors.New("contained row is unavailable")
			}
			return registry.Load(root, id)
		},
		ChangedPaths: func(_, _ string) ([]string, error) { return []string{"shared.go"}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if !report.PathOverlapsIncomplete {
		t.Fatal("PathOverlapsIncomplete = false after another hire row could not be read")
	}
	data, err := status.FormatJSON(report)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		PathOverlapsComplete bool `json:"path_overlaps_complete"`
	}
	if err := json.Unmarshal([]byte(data), &wire); err != nil {
		t.Fatal(err)
	}
	if wire.PathOverlapsComplete {
		t.Fatalf("wire claimed a complete comparison after an unreadable row:\n%s", data)
	}
}

func TestElj0ReadonlyHireIsNotObservedOrCompared(t *testing.T) {
	registryRoot := t.TempDir()
	for id, workdir := range map[string]string{"eng_elj0_writing": "writing", "eng_elj0_readonly": "readonly"} {
		row := &registry.Row{
			EngagementSchemaVersion: "3.0.0", EngagementID: id, Name: id,
			Verb: "hire", Seat: "codex", DriverTier: "cli", Tenure: "bounded", Integration: "none",
			State: registry.StateInvoking, Workdir: &workdir, BaseCommit: "base", CreatedAt: "2026-12-12T10:00:00Z",
		}
		if id == "eng_elj0_readonly" {
			row.Fence = fence.Profile{fence.SlatFS: {Mode: "readonly"}}
		}
		if err := registry.Create(registryRoot, row); err != nil {
			t.Fatal(err)
		}
	}
	observed := map[string]bool{}
	report, err := status.Query(status.Options{
		RegistryRoot: registryRoot,
		LogDir:       filepath.Join(registryRoot, "no-events"),
		ChangedPaths: func(workdir, _ string) ([]string, error) {
			observed[workdir] = true
			return []string{"shared.go"}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if observed["readonly"] || !observed["writing"] {
		t.Fatalf("ChangedPaths observed = %#v, want only the writing hire", observed)
	}
	if report.PathOverlapsIncomplete || len(report.PathOverlaps) != 0 {
		t.Fatalf("readonly hire affected overlap report: overlaps=%#v incomplete=%v", report.PathOverlaps, report.PathOverlapsIncomplete)
	}
}

func TestElj0ContainmentAdapterRequiresChangedPathAdapter(t *testing.T) {
	repo := elj0GitRepo(t)
	t.Chdir(repo)
	base := strings.TrimSpace(elj0Git(t, repo, "rev-parse", "HEAD"))
	lane := filepath.Join(t.TempDir(), "lane")
	elj0Git(t, repo, "worktree", "add", "-q", "--detach", lane)
	registryRoot := t.TempDir()
	if err := registry.Create(registryRoot, &registry.Row{
		EngagementSchemaVersion: "3.0.0", EngagementID: "eng_elj0_contained", Name: "contained",
		Verb: "hire", Seat: "codex", DriverTier: "cli", Tenure: "bounded", Integration: "none",
		State: registry.StateInvoking, Workdir: &lane, BaseCommit: base, CreatedAt: "2026-12-12T10:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}
	report, err := status.Query(status.Options{
		RegistryRoot: registryRoot,
		LogDir:       filepath.Join(registryRoot, "no-events"),
		LoadRow:      registry.Load,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !report.PathOverlapsIncomplete || report.Snapshots[0].ChangedPaths != nil {
		t.Fatalf("uncontained default observer ran through LoadRow adapter: paths=%#v incomplete=%v", report.Snapshots[0].ChangedPaths, report.PathOverlapsIncomplete)
	}
}

func TestElj0ChangedPathHookNormalizesNilToEmpty(t *testing.T) {
	registryRoot := t.TempDir()
	workdir := "known-clean"
	if err := registry.Create(registryRoot, &registry.Row{
		EngagementSchemaVersion: "3.0.0",
		EngagementID:            "eng_elj0_clean",
		Name:                    "clean",
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "cli",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateInvoking,
		Workdir:                 &workdir,
		BaseCommit:              "base",
		CreatedAt:               "2026-12-12T10:00:00Z",
	}); err != nil {
		t.Fatal(err)
	}

	report, err := status.Query(status.Options{
		RegistryRoot: registryRoot,
		LogDir:       filepath.Join(registryRoot, "no-events"),
		ChangedPaths: func(_, _ string) ([]string, error) { return nil, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := report.Snapshots[0].ChangedPaths; got == nil || len(got) != 0 {
		t.Fatalf("ChangedPaths = %#v, want known-empty slice", got)
	}
	data, err := status.FormatJSON(report)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Rows []struct {
			ChangedPaths json.RawMessage `json:"changed_paths"`
		} `json:"rows"`
	}
	if err := json.Unmarshal([]byte(data), &wire); err != nil {
		t.Fatalf("unmarshal status JSON: %v\n%s", err, data)
	}
	if len(wire.Rows) != 1 || string(wire.Rows[0].ChangedPaths) != "[]" {
		t.Fatalf("wire changed_paths = %#v, want []:\n%s", wire.Rows, data)
	}
}

func elj0GitRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	elj0Git(t, repo, "init", "-q")
	elj0Git(t, repo, "config", "core.autocrlf", "false")
	elj0Git(t, repo, "config", "user.email", "test@example.com")
	elj0Git(t, repo, "config", "user.name", "test")
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	elj0Git(t, repo, "add", "README.md")
	elj0Git(t, repo, "commit", "-q", "-m", "initial")
	return repo
}

func elj0Git(t *testing.T, dir string, args ...string) string {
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

func TestStatusNeverOpensTheFolderOfAJobFromElsewhere(t *testing.T) {
	root, workdir := t.TempDir(), "somewhere"
	row := &registry.Row{EngagementSchemaVersion: "3.0.0", EngagementID: "eng_elj0_other", Name: "other", Verb: "hire", Seat: "codex", DriverTier: "cli",
		Tenure: "bounded", Integration: "none", State: registry.StateInvoking, Workdir: &workdir, BaseCommit: "base", CreatedAt: "2026-12-12T10:00:00Z"}
	if err := registry.Create(root, row); err != nil {
		t.Fatal(err)
	}
	opened := 0
	look := func() {
		t.Helper()
		report, err := status.Query(status.Options{RegistryRoot: root, ChangedPaths: func(string, string) ([]string, error) { opened++; return nil, nil }})
		if err != nil || len(report.Snapshots) != 1 {
			t.Fatalf("%+v %v", report, err)
		}
	}
	if look(); opened == 0 {
		t.Fatal("status didn't look at the user's own job")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)
	opened = 0
	if look(); opened != 0 {
		t.Error("status opened a folder that a record from elsewhere names")
	}
}
