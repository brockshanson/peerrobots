//go:build linux

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/testutil/fakeseat/script"
	"github.com/peerrobots/peerrobots/internal/testutil/jsoncheck"
)

type promiseRun struct {
	t       *testing.T
	w       *matrixWorld
	r       *rand.Rand
	schemas jsoncheck.Schemas
	trace   []string
	tools   map[string]any
	call    func(method string, params any) map[string]any
	stop    func()
	next    int
	killed  bool
}

func (p *promiseRun) broken(format string, args ...any) {
	p.t.Helper()
	p.t.Errorf("%s\nsteps:\n  %s", fmt.Sprintf(format, args...), strings.Join(p.trace, "\n  "))
}

func brief(s string) string {
	if len(s) > 1500 {
		return s[:1000] + " ... " + s[len(s)-400:]
	}
	return s
}

func short(s string) string {
	if len(s) > 120 {
		return fmt.Sprintf("%s ... (%d bytes)", s[:80], len(s))
	}
	return s
}

func (p *promiseRun) run(schema string, args ...string) (string, string, int) {
	p.t.Helper()
	began := time.Now()
	out, diag, err := p.w.try(args...)
	code := 0
	if err != nil {
		code = -1
		if exit, ok := err.(*exec.ExitError); ok {
			code = exit.ExitCode()
		}
	}
	p.trace = append(p.trace, fmt.Sprintf("peer %q exits %d after %.1f s", args, code, time.Since(began).Seconds()))
	switch code {
	case 0, 2, 3, 4, 5, 6, 7, 8:
	default:
		p.broken("exit code %d is not in peer help exit-codes: %s", code, brief(out+diag))
	}
	if strings.Contains(diag, "panic:") || strings.Contains(diag, "goroutine ") {
		p.broken("a crash: %s", brief(diag))
	}
	if slices.Contains(args, "--json") {
		doc, err := jsoncheck.Decode([]byte(out))
		failure, _ := doc.(map[string]any)
		if code != 0 && failure["kind"] == "cli_error" {
			schema = "peer-ask-output.v1.json"
		}
		if err == nil && schema != "" {
			err = p.schemas.Check(schema, []byte(out))
		}
		if err != nil {
			p.broken("%s breaks %s: %v\n%s\n%s", args[0], schema, err, brief(out), brief(diag))
		}
	}
	return out, diag, code
}

func (p *promiseRun) start(kill time.Duration, args ...string) {
	cmd := exec.Command(filepath.Join(filepath.Dir(p.w.root), "bin", "peer"), args...)
	cmd.Dir, cmd.Env = p.w.project, p.w.env(p.w.path)
	if err := cmd.Start(); err != nil {
		p.t.Fatal(err)
	}
	time.Sleep(kill)
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	p.trace = append(p.trace, fmt.Sprintf("peer %q, killed after %v", args, kill))
	p.killed = true
}

func (p *promiseRun) serve() {
	cmd := exec.Command(filepath.Join(filepath.Dir(p.w.root), "bin", "peer"), "mcp-serve")
	cmd.Dir, cmd.Env = p.w.project, p.w.env(p.w.path)
	in, err := cmd.StdinPipe()
	if err != nil {
		p.t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		p.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		p.t.Fatal(err)
	}
	p.t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	stop := time.AfterFunc(90*time.Second, func() { _ = cmd.Process.Kill() })
	p.t.Cleanup(func() { stop.Stop() })
	lines := bufio.NewReader(out)
	p.stop = func() {
		_ = in.Close()
		if err := cmd.Wait(); err != nil {
			p.broken("mcp-serve ended with %v", err)
		}
	}
	p.call = func(method string, params any) map[string]any {
		p.next++
		raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": p.next, "method": method, "params": params})
		_, _ = in.Write(append(raw, '\n'))
		for {
			line, err := lines.ReadBytes('\n')
			if err != nil {
				p.t.Fatalf("no reply to %s: %v\nsteps:\n  %s", raw, err, strings.Join(p.trace, "\n  "))
			}
			doc, err := jsoncheck.Decode(line)
			reply, _ := doc.(map[string]any)
			if err != nil || reply == nil {
				p.broken("mcp-serve printed %q", brief(string(line)))
			} else if fmt.Sprint(reply["id"]) == strconv.Itoa(p.next) {
				return reply
			}
		}
	}
	p.call("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}, "clientInfo": map[string]any{"name": "t", "version": "1"}})
	p.tools = map[string]any{}
	listed, _ := p.call("tools/list", map[string]any{})["result"].(map[string]any)
	all, _ := listed["tools"].([]any)
	for _, one := range all {
		tool := one.(map[string]any)
		p.tools[tool["name"].(string)] = tool["outputSchema"]
	}
}

func (p *promiseRun) tool(name string, args map[string]any) map[string]any {
	p.t.Helper()
	if p.call == nil {
		p.serve()
	}
	began := time.Now()
	reply := p.call("tools/call", map[string]any{"name": name, "arguments": args})
	result, _ := reply["result"].(map[string]any)
	p.trace = append(p.trace, fmt.Sprintf("MCP %s %v, error %v, after %.1f s", name, args, result["isError"], time.Since(began).Seconds()))
	content, some := result["structuredContent"]
	raw, _ := json.Marshal(reply)
	if p.tools[name] == nil || result == nil || !some && result["isError"] != true {
		p.broken("%s gave no usable reply: %s", name, brief(string(raw)))
	} else if some {
		if err := jsoncheck.CheckTool(p.tools[name], content); err != nil {
			p.broken("the reply of %s (error %v) breaks the format that peer lists: %v\n%s", name, result["isError"], err, brief(string(raw)))
		}
	}
	doc, _ := content.(map[string]any)
	return doc
}

type promiseRow struct {
	ID    string `json:"engagement_id"`
	State string `json:"state"`
	Seat  string `json:"seat"`
}

func (p *promiseRun) rows() []promiseRow {
	out, _, _ := p.run("peer-status.v1.json", "status", "--all", "--json")
	var report struct{ Rows []promiseRow }
	if err := json.Unmarshal([]byte(out), &report); err != nil {
		p.broken("status: %v", err)
	}
	return report.Rows
}

var livingStates = regexp.MustCompile(`^(minting|invoking)$`)

func (p *promiseRun) settle() []promiseRow {
	began := time.Now()
	for end := began.Add(20 * time.Second); ; time.Sleep(200 * time.Millisecond) {
		rows, living := p.rows(), ""
		for _, row := range rows {
			if livingStates.MatchString(row.State) {
				living = row.ID + " is " + row.State
			}
		}
		if living == "" || p.killed && time.Since(began) > 2*time.Second {
			p.trace = append(p.trace, fmt.Sprintf("settled after %.1f s", time.Since(began).Seconds()))
			return rows
		}
		p.trace = p.trace[:len(p.trace)-1]
		if time.Now().After(end) {
			p.trace = append(p.trace, "waited 20 s: "+living)
			return rows
		}
	}
}

var printedCommand = regexp.MustCompile("peer (?:nudge|result|ack|wait|status|events|receipt|hire land|hire harvest|ask kill|hire kill) [^\n`]*")

func (p *promiseRun) advice(text string) {
	for _, line := range printedCommand.FindAllString(text, -1) {
		if strings.ContainsAny(line, "<>") && !strings.Contains(line, "'<message>'") || !matrixID.MatchString(line) && !strings.Contains(line, "dlg_") {
			continue
		}
		line = strings.TrimRight(strings.TrimSpace(line), ".,;:)\"")
		p.trace = append(p.trace, "as printed: "+line)
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		sh := exec.CommandContext(ctx, "sh", "-c", line)
		sh.WaitDelay = time.Second
		sh.Dir, sh.Env = p.w.project, p.w.env(p.w.path)
		out, err := sh.CombinedOutput()
		if ctx.Err() != nil {
			p.broken("a printed command does not come back: %s\n%s", line, brief(string(out)))
		}
		cancel()
		if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == exitUsage {
			p.broken("peer printed a command that it refuses: %s\n%s", line, brief(string(out)))
		}
	}
}

func (p *promiseRun) answer(id string, want script.Script, whole bool) {
	out, diag, code := p.run("peer-result.v1.json", "result", id, "--json")
	var got struct {
		Status string  `json:"status"`
		Text   *string `json:"response_text"`
	}
	if code != 0 && code != exitProviderFailed && whole {
		p.broken("a finished job has no result: %s%s", brief(out), brief(diag))
		return
	}
	_ = json.Unmarshal([]byte(out), &got)
	if got.Status == "success" && !want.Answers() && (want.End != "cut" || strings.TrimSpace(want.Text) == "") {
		p.broken("%s says success, but the seat ended with %q and %q", id, want.End, short(want.Text))
	}
	if whole && want.Answers() && got.Status != "success" {
		p.broken("%s lost a finished answer: status %q\n%s%s", id, got.Status, brief(out), brief(diag))
	}
	if got.Status == "success" {
		raw, _, _ := p.run("", "result", id, "--raw")
		if strings.TrimSpace(raw) != strings.TrimSpace(want.Text) {
			p.broken("%s: the saved answer differs from the seat's:\n%q\n%q", id, brief(raw), brief(want.Text))
		}
	}
	reply := p.tool("peer_result", map[string]any{"id": id})
	if text, ok := reply["response_text"].(string); ok && got.Text != nil && got.Status == "success" && len(*got.Text) < 8000 && text != *got.Text {
		p.broken("MCP gives another answer: %q, not %q", brief(text), brief(*got.Text))
	}
	p.tool("peer_result", map[string]any{"id": id, "metadata_only": true})
	p.tool("peer_result", map[string]any{"id": id, "offset": 3, "max_bytes": 7})
	p.run("peer-result.v1.json", "result", id, "--json", "--metadata-only")
	p.run("peer-result.v1.json", "result", id, "--json", "--offset", "3", "--max-bytes", "7")
	text, more, _ := p.run("", "result", id)
	p.advice(text[max(0, len(text)-600):] + more)
}

func (p *promiseRun) after(rows []promiseRow) {
	for _, row := range rows {
		p.run("", "events", row.ID, "--json")
		p.run("", "receipt", row.ID, "--json")
		p.run("", "wait", row.ID, "--json", "--timeout", "1s")
		p.tool("peer_status", map[string]any{"id": row.ID})
		p.run("peer-status.v1.json", "status", row.ID, "--json")
	}
	p.run("peer-reap.v1.json", "reap", "--dry-run", "--json")
	p.run("peer-ledger-output.v1.json", "ledger", "seats", "--json")
	p.tool("peer_status", map[string]any{})
	p.tool("peer_status", map[string]any{"all": true, "limit": 1})
	p.run("", "ack", "--all")
	p.run("peer-status.v1.json", "status", "--json")
	p.stop()
	procs, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	for _, file := range procs {
		if raw, err := os.ReadFile(file); err == nil && bytes.Contains(raw, []byte(p.w.root)) {
			pid, _ := strconv.Atoi(filepath.Base(filepath.Dir(file)))
			if state, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil && !bytes.Contains(state, []byte(") Z ")) {
				p.broken("a program is still running: %s", brief(strings.ReplaceAll(string(raw), "\x00", " ")))
			}
		}
	}
}

func TestPromisesHoldForGeneratedJobs(t *testing.T) {
	programs := matrixReady(t)
	schemas, err := jsoncheck.Load(filepath.Join("..", "..", "schemas"))
	if err != nil {
		t.Fatal(err)
	}
	from, count := 1, 24
	if span := os.Getenv("PEER_PROMISE_SEEDS"); span != "" {
		if _, err := fmt.Sscanf(span, "%d+%d", &from, &count); err != nil {
			t.Fatalf("PEER_PROMISE_SEEDS is first+count, such as 1+24: %v", err)
		}
	}
	for seed := from; seed < from+count; seed++ {
		t.Run(strconv.Itoa(seed), func(t *testing.T) {
			t.Parallel()
			r := rand.New(rand.NewPCG(uint64(seed), 11))
			policy := []string{"open", "limited"}[r.IntN(2)]
			p := &promiseRun{t: t, w: newMatrixWorld(t, programs, policy), r: r, schemas: schemas}
			seat := []string{"codex", "claude", "gemini", "copilot"}[r.IntN(4)]
			p.trace = append(p.trace, "policy "+policy)
			if seat != "claude" && r.IntN(5) < 2 {
				p.hire(seat, uint64(seed))
			} else {
				p.ask(seat, uint64(seed))
			}
			if p.killed {
				return
			}
			p.w.clean(t)
			if t.Failed() {
				p.broken("the job did not leave a clean computer, or broke a promise above")
			}
		})
	}
}

func (p *promiseRun) ask(seat string, seed uint64) {
	request, whole, jobs := fmt.Sprintf("SCRIPT-%d", seed), true, 1
	args := []string{"ask", seat, request, "--json", "--idempotency-key", "k1"}
	switch p.r.IntN(8) {
	case 0:
		id := p.detach("ask", seat, request, "--detach")
		p.run("", "wait", id, "--timeout", "30s")
	case 1:
		whole = false
		p.start(time.Duration(p.r.IntN(1500))*time.Millisecond, args...)
	case 2:
		whole = false
		id := p.detach("ask", seat, request, "--detach")
		p.killed = true
		time.Sleep(time.Duration(p.r.IntN(800)) * time.Millisecond)
		p.run("", "ask", "kill", id, "--json")
		p.run("", "ask", "kill", id, "--json")
	case 3, 4:
		seats := []string{"codex", "claude", "gemini", "copilot"}
		p.r.Shuffle(4, func(i, j int) { seats[i], seats[j] = seats[j], seats[i] })
		seats = seats[:2+p.r.IntN(3)]
		jobs = len(seats)
		if p.r.IntN(2) == 0 {
			p.tool("peer_ask", map[string]any{"seats": seats, "request": request, "wait_seconds": 1 + p.r.IntN(12)})
			break
		}
		args = []string{"ask", "--seats", strings.Join(seats, ","), request, "--json"}
		if p.r.IntN(2) == 0 {
			args, jobs = append(args, "--synthesize", seats[0]), -1
		}
		p.run("peer-ask-output.v1.json", args...)
	case 5:
		p.tool("peer_ask", map[string]any{"seat": seat, "request": request, "wait_seconds": 1 + p.r.IntN(6), "idempotency_key": "k2"})
		p.tool("peer_ask", map[string]any{"seat": seat, "request": request, "wait_seconds": 5, "idempotency_key": "k2"})
	default:
		first, _, code := p.run("peer-ask-output.v1.json", args...)
		again, _, second := p.run("peer-ask-output.v1.json", args...)
		if a, b := matrixID.FindString(first), matrixID.FindString(again); a != b || code != second {
			p.broken("a retry with the same key gave %s and exit %d, not %s and exit %d", b, second, a, code)
		}
	}
	rows := []promiseRow{}
	for _, row := range p.settle() {
		if row.Seat != "orchestrator" {
			rows = append(rows, row)
			continue
		}
		p.run("peer-ask-output.v1.json", "result", row.ID, "--json")
		p.tool("peer_result", map[string]any{"id": row.ID})
		p.run("", "result", row.ID)
	}
	if whole && jobs > 0 && len(rows) != jobs {
		p.broken("%d jobs, not %d", len(rows), jobs)
	}
	for i, row := range rows {
		if livingStates.MatchString(row.State) {
			continue
		}
		want := script.New(seed, row.Seat)
		p.trace = append(p.trace, fmt.Sprintf("%s ends with %q after %q", row.Seat, want.End, short(want.Text)))
		p.answer(row.ID, want, whole)
		if whole && want.Answers() && i == 0 {
			p.nudge(row, seed, want)
		}
	}
	p.after(p.settle())
	if out := p.w.git(p.t, "status", "--porcelain", "--", ".", ":!.peerrobots"); out != "" {
		p.broken("an ask changed the project: %s", out)
	}
}

func (p *promiseRun) detach(args ...string) string {
	out, diag, _ := p.run("", args...)
	id := matrixID.FindString(out)
	if id == "" {
		p.t.Fatalf("no id: %s%s\nsteps:\n  %s", out, diag, strings.Join(p.trace, "\n  "))
	}
	return id
}

func (p *promiseRun) nudge(row promiseRow, seed uint64, want script.Script) {
	message := fmt.Sprintf("SCRIPT-%d", seed+1_000_000)
	next := script.New(seed+1_000_000, row.Seat)
	p.trace = append(p.trace, fmt.Sprintf("the next turn ends with %q after %q", next.End, short(next.Text)))
	if p.r.IntN(2) == 0 {
		p.run("peer-result.v1.json", "nudge", row.ID, message, "--json")
	} else {
		p.tool("peer_steer", map[string]any{"id": row.ID, "message": message})
	}
	p.settle()
	if raw, _, code := p.run("", "result", row.ID, "--turn", "1", "--raw"); code != 0 || strings.TrimSpace(raw) != strings.TrimSpace(want.Text) {
		p.broken("a follow-up lost the first answer: exit %d, %q", code, brief(raw))
	}
	if next.Answers() {
		p.answer(row.ID, next, true)
	}
}

func (p *promiseRun) hire(seat string, seed uint64) {
	want := script.New(seed, seat)
	p.trace = append(p.trace, fmt.Sprintf("the seat ends with %q after %q", want.End, short(want.Text)))
	base := p.w.git(p.t, "rev-parse", "trunk")
	args := []string{"hire", seat, fmt.Sprintf("MATRIX-EDIT SCRIPT-%d", seed)}
	whole := false
	switch p.r.IntN(5) {
	case 0:
		p.start(time.Duration(p.r.IntN(2000))*time.Millisecond, args...)
	case 1:
		id := p.detach(append(args, "--detach")...)
		p.killed = true
		time.Sleep(time.Duration(p.r.IntN(1200)) * time.Millisecond)
		p.run("", "hire", "kill", id, "--json")
	default:
		whole = true
		out, diag, _ := p.run("", args...)
		p.advice(out + diag)
	}
	rows := p.settle()
	if whole && want.Answers() && len(rows) == 1 && p.r.IntN(2) == 0 {
		p.nudge(rows[0], seed, want)
		want = script.New(seed+1_000_000, seat)
	}
	for _, row := range rows {
		if livingStates.MatchString(row.State) {
			continue
		}
		p.answer(row.ID, want, whole)
		p.run("peer-hire-harvest.v1.json", "hire", "harvest", row.ID, "--json")
	}
	if now := p.w.git(p.t, "rev-parse", "trunk"); now != base {
		p.broken("a hire moved the branch before it was landed")
	}
	if whole && want.Answers() && len(rows) == 1 {
		out, diag, _ := p.run("", "hire", "land", rows[0].ID, "--preview")
		if token := regexp.MustCompile(`--apply (lnd_\w+)`).FindStringSubmatch(out); token == nil {
			p.broken("finished work cannot be landed: %s%s", brief(out), brief(diag))
		} else {
			p.run("peer-hire-land.v1.json", "hire", "land", rows[0].ID, "--apply", token[1], "--json")
			p.run("peer-hire-land.v1.json", "hire", "land", rows[0].ID, "--apply", token[1], "--json")
			if got := strings.Count(p.w.git(p.t, "log", "--format=%h", strings.TrimSpace(base)+"..trunk"), "\n"); got != 1 {
				p.broken("landing twice made %d commits", got)
			}
		}
		if raw, _, code := p.run("", "result", rows[0].ID, "--raw"); code != 0 || strings.TrimSpace(raw) != strings.TrimSpace(want.Text) {
			p.broken("landing lost the answer: exit %d, %q", code, brief(raw))
		}
	}
	p.after(p.settle())
}
