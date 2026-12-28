package outerfence

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
)

//go:embed codex_commands.sb
var codexCommandRules string

//go:embed codex_main.sb
var codexMainProfile []byte

const readAnythingRules = `(allow file-read-data)
(deny file-read-data (regex #"^/dev/ttys"))
(allow file-read-data (require-all (regex #"^/dev/ttys[0-9]+$") (extension "com.apple.sandbox.pty")))
(deny file-read-data (subpath "/System/Volumes/Data"))
`

const readOnlyRules = `(deny file-write* (subpath (param "WORKTREE")))
`

type CommandServer struct {
	ReadOnly, ReadAnything bool
}

func (c *CommandServer) rules() string {
	if c == nil {
		return ""
	}
	rules := codexCommandRules
	if c.ReadAnything {
		rules += readAnythingRules
	}
	if c.ReadOnly {
		rules += readOnlyRules
	}
	return rules
}

type CodexMain struct {
	Program, Helper, Worktree, UserHome, CodexHome, SignIn string
	Linked                                                 []string
}

func (m CodexMain) Wrap(dir string) ([]string, error) {
	path := filepath.Join(dir, "codex_main.sb")
	profile := string(codexMainProfile)
	for i := range m.Linked {
		profile += fmt.Sprintf("(allow file-read-data file-read-metadata (literal (param \"LINKED_%d\")))\n", i)
	}
	if err := os.WriteFile(path, []byte(profile), 0o600); err != nil {
		return nil, fmt.Errorf("write the fence around codex: %w", err)
	}
	return m.argv(path), nil
}

func (m CodexMain) argv(profile string) []string {
	args := []string{
		"-f", profile,
		"-D", "PROGRAM=" + m.Program,
		"-D", "HELPER=" + m.Helper,
		"-D", "WORKTREE=" + m.Worktree,
		"-D", "USER_HOME=" + m.UserHome,
		"-D", "CODEX_HOME=" + m.CodexHome,
		"-D", "SIGN_IN=" + m.SignIn,
	}
	for i, file := range m.Linked {
		args = append(args, "-D", fmt.Sprintf("LINKED_%d=%s", i, file))
	}
	return append(args, m.Program)
}
