package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
	"time"
)

type liveRosterProbe struct {
	tools      []string
	mcpServers json.RawMessage
	hookStarts int
}

func TestStrictMCPConfig_RosterProbe(t *testing.T) {
	requireClaudeProbeEnv(t)

	control := runLiveRosterProbe(t, false)
	if mcpToolCount(control.tools) == 0 {
		t.Skip("claude roster probe skipped: control has no configured MCP tools, so this host cannot test --strict-mcp-config")
	}

	strict := runLiveRosterProbe(t, true)
	if got := mcpToolCount(strict.tools); got != 0 {
		t.Fatalf("--strict-mcp-config roster has %d MCP tools, want 0; tools=%q", got, strict.tools)
	}
	if got := bytes.TrimSpace(strict.mcpServers); !bytes.Equal(got, []byte("[]")) {
		t.Fatalf("--strict-mcp-config mcp_servers = %s, want []", got)
	}
}

func TestStrictMCPConfig_HookProbe(t *testing.T) {
	requireClaudeProbeEnv(t)

	control := runLiveRosterProbe(t, false)
	if control.hookStarts == 0 {
		t.Skip("claude hook probe skipped: control has no SessionStart hooks, so this host cannot test the hook channel")
	}

	strict := runLiveRosterProbe(t, true)
	if strict.hookStarts != 0 {
		t.Fatalf("the shipped closure (%s) ran %d SessionStart hooks; want 0 — --restricted is what ledger: enforced rests on (control had %d)",
			toolClosureDescription(), strict.hookStarts, control.hookStarts)
	}
}

func runLiveRosterProbe(t *testing.T, strict bool) liveRosterProbe {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	args := []string{
		"--print",
		"--model", "haiku",
		"--output-format", "stream-json",
		"--verbose",
	}
	if strict {
		args = append(args, toolClosureArgs()...)
	}
	args = append(args, "ok")

	output, runErr := exec.CommandContext(ctx, "claude", args...).CombinedOutput()
	probe, found := parseLiveRosterProbe(output)
	if !found {
		t.Fatalf("claude roster probe produced no system/init record (strict=%t, err=%v):\n%s", strict, runErr, output)
	}
	if runErr != nil {
		t.Logf("claude roster probe exited after publishing init (strict=%t): %v", strict, runErr)
	}
	return probe
}

func parseLiveRosterProbe(output []byte) (liveRosterProbe, bool) {
	var probe liveRosterProbe
	var foundInit bool

	scanner := bufio.NewScanner(bytes.NewReader(output))
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if strings.Contains(string(line), `"hook_started"`) {
			probe.hookStarts++
		}

		var record struct {
			Type       string          `json:"type"`
			Subtype    string          `json:"subtype"`
			Tools      []string        `json:"tools"`
			MCPServers json.RawMessage `json:"mcp_servers"`
		}
		if err := json.Unmarshal(line, &record); err != nil {
			continue
		}
		if record.Type == "system" && record.Subtype == "init" {
			probe.tools = record.Tools
			probe.mcpServers = record.MCPServers
			foundInit = true
		}
	}
	return probe, foundInit
}

func mcpToolCount(tools []string) int {
	count := 0
	for _, tool := range tools {
		if strings.HasPrefix(tool, "mcp__") {
			count++
		}
	}
	return count
}
