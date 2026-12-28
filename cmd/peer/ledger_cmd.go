package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"os"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/ledger"
)

var readLedgerMeter = ledger.CodexBar

func runLedger(args []string, stdout, stderr *os.File) int {
	jsonOut, args, err := ledgerJSONFlag(args)
	if err != nil {
		reportCLIError(stderr, "ledger", "command failed", err)
		return exitUsage
	}
	if len(args) == 0 {
		return exitUsage
	}
	dir, since, positional, err := ledgerFlags(args[1:])
	for _, arg := range args[1:] {
		if arg == "--dir" || strings.HasPrefix(arg, "--dir=") {
			fmt.Fprintln(stderr, "peer: warning: ledger --dir is deprecated; use PEERROBOTS_DIR instead")
			break
		}
	}
	if err != nil {
		reportCLIError(stderr, "ledger", "command failed", err)
		return exitUsage
	}
	opts := ledger.QueryOptions{Root: dir, Since: since}
	switch args[0] {
	case "seats":
		if len(positional) != 0 {
			fmt.Fprintln(stderr, "peer ledger: seats takes no positional arguments")
			return exitUsage
		}
		summaries, err := ledger.Seats(opts)
		if err != nil {
			reportCLIError(stderr, "ledger", "ledger seats", err)
			return exitTransactionError
		}
		if jsonOut {
			if err := json.NewEncoder(stdout).Encode(summaries); err != nil {
				reportCLIError(stderr, "ledger", "ledger json", err)
				return exitTransactionError
			}
			return exitOK
		}
		meter, err := readLedgerMeter(context.Background())
		if err != nil {
			meter = nil
		}
		fmt.Fprint(stdout, ledger.FormatSeats(summaries, meter))
		return exitOK
	case "bead":
		if len(positional) != 1 {
			fmt.Fprintln(stderr, "peer ledger: bead requires exactly one <bead-id>")
			return exitUsage
		}
		summaries, err := ledger.Bead(opts, positional[0])
		if err != nil {
			reportCLIError(stderr, "ledger", "ledger bead", err)
			return exitTransactionError
		}
		if jsonOut {
			if err := json.NewEncoder(stdout).Encode(summaries); err != nil {
				reportCLIError(stderr, "ledger", "ledger json", err)
				return exitTransactionError
			}
			return exitOK
		}
		fmt.Fprint(stdout, ledger.FormatBead(positional[0], summaries))
		return exitOK
	default:
		fmt.Fprintf(stderr, "peer ledger: unknown ledger query %q (want seats or bead)\n", args[0])
		return exitUsage
	}
}

func ledgerFlags(args []string) (string, *time.Time, []string, error) {
	dir := stateroot.Resolve()
	var since *time.Time
	var positional []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		value, hasValue := "", false
		switch {
		case arg == "--dir" || arg == "--since":
			if i+1 >= len(args) || strings.HasPrefix(args[i+1], "--") {
				return "", nil, nil, fmt.Errorf("%s requires a value", arg)
			}
			i++
			value, hasValue = args[i], true
		case strings.HasPrefix(arg, "--dir="):
			value, hasValue = strings.TrimPrefix(arg, "--dir="), true
			if value == "" {
				return "", nil, nil, fmt.Errorf("--dir requires a value")
			}
		case strings.HasPrefix(arg, "--since="):
			value, hasValue = strings.TrimPrefix(arg, "--since="), true
			if value == "" {
				return "", nil, nil, fmt.Errorf("--since requires a value")
			}
		}
		if !hasValue {
			positional = append(positional, arg)
			continue
		}
		switch {
		case strings.HasPrefix(arg, "--dir"):
			dir = value
		case strings.HasPrefix(arg, "--since"):
			duration, err := time.ParseDuration(value)
			if err != nil || duration <= 0 {
				return "", nil, nil, fmt.Errorf("--since must be a positive Go duration, got %q", value)
			}
			start := time.Now().Add(-duration)
			since = &start
		}
	}
	return dir, since, positional, nil
}

func ledgerJSONFlag(args []string) (bool, []string, error) { return classifyCLITokens(args, "ledger") }
