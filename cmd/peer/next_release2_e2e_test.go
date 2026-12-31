//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

func TestAckReviewedTurnAgainstRealCLI(t *testing.T) {
	r := &releaseRun{closeoutE2EFixture: newCloseoutE2EFixture(t, buildFixturePeer(t), false)}
	r.initializeModern(t)
	if help := r.run(t, 0, "help", "mcp-serve", "--long"); !strings.Contains(help, "peer_ack") {
		t.Error("MCP help omits project selection for peer_ack")
	}
	reviewedTurnDemo(t, r, io.Discard)
}

func reviewedTurnDemo(t *testing.T, r *releaseRun, out io.Writer) {
	t.Helper()
	const id = "eng_01hzy8v2q3r4s5t6v7w8x9y0za"
	root, _, _ := resultFixtureAtRoot(t, filepath.Dir(r.registryRoot), id, registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "Meet on Tuesday."},
		fixtureTurn{turn: 2, status: envelope.StatusSuccess, body: "Correction: meet on Thursday."})
	reviewed := r.tool(t, false, "peer_result", map[string]any{"id": id, "turn": 1})
	if reviewed["response_text"] != "Meet on Tuesday." {
		t.Fatalf("wrong reviewed answer: %v", reviewed)
	}
	steps := closeoutMapSlice(t, reviewed, "next_steps")
	if len(steps) != 3 || steps[2]["cli"] != "peer ack "+id+" --turn=1" {
		t.Fatalf("ack not tied to review: %v", steps)
	}
	action := closeoutMap(t, steps[2], "mcp")
	if action["tool"] != "peer_ack" {
		t.Fatalf("wrong action: %v", action)
	}
	_, diagnostic := r.runWithDiagnostics(t, exitTransactionError, strings.Fields(closeoutString(steps[2], "cli"))[1:]...)
	if !strings.Contains(diagnostic, "job changed") {
		t.Fatalf("CLI gave no explanation for stale review: %s", diagnostic)
	}
	stale := r.modernTool(t, "peer_ack", closeoutMap(t, action, "arguments"), nil)
	content := closeoutMapSlice(t, stale, "content")
	if stale["isError"] != true || len(content) == 0 || !strings.Contains(closeoutString(content[0], "text"), "job changed") || harvestedAt(t, root, id) != "" {
		t.Fatalf("stale review acknowledged: %v", stale)
	}
	fmt.Fprintf(out, "Turn 1: %s\n$ peer ack %s --turn=1\n%s", reviewed["response_text"], id, diagnostic)
	current := r.tool(t, false, "peer_result", map[string]any{"id": id})
	if current["response_text"] != "Correction: meet on Thursday." {
		t.Fatalf("missing newer turn: %v", current)
	}
	for _, first := range []bool{true, false} {
		ack := r.tool(t, false, "peer_ack", map[string]any{"id": id, "turn": current["turn"]})
		if ack["changed"] != first || ack["acknowledged"] != true || ack["turn"] != float64(2) || harvestedAt(t, root, id) == "" {
			t.Fatalf("current turn receipt: %v", ack)
		}
	}
	fmt.Fprintln(out, "Turn 2:", current["response_text"], "Marked as seen after review.")
}

func TestPanelNavigationAgainstRealCLI(t *testing.T) {
	r := newReleaseRun(t, buildFixturePeer(t))
	r.startServer(t, role.UnstatedLimits())
	panelNavigationDemo(t, r, io.Discard)
}

func panelNavigationDemo(t *testing.T, r *releaseRun, out io.Writer) {
	t.Helper()
	view := r.panel(t)
	parent := closeoutString(view, "engagement_id")
	detail := r.run(t, 0, "status", parent)
	for _, args := range [][]string{{"status", parent}, {"status", parent, "--verbose"}, {"status", "--all"}, {"status", "--all", "--verbose"}, {"wait", parent, "--timeout", "5s"}} {
		text := r.run(t, 0, args...)
		if strings.Contains(text, "orchestrator") || !strings.Contains(text, "panel") {
			t.Errorf("panel label in %v: %s", args, text)
		}
	}
	fmt.Fprintf(out, "$ peer status %s\n%s", parent, detail)
	parentReport := r.tool(t, false, "peer_status", map[string]any{"id": parent})
	row := closeoutMapSlice(t, parentReport, "rows")[0]
	if row["seat"] != "orchestrator" || row["panel"] == nil {
		t.Fatalf("lost v1 identity: %v", row)
	}
	for _, member := range closeoutMapSlice(t, view, "slots") {
		id := closeoutString(member, "engagement_id")
		for _, args := range [][]string{{"status", id}, {"status", id, "--verbose"}, {"wait", id, "--timeout", "5s"}} {
			if got := r.run(t, 0, args...); !strings.Contains(got, "peer status "+parent) {
				t.Errorf("missing parent in %v: %s", args, got)
			}
		}
		status := r.tool(t, false, "peer_status", map[string]any{"id": id})
		a := closeoutMap(t, closeoutMapSlice(t, status, "rows")[0], "admission")
		if a["role"] != "child" || a["plan_id"] != parent {
			t.Fatalf("voice has no original parent %v", a)
		}
		voice := r.tool(t, false, "peer_result", map[string]any{"id": id})
		steps := closeoutMapSlice(t, voice, "next_steps")
		back := steps[len(steps)-1]
		if back["cli"] != "peer status "+parent {
			t.Errorf("no way back from voice %s: %v", id, steps)
			continue
		}
		call := closeoutMap(t, back, "mcp")
		if call["tool"] != "peer_status" {
			t.Fatalf("wrong parent action: %v", call)
		}
		whole := r.tool(t, false, "peer_status", closeoutMap(t, call, "arguments"))
		if closeoutMapSlice(t, whole, "rows")[0]["engagement_id"] != parent {
			t.Fatal("link opened another panel")
		}
		fmt.Fprintf(out, "%s → %s\n", shortID(id), back["cli"])
	}
}

const savedHireReport = "I checked the example. The middle values are 2 and 4."
const unsavedFiles = "Hire failed. The files weren't saved."

func failedHireRun(t *testing.T, binary string) *releaseRun {
	t.Helper()
	fx := newCommandFixture(t, binary, &nativeSeatConfig{
		ArtifactText: savedHireReport, ResponseText: savedHireReport,
		WorktreeFile: "median.md", WorktreeText: fixtureChange, CaptureLock: true,
	})
	fx.env = append(fx.env, "PEER_HIRE_NO_BEAD=1")
	return &releaseRun{closeoutE2EFixture: fx}
}

func TestFailedHireReportAgainstRealCLI(t *testing.T) {
	r := failedHireRun(t, buildFixturePeer(t))
	r.client = newCloseoutMCPClient(t, r.binary, r.repo, r.env)
	r.initializeModern(t)
	failedHireDemo(t, r, io.Discard)
}

func failedHireDemo(t *testing.T, r *releaseRun, out io.Writer) {
	t.Helper()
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
	status := r.run(t, 0, "status", id)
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
			if len(extra) == 0 {
				fmt.Fprintf(out, "$ peer result %s   (exit %d)\n%s%s\n", id, exitProviderFailed, notes, strings.TrimSpace(answer))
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
		if page["next_call"] == nil {
			break
		}
		args = closeoutMap(t, closeoutMap(t, page, "next_call"), "arguments")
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

func TestStatusOrderAgainstRealCLI(t *testing.T) {
	r := &releaseRun{closeoutE2EFixture: newCommandFixture(t, buildFixturePeer(t), nil)}
	statusOrderDemo(t, r, io.Discard)
}

func statusOrderDemo(t *testing.T, r *releaseRun, out io.Writer) {
	t.Helper()
	const prefix = "eng_01hzy8v2q3r4s5t6v7w8"
	now := time.Now().UTC()
	for _, job := range []struct {
		suffix string
		state  registry.State
		hours  int
		seen   bool
	}{
		{"aa1111", registry.StateIdle, 18, false},
		{"bb2222", registry.StateIdle, 38, true},
		{"cc3333", registry.StateIdle, 27, true},
		{"dd4444", registry.StateIdle, 1, false},
		{"ee5555", registry.StateError, 23, false},
		{"ff6666", registry.StateError, 26, true},
	} {
		row := statusTestRow(prefix+job.suffix, job.state)
		row.Turns = 2
		row.CreatedAt = now.Add(-time.Duration(100-job.hours) * time.Hour).Format(time.RFC3339)
		end := now.Add(-time.Duration(job.hours) * time.Hour).Format(time.RFC3339)
		row.LastTurnAt = &end
		if job.seen {
			ack := now.Format(time.RFC3339)
			row.HarvestedAt = &ack
		}
		if err := registry.Create(r.registryRoot, row); err != nil {
			t.Fatal(err)
		}
	}
	check := func(text string, keys ...string) {
		t.Helper()
		at := -1
		for _, key := range keys {
			i := strings.Index(text, key)
			if i <= at {
				t.Errorf("want %s in order:\n%s", keys, text)
				return
			}
			at = i
		}
	}
	all := r.run(t, 0, "status", "--all")
	check(all, "NEEDS YOU", "ee5555", "dd4444", "aa1111", "FINISHED", "ff6666", "cc3333", "bb2222")
	check(r.run(t, 0, "status"), "ee5555", "dd4444", "aa1111")
	check(r.run(t, 0, "status", "--all", "--verbose"), "ee5555", "dd4444", "aa1111", "ff6666", "cc3333", "bb2222")
	machine := r.run(t, 0, "status", "--all", "--json")
	check(machine, "aa1111", "bb2222", "cc3333", "dd4444", "ee5555", "ff6666")
	if strings.Contains(machine, "last_turn_at") || strings.Contains(machine, "finished_at") {
		t.Errorf("a display key reached JSON: %s", machine)
	}
	fmt.Fprintf(out, "$ peer status --all\n%s", all)
}

func TestNextRelease2Demo(t *testing.T) {
	binary := buildFixturePeer(t)
	start := func(r *releaseRun) {
		limits := role.UnstatedLimits()
		limits["write"] = "scratch"
		check := func(name string, result map[string]any) {
			if result["isError"] != true && len(closeoutStructured(t, result)) == 0 {
				t.Fatalf("%s returned no data", name)
			}
		}
		r.client = launchFixtureMCP(t, r.binary, r.repo, r.env, check, "--limits", limitsFile(t, limits))
		r.initializeModern(t)
	}
	r := newReleaseRun(t, binary)
	start(r)
	fmt.Println("\n1  Try to mark an older answer seen. Review the correction.")
	reviewedTurnDemo(t, r, os.Stdout)

	fmt.Println("\n2  From either voice, go back to the whole panel.")
	list := closeoutResponseResult(t, r.client.request(t, "tools/list", map[string]any{}))
	titles := 0
	for _, tool := range closeoutMapSlice(t, list, "tools") {
		if tool["name"] == "peer_ask" || tool["name"] == "peer_result" {
			title := closeoutString(tool, "title")
			if !strings.Contains(title, "panel") {
				t.Fatalf("panel missing from %v", tool)
			}
			fmt.Println("Chat ·", title)
			titles++
		}
	}
	if titles != 2 {
		t.Fatalf("found %d panel titles", titles)
	}
	panelNavigationDemo(t, r, os.Stdout)

	fmt.Println("\n3  Read the report from a hire that couldn't save its files.")
	hire := failedHireRun(t, binary)
	start(hire)
	failedHireDemo(t, hire, os.Stdout)

	fmt.Println("\n4  Find the unseen failure, then compare the ages of finished jobs.")
	statusOrderDemo(t, &releaseRun{closeoutE2EFixture: newCommandFixture(t, binary, nil)}, os.Stdout)
}

func TestAckSecondWriterAgainstRealCLI(t *testing.T) {
	binary := buildFixturePeer(t)
	for _, mode := range []string{"cli", "cli-explicit", "mcp"} {
		t.Run(mode, func(t *testing.T) {
			const id = "eng_01hzy8v2q3r4s5t6v7w8x9y0zc"
			fx := newCommandFixture(t, binary, nil)
			if mode == "mcp" {
				fx.client = newCloseoutMCPClient(t, binary, fx.repo, fx.env)
				fx.initializeModern(t)
			}
			root, _, _ := resultFixtureAtRoot(t, filepath.Dir(fx.registryRoot), id, registry.StateIdle,
				fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "reviewed"},
				fixtureTurn{turn: 2, status: envelope.StatusSuccess, body: "correction"})
			setTurns := func(n int) {
				if _, err := registry.Update(root, id, func(row *registry.Row) error { row.Turns = n; return nil }); err != nil {
					t.Fatal(err)
				}
			}
			setTurns(1)
			newest := 2
			if mode == "cli" {
				newest = 3
			}
			path := filepath.Join(root, id+".json")
			first, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(path, path+".saved"); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Mkfifo(path, 0600); err != nil {
				t.Fatal(err)
			}

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			var request any
			var cmd *exec.Cmd
			var stdout, stderr bytes.Buffer
			if mode == "mcp" {
				args := map[string]any{"id": id, "turn": 1}
				request = fx.client.writeRequest(t, "tools/call", closeoutModernCallParams("peer_ack", args, nil))
			} else {
				args := []string{"ack", id}
				if mode == "cli-explicit" {
					args = append(args, "--turn=1")
				}
				cmd = exec.CommandContext(ctx, binary, args...)
				cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = fx.repo, fx.env, &stdout, &stderr
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				defer func() {
					if cmd.ProcessState == nil {
						cancel()
						_ = cmd.Wait()
					}
				}()
			}
			for {
				stream, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0)
				if errors.Is(err, syscall.ENXIO) && ctx.Err() == nil {
					time.Sleep(5 * time.Millisecond)
					continue
				}
				if err != nil {
					t.Fatalf("wait for ack to start reading: %v", err)
				}
				defer stream.Close()
				if err := os.Rename(path+".saved", path); err != nil {
					t.Fatal(err)
				}
				setTurns(newest)
				if _, err := stream.Write(first); err != nil {
					t.Fatal(err)
				}
				if err := stream.Close(); err != nil {
					t.Fatal(err)
				}
				break
			}
			if mode == "mcp" {
				result := closeoutResponseResult(t, fx.client.await(t, request))
				if result["isError"] != true || result["structuredContent"] != nil {
					t.Fatalf("MCP accepted stale review: %v", result)
				}
				stderr.WriteString(closeoutString(closeoutMapSlice(t, result, "content")[0], "text"))
			} else if err := cmd.Wait(); err == nil || cmd.ProcessState.ExitCode() != exitTransactionError || stdout.Len() != 0 {
				t.Fatalf("ack accepted stale review: %v %s %s", err, &stdout, &stderr)
			}
			if mode == "mcp" {
				got := closeoutStructured(t, fx.modernTool(t, "peer_result", map[string]any{"id": id}, nil))
				if got["turn"] != float64(2) || got["response_text"] != "correction" || got["harvested_at"] != nil {
					t.Fatalf("fresh turn not visible after stale ack: %v", got)
				}
			}
			row, err := registry.Load(root, id)
			if err != nil || row.Turns != newest || row.HarvestedAt != nil || !strings.Contains(stderr.String(), "job changed") {
				t.Fatalf("new turn not protected: %v %v %s", row, err, &stderr)
			}
		})
	}
}
