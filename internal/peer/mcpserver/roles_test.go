package mcpserver

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/role"
)

const definedRole = `{"name":"tester","description":"Breaks things.","persona":"Break it.","limits":{"read":"anything","write":"scratch","web":"off","net":"none","services":"none","ledger":"none","secrets":"none"}}`

func TestDefinedRolesReachTheCLIAsRoleFiles(t *testing.T) {
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	calls := panelCLI(t, srv, func(context.Context) error { return cliExit(exitAskWaitTimeout) })
	res := callTool(t, srv, "peer_ask", `{"voices":[{"seat":"codex","role":"tester"},{"seat":"codex","role":"critic"}],"define_roles":[`+definedRole+`],"request":"which design?","wait_seconds":5}`)
	if res.IsError {
		t.Fatalf("ask = %+v", res)
	}
	var d role.Definition
	if err := json.Unmarshal([]byte(definedRole), &d); err != nil {
		t.Fatal(err)
	}
	want := []string{"ask", "--voice", "codex:@tester", "--voice", "codex:@critic", "--detach", "--json", "--define-role=" + d.Text(), "--", "which design?"}
	if !reflect.DeepEqual((*calls)[0], want) {
		t.Fatalf("argv = %q\nwant   %q", (*calls)[0], want)
	}
}

func TestBadRoleArgumentsNeverReachTheCLI(t *testing.T) {
	short := strings.Replace(definedRole, `"web":"off",`, "", 1)
	for name, args := range map[string]string{
		"persona and role":     `{"voices":[{"seat":"codex","role":"critic","persona":"x"},{"seat":"gemini"}],"request":"q"}`,
		"persona as a role":    `{"voices":[{"seat":"codex","persona":"@critic"},{"seat":"gemini"}],"request":"q"}`,
		"voice role a flag":    `{"voices":[{"seat":"codex","role":"--unfenced"},{"seat":"gemini"}],"request":"q"}`,
		"role a flag":          `{"seat":"codex","role":"--unfenced","request":"q"}`,
		"limit left out":       `{"seat":"codex","role":"tester","define_roles":[` + short + `],"request":"q"}`,
		"unknown field":        `{"seat":"codex","role":"tester","define_roles":[{"name":"tester","cap":"none"}],"request":"q"}`,
		"too many definitions": `{"seat":"codex","role":"tester","define_roles":[` + strings.Repeat(definedRole+",", maxDefinedRoles) + definedRole + `],"request":"q"}`,
	} {
		srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
		calls := panelCLI(t, srv, func(context.Context) error { return nil })
		if res := callTool(t, srv, "peer_ask", args); !res.IsError {
			t.Errorf("%s: accepted", name)
		}
		if len(*calls) != 0 {
			t.Errorf("%s: reached the CLI with %q", name, *calls)
		}
	}
}
