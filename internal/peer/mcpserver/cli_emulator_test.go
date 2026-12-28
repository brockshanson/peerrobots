package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultjson"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
)

type AskDeps struct {
	ResolveLauncher func(seat string, explicitModel string, explicitEffort string, getenv func(string) string, stderr io.Writer) (driver.Launcher, string, string, error)
	RegistryRoot    string
	BlobRoot        string
	EnvelopeRoot    string
	ScratchRoot     string
	LogDir          string
	SessionID       string
	RunID           string
}

type emulatedCLIState struct {
	deps    AskDeps
	depsFor func(string) AskDeps
}

var emulatedCLIStates sync.Map

func installEmulatedCLI(t *testing.T, srv *Server, deps AskDeps) *emulatedCLIState {
	t.Helper()
	state := &emulatedCLIState{deps: deps}
	emulatedCLIStates.Store(srv, state)
	t.Cleanup(func() { emulatedCLIStates.Delete(srv) })
	return state
}

func emulatedState(t *testing.T, srv *Server) *emulatedCLIState {
	t.Helper()
	value, ok := emulatedCLIStates.Load(srv)
	if !ok {
		t.Fatal("missing test-only CLI emulator dependencies")
	}
	return value.(*emulatedCLIState)
}

type cliExit int

func (e cliExit) Error() string { return fmt.Sprintf("exit status %d", int(e)) }
func (e cliExit) ExitCode() int { return int(e) }

const (
	emuExitRefused        = 3
	emuExitProviderFailed = 4
)

func emulatedCLI(srv *Server) func(context.Context, []string) ([]byte, []byte, error) {
	return func(ctx context.Context, args []string) ([]byte, []byte, error) {
		value, ok := emulatedCLIStates.Load(srv)
		if !ok {
			return nil, nil, fmt.Errorf("emulated CLI: missing test dependencies")
		}
		state := value.(*emulatedCLIState)
		deps := state.deps
		if dir := CLIDir(ctx); dir != "" && state.depsFor != nil {
			deps = state.depsFor(dir)
		}
		if len(args) == 0 {
			return nil, nil, fmt.Errorf("emulated CLI: no verb")
		}
		switch args[0] {
		case "ask":
			return emulateAsk(ctx, srv, deps, args[1:])
		case "result":
			return emulateResult(deps, args[1:])
		}
		return nil, nil, fmt.Errorf("emulated CLI: verb %q not emulated; set srv.cfg.RunCLI in this test", args[0])
	}
}

func emulateAsk(ctx context.Context, srv *Server, deps AskDeps, args []string) ([]byte, []byte, error) {
	var seat, model, effort, request string
	var attach []string
	timeout := time.Duration(0)
	detach := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
		case "--detach":
			detach = true
		case "--timeout":
			i++
			d, err := time.ParseDuration(args[i])
			if err != nil {
				return nil, nil, err
			}
			timeout = d
		case "--model":
			i++
			model = args[i]
		case "--effort":
			i++
			effort = args[i]
		case "--attach":
			i++
			attach = append(attach, args[i])
		case "--":
			request = strings.Join(args[i+1:], " ")
			i = len(args)
		default:
			if strings.HasPrefix(args[i], "-") || strings.Contains(args[i], ",") {
				return nil, nil, fmt.Errorf("emulated CLI: unmodelled ask argument %q", args[i])
			}
			if seat == "" {
				seat = args[i]
				continue
			}
			return nil, nil, fmt.Errorf("emulated CLI: unexpected ask argument %q", args[i])
		}
	}
	if timeout <= 0 && !detach {
		return nil, nil, fmt.Errorf("emulated CLI: a synchronous ask needs --timeout or --detach")
	}
	var diag bytes.Buffer
	launcher, resolved, resolvedEffort, err := deps.ResolveLauncher(seat, model, effort, srv.cfg.Getenv, &diag)
	if err != nil {
		return cliErrorJSON("seat_unavailable", err.Error()), diag.Bytes(), cliExit(2)
	}
	frozen, err := srv.freezeAttachments(attach, CLIDir(ctx))
	if err != nil {
		return cliErrorJSON("attachment_refused", err.Error()), diag.Bytes(), cliExit(2)
	}
	opts := engage.AskOptions{
		Attachments: frozen, Request: request, Seat: string(launcher.Seat()), ModelRequested: resolved, EffortRequested: resolvedEffort,
		FenceRequest: engage.DefaultAskRequest(),
		RegistryRoot: deps.RegistryRoot, BlobRoot: deps.BlobRoot, EnvelopeRoot: deps.EnvelopeRoot,
		ScratchRoot: deps.ScratchRoot, LogDir: deps.LogDir, SessionID: deps.SessionID, RunID: deps.RunID,
		Stderr: &diag,
	}
	type outcome struct {
		result *engage.AskResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		r, err := engage.Ask(context.WithoutCancel(ctx), opts, launcher)
		done <- outcome{r, err}
	}()
	var o outcome
	if detach {
		o = <-done
		if o.err != nil {
			return cliErrorJSON("transaction_failed", o.err.Error()), diag.Bytes(), cliExit(5)
		}
		if o.result.Refused {
			return emulatedCompletedTurn(deps, o, &diag)
		}
		data, _ := json.Marshal(map[string]interface{}{"budget": o.result.Budget, "engagement_id": o.result.EngagementID, "hint": "Started in the background; no answer yet."})
		return data, diag.Bytes(), nil
	}
	select {
	case o = <-done:
	case <-time.After(timeout):
		return nil, diag.Bytes(), fmt.Errorf("emulated CLI: the timeout path is not emulated; use a canned RunCLI")
	}
	if o.err != nil {
		return cliErrorJSON("transaction_failed", o.err.Error()), diag.Bytes(), cliExit(5)
	}
	return emulatedCompletedTurn(deps, o, &diag)
}

func emulatedCompletedTurn(deps AskDeps, o struct {
	result *engage.AskResult
	err    error
}, diag *bytes.Buffer) ([]byte, []byte, error) {
	env := o.result.Envelope
	row, err := registry.Load(deps.RegistryRoot, o.result.EngagementID)
	if err != nil {
		return nil, diag.Bytes(), err
	}
	out := resultjson.Base(o.result.EngagementID, row, env, env.Turn, false)
	out.Finish(env)
	structured, err := resultjson.Map(resultjson.WithBudget(out, o.result.Budget))
	if err != nil {
		return nil, diag.Bytes(), err
	}
	data, _ := json.Marshal(structured)
	switch {
	case o.result.Refused:
		return data, diag.Bytes(), cliExit(emuExitRefused)
	case o.result.Failed:
		return data, diag.Bytes(), cliExit(emuExitProviderFailed)
	}
	return data, diag.Bytes(), nil
}

func emulateResult(deps AskDeps, args []string) ([]byte, []byte, error) {
	var id string
	turn, maxBytes := 0, 0
	metadataOnly := false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--json":
		case "--turn":
			i++
			turn, _ = strconv.Atoi(args[i])
		case "--max-bytes":
			i++
			maxBytes, _ = strconv.Atoi(args[i])
		case "--wait":
			i++
		case "--metadata-only":
			metadataOnly = true
		default:
			id = args[i]
		}
	}
	page, err := readPage(deps, id, turn, maxBytes)
	if err != nil {
		return cliErrorJSON("result_unavailable", err.Error()), nil, cliExit(5)
	}
	out := resultjson.Base(id, page.Row, page.Envelope, page.Turn, false)
	if !metadataOnly {
		out.ApplyPage(page)
	}
	out.Finish(page.Envelope)
	structured, err := resultjson.Map(out)
	if err != nil {
		return nil, nil, err
	}
	data, _ := json.Marshal(structured)
	if page.Envelope.Response == nil {
		// runResult calls resultMetadataJSON for --metadata-only and
		// resultJSON for a normal JSON read; both use reportNoResponse for
		// this shape. It writes the recorded object and returns 3 only for a
		// refusal, otherwise 4. Keep the emulator at that CLI boundary.
		if page.Envelope.Status == envelope.StatusRefused {
			return data, nil, cliExit(emuExitRefused)
		}
		return data, nil, cliExit(emuExitProviderFailed)
	}
	return data, nil, nil
}

func TestCLIEmulatorRefusedResultMatchesPeerResult(t *testing.T) {
	launcher := &fakeLauncher{seat: "codex", invokeEnv: &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		Status:          envelope.StatusRefused,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel("test-model"),
		Usage:           envelope.UnreportedUsage(),
		Error:           &envelope.Error{Code: "provider_refusal", Message: "fixture provider refusal"},
	}}
	srv, _, _ := newTestServer(t, launcher)
	deps := emulatedState(t, srv).deps
	data, _, askErr := emulateAsk(context.Background(), srv, deps, []string{"codex", "--timeout", "30s", "--json", "--", "fixture refusal"})
	if exitCode(askErr) != emuExitRefused {
		t.Fatalf("fixture ask exit=%v stdout=%s", askErr, data)
	}
	var recorded map[string]interface{}
	if err := json.Unmarshal(data, &recorded); err != nil {
		t.Fatal(err)
	}
	id, _ := recorded["engagement_id"].(string)
	if id == "" {
		t.Fatalf("fixture refusal omitted engagement id: %s", data)
	}
	for _, args := range [][]string{{"--json", id}, {"--json", id, "--metadata-only"}} {
		out, _, err := emulateResult(deps, args)
		if exitCode(err) != emuExitRefused {
			t.Fatalf("emulated peer result %q exit=%v stdout=%s, want %d", args, err, out, emuExitRefused)
		}
		var result map[string]interface{}
		if err := json.Unmarshal(out, &result); err != nil {
			t.Fatalf("emulated peer result %q JSON: %v", args, err)
		}
		if result["engagement_id"] != id || result["status"] != "refused" {
			t.Fatalf("emulated peer result %q lost recorded facts: %v", args, result)
		}
	}
}

func readPage(deps AskDeps, id string, turn, maxBytes int) (*resultread.Page, error) {
	reader := resultread.Reader{RegistryRoot: deps.RegistryRoot, EnvelopeRoot: deps.EnvelopeRoot, BlobRoot: deps.BlobRoot}
	page, err := reader.ReadPage(resultread.PageQuery{Selection: resultread.Selection{ID: id, Turn: turn}, MaxBytes: maxBytes})
	if err != nil {
		return nil, err
	}
	if page.Row == nil {
		return nil, fmt.Errorf("emulated CLI: no row for %s", id)
	}
	return page, nil
}

func cliErrorJSON(code, message string) []byte {
	data, _ := json.Marshal(map[string]interface{}{"error": map[string]interface{}{"code": code, "message": message}})
	return data
}
