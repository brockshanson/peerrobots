// Package standin finds the program behind a version manager's stand-in, so that a project's files never choose what peer runs outside a sandbox.
package standin

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envallow"
)

const (
	// Wait bounds one question to a version manager.
	Wait       = 5 * time.Second
	maxScript  = 64 << 10
	pnpmTarget = "# cmd-shim-target="
)

var asdfExec = regexp.MustCompile(`(?m)^exec (?:"([^"\n]+)"|([^\s"][^"\n]*)) exec "([^"\n]+)" "\$@"`)

// Program follows a version manager's or pnpm's stand-in to the program it starts, because peer copies and checks what runs; it returns "" when it can't, because running the stand-in lets a project pick the program.
func Program(command, resolved string) string {
	if runtime.GOOS == "windows" {
		return resolved
	}
	name := filepath.Base(command)
	target := ""
	switch filepath.Base(resolved) {
	case "mise":
		target = askManager(resolved, name)
	case "volta-shim":
		target = askManager(filepath.Join(filepath.Dir(resolved), "volta"), name)
	default:
		var standIn bool
		if target, standIn = scriptTarget(resolved); !standIn {
			return resolved
		}
	}
	if !filepath.IsAbs(target) {
		return ""
	}
	real, err := filepath.EvalSymlinks(target)
	if err != nil || slices.Contains([]string{"mise", "volta-shim"}, filepath.Base(real)) {
		return ""
	}
	return real
}

// Command is command, or the program behind it when command is a stand-in.
func Command(command string) string {
	path, err := exec.LookPath(command)
	if err != nil {
		return command
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		return command
	}
	if real := Program(path, resolved); real != resolved {
		return real
	}
	return command
}

func scriptTarget(path string) (target string, standIn bool) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxScript {
		return "", false
	}
	script, err := os.ReadFile(path)
	if err != nil || !bytes.HasPrefix(script, []byte("#!")) {
		return "", false
	}
	if found := asdfExec.FindSubmatch(script); found != nil {
		return askManager(string(found[1])+string(found[2]), string(found[3])), true
	}
	for line := range strings.Lines(string(script)) {
		if to, ok := strings.CutPrefix(line, pnpmTarget); ok {
			target, standIn = strings.TrimSpace(to), true
		}
	}
	return target, standIn
}

// askManager runs outside every sandbox, so it stays out of the project: files there can name any program, or run commands.
func askManager(manager, name string) string {
	ctx, cancel := context.WithTimeout(context.Background(), Wait)
	defer cancel()
	cmd := exec.CommandContext(ctx, manager, "which", name)
	cmd.Env = envallow.VersionProbe(os.Environ())
	cmd.Dir, cmd.WaitDelay = envallow.ProbeDir(cmd.Path), time.Second
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
