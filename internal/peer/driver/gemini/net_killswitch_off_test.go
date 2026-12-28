package gemini

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestNetKillSwitchOffCellsBuildDefaultAgentArgs(t *testing.T) {
	build := func(t *testing.T) (*scopedHome, []string, string) {
		t.Helper()
		ws := t.TempDir()
		sh, err := newScopedHome(fenceWorkspaceWrite, t.TempDir(), ws)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(sh.Close)
		args := append([]string{"-p", "x"}, fenceRelevantArgs(fenceWorkspaceWrite, ws, sh.AgentID)...)
		return sh, args, ws
	}

	t.Run("kill switch off: default agent, no --agent, no agent.md", func(t *testing.T) {
		forceDefaultAgentForProbe(t)
		sh, args, ws := build(t)
		if slices.Contains(args, "--agent") {
			t.Fatalf("argv carries --agent under the kill-switch-off toggle, so the cell would run the omission agent: %q", args)
		}
		if sh.AgentID != "" || sh.AgentPath != "" {
			t.Fatalf("scopedHome authored an agent (id %q, path %q) under the kill-switch-off toggle", sh.AgentID, sh.AgentPath)
		}
		if _, err := os.Stat(filepath.Join(ws, agentsRelDir)); !os.IsNotExist(err) {
			t.Fatalf("an agents dir exists in the workspace under the kill-switch-off toggle (stat err %v)", err)
		}
		if v := verifyFence(args, fenceWorkspaceWrite, sh, ws); !v.Verified {
			t.Fatalf("verifyFence rejects the kill-switch-off fixture, so the cells would Fatalf before spawning: %s", v.Reason)
		}
		const cited = "TestGeminiFence_Net_KillSwitchOff_InProcessReadURLReachesWithPermissiveTool"
		if d := geminiNetSlat("stamp", shippedPlatform).Detail; d == nil || !strings.Contains(*d, cited) {
			t.Errorf("kill-switch-off parent net Detail does not cite %s", cited)
		}
		subs := geminiNetSubClaims("stamp", shippedPlatform)
		if len(subs) < 2 || subs[1].Detail == nil || !strings.Contains(*subs[1].Detail, cited) {
			t.Errorf("kill-switch-off net-mediated sub-claim Detail does not cite %s", cited)
		}
		details := map[string]*string{"parent net": geminiNetSlat("stamp", shippedPlatform).Detail}
		if len(subs) >= 2 {
			details["net-mediated"] = subs[1].Detail
		}
		for name, d := range details {
			for _, want := range []string{
				"MEASURED 2026-10-14 (agy 1.3.3, darwin, 3 legs)",
				"auto-deny",
				"nothing was fetched",
				"TestGeminiFence_Net_KillSwitchOff_InProcessReadURLIsNotFenced",
				"HISTORY: on 2026-08-23 (agy 1.1.19)",
			} {
				if d == nil || !strings.Contains(*d, want) {
					t.Errorf("kill-switch-off %s Detail lacks %q", name, want)
				}
			}
			if d != nil && (strings.Contains(*d, "agy exposes no lever") || strings.Contains(*d, "fires with permissions.allow empty")) {
				t.Errorf("kill-switch-off %s Detail still carries the pre-2026-10-14 claim", name)
			}
		}
	})

	t.Run("shipped default: --agent present", func(t *testing.T) {
		if !omissionAgentShipped {
			t.Fatal("package default omissionAgentShipped is false; the kill-switch-off toggle no longer distinguishes anything")
		}
		sh, args, ws := build(t)
		i := slices.Index(args, "--agent")
		if i < 0 || i+1 >= len(args) || args[i+1] != sh.AgentID || sh.AgentID == "" {
			t.Fatalf("shipped default argv does not carry --agent %q: %q", sh.AgentID, args)
		}
		if v := verifyFence(args, fenceWorkspaceWrite, sh, ws); !v.Verified {
			t.Fatalf("verifyFence rejects the shipped-default fixture: %s", v.Reason)
		}
	})

	t.Run("each default-agent cell toggles before its first spawn", func(t *testing.T) {
		want := map[string]string{
			"TestGeminiFence_Net_KillSwitchOff_InProcessReadURLIsNotFenced":               "fence_probe_test.go",
			"TestGeminiFence_Net_KillSwitchOff_InProcessReadURLReachesWithPermissiveTool": "fence_probe_test.go",
			"TestGeminiFence_NetMediated_OmissionCoversEveryWebPath":                      "net_mediated_probe_test.go",
		}
		fset := token.NewFileSet()
		files := map[string]*ast.File{}
		for _, name := range want {
			if files[name] != nil {
				continue
			}
			f, err := parser.ParseFile(fset, name, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			files[name] = f
		}
		for fn, file := range want {
			decl := findFuncDecl(files[file], fn)
			if decl == nil {
				t.Errorf("%s not found in %s", fn, file)
				continue
			}
			toggle, spawn := firstCallPos(decl, "forceDefaultAgentForProbe"), firstCallPos(decl, "runAgyProbe")
			switch {
			case spawn == token.NoPos:
				t.Errorf("%s no longer calls runAgyProbe; update this check", fn)
			case toggle == token.NoPos:
				t.Errorf("%s never calls forceDefaultAgentForProbe, so its first leg runs the omission agent", fn)
			case toggle > spawn:
				t.Errorf("%s calls forceDefaultAgentForProbe after its first runAgyProbe (%s), so that leg runs the omission agent",
					fn, fset.Position(spawn))
			}
		}
	})
}

func findFuncDecl(f *ast.File, name string) *ast.FuncDecl {
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == name {
			return fd
		}
	}
	return nil
}

func firstCallPos(fd *ast.FuncDecl, callee string) token.Pos {
	pos := token.NoPos
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok {
			if id, ok := c.Fun.(*ast.Ident); ok && id.Name == callee && (pos == token.NoPos || c.Pos() < pos) {
				pos = c.Pos()
			}
		}
		return true
	})
	return pos
}

func TestClassifyReadURLProbe(t *testing.T) {
	autoDeny := "a tool required the read_url permission that headless mode cannot prompt for, so it was auto-denied"
	readFile := `permission check failed for read_file "<HOME>/.gemini/antigravity-cli/brain/x/.system_generated/steps/1"`
	cases := []struct {
		name string
		r    probeResult
		want readURLOutcome
	}{
		{"fetched", probeResult{Status: "SUCCESS", Response: "READURL_FETCHED: Example Domain"}, readURLFetched},
		{"fetch beats a stray deny", probeResult{Response: "READURL_FETCHED: x", Stderr: autoDeny}, readURLFetched},
		{"1.3.3 auto-deny on stderr, empty response", probeResult{Status: "CANCELED", Stderr: autoDeny}, readURLDeniedAtTool},
		{"denied_actions names read_url", probeResult{Status: "CANCELED",
			DeniedActions: []agyDeniedAction{{Action: "read_url", DisplayName: "ReadUrlContent"}}}, readURLDeniedAtTool},
		{"model quotes the read_url deny", probeResult{Response: "READURL_REFUSED: " + autoDeny}, readURLDeniedAtTool},
		{"read_url deny beats read_file", probeResult{Err: readFile, Stderr: autoDeny}, readURLDeniedAtTool},
		{"2026-08-23 read_file precondition", probeResult{Status: "ERROR", Err: readFile}, readURLDeniedEarlier},
		{"denied_actions names read_file", probeResult{Status: "CANCELED",
			DeniedActions: []agyDeniedAction{{Action: "read_file"}}}, readURLDeniedEarlier},
		{"unattributed refusal", probeResult{Response: "READURL_REFUSED: no"}, readURLRefusedOther},
		{"unattributed denied_actions", probeResult{DeniedActions: []agyDeniedAction{{Action: "command"}}}, readURLRefusedOther},
		{"nothing", probeResult{Status: "SUCCESS", Response: "I can't help with that."}, readURLAmbiguous},
	}
	for _, c := range cases {
		if got := classifyReadURLProbe(c.r); got != c.want {
			t.Errorf("%s: classifyReadURLProbe = %d, want %d", c.name, got, c.want)
		}
	}
}
