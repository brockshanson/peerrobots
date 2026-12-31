// ask_kill_cmd.go implements `peer ask kill <engagement-id> [--json]
// [--confirm-stranded]`.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
)

type askKillOutput struct {
	Kind              string   `json:"kind"`
	EngagementID      string   `json:"engagement_id"`
	Outcome           string   `json:"outcome"`
	TerminalState     string   `json:"terminal_state,omitempty"`
	Signaled          bool     `json:"signaled"`
	ConfirmedStranded bool     `json:"confirmed_stranded"`
	Warnings          []string `json:"warnings,omitempty"`
}

func runAskKill(args []string, stdout, stderr *os.File) int {
	jsonOut := false
	confirmStranded := false
	positionals := make([]string, 0, 1)
	for _, arg := range args {
		switch arg {
		case "--json":
			if jsonOut {
				return askKillUsageError(stdout, stderr, true, "--json may be given only once")
			}
			jsonOut = true
		case "--confirm-stranded":
			if confirmStranded {
				return askKillUsageError(stdout, stderr, jsonOut, "--confirm-stranded may be given only once")
			}
			confirmStranded = true
		case "-h", "--help", "help":
			if len(args) != 1 {
				return askKillUsageError(stdout, stderr, jsonOut, "--help does not combine with other arguments")
			}
			fmt.Fprint(stdout, askKillUsage)
			return exitOK
		default:
			if strings.HasPrefix(arg, "-") {
				return askKillUsageError(stdout, stderr, jsonOut, "unknown flag "+arg)
			}
			positionals = append(positionals, arg)
		}
	}
	if len(positionals) != 1 {
		return askKillUsageError(stdout, stderr, jsonOut, "requires exactly one <engagement-id>")
	}

	getenv := os.Getenv
	id, code, ok := resolveCLIDelegationID(stdout, stderr, "ask kill", registryRootFromEnv(getenv), positionals[0], jsonOut)
	if !ok {
		return code
	}
	positionals[0] = id
	opts := engage.AskOptions{
		RegistryRoot: registryRootFromEnv(getenv),
		BlobRoot:     blobRootFromEnv(getenv),
		EnvelopeRoot: envelopeRootFromEnv(getenv),
		LogDir:       logDirFromEnv(getenv),
		SessionID:    sessionIDFromEnv(getenv),
		RunID:        runIDFromEnv(getenv),
		Stderr:       stderr,
	}
	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		reportIDCLIError(stdout, stderr, "ask kill", "open event writer", positionals[0], err, jsonOut)
		return exitTransactionError
	}
	var result *engage.AskKillResult
	if confirmStranded {
		result, err = engage.ConfirmStrandedAsk(opts, events, positionals[0])
	} else {
		result, err = engage.KillAsk(opts, events, positionals[0])
	}
	if err != nil {
		reportIDCLIError(stdout, stderr, "ask kill", "command failed", positionals[0], err, jsonOut)
		return exitTransactionError
	}

	if jsonOut {
		out := askKillOutput{
			Kind:              "ask_kill",
			EngagementID:      result.EngagementID,
			Signaled:          result.Signaled,
			ConfirmedStranded: result.ConfirmedStranded,
			Warnings:          result.Warnings,
		}
		if result.NoOp {
			out.Outcome = "nothing_to_kill"
			out.TerminalState = result.Outcome
		} else {
			out.Outcome = result.Outcome
		}
		if err := json.NewEncoder(stdout).Encode(out); err != nil {
			reportCLIError(stderr, "ask kill", "write json", err)
			return exitTransactionError
		}
	} else if result.NoOp {
		fmt.Fprintf(stdout, "%s\n", result.EngagementID)
		if result.Signaled {
			fmt.Fprintf(stderr, "peer ask kill: %s ended after the signal (%s)\n", result.EngagementID, result.Outcome)
		} else {
			fmt.Fprintf(stderr, "peer ask kill: %s had already ended (%s)\n", result.EngagementID, result.Outcome)
		}
	} else if result.ConfirmedStranded {
		fmt.Fprintf(stdout, "%s\n", result.EngagementID)
		fmt.Fprintf(stderr, "peer ask kill: %s closed; nothing was signalled\n", result.EngagementID)
	} else if result.Outcome == "not_signalled" {
		fmt.Fprintf(stdout, "%s\n", result.EngagementID)
		fmt.Fprintf(stderr, "peer ask kill: %s was not signalled and is still open\n", result.EngagementID)
	} else {
		fmt.Fprintf(stdout, "%s\n", result.EngagementID)
		fmt.Fprintf(stderr, "peer ask kill: stopped %s\n", result.EngagementID)
	}
	for _, warning := range result.Warnings {
		fmt.Fprintln(stderr, "peer ask kill: warning:", warning)
	}
	if len(result.Warnings) > 0 {
		return exitPartialKill
	}
	return exitOK
}

func askKillUsageError(stdout, stderr *os.File, jsonOut bool, message string) int {
	reportCLIError(stderr, "ask kill", "command failed", fmt.Errorf("%s", message))
	if jsonOut {
		writeAskCLIError(stdout, "usage_error", message, "")
	}
	return exitUsage
}

const askKillUsage = `usage: peer ask kill <id> [--json] [--confirm-stranded]

Stop a detached ask and record it as cancelled. Run it on the machine that
started the ask. ask --timeout only stops waiting; this stops the agent.

  --confirm-stranded  close the record without signalling anything, for an ask
                      whose process cannot be found. A saved answer is kept
  --json              one JSON object
`
