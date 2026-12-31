package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultjson"
	"github.com/peerrobots/peerrobots/internal/peer/status"
)

// Zero means the flag was absent.
func extractAskTimeoutFlag(args []string) (timeout time.Duration, rest []string, err error) {
	rest = make([]string, 0, len(args))
	set := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		var raw string
		switch {
		case arg == "--timeout":
			if i+1 >= len(args) {
				return 0, nil, fmt.Errorf("--timeout requires a positive duration")
			}
			i++
			raw = args[i]
		case strings.HasPrefix(arg, "--timeout="):
			raw = strings.TrimPrefix(arg, "--timeout=")
		default:
			rest = append(rest, arg)
			continue
		}
		if set {
			return 0, nil, fmt.Errorf("--timeout may be given only once")
		}
		set = true
		d, perr := time.ParseDuration(raw)
		if perr != nil {
			// Not %w: cliErrorMessage shows only the innermost error
			// outside PEER_DEBUG, which would drop the flag's name.
			return 0, nil, fmt.Errorf("invalid --timeout %q: want a Go duration such as 90s or 10m", raw)
		}
		if d <= 0 {
			return 0, nil, fmt.Errorf("--timeout must be positive")
		}
		timeout = d
	}
	return timeout, rest, nil
}

func defaultAskTimeout(seat string, getenv func(string) string) (time.Duration, error) {
	perSeat := "PEER_ASK_TIMEOUT_" + strings.ToUpper(strings.ReplaceAll(seat, "-", "_"))
	for _, name := range []string{perSeat, "PEER_ASK_TIMEOUT"} {
		raw := strings.TrimSpace(getenv(name))
		if raw == "" {
			continue
		}
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return 0, fmt.Errorf("invalid %s=%q: want a positive Go duration such as 90s or 10m", name, raw)
		}
		return d, nil
	}
	return 0, nil
}

// Not a cli_error: the wait ran out and the engagement is still live.
type askTimeoutOutput struct {
	Budget                *engage.AskBudget       `json:"budget"`
	Kind                  string                  `json:"kind"`
	EngagementID          string                  `json:"engagement_id"`
	ReviewSkipped         []string                `json:"review_skipped,omitempty"`
	Timeout               string                  `json:"timeout"`
	StillRunning          bool                    `json:"still_running"`
	Next                  []string                `json:"next"`
	NextCheckAfterSeconds int                     `json:"next_check_after_seconds"`
	Hint                  string                  `json:"hint"`
	Wait                  *resultjson.WaitOutcome `json:"wait,omitempty"`
}

func awaitTimedAsk(stdout, stderr *os.File, jsonOut bool, opts engage.AskOptions, id string, timeout time.Duration, budgets ...*engage.AskBudget) int {
	return awaitTimedAskWithReviewSkipped(stdout, stderr, jsonOut, opts, id, timeout, nil, budgets...)
}

func awaitTimedAskWithReviewSkipped(stdout, stderr *os.File, jsonOut bool, opts engage.AskOptions, id string, timeout time.Duration, reviewSkipped []string, budgets ...*engage.AskBudget) int {
	var b *engage.AskBudget
	if len(budgets) > 0 {
		b = budgets[0]
	}
	query := status.Options{
		RegistryRoot:    opts.RegistryRoot,
		EnvelopeRoot:    opts.EnvelopeRoot,
		LogDir:          opts.LogDir,
		EngagementID:    id,
		IncludeTerminal: true,
	}
	report, err := waitForReport(query, timeout)
	if err != nil {
		reportAskTransaction(stdout, stderr, jsonOut, &engage.AskTransactionError{Cause: err, Budget: b, EngagementID: id})
		return exitTransactionError
	}
	if report.Wait.Ended == "terminal" {
		return finishTimedAskWithReviewSkipped(stdout, stderr, jsonOut, opts, id, reviewSkipped, b)
	}
	return reportAskTimeoutWithReviewSkipped(stdout, stderr, jsonOut, id, timeout, report.Freshness.NextCheckAfterSeconds, reviewSkipped, b)
}

func reportAskTimeout(stdout, stderr *os.File, jsonOut bool, id string, timeout time.Duration, nextCheck int, budgets ...*engage.AskBudget) int {
	return reportAskTimeoutWithReviewSkipped(stdout, stderr, jsonOut, id, timeout, nextCheck, nil, budgets...)
}

func reportAskTimeoutWithReviewSkipped(stdout, stderr *os.File, jsonOut bool, id string, timeout time.Duration, nextCheck int, reviewSkipped []string, budgets ...*engage.AskBudget) int {
	var b *engage.AskBudget
	if len(budgets) > 0 {
		b = budgets[0]
	}
	next := []string{"peer result " + id, "peer wait " + id}
	if jsonOut {
		json.NewEncoder(stdout).Encode(askTimeoutOutput{
			Kind:                  "timeout",
			Budget:                b,
			EngagementID:          id,
			ReviewSkipped:         reviewSkipped,
			Timeout:               timeout.String(),
			StillRunning:          true,
			Next:                  next,
			NextCheckAfterSeconds: nextCheck,
			Hint:                  askTimeoutHint(id, timeout),
		})
	}
	if !jsonOut {
		writeAskBudgetDisclosure(stderr, b)
	}
	writeStillRunning(stderr, "ask", id, timeout)
	return exitWaitTimeout
}

func finishTimedAsk(stdout, stderr *os.File, jsonOut bool, opts engage.AskOptions, id string, budgets ...*engage.AskBudget) int {
	return finishTimedAskWithReviewSkipped(stdout, stderr, jsonOut, opts, id, nil, budgets...)
}

func finishTimedAskWithReviewSkipped(stdout, stderr *os.File, jsonOut bool, opts engage.AskOptions, id string, reviewSkipped []string, budgets ...*engage.AskBudget) int {
	var b *engage.AskBudget
	if len(budgets) > 0 {
		b = budgets[0]
	}
	env, _, _, err := loadEnvelopeTurn(opts.EnvelopeRoot, id, 0)
	if err != nil {
		err = errors.Join(err, fmt.Errorf("detached worker log: %s.stderr.log under %s; see peer status %s", id, opts.EnvelopeRoot, id))
		reportAskTransaction(stdout, stderr, jsonOut, &engage.AskTransactionError{Cause: err, Budget: b, EngagementID: id})
		return exitTransactionError
	}
	budget, budgetErr := engage.ReadAskBudget(context.Background(), opts.RegistryRoot, id)
	if budgetErr != nil {
		return reportAskTransaction(stdout, stderr, jsonOut, &engage.AskTransactionError{Cause: budgetErr, Budget: b, EngagementID: id})
	}
	if b != nil {
		budget = b
	}
	result := &engage.AskResult{Budget: budget,
		EngagementID: id,
		Envelope:     env,
		Failed:       env.Status != envelope.StatusSuccess,
		Refused:      env.Status == envelope.StatusRefused,
	}
	if row, err := registry.LoadForReading(opts.RegistryRoot, id); err == nil {
		result.DelegationID = row.DelegationID
	}
	return finishAsk(stdout, stderr, jsonOut, result, reviewSkipped...)
}

func finishAsk(stdout, stderr *os.File, jsonOut bool, result *engage.AskResult, reviewSkipped ...string) int {
	if jsonOut {
		code := writeAskCompletedWithReviewSkipped(stdout, stderr, result, reviewSkipped)
		if code == exitOK && result.Envelope.Status == envelope.StatusSuccess {
			writeAskFollowup(stderr, followupID(result), result.Envelope.Turn)
		}
		return code
	}
	if askHumanView(stdout, stderr, result) {
		return writeAskHuman(stdout, stderr, result, "ask")
	}
	success := !result.Refused && !result.Failed && result.Envelope.Status == envelope.StatusSuccess
	if !success {
		writeAskBudgetDisclosure(stderr, result.Budget)
	}
	printResult(stdout, stderr, result, "ask")
	if success {
		writeAskBudgetDisclosure(stderr, result.Budget)
		if askPrintsFindings {
			writeAskFindings(stderr, result)
		}
		writeAskFollowUpHint(stderr, result)
		writeAskFollowup(stderr, followupID(result), result.Envelope.Turn)
	}
	return askExitCode(result)
}

func askTimeoutHint(id string, timeout time.Duration) string {
	return fmt.Sprintf("Still running after %s; no answer yet. Check progress with peer_status id %s (CLI: peer status %s) and read the answer with peer_result id %s once it finishes (CLI: peer result %s).", timeout, id, id, id, id)
}
