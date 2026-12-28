package main

import (
	"fmt"
	"os"

	"github.com/peerrobots/peerrobots/internal/peer/bridge"
)

func runBridge(args []string, stdout, stderr *os.File) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "peer bridge: requires a subcommand: contract-version")
		return exitUsage
	}
	switch args[0] {
	case "contract-version":
		if len(args) > 1 {
			fmt.Fprintf(stderr, "peer bridge: contract-version: unexpected argument %q\n", args[1])
			return exitUsage
		}
		fmt.Fprintln(stdout, bridge.ContractVersion)
		return exitOK
	default:
		fmt.Fprintf(stderr, "peer bridge: unknown subcommand %q (want contract-version)\n", args[0])
		return exitUsage
	}
}
