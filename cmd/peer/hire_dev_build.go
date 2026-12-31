package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/buildinfo"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func extractDevBuildFlag(args []string) (bool, []string, error) {
	devBuild := false
	rest := make([]string, 0, len(args))
	for i, arg := range args {
		if arg == "--" {
			return devBuild, append(rest, args[i:]...), nil
		}
		if arg != "--dev-build" {
			rest = append(rest, arg)
			continue
		}
		if devBuild {
			return false, nil, fmt.Errorf("--dev-build may be given only once")
		}
		devBuild = true
	}
	return devBuild, rest, nil
}

func hireNoBead(getenv func(string) string, devBuild bool) bool {
	return devBuild || getenv("PEER_HIRE_NO_BEAD") == "1"
}

func hireIsLocal(getenv func(string) string, devBuild bool, actor, parent string) bool {
	return hireNoBead(getenv, devBuild) || (actor == "" && parent == "" && strings.TrimSpace(getenv(bead.ActorEnv)) == "")
}

func hireDisplayBeadID(local bool, beadID string) string {
	if local {
		return "none"
	}
	return beadID
}

func devBuildGate(devBuild bool, stderr *os.File) int {
	if devBuild && buildinfo.CleanRelease() {
		fmt.Fprintln(stderr, "peer hire: --dev-build is for untagged or modified builds; this is a release")
		return exitUsage
	}
	return exitOK
}

func hireBuildRecord(devBuild, local bool) *engage.BuildRecord {
	r := buildinfo.NewReport()
	ledger := registry.LedgerSharedBeads
	switch {
	case devBuild:
		ledger = registry.LedgerSkippedDevBuild
	case local:
		ledger = registry.LedgerSkippedInternalNoBead
	}
	return &engage.BuildRecord{
		Stamped: r.Stamped,
		Dirty:   r.Dirty,
		Release: r.Release,
		Version: r.Version,
		Ledger:  string(ledger),
	}
}

func hireBuildRecordForRow(row *registry.Row, devBuild bool) *engage.BuildRecord {
	record := hireBuildRecord(devBuild, false)
	if row != nil {
		record.Ledger = string(row.EffectiveLedgerMode())
	}
	return record
}

func storedLedgerGate(command string, localOnly bool, row *registry.Row, stdout, stderr *os.File, asJSON bool) int {
	if row == nil || row.SkipsSharedLedger() {
		return exitOK
	}
	if !localOnly {
		return beadsTrustGate("hire "+command, stdout, stderr, asJSON, row.EngagementID)
	}
	beadID := "(missing bead id)"
	if row.BeadID != nil && *row.BeadID != "" {
		beadID = *row.BeadID
	}
	reason := fmt.Errorf("%s has bead %s; run this without --dev-build and PEER_HIRE_NO_BEAD", row.EngagementID, beadID)
	reportIDCLIError(stdout, stderr, "hire "+command, "refusing", row.EngagementID, reason, asJSON)
	return exitUsage
}

func devBuildReceipt(stderr *os.File) {
	r := buildinfo.NewReport()
	state := "dirty"
	switch {
	case !r.Stamped:
		state = "unstamped"
	case !r.Dirty && !r.Release:
		state = "untagged"
	}
	fmt.Fprintf(stderr, "peer hire: dev build %s (%s), no bead\n", r.Version, state)
}
