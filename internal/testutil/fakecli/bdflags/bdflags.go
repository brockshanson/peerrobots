package bdflags

import (
	"fmt"
	"slices"
	"strings"
)

var takesValue = map[string]map[string]bool{
	"context":      {},
	"show":         {},
	"create":       {"--title": true, "--type": true, "--description": true},
	"update":       {"--claim": false, "--status": true, "--assignee": true},
	"close":        {"-r": true},
	"comments add": {},
	"dep add":      {},
}

func Check(args []string) error {
	if len(args) > 1 && args[0] == "-C" {
		args = args[2:]
	}
	if len(args) == 0 {
		return fmt.Errorf("no bd command")
	}
	command, rest := args[0], args[1:]
	if slices.Contains([]string{"comments", "dep"}, command) && len(rest) > 0 {
		command, rest = command+" "+rest[0], rest[1:]
	}
	flags, known := takesValue[command]
	if !known {
		return fmt.Errorf("unknown command: %s", command)
	}
	for i := 0; i < len(rest); i++ {
		if rest[i] == "--" {
			return nil
		}
		if !strings.HasPrefix(rest[i], "-") || rest[i] == "--json" {
			continue
		}
		name, _, joined := strings.Cut(rest[i], "=")
		value, known := flags[name]
		if name == "--actor" {
			value, known = true, true
		}
		if !known {
			return fmt.Errorf("unknown flag: %s", name)
		}
		if value && !joined {
			i++
		}
	}
	return nil
}
