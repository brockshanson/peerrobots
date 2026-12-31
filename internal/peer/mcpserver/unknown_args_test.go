package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
)

var validToolArgs = map[string]string{
	"peer_ask":            `{"seat":"codex","request":"hi"}`,
	"peer_status":         `{}`,
	"peer_result":         `{"id":"eng_01m6jbdbzcgcey67j8qwqdbqnc"}`,
	"peer_steer":          `{"id":"eng_01m6jbdbzcgcey67j8qwqdbqnc","message":"try again"}`,
	"peer_judge":          `{"id":"eng_01m6jbdbzcgcey67j8qwqdbqnc"}`,
	"peer_doctor":         `{}`,
	"peer_access":         `{"action":"settings"}`,
	"peer_ack":            `{"id":"eng_01m6jbdbzcgcey67j8qwqdbqnc","turn":1}`,
	"peer_hire":           `{"seat":"codex","request":"do the thing"}`,
	"peer_hire_review":    `{"plan_id":"eng_01m6jbdbzcgcey67j8qwqdbqnc"}`,
	"peer_hire_land":      `{"plan_id":"eng_01m6jbdbzcgcey67j8qwqdbqnc"}`,
	"peer_hire_abandon":   `{"plan_id":"eng_01m6jbdbzcgcey67j8qwqdbqnc"}`,
	"peer_inspect":        `{"id":"eng_01m6jbdbzcgcey67j8qwqdbqnc"}`,
	"peer_inspector_read": `{"operation":"status","id":"eng_01m6jbdbzcgcey67j8qwqdbqnc"}`,
}

func snapshotTree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if info.IsDir() {
			out[rel+"/"] = ""
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[rel] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestEveryToolRefusesUnknownArgumentsBeforeAnyEffect(t *testing.T) {
	srv, _, _, root := newTestServerWithRoot(t, &fakeLauncher{seat: "codex"})
	srv.cfg.Getenv = func(k string) string {
		if k == experimentalEnv || k == hireLandEnv {
			return "1"
		}
		return ""
	}
	srv.cfg.HireAvailable = func() bool { return true }
	effects := []string{}
	srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
		effects = append(effects, "cli:"+strings.Join(args, " "))
		return []byte(`{}`), nil, nil
	}
	emulatedState(t, srv).deps.ResolveLauncher = func(seat, _, _ string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		effects = append(effects, "resolve:"+seat)
		return nil, "", "", errors.New("test: no launcher may resolve")
	}
	initializeWith(t, srv, true)

	list, rpcErr := srv.dispatch(context.Background(), rpcRequest{Method: "tools/list"}, eraLegacy)
	if rpcErr != nil {
		t.Fatal(rpcErr.Message)
	}
	var names []string
	for _, tl := range list.(map[string]interface{})["tools"].([]tool) {
		names = append(names, tl.Name)
	}
	sort.Strings(names)
	if len(names) != len(validToolArgs) {
		t.Fatalf("widest tools/list = %v; validToolArgs covers %d tools: keep them in step", names, len(validToolArgs))
	}

	before := snapshotTree(t, root)
	for _, name := range names {
		valid, ok := validToolArgs[name]
		if !ok {
			t.Fatalf("tool %s has no entry in validToolArgs", name)
		}
		args := strings.TrimSuffix(valid, "}")
		if args != "{" {
			args += ","
		}
		args += `"detatch_typo":true}`
		params, _ := json.Marshal(map[string]interface{}{"name": name, "arguments": json.RawMessage(args)})
		effects = effects[:0]
		res, rpcErr := srv.dispatch(context.Background(), rpcRequest{Method: "tools/call", Params: params}, eraLegacy)
		if rpcErr != nil {
			t.Fatalf("%s: protocol error instead of a tool refusal: %s", name, rpcErr.Message)
		}
		r := res.(*toolResult)
		if !r.IsError || !strings.Contains(r.Content[0].Text, "detatch_typo") {
			t.Errorf("%s accepted or did not name the unknown key: %+v", name, r)
		}
		if len(effects) != 0 {
			t.Errorf("%s had effects before refusing: %v", name, effects)
		}
	}
	after := snapshotTree(t, root)
	if len(before) != len(after) {
		t.Fatalf("state dir changed: before=%d paths after=%d paths", len(before), len(after))
	}
	for k, v := range before {
		if after[k] != v {
			t.Fatalf("state dir changed at %s", k)
		}
	}

	for _, name := range []string{"peer_status", "peer_steer", "peer_hire", "peer_inspect"} {
		params, _ := json.Marshal(map[string]interface{}{"name": name, "arguments": json.RawMessage(validToolArgs[name])})
		effects = effects[:0]
		if _, rpcErr := srv.dispatch(context.Background(), rpcRequest{Method: "tools/call", Params: params}, eraLegacy); rpcErr != nil {
			t.Fatal(rpcErr.Message)
		}
		if len(effects) == 0 {
			t.Errorf("control: valid %s call produced no effect; the refusal check proves nothing", name)
		}
	}
	params, _ := json.Marshal(map[string]interface{}{"name": "peer_ask", "arguments": json.RawMessage(`{"seat":"codex","request":"hi","detach":true}`)})
	effects = effects[:0]
	srv.dispatch(context.Background(), rpcRequest{Method: "tools/call", Params: params}, eraLegacy)
	if len(effects) == 0 {
		t.Errorf("control: valid detached peer_ask produced no effect")
	}
}
