package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func statusRun(t *testing.T, args ...string) (int, string) {
	t.Helper()
	dir := t.TempDir()
	o, e := withFakeStdio(t, dir, "")
	code := runStatus(args, o, e)
	o.Close()
	e.Close()
	return code, readFile(t, filepath.Join(dir, "stdout"))
}

func TestStatusLimitWindowsAndCursorContinues(t *testing.T) {
	t.Setenv("PEERROBOTS_DIR", "")
	root := t.TempDir()
	registryRoot := filepath.Join(root, "registry")
	for _, id := range []string{"eng_page_a", "eng_page_b", "eng_page_c"} {
		if err := registry.Create(registryRoot, statusTestRow(id, registry.StateIdle)); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEER_ENVELOPE_ROOT", filepath.Join(root, "envelopes"))
	t.Setenv("PEER_LOG_DIR", filepath.Join(root, "events"))
	os.MkdirAll(filepath.Join(root, "events"), 0o755)

	type page struct {
		Rows []struct {
			EngagementID string `json:"engagement_id"`
		} `json:"rows"`
		TotalRows  *int   `json:"total_rows"`
		NextCursor string `json:"next_cursor"`
	}
	read := func(args ...string) page {
		t.Helper()
		code, out := statusRun(t, args...)
		if code != exitOK {
			t.Fatalf("%v exit %d: %s", args, code, out)
		}
		var p page
		if err := json.Unmarshal([]byte(out), &p); err != nil {
			t.Fatalf("not JSON: %v %s", err, out)
		}
		return p
	}
	first := read("--all", "--json", "--limit", "2")
	if first.TotalRows == nil || *first.TotalRows != 3 || len(first.Rows) != 2 || first.NextCursor == "" {
		t.Fatalf("first window = %+v", first)
	}
	second := read("--all", "--json", "--limit", "2", "--cursor", first.NextCursor)
	if len(second.Rows) != 1 || second.Rows[0].EngagementID != "eng_page_c" || second.NextCursor != "" {
		t.Fatalf("second window = %+v", second)
	}
	if code, _ := statusRun(t, "--all", "--limit", "2"); code != exitUsage {
		t.Fatalf("--limit without --json exit = %d", code)
	}
	if code, _ := statusRun(t, "--all", "--json", "--limit", "2", "--cursor", "bogus"); code != exitUsage {
		t.Fatalf("bogus cursor exit = %d", code)
	}
}
