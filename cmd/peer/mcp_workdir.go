package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/role"
)

// Each folder must be absolute: a host starts the server from a cwd nobody
// chose, so a relative path would mean something different on every launch.
// Whether the folder exists is checked by the server, which skips a missing
// one with a warning instead of refusing to start.
func parseMCPServeArgs(args []string) (allow []string, limits string, err error) {
	fail := func(format string, a ...any) ([]string, string, error) { return nil, "", fmt.Errorf(format, a...) }
	for i := 0; i < len(args); i++ {
		name, value, inline := strings.Cut(args[i], "=")
		if name != "--allow-workdir" && name != "--limits" {
			return fail("unrecognized argument %q (usage: peer mcp-serve [--allow-workdir <dir>]... [--limits <file>])", args[i])
		}
		if !inline {
			i++
			if i >= len(args) {
				return fail("%s requires a path", name)
			}
			value = args[i]
		}
		if value == "" || !filepath.IsAbs(value) {
			return fail("%s needs an absolute path, got %q", name, value)
		}
		if name == "--allow-workdir" {
			allow = append(allow, filepath.Clean(value))
			continue
		}
		if limits != "" {
			return fail("--limits may be given only once")
		}
		limits = filepath.Clean(value)
	}
	return allow, limits, nil
}

func setServerLimits(path string) (role.Limits, error) {
	caller, err := role.CallerFrom(os.Getenv)
	if err != nil {
		return nil, err
	}
	if path != "" {
		stated, err := role.LoadLimits(path)
		if err != nil {
			return nil, err
		}
		caller.Limits = role.Narrower(caller.Limits, stated)
	}
	if caller.Limits == nil {
		return nil, nil
	}
	return caller.Limits, os.Setenv(role.EnvCallerLimits, caller.Limits.ForEnv())
}
