package mcpserver

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type blockingCLI struct {
	entered      chan []string
	release      chan struct{}
	calls        atomic.Int32
	ctxCancelled atomic.Bool
}

func newBlockingCLI() *blockingCLI {
	return &blockingCLI{entered: make(chan []string, 32), release: make(chan struct{})}
}

func (b *blockingCLI) run(ctx context.Context, args []string) ([]byte, []byte, error) {
	b.calls.Add(1)
	b.entered <- args
	select {
	case <-ctx.Done():
		b.ctxCancelled.Store(true)
		return nil, nil, ctx.Err()
	case <-b.release:
	}
	data, _ := json.Marshal(map[string]interface{}{
		"engagement_id": "eng_01m6vq5rb8qv646cmt1g839myg", "status": "refused", "seat": "codex",
		"error": map[string]interface{}{"code": "test_release", "message": "released by test"},
	})
	return data, nil, cliExit(emuExitRefused)
}

func newBlockingServer(t *testing.T) (*Server, *blockingCLI) {
	t.Helper()
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	b := newBlockingCLI()
	srv.cfg.RunCLI = b.run
	return srv, b
}

type pipeServer struct {
	in    *os.File
	done  chan error
	read  chan struct{}
	mu    sync.Mutex
	byID  map[string]time.Time
	order []string
}

func startPipeServer(t *testing.T, srv *Server) *pipeServer {
	t.Helper()
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	srv.cfg.Stdin = inR
	srv.cfg.Stdout = outW
	p := &pipeServer{in: inW, done: make(chan error, 1), read: make(chan struct{}), byID: map[string]time.Time{}}
	go func() {
		defer close(p.read)
		sc := bufio.NewScanner(outR)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			var m struct {
				ID json.RawMessage `json:"id"`
			}
			if json.Unmarshal(sc.Bytes(), &m) != nil || len(m.ID) == 0 {
				continue
			}
			p.mu.Lock()
			p.byID[idKey(m.ID)] = time.Now()
			p.order = append(p.order, idKey(m.ID))
			p.mu.Unlock()
		}
	}()
	go func() {
		p.done <- srv.Run(context.Background())
		_ = outW.Close()
	}()
	t.Cleanup(func() { _ = inW.Close() })
	return p
}

func (p *pipeServer) send(t *testing.T, line string) {
	t.Helper()
	if _, err := p.in.WriteString(line + "\n"); err != nil {
		t.Fatal(err)
	}
}

func (p *pipeServer) answered(id string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	_, ok := p.byID[id]
	return ok
}

func (p *pipeServer) waitAnswered(t *testing.T, id string, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for time.Now().Before(deadline) {
		if p.answered(id) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("id %s not answered within %v", id, within)
}

func (p *pipeServer) closeAndWait(t *testing.T) {
	t.Helper()
	_ = p.in.Close()
	select {
	case err := <-p.done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after stdin closed")
	}
	p.waitDrained(t)
}

func (p *pipeServer) waitDrained(t *testing.T) {
	t.Helper()
	select {
	case <-p.read:
	case <-time.After(10 * time.Second):
		t.Fatal("the stdout reader did not reach EOF after Run returned")
	}
}

const askLine = `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seat":"codex","request":"hi"}}}`

func askLineID(id string) string {
	return `{"jsonrpc":"2.0","id":` + id + `,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seat":"codex","request":"hi"}}}`
}

func waitEntered(t *testing.T, b *blockingCLI) {
	t.Helper()
	select {
	case <-b.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the CLI child never started")
	}
}

func TestRun_PingAnsweredDuringInFlightCall(t *testing.T) {
	srv, b := newBlockingServer(t)
	p := startPipeServer(t, srv)

	p.send(t, askLine)
	waitEntered(t, b)
	p.send(t, `{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	p.waitAnswered(t, "2", 2*time.Second)
	if p.answered("1") {
		t.Fatal("the blocked call answered before release")
	}
	close(b.release)
	p.waitAnswered(t, "1", 5*time.Second)
	p.closeAndWait(t)
}

func TestRun_EOFWaitsForInFlightCall(t *testing.T) {
	srv, b := newBlockingServer(t)
	p := startPipeServer(t, srv)

	p.send(t, askLine)
	waitEntered(t, b)
	_ = p.in.Close()
	select {
	case <-p.done:
		t.Fatal("Run returned on EOF while a call was still in flight")
	case <-time.After(200 * time.Millisecond):
	}
	close(b.release)
	select {
	case err := <-p.done:
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after the call finished")
	}
	p.waitDrained(t)
	if !p.answered("1") {
		t.Fatal("the in-flight call was never answered after EOF")
	}
}

func TestRun_CancelUnknownRequestIgnored(t *testing.T) {
	srv, b := newBlockingServer(t)
	p := startPipeServer(t, srv)

	p.send(t, askLine)
	waitEntered(t, b)
	p.send(t, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"1"}}`)
	p.send(t, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":99}}`)
	p.send(t, `{"jsonrpc":"2.0","id":3,"method":"ping"}`)
	p.waitAnswered(t, "3", 2*time.Second)
	close(b.release)
	p.waitAnswered(t, "1", 5*time.Second)
	p.closeAndWait(t)
	if b.ctxCancelled.Load() {
		t.Fatal(`a cancel for requestId "1" (a string) or 99 reached numeric id 1`)
	}
}

func TestRun_CancelDuringDetachIsLatchedThenKills(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	entered, release := make(chan struct{}, 1), make(chan struct{})
	var mu sync.Mutex
	var calls [][]string
	var detachCtxCancelled atomic.Bool
	srv.cfg.RunCLI = func(ctx context.Context, args []string) ([]byte, []byte, error) {
		mu.Lock()
		calls = append(calls, append([]string(nil), args...))
		mu.Unlock()
		switch {
		case args[0] == "ask" && args[1] == "kill":
			return []byte(`{"kind":"ask_kill","engagement_id":"eng_01m6vq5rb8qv646cmt1g839myg","outcome":"cancelled","signaled":true}`), nil, nil
		case args[0] == "ask":
			entered <- struct{}{}
			<-release
			if ctx.Err() != nil {
				detachCtxCancelled.Store(true)
			}
			return []byte(detachedObject), nil, nil
		}
		return nil, nil, fmt.Errorf("unexpected argv %q", args)
	}
	p := startPipeServer(t, srv)
	p.send(t, askLine)
	<-entered
	p.send(t, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
	p.send(t, `{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	p.waitAnswered(t, "2", 2*time.Second)
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := len(calls)
		mu.Unlock()
		if n >= 2 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	p.closeAndWait(t)
	if detachCtxCancelled.Load() {
		t.Fatal("the client cancel reached the --detach child")
	}
	mu.Lock()
	defer mu.Unlock()
	want := []string{"ask", "kill", "eng_01m6vq5rb8qv646cmt1g839myg", "--json"}
	if len(calls) != 2 || !reflect.DeepEqual(calls[1], want) {
		t.Fatalf("calls=%q, want --detach then %q", calls, want)
	}
	if p.answered("1") {
		t.Fatal("a cancelled request was answered")
	}
}

func TestRun_CancelDuringWaitKillsTheTurn(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	waiting := make(chan struct{}, 1)
	var mu sync.Mutex
	var calls [][]string
	srv.cfg.RunCLI = func(ctx context.Context, args []string) ([]byte, []byte, error) {
		mu.Lock()
		calls = append(calls, append([]string(nil), args...))
		mu.Unlock()
		switch {
		case args[0] == "ask" && args[1] == "kill":
			return []byte(`{"kind":"ask_kill","engagement_id":"eng_01m6vq5rb8qv646cmt1g839myg","outcome":"cancelled","signaled":true}`), nil, nil
		case args[0] == "ask":
			return []byte(detachedObject), nil, nil
		case args[0] == "result":
			waiting <- struct{}{}
			<-ctx.Done()
			return nil, nil, ctx.Err()
		}
		return nil, nil, fmt.Errorf("unexpected argv %q", args)
	}
	p := startPipeServer(t, srv)
	p.send(t, askLine)
	<-waiting
	p.send(t, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
	deadline := time.Now().Add(2 * time.Second)
	for {
		mu.Lock()
		n := len(calls)
		mu.Unlock()
		if n >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no kill within 2 s of the cancel: %q", calls)
		}
		time.Sleep(10 * time.Millisecond)
	}
	p.closeAndWait(t)
	mu.Lock()
	defer mu.Unlock()
	if calls[2][0] != "ask" || calls[2][1] != "kill" {
		t.Fatalf("third call = %q, want ask kill", calls[2])
	}
	if p.answered("1") {
		t.Fatal("a cancelled request was answered")
	}
}

func TestRun_EOFDuringWaitNeverKills(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	waiting := make(chan struct{}, 1)
	var killed atomic.Bool
	srv.cfg.RunCLI = func(ctx context.Context, args []string) ([]byte, []byte, error) {
		switch {
		case args[0] == "ask" && args[1] == "kill":
			killed.Store(true)
			return []byte(`{}`), nil, nil
		case args[0] == "ask":
			return []byte(detachedObject), nil, nil
		}
		waiting <- struct{}{}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(300 * time.Millisecond):
			return []byte(timeoutObject), nil, cliExit(exitAskWaitTimeout)
		}
	}
	p := startPipeServer(t, srv)
	p.send(t, askLine)
	<-waiting
	p.closeAndWait(t)
	if !p.answered("1") {
		t.Fatal("the in-flight ask was not answered after EOF")
	}
	if killed.Load() {
		t.Fatal("stdin EOF killed the turn")
	}
}

func fillSlots(t *testing.T, p *pipeServer, b *blockingCLI) {
	t.Helper()
	for i := 0; i < maxConcurrentCalls; i++ {
		p.send(t, askLineID(`"busy-`+string(rune('a'+i))+`"`))
	}
	for i := 0; i < maxConcurrentCalls; i++ {
		waitEntered(t, b)
	}
}

func TestRun_QueuedCallCancellable(t *testing.T) {
	srv, b := newBlockingServer(t)
	p := startPipeServer(t, srv)
	fillSlots(t, p, b)

	p.send(t, askLineID(`"queued"`))
	select {
	case <-b.entered:
		t.Fatalf("call %d started while %d were in flight", maxConcurrentCalls+1, maxConcurrentCalls)
	case <-time.After(300 * time.Millisecond):
	}
	p.send(t, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":"queued"}}`)
	p.send(t, `{"jsonrpc":"2.0","id":"after","method":"ping"}`)
	p.waitAnswered(t, `"after"`, 2*time.Second)
	close(b.release)
	p.closeAndWait(t)
	if p.answered(`"queued"`) {
		t.Fatal("a cancelled queued call was answered")
	}
	if n := b.calls.Load(); n != maxConcurrentCalls {
		t.Fatalf("%d CLI children started, want %d: the cancelled queued call still ran", n, maxConcurrentCalls)
	}
}

func TestRun_ModernEraCancelReachesQueuedCall(t *testing.T) {
	srv, b := newBlockingServer(t)
	p := startPipeServer(t, srv)
	fillSlots(t, p, b)

	meta := `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`
	p.send(t, `{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{`+meta+`,"name":"peer_ask","arguments":{"seat":"codex","request":"hi"}}}`)
	p.send(t, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{`+meta+`,"requestId":7}}`)
	p.send(t, `{"jsonrpc":"2.0","id":"after","method":"ping"}`)
	p.waitAnswered(t, `"after"`, 2*time.Second)
	close(b.release)
	p.closeAndWait(t)
	if p.answered("7") {
		t.Fatal("the cancelled modern-era call was answered")
	}
	if n := b.calls.Load(); n != maxConcurrentCalls {
		t.Fatalf("%d CLI children started, want %d", n, maxConcurrentCalls)
	}
}

func TestRun_CancelDoesNotKillCLIChild(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	entered := make(chan struct{})
	release := make(chan struct{})
	childCtxErr := make(chan error, 1)
	srv.cfg.RunCLI = func(ctx context.Context, args []string) ([]byte, []byte, error) {
		close(entered)
		select {
		case <-ctx.Done():
		case <-release:
		}
		childCtxErr <- ctx.Err()
		return []byte(`{"rows":[]}`), nil, nil
	}
	p := startPipeServer(t, srv)

	p.send(t, `{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"peer_status","arguments":{}}}`)
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		t.Fatal("RunCLI never entered")
	}
	p.send(t, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":8}}`)
	p.send(t, `{"jsonrpc":"2.0","id":9,"method":"ping"}`)
	p.waitAnswered(t, "9", 2*time.Second)
	time.Sleep(200 * time.Millisecond)
	close(release)
	if err := <-childCtxErr; err != nil {
		t.Fatalf("the client cancel reached the CLI child's context: %v", err)
	}
	p.waitAnswered(t, "8", 5*time.Second)
	p.closeAndWait(t)
}

func TestCallCLI_CancelBeforeClaimNeverStartsChild(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	var cliCalls atomic.Int32
	srv.cfg.RunCLI = func(context.Context, []string) ([]byte, []byte, error) {
		cliCalls.Add(1)
		return []byte(`{"rows":[]}`), nil, nil
	}
	callFor := func(cancelled bool) (*inflightCall, context.Context) {
		call := &inflightCall{cancel: func() {}, cancelled: cancelled}
		return call, context.WithValue(context.Background(), inflightKey{}, call)
	}

	_, ctx := callFor(true)
	if r := srv.callCLI(ctx, []string{"status", "--json"}); !r.IsError {
		t.Fatalf("a call cancelled before the claim was not refused: %+v", r)
	}
	if n := cliCalls.Load(); n != 0 {
		t.Fatalf("a call cancelled before the claim started its CLI child (%d call(s))", n)
	}

	call, ctx := callFor(false)
	srv.callCLI(ctx, []string{"status", "--json"})
	if n := cliCalls.Load(); n != 1 {
		t.Fatalf("an uncancelled call reached RunCLI %d time(s), want 1", n)
	}
	if !call.uncancellable {
		t.Fatal("a running CLI call was not marked uncancellable")
	}
}
