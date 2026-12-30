//go:build unix

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

const savedHireReport = "I checked the example. The middle values are 2 and 4."
const unsavedFiles = "Hire failed. The files weren't saved."
const fixtureChange = "Median of 2 and 4 is 3.\n"

type commandRun struct{ *closeoutE2EFixture }

func (r *commandRun) runWithDiagnostics(t *testing.T, code int, args ...string) (string, string) {
	t.Helper()
	cmd := exec.Command(r.binary, args...)
	cmd.Dir, cmd.Env = r.repo, r.env
	var diag bytes.Buffer
	cmd.Stderr = &diag
	out, err := cmd.Output()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != code {
		t.Fatalf("peer %s: want exit %d, got %v\n%s\n%.2300s", args[0], code, err, diag.String(), out)
	}
	return string(out), diag.String()
}

func TestFailedHireReportAgainstRealCLI(t *testing.T) {
	fx := newCommandFixture(t, buildFixturePeer(t), &nativeSeatConfig{
		ArtifactText: savedHireReport, ResponseText: savedHireReport,
		WorktreeFile: "median.md", WorktreeText: fixtureChange, CaptureLock: true,
	})
	fx.env = append(fx.env, "PEER_HIRE_NO_BEAD=1")
	r := &commandRun{fx}
	r.client = newCloseoutMCPClient(t, r.binary, r.repo, r.env)
	r.initializeModern(t)
	body, diag := r.runWithDiagnostics(t, exitProviderFailed, "hire", "codex", "Check the median.")
	fields := strings.Fields(body)
	if len(fields) < 4 || fields[0] != "---" || fields[2] != "(uncaptured)" || !strings.Contains(body, savedHireReport) || !strings.Contains(diag, "code=worktree_capture_failed") {
		t.Fatalf("expected a failed capture with a saved report: %q %s", body, diag)
	}
	id := fields[1]
	if !strings.Contains(diag, unsavedFiles) || strings.Contains(diag, "peer hire land") {
		t.Errorf("unclear capture failure: %s", diag)
	}
	row, err := registry.Load(r.registryRoot, id)
	if err != nil || row.State != registry.StateError || row.Workdir == nil {
		t.Fatalf("lost failed hire: %v %v", row, err)
	}
	if data, err := os.ReadFile(filepath.Join(*row.Workdir, "median.md")); err != nil || string(data) != fixtureChange {
		t.Fatalf("worktree unavailable: %v %q", err, data)
	}
	status, _ := r.runWithDiagnostics(t, 0, "status", id)
	if !strings.Contains(status, "failed") || !strings.Contains(status, "files weren't saved") || strings.Contains(status, "peer hire land") {
		t.Errorf("status: %s", status)
	}
	for _, extra := range [][]string{nil, {"--raw"}, {"--json"}, {"--json", "--max-bytes", "20"}, {"--json", "--metadata-only"}} {
		args := append([]string{"result", id}, extra...)
		answer, notes := r.runWithDiagnostics(t, exitProviderFailed, args...)
		if !strings.Contains(notes, unsavedFiles) {
			t.Errorf("no failure notice for %v: %s", extra, notes)
		}
		if !slices.Contains(extra, "--json") {
			if strings.TrimSpace(answer) != savedHireReport {
				t.Errorf("wrong report for %v: %q", extra, answer)
			}
			continue
		}
		var result resultJSONOutput
		if err := json.Unmarshal([]byte(answer), &result); err != nil || result.Status != "error" || result.Error == nil || result.Error.Code != "worktree_capture_failed" || !slices.Contains(result.Warnings, unsavedFiles) || len(result.NextSteps) > 0 {
			t.Fatalf("bad failure record %v: %v %s", extra, err, answer)
		}
		if slices.Contains(extra, "--metadata-only") {
			if result.ResponseText != nil || result.DigestVerified != nil {
				t.Fatal("metadata opened the answer")
			}
		} else if result.ResponseText == nil || !strings.HasPrefix(savedHireReport, *result.ResponseText) || *result.ResponseText == "" || result.DigestVerified == nil || !*result.DigestVerified {
			t.Fatalf("unverified or missing answer: %s", answer)
		}
	}
	args := map[string]any{"id": id, "max_bytes": 20}
	var joined string
	for i := 0; i < 5; i++ {
		call := r.modernTool(t, "peer_result", args, nil)
		text := closeoutString(closeoutMapSlice(t, call, "content")[0], "text")
		page := closeoutStructured(t, call)
		part := closeoutString(page, "response_text")
		if call["isError"] != true || page["status"] != "error" || page["digest_verified"] != true || part == "" || !strings.HasPrefix(text, unsavedFiles) || !strings.Contains(text, "Untrusted provider output") || !strings.Contains(text, part) {
			t.Fatalf("page %d: %v", i, call)
		}
		resource := closeoutResponseResult(t, r.client.request(t, "resources/read", map[string]any{"uri": page["retrieval_uri"]}))
		var replay map[string]any
		raw := closeoutString(closeoutMapSlice(t, resource, "contents")[0], "text")
		if err := json.Unmarshal([]byte(raw), &replay); err != nil || !reflect.DeepEqual(replay, page) {
			t.Fatalf("link to failed hire didn't reproduce the page: %v %s", err, raw)
		}
		joined += part
		if page["next"] == nil {
			break
		}
		args = closeoutMap(t, page, "next")
		delete(args, "uri")
	}
	if joined != savedHireReport {
		t.Fatalf("MCP skipped or repeated text: %q", joined)
	}
	meta := r.modernTool(t, "peer_result", map[string]any{"id": id, "metadata_only": true}, nil)
	note := closeoutString(closeoutMapSlice(t, meta, "content")[0], "text")
	if meta["isError"] != true || !strings.HasPrefix(note, unsavedFiles) || !strings.Contains(note, "peer_result") || closeoutStructured(t, meta)["response_text"] != nil {
		t.Fatalf("misleading metadata: %v", meta)
	}
	if harvestedAt(t, r.registryRoot, id) != "" {
		t.Fatal("read marked the failed hire seen")
	}
	env, err := envelope.ReadTurn(filepath.Join(filepath.Dir(r.registryRoot), "envelopes"), id, 1)
	if err != nil || env.Response == nil {
		t.Fatalf("saved envelope unavailable: %v", err)
	}
	path := filepath.Join(filepath.Dir(r.registryRoot), "blobs", "sha256", env.Response.SHA256+".raw")
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("tampered report"), 0600); err != nil {
		t.Fatal(err)
	}
	corrupt, diag := r.runWithDiagnostics(t, exitTransactionError, "result", id, "--raw", "--ack")
	if corrupt != "" || !strings.Contains(diag, "integrity") || harvestedAt(t, r.registryRoot, id) != "" {
		t.Fatalf("corrupt report read or acknowledged: %s %s", corrupt, diag)
	}
	rejected := r.modernTool(t, "peer_result", map[string]any{"id": id}, nil)
	if rejected["isError"] != true || strings.Contains(fmt.Sprint(rejected), "tampered report") || rejected["structuredContent"] != nil {
		t.Fatalf("corrupt answer exposed: %v", rejected)
	}
}
