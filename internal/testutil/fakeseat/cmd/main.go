// Command cmd plays a vendor's CLI in the seat matrix. It is as strict as the
// real one where a lenient fake has hidden a bug: it refuses an option that the
// recorded help does not list, reads a dash as an option, and can continue a
// session only if the files it kept in its home are still there.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/testutil/fakeseat/script"
)

var (
	seat    string
	version string
	options string
	answer  string
)

func die(code int, format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(code)
}

var play script.Script

func emit(v any) {
	raw, _ := json.Marshal(v)
	if play.End == "cut" && strings.Contains(string(raw), "usage") {
		os.Stdout.Write(raw[:len(raw)/2])
		os.Exit(0)
	}
	fmt.Println(string(raw))
	if play.Junk && seat != "gemini" {
		fmt.Printf("{\"type\":\"new.event.%d\",\"data\":{}}\n", len(raw))
	}
}

type object = map[string]any

func home(override, rel string) string {
	if dir := os.Getenv(override); override != "" && dir != "" {
		return dir
	}
	return filepath.Join(os.Getenv("HOME"), rel)
}

func sessionFile(id string) string {
	switch seat {
	case "codex":
		return filepath.Join(home("CODEX_HOME", ".codex"), "sessions", "rollout-"+id+".jsonl")
	case "claude":
		return filepath.Join(home("CLAUDE_CONFIG_DIR", ".claude"), "projects", "fixture", id+".jsonl")
	case "copilot":
		return filepath.Join(home("COPILOT_HOME", ".copilot"), "session-state", id, "events.jsonl")
	}
	return filepath.Join(home("", ".gemini"), "antigravity-cli", "conversations", id+".db")
}

func parse(args []string) (map[string]string, []string) {
	known := map[string]bool{}
	for _, name := range strings.Fields(options) {
		known[name] = true
	}
	set, rest := map[string]string{}, []string{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return set, append(rest, args[i+1:]...)
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			rest = append(rest, arg)
			continue
		}
		name, value, joined := strings.Cut(arg, "=")
		if strings.HasPrefix(name, "--") && len(known) > 0 && !known[name] {
			die(2, "error: unknown option '%s'", name)
		}
		if !joined && i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") && takesValue[seat+" "+name] {
			i++
			value = args[i]
		}
		if !joined && value == "" && textOption[seat+" "+name] {
			if seat != "gemini" || i+1 >= len(args) {
				die(2, "error: option '%s' argument missing", name)
			}
			i++
			value = args[i]
		}
		set[name] = value
	}
	return set, rest
}

var textOption = map[string]bool{"copilot -p": true, "copilot --prompt": true, "gemini -p": true}

var takesValue = map[string]bool{
	"codex -c": true, "codex -C": true, "codex -m": true, "codex -s": true, "codex --cd": true, "codex --model": true, "codex --sandbox": true, "codex --add-dir": true, "codex --config": true, "codex -o": true, "codex --disable": true, "codex --enable": true,
	"claude --resume": true, "claude --model": true, "claude --output-format": true, "claude --tools": true, "claude --settings": true, "claude --setting-sources": true, "claude --mcp-config": true, "claude --permission-mode": true, "claude --add-dir": true, "claude --effort": true,
	"gemini -p": true, "gemini --model": true, "gemini --conversation": true, "gemini --output-format": true, "gemini --log-file": true, "gemini --print-timeout": true, "gemini --add-dir": true, "gemini --agent": true, "gemini --effort": true,
	"copilot -p": true, "copilot --prompt": true, "copilot --model": true, "copilot -C": true, "copilot --output-format": true, "copilot --log-level": true, "copilot --log-dir": true, "copilot --add-dir": true, "copilot --effort": true, "copilot --stream": true,
}

func main() {
	args := os.Args[1:]
	line := strings.Join(args, " ")
	switch {
	case line == "--version" || line == "version":
		fmt.Println(version)
		return
	case seat == "codex" && line == "login status":
		fmt.Println("Logged in using ChatGPT")
		return
	case seat == "claude" && line == "auth status":
		emit(object{"loggedIn": true, "authMethod": "claude.ai", "apiProvider": "firstParty"})
		return
	case strings.Contains(" "+line+" ", " --help "):
		fmt.Println(strings.ReplaceAll(options, " ", "\n"))
		return
	}
	set, rest := parse(args)
	brief, resume := strings.Join(rest, "\n"), ""
	switch seat {
	case "codex":
		if len(rest) == 0 || rest[0] != "exec" {
			die(64, "fake codex has no reply to: %s", line)
		}
		if len(rest) > 2 && rest[1] == "resume" {
			resume = rest[2]
		}
	case "claude":
		resume = set["--resume"]
	case "gemini":
		brief, resume = set["-p"], set["--conversation"]
	case "copilot":
		brief, resume = set["--prompt"]+set["-p"], set["--resume"]
	}
	if brief == "" {
		die(64, "fake %s got no request: %s", seat, line)
	}
	id, turn := "13e7fa28-ffc1-4c55-a280-024c3f9790bb", 1
	if resume != "" {
		if _, err := os.Stat(sessionFile(resume)); err != nil {
			die(1, "Error: No session matched '%s'.", resume)
		}
		id, turn = resume, 2
	}
	file := sessionFile(id)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		die(1, "keep session: %v", err)
	}
	if err := os.WriteFile(file, []byte(fmt.Sprintf("{\"turn\":%d}\n", turn)), 0o600); err != nil {
		die(1, "keep session: %v", err)
	}
	if strings.Contains(brief, "MATRIX-EDIT") {
		edit(turn)
	}
	text := fmt.Sprintf("%s turn %d", answer, turn)
	if _, paths, ok := strings.Cut(brief, "MATRIX-READ "); ok {
		text = looked(paths)
	}
	if found, ok := script.Find(brief, seat); ok {
		play, text = found, found.Text
		if play.Loud {
			fmt.Fprint(os.Stderr, strings.Repeat("a warning from the vendor\n", 20000))
		}
		time.Sleep(play.Delay)
		switch play.End {
		case "exit":
			die(1, "the provider is overloaded")
		case "kill":
			self, _ := os.FindProcess(os.Getpid())
			_ = self.Kill()
			time.Sleep(time.Second)
		case "silent":
			os.Exit(0)
		}
	}
	for _, line := range strings.Split(brief, "\n") {
		if path := strings.TrimSpace(line); filepath.IsAbs(path) && strings.HasSuffix(path, ".result") {
			if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
				die(1, "answer file: %v", err)
			}
		}
	}
	reply(id, text, set)
	if play.End == "exit-after" {
		die(1, "lost the connection")
	}
}

func looked(paths string) string {
	paths, _, _ = strings.Cut(paths, "\n")
	var out []string
	for _, path := range strings.Split(paths, "|") {
		state := "closed"
		if raw, err := os.ReadFile(path); err == nil && len(raw) > 0 {
			state = "open"
		}
		out = append(out, filepath.Base(path)+" is "+state)
	}
	return strings.Join(out, "\n")
}

func edit(turn int) {
	if err := os.WriteFile("matrix.txt", []byte(fmt.Sprintf("turn %d\n", turn)), 0o644); err != nil {
		die(1, "edit: %v", err)
	}
	if out, err := exec.Command("git", "status", "--porcelain").CombinedOutput(); err != nil {
		die(1, "git status in the job's folder: %v: %s", err, out)
	}
}

func reply(id, text string, set map[string]string) {
	switch seat {
	case "codex":
		emit(object{"type": "thread.started", "thread_id": id})
		emit(object{"type": "turn.started"})
		emit(object{"type": "item.completed", "item": object{"id": "item_0", "type": "agent_message", "text": text}})
		emit(object{"type": "turn.completed", "usage": object{"input_tokens": 10, "cached_input_tokens": 0, "output_tokens": 2, "reasoning_output_tokens": 0}})
	case "claude":
		model := set["--model"]
		tools := []string{}
		for _, name := range strings.Split(set["--tools"], ",") {
			if name != "" {
				tools = append(tools, name)
			}
		}
		emit(object{"type": "system", "subtype": "init", "cwd": ".", "session_id": id, "tools": tools, "mcp_servers": []string{}, "model": model, "permissionMode": "default", "apiKeySource": "none", "claude_code_version": strings.Fields(version)[0]})
		usage := object{"input_tokens": 10, "output_tokens": 2, "cache_creation_input_tokens": 0, "cache_read_input_tokens": 0}
		emit(object{"type": "assistant", "session_id": id, "message": object{"id": "msg_1", "type": "message", "role": "assistant", "model": model, "content": []object{{"type": "text", "text": text}}, "usage": usage}})
		emit(object{"type": "result", "subtype": "success", "is_error": false, "num_turns": 1, "result": text, "session_id": id, "total_cost_usd": 0, "usage": usage, "modelUsage": object{model: object{"inputTokens": 10, "outputTokens": 2}}, "permission_denials": []string{}})
	case "gemini":
		emit(object{"conversation_id": id, "status": "SUCCESS", "response": text, "duration_seconds": 1, "num_turns": 1, "usage": object{"input_tokens": 10, "output_tokens": 2, "thinking_tokens": 0, "cache_read_tokens": 0, "total_tokens": 12}})
	case "copilot":
		emit(object{"type": "session.start", "data": object{"sessionId": id}})
		emit(object{"type": "assistant.message", "data": object{"messageId": "m1", "model": "mai-code-2-flash", "content": text, "toolRequests": []string{}, "outputTokens": 2}})
		emit(object{"type": "assistant.turn_end", "data": object{"turnId": "0"}})
		emit(object{"type": "result", "timestamp": "2026-12-06T08:14:05.689Z", "sessionId": id, "exitCode": 0, "usage": object{"premiumRequests": 0}})
	}
}
