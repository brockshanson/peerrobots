// Command agypin is the operator-facing CLI for the agy version freeze:
// stage a private copy of the installed agy binary, verify its
// digest, apply the immutable flag (chflags uchg on darwin) before any exec,
// and — on teardown — clear the flag and remove the copy.
//
// This wraps internal/agyfreeze, the same package internal/peer/driver/gemini's
// fence_probe_test.go uses to pin the binary the live TestGeminiFence_* probes
// measure against — one mechanism, two callers, so a fix to the freeze logic
// never has to land twice.
//
// Usage:
//
//	agypin freeze [--src PATH] [--want-sha HEX]
//	    Stages a copy of --src (default: the agy resolved on PATH) into a
//	    fresh private temp directory, verifies its sha256 against --want-sha
//	    (skip verification by omitting the flag), freezes it, and prints two
//	    lines to stdout: the frozen copy's absolute path and its sha256.
//
//	agypin verify PATH SHA256
//	    Re-hashes PATH and exits 0 if it matches SHA256, non-zero and a
//	    message to stderr otherwise. Does not require the file to be frozen.
//
//	agypin unfreeze PATH
//	    Clears the immutable flag on PATH (so it — or its containing
//	    directory — can be modified or removed) without deleting anything.
//
//	agypin teardown PATH
//	    Unfreezes PATH and removes its containing directory. This is the
//	    normal end-of-run cleanup call — PATH must be the path agypin freeze
//	    printed, not an arbitrary file, since teardown removes the whole
//	    staging directory.
package main

import (
	"fmt"
	"os"
	"os/exec"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "freeze":
		err = runFreeze(os.Args[2:])
	case "verify":
		err = runVerify(os.Args[2:])
	case "unfreeze":
		err = runUnfreeze(os.Args[2:])
	case "teardown":
		err = runTeardown(os.Args[2:])
	case "-h", "--help", "help":
		usage()
		return
	default:
		fmt.Fprintf(os.Stderr, "agypin: unknown subcommand %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "agypin %s: %v\n", os.Args[1], err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `agypin — agy version freeze

Usage:
  agypin freeze [--src PATH] [--want-sha HEX]
      Stage a private copy, verify (if --want-sha given), freeze it, and
      print "<path>\n<sha256>\n" to stdout. --src defaults to the agy
      resolved on PATH.

  agypin verify PATH SHA256
      Exit 0 iff sha256(PATH) == SHA256.

  agypin unfreeze PATH
      Clear the immutable flag on PATH.

  agypin teardown PATH
      Unfreeze PATH and remove its containing directory. PATH must be a
      path this tool's "freeze" printed.

Recovery: if a run died mid-freeze (crashed, was killed, or errored) and
left a frozen file behind, "agypin teardown PATH" already unfreezes before
removing — but if you need the file to survive (or teardown itself fails)
run "agypin unfreeze PATH" (or, directly, "chflags nouchg PATH" on darwin)
first; only then will an ordinary rm/mv against it succeed.
`)
}

func runFreeze(args []string) error {
	var src, wantSHA string
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "--src":
			i++
			if i >= len(args) {
				return fmt.Errorf("--src requires a value")
			}
			src = args[i]
		case "--want-sha":
			i++
			if i >= len(args) {
				return fmt.Errorf("--want-sha requires a value")
			}
			wantSHA = args[i]
		default:
			return fmt.Errorf("unrecognized argument %q", args[i])
		}
	}
	if src == "" {
		lp, err := lookPathAgy()
		if err != nil {
			return err
		}
		src = lp
	}
	pin, err := agyfreeze.StageAndFreeze(src, "agy-pinned-", wantSHA)
	if err != nil {
		return err
	}
	fmt.Println(pin.Path)
	fmt.Println(pin.SHA)
	return nil
}

func runVerify(args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("usage: agypin verify PATH SHA256")
	}
	actual, err := agyfreeze.SHA256File(args[0])
	if err != nil {
		return err
	}
	if actual != args[1] {
		return fmt.Errorf("sha256 mismatch: got %s, want %s", actual, args[1])
	}
	return nil
}

func runUnfreeze(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: agypin unfreeze PATH")
	}
	return agyfreeze.Unfreeze(args[0])
}

func runTeardown(args []string) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: agypin teardown PATH")
	}
	sha, err := agyfreeze.SHA256File(args[0])
	if err != nil {
		// Even an unreadable/already-unfrozen-and-tampered file should still
		// have its staging directory reclaimed; Teardown only needs Path.
		sha = ""
	}
	return agyfreeze.Teardown(agyfreeze.Pin{Path: args[0], SHA: sha})
}

func lookPathAgy() (string, error) {
	return exec.LookPath("agy")
}
