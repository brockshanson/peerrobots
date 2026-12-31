package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/judge"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultjson"
)

type judgeOutput struct {
	judge.Document
	NextSteps []resultjson.NextStep `json:"next_steps,omitempty"`
}

func finishJudge(stdout, stderr *os.File, jsonOut bool, result *engage.AskResult, record *judge.Record) int {
	doc, err := judge.Read(judgeRootsFromEnv(), record)
	if err != nil {
		return reportAskTransaction(stdout, stderr, jsonOut, &engage.AskTransactionError{Cause: err, Budget: result.Budget, EngagementID: result.EngagementID})
	}
	if jsonOut {
		return writeJudgeJSON(stdout, stderr, doc, judgeExit(doc, result))
	}
	if doc.Status == judge.StatusNoAnswer {
		return writeAskNoAnswer(stderr, result, "judge")
	}
	if askHumanView(stdout, stderr, result) {
		writeJudgeHuman(stdout, stderr, doc, result.Envelope, askSpendLine(result.Envelope, result.Budget))
		return judgeExit(doc, result)
	}
	writeReceiptLines(stderr, result)
	writeAnswer(stdout, []byte(*doc.ResponseText))
	writeAskBudgetDisclosure(stderr, result.Budget)
	writeJudgeLines(stderr, "peer judge: ", doc)
	return judgeExit(doc, result)
}

func judgeExit(doc judge.Document, result *engage.AskResult) int {
	switch doc.Status {
	case judge.StatusParsed:
		return exitOK
	case judge.StatusUnparseable:
		return exitTransactionError
	}
	return askExitCode(result)
}

func writeJudgeJSON(stdout, stderr *os.File, doc judge.Document, code int) int {
	data, err := json.MarshalIndent(judgeOutput{Document: doc, NextSteps: judgeNextSteps(doc)}, "", "  ")
	if err != nil {
		reportCLIError(stderr, "judge", "could not encode JSON", err)
		return exitTransactionError
	}
	fmt.Fprintln(stdout, string(data))
	if doc.Status != judge.StatusParsed {
		fmt.Fprintf(stderr, "peer judge: verdict %s: %s\n", doc.Status, seatText(stderr, doc.Error))
	}
	return code
}

func judgeSummary(doc judge.Document) string {
	if doc.Status != judge.StatusParsed {
		return "verdict=" + doc.Status
	}
	return fmt.Sprintf("verdict=%s confidence=%s checked=%d disputed=%d unverifiable=%d missed=%d",
		*doc.Verdict, *doc.Confidence, len(doc.Checks), doc.Count(judge.Disputed), doc.Count(judge.Unverifiable), len(doc.Missed))
}

func writeJudgeLines(stderr *os.File, prefix string, doc judge.Document) {
	fmt.Fprintln(stderr, prefix+judgeSummary(doc))
	if doc.Status != judge.StatusParsed {
		writeWrapped(stderr, prefix, "not readable: "+doc.Error, outputWidth())
	}
	for _, step := range judgeNextSteps(doc) {
		fmt.Fprintln(stderr, prefix+step.CLI)
	}
}

func verdictTone(verdict string) string {
	switch verdict {
	case judge.Accept:
		return toneBold
	case judge.Revise:
		return toneLook
	}
	return toneFailed
}

func writeJudgeHuman(stdout, stderr *os.File, doc judge.Document, env *envelope.Envelope, spend string) {
	state, tone := "no verdict", toneFailed
	if doc.Verdict != nil {
		state, tone = *doc.Verdict, verdictTone(*doc.Verdict)
	}
	left := []string{doc.Judge.Seat, seatText(stderr, modelField(env.Model))}
	if doc.Confidence != nil {
		left = append(left, *doc.Confidence+" confidence")
	}
	writeHeader(stderr, left, state, tone, shortID(doc.Judge.EngagementID))
	writeRule(stderr)
	if doc.Status == judge.StatusParsed {
		writeChecks(stdout, doc)
	} else {
		writeAnswer(stdout, []byte(*doc.ResponseText))
	}
	writeRule(stderr)
	fmt.Fprintln(stderr, spend)
	notes := []labelled{{label: "judged", text: "peer result " + hintID(stderr, doc.Judged.EngagementID), command: true}}
	if doc.Judge.SameFamily != nil && *doc.Judge.SameFamily {
		notes = append(notes, labelled{label: "warning", text: "same vendor as the answer"})
	}
	if len(doc.AttachmentsMissing) > 0 {
		notes = append(notes, labelled{label: "not attached", text: strings.Join(doc.AttachmentsMissing, ", ")})
	}
	if doc.Status != judge.StatusParsed {
		notes = append(notes, labelled{label: "verdict", text: "not readable: " + doc.Error})
	}
	writeLabelled(stderr, append(notes, turnNotes(env, "ask")...)...)
	fmt.Fprintln(stderr)
	writeLabelled(stderr, judgeNextRows(stderr, doc)...)
}

var checkMarks = map[string]string{judge.Confirmed: "✓", judge.Disputed: "✗", judge.Unverifiable: "?"}

func writeChecks(w io.Writer, doc judge.Document) {
	width := pageWidth()
	entry := func(mark, tone, head, body string) {
		for i, line := range wrapWords(seatText(w, head), width-2) {
			lead := "  "
			if i == 0 {
				lead = paint(w, tone, mark) + " "
			}
			fmt.Fprintln(w, lead+line)
		}
		if body != "" {
			for _, line := range wrapWords(seatText(w, body), width-4) {
				fmt.Fprintln(w, "    "+line)
			}
		}
	}
	for _, result := range []string{judge.Disputed, judge.Unverifiable, judge.Confirmed} {
		tone := map[string]string{judge.Disputed: toneFailed, judge.Unverifiable: toneLook}[result]
		for _, c := range doc.Checks {
			if c.Result != result {
				continue
			}
			head := c.Claim
			if where := c.Where(); where != "" {
				head += "  " + where
			}
			body := c.Reason
			if result == judge.Unverifiable {
				body = "not checked: " + body
			}
			entry(checkMarks[result], tone, head, body)
		}
	}
	for _, m := range doc.Missed {
		entry("+", toneLook, "missed ("+m.Severity+"): "+m.Claim, "")
	}
	if len(doc.Checks)+len(doc.Missed) == 0 {
		fmt.Fprintln(w, "no claims checked")
	}
}

func sendBackCommand(judged *registry.Row, judgedID, judgeID string) string {
	if resultjson.Resumable(judged) {
		return fmt.Sprintf(`peer nudge %s -- "$(peer result %s --critique)"`, judgedID, judgeID)
	}
	return fmt.Sprintf(`peer ask %s -- "$(peer result %s --raw; peer result %s --critique)"`, judged.Seat, judgedID, judgeID)
}

func judgeNextRows(stderr *os.File, doc judge.Document) []labelled {
	judgedID, judgeID := hintID(stderr, doc.Judged.EngagementID), hintID(stderr, doc.Judge.EngagementID)
	var rows []labelled
	if doc.NeedsWork() {
		if judged, err := registry.Load(registryRootFromEnv(os.Getenv), doc.Judged.EngagementID); err == nil {
			label := "new ask"
			if resultjson.Resumable(judged) {
				label = "send back"
			}
			rows = append(rows, labelled{label: label, text: sendBackCommand(judged, judgedID, judgeID), command: true})
		}
	}
	return append(rows,
		labelled{label: "read again", text: "peer result " + judgeID, command: true},
		labelled{label: "done", text: resultjson.AckCommand(judgedID, doc.Judged.Turn), command: true},
		labelled{text: resultjson.AckCommand(judgeID, doc.Judge.Turn), command: true})
}

func judgeNextSteps(doc judge.Document) []resultjson.NextStep {
	judgedID, judgeID := doc.Judged.EngagementID, doc.Judge.EngagementID
	var steps []resultjson.NextStep
	if critique, err := doc.Critique(); err == nil && doc.NeedsWork() {
		if judged, err := registry.Load(registryRootFromEnv(os.Getenv), judgedID); err == nil {
			step := resultjson.NextStep{Why: "send the critique back in a new ask; the agent won't remember its answer, so quote it", CLI: sendBackCommand(judged, judgedID, judgeID)}
			if resultjson.Resumable(judged) {
				step.Why = "send the critique back; the agent remembers its answer"
				step.MCP = &resultjson.MCPCall{Tool: "peer_steer", Arguments: map[string]string{"id": judgedID, "message": critique}}
			}
			steps = append(steps, step)
		}
	}
	return append(steps,
		resultjson.NextStep{Why: "read this verdict again", CLI: "peer result " + judgeID, MCP: &resultjson.MCPCall{Tool: "peer_result", Arguments: map[string]string{"id": judgeID}}},
		resultjson.AckStep("mark the judged answer as seen; this settles the verdict", judgedID, judgedID, doc.Judged.Turn),
		resultjson.AckStep("mark this verdict as seen", judgeID, judgeID, doc.Judge.Turn))
}

func verdictFor(stderr *os.File, id string) (doc *judge.Document, onIt bool) {
	roots := judgeRootsFromEnv()
	record, err := judge.Lookup(roots.Registry, id)
	if err == nil && record != nil {
		var own judge.Document
		if own, err = judge.Read(roots, record); err == nil {
			return &own, false
		}
	} else if err == nil {
		doc, err = judge.Latest(roots, id)
	}
	if err != nil {
		reportCLIError(stderr, "result", "warning: verdict unavailable", err)
		return nil, false
	}
	return doc, doc != nil
}

func verdictRows(stderr *os.File, doc *judge.Document, onIt bool, turn int) []labelled {
	if doc == nil {
		return nil
	}
	if !onIt {
		return []labelled{
			{label: "judged", text: "peer result " + hintID(stderr, doc.Judged.EngagementID), command: true},
			{label: "verdict", text: judgeSummary(*doc)},
		}
	}
	text := fmt.Sprintf("%s, %s confidence, by %s", *doc.Verdict, *doc.Confidence, doc.Judge.Seat)
	if n := doc.Count(judge.Disputed); n > 0 {
		text += fmt.Sprintf(", %d of %d claims disputed", n, len(doc.Checks))
	}
	if n := len(doc.Missed); n > 0 {
		text += fmt.Sprintf(", %d missed", n)
	}
	if doc.Judged.Turn != turn {
		text += fmt.Sprintf(" (on turn %d)", doc.Judged.Turn)
	}
	return []labelled{
		{label: "verdict", text: text},
		{label: "read it", text: "peer result " + hintID(stderr, doc.Judge.EngagementID), command: true},
	}
}

func attachVerdict(stderr *os.File, out *resultJSONOutput) {
	if out.Verb != "ask" {
		return
	}
	doc, onIt := verdictFor(stderr, out.EngagementID)
	if doc == nil {
		return
	}
	if onIt {
		out.LatestVerdict = resultjson.LatestVerdictOf(doc, out.Turn)
		return
	}
	doc.ResponseText = nil
	out.Judge = doc
	if len(out.NextSteps) > 0 {
		out.NextSteps = judgeNextSteps(*doc)
	}
}

func printCritique(stdout, stderr *os.File, id string) int {
	roots := judgeRootsFromEnv()
	record, err := judge.Lookup(roots.Registry, id)
	if err == nil && record == nil {
		fmt.Fprintf(stderr, "peer result: %s is not a verdict; get one with peer judge %s\n", id, id)
		return exitUsage
	}
	var critique string
	if err == nil {
		var doc judge.Document
		if doc, err = judge.Read(roots, record); err == nil {
			critique, err = doc.Critique()
		}
	}
	if err != nil {
		reportCLIError(stderr, "result", "no critique", err)
		return exitTransactionError
	}
	writeAnswer(stdout, []byte(critique))
	return exitOK
}

func reportStillOpen(stderr *os.File, ids []string) {
	roots := judgeRootsFromEnv()
	for _, id := range ids {
		record, err := judge.Lookup(roots.Registry, id)
		if err != nil || record == nil {
			continue
		}
		row, err := registry.Load(roots.Registry, id)
		if err != nil {
			continue
		}
		if doc, err := judge.Read(roots, record); err == nil && judge.Open(roots.Registry, row, doc) {
			fmt.Fprintf(stderr, "peer ack: %s stays listed until you peer ack %s, the answer it judged\n", id, record.JudgedEngagementID)
		}
	}
}
