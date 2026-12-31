package sitepipe

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
)

const (
	hookVerb  = "__site-hook"
	openVerb  = "__site-open"
	carryVerb = "__site-carry"

	forCodex = "codex"
	forAgy   = "agy"

	hookSeconds = 20
)

var pipeName = regexp.MustCompile(`^peer-sites-[A-Z2-7]{26}$`)

func (j *Job) CodexArgs() ([]string, error) {
	command, err := j.hookCommand(forCodex)
	if err != nil {
		return nil, err
	}
	handler := map[string]any{"type": "command", "command": command, "timeout": hookSeconds, "async": false}
	identity, err := json.Marshal(map[string]any{"event_name": "pre_tool_use", "matcher": "^Bash$", "hooks": []any{handler}})
	if err != nil {
		return nil, err
	}
	trust := fmt.Sprintf(`{enabled=true,trusted_hash="sha256:%x"}`, sha256.Sum256(identity))
	return []string{
		"-c", "features.hooks=true",
		"-c", fmt.Sprintf(`hooks.PreToolUse=[{matcher="^Bash$",hooks=[{type="command",command=%s,timeout=%d}]}]`, quoteTOML(command), hookSeconds),
		"-c", fmt.Sprintf(`hooks.state={%s=%s}`, quoteTOML(codexFlagsFile+":pre_tool_use:0:0"), trust),
	}, nil
}

func (j *Job) AgyHooks() ([]byte, error) {
	command, err := j.hookCommand(forAgy)
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"peer-sites": map[string]any{"PreToolUse": []any{map[string]any{
		"matcher": "^run_command$",
		"hooks":   []any{map[string]any{"type": "command", "command": command, "timeout": hookSeconds}},
	}}}})
}

func quoteTOML(s string) string {
	text, _ := json.Marshal(s)
	return string(text)
}

func RunHelper(args []string) (code int, ran bool) {
	if len(args) == 0 {
		return 0, false
	}
	var err error
	switch {
	case args[0] == hookVerb && len(args) == 3 && pipeName.MatchString(args[2]):
		var self string
		if self, err = os.Executable(); err == nil {
			err = errors.Join(rewrite(os.Stdin, os.Stdout, args[1], self, args[2]), announce(args[2]))
		}
	case args[0] == openVerb && len(args) == 3 && pipeName.MatchString(args[1]):
		err = openLocal(os.Stdout, args[1], args[2])
	case args[0] == carryVerb && len(args) == 3 && pipeName.MatchString(args[1]):
		err = carryFor(os.Stdout, args[1], args[2])
	default:
		return 0, false
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "peer: this command has no sites:", err)
		return 1, true
	}
	return 0, true
}

func rewrite(in io.Reader, out io.Writer, seat, self, pipe string) error {
	var call struct {
		Codex struct {
			Command string `json:"command"`
		} `json:"tool_input"`
		Agy struct {
			Args struct {
				CommandLine   string
				BypassSandbox bool
			} `json:"args"`
		} `json:"toolCall"`
	}
	if err := json.NewDecoder(in).Decode(&call); err != nil {
		return err
	}
	var answer any
	switch seat {
	case forCodex:
		changed, err := withSites(call.Codex.Command, self, pipe)
		output := map[string]any{"hookEventName": "PreToolUse", "permissionDecision": "allow", "updatedInput": map[string]any{"command": changed}}
		if err != nil {
			output = map[string]any{"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": err.Error()}
		}
		answer = map[string]any{"hookSpecificOutput": output}
	case forAgy:
		changed, err := withSites(call.Agy.Args.CommandLine, self, pipe)
		switch {
		case call.Agy.Args.BypassSandbox:
			answer = struct{}{}
		case err != nil:
			answer = map[string]any{"decision": "deny", "reason": err.Error()}
		default:
			answer = map[string]any{"overwrite": map[string]any{"CommandLine": changed}}
		}
	default:
		return errors.New("unknown agent " + seat)
	}
	e := json.NewEncoder(out)
	e.SetEscapeHTML(false)
	return e.Encode(answer)
}

const onlyPowerShell = "This-job-has-named-sites-so-run-its-commands-in-PowerShell"

func withSites(command, self, pipe string) (string, error) {
	at, err := firstLine(command)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(command[at:]) == "" {
		return command, nil
	}
	line := "('').'" + onlyPowerShell + "';"
	if at > 0 {
		line = ";"
	}
	return command[:at] + line + "$ProgressPreference='SilentlyContinue';$env:NO_PROXY=$null;" +
		"if($env:HTTPS_PROXY=& '" + strings.ReplaceAll(self, "'", "''") + "' " + openVerb + " " + pipe + " $PID){" +
		"$env:HTTP_PROXY=$env:HTTPS_PROXY;[Net.WebRequest]::DefaultWebProxy=[Net.WebProxy]::new($env:HTTPS_PROXY)};" + command[at:], nil
}
