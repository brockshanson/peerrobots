package main

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Each folder must be absolute: a host starts the server from a cwd nobody
// chose, so a relative path would mean something different on every launch.
// Whether the folder exists is checked by the server, which skips a missing
// one with a warning instead of refusing to start.
func parseMCPServeArgs(args []string) ([]string, error) {
	var allow []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		var dir string
		switch {
		case a == "--allow-workdir":
			i++
			if i >= len(args) {
				return nil, fmt.Errorf("--allow-workdir requires a folder")
			}
			dir = args[i]
		case strings.HasPrefix(a, "--allow-workdir="):
			dir = strings.TrimPrefix(a, "--allow-workdir=")
		default:
			return nil, fmt.Errorf("unrecognized argument %q (usage: peer mcp-serve [--allow-workdir <dir>]...)", a)
		}
		if dir == "" || !filepath.IsAbs(dir) {
			return nil, fmt.Errorf("--allow-workdir needs an absolute folder, got %q", dir)
		}
		allow = append(allow, filepath.Clean(dir))
	}
	return allow, nil
}
