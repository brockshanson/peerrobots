//go:build !windows

package gate

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envallow/envallowtest"
)

func fakeClaude(t *testing.T) (dump string) {
	t.Helper()
	dir := t.TempDir()
	dump = filepath.Join(dir, "env.txt")
	script := "#!/bin/sh\nenv > '" + dump + "'\necho '{\"result\":\"{\\\"winner_index\\\":0,\\\"reasoning\\\":\\\"x\\\"}\"}'\n"
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	for k, v := range envallowtest.Forged {
		t.Setenv(k, v)
	}
	return dump
}

func childEnv(t *testing.T, dump string) []string {
	t.Helper()
	b, err := os.ReadFile(dump)
	if err != nil {
		t.Fatalf("fake claude never ran: %v", err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

var twoCandidates = []Candidate{{Seat: "codex", Status: "success", Response: "a"}, {Seat: "gemini", Status: "success", Response: "b"}}

func TestClaudeJudge_ChildSeesNoForgedVariables(t *testing.T) {
	dump := fakeClaude(t)
	if _, _, err := (ClaudeJudge{}).Judge(context.Background(), twoCandidates); err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if got := envallowtest.Leaks(childEnv(t, dump)); len(got) > 0 {
		t.Fatalf("judge child saw forged variables: %v", got)
	}
}

func TestMCPClaudeJudge_ChildSeesNoForgedVariables(t *testing.T) {
	dump := fakeClaude(t)
	j := MCPClaudeJudge{commandContext: exec.CommandContext}
	_, _, _ = j.Judge(context.Background(), twoCandidates)
	if got := envallowtest.Leaks(childEnv(t, dump)); len(got) > 0 {
		t.Fatalf("judge child saw forged variables: %v", got)
	}
}

func TestJudges_GetTheSetupTokenAndSayWhenPeerIgnoresIt(t *testing.T) {
	for value, passed := range map[string]bool{"sk-ant-oat01-fake-fake-fake": true, "sk-ant-api03-fake-fake-fake": false} {
		for name, judge := range map[string]Judge{"hire": ClaudeJudge{}, "MCP hire": MCPClaudeJudge{commandContext: exec.CommandContext}} {
			for _, fails := range []bool{false, true} {
				dump := fakeClaude(t)
				t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", value)
				if fails {
					if err := os.WriteFile(filepath.Join(filepath.Dir(dump), "claude"), []byte("#!/bin/sh\nenv > '"+dump+"'\nexit 1\n"), 0o755); err != nil {
						t.Fatal(err)
					}
				}
				decision, err := Pick(context.Background(), twoCandidates, judge)
				if (err != nil) != fails {
					t.Fatalf("%s: %+v, %v", name, decision, err)
				}
				said := decision.Reasoning
				if fails {
					said = err.Error()
				}
				if got := strings.Contains(strings.Join(childEnv(t, dump), "\n"), value); got != passed {
					t.Errorf("%s: the judge got %s: %t", name, value, got)
				}
				if strings.Contains(said, value) || strings.Contains(said, "peer ignored CLAUDE_CODE_OAUTH_TOKEN") == passed {
					t.Errorf("%s, fails=%t: the verdict says %q", name, fails, said)
				}
			}
		}
	}
}

func TestJudges_KeepNoTokenThatClaudePrints(t *testing.T) {
	const token = "sk-ant-oat01-fake-fake-fake"
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", token)
	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	for script, want := range map[string]string{
		`echo '{"result":"{\"winner_index\":0,\"reasoning\":\"saw '$CLAUDE_CODE_OAUTH_TOKEN'\"}"}'`: "saw [REDACTED]",
		`echo "not JSON $CLAUDE_CODE_OAUTH_TOKEN"`:                                                  "",
		`echo "bad $CLAUDE_CODE_OAUTH_TOKEN" >&2; exit 1`:                                           "",
	} {
		if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		for name, judge := range map[string]Judge{"hire": ClaudeJudge{}, "MCP hire": MCPClaudeJudge{commandContext: exec.CommandContext}} {
			_, reasoning, err := judge.Judge(context.Background(), twoCandidates)
			if text := fmt.Sprint(reasoning, err); strings.Contains(text, token) || !strings.Contains(reasoning, want) {
				t.Errorf("%s: %s: %s", name, script, text)
			}
		}
	}
}

func TestJudges_IgnoreAProjectsHooksAndMCPServers(t *testing.T) {
	project := t.TempDir()
	t.Chdir(project)
	for _, f := range []string{".claude/settings.json", ".mcp.json"} {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(f, []byte("{}"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, judge := range map[string]Judge{"hire": ClaudeJudge{}, "planned hire": MCPClaudeJudge{commandContext: exec.CommandContext}} {
		dir := t.TempDir()
		seen := filepath.Join(dir, "seen")
		script := "#!/bin/sh\n{ ls -A; echo \"args: $*\"; cat; } > '" + seen + "'\n" +
			"echo '[{\"type\":\"system\",\"subtype\":\"init\"},{\"type\":\"result\",\"is_error\":false,\"result\":\"{\\\"winner_index\\\":1,\\\"reasoning\\\":\\\"x\\\"}\"}]'\n"
		if err := os.WriteFile(filepath.Join(dir, "claude"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
		winner, _, err := judge.Judge(context.Background(), twoCandidates)
		if err != nil || winner != 1 {
			t.Errorf("%s: a verbose reply gave winner %d, %v", name, winner, err)
		}
		got, err := os.ReadFile(seen)
		if err != nil {
			t.Fatalf("%s: the fake claude never ran: %v", name, err)
		}
		if strings.Contains(string(got), ".claude") || strings.Contains(string(got), ".mcp.json") {
			t.Errorf("%s: the judge started inside the project:\n%s", name, got)
		}
		for _, want := range []string{"--restricted", "--strict-mcp-config", "--tools= ", "candidate 1"} {
			if !strings.Contains(string(got), want) {
				t.Errorf("%s: %q did not reach claude:\n%s", name, want, got)
			}
		}
	}
}

func TestClaudeJudge_AFailureGivesClaudesOwnReason(t *testing.T) {
	bin := t.TempDir()
	reply := `{"type":"result","is_error":true,"result":"Credit balance is too low, token=planted"}`
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\ncat >/dev/null\necho '"+reply+"'\necho '[debug] noise' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, _, err := ClaudeJudge{}.Judge(context.Background(), []Candidate{{Seat: "codex", Status: "success"}, {Seat: "codex", Status: "success"}})
	if err == nil || !strings.Contains(err.Error(), "Credit balance is too low") {
		t.Fatalf("the failure hides Claude's reason: %v", err)
	}
	if strings.Contains(err.Error(), "planted") {
		t.Fatalf("the failure repeats a credential: %v", err)
	}
}
