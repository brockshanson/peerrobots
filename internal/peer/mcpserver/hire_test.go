package mcpserver

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/seats"
)

func listedTools(t *testing.T, srv *Server) []string {
	t.Helper()
	res, rpcErr := srv.dispatch(context.Background(), rpcRequest{Method: "tools/list"}, eraLegacy)
	if rpcErr != nil {
		t.Fatal(rpcErr.Message)
	}
	names := []string{}
	for _, tl := range res.(map[string]interface{})["tools"].([]tool) {
		names = append(names, tl.Name)
	}
	return names
}

func hasTool(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}

func TestHireSeatRegistryAndOpenWireSchema(t *testing.T) {
	want := seats.Default().HireNames()
	if !reflect.DeepEqual(hireSeatEnum, want) {
		t.Fatalf("peer_hire seat registry %v drifted from seat registry %v", hireSeatEnum, want)
	}
	props := peerHireTool.InputSchema.(map[string]interface{})["properties"].(map[string]interface{})
	schema := props["seat"].(map[string]interface{})
	if schema["type"] != "string" || schema["pattern"] != seatNamePattern {
		t.Fatalf("peer_hire wire schema = %#v, want string pattern %q", schema, seatNamePattern)
	}
	if _, closed := schema["enum"]; closed {
		t.Fatalf("peer_hire wire schema must not enumerate registry seats: %#v", schema)
	}
}

func TestHireOpenWireSchemaStillRejectsUnknownRegistrySeat(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.Getenv = func(k string) string {
		if k == experimentalEnv {
			return "1"
		}
		return ""
	}
	srv.cfg.HireAvailable = func() bool { return true }
	srv.cfg.RunCLI = func(context.Context, []string) ([]byte, []byte, error) {
		t.Fatal("unknown seat reached peer hire")
		return nil, nil, nil
	}
	res := srv.callHire(context.Background(), json.RawMessage(`{"seat":"fourth-seat","request":"work"}`))
	if !res.IsError || !strings.Contains(res.Content[0].Text, strings.Join(hireSeatEnum, " or ")) {
		t.Fatalf("unknown patterned seat bypassed registry validation: %+v", res)
	}
}

func TestHireIsHiddenAndRefusedWithoutOptInAndAuthority(t *testing.T) {
	for _, tc := range []struct {
		name         string
		experimental string
		available    bool
	}{{"no opt-in", "", true}, {"no authority", "1", false}, {"opt-in typo", "true", true}} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
			srv.cfg.Getenv = func(k string) string {
				if k == experimentalEnv {
					return tc.experimental
				}
				return ""
			}
			srv.cfg.HireAvailable = func() bool { return tc.available }
			srv.cfg.RunCLI = func(context.Context, []string) ([]byte, []byte, error) {
				t.Fatal("refused hire reached the CLI")
				return nil, nil, nil
			}
			if hasTool(listedTools(t, srv), peerHireTool.Name) {
				t.Fatal("peer_hire advertised without opt-in and authority")
			}
			r := srv.callHire(context.Background(), json.RawMessage(`{"seat":"codex","request":"work"}`))
			if !r.IsError || !strings.Contains(r.Content[0].Text, "not enabled") {
				t.Fatalf("hidden hire was callable: %+v", r)
			}
		})
	}
}

func TestHireRunsPlannedCLIAndReturnsItsObject(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.Getenv = func(k string) string {
		if k == experimentalEnv {
			return "1"
		}
		return ""
	}
	srv.cfg.HireAvailable = func() bool { return true }
	if !hasTool(listedTools(t, srv), peerHireTool.Name) {
		t.Fatal("peer_hire not advertised with opt-in and authority")
	}
	var got []string
	object := `{"kind":"hire_start","outcome":"%s","engagement_id":null,"requested_engagement_id":"eng_plan","plan_id":"eng_plan","bead_id":null,"reservation":"confirmed","partial":false,"members":[{"id":"eng_plan","role":"voice_0","row":"confirmed","dispatch":"%s","terminalization":"not_attempted"}],"failure":null,"warnings":[]}`
	for _, tc := range []struct {
		outcome, dispatch string
		isError           bool
	}{{"started", "spawned", false}, {"refused", "refused", true}} {
		srv.cfg.RunCLI = func(_ context.Context, args []string) ([]byte, []byte, error) {
			got = args
			return []byte(strings.NewReplacer("%s", tc.outcome).Replace(strings.Replace(object, `"dispatch":"%s"`, `"dispatch":"`+tc.dispatch+`"`, 1))), nil, nil
		}
		r := srv.callHire(context.Background(), json.RawMessage(`{"seat":"gemini","request":"-do it","voices":2,"model":"m","parent_bead_id":"pr-1"}`))
		want := []string{"hire", "--planned", "--json", "--voices", "2", "--model", "m", "--parent", "pr-1", "gemini", "--", "-do it"}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("argv %q want %q", got, want)
		}
		structured, ok := r.StructuredContent.(map[string]interface{})
		if !ok || structured["kind"] != "hire_start" || structured["outcome"] != tc.outcome || r.IsError != tc.isError {
			t.Fatalf("%s: result %+v", tc.outcome, r)
		}
		if !strings.Contains(r.Content[0].Text, "Hire eng_plan: "+tc.outcome) {
			t.Fatalf("text %q", r.Content[0].Text)
		}
		closeout := strings.Contains(r.Content[0].Text, "peer hire harvest eng_plan")
		if closeout != (tc.outcome == "started") {
			t.Fatalf("%s: close-out named=%t in %q", tc.outcome, closeout, r.Content[0].Text)
		}
	}
	for _, phrase := range []string{"No MCP tool finishes a hire", "peer hire harvest", "peer hire kill"} {
		if !strings.Contains(peerHireTool.Description, phrase) {
			t.Fatalf("peer_hire description missing %q: %s", phrase, peerHireTool.Description)
		}
	}
	for _, bad := range []string{`{"seat":"claude","request":"x"}`, `{"seat":"codex","request":""}`, `{"seat":"codex","request":"x","voices":5}`, `{"seat":"codex","request":"x","base":"main"}`} {
		if r := srv.callHire(context.Background(), json.RawMessage(bad)); !r.IsError {
			t.Fatalf("%s accepted", bad)
		}
	}
}

func TestHireRequestDashIsRefusedBeforeAnyCLICall(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	srv.cfg.Getenv = func(k string) string {
		if k == experimentalEnv {
			return "1"
		}
		return ""
	}
	srv.cfg.HireAvailable = func() bool { return true }
	srv.cfg.RunCLI = func(context.Context, []string) ([]byte, []byte, error) {
		t.Fatal("a dash request reached peer hire")
		return nil, nil, nil
	}
	result := srv.callHire(context.Background(), json.RawMessage(`{"seat":"codex","request":"-"}`))
	if !result.IsError || !strings.Contains(result.Content[0].Text, `"request" must not be "-"`) {
		t.Fatalf("dash request was not refused before CLI: %+v", result)
	}
}
