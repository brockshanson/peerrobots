package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/resultjson"
	"github.com/peerrobots/peerrobots/internal/peer/status"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

const waitPollInterval = 50 * time.Millisecond

var queryWaitStatus = status.Query
var queryWaitReadiness = status.WaitReadiness

func runWait(args []string, stdout, stderr *os.File) int {
	engagementID, timeout, jsonOut, err := waitFlags(args)
	if err != nil {
		reportCLIError(stderr, "wait", "command failed", err)
		return exitUsage
	}

	getenv := os.Getenv
	registryRoot := registryRootFromEnv(getenv)
	if resolved, code, ok := resolveCLIDelegationID(stdout, stderr, "wait", registryRoot, engagementID, jsonOut); !ok {
		return code
	} else {
		engagementID = resolved
	}
	opts := status.Options{
		RegistryRoot:     registryRoot,
		EnvelopeRoot:     envelopeRootFromEnv(getenv),
		LogDir:           logDirFromEnv(getenv),
		EngagementID:     engagementID,
		IncludeTerminal:  true,
		SkipChangedPaths: true,
	}
	report, err := waitForReport(opts, timeout)
	if err != nil {
		reportIDCLIError(stdout, stderr, "wait", "registry unreadable", engagementID, err, jsonOut)
		return exitTransactionError
	}
	if jsonOut {
		data, err := status.FormatJSON(report)
		if err != nil {
			reportCLIError(stderr, "wait", "wait json", err)
			return exitTransactionError
		}
		fmt.Fprintln(stdout, data)
	}
	if report.Wait.Ended == "deadline" {
		writeStillRunning(stderr, "wait", engagementID, timeout)
		return exitWaitTimeout
	}
	if !jsonOut {
		writeStatusDetail(stdout, report, resultEnvelopeRoot(getenv))
	}
	return exitOK
}

func waitForReport(opts status.Options, timeout time.Duration) (*status.Report, error) {
	started := time.Now()
	deadline := started.Add(timeout)
	for {
		probe, err := queryWaitReadiness(opts)
		if err != nil {
			return nil, err
		}
		expired := timeout > 0 && !time.Now().Before(deadline)
		if waitTerminal(probe) || expired {
			report, err := queryWaitStatus(opts)
			if err != nil {
				return nil, err
			}
			if len(report.Snapshots) != 1 {
				return nil, fmt.Errorf("status returned %d snapshots for %s", len(report.Snapshots), opts.EngagementID)
			}
			terminal := waitTerminal(report.Snapshots[0])
			if terminal || expired {
				reason := "deadline"
				if terminal {
					reason = "terminal"
				}
				report.Wait = &resultjson.WaitOutcome{Ended: reason, WaitedMS: time.Since(started).Milliseconds()}
				return report, nil
			}
		}
		delay := waitPollInterval
		if timeout > 0 {
			delay = min(delay, time.Until(deadline))
		}
		time.Sleep(delay)
	}
}

// waitTerminal is stricter than status's displayed LeaseState. Evaluate
// intentionally lets a terminal registry row win over a still-present lease,
// so LeaseState can already be idle/error/retired while the worker is still
// appending its terminal receipt and has not stopped its supervisor. A waiter
// promises the producer boundary, not merely the row's early terminal write.
func waitTerminal(snapshot status.Snapshot) bool {
	if snapshot.LeaseState == supervisor.StateAbandoned {
		return true
	}
	if !snapshot.State.Terminal() {
		return false
	}
	if !snapshot.LeasePresent {
		return true
	}
	return staleTerminalLease(snapshot)
}

func staleTerminalLease(snapshot status.Snapshot) bool {
	if expiresAt, err := time.Parse(time.RFC3339, snapshot.LeaseExpiresAt); err == nil && !time.Now().Before(expiresAt) {
		return true
	}
	if snapshot.LeasePID <= 0 {
		return false
	}
	host, err := os.Hostname()
	if err != nil {
		host = "unknown"
	}
	return snapshot.LeaseHost == host && !supervisor.DefaultPidProbe(snapshot.LeasePID)
}

func waitArgs(args []string) (string, time.Duration, error) {
	id, timeout, _, err := waitFlags(args)
	return id, timeout, err
}

func waitFlags(args []string) (engagementID string, timeout time.Duration, jsonOut bool, err error) {
	var positional []string
	timeoutSet := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json":
			if jsonOut {
				return "", 0, false, fmt.Errorf("--json may be given only once")
			}
			jsonOut = true
		case arg == "--timeout":
			timeoutSet = true
			i++
			if i >= len(args) || strings.HasPrefix(args[i], "--") {
				return "", 0, false, fmt.Errorf("--timeout requires a positive duration")
			}
			timeout, err = time.ParseDuration(args[i])
		case strings.HasPrefix(arg, "--timeout="):
			timeoutSet = true
			timeout, err = time.ParseDuration(strings.TrimPrefix(arg, "--timeout="))
		case strings.HasPrefix(arg, "--"):
			return "", 0, false, fmt.Errorf("unknown flag %q", arg)
		default:
			positional = append(positional, arg)
		}
		if err != nil {
			return "", 0, false, fmt.Errorf("invalid --timeout: %w", err)
		}
	}
	if len(positional) != 1 {
		return "", 0, false, fmt.Errorf("missing engagement id (peer status lists them)")
	}
	if timeoutSet && timeout <= 0 {
		return "", 0, false, fmt.Errorf("--timeout must be positive")
	}
	return positional[0], timeout, jsonOut, nil
}
