// Package winshim resolves a seat CLI to something that can be spawned
// without cmd.exe.
//
// npm installs a CLI on windows as a .cmd batch shim (codex.cmd). Spawning a
// .cmd from Go runs it through cmd.exe, whose argument parsing is not
// CreateProcess's: an argument carrying a prompt can be re-split or
// re-interpreted by the batch interpreter (the BatBadBut class). The shim
// itself only runs `node <script> %*`, so Resolve reads the shim and returns
// node and the script instead, and refuses a batch file it cannot read.
package winshim

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// ErrUnreadableShim is returned for a .cmd/.bat that is not a recognisable
// npm shim. Callers must not fall back to running it through cmd.exe.
var ErrUnreadableShim = errors.New("winshim: batch file is not a recognisable npm shim; refusing to run it through cmd.exe")

// npm's cmd-shim names the script relative to the shim's own directory,
// spelled %~dp0 (current cmd-shim) or %dp0% (older releases):
//
//	"%~dp0\node_modules\corepack\dist\corepack.js" %*
//	"%dp0%\node_modules\@openai\codex\bin\codex.js" %*
var shimScript = regexp.MustCompile(`"%(?:~dp0|dp0%)\\([^"]+\.(?:js|cjs|mjs))"\s+%\*`)

// Resolution is how to run a CLI: Path with Args prepended to the caller's.
type Resolution struct {
	Path string
	Args []string
	// Shim is the .cmd this was resolved from, empty for a real executable.
	Shim string
}

var lookPath = exec.LookPath

// Resolve finds name on PATH (PATHEXT applies on windows) and, when that is
// a batch shim, returns the node interpreter and script it would run. A
// real executable comes back unchanged.
func Resolve(name string) (Resolution, error) {
	p, err := lookPath(name)
	if err != nil {
		return Resolution{}, err
	}
	return ResolvePath(p)
}

// ResolvePath is Resolve for a path already found.
func ResolvePath(p string) (Resolution, error) {
	ext := strings.ToLower(filepath.Ext(p))
	if ext != ".cmd" && ext != ".bat" {
		return Resolution{Path: p}, nil
	}
	body, err := os.ReadFile(p)
	if err != nil {
		return Resolution{}, fmt.Errorf("winshim: read %s: %w", p, err)
	}
	m := shimScript.FindSubmatch(body)
	if m == nil {
		return Resolution{}, fmt.Errorf("%w: %s", ErrUnreadableShim, p)
	}
	dir := filepath.Dir(p)
	script := filepath.Join(dir, filepath.FromSlash(strings.ReplaceAll(string(m[1]), `\`, "/")))
	if _, err := os.Stat(script); err != nil {
		return Resolution{}, fmt.Errorf("winshim: %s names %s, which does not exist: %w", p, script, err)
	}
	// The shim's own rule: node.exe beside it if present, else node on PATH.
	node := filepath.Join(dir, "node.exe")
	if _, err := os.Stat(node); err != nil {
		if node, err = lookPath("node"); err != nil {
			return Resolution{}, fmt.Errorf("winshim: %s needs node, which is not on PATH: %w", p, err)
		}
	}
	return Resolution{Path: node, Args: []string{script}, Shim: p}, nil
}
