package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/charmbracelet/x/term"

	"github.com/peerrobots/peerrobots/internal/peer/savedvars"
)

const windowsUsage = `usage: peer-setup windows [--undo] [--dry-run]

Windows lets sandboxed programs read the environment variables saved for your
account, such as with setx. Commands that Codex and Gemini run are sandboxed
programs. This moves those variables to a place they cannot read, and asks
first. A role with secrets: none needs it, if you have any such variables,
before those two can run commands.

Your normal programs still get the variables: peer-setup hands them to Windows
at each sign-in. Path, the temporary folders and what they use stay where they
are. It needs no administrator rights, and it is safe to run again.

What changes: Windows' Environment Variables window no longer lists the moved
ones. A program that starts before peer-setup at sign-in, or while you are
signed out, does not get them. To change one, save it again with setx and run
this again. Variables saved for the whole PC stay readable.

  --undo      put the variables back
  --dry-run   show the change and make none

Without a terminal to ask in, it changes nothing and exits 1. Keep peer-setup
where it is, or run this again after you move it. Undo before you delete it.
`

var (
	windowsSaved            = savedvars.System
	windowsIn     io.Reader = os.Stdin
	windowsCanAsk           = func() bool { return term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd()) }
)

func runWindows(args []string, stdout, stderr *os.File) int {
	fail := func(err error) int {
		fmt.Fprintln(stderr, "peer-setup windows:", err)
		return 1
	}
	if len(args) == 1 && args[0] == savedvars.SignInFlag {
		if err := windowsSaved.Refill(); err != nil {
			return fail(err)
		}
		return exitOK
	}
	dryRun, undo := false, false
	for _, a := range args {
		switch a {
		case "--dry-run":
			dryRun = true
		case "--undo":
			undo = true
		default:
			fmt.Fprintf(stderr, "peer-setup windows: unknown flag %q\n", a)
			return exitUsage
		}
	}
	if windowsSaved.List == nil {
		return fail(fmt.Errorf("this is not Windows, so there is nothing to change"))
	}
	program, err := os.Executable()
	if err != nil {
		return fail(err)
	}
	moved, err := windowsSaved.Moved()
	if err != nil {
		return fail(err)
	}
	names, change := moved, windowsSaved.Restore
	intro := "This puts these environment variables back where Windows saves them. Sandboxed\nprograms can read them there:"
	done, nothing := "Done. Programs you open from now on use the change.", "peer has moved no variables here. Nothing to undo."
	if !undo {
		if names, err = windowsSaved.Exposed(); err != nil {
			return fail(err)
		}
		change = func() error { return windowsSaved.Move(program) }
		intro = "This moves these saved environment variables to where sandboxed programs\ncannot read them:"
		done, nothing = "Done. To put them back: "+savedvars.Undo, "Sandboxed programs can read no variables of yours that need moving. Nothing to do."
		if len(names) == 0 && len(moved) > 0 && !dryRun {
			if err := change(); err != nil {
				return fail(err)
			}
		}
	}
	if len(names) == 0 {
		fmt.Fprintln(stdout, nothing)
		return exitOK
	}
	fmt.Fprintf(stdout, "%s\n\n", intro)
	for _, name := range names {
		fmt.Fprintf(stdout, "  %s\n", name)
	}
	if !undo {
		fmt.Fprintln(stdout, "\nYour normal programs still get them: peer-setup hands them to Windows at each\nsign-in. Windows' Environment Variables window no longer lists them.")
	}
	fmt.Fprintln(stdout)
	if dryRun {
		fmt.Fprintln(stdout, "Nothing changed.")
		return exitOK
	}
	if !windowsCanAsk() {
		fmt.Fprintln(stdout, "Nothing changed: there is no terminal to ask in. Run this in a terminal.")
		return 1
	}
	fmt.Fprint(stdout, "Do this now? [y/N] ")
	answer, _ := bufio.NewReader(windowsIn).ReadString('\n')
	if a := strings.ToLower(strings.TrimSpace(answer)); a != "y" && a != "yes" {
		fmt.Fprintln(stdout, "Nothing changed.")
		return 1
	}
	if err := change(); err != nil {
		return fail(err)
	}
	fmt.Fprintln(stdout, done)
	return exitOK
}
