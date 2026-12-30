//go:build unix

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

const newerRecord = "a newer peer saved this job (record 3.14.0)"

func saveAsNewerPeer(t *testing.T, registryRoot string) {
	t.Helper()
	ids, err := ackListRegistry(registryRoot)
	if err != nil || len(ids) == 0 {
		t.Fatalf("no jobs to rewrite: %v", err)
	}
	for _, id := range ids {
		path := filepath.Join(registryRoot, id+".json")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var record map[string]any
		if err := json.Unmarshal(data, &record); err != nil {
			t.Fatal(err)
		}
		row := record
		if inner, ok := record["row"].(map[string]any); ok {
			row = inner
		}
		row["engagement_schema_version"] = "3.14.0"
		row["grant"] = map[string]any{"read": "worktree", "write": "none"}
		row["caller_engagement_id"] = "eng_0123456789abcdefghjkmnpqr0"
		row["timing"] = map[string]any{"turn": 1, "started_at": "2026-12-27T00:00:00.000Z"}
		if data, err = json.MarshalIndent(record, "", "  "); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func savedRows(t *testing.T, registryRoot string) map[string]string {
	t.Helper()
	ids, err := ackListRegistry(registryRoot)
	if err != nil {
		t.Fatal(err)
	}
	rows := map[string]string{}
	for _, id := range ids {
		data, err := os.ReadFile(filepath.Join(registryRoot, id+".json"))
		if err != nil {
			t.Fatal(err)
		}
		rows[id] = string(data)
	}
	return rows
}

func TestNewerRecordsAreReadableButNotChanged(t *testing.T) {
	fx := newCloseoutE2EFixture(t, buildFixturePeer(t), true)
	r := &commandRun{fx}
	r.initializeModern(t)
	plan := r.startHire(t, true)
	r.waitForHire(t, plan, true)

	answer := func(result map[string]any) string {
		return closeoutString(closeoutStructured(t, result), "response_text")
	}
	one := closeoutStructured(t, r.modernTool(t, "peer_ask", map[string]any{"seat": "codex", "request": "one", "wait_seconds": 60}, nil))
	ask := closeoutString(one, "engagement_id")
	many := closeoutStructured(t, r.modernTool(t, "peer_ask", map[string]any{"voices": []any{map[string]any{"seat": "codex", "persona": "Architect"}, map[string]any{"seat": "codex", "persona": "Reviewer"}}, "request": "two", "wait_seconds": 60}, nil))
	panel := closeoutString(many, "parent_engagement_id")
	hired, _ := r.runWithDiagnostics(t, 0, "hire", "codex", "commit a fixture file")
	_, header, _ := strings.Cut(hired, "--- ")
	solo, _, _ := strings.Cut(header, " ---")
	if !strings.HasPrefix(solo, "eng_") || ask == "" || panel == "" {
		t.Fatalf("fixture jobs did not start: %q %v %v", hired, one, many)
	}

	reads := [][]string{
		{"result", ask}, {"result", panel}, {"result", plan}, {"result", solo},
		{"result", ask, "--json"}, {"result", panel, "--json"}, {"result", plan, "--json"}, {"result", solo, "--json"},
		{"receipt", ask}, {"hire", "harvest", plan, "--json"}, {"hire", "harvest", solo, "--json"},
	}
	show := func(args []string) any {
		out, _ := r.runWithDiagnostics(t, 0, args...)
		var value any
		if json.Unmarshal([]byte(out), &value) != nil {
			return out
		}
		return withoutNextSteps(value)
	}
	before := make([]any, len(reads))
	for i, args := range reads {
		before[i] = show(args)
	}

	saveAsNewerPeer(t, r.registryRoot)
	rows, effects := savedRows(t, r.registryRoot), r.effectSnapshot(t)
	for i, args := range reads {
		if got := show(args); !reflect.DeepEqual(got, before[i]) {
			t.Errorf("peer %v changed for a newer record:\nbefore %v\nafter  %v", args, before[i], got)
		}
	}
	r.runWithDiagnostics(t, 0, "wait", panel)
	status, diag := r.runWithDiagnostics(t, 0, "status", "--all", "--json")
	for id := range rows {
		if !strings.Contains(status, id) {
			t.Errorf("status hides %s: %s", id, diag)
		}
	}
	if strings.Contains(status+diag, "storage_invalid") {
		t.Errorf("status calls a newer job damaged: %s %s", status, diag)
	}
	if offer, _ := r.runWithDiagnostics(t, 0, "result", ask, "--json"); strings.Contains(offer, "nudge") {
		t.Errorf("offers a reply that would be refused: %s", offer)
	}
	if got := answer(r.modernTool(t, "peer_result", map[string]any{"id": ask}, nil)); got != "fixture hired voice response" {
		t.Errorf("MCP answer = %q", got)
	}

	for _, args := range [][]string{
		{"ack", ask}, {"ack", panel}, {"ack", ask, "--undo"}, {"nudge", ask, "again"}, {"nudge", solo, "again"},
		{"promote", ask}, {"ask", "kill", ask}, {"ask", "kill", panel}, {"result", ask, "--ack"},
		{"hire", "kill", plan}, {"hire", "kill", solo, "--remove-worktrees"}, {"hire", "finish", plan},
		{"hire", "redispatch", plan}, {"hire", "land", solo, "--preview"},
	} {
		_, diag := r.runWithDiagnostics(t, exitTransactionError, args...)
		if !strings.Contains(diag, newerRecord) || !strings.Contains(diag, "update peer") {
			t.Errorf("peer %v did not explain the refusal: %s", args, diag)
		}
	}
	if _, diag := r.runWithDiagnostics(t, 0, "ack", "--all"); !strings.Contains(diag, "saved by a newer peer, skipped") {
		t.Errorf("ack --all: %s", diag)
	}
	r.runWithDiagnostics(t, 0, "reap")
	steer := r.modernTool(t, "peer_steer", map[string]any{"id": ask, "message": "again"}, nil)
	if text := closeoutString(closeoutMapSlice(t, steer, "content")[0], "text"); steer["isError"] != true || !strings.Contains(text, "newer peer") {
		t.Errorf("peer_steer: %v", steer)
	}
	land := r.modernTool(t, "peer_hire_land", map[string]any{"plan_id": plan}, nil)
	if text := closeoutString(closeoutMapSlice(t, land, "content")[0], "text"); land["isError"] != true || !strings.Contains(text, "newer peer") {
		t.Errorf("peer_hire_land: %v", land)
	}
	if got := savedRows(t, r.registryRoot); !reflect.DeepEqual(got, rows) {
		t.Error("a refused command changed a newer record")
	}
	if got := r.effectSnapshot(t); !reflect.DeepEqual(got, effects) {
		t.Errorf("a refused command changed the project:\nbefore %+v\nafter  %+v", effects, got)
	}

	fresh := r.modernTool(t, "peer_ask", map[string]any{"voices": []any{map[string]any{"seat": "codex", "persona": "Architect"}, map[string]any{"seat": "codex", "persona": "Reviewer"}}, "request": "after", "wait_seconds": 60}, nil)
	if fresh["isError"] == true {
		t.Fatalf("newer records block new work: %v", fresh)
	}
	id := closeoutString(closeoutStructured(t, fresh), "parent_engagement_id")
	if row, err := registry.Load(r.registryRoot, id); err != nil || row.EngagementSchemaVersion != registry.SchemaVersion {
		t.Fatalf("new panel: %v %v", row, err)
	}
}

func withoutNextSteps(value any) any {
	switch v := value.(type) {
	case map[string]any:
		delete(v, "next_steps")
		for _, child := range v {
			withoutNextSteps(child)
		}
	case []any:
		for _, child := range v {
			withoutNextSteps(child)
		}
	}
	return value
}
