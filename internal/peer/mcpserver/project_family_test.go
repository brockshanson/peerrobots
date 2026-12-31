package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/status"
)

func newProjectFamilyServer(t *testing.T) (*Server, []string) {
	t.Helper()
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	dirs := mkdirs(t, t.TempDir(), "alpha", "beta")
	srv.cfg.AllowWorkdirs = dirs
	srv.cfg.Getenv = func(k string) string {
		if k == experimentalEnv {
			return "1"
		}
		return ""
	}
	srv.allow = srv.canonicalAllowlist()
	return srv, dirs
}

const sameIDBothProjects = "eng_0123456789abcdefghjkmnpqr"

func familyStatusJSON(id string) []byte {
	out, err := status.FormatJSON(&status.Report{
		Snapshots:     []status.Snapshot{{EngagementID: id}},
		StatusVersion: "v1:family",
	})
	if err != nil {
		panic(err)
	}
	return []byte(out)
}

type familyFakeCLI struct {
	statusDirs []string
	killDirs   []string
}

func (f *familyFakeCLI) run(ctx context.Context, args []string) ([]byte, []byte, error) {
	dir := CLIDir(ctx)
	switch {
	case len(args) > 0 && args[0] == "ask" && hasArg(args, "--detach") && !hasArg(args, "kill"):
		return []byte(`{"engagement_id":"` + sameIDBothProjects + `"}`), nil, nil
	case len(args) >= 2 && args[0] == "ask" && args[1] == "kill":
		f.killDirs = append(f.killDirs, dir)
		return []byte(`{"engagement_id":"` + sameIDBothProjects + `","status":"idle"}`), nil, nil
	case len(args) > 0 && args[0] == "status":
		f.statusDirs = append(f.statusDirs, dir)
		return familyStatusJSON(sameIDBothProjects), nil, nil
	case len(args) > 0 && args[0] == "result":
		f.statusDirs = append(f.statusDirs, dir)
		return []byte(`{"engagement_id":"` + sameIDBothProjects + `","turn":1,"seat":"codex","status":"success","response_text":"x","warnings":[],"model":{},"receipt":{"answerer":"a","record_location":"b","allowance":"c"}}`), nil, nil
	}
	return nil, nil, fmt.Errorf("familyFakeCLI: unmodelled argv %q", args)
}

func TestEngagementProjectIsResolvedOnceAndCarriedThroughEveryPath(t *testing.T) {
	srv, dirs := newProjectFamilyServer(t)
	alpha, beta := dirs[0], dirs[1]
	fake := &familyFakeCLI{}
	srv.cfg.RunCLI = fake.run

	minted := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi","detach":true,"workdir":`+quote(alpha)+`}`)
	if minted.IsError {
		t.Fatalf("detached ask in alpha failed: %+v", minted)
	}
	if got, ok := srv.projectForEngagement(sameIDBothProjects); !ok || got != alpha {
		t.Errorf("engagement project recorded as (%q, ok=%v); want (%q, true)", got, ok, alpha)
	}

	if r := srv.callInspect(context.Background(), json.RawMessage(`{"id":"`+sameIDBothProjects+`"}`)); r.IsError {
		t.Fatalf("peer_inspect failed: %+v", r)
	}

	if _, rpcErr := srv.callInspectorRead(context.Background(), json.RawMessage(`{"operation":"status","id":"`+sameIDBothProjects+`"}`), true); rpcErr != nil {
		t.Fatalf("peer_inspector_read status failed: %v", rpcErr)
	}
	if _, rpcErr := srv.callInspectorRead(context.Background(), json.RawMessage(`{"operation":"result","id":"`+sameIDBothProjects+`","turn":1}`), true); rpcErr != nil {
		t.Fatalf("peer_inspector_read result failed: %v", rpcErr)
	}

	if _, rpcErr := srv.dispatch(context.Background(), rpcRequest{Method: "resources/read", Params: json.RawMessage(`{"uri":"peer://engagements/` + sameIDBothProjects + `/status"}`)}, eraLegacy); rpcErr != nil {
		t.Fatalf("resources/read failed: %v", rpcErr)
	}

	for i, dir := range fake.statusDirs {
		if dir != alpha {
			t.Errorf("read call %d ran in %q, want %q (cross-project leak: an id minted in alpha was read from a different project)", i, dir, alpha)
		}
	}
	if len(fake.statusDirs) != 4 {
		t.Fatalf("expected 4 read calls (inspect, inspector_read x2, resources/read), got %d: %v", len(fake.statusDirs), fake.statusDirs)
	}

	if _, err := srv.CancelAsk(sameIDBothProjects); err != nil {
		t.Fatalf("CancelAsk failed: %v", err)
	}
	if len(fake.killDirs) != 1 || fake.killDirs[0] != alpha {
		t.Errorf("ask kill ran in %v, want exactly [%q]", fake.killDirs, alpha)
	}

	denied := callTool(t, srv, "peer_status", `{"id":"`+sameIDBothProjects+`","workdir":`+quote(beta)+`}`)
	if !denied.IsError || !strings.Contains(denied.Content[0].Text, "different project") {
		t.Errorf("an out-of-family workdir for a known engagement was not refused: %+v", denied)
	}
	allowed := callTool(t, srv, "peer_status", `{"id":"`+sameIDBothProjects+`","workdir":`+quote(alpha)+`}`)
	if allowed.IsError {
		t.Fatalf("the engagement's own recorded project was refused: %+v", allowed)
	}
}

func TestPanelCancelActsOnlyInTheResolvedProject(t *testing.T) {
	srv, dirs := newProjectFamilyServer(t)
	alpha := dirs[0]
	const parent = "eng_0123456789abcdefghjkmnpqs"
	const voice = "eng_0123456789abcdefghjkmnpqt"
	var killDirs []string
	srv.cfg.RunCLI = func(ctx context.Context, args []string) ([]byte, []byte, error) {
		dir := CLIDir(ctx)
		switch {
		case len(args) >= 2 && args[0] == "ask" && args[1] == "kill":
			killDirs = append(killDirs, dir)
			return []byte(`{"engagement_id":"` + args[2] + `","status":"idle"}`), nil, nil
		case len(args) > 0 && args[0] == "ask":
			panel := `{"parent_engagement_id":"` + parent + `","state":"running","voices":[{"voice":1,"seat":"codex","status":"running","engagement_id":"` + voice + `"}],"total":{"answered":0,"running":1,"failed":0}}`
			return []byte(panel), nil, nil
		}
		return nil, nil, fmt.Errorf("unmodelled argv %q", args)
	}

	res := callTool(t, srv, "peer_ask", `{"seats":["codex","claude"],"request":"hi","detach":true,"workdir":`+quote(alpha)+`}`)
	if res.IsError {
		t.Fatalf("detached panel ask failed: %+v", res)
	}
	for _, id := range []string{parent, voice} {
		if got, ok := srv.projectForEngagement(id); !ok || got != alpha {
			t.Errorf("panel id %s recorded as (%q, ok=%v); want (%q, true)", id, got, ok, alpha)
		}
	}

	srv.cancelPanel([]string{parent, voice})
	if len(killDirs) != 2 || killDirs[0] != alpha || killDirs[1] != alpha {
		t.Errorf("panel cancel ran in %v, want [%q %q]", killDirs, alpha, alpha)
	}
}

type dirAwareCall struct {
	args []string
	dir  string
}

func TestCancelRacingTheDetachedAdmissionTargetsTheResolvedProject(t *testing.T) {
	srv, dirs := newProjectFamilyServer(t)
	alpha := dirs[0]
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var mu sync.Mutex
	var calls []dirAwareCall
	srv.cfg.RunCLI = func(ctx context.Context, args []string) ([]byte, []byte, error) {
		dir := CLIDir(ctx)
		mu.Lock()
		calls = append(calls, dirAwareCall{append([]string(nil), args...), dir})
		mu.Unlock()
		switch {
		case len(args) >= 2 && args[0] == "ask" && args[1] == "kill":
			return []byte(`{"engagement_id":"` + sameIDBothProjects + `","status":"idle"}`), nil, nil
		case args[0] == "ask":
			entered <- struct{}{}
			<-release
			return []byte(`{"engagement_id":"` + sameIDBothProjects + `","hint":"started"}`), nil, nil
		}
		return nil, nil, fmt.Errorf("unmodelled argv %q", args)
	}
	p := startPipeServer(t, srv)
	p.send(t, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seat":"codex","request":"hi","workdir":`+quote(alpha)+`}}}`)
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
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 2 {
		t.Fatalf("calls = %+v, want 2 (the admission, then its kill)", calls)
	}
	if calls[1].args[1] != "kill" || calls[1].dir != alpha {
		t.Fatalf("the race's kill ran as %q in %q, want \"ask kill\" in %q (bound before the cancellation check noticed the race)", calls[1].args, calls[1].dir, alpha)
	}
}

func TestWorkerSpawnFailedStillBindsTheProjectBeforeReportingTheError(t *testing.T) {
	srv, dirs := newProjectFamilyServer(t)
	alpha := dirs[0]
	var statusDirs, killDirs []string
	srv.cfg.RunCLI = func(ctx context.Context, args []string) ([]byte, []byte, error) {
		switch {
		case args[0] == "status":
			statusDirs = append(statusDirs, CLIDir(ctx))
			return familyStatusJSON(sameIDBothProjects), nil, nil
		case len(args) >= 2 && args[0] == "ask" && args[1] == "kill":
			killDirs = append(killDirs, CLIDir(ctx))
			return []byte(`{"engagement_id":"` + sameIDBothProjects + `","status":"idle"}`), nil, nil
		case args[0] == "ask":
			return []byte(`{"engagement_id":"` + sameIDBothProjects + `","error":{"code":"worker_spawn_failed","message":"could not start the worker"}}`), nil, cliExit(5)
		}
		return nil, nil, fmt.Errorf("unmodelled argv %q", args)
	}
	res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi","detach":true,"workdir":`+quote(alpha)+`}`)
	if !res.IsError || !strings.Contains(res.Content[0].Text, sameIDBothProjects) {
		t.Fatalf("error-with-id admission was not reported with its id: %+v", res)
	}
	if got, ok := srv.projectForEngagement(sameIDBothProjects); !ok || got != alpha {
		t.Fatalf("project after an error-with-id admission = (%q, %v), want (%q, true): the bind must not be skipped by the early error return", got, ok, alpha)
	}
	if recovery := callTool(t, srv, "peer_status", `{"id":"`+sameIDBothProjects+`"}`); recovery.IsError {
		t.Fatalf("worker-spawn failure recovery should read its admitted id in the recorded project: %+v", recovery)
	}
	if len(statusDirs) != 1 || statusDirs[0] != alpha {
		t.Fatalf("worker-spawn failure status recovery ran in %v, want exactly [%q]", statusDirs, alpha)
	}
	if _, err := srv.CancelAsk(sameIDBothProjects); err != nil {
		t.Fatalf("worker-spawn failure recovery could not cancel its admitted id: %v", err)
	}
	if len(killDirs) != 1 || killDirs[0] != alpha {
		t.Fatalf("worker-spawn failure recovery killed in %v, want exactly [%q]", killDirs, alpha)
	}
}

func TestUnknownIDIsRefusedNotDefaultedForResourceAndCancel(t *testing.T) {
	srv, dirs := newProjectFamilyServer(t)
	const unknownID = "eng_0123456789abcdefghjkmnpqz"
	var statusCalls int
	srv.cfg.RunCLI = func(ctx context.Context, args []string) ([]byte, []byte, error) {
		if args[0] == "status" {
			statusCalls++
			return nil, nil, fmt.Errorf("no such engagement")
		}
		return nil, nil, fmt.Errorf("unmodelled argv %q", args)
	}
	if _, err := srv.CancelAsk(unknownID); err == nil || !strings.Contains(err.Error(), "not recorded in any allowed project") {
		t.Fatalf("CancelAsk on an unknown id = %v, want an explicit not-recorded-anywhere refusal", err)
	}
	_, rpcErr := srv.dispatch(context.Background(), rpcRequest{Method: "resources/read", Params: json.RawMessage(`{"uri":"peer://engagements/` + unknownID + `/status"}`)}, eraLegacy)
	if rpcErr == nil || !strings.Contains(rpcErr.Message, "not recorded in any allowed project") {
		t.Fatalf("resources/read on an unknown id = %v, want the same refusal", rpcErr)
	}
	if want := len(dirs) * 2; statusCalls != want {
		t.Fatalf("expected one status probe per allowed project per lookup (%d), got %d", want, statusCalls)
	}
	if _, ok := srv.projectForEngagement(unknownID); ok {
		t.Fatal("an unresolvable id was bound anyway")
	}
}

func TestRestartLookupResolvesAnUnboundIDFoundInExactlyOneProject(t *testing.T) {
	srv, dirs := newProjectFamilyServer(t)
	alpha, beta := dirs[0], dirs[1]
	const id = "eng_0123456789abcdefghjkmnpqw"
	var killDirs []string
	srv.cfg.RunCLI = func(ctx context.Context, args []string) ([]byte, []byte, error) {
		dir := CLIDir(ctx)
		switch {
		case args[0] == "status" && dir == alpha:
			return familyStatusJSON(id), nil, nil
		case args[0] == "status" && dir == beta:
			return nil, nil, fmt.Errorf("no such engagement")
		case len(args) >= 2 && args[0] == "ask" && args[1] == "kill":
			killDirs = append(killDirs, dir)
			return []byte(`{"engagement_id":"` + id + `","status":"idle"}`), nil, nil
		}
		return nil, nil, fmt.Errorf("unmodelled argv %q", args)
	}
	if _, err := srv.CancelAsk(id); err != nil {
		t.Fatalf("CancelAsk after a restart-style lookup failed: %v", err)
	}
	if len(killDirs) != 1 || killDirs[0] != alpha {
		t.Fatalf("kill ran in %v, want exactly [%q] (the one project that actually holds %s)", killDirs, alpha, id)
	}
	if got, ok := srv.projectForEngagement(id); !ok || got != alpha {
		t.Fatalf("a successful restart lookup did not bind the id for next time: (%q, %v)", got, ok)
	}
}

func TestDuplicateIDAcrossTwoRealAdmissionsFailsClosed(t *testing.T) {
	srv, dirs := newProjectFamilyServer(t)
	alpha, beta := dirs[0], dirs[1]
	srv.cfg.RunCLI = func(ctx context.Context, args []string) ([]byte, []byte, error) {
		if args[0] == "ask" {
			return []byte(`{"engagement_id":"` + sameIDBothProjects + `"}`), nil, nil
		}
		return nil, nil, fmt.Errorf("unmodelled argv %q", args)
	}
	first := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi","detach":true,"workdir":`+quote(alpha)+`}`)
	if first.IsError {
		t.Fatalf("first admission failed: %+v", first)
	}
	second := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi again","detach":true,"workdir":`+quote(beta)+`}`)
	if !second.IsError || !strings.Contains(second.Content[0].Text, "already bound to a different project") {
		t.Fatalf("a second admission returning a colliding id was not refused: %+v", second)
	}
	if got, ok := srv.projectForEngagement(sameIDBothProjects); !ok || got != alpha {
		t.Fatalf("the first admission's binding was disturbed: (%q, %v), want (%q, true)", got, ok, alpha)
	}
}

func TestKnownIDResolvesBeforeWorkdirSelectionForStatusAndResult(t *testing.T) {
	srv, dirs := newProjectFamilyServer(t)
	alpha, beta := dirs[0], dirs[1]
	var gotDirs []string
	srv.cfg.RunCLI = func(ctx context.Context, args []string) ([]byte, []byte, error) {
		gotDirs = append(gotDirs, CLIDir(ctx))
		switch args[0] {
		case "ask":
			return []byte(`{"engagement_id":"` + sameIDBothProjects + `"}`), nil, nil
		case "status", "wait":
			return familyStatusJSON(sameIDBothProjects), nil, nil
		case "result":
			return []byte(`{"engagement_id":"` + sameIDBothProjects + `","turn":1,"seat":"codex","status":"success","response_text":"x","warnings":[],"model":{},"receipt":{"answerer":"a","record_location":"b","allowance":"c"}}`), nil, nil
		}
		return nil, nil, fmt.Errorf("unmodelled argv %q", args)
	}
	if res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi","detach":true,"workdir":`+quote(alpha)+`}`); res.IsError {
		t.Fatalf("admission failed: %+v", res)
	}
	gotDirs = nil

	for _, tt := range []struct {
		name    string
		tool    string
		args    string
		wantDir string
	}{
		{"status omitted workdir uses the record", "peer_status", `{"id":"` + sameIDBothProjects + `"}`, alpha},
		{"status wait_seconds omitted workdir uses the record", "peer_status", `{"id":"` + sameIDBothProjects + `","wait_seconds":5}`, alpha},
		{"status explicit mismatch denied", "peer_status", `{"id":"` + sameIDBothProjects + `","workdir":` + quote(beta) + `}`, ""},
		{"status wait_seconds explicit mismatch denied", "peer_status", `{"id":"` + sameIDBothProjects + `","wait_seconds":5,"workdir":` + quote(beta) + `}`, ""},
		{"result omitted workdir uses the record", "peer_result", `{"id":"` + sameIDBothProjects + `"}`, alpha},
		{"result wait_seconds omitted workdir uses the record", "peer_result", `{"id":"` + sameIDBothProjects + `","wait_seconds":5}`, alpha},
		{"result explicit mismatch denied", "peer_result", `{"id":"` + sameIDBothProjects + `","workdir":` + quote(beta) + `}`, ""},
		{"result wait_seconds explicit mismatch denied", "peer_result", `{"id":"` + sameIDBothProjects + `","wait_seconds":5,"workdir":` + quote(beta) + `}`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gotDirs = nil
			res := callTool(t, srv, tt.tool, tt.args)
			if tt.wantDir == "" {
				if !res.IsError || !strings.Contains(res.Content[0].Text, "different project") {
					t.Fatalf("%s = %+v, want an out-of-family refusal", tt.name, res)
				}
				if len(gotDirs) != 0 {
					t.Fatalf("%s: a denied mismatch still reached the CLI: %v", tt.name, gotDirs)
				}
				return
			}
			if res.IsError {
				t.Fatalf("%s = %+v, want success", tt.name, res)
			}
			if len(gotDirs) != 1 || gotDirs[0] != tt.wantDir {
				t.Fatalf("%s: CLI ran in %v, want exactly [%q]", tt.name, gotDirs, tt.wantDir)
			}
		})
	}
}

func TestExplicitStatusBindsAnUnboundExistingIDBeforeLaterRecovery(t *testing.T) {
	srv, dirs := newProjectFamilyServer(t)
	alpha, beta := dirs[0], dirs[1]
	var statusDirs, killDirs []string
	srv.cfg.RunCLI = func(ctx context.Context, args []string) ([]byte, []byte, error) {
		switch {
		case args[0] == "status":
			statusDirs = append(statusDirs, CLIDir(ctx))
			return familyStatusJSON(sameIDBothProjects), nil, nil
		case len(args) >= 2 && args[0] == "ask" && args[1] == "kill":
			killDirs = append(killDirs, CLIDir(ctx))
			return []byte(`{"engagement_id":"` + sameIDBothProjects + `","status":"idle"}`), nil, nil
		}
		return nil, nil, fmt.Errorf("unmodelled argv %q", args)
	}

	res := callTool(t, srv, "peer_status", `{"id":"`+sameIDBothProjects+`","workdir":`+quote(alpha)+`}`)
	if res.IsError {
		t.Fatalf("explicit status in alpha failed: %+v", res)
	}
	if got, ok := srv.projectForEngagement(sameIDBothProjects); !ok || got != alpha {
		t.Fatalf("explicit successful status did not bind alpha: (%q, %v)", got, ok)
	}
	if _, err := srv.CancelAsk(sameIDBothProjects); err != nil {
		t.Fatalf("later recovery should use alpha without re-discovering an ambiguous id: %v", err)
	}
	if len(statusDirs) != 1 || statusDirs[0] != alpha {
		t.Fatalf("status calls = %v, want exactly [%q] before recovery", statusDirs, alpha)
	}
	if len(killDirs) != 1 || killDirs[0] != alpha {
		t.Fatalf("recovery kill ran in %v, want exactly [%q]", killDirs, alpha)
	}
	if beta == alpha {
		t.Fatal("family fixture did not create distinct allowed projects")
	}
}

func TestInspectorCallbackIsIDCapabilityAndDeniesAmbiguityThroughThePublicHandler(t *testing.T) {
	srv, dirs := newProjectFamilyServer(t)
	alpha, beta := dirs[0], dirs[1]
	const ambiguousID = "eng_0123456789abcdefghjkmnpqy"
	var seenDirs []string
	srv.cfg.RunCLI = func(ctx context.Context, args []string) ([]byte, []byte, error) {
		dir := CLIDir(ctx)
		seenDirs = append(seenDirs, dir)
		if args[0] == "status" {
			return familyStatusJSON(ambiguousID), nil, nil
		}
		return nil, nil, fmt.Errorf("unmodelled argv %q", args)
	}
	res := callTool(t, srv, "peer_inspect", `{"id":"`+ambiguousID+`"}`)
	if !res.IsError || !strings.Contains(res.Content[0].Text, "more than one allowed project") {
		t.Fatalf("an id found in two allowed projects was not denied as ambiguous: %+v", res)
	}
	if _, ok := srv.projectForEngagement(ambiguousID); ok {
		t.Fatal("an ambiguous id was bound anyway")
	}
	if len(seenDirs) != 2 || seenDirs[0] == seenDirs[1] {
		t.Fatalf("expected one probe per allowed project (%v or %v), got %v", alpha, beta, seenDirs)
	}
}

func TestProjectBindingsAreAtomicAndCanonical(t *testing.T) {
	srv, dirs := newProjectFamilyServer(t)
	a, b := dirs[0], dirs[1]
	const parent, child, conflict = "eng_parent", "eng_child", "eng_conflict"
	if err := srv.bindEngagementProject(conflict, a); err != nil {
		t.Fatal(err)
	}
	if err := srv.bindEngagementProjects([]string{parent, child, conflict}, b); err == nil {
		t.Fatal("accepted a conflicting voice")
	}
	for _, id := range []string{parent, child} {
		if dir, ok := srv.projectForEngagement(id); ok {
			t.Fatalf("%s bound to %s after rejection", id, dir)
		}
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(a, alias); err != nil {
		t.Skip(err)
	}
	srv.cfg.AllowWorkdirs = []string{a, a, alias}
	srv.allow = srv.canonicalAllowlist()
	if len(srv.allow) != 1 || srv.allow[0] != a {
		t.Fatalf("duplicate roots %q", srv.allow)
	}
}

func TestSteerOnlyBindsMatchingSuccessfulIdentity(t *testing.T) {
	srv, dirs := newProjectFamilyServer(t)
	raw := json.RawMessage(`{"workdir":` + quote(dirs[0]) + `,"id":"` + sameIDBothProjects + `"}`)
	for _, tc := range []struct {
		id          string
		fail, bound bool
	}{
		{"wrong", false, false}, {sameIDBothProjects, true, false}, {sameIDBothProjects, false, true},
	} {
		res := &toolResult{StructuredContent: map[string]any{"engagement_id": tc.id}, IsError: tc.fail}
		if err := srv.bindExplicitRead("peer_steer", raw, dirs[0], res); err != nil {
			t.Fatal(err)
		}
		if dir, ok := srv.projectForEngagement(sameIDBothProjects); ok != tc.bound || ok && dir != dirs[0] {
			t.Fatalf("case %+v bound to %q", tc, dir)
		}
	}
}

func TestOverviewBindsOnlyObservedVoicesAndRejectsAConflictAtomically(t *testing.T) {
	srv, dirs := newProjectFamilyServer(t)
	raw := json.RawMessage(`{"workdir":` + quote(dirs[0]) + `,"id":"eng_panel","overview":true}`)
	res := &toolResult{StructuredContent: map[string]any{"engagement_id": "eng_panel", "kind": "metadata_overview", "slots": []any{
		map[string]any{"engagement_id": "eng_live", "state": "invoking"},
		map[string]any{"engagement_id": "eng_not_here", "state": "missing"},
		map[string]any{"engagement_id": "eng_unreadable", "state": "unavailable"},
		map[string]any{"engagement_id": "eng_complete", "state": "idle"},
	}}}
	if err := srv.bindEngagementProject("eng_complete", dirs[1]); err != nil {
		t.Fatal(err)
	}
	if err := srv.bindExplicitRead("peer_result", raw, dirs[0], res); err == nil {
		t.Fatal("accepted split panel")
	}
	for _, id := range []string{"eng_panel", "eng_live"} {
		if _, ok := srv.projectForEngagement(id); ok {
			t.Fatal("partial project binding", id)
		}
	}
	srv, dirs = newProjectFamilyServer(t)
	raw = json.RawMessage(`{"workdir":` + quote(dirs[0]) + `,"id":"eng_panel","overview":true}`)
	if err := srv.bindExplicitRead("peer_result", raw, dirs[0], res); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"eng_panel", "eng_live", "eng_complete"} {
		if dir, ok := srv.projectForEngagement(id); !ok || dir != dirs[0] {
			t.Fatal("lost observed id", id)
		}
	}
	for _, id := range []string{"eng_not_here", "eng_unreadable"} {
		if _, ok := srv.projectForEngagement(id); ok {
			t.Fatal("bound unverified voice", id)
		}
	}
}

func TestChosenProjectFollowsStatusToTheObservedLanes(t *testing.T) {
	for _, tc := range []struct{ kind, key string }{{"panel", "voices"}, {"hire_parent", "voice_detail"}} {
		t.Run(tc.kind, func(t *testing.T) {
			srv, dirs := newProjectFamilyServer(t)
			raw := json.RawMessage(`{"workdir":` + quote(dirs[0]) + `,"id":"eng_plan"}`)
			row := map[string]any{"engagement_id": "eng_plan", tc.kind: map[string]any{tc.key: []any{
				map[string]any{"engagement_id": "eng_done", "state": "idle"},
				map[string]any{"engagement_id": "eng_later", "state": "not_started"},
			}}}
			result := &toolResult{StructuredContent: map[string]any{"rows": []any{row}}}
			if err := srv.bindExplicitRead("peer_status", raw, dirs[0], result); err != nil {
				t.Fatal(err)
			}
			if dir, ok := srv.projectForEngagement("eng_done"); !ok || dir != dirs[0] {
				t.Fatal("voice lost its project")
			}
			if _, ok := srv.projectForEngagement("eng_later"); ok {
				t.Fatal("an unstarted voice acquired a project")
			}
		})
	}
}

func TestReadFollowsTheJobIntoSubfoldersAndHostFolders(t *testing.T) {
	srv, dirs := newProjectFamilyServer(t)
	repo := mkdirs(t, dirs[0], "repo")[0]
	pkg := mkdirs(t, repo, "pkg")[0]
	run := func(ctx context.Context, args []string) ([]byte, []byte, error) {
		if !within(CLIDir(ctx), repo) {
			return nil, nil, fmt.Errorf("no such engagement")
		}
		if args[0] == "status" {
			return familyStatusJSON(sameIDBothProjects), nil, nil
		}
		return []byte(`{"engagement_id":"` + sameIDBothProjects + `","turn":1,"seat":"codex","status":"success","response_text":"x","warnings":[],"model":{},"receipt":{"answerer":"a","record_location":"b","allowance":"c"}}`), nil, nil
	}
	srv.cfg.RunCLI = run
	for _, dir := range []string{repo, pkg, repo} {
		if res := callTool(t, srv, "peer_result", `{"id":"`+sameIDBothProjects+`","workdir":`+quote(dir)+`}`); res.IsError {
			t.Fatalf("read from %s refused: %+v", dir, res)
		}
	}
	if got, _ := srv.projectForEngagement(sameIDBothProjects); got != repo {
		t.Fatalf("project = %q, want the first folder %q", got, repo)
	}

	restarted, _ := newProjectFamilyServer(t)
	restarted.allow, restarted.roots, restarted.cfg.RunCLI = srv.allow, []string{repo}, run
	if res := callTool(t, restarted, "peer_result", `{"id":"`+sameIDBothProjects+`"}`); res.IsError {
		t.Fatalf("read by id after a restart refused: %+v", res)
	}
}
