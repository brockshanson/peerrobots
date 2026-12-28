package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver/codex"
)

const answer = "Two bugs.\n1. cart.go:42 lets a coupon be applied twice.\n2. cart.go:57 rounds the total before tax."

func main() {
	args := os.Args[1:]
	if len(args) == 0 {
		os.Exit(64)
	}
	switch args[0] {
	case "--version", "-V", "version":
		fmt.Println("codex-cli " + codex.CodexVersionMeasured())
		return
	case "login":
		fmt.Fprintln(os.Stderr, "Logged in using ChatGPT")
		return
	case "plugin":
		fmt.Println(`{"installed": []}`)
		return
	case "exec":
	default:
		os.Exit(64)
	}
	model := "gpt-5.6-terra"
	artifact := ""
	re := regexp.MustCompile(`(?m)^\s*(/\S+\.result)\s*$`)
	for i, a := range args {
		if a == "--model" && i+1 < len(args) {
			model = args[i+1]
		}
		if m := re.FindStringSubmatch(a); m != nil {
			artifact = m[1]
		}
	}
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		home = filepath.Join(os.Getenv("HOME"), ".codex")
	}
	const thread = "thread_fixture_0000000000000001"
	dir := filepath.Join(home, "sessions", "2026", "08", "22")
	_ = os.MkdirAll(dir, 0o755)
	_ = os.WriteFile(filepath.Join(dir, "rollout-2026-08-22T00-00-00-"+thread+".jsonl"),
		[]byte(fmt.Sprintf("{\"type\":\"turn_context\",\"payload\":{\"model\":%q}}\n", model)), 0o644)
	if artifact != "" {
		_ = os.WriteFile(artifact, []byte(answer+"\n"), 0o644)
	}
	time.Sleep(12 * time.Second)
	text, _ := json.Marshal(answer)
	fmt.Println(strings.Join([]string{
		`{"type":"thread.started","thread_id":"` + thread + `"}`,
		`{"type":"turn.started"}`,
		`{"type":"item.completed","item":{"type":"agent_message","text":` + string(text) + `}}`,
		`{"type":"turn.completed","usage":{"input_tokens":2841,"cached_input_tokens":2304,"output_tokens":560,"reasoning_output_tokens":448}}`,
	}, "\n"))
}
