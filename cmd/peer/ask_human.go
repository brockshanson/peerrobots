package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/askbudget"
	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/findings"
	"github.com/peerrobots/peerrobots/internal/peer/judge"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultjson"
)

func askHumanView(stdout, stderr *os.File, result *engage.AskResult) bool {
	return result.Envelope != nil &&
		isTerminal(stdout) && isTerminal(stderr)
}

func writeAskHuman(stdout, stderr *os.File, result *engage.AskResult, verb string) int {
	env := result.Envelope
	if env.Response == nil {
		return writeAskNoAnswer(stderr, result, verb)
	}
	data, err := blob.ReadResponse(blobRootFromEnv(os.Getenv), env.Response.SHA256, env.Response.BlobPath)
	if err != nil {
		reportCLIError(stderr, verb, "saved answer unreadable", err)
		return exitTransactionError
	}
	writeTurnHeader(stderr, env, env.Turn, result.EngagementID, false)
	writeRule(stderr)
	shown, unread := false, ""
	if askPrintsFindings {
		doc := findings.Build(result.EngagementID, env.Turn, &findings.Response{SHA256: env.Response.SHA256, Bytes: env.Response.Bytes}, string(data))
		if shown = doc.Status == findings.StatusParsed; shown {
			writeFindingsHuman(stdout, "", doc, outputWidth())
		} else {
			unread = doc.Error
		}
	}
	if !shown {
		writeAnswer(stdout, data)
	}
	writeRule(stderr)
	fmt.Fprintln(stderr, askSpendLine(env, result.Budget))
	notes := turnNotes(env, rowVerb(result.EngagementID))
	if unread != "" {
		notes = append(notes, labelled{label: "findings", text: "not readable: " + unread})
	}
	writeLabelled(stderr, notes...)
	fmt.Fprintln(stderr)
	id := hintID(stderr, result.EngagementID)
	next := []labelled{followUpRow(result, id)}
	if shown {
		next = append(next, labelled{label: "answer", text: "peer result " + id, command: true})
	}
	if env.Status == envelope.StatusSuccess && canJudge(result.EngagementID) {
		next = append(next, labelled{label: "check", text: "peer judge " + id, command: true})
	}
	writeLabelled(stderr, append(next, labelled{label: "done", text: resultjson.AckCommand(id, env.Turn), command: true})...)
	if env.Status != envelope.StatusSuccess {
		return askExitCode(result)
	}
	return exitOK
}

func writeAskNoAnswer(stderr *os.File, result *engage.AskResult, verb string) int {
	env := result.Envelope
	code, message := errorFacts(env)
	started := env.Status != envelope.StatusRefused || env.Usage.Availability == envelope.UsageReported
	if started {
		writeTurnHeader(stderr, env, env.Turn, result.EngagementID, false)
		fmt.Fprintln(stderr)
	}
	next := append(noAnswerRows(stderr, env, result.EngagementID, nil), refusalRows(code, message)...)
	writeCodedError(stderr, verb, code, strings.TrimSuffix(message, engage.UnfencedRemedy), next...)
	return askExitCode(result)
}

func rowVerb(id string) string {
	row, err := registry.LoadForReading(registryRootFromEnv(os.Getenv), id)
	if err != nil {
		return ""
	}
	return row.Verb
}

func askExitCode(result *engage.AskResult) int {
	switch {
	case result.Refused:
		return exitRefused
	case result.Failed:
		return exitProviderFailed
	default:
		return exitOK
	}
}

func errorFacts(env *envelope.Envelope) (code, message string) {
	if env.Error == nil {
		return "unknown", "no error detail was recorded"
	}
	return env.Error.Code, env.Error.Message
}

func askSpendLine(env *envelope.Envelope, b *engage.AskBudget) string {
	line := spendLine(env)
	if b == nil {
		return line
	}
	mode, count, limit, window := askBudgetFacts(b)
	switch {
	case b.Uncertain:
		return line + "  ask count uncertain"
	case b.Source == "stored_ticket" || mode != askbudget.ModeEnforced:
		return line
	}
	return line + fmt.Sprintf("  ask %d/%d %s", count, limit, admissionWindow(window))
}

func followUpRow(result *engage.AskResult, id string) labelled {
	row, _ := registry.LoadForReading(registryRootFromEnv(os.Getenv), result.EngagementID)
	if resultjson.Resumable(row) {
		return labelled{label: "reply", text: "peer nudge " + id + " '" + resultjson.FollowUpPlaceholder + "'", command: true}
	}
	return labelled{label: "new ask", text: "peer ask " + result.Envelope.Seat + " '" + resultjson.FollowUpPlaceholder + "'", command: true}
}

// Documented as stable: scripts match the piped wording below.
func writeAskFollowUpHint(stderr *os.File, result *engage.AskResult) {
	row, _ := registry.LoadForReading(registryRootFromEnv(os.Getenv), result.EngagementID)
	text := "new ask: peer ask " + result.Envelope.Seat + " -- '" + resultjson.FollowUpPlaceholder + "' (won't see this answer)"
	if resultjson.Resumable(row) {
		text = "reply: peer nudge " + followupID(result) + " -- '" + resultjson.FollowUpPlaceholder + "'"
	}
	writeWrapped(stderr, "peer ask: ", text, outputWidth())
	if canJudge(result.EngagementID) {
		writeWrapped(stderr, "peer ask: ", "check it:   peer judge "+followupID(result), outputWidth())
	}
}

func canJudge(id string) bool {
	root := registryRootFromEnv(os.Getenv)
	link, err := judge.Lookup(root, id)
	return err == nil && link == nil && rowVerb(id) == "ask"
}
