package main

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/setup"
)

const apparmorUsage = `usage: peer-setup apparmor [--apply | --remove] [--agy <path>]

Ubuntu 23.10 and later block user namespaces for ordinary users. Codex runs
its commands inside bwrap, peer uses bwrap to hide a Docker or Podman socket,
and agy's terminal sandbox needs them too. peer-setup ubuntu sets this up for you. This installs an AppArmor profile
that allows them for bwrap, and for agy if you use Gemini, and leaves both
otherwise unconfined. It does not change the
kernel.apparmor_restrict_unprivileged_userns sysctl.

  (no flag)   show the restriction, the bwrap path, whether bwrap starts for
              you, and the profile; changes nothing
  --apply     write /etc/apparmor.d/peerrobots-userns and load it; needs sudo
  --remove    unload and delete it; needs sudo. Only a file peer-setup wrote
              is removed.
  --agy PATH  also allow this agy binary, for Gemini (default: $PEER_AGY_BIN,
              else a root-owned agy on PATH, else none). It and every parent folder must be owned by root, not
              writable by group or world, and not a symlink. Set PEER_AGY_BIN
              to that copy for peer, and replace it after every agy update.

Run it again without sudo afterwards to test bwrap as your user.
`

var newAppArmorEnv = func() setup.AppArmorEnv {
	return setup.DefaultAppArmorEnv(runtime.GOOS)
}

func runAppArmor(args []string, stdout, stderr *os.File) int {
	mode, agy := "", ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--agy" && i+1 < len(args):
			i++
			agy = args[i]
		case strings.HasPrefix(a, "--agy="):
			agy = strings.TrimPrefix(a, "--agy=")
		case a == "--apply" || a == "--remove":
			if mode != "" {
				fmt.Fprintln(stderr, "peer-setup apparmor: choose one of --apply or --remove")
				return exitUsage
			}
			mode = a
		default:
			fmt.Fprintf(stderr, "peer-setup apparmor: unknown flag %q\n", a)
			return exitUsage
		}
	}
	env := newAppArmorEnv()
	env.AgyPath = agy
	var (
		st  setup.AppArmorStatus
		err error
	)
	switch mode {
	case "--apply":
		st, err = setup.AppArmorApply(env)
	case "--remove":
		st, err = setup.AppArmorRemove(env)
	default:
		st = setup.AppArmorCheck(env)
	}
	printAppArmor(stdout, st, mode, err == nil)
	if err != nil {
		fmt.Fprintf(stderr, "peer-setup apparmor: %v\n", err)
		if errors.Is(err, setup.ErrNeedsRoot) {
			hint := setup.ShellArg(selfPath()) + " ubuntu"
			if mode == "--remove" {
				hint = "sudo apparmor_parser -R " + st.ProfilePath + " && sudo rm " + st.ProfilePath
			}
			fmt.Fprintf(stderr, "Run this as yourself instead:\n  %s\n", hint)
		}
		return 1
	}
	return exitOK
}

func printAppArmor(w *os.File, st setup.AppArmorStatus, mode string, succeeded bool) {
	yes := func(b bool) string {
		if b {
			return "yes"
		}
		return "no"
	}
	restrict := st.Restrict
	if restrict == "" {
		restrict = "absent"
	}
	fmt.Fprintf(w, "userns restriction  %s\n", restrict)
	fmt.Fprintf(w, "bwrap              %s\n", orDash(st.BwrapPath))
	fmt.Fprintf(w, "agy                %s\n", orDash(st.AgyPath))
	fmt.Fprintf(w, "profile            %s (installed: %s, current: %s)\n", st.ProfilePath, yes(st.Installed), yes(st.Current))
	if st.BwrapStarts != "" {
		fmt.Fprintf(w, "bwrap starts       %s\n", st.BwrapStarts)
	}
	for _, n := range st.Notes {
		fmt.Fprintf(w, "note               %s\n", n)
	}
	switch mode {
	case "--apply":
		if succeeded {
			fmt.Fprintln(w, "applied: profile written and loaded")
		}
	case "--remove":
		if succeeded {
			fmt.Fprintln(w, "removed: profile unloaded and deleted (if it was there)")
		}
	default:
		if st.Profile != "" && !st.Current && st.BwrapRefusal == "" && st.AgyRefusal == "" {
			fmt.Fprintf(w, "\n%s ubuntu would write and load this, after it asks:\n\n%s", setup.ShellArg(selfPath()), st.Profile)
		}
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func selfPath() string {
	if p, err := os.Executable(); err == nil {
		return p
	}
	return os.Args[0]
}
