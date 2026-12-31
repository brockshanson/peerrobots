package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func runTrust(args []string, stdout, stderr *os.File) int {
	switch {
	case len(args) == 1 && (args[0] == "-h" || args[0] == "--help"):
		verbUsage(stdout, "trust")
		return exitOK
	case len(args) == 1 && args[0] == "jobs":
		return trustJobs(stdout, stderr)
	case len(args) == 1 && args[0] == "beads":
		return trustBeads(true, stdout, stderr)
	case len(args) == 2 && args[0] == "beads" && args[1] == "--remove":
		return trustBeads(false, stdout, stderr)
	}
	return exitUsage
}

func trustJobs(stdout, stderr *os.File) int {
	newer := 0
	added, err := registry.TrustAll(registryRootFromEnv(os.Getenv), func(row *registry.Row) {
		var later *registry.NewerRecordError
		if errors.As(row.RefuseChange(), &later) {
			newer++
			return
		}
		folder := "no folder"
		if row.Workdir != nil {
			folder = *row.Workdir
		}
		fmt.Fprintf(stdout, "%s  %s  %s\n", seatText(stdout, row.EngagementID), seatText(stdout, row.Seat), seatText(stdout, folder))
	})
	if err != nil {
		reportCLIError(stderr, "trust jobs", "not finished", err)
		return exitTransactionError
	}
	if newer > 0 {
		fmt.Fprintf(stdout, "Left out %s saved by a newer peer. Update peer to act on them\n", counted(newer, "job"))
	}
	if added == 0 && newer > 0 {
		return exitOK
	}
	if added == 0 {
		fmt.Fprintln(stdout, "Nothing to do: peer can already act on every job saved here")
		return exitOK
	}
	fmt.Fprintf(stdout, "peer can now act on %s saved here before\n", counted(added, "job"))
	return exitOK
}

func trustBeads(on bool, stdout, stderr *os.File) int {
	top, changed, err := bead.SetTrust(context.Background(), ".", on)
	if err != nil {
		reportCLIError(stderr, "trust beads", "nothing changed", err)
		return exitTransactionError
	}
	state := "on"
	if !on {
		state = "off"
	}
	if !changed {
		state = "already " + state
	}
	fmt.Fprintf(stdout, "Beads is %s for hires in %s\n", state, top)
	return exitOK
}

func beadsTrustGate(command string, stdout, stderr *os.File, asJSON bool, id string) int {
	err := bead.CheckTrust(context.Background(), ".")
	var untrusted *bead.UntrustedError
	if !errors.As(err, &untrusted) {
		return exitOK
	}
	context, err := "Beads isn't turned on for this project", errors.New(untrusted.Why())
	if id == "" {
		reportCLIError(stderr, command, context, err)
	} else {
		reportIDCLIError(stdout, stderr, command, context, id, err, asJSON)
	}
	return exitRefused
}
