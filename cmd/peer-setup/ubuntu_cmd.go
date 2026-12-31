package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"reflect"
	"strings"

	"github.com/charmbracelet/x/term"

	"github.com/peerrobots/peerrobots/internal/peer/setup"
)

const ubuntuUsage = `usage: peer-setup ubuntu [--dry-run]

Claude, Codex, Gemini and Copilot work inside sandboxes. On Linux those need
the packages bubblewrap and, for Claude, socat. Ubuntu 23.10 and later also stop
them until you allow them. This checks what is missing, shows each command that
fixes it, and asks once before it runs them. It works on Debian and on Ubuntu in
WSL too. Run it as yourself, not with sudo.

It is safe to run again. Do that after agy updates, because Gemini then uses
a copy of agy that cannot update itself.

  --dry-run   show the commands and change nothing

Without a terminal to ask in, it shows the commands, changes nothing and
exits 1. To undo the changes, see docs/uninstall.md.
`

var (
	ubuntuCanAsk           = func() bool { return term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd()) }
	ubuntuIn     io.Reader = os.Stdin
	ubuntuRun              = func(s setup.UbuntuStep, stdout, stderr *os.File) error {
		cmd := exec.Command(s.Argv[0], s.Argv[1:]...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, stdout, stderr
		if s.Input != "" {
			cmd.Stdin, cmd.Stdout = strings.NewReader(s.Input), nil
		}
		return cmd.Run()
	}
)

func indent(text string) string {
	return "      " + strings.ReplaceAll(strings.TrimSpace(text), "\n", "\n      ") + "\n"
}

func runUbuntu(args []string, stdout, stderr *os.File) int {
	dryRun := false
	for _, a := range args {
		if a != "--dry-run" {
			fmt.Fprintf(stderr, "peer-setup ubuntu: unknown flag %q\n", a)
			return exitUsage
		}
		dryRun = true
	}
	code, _ := setUpUbuntu(dryRun, stdout, stderr)
	return code
}

func setUpUbuntu(dryRun bool, stdout, stderr *os.File) (code int, declined bool) {
	env := newAppArmorEnv()
	pl := setup.PlanUbuntu(env, selfPath())
	for _, n := range pl.Notes {
		fmt.Fprintln(stdout, n)
	}
	if pl.Blocked != "" {
		fmt.Fprintln(stderr, "peer-setup ubuntu:", pl.Blocked)
		return 1, false
	}
	if len(pl.Steps) == 0 {
		if len(pl.Notes) == 0 {
			fmt.Fprintln(stdout, "This computer is set up for peer. Nothing to do.")
		}
		return exitOK, false
	}
	fmt.Fprintln(stdout, "The agents need this before they can work here:")
	for i, s := range pl.Steps {
		fmt.Fprintf(stdout, "\n%d. %s\n", i+1, s.Why)
		if len(s.Argv) > 0 {
			fmt.Fprintf(stdout, "   %s\n", s.Command())
		}
		if s.Input != "" {
			fmt.Fprintf(stdout, "   with this text:\n\n%s", indent(s.Input))
		}
	}
	fmt.Fprintln(stdout)
	if dryRun {
		fmt.Fprintln(stdout, "Nothing changed.")
		return exitOK, false
	}
	if !ubuntuCanAsk() {
		fmt.Fprintf(stdout, "Nothing changed: there is no terminal to ask in. In a terminal, run:\n  %s ubuntu\n", setup.ShellArg(selfPath()))
		return 1, false
	}
	fmt.Fprint(stdout, "Run these now? sudo may ask for your password. [y/N] ")
	answer, _ := bufio.NewReader(ubuntuIn).ReadString('\n')
	if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
		fmt.Fprintln(stdout, "Nothing changed.")
		return 1, true
	}
	unlock, err := env.LockProfile()
	if err == nil {
		defer unlock()
	} else if !errors.Is(err, os.ErrNotExist) {
		fmt.Fprintln(stderr, "peer-setup ubuntu: lock profile:", err)
		return 1, false
	}
	current := setup.PlanUbuntu(env, selfPath())
	if current.Blocked == "" && len(current.Steps) == 0 {
		fmt.Fprintln(stdout, "This computer is set up for peer. Nothing to do.")
		return exitOK, false
	}
	if current.Blocked != "" || !reflect.DeepEqual(current.Steps, pl.Steps) {
		fmt.Fprintln(stderr, "peer-setup ubuntu: the steps changed during confirmation. No commands ran. Run this again to review the current steps.")
		return 1, false
	}
	for i, s := range pl.Steps {
		var err error
		if len(s.Argv) == 0 {
			err = setup.SaveAgyRootCopy(env)
		} else {
			fmt.Fprintf(stdout, "\n%s\n", s.Command())
			if err = ubuntuRun(s, stdout, stderr); err == nil {
				err = s.Check(env)
			}
		}
		if err != nil {
			fmt.Fprintf(stderr, "peer-setup ubuntu: step %d of %d did not finish: %v\n", i+1, len(pl.Steps), err)
			fmt.Fprintln(stderr, "Fix that and run this again. It picks up where it stopped.")
			return 1, false
		}
	}
	if left := setup.PlanUbuntu(env, selfPath()); len(left.Steps) > 0 || left.Blocked != "" {
		if undo := setup.UndoBwrapGrant(env); len(undo) > 0 {
			fmt.Fprintln(stderr, "peer-setup ubuntu: bubblewrap does not start with that permission, so this takes it back:")
			for _, s := range undo {
				fmt.Fprintf(stdout, "\n%s\n", s.Command())
				if err := ubuntuRun(s, stdout, stderr); err != nil {
					fmt.Fprintln(stderr, "peer-setup ubuntu:", err)
					break
				}
			}
			return 1, false
		}
		fmt.Fprintln(stderr, "peer-setup ubuntu: every command ran, but the sandbox still does not start. See: peer-setup apparmor")
		return 1, false
	}
	fmt.Fprintln(stdout, "\nDone. Check with: peer doctor")
	return exitOK, false
}
