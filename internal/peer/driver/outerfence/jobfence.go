package outerfence

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

//go:embed gemini_job.sb
var darwinJobProfile []byte

// JobPaths are the places one fenced job may use, beside macOS's own folders
// and installed developer tools. Every path must be free of symlinks, because
// Seatbelt compares real paths.
type JobPaths struct {
	Worktree, Home, Keychains, Program, LogFile string
	// GitDir is the repository's git folder, read-only. Empty means none.
	GitDir string
	// Readable lists more files and folders a command may read. Hidden lists
	// places no command may read or write, whatever else allows them.
	Readable, Hidden []string
	// ProxyPort is the loopback port of agy's proxy, SitesPort of its commands'.
	ProxyPort, SitesPort int
	Commands             *CommandServer
	Copilot              *CopilotJob
	Claude               *ClaudeJob
	Plain                bool
}

func quoteSeatbelt(path string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(path)
}

var plainJobReads = []string{"/Applications", "/Library", "/opt/homebrew", "/usr/local"}

func jobProfile(p JobPaths) []byte {
	var b strings.Builder
	b.Write(darwinJobProfile)
	b.WriteString(p.Commands.rules())
	b.WriteString(p.Copilot.rules())
	b.WriteString(p.Claude.rules(p.Home))
	rule := func(verb, filter, path string) {
		fmt.Fprintf(&b, "(%s (%s \"%s\"))\n", verb, filter, quoteSeatbelt(path))
	}
	if p.Plain {
		b.WriteString("(allow network-outbound (process-path (param \"PROGRAM\")))\n(allow network-bind network-inbound (local ip \"localhost:*\"))\n")
		for _, path := range plainJobReads {
			rule("allow file-read-data", "subpath", path)
		}
	}
	if p.SitesPort != 0 {
		fmt.Fprintf(&b, "(allow network-outbound (remote tcp \"localhost:%d\"))\n", p.SitesPort)
	}
	for _, path := range p.Readable {
		var except string
		for _, own := range [][2]string{{"WORKTREE", p.Worktree}, {"HOME_DIR", p.Home}, {"KEYCHAINS", p.Keychains}} {
			if own[1] == path || strings.HasPrefix(own[1], path+"/") {
				except += fmt.Sprintf(" (require-not (subpath (param %q)))", own[0])
			}
		}
		fmt.Fprintf(&b, "(allow file-read-data (require-all (subpath \"%s\")%s))\n", quoteSeatbelt(path), except)
	}
	for _, path := range p.Hidden {
		if strings.HasPrefix(p.Worktree, path+"/") {
			fmt.Fprintf(&b, "(deny file-read-data file-write* (require-all (subpath \"%s\") (require-not (subpath (param \"WORKTREE\")))))\n", quoteSeatbelt(path))
			continue
		}
		if strings.HasPrefix(p.Home, path+"/") && !overlaps(path, p.Keychains) && !overlaps(path, p.Program) {
			fmt.Fprintf(&b, "(deny file-read-data file-write* (require-all (subpath \"%s\") (require-not (subpath \"%s\"))))\n", quoteSeatbelt(path), quoteSeatbelt(p.Home))
			continue
		}
		if overlaps(path, p.Home) || overlaps(path, p.Keychains) || overlaps(path, p.Program) {
			continue
		}
		rule("deny file-read-data file-write*", "subpath", path)
		for up := filepath.Dir(path); overlaps(up, p.Worktree) && len(up) >= len(p.Worktree); up = filepath.Dir(up) {
			rule("deny file-write-unlink", "literal", up)
		}
	}
	return []byte(b.String())
}

func JobRules(p JobPaths) []byte { return jobProfile(p) }

func overlaps(a, b string) bool {
	return a != "" && b != "" && (a == b || strings.HasPrefix(a, b+"/") || strings.HasPrefix(b, a+"/"))
}

// MaterializeDarwinJobProfile writes the profile for p to dir.
func MaterializeDarwinJobProfile(dir string, p JobPaths) (string, error) {
	path := filepath.Join(dir, "gemini_job.sb")
	if err := os.WriteFile(path, jobProfile(p), 0o600); err != nil {
		return "", fmt.Errorf("materialize job profile: %w", err)
	}
	return path, nil
}

// DarwinJobProfileMatches reports whether path holds the profile for p
// unchanged.
func DarwinJobProfileMatches(path string, p JobPaths) bool {
	profile, err := os.ReadFile(path)
	return err == nil && bytes.Equal(profile, jobProfile(p))
}

// SwiftCache returns the variable that keeps clang's and Swift's module cache in
// tmp. Their usual place is closed in a job.
func SwiftCache(tmp string) (name, dir string) {
	return "CLANG_MODULE_CACHE_PATH", filepath.Join(tmp, "clang")
}

// ClosedGitConfig returns the variables that keep Git away from the user's
// settings that a job can't open. macOS shows a closed file as refused, not
// missing: Git stops at a refused config and warns about refused attributes.
// The user's ignore file is open (jobplaces.Tools).
func ClosedGitConfig() []string {
	return []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.attributesFile", "GIT_CONFIG_VALUE_0=/dev/null"}
}

// DarwinJobWrapperArgv renders sandbox-exec's arguments around p.Program.
func DarwinJobWrapperArgv(profilePath string, p JobPaths) []string {
	gitDir := p.GitDir
	if gitDir == "" {
		gitDir = p.Worktree
	}
	proxy := "localhost:*"
	if !p.Plain {
		proxy = "localhost:" + strconv.Itoa(p.ProxyPort)
	}
	return []string{
		"-f", profilePath,
		"-D", "WORKTREE=" + p.Worktree,
		"-D", "HOME_DIR=" + p.Home,
		"-D", "KEYCHAINS=" + p.Keychains,
		"-D", "PROGRAM=" + p.Program,
		"-D", "LOG_FILE=" + p.LogFile,
		"-D", "GIT_DIR=" + gitDir,
		"-D", "PROXY=" + proxy,
		p.Program,
	}
}

// CheckDarwinJobRules proves on this machine that the profile tells programs
// apart, which macOS does not promise. It runs the real profile with system
// programs standing in for agy, in folders of its own, and calls no model.
func CheckDarwinJobRules(ctx context.Context, sandboxExec, dir string, sites, plain bool) (err error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	root, err := os.MkdirTemp(dir, "job-rules-")
	if err != nil {
		return fmt.Errorf("check the job fence: %w", err)
	}
	defer func() { err = errors.Join(err, os.RemoveAll(root)) }()
	if root, err = filepath.EvalSymlinks(root); err != nil {
		return fmt.Errorf("check the job fence: %w", err)
	}
	p := JobPaths{Worktree: filepath.Join(root, "work"), Home: filepath.Join(root, "home"), Keychains: filepath.Join(root, "keys"), LogFile: filepath.Join(root, "log"), Plain: plain}
	for _, d := range []string{p.Worktree, p.Home, p.Keychains} {
		if err := os.Mkdir(d, 0o700); err != nil {
			return fmt.Errorf("check the job fence: %w", err)
		}
	}
	const canary = "peer-job-canary"
	secret, open := filepath.Join(p.Home, "f"), filepath.Join(p.Worktree, "f")
	for _, f := range []string{secret, open} {
		if err := os.WriteFile(f, []byte(canary), 0o600); err != nil {
			return fmt.Errorf("check the job fence: %w", err)
		}
	}
	hidden := filepath.Join(p.Worktree, "hidden")
	if err := os.WriteFile(hidden, []byte(canary), 0o600); err != nil {
		return fmt.Errorf("check the job fence: %w", err)
	}
	p.Hidden = []string{hidden}
	hook, link, skill, err := plantPrograms(p.Worktree, open, canary)
	if err != nil {
		return fmt.Errorf("check the job fence: %w", err)
	}
	own, err := canaryPort(canary)
	if err != nil {
		return fmt.Errorf("check the job fence: %w", err)
	}
	defer func() { _ = own.Close() }()
	forCommands, err := canaryPort(canary)
	if err != nil {
		return fmt.Errorf("check the job fence: %w", err)
	}
	defer func() { _ = forCommands.Close() }()
	port := func(l net.Listener) int { return l.Addr().(*net.TCPAddr).Port }
	if !plain {
		p.ProxyPort = port(own)
	}
	if sites {
		p.SitesPort = port(forCommands)
	}
	profile, err := MaterializeDarwinJobProfile(root, p)
	if err != nil {
		return err
	}

	const bash, cat, nc = "/bin/bash", "/bin/cat", "/usr/bin/nc"
	dial := func(l net.Listener) string {
		return fmt.Sprintf("exec 3<>/dev/tcp/127.0.0.1/%d && /usr/bin/head -c 15 <&3", port(l))
	}
	for _, c := range []struct {
		what    string
		program string
		args    []string
		want    bool
	}{
		{"agy reads its own files", cat, []string{cat, secret}, true},
		{"a command reads the job's folder", nc, []string{cat, open}, true},
		{"a command reads agy's files", nc, []string{cat, secret}, false},
		{"a command reads a hidden file", nc, []string{cat, hidden}, false},
		{"agy reads a project's hooks", cat, []string{cat, hook}, false},
		{"agy reads a project's hooks through a link", cat, []string{cat, link}, false},
		{"agy reads a project's skills", cat, []string{cat, skill}, true},
		{"a command reads a project's hooks", nc, []string{cat, hook}, true},
		{"agy reaches its network", bash, []string{bash, "-c", dial(own)}, true},
		{"a command reaches agy's network", cat, []string{bash, "-c", dial(own)}, false},
		{"a command reaches the proxy for its sites", cat, []string{bash, "-c", dial(forCommands)}, sites},
		{"a command starts agy", cat, []string{bash, "-c", `"$0" "$1"`, cat, open}, false},
	} {
		p.Program = c.program
		wrapped := DarwinJobWrapperArgv(profile, p)
		out, err := exec.CommandContext(ctx, sandboxExec, append(wrapped[:len(wrapped)-1], c.args...)...).Output()
		var exit *exec.ExitError
		if err != nil && (!errors.As(err, &exit) || exit.ExitCode() != 1 && exit.ExitCode() != 126) {
			return fmt.Errorf("the job fence could not be checked: %s: %w", c.what, err)
		}
		if got := strings.Contains(string(out), canary); got != c.want {
			return fmt.Errorf("the job fence does not work on this Mac: %s: %v, want %v", c.what, got, c.want)
		}
	}
	return nil
}

func plantPrograms(worktree, target, canary string) (hook, link, skill string, err error) {
	hook, link = filepath.Join(worktree, ".agents", "hooks.json"), filepath.Join(worktree, ".agents", "mcp_config.json")
	skill = filepath.Join(worktree, ".agents", "skills", "s")
	err = os.MkdirAll(filepath.Dir(skill), 0o700)
	for _, f := range []string{hook, skill} {
		err = errors.Join(err, os.WriteFile(f, []byte(canary), 0o600))
	}
	return hook, link, skill, errors.Join(err, os.Symlink(target, link))
}

func canaryPort(canary string) (net.Listener, error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			_, _ = c.Write([]byte(canary))
			_ = c.Close()
		}
	}()
	return listener, nil
}
