// hire_redispatch_cmd.go implements `peer hire redispatch <parent-id>
// [--json]`: re-runs the same brief for only the voices that produced no
// usable result, after the old parent is terminal. One command, no
// re-typed brief — the brief is replayed
// from the durable blob the old parent's row already names. Same dispatch
// shape as `hire kill`/`hire harvest` (main.go's runHire sub-verb switch).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/hireauth"
	"github.com/peerrobots/peerrobots/internal/peer/reporoot"
)

var redispatchParentHire = engage.RedispatchParentHire

func runHireRedispatch(args []string, stdout, stderr *os.File) int {
	asJSON, args, err := extractJSONFlag(args)
	if err != nil {
		reportCLIError(stderr, "hire redispatch", "command failed", err)
		return exitUsage
	}
	devBuild, args, err := extractDevBuildFlag(args)
	if err != nil {
		reportCLIError(stderr, "hire redispatch", "command failed", err)
		return exitUsage
	}
	if code := devBuildGate(devBuild, stderr); code != exitOK {
		return code
	}
	if len(args) != 1 {
		fmt.Fprintln(stderr, "peer hire redispatch: name one <id>")
		return exitUsage
	}
	oldParentID := args[0]
	if startDenyRefusal("hire redispatch", stderr, nil) != nil {
		return exitRefused
	}

	getenv := os.Getenv
	registryRoot := registryRootFromEnv(getenv)
	oldParentID, code, ok := resolveCLIDelegationID(stdout, stderr, "hire redispatch", registryRoot, oldParentID, asJSON)
	if !ok {
		return code
	}
	old, err := loadCLIEngagementToChange(registryRoot, oldParentID)
	if err != nil {
		reportIDCLIError(stdout, stderr, "hire redispatch", "engagement unavailable", oldParentID, err, asJSON)
		return exitTransactionError
	}
	if code := storedLedgerGate("redispatch", hireNoBead(getenv, devBuild), old, stdout, stderr, asJSON); code != exitOK {
		return code
	}
	if err := hireauth.CheckRedispatch(context.Background(), registryRoot, old); err != nil {
		reportCLIError(stderr, "hire redispatch", "command refused", err)
		return exitTransactionError
	}
	agents, err := engage.UnresolvedHireAgents(registryRoot, old)
	if err == nil {
		agents, err = resolveHireAgents(agents, nil, getenv, stderr)
	}
	if err != nil {
		reportCLIError(stderr, "hire redispatch", "could not resolve agent", err)
		return exitTransactionError
	}
	repoRoot, err := reporoot.ResolveStrict()
	if err != nil {
		reportCLIError(stderr, "hire redispatch", "resolve repo root", err)
		return exitTransactionError
	}

	opts := engage.HireOptions{
		Seat:            old.Seat,
		ModelRequested:  old.ModelRequested,
		EffortRequested: old.EffortRequested,
		Agents:          agents,
		RepoRoot:        repoRoot,
		RegistryRoot:    registryRoot,
		BlobRoot:        blobRootFromEnv(getenv),
		EnvelopeRoot:    envelopeRootFromEnv(getenv),
		ArchiveRoot:     archiveRootFromEnv(getenv),
		LogDir:          logDirFromEnv(getenv),
		SessionID:       sessionIDFromEnv(getenv),
		RunID:           runIDFromEnv(getenv),
		Stderr:          stderr,
		Build:           hireBuildRecordForRow(old, devBuild),
		Getenv:          getenv,
	}
	if old.SkipsSharedLedger() {
		opts.BeadRunner = bead.NoopRunner{}
	} else {
		opts.BeadRunner = bead.CLIRunner{}
	}
	if opts.BeadActor, err = resolveHireActorMode("", old, getenv, devBuild); err != nil {
		reportCLIError(stderr, "hire redispatch", "refusing", err)
		return exitRefused
	}
	if devBuild {
		devBuildReceipt(stderr)
	}
	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		reportCLIError(stderr, "hire redispatch", "open event writer", err)
		return exitTransactionError
	}

	result, err := redispatchParentHire(context.Background(), opts, nil, events, oldParentID)
	if err != nil {
		if errors.Is(err, engage.ErrRedispatchDecided) {
			reportCLIError(stderr, "hire redispatch", "command failed", err)
			return exitRefused
		}
		if code, ok := reportRoleError(stdout, stderr, "hire redispatch", false, "", err); ok {
			return code
		}
		var unavailable *engage.HireAgentUnavailableError
		if errors.As(err, &unavailable) {
			reportCLIError(stderr, "hire redispatch", "nothing was started, because one agent can't be hired here", unavailable.Err)
			return exitRefused
		}
		reportCLIError(stderr, "hire redispatch", "command failed", err)
		return exitTransactionError
	}

	spawned := 0
	for _, v := range result.Voices {
		if v.Refused {
			fmt.Fprintf(stderr, "peer hire redispatch: voice %s was refused\n", v.EngagementID)
			continue
		}
		if err := spawnDetachedHireWorker(opts, v.EngagementID); err != nil {
			reportCLIError(stderr, "hire redispatch", fmt.Sprintf("voice %s could not start", v.EngagementID), err)
			if terr := engage.TerminalizeVoiceForSpawnFailure(opts, events, v.EngagementID, err); terr != nil {
				reportCLIError(stderr, "hire redispatch", fmt.Sprintf("voice %s did not start and could not be closed", v.EngagementID), terr)
			}
			continue
		}
		spawned++
	}

	beadID := result.BeadID
	ledger := string(old.EffectiveLedgerMode())
	if old.SkipsSharedLedger() {
		beadID = "none"
	}
	if asJSON {
		enc := json.NewEncoder(stdout)
		out := struct {
			ParentEngagementID    string `json:"parent_engagement_id"`
			OldParentEngagementID string `json:"old_parent_engagement_id"`
			BeadID                string `json:"bead_id"`
			Ledger                string `json:"ledger"`
			VoicesSpawned         int    `json:"voices_spawned"`
		}{
			ParentEngagementID:    result.ParentEngagementID,
			OldParentEngagementID: result.OldParentEngagementID,
			BeadID:                beadID,
			Ledger:                ledger,
			VoicesSpawned:         spawned,
		}
		if err := enc.Encode(out); err != nil {
			reportCLIError(stderr, "hire redispatch", "encode", err)
			return exitTransactionError
		}
	} else {
		fmt.Fprintf(stdout, "%s\n", result.ParentEngagementID)
	}
	writeHireStarted(stderr, result.ParentEngagementID, beadID, spawned)
	if spawned == 0 {
		fmt.Fprintln(stderr, "peer hire redispatch: no voice could start")
		return exitTransactionError
	}
	return exitOK
}
