// hire_kill_cmd.go implements `peer hire kill <parent-id> [--remove-worktrees] [--json]`:
// the operator lever to terminate a stuck detached hire's parent and
// every live voice, idempotently, without picking a winner — unless every
// voice is already terminal and undecided, in which case
// engage.KillParentHire attempts the election it already holds the
// marker for. Same CLI shape as runHireFinish (main.go:955): a hire
// sub-verb dispatched from runHire, not a seat.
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
	"github.com/peerrobots/peerrobots/internal/peer/gate"
	"github.com/peerrobots/peerrobots/internal/peer/hireauth"
)

var killParentHire = engage.KillParentHire

func extractRemoveWorktreesFlag(args []string) (remove bool, rest []string, err error) {
	rest = make([]string, 0, len(args))
	for _, arg := range args {
		switch arg {
		case "--remove-worktrees":
			if remove {
				return false, nil, fmt.Errorf("--remove-worktrees may be given only once")
			}
			remove = true
		default:
			rest = append(rest, arg)
		}
	}
	return remove, rest, nil
}

func runHireKill(args []string, stdout, stderr *os.File) int {
	originalArgs := args
	jsonOut, args, err := extractJSONFlag(args)
	if err != nil {
		reportHireKillError(stdout, stderr, hasJSONFlag(originalArgs), "usage_error", "", "command failed", err)
		return exitUsage
	}
	devBuild, args, err := extractDevBuildFlag(args)
	if err != nil {
		reportHireKillError(stdout, stderr, jsonOut, "usage_error", "", "command failed", err)
		return exitUsage
	}
	if code := devBuildGate(devBuild, stderr); code != exitOK {
		if jsonOut {
			writeAskCLIError(stdout, "usage_error", "--dev-build is only available to a development build", "")
		}
		return code
	}
	removeWorktrees, args, err := extractRemoveWorktreesFlag(args)
	if err != nil {
		reportHireKillError(stdout, stderr, jsonOut, "usage_error", "", "command failed", err)
		return exitUsage
	}
	if len(args) != 1 {
		reportHireKillError(stdout, stderr, jsonOut, "usage_error", "", "command failed", fmt.Errorf("name one <id>"))
		return exitUsage
	}
	getenv := os.Getenv
	id, code, ok := resolveCLIDelegationID(stdout, stderr, "hire kill", registryRootFromEnv(getenv), args[0], jsonOut)
	if !ok {
		return code
	}
	args = []string{id}
	row, loadErr := loadCLIEngagementToChange(registryRootFromEnv(getenv), args[0])
	if loadErr != nil {
		err = loadErr
		reportIDCLIError(stdout, stderr, "hire kill", "engagement unavailable", args[0], err, jsonOut)
		return exitTransactionError
	}
	if code := storedLedgerGate("kill", hireNoBead(getenv, devBuild), row, stdout, stderr, jsonOut); code != exitOK {
		return code
	}
	opts := engage.HireOptions{
		RegistryRoot: registryRootFromEnv(getenv),
		BlobRoot:     blobRootFromEnv(getenv),
		EnvelopeRoot: envelopeRootFromEnv(getenv),
		RepoRoot:     ".",
		ArchiveRoot:  archiveRootFromEnv(getenv),
		LogDir:       logDirFromEnv(getenv),
		SessionID:    sessionIDFromEnv(getenv),
		RunID:        runIDFromEnv(getenv),
		Judge:        gate.ClaudeJudge{},
		Stderr:       stderr,
	}
	if repoRoot, err := gitToplevel(); err == nil {
		opts.RepoRoot = repoRoot
	}
	if row.SkipsSharedLedger() {
		opts.BeadRunner = bead.NoopRunner{}
	} else {
		opts.BeadRunner = bead.CLIRunner{}
	}
	if opts.BeadActor, err = resolveHireActorMode("", row, getenv, devBuild); err != nil {
		reportHireKillError(stdout, stderr, jsonOut, "refused", args[0], "refusing", err)
		return exitRefused
	}
	opts, err = prepareRecoveredHireOptions(context.Background(), row, opts)
	if err != nil {
		reportHireKillError(stdout, stderr, jsonOut, "transaction_failed", args[0], "authority unavailable", err)
		return exitTransactionError
	}
	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		reportHireKillError(stdout, stderr, jsonOut, "transaction_failed", args[0], "open event writer", err)
		return exitTransactionError
	}

	result, err := killParentHire(context.Background(), opts, events, args[0], removeWorktrees)
	if err != nil {
		if hireauth.IsRefusal(err) {
			reportHireKillError(stdout, stderr, jsonOut, "refused", args[0], "refusing", err, result)
			return exitRefused
		}
		if errors.Is(err, engage.ErrGateAlreadyClaimed) {
			reportHireKillError(stdout, stderr, jsonOut, "transaction_failed", args[0], "command failed", err, result)
			return exitPartialKill
		}
		reportHireKillError(stdout, stderr, jsonOut, "transaction_failed", args[0], "command failed", err, result)
		return exitTransactionError
	}

	if jsonOut {
		out := hireKillOutputFromResult(result)
		if err := json.NewEncoder(stdout).Encode(out); err != nil {
			reportHireKillError(stdout, stderr, true, "transaction_failed", args[0], "write json", err)
			return exitTransactionError
		}
		if len(result.Warnings) > 0 {
			return exitPartialKill
		}
		return exitOK
	}

	fmt.Fprintf(stdout, "%s\n", args[0])
	writeKillHuman(stderr, result)
	return reportHireKillWarnings(stderr, result.Warnings)
}

type hireKillOutput struct {
	Kind               string                   `json:"kind"`
	ParentEngagementID string                   `json:"parent_engagement_id"`
	BeadID             *string                  `json:"bead_id"`
	Outcome            string                   `json:"outcome"`
	NoOp               bool                     `json:"no_op"`
	Voices             []engage.KillVoiceResult `json:"voices"`
	Warnings           []string                 `json:"warnings"`
}

func hireKillOutputFromResult(result *engage.KillResult) hireKillOutput {
	out := hireKillOutput{
		Kind:               "hire_abandon",
		ParentEngagementID: result.ParentEngagementID,
		BeadID:             result.BeadID,
		Outcome:            result.Outcome,
		NoOp:               result.NoOp,
		Voices:             result.Voices,
		Warnings:           result.Warnings,
	}
	if out.Warnings == nil {
		out.Warnings = []string{}
	}
	if out.Voices == nil {
		out.Voices = []engage.KillVoiceResult{}
	}
	return out
}

type hireKillCLIError struct {
	Budget *engage.AskBudget `json:"budget"`
	Kind   string            `json:"kind"`
	Error  struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
	EngagementID string          `json:"engagement_id,omitempty"`
	Partial      *hireKillOutput `json:"partial,omitempty"`
}

func reportHireKillError(stdout, stderr *os.File, asJSON bool, code, id, context string, err error, partial ...*engage.KillResult) {
	message := reportCLIError(stderr, "hire kill", context, err)
	if asJSON {
		out := hireKillCLIError{Kind: "cli_error", EngagementID: id}
		out.Error.Code = code
		out.Error.Message = message
		if len(partial) > 0 && partial[0] != nil && len(partial[0].Voices) > 0 {
			report := hireKillOutputFromResult(partial[0])
			out.Partial = &report
		}
		_ = json.NewEncoder(stdout).Encode(out)
	}
}

func reportHireKillWarnings(stderr *os.File, warnings []string) int {
	for _, warning := range warnings {
		fmt.Fprintln(stderr, "peer hire kill: warning:", warning)
	}
	if len(warnings) > 0 {
		return exitPartialKill
	}
	return exitOK
}
