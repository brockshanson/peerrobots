package status

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

func writeRow(t *testing.T, root string, row *registry.Row) {
	t.Helper()
	if err := registry.Create(root, row); err != nil && err != registry.ErrExists {
		t.Fatalf("Create %s: %v", row.EngagementID, err)
	} else if err == registry.ErrExists {
		if err := registry.Save(root, row); err != nil {
			t.Fatalf("Save %s: %v", row.EngagementID, err)
		}
	}
}

func baseRow(id string, state registry.State) *registry.Row {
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

// writeWriterMaxLine leaves exactly one on-disk line at the writer's public
// maximum. The calibration write and final write both use the real writer;
// a retry handles RFC3339Nano's variable-width fractional seconds.
func writeWriterMaxLine(t *testing.T, logDir, engagementID string) string {
	t.Helper()
	path := filepath.Join(logDir, pevent.StreamFile)
	for attempt := 0; attempt < 32; attempt++ {
		if attempt > 0 {
			if err := os.Truncate(path, 0); err != nil {
				t.Fatalf("clear prior boundary attempt: %v", err)
			}
		}
		w, err := pevent.NewWriter(logDir, "reader-cap-session", "reader-cap-run")
		if err != nil {
			t.Fatalf("NewWriter: %v", err)
		}
		if _, err := w.Append(engagementID, pevent.EngagementStarted, "agent", "role", map[string]interface{}{"payload": ""}); err != nil {
			t.Fatalf("calibration Append: %v", err)
		}
		base, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read calibration line: %v", err)
		}
		if len(base) == 0 || base[len(base)-1] != '\n' {
			t.Fatalf("calibration write is not one newline-terminated line: %d bytes", len(base))
		}
		if err := os.Truncate(path, 0); err != nil {
			t.Fatalf("truncate calibration line: %v", err)
		}
		payloadBytes := pevent.MaxLineBytes - (len(base) - 1)
		if _, err := w.Append(engagementID, pevent.EngagementStarted, "agent", "role", map[string]interface{}{"payload": strings.Repeat("x", payloadBytes)}); err != nil {
			t.Fatalf("boundary Append: %v", err)
		}
		line, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read boundary line: %v", err)
		}
		if len(line) == pevent.MaxLineBytes+1 && line[len(line)-1] == '\n' {
			return path
		}
	}
	t.Fatalf("writer did not produce a line of exactly MaxLineBytes = %d", pevent.MaxLineBytes)
	return ""
}

func TestDigestByEngagementReadsWriterMaxLine(t *testing.T) {
	dir := t.TempDir()
	path := writeWriterMaxLine(t, dir, "eng_reader_cap")
	digests, _, err := digestByEngagement(path, []string{"eng_reader_cap"}, 0)
	if err != nil {
		t.Fatalf("digestByEngagement scanner.Err() = %v, want nil for a writer-max line", err)
	}
	if _, ok := digests["eng_reader_cap"]; !ok {
		t.Fatal("digestByEngagement omitted the writer-max line")
	}
}

func TestQueryFiltersTerminalByDefault(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_a", registry.StateInvoking))
	writeRow(t, dir, baseRow("eng_b", registry.StateIdle))

	report, err := Query(Options{RegistryRoot: dir, LogDir: filepath.Join(dir, "no-events-here")})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(report.Snapshots) != 1 || report.Snapshots[0].EngagementID != "eng_a" {
		t.Fatalf("default query = %+v, want only eng_a", report.Snapshots)
	}

	all, err := Query(Options{RegistryRoot: dir, IncludeTerminal: true, LogDir: filepath.Join(dir, "no-events-here")})
	if err != nil {
		t.Fatalf("Query IncludeTerminal: %v", err)
	}
	if len(all.Snapshots) != 2 {
		t.Fatalf("IncludeTerminal query = %d rows, want 2", len(all.Snapshots))
	}
}

func TestSingleIDChangedPathObservationUsesOneDeadlineAndParallelRows(t *testing.T) {
	dir := t.TempDir()
	for id, workdir := range map[string]string{"eng_paths_one": "one", "eng_paths_two": "two"} {
		row := baseRow(id, registry.StateInvoking)
		row.Verb = "hire"
		row.Workdir = &workdir
		row.BaseCommit = "base"
		writeRow(t, dir, row)
	}
	saved := observeChangedPathsGit
	t.Cleanup(func() { observeChangedPathsGit = saved })
	started := make(chan string, 2)
	release := make(chan struct{})
	var contexts []context.Context
	var contextsMu sync.Mutex
	observeChangedPathsGit = func(ctx context.Context, _, workdir, _ string) ([]string, error) {
		contextsMu.Lock()
		contexts = append(contexts, ctx)
		contextsMu.Unlock()
		started <- workdir
		<-release
		return []string{}, nil
	}
	type queryResult struct {
		report *Report
		err    error
	}
	result := make(chan queryResult, 1)
	go func() {
		report, err := Query(Options{RegistryRoot: dir, LogDir: filepath.Join(dir, "no-events"), EngagementID: "eng_paths_one"})
		result <- queryResult{report: report, err: err}
	}()
	for i := 0; i < 2; i++ {
		select {
		case <-started:
		case <-time.After(500 * time.Millisecond):
			close(release)
			<-result
			t.Fatal("single-id comparison started its Git observations serially")
		}
	}
	close(release)
	got := <-result
	if got.err != nil {
		t.Fatalf("Query: %v", got.err)
	}
	if len(got.report.Snapshots) != 1 {
		t.Fatalf("Snapshots = %d, want only the selected row", len(got.report.Snapshots))
	}
	contextsMu.Lock()
	defer contextsMu.Unlock()
	if len(contexts) != 2 || contexts[0] != contexts[1] {
		t.Fatalf("Git observation contexts = %#v, want one shared response deadline", contexts)
	}
}

func TestSkipChangedPathsLeavesOverlapIncomplete(t *testing.T) {
	dir := t.TempDir()
	workdir := "workdir"
	row := baseRow("eng_paths_skipped", registry.StateInvoking)
	row.Verb = "hire"
	row.Workdir = &workdir
	row.BaseCommit = "base"
	writeRow(t, dir, row)
	report, err := Query(Options{
		RegistryRoot:     dir,
		LogDir:           filepath.Join(dir, "no-events"),
		SkipChangedPaths: true,
		ChangedPaths: func(_, _ string) ([]string, error) {
			return []string{}, nil
		},
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if !report.PathOverlapsIncomplete {
		t.Fatal("SkipChangedPaths reported a complete overlap comparison")
	}
	data, err := FormatJSON(report)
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
		t.Fatalf("skipped observation claimed complete on the JSON wire:\n%s", data)
	}
}

func TestQuerySingleEngagementNotFound(t *testing.T) {
	dir := t.TempDir()
	_, err := Query(Options{RegistryRoot: dir, EngagementID: "eng_missing"})
	if err == nil {
		t.Fatal("expected ErrNotFound")
	}
	var nf *ErrNotFound
	if !errors.As(err, &nf) {
		t.Fatalf("error = %v, want *ErrNotFound", err)
	}
}

func TestQueryEvaluatesLeaseState(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_live", registry.StateInvoking))

	handle, _, err := supervisor.Start(supervisor.Options{
		EngagementID:  "eng_live",
		DriverTier:    "cli",
		LeaseDir:      dir,
		TTL:           time.Hour,
		RenewInterval: time.Hour,
		Host:          "test-host",
	})
	if err != nil {
		t.Fatalf("supervisor.Start: %v", err)
	}
	defer handle.Stop()

	report, err := Query(Options{RegistryRoot: dir, LeaseDir: dir, Host: "test-host", LogDir: filepath.Join(dir, "no-events")})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(report.Snapshots) != 1 {
		t.Fatalf("got %d rows, want 1", len(report.Snapshots))
	}
	if report.Snapshots[0].LeaseState != supervisor.StateInvoking {
		t.Fatalf("LeaseState = %q, want invoking", report.Snapshots[0].LeaseState)
	}
}

func TestQuerySkipsTheLeaseAFinishedJobNoLongerHas(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_running", registry.StateInvoking))
	for id, state := range map[string]registry.State{"eng_idle": registry.StateIdle, "eng_error": registry.StateError, "eng_kept": registry.StateIdle} {
		writeRow(t, dir, baseRow(id, state))
	}
	if err := os.WriteFile(filepath.Join(dir, "eng_kept.lease.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	var asked []string
	report, err := Query(Options{
		RegistryRoot: dir, LeaseDir: dir, LogDir: filepath.Join(dir, "no-events"), IncludeTerminal: true,
		LoadLease: func(_, id string) (*supervisor.Lease, error) {
			asked = append(asked, id)
			return &supervisor.Lease{Pid: 77}, nil
		},
	})
	if err != nil || len(report.Snapshots) != 4 {
		t.Fatalf("Query = %+v, %v", report, err)
	}
	slices.Sort(asked)
	if !slices.Equal(asked, []string{"eng_kept", "eng_running"}) {
		t.Errorf("read the leases of %v", asked)
	}
	for _, snap := range report.Snapshots {
		if (snap.LeasePID == 77) != slices.Contains(asked, snap.EngagementID) {
			t.Errorf("%s shows lease process %d", snap.EngagementID, snap.LeasePID)
		}
	}
}

func TestQueryReportsAbandonedLeaseLessMint(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 10, 18, 12, 0, 0, 0, time.UTC)
	pid := 424242
	row := baseRow("eng_mint_abandoned", registry.StateMinting)
	row.EngagementSchemaVersion = registry.SchemaVersion
	row.CreatedAt = now.Add(-3 * time.Hour).Format(time.RFC3339)
	row.MintPID = &pid
	row.MintHost = "test-host"
	writeRow(t, dir, row)

	report, err := Query(Options{
		RegistryRoot: dir,
		LeaseDir:     dir,
		LogDir:       filepath.Join(dir, "no-events"),
		Now:          func() time.Time { return now },
		Probe:        func(int) bool { return false },
		Host:         "test-host",
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(report.Snapshots) != 1 {
		t.Fatalf("snapshots = %d, want 1", len(report.Snapshots))
	}
	if got := report.Snapshots[0].LeaseState; got != supervisor.StateAbandoned {
		t.Fatalf("LeaseState = %q, want %q", got, supervisor.StateAbandoned)
	}
}

func TestQueryEventRecencyDegradesGracefully(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_ev", registry.StateInvoking))

	t.Run("missing log", func(t *testing.T) {
		report, err := Query(Options{RegistryRoot: dir, LogDir: filepath.Join(dir, "no-such-dir")})
		if err != nil {
			t.Fatalf("Query: %v", err)
		}
		if !report.EventLogMissing {
			t.Fatal("EventLogMissing = false, want true")
		}
		if report.Snapshots[0].LastEventType != "" {
			t.Fatalf("LastEventType = %q, want empty", report.Snapshots[0].LastEventType)
		}
	})

	t.Run("present log, one bad line, one good line, most recent wins", func(t *testing.T) {
		logDir := filepath.Join(dir, "events")
		if err := os.MkdirAll(logDir, 0o755); err != nil {
			t.Fatal(err)
		}
		lines := "not-json-at-all\n" +
			`{"engagement_id":"eng_ev","event_type":"engagement_started","timestamp":"2026-08-12T10:00:00Z"}` + "\n" +
			`{"engagement_id":"eng_ev","event_type":"engagement_captured","timestamp":"2026-08-12T10:05:00Z"}` + "\n" +
			`{"engagement_id":"eng_other","event_type":"engagement_started","timestamp":"2026-08-12T10:06:00Z"}` + "\n"
		if err := os.WriteFile(filepath.Join(logDir, pevent.StreamFile), []byte(lines), 0o644); err != nil {
			t.Fatal(err)
		}

		report, err := Query(Options{RegistryRoot: dir, LogDir: logDir})
		if err != nil {
			t.Fatalf("Query: %v", err)
		}
		if report.EventLogMissing {
			t.Fatal("EventLogMissing = true, want false")
		}
		if report.EventParseErrors != 1 {
			t.Fatalf("EventParseErrors = %d, want 1", report.EventParseErrors)
		}
		if report.Snapshots[0].LastEventType != "engagement_captured" {
			t.Fatalf("LastEventType = %q, want engagement_captured (the later timestamp)", report.Snapshots[0].LastEventType)
		}
	})
}

func TestQueryTieBreaksByAppendOrderNotAlphabet(t *testing.T) {
	const tie = "2026-08-13T06:40:38Z"

	run := func(t *testing.T, lines string) string {
		t.Helper()
		dir := t.TempDir()
		writeRow(t, dir, baseRow("eng_tie", registry.StateInvoking))

		logDir := filepath.Join(dir, "events")
		if err := os.MkdirAll(logDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(logDir, pevent.StreamFile), []byte(lines), 0o644); err != nil {
			t.Fatal(err)
		}

		report, err := Query(Options{RegistryRoot: dir, LogDir: logDir})
		if err != nil {
			t.Fatalf("Query: %v", err)
		}
		if len(report.Snapshots) != 1 {
			t.Fatalf("got %d rows, want 1", len(report.Snapshots))
		}
		return report.Snapshots[0].LastEventType
	}

	t.Run("pre then post, same timestamp: post (later-appended) wins", func(t *testing.T) {
		lines := `{"engagement_id":"eng_tie","event_type":"tool_use_pre","timestamp":"` + tie + `","writer_id":"w1","sequence_number":3}` + "\n" +
			`{"engagement_id":"eng_tie","event_type":"tool_use_post","timestamp":"` + tie + `","writer_id":"w1","sequence_number":4}` + "\n"
		got := run(t, lines)
		if got != "tool_use_post" {
			t.Fatalf("LastEventType = %q, want tool_use_post (the later-appended line on a timestamp tie)", got)
		}
	})

	t.Run("post then pre, same timestamp: pre (later-appended) wins", func(t *testing.T) {
		lines := `{"engagement_id":"eng_tie","event_type":"tool_use_post","timestamp":"` + tie + `","writer_id":"w1","sequence_number":3}` + "\n" +
			`{"engagement_id":"eng_tie","event_type":"tool_use_pre","timestamp":"` + tie + `","writer_id":"w1","sequence_number":4}` + "\n"
		got := run(t, lines)
		if got != "tool_use_pre" {
			t.Fatalf("LastEventType = %q, want tool_use_pre (the later-appended line on a timestamp tie)", got)
		}
	})
}

func TestQueryKeepsErroredRowsInTheDefaultListing(t *testing.T) {
	dir := t.TempDir()
	writeRow(t, dir, baseRow("eng_dead", registry.StateError))
	writeRow(t, dir, baseRow("eng_done", registry.StateIdle))

	report, err := Query(Options{RegistryRoot: dir, LogDir: filepath.Join(dir, "no-events-here")})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(report.Snapshots) != 1 || report.Snapshots[0].EngagementID != "eng_dead" {
		t.Fatalf("default query = %+v, want only eng_dead (idle is history, error is attention)", report.Snapshots)
	}
	if got := report.Snapshots[0].Disposition; got != DispositionNeedsYou {
		t.Errorf("errored row surfaced with disposition %q, want %q — the listing and the read model disagree again", got, DispositionNeedsYou)
	}
}

func requireGitForStatus(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not on PATH")
	}
}

func runGitStatus(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1",
		"HOME="+dir,
		"XDG_CONFIG_HOME="+dir,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestQuery_AnchorsToRepoRootFromNestedSubdir(t *testing.T) {
	requireGitForStatus(t)
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("EvalSymlinks(root): %v", err)
	}
	runGitStatus(t, root, "init")

	registryRoot := filepath.Join(root, "registry")
	writeRow(t, registryRoot, baseRow("eng_anchor_samp0017", registry.StateInvoking))

	sub := filepath.Join(root, "a", "b", "c")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", sub, err)
	}
	t.Chdir(sub)

	w, err := pevent.NewWriter("", "sess-sample0017", "run-sample0017")
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}
	if _, err := w.Append("eng_anchor_samp0017", pevent.EngagementStarted, "agent-1", "role-1", nil); err != nil {
		t.Fatalf("Append: %v", err)
	}

	report, err := Query(Options{RegistryRoot: registryRoot, EngagementID: "eng_anchor_samp0017"})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(report.Snapshots) != 1 {
		t.Fatalf("Query from subdir %s = %+v, want one snapshot for eng_anchor_samp0017", sub, report.Snapshots)
	}
	if got := report.Snapshots[0].LastEventType; got != string(pevent.EngagementStarted) {
		t.Errorf("Query LastEventType = %q, want %q — reader and writer scanned different files", got, pevent.EngagementStarted)
	}
}

func TestQuery_ExplicitLiteralDefaultLogDirIsHonoredCwdRelative(t *testing.T) {
	requireGitForStatus(t)
	root := t.TempDir()
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatalf("EvalSymlinks(root): %v", err)
	}
	runGitStatus(t, root, "init")

	registryRoot := filepath.Join(root, "registry")
	writeRow(t, registryRoot, baseRow("eng_literal_samp0017", registry.StateInvoking))

	sub := filepath.Join(root, "a", "b", "c")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", sub, err)
	}
	t.Chdir(sub)

	w, err := pevent.NewWriter(filepath.Join(sub, pevent.DefaultLogDir), "sess-literal-sample0017", "run-literal-sample0017")
	if err != nil {
		t.Fatalf("NewWriter: %v", err)
	}
	if _, err := w.Append("eng_literal_samp0017", pevent.EngagementStarted, "agent-1", "role-1", nil); err != nil {
		t.Fatalf("Append: %v", err)
	}

	report, err := Query(Options{RegistryRoot: registryRoot, EngagementID: "eng_literal_samp0017", LogDir: pevent.DefaultLogDir})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if len(report.Snapshots) != 1 {
		t.Fatalf("Query = %+v, want one snapshot for eng_literal_samp0017", report.Snapshots)
	}
	if got := report.Snapshots[0].LastEventType; got != string(pevent.EngagementStarted) {
		t.Errorf("Query LastEventType = %q, want %q — an explicit literal LogDir was re-anchored to the repo root instead of honored relative to cwd", got, pevent.EngagementStarted)
	}
}
