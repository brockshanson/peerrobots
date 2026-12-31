package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/peerrobots/peerrobots/internal/peer/askbudget"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

func askErrorFacts(err error) (int, string, string, *engage.AskBudget) {
	code, kind, id := exitTransactionError, "transaction_failed", ""
	var b *engage.AskBudget
	var transaction *engage.AskTransactionError
	if errors.As(err, &transaction) {
		b = transaction.Budget
		id = transaction.EngagementID
	}
	var admission *askbudget.Error
	if errors.As(err, &admission) {
		kind = admission.Code
		switch kind {
		case "budget_exceeded":
			code = exitRefused
			id = ""
		case "budget_config_invalid":
			code = exitUsage
		}
	}
	return code, kind, id, b
}

func askBudgetFacts(b *engage.AskBudget) (mode string, count, limit, window int) {
	mode = "unknown"
	if b.Decision != nil {
		mode = b.Decision.Mode
		count = b.Decision.CountAfter
		limit = b.Decision.Limit
		window = b.Decision.WindowSeconds
	}
	if b.Ticket != nil {
		mode = b.Ticket.Mode
		count = b.Ticket.CountAfter
		limit = b.Ticket.Limit
		window = b.Ticket.WindowSeconds
	}
	if b.Policy != nil {
		mode = "enforced"
		if b.Policy.Off {
			mode = "off"
		}
		limit = b.Policy.Limit
		window = b.Policy.WindowSeconds
	}
	return
}

func writeAskBudgetDisclosure(stderr *os.File, b *engage.AskBudget) {
	if b == nil {
		return
	}
	mode, count, limit, window := askBudgetFacts(b)
	if b.Uncertain {
		fmt.Fprintf(stderr, "peer: ask limit %s; the count may be wrong, check peer status before asking again\n", mode)
		return
	}
	if b.Source == "stored_ticket" {
		fmt.Fprintln(stderr, "peer: count from the first call, not now")
	}
	writeWrapped(stderr, "peer: ", fmt.Sprintf("ask admission %s: %d of %d %s (PEER_ASK_LIMIT)", mode, count, limit, admissionWindow(window)), outputWidth())
}
func reportAskTransaction(stdout, stderr *os.File, jsonOut bool, err error) int {
	if code, ok := reportRoleError(stdout, stderr, "ask", jsonOut, "", err); ok {
		return code
	}
	code, kind, id, b := askErrorFacts(err)
	message := "engagement transaction failed"
	switch kind {
	case "budget_exceeded":
		message = "shared workspace admission pool limit reached; wait for the rolling window or adjust PEER_ASK_LIMIT"
	case "budget_config_invalid":
		message = "invalid ask admission configuration; check PEER_ASK_LIMIT and PEER_ASK_WINDOW_SECONDS"
	case "budget_evidence_invalid":
		message = "ask admission history is invalid; inspect the local engagement store before another request"
	case "budget_io_error", "budget_locked", "budget_deadline_exceeded", "budget_already_admitted":
		message = "ask admission could not be established; inspect recorded custody before another request"
		if id == "" && b == nil {
			message = askNotCounted(err, message)
		}
	}
	if kind == "transaction_failed" || errors.As(err, new(*stateroot.LinkedError)) {
		message = cliErrorMessage(message, err)
	}
	fmt.Fprintf(stderr, "peer ask: %s\n", message)
	if jsonOut {
		writeAskCLIError(stdout, kind, message, id, b)
	} else {
		writeAskBudgetDisclosure(stderr, b)
	}
	return code
}

func askNotCounted(err error, otherwise string) string {
	var e *askbudget.Error
	if !errors.As(err, &e) || e.Uncertain {
		return otherwise
	}
	switch e.Code {
	case "budget_locked":
		if e.Job != "" {
			return fmt.Sprintf("job %s is being saved, or peer was stopped while saving it; nothing was started or counted. Ask again in a minute; if that doesn't help, run peer ack %s", e.Job, e.Job)
		}
		return "another peer command held a record this ask needs for too long; nothing was started or counted, so you can ask again"
	case "budget_deadline_exceeded":
		return "saving this ask took too long, probably because the disk is slow; nothing was started or counted, so you can ask again"
	}
	return otherwise
}

func admissionWindow(seconds int) string {
	switch seconds {
	case 3600:
		return "this hour"
	case 86400:
		return "today"
	}
	return fmt.Sprintf("per %ds", seconds)
}
