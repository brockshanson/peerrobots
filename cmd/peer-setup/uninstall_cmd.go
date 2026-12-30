package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/setup"
)

const uninstallUsage = `usage: peer-setup uninstall [--apply] [--reset-scope <scope>]
                            [--receipt <path>] [--out <path>] [--force] [--json]

Remove what peer-setup installed. Without --apply it only lists what would be
removed.

  --apply               remove it
  --reset-scope <scope> bridges | mcp | all   (default: bridges)
                          bridges  the plugin folders peer-setup installed
                          mcp      the MCP registration; prints the edit to
                                   make by hand
                          all      both
  --receipt <path>      the apply receipt to read (default: where apply
                        writes it)
  --out <path>          where to write this run's receipt (default: nowhere
                        for a preview, the receipt path with --apply once
                        everything is removed)
  --force               also remove a folder that changed since it was
                        installed; your edits in it are lost
  --json                machine-readable receipt

A folder the receipt does not list, or that changed since setup, is kept, and
--apply then exits 5. On Windows, removing the last app you set up also undoes
peer-setup windows. Never removes the peer binary or provider credentials.
`

type uninstallFlags struct {
	apply    bool
	force    bool
	asJSON   bool
	scope    string
	receipt  string
	out      string
	helpOnly bool
}

func parseUninstallFlags(args []string, stdout, stderr *os.File) (uninstallFlags, bool) {
	var f uninstallFlags
	str := func(args []string, i *int, name string, dst *string) bool {
		v, ok := flagValue(args, i, name)
		if !ok {
			fmt.Fprintf(stderr, "peer-setup: %s requires a value\n", name)
			return false
		}
		*dst = v
		return true
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--apply":
			f.apply = true
		case arg == "--force":
			f.force = true
		case arg == "--json":
			f.asJSON = true
		case arg == "--reset-scope" || strings.HasPrefix(arg, "--reset-scope="):
			if !str(args, &i, "--reset-scope", &f.scope) {
				return f, false
			}
		case arg == "--receipt" || strings.HasPrefix(arg, "--receipt="):
			if !str(args, &i, "--receipt", &f.receipt) {
				return f, false
			}
		case arg == "--out" || strings.HasPrefix(arg, "--out="):
			if !str(args, &i, "--out", &f.out) {
				return f, false
			}
		case arg == "--help" || arg == "-h":
			fmt.Fprint(stdout, uninstallUsage)
			f.helpOnly = true
			return f, true
		default:
			fmt.Fprintf(stderr, "peer-setup: uninstall: unrecognized argument %q\n", arg)
			fmt.Fprint(stderr, uninstallUsage)
			return f, false
		}
	}
	return f, true
}

func runUninstall(args []string, stdout, stderr *os.File) int {
	f, ok := parseUninstallFlags(args, stdout, stderr)
	if !ok {
		return exitUsage
	}
	if f.helpOnly {
		return exitOK
	}

	opts := setup.UninstallOptions{Apply: f.apply, Force: f.force}
	if f.scope != "" {
		scope, err := setup.ParseResetScope(f.scope)
		if err != nil {
			fmt.Fprintln(stderr, "peer-setup: uninstall:", err)
			return exitUsage
		}
		opts.Scope = scope
	}

	readPath, ok := resolveReceiptPath(f.receipt, stderr)
	if !ok {
		return exitTransactionError
	}
	var writes []string
	if f.apply {
		writes = append(writes, readPath)
	}
	if f.out != "" && !samePath(f.out, readPath) {
		writes = append(writes, f.out)
	}
	unlock, err := lockReceipts(writes...)
	if err != nil {
		fmt.Fprintln(stderr, "peer-setup: uninstall: lock receipt:", err)
		return exitTransactionError
	}
	defer unlock()

	prior, err := setup.ReadReceipt(readPath)
	if err != nil {
		fmt.Fprintf(stderr, "peer-setup: uninstall: cannot read the apply receipt at %s: %v\n", readPath, err)
		fmt.Fprintln(stderr, "uninstall removes only what a receipt lists; peer-setup detect shows what is here")
		return exitTransactionError
	}

	opts.Receipt = readPath
	out, uerr := setup.Uninstall(newEnv(), prior, opts)

	writePath := f.out
	if writePath == "" && f.apply {
		writePath = readPath
	}
	label := writePathLabel(writePath)
	switch {
	case writePath == "":
	case (uerr != nil || !f.apply) && samePath(writePath, readPath):
		label = keptReceiptLabel(readPath)
	default:
		if werr := setup.WriteReceipt(writePath, out); werr != nil {
			fmt.Fprintln(stderr, "peer-setup: uninstall: writing receipt:", werr)
		}
	}

	if f.asJSON {
		emitJSON(stdout, stderr, out)
	} else {
		if !f.apply {
			fmt.Fprintln(stdout, "preview; nothing changed. --apply removes these.")
			fmt.Fprintln(stdout)
		}
		printReceipt(stdout, out, label)
	}

	if uerr != nil {
		fmt.Fprintln(stderr, "peer-setup: uninstall:", uerr)
		return exitTransactionError
	}
	return exitOK
}

func samePath(a, b string) bool {
	if a == b {
		return true
	}
	ai, aerr := os.Stat(a)
	bi, berr := os.Stat(b)
	return aerr == nil && berr == nil && os.SameFile(ai, bi)
}

func keptReceiptLabel(path string) string {
	return fmt.Sprintf("(not written; the setup receipt at %s is unchanged)", path)
}

func writePathLabel(path string) string {
	if path == "" {
		return "(not written — preview; pass --out <path> to keep it)"
	}
	return path
}
