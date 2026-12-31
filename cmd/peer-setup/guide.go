package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver/copilot"
	"github.com/peerrobots/peerrobots/internal/peer/setup"
)

const guideUsage = `usage: peer-setup guide
       peer-setup

Set up peer on this computer, one question at a time:

  1. show which agents are installed
  2. on Linux, set up what their sandboxes need (peer-setup ubuntu)
  3. add peer to Claude Code and to Codex, if you have them
  4. say how to put peer on your PATH, if it isn't
  5. run peer doctor

It asks before each change, and Enter means no. It is safe to run again: a step
that is already done asks nothing. docs/uninstall.md says how to undo each one.

Run it as yourself, not with sudo. Without a terminal, guide changes nothing and
lists what it would offer; it exits 1 if there is anything to offer. It runs the
installed agents' own --version and plugin list commands.
`

var (
	guideCanAsk    = func() bool { return ubuntuCanAsk() }
	guidePending   = inputWaiting
	guideUnderSudo = func() bool {
		return os.Geteuid() == 0 && !slices.Contains([]string{"", "root"}, os.Getenv("SUDO_USER"))
	}
	guideDoctor       = runDoctor
	versionInOutput   = regexp.MustCompile(`\d+\.\d+\.\d+\S*`)
	errNoPeerBesideMe = errors.New("there is no peer beside this peer-setup")
	pluginNames       = map[string]string{"claude": "Claude Code", "codex": "Codex"}
	whatPluginAdds    = map[string]string{
		"claude": "the commands /peer:ask, /peer:hire and /peer:status, and peer's MCP tools",
		"codex":  "a skill that asks another agent when you want one, and peer's MCP tools",
	}
)

type guide struct {
	in             *bufio.Reader
	canAsk         bool
	open           bool
	failed         bool
	stdout, stderr *os.File
}

func (g *guide) say(format string, args ...any) { fmt.Fprintf(g.stdout, format+"\n", args...) }

func (g *guide) fail(format string, args ...any) {
	g.failed = true
	fmt.Fprintf(g.stderr, "peer-setup: "+format+"\n", args...)
}

func (g *guide) yes(question string) bool {
	if !g.canAsk {
		g.open = true
		return false
	}
	fmt.Fprint(g.stdout, question+" [y/N] ")
	answer, err := g.in.ReadString('\n')
	if err != nil {
		fmt.Fprintln(g.stdout)
	}
	answer = strings.ToLower(strings.TrimSpace(answer))
	return answer == "y" || answer == "yes"
}

func runGuide(args []string, stdout, stderr *os.File) int {
	afterInstall := false
	for _, a := range args {
		if a != "--after-install" {
			fmt.Fprintf(stderr, "peer-setup: guide: unrecognized argument %q\n", a)
			return exitUsage
		}
		afterInstall = true
	}
	g := &guide{in: bufio.NewReader(ubuntuIn), canAsk: guideCanAsk(), stdout: stdout, stderr: stderr}
	if guideUnderSudo() {
		if afterInstall {
			g.say("To set up peer, run this as yourself, without sudo:\n  %s", setup.ShellArg(selfPath()))
			return exitOK
		}
		g.fail("guide: run this as yourself, without sudo. It asks before it uses sudo")
		return 1
	}
	if afterInstall {
		// The rest of a pasted block waits here, and a question would take its next line as the answer.
		if !g.canAsk || guidePending() || !g.yes("\nSet up peer now? It checks this computer and asks before each change.") {
			g.say("To set up peer later, run:\n  %s", setup.ShellArg(selfPath()))
			return exitOK
		}
		g.say("")
	}
	env := newEnv()
	env.Probe = true
	if env.OS == "windows" || env.OS == "" && runtime.GOOS == "windows" {
		g.fail("guide: native Windows isn't supported. Install peer inside WSL2 and run this there")
		return 1
	}
	d, err := setup.Detect(env)
	if err != nil {
		g.fail("%v", err)
		return exitTransactionError
	}
	if first := g.agents(env, d); first == "" {
		g.say("\npeer needs at least one of these. Install one the way its vendor says and sign in,\nthen run this again:\n  %s", setup.ShellArg(selfPath()))
		return 1
	}
	changed := g.sandboxes()
	for _, host := range []string{"claude", "codex"} {
		// A plan made before an earlier step's change would be refused as out of date.
		if changed {
			if d, err = setup.Detect(env); err != nil {
				g.fail("%v", err)
				return exitTransactionError
			}
		}
		changed = g.plugin(env, d, host)
	}
	if x := d.ClaudeDesktop; x != nil && x.State == setup.StatePresent && x.Extension.State == setup.StateAbsent {
		g.say("\nClaude Desktop can use peer too, through an extension. See docs/guides/claude-desktop.md")
	}
	peer, err := peerBeside(env)
	if err != nil {
		g.fail("%v", err)
		return 1
	}
	g.path(env, peer)
	if !g.canAsk {
		if g.open {
			g.say("\nNothing changed: there is no terminal to ask in. In a terminal, run:\n  %s", setup.ShellArg(selfPath()))
			return 1
		}
		return g.exit()
	}
	g.say("\nChecking your agents with peer doctor. It calls no model and can take two minutes.\n")
	if err := guideDoctor(peer, stdout, stderr); err != nil {
		g.say("\nIf an agent you want isn't ready, follow its fix above, then run: peer doctor")
	}
	g.say("\nTo ask an agent about a project, run this in its folder, with the agent you want:\n  peer ask codex \"What does this project do?\"")
	return g.exit()
}

func (g *guide) exit() int {
	if g.failed {
		return 1
	}
	return exitOK
}

func (g *guide) agents(env setup.Env, d setup.Detection) (first string) {
	g.say("Agents on this computer:")
	row := func(name, path, version string) {
		state := "not found"
		if path != "" {
			first = path
			if state = versionInOutput.FindString(version); state == "" {
				state = "found, but it doesn't say its version"
			}
		}
		g.say("  %-13s %s", name, state)
	}
	found := map[string]setup.HostDetection{}
	for _, h := range d.Hosts {
		found[h.ID] = h
	}
	row("Codex", found["codex"].CommandPath, found["codex"].Version)
	row("Claude Code", found["claude"].CommandPath, found["claude"].Version)
	row("Gemini (agy)", found["agy"].CommandPath, found["agy"].Version)
	inspect := env.CopilotInspect
	if inspect == nil {
		inspect = copilot.DetectCopilotForSetup
	}
	path, version, _ := inspect(env.Getenv, env.LookPath)
	row("Copilot", path, version)
	return first
}

func (g *guide) sandboxes() (changed bool) {
	env := newAppArmorEnv()
	if env.GOOS != "linux" {
		return false
	}
	g.say("\nSandboxes:")
	if pl := setup.PlanUbuntu(env, selfPath()); len(pl.Steps) == 0 && pl.Blocked == "" && len(pl.Notes) > 0 {
		for _, n := range pl.Notes {
			g.say("%s", n)
		}
		return false
	} else if !g.canAsk {
		g.open = g.open || len(pl.Steps) > 0
		code, _ := setUpUbuntu(true, g.stdout, g.stderr)
		g.failed = g.failed || code != exitOK
		return false
	}
	saved := ubuntuIn
	ubuntuIn = g.in
	defer func() { ubuntuIn = saved }()
	code, declined := setUpUbuntu(false, g.stdout, g.stderr)
	if declined {
		g.say("Some agents may refuse to start until this is done. To do it later, run:\n  %s ubuntu", setup.ShellArg(selfPath()))
		return false
	}
	g.failed = g.failed || code != exitOK
	return true
}

func (g *guide) plugin(env setup.Env, d setup.Detection, host string) (changed bool) {
	name := pluginNames[host]
	i := slices.IndexFunc(d.Hosts, func(h setup.HostDetection) bool { return h.ID == host })
	if i < 0 || d.Hosts[i].State != setup.StatePresent {
		return false
	}
	pl, err := setup.BuildPlan(env, d, setup.Preset(host))
	if err != nil {
		g.fail("%s: %v", name, err)
		return false
	}
	var targets []string
	for _, s := range pl.Steps {
		if s.Effect != setup.EffectNone && !s.Manual {
			targets = append(targets, s.Targets...)
		}
	}
	if len(targets) == 0 {
		g.say("\n%s already has peer's plugin.", name)
		return false
	}
	slices.Sort(targets)
	g.say("\n%s can use peer from inside a session. Its plugin adds %s.\nThis runs %s's own plugin installer and writes to:", name, whatPluginAdds[host], name)
	for _, t := range slices.Compact(targets) {
		if !slices.Contains(targets, filepath.Dir(t)) {
			g.say("  %s", t)
		}
	}
	question := "Add peer to " + name + "?"
	if d.Hosts[i].Bridge != nil {
		question = "Update peer in " + name + "?"
	}
	if !g.yes(question) {
		return false
	}
	receipt, err := setup.DefaultReceiptPath(env)
	if err != nil {
		g.fail("%s: %v", name, err)
		return false
	}
	// docs/uninstall.md removes each plugin with a receipt of this name.
	receipt = filepath.Join(filepath.Dir(receipt), host+"-receipt.json")
	r, _, err := applyPlan(env, pl, receipt, setup.ApplyOptions{}, g.stderr)
	if errors.Is(err, setup.ErrPlanDrift) {
		g.fail("%s changed while this was asking, so nothing was added. Run this again", name)
		return true
	}
	if err != nil {
		g.fail("%s: %v", name, err)
		for _, e := range r.Entries {
			if e.Outcome == setup.OutcomeFailed && e.Message != "" {
				fmt.Fprintf(g.stderr, "  %s\n", e.Message)
			}
		}
		return true
	}
	g.say("Added. Start a new %s session to use it. To remove it:\n  %s uninstall --receipt %s --apply", name, setup.ShellArg(selfPath()), setup.ShellArg(receipt))
	return true
}

func peerBeside(env setup.Env) (string, error) {
	executable := env.Executable
	if executable == nil {
		executable = os.Executable
	}
	self, err := executable()
	if err != nil {
		return "", err
	}
	peer := filepath.Join(filepath.Dir(self), "peer")
	if info, err := os.Stat(peer); err != nil || info.IsDir() {
		return "", errNoPeerBesideMe
	}
	return peer, nil
}

func (g *guide) path(env setup.Env, peer string) {
	dir := filepath.Dir(peer)
	if found, err := env.LookPath("peer"); err == nil {
		a, errA := os.Stat(found)
		b, errB := os.Stat(peer)
		if errA != nil || errB != nil || !os.SameFile(a, b) {
			g.say("\nYour shell runs another peer first: %s\nThis one is: %s\nPut %s earlier on your PATH, or remove the other one.", found, peer, dir)
		}
		return
	}
	home, _ := env.HomeDir()
	g.say("\nYour shell doesn't find peer yet. %s", pathAdvice(filepath.Base(env.Getenv("SHELL")), dir, home, runtime.GOOS))
}

func pathAdvice(shell, dir, home, goos string) string {
	if rel, ok := strings.CutPrefix(dir, home+"/"); ok && home != "" {
		dir = "$HOME/" + rel
	}
	if strings.ContainsAny(strings.TrimPrefix(dir, "$HOME"), "\"'`$\\\n") {
		return "Add this folder to your PATH:\n  " + dir
	}
	line, file := `export PATH="`+dir+`:$PATH"`, ""
	switch shell {
	case "fish":
		return "Run this once:\n  fish_add_path \"" + dir + "\""
	case "zsh":
		file = "~/.zshrc"
	case "bash":
		file = "~/.bashrc"
		if goos == "darwin" {
			file = "~/.bash_profile"
		}
	default:
		return "Run this, and add it to your shell's startup file:\n  " + line
	}
	return "Run this, then open a new terminal:\n  echo '" + line + "' >> " + file
}

func runDoctor(peer string, stdout, stderr io.Writer) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, peer, "doctor")
	cmd.WaitDelay = 5 * time.Second
	cmd.Stdout, cmd.Stderr = stdout, stderr
	return cmd.Run()
}
