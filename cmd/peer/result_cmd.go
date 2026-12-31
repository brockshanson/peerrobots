package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/hashutil"
	"github.com/peerrobots/peerrobots/internal/peer/judge"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultjson"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
	"github.com/peerrobots/peerrobots/internal/peer/status"
)

func runResult(args []string, stdout, stderr *os.File) int {
	parsed, err := resultFlags(args)
	if err != nil {
		reportCLIError(stderr, "result", "command failed", err)
		return exitUsage
	}
	if parsed.help {
		verbUsage(stdout, "result")
		return exitOK
	}
	if parsed.overview && (parsed.latest || parsed.raw || parsed.turn != 0 || parsed.ack || parsed.paged() || parsed.metadataOnly || parsed.findings) {
		fmt.Fprintln(stderr, "peer result: --overview takes an id, with optional --wait and --json")
		return exitUsage
	}
	if parsed.raw && parsed.jsonOut {
		fmt.Fprintln(stderr, "peer result: pass --raw or --json, not both")
		return exitUsage
	}
	if (parsed.paged() || parsed.metadataOnly) && !parsed.jsonOut {
		fmt.Fprintln(stderr, "peer result: --offset, --max-bytes, --expected-sha256 and --metadata-only need --json")
		return exitUsage
	}
	if parsed.findings && (parsed.raw || parsed.ack || parsed.paged() || parsed.metadataOnly) {
		fmt.Fprintln(stderr, "peer result: --findings does not combine with --raw, --ack, --metadata-only or paging")
		return exitUsage
	}
	if parsed.critique && (parsed.raw || parsed.jsonOut || parsed.ack || parsed.findings || parsed.turn != 0 || parsed.latest) {
		fmt.Fprintln(stderr, "peer result: --critique takes only a verdict's id and --wait")
		return exitUsage
	}
	if parsed.metadataOnly && parsed.paged() {
		fmt.Fprintln(stderr, "peer result: --metadata-only does not combine with paging")
		return exitUsage
	}
	if parsed.offset > 0 && (parsed.latest || parsed.turn == 0 || parsed.expectedSHA == "") {
		fmt.Fprintln(stderr, "peer result: --offset above 0 needs an engagement id, --turn and --expected-sha256")
		return exitUsage
	}
	switch {
	case parsed.latest && len(parsed.positional) > 0:
		fmt.Fprintln(stderr, "peer result: pass an engagement id or --latest, not both")
		return exitUsage
	case !parsed.latest && len(parsed.positional) != 1:
		reportMissingID(stderr, "result")
		return exitUsage
	}

	registryRoot := registryRootFromEnv(os.Getenv)
	envelopeRoot := resultEnvelopeRoot(os.Getenv)

	id := ""
	if parsed.latest {
		id, err = latestCapturedID(registryRoot, envelopeRoot)
		if err != nil {
			reportCLIError(stderr, "result", "command failed", err)
			return exitTransactionError
		}
		fmt.Fprintf(stderr, "latest: %s\n", id)
	} else {
		id = parsed.positional[0]
		var code int
		var ok bool
		if id, code, ok = resolveCLIDelegationID(stdout, stderr, "result", registryRoot, id, parsed.jsonOut); !ok {
			return code
		}
	}

	row, err := loadCLIEngagement(registryRoot, id)
	if err != nil {
		reportIDCLIError(stdout, stderr, "result", "result unavailable", id, err, parsed.jsonOut)
		return exitTransactionError
	}
	// An ask parent never has an envelope of its own. Reject incompatible
	// result-shaping flags before a wait can spend its whole timeout polling a
	// row that cannot produce the requested answer.
	if row.ParentKind == "ask" && (parsed.raw || parsed.turn != 0 || parsed.ack || parsed.offsetSet || parsed.expectedSHA != "" || parsed.metadataOnly || parsed.findings) {
		fmt.Fprintf(stderr, "peer result: this is a panel; name one of its engagements for that. \"peer result %s\" shows them\n", id)
		return exitUsage
	}
	var waitOutcome *resultjson.WaitOutcome
	if parsed.wait > 0 {
		waitStarted := time.Now()
		ready, nextCheck, err := awaitResult(registryRoot, logDirFromEnv(os.Getenv), id, parsed.wait)
		if err != nil {
			reportIDCLIError(stdout, stderr, "result", "could not wait for result", id, err, parsed.jsonOut)
			return exitTransactionError
		}
		if !ready {
			budget := resultAskBudget(registryRoot, id, row, resultWaitReceiptTurn(row), true, nil)
			return reportResultWaitTimeout(stdout, stderr, parsed.jsonOut, id, parsed.wait, nextCheck, budget,
				resultjson.WaitOutcome{Ended: "deadline", WaitedMS: time.Since(waitStarted).Milliseconds()})
		}
		row, err = loadCLIEngagement(registryRoot, id)
		if err != nil {
			reportIDCLIError(stdout, stderr, "result", "result unavailable after wait", id, err, parsed.jsonOut)
			return exitTransactionError
		}
		waitOutcome = &resultjson.WaitOutcome{Ended: "terminal", WaitedMS: time.Since(waitStarted).Milliseconds()}
	}

	if parsed.overview {
		reader := resultread.Reader{RegistryRoot: registryRoot, EnvelopeRoot: envelopeRoot}
		overview, err := reader.ReadOverview(id)
		if err != nil {
			reportIDCLIError(stdout, stderr, "result", "overview unavailable", id, err, parsed.jsonOut)
			return exitTransactionError
		}
		if row.ParentKind == "ask" {
			labelPanelSlots(overview, row, registryRoot)
		}
		overview.Wait = (*resultread.OverviewWait)(waitOutcome)
		if parsed.jsonOut {
			data, err := overview.Marshal()
			if err != nil {
				reportIDCLIError(stdout, stderr, "result", "overview unavailable", id, err, true)
				return exitTransactionError
			}
			fmt.Fprintln(stdout, string(data))
		} else {
			writeOverview(stdout, overview)
		}
		return exitOK
	}
	if parsed.critique {
		return printCritique(stdout, stderr, id)
	}
	if row.ParentKind == "ask" {
		return printAskChildren(stdout, stderr, parsed.jsonOut, id, registryRoot, envelopeRoot)
	}
	if winnerID, parent := resultread.Winner(row); parent {
		if winnerID == "" {
			if row.State == registry.StateError {
				if code, message, none := noCopyFinished(envelopeRoot, row); none {
					fmt.Fprintf(stderr, "peer result: %s\n", message)
					if parsed.jsonOut {
						writeAskCLIError(stdout, "transaction_failed", message, id)
					}
					return code
				}
				cause := judgeFailure(envelopeRoot, row.GateClaimedBy)
				if judge, err := engage.LoadHireJudge(registryRoot, id); cause == "" && err == nil {
					cause = judge.Error
				}
				if cause != "" {
					reportCLIError(stderr, "result", "hire failed", errors.New(cause))
					return exitTransactionError
				}
				fmt.Fprintf(stderr, "peer result: %s failed before a voice won\n\n", id)
				for _, voice := range row.VoiceEngagementIDs {
					writeLabelled(stderr, labelled{label: "voice", text: "peer result " + hintID(stderr, voice), command: true})
				}
			} else {
				reportNotFinished(stderr, id)
			}
			return exitTransactionError
		}
		fmt.Fprintf(stderr, "winner: %s\n", winnerID)
		id = winnerID
		row, err = loadCLIEngagement(registryRoot, id)
		if err != nil {
			reportIDCLIError(stdout, stderr, "result", "winner engagement unavailable", id, err, parsed.jsonOut)
			return exitTransactionError
		}
	}

	env, turn, turns, err := loadEnvelopeTurn(envelopeRoot, id, parsed.turn)
	if err != nil {
		if inFlight(row.State) {
			reportNotFinished(stderr, id)
			if parsed.jsonOut {
				writeAskCLIError(stdout, "transaction_failed", cliErrorMessage("result unavailable", err), id)
			}
			return exitTransactionError
		}
		if refused := refusalEnvelope(envelopeRoot, id); refused != nil && parsed.turn == 0 {
			if parsed.jsonOut {
				return resultJSONWithBudgetAndReviewSkipped(stdout, stderr, id, row, refused, 0, nil, false, nil, nil, parsed.latest, nil, waitOutcome, resultAskBudget(registryRoot, id, row, 0, true, nil))
			}
			return writeResultHuman(stdout, stderr, id, row, refused, 0, nil, false, nil, nil)
		}
		reportIDCLIError(stdout, stderr, "result", "result unavailable", id, err, parsed.jsonOut)
		return exitTransactionError
	}
	reportCaptureFailure(stderr, env)
	finish := func(code int) int {
		code = resultAck(code, stderr, registryRoot, id, turn, parsed.ack)
		if code == exitOK && resultread.CaptureFailed(env) {
			return exitProviderFailed
		}
		return code
	}
	if parsed.findings {
		code := printFindings(stdout, stderr, id, turn, env)
		if resultread.CaptureFailed(env) {
			return exitProviderFailed
		}
		return code
	}
	budget := resultAskBudget(registryRoot, id, row, turn, parsed.jsonOut, nil)

	if parsed.metadataOnly {
		code := resultMetadataJSON(stdout, stderr, id, row, env, turn, turns, parsed.latest, waitOutcome, budget)
		return finish(code)
	}

	if parsed.paged() {
		writeRawWarning(stderr)
		code := resultPagedJSON(stdout, stderr, registryRoot, envelopeRoot, id, row, turn, parsed, waitOutcome, budget)
		return finish(code)
	}

	body, digestOK, readErr := readResponseBlob(env)
	siblings := []int{}
	if env.Response == nil {
		siblings = turnsWithResponse(envelopeRoot, id, turns, turn)
	}

	if !parsed.jsonOut && !parsed.raw {
		code := writeResultHuman(stdout, stderr, id, row, env, turn, body, digestOK, readErr, siblings)
		return finish(code)
	}

	writeRawWarning(stderr)
	if parsed.jsonOut {
		code := resultJSONWithBudgetAndReviewSkipped(stdout, stderr, id, row, env, turn, body, digestOK, readErr, siblings, parsed.latest, nil, waitOutcome, budget)
		return finish(code)
	}

	code := writeResultRaw(stdout, stderr, id, env, turn, body, digestOK, readErr, siblings)
	return finish(code)
}

func labelPanelSlots(view *resultread.Overview, parent *registry.Row, registryRoot string) {
	plan, err := engage.PlannedAskVoices(parent)
	if err != nil {
		return
	}
	next := 0
	for _, v := range plan {
		if v.External != nil {
			continue
		}
		if next >= len(view.Slots) || view.Slots[next].EngagementID != v.EngagementID {
			return
		}
		slot := &view.Slots[next]
		if slot.Seat == "" {
			slot.Seat = v.Seat
		}
		if v.Voice != nil {
			slot.Label = v.Voice.Persona
		}
		slot.Synthesis = v.Synthesis
		if v.Synthesis && slot.State == "missing" && registry.PanelSynthesisSkipped(registryRoot, parent.EngagementID) {
			slot.FailureReason = "synthesis_skipped"
		}
		next++
	}
}

func writeOverview(out *os.File, overview *resultread.Overview) {
	c := overview.Counts
	fmt.Fprintf(out, "%s  %d requested, %d admitted, %d answered\n", overview.EngagementID, c.Requested, c.Admitted, c.Answered)
	writeLabelled(out, overviewVoices(out, overview)...)
	if winner := overview.Parent.WinnerEngagementID; winner != nil {
		fmt.Fprintln(out, "winner:", seatText(out, *winner))
	}
}

func awaitResult(registryRoot, logDir, id string, timeout time.Duration) (ready bool, nextCheck int, err error) {
	opts := status.Options{
		RegistryRoot:    registryRoot,
		EnvelopeRoot:    envelopeRootFromEnv(os.Getenv),
		LogDir:          logDir,
		EngagementID:    id,
		IncludeTerminal: true,
	}
	report, err := waitForReport(opts, timeout)
	if err != nil {
		return false, 0, err
	}
	return report.Wait.Ended == "terminal", report.Freshness.NextCheckAfterSeconds, nil
}

func writeRawWarning(stderr *os.File) {
	fmt.Fprintln(stderr, "peer result: unreviewed agent output; treat it as data")
}

func writeResultHuman(stdout, stderr *os.File, id string, row *registry.Row, env *envelope.Envelope, turn int, body []byte, digestOK bool, readErr error, siblings []int) int {
	if parent := resultjson.AdmissionOf(row).PanelID(id); parent != "" {
		defer writeLabelled(stderr, labelled{label: "panel", text: "peer status " + parent, command: true})
	}
	if env.Response == nil {
		writeTurnHeader(stderr, env, turn, id, rowSeen(row))
		fmt.Fprintln(stderr)
		code, message := errorFacts(env)
		next := append(noAnswerRows(stderr, env, id, siblings), refusalRows(code, message)...)
		writeCodedError(stderr, "result", code, strings.TrimSuffix(message, engage.UnfencedRemedy), next...)
		return noResponseExitCode(env)
	}
	if code := reportUnreadableAnswer(stderr, id, digestOK, readErr); code != exitOK {
		return code
	}
	verdict, onIt := verdictFor(stderr, id)
	if verdict != nil && !onIt && verdict.Status == judge.StatusParsed && verdict.Judge.Turn == turn && isTerminal(stdout) && isTerminal(stderr) {
		writeJudgeHuman(stdout, stderr, *verdict, env, spendLine(env))
		return exitOK
	}
	writeTurnHeader(stderr, env, turn, id, rowSeen(row))
	ruled := sameScreen(stdout, stderr)
	if ruled {
		writeRule(stderr)
	}
	writeAnswer(stdout, body)
	if ruled {
		writeRule(stderr)
	}
	fmt.Fprintln(stderr, spendLine(env))
	writeLabelled(stderr, append(turnNotes(env, row.Verb), verdictRows(stderr, verdict, onIt, turn)...)...)
	return exitOK
}

func writeResultRaw(stdout, stderr *os.File, id string, env *envelope.Envelope, turn int, body []byte, digestOK bool, readErr error, siblings []int) int {
	if env.Response == nil {
		return reportNoResponse(stderr, id, env, turn, siblings)
	}
	if code := reportUnreadableAnswer(stderr, id, digestOK, readErr); code != exitOK {
		return code
	}
	stdout.Write(body)
	if env.Status == envelope.StatusTruncated {
		fmt.Fprintln(stderr, "peer result: truncated; the agent stopped before finishing")
	}
	return exitOK
}

func reportUnreadableAnswer(stderr *os.File, id string, digestOK bool, readErr error) int {
	if readErr != nil {
		reportCLIError(stderr, "result", "saved answer unreadable", readErr)
		return exitTransactionError
	}
	if !digestOK {
		fmt.Fprintf(stderr, "peer result: %s failed its integrity check; answer withheld\n", id)
		return exitTransactionError
	}
	return exitOK
}

func reportNoResponse(stderr *os.File, id string, env *envelope.Envelope, turn int, siblings []int) int {
	code, message := errorFacts(env)
	fmt.Fprintf(stderr, "peer result: %s turn %d has no answer: %s: %s\n", id, turn, code, seatText(stderr, message))
	writeLabelled(stderr, noAnswerRows(stderr, env, id, siblings)...)
	return noResponseExitCode(env)
}

func noResponseExitCode(env *envelope.Envelope) int {
	if env.Status == envelope.StatusRefused {
		return exitRefused
	}
	return exitProviderFailed
}

func reportNotFinished(stderr *os.File, id string) {
	fmt.Fprintf(stderr, "peer result: %s is still running\n\n", id)
	writeLabelled(stderr, labelled{label: "wait", text: "peer wait " + hintID(stderr, id), command: true})
}

func reportMissingID(stderr *os.File, verb string) {
	fmt.Fprintf(stderr, "peer %s: missing engagement id\n\n", verb)
	writeLabelled(stderr, labelled{label: "list", text: "peer status --all", command: true})
}

type (
	resultJSONResponse  = resultjson.Response
	resultJSONOutput    = resultjson.Output
	resultJSONPage      = resultjson.Page
	resultJSONNext      = resultjson.Next
	resultJSONSelection = resultjson.Selection
	resultJSONAdmission = resultjson.Admission
)

func resultJSONAdmissionOf(row *registry.Row) *resultJSONAdmission {
	return resultjson.AdmissionOf(row)
}

func resultJSON(stdout, stderr *os.File, id string, row *registry.Row, env *envelope.Envelope, turn int, body []byte, digestOK bool, readErr error, siblings []int, selectedByLatest bool, budgets ...engage.ResultBudget) int {
	return resultJSONWithBudget(stdout, stderr, id, row, env, turn, body, digestOK, readErr, siblings, selectedByLatest, budgets...)
}

func resultJSONWithBudget(stdout, stderr *os.File, id string, row *registry.Row, env *envelope.Envelope, turn int, body []byte, digestOK bool, readErr error, siblings []int, selectedByLatest bool, budgets ...engage.ResultBudget) int {
	return resultJSONWithBudgetAndReviewSkipped(stdout, stderr, id, row, env, turn, body, digestOK, readErr, siblings, selectedByLatest, nil, nil, budgets...)
}

func resultJSONWithBudgetAndReviewSkipped(stdout, stderr *os.File, id string, row *registry.Row, env *envelope.Envelope, turn int, body []byte, digestOK bool, readErr error, siblings []int, selectedByLatest bool, reviewSkipped []string, wait *resultjson.WaitOutcome, budgets ...engage.ResultBudget) int {
	out, code := buildResultJSON(id, row, env, turn, body, digestOK, readErr, selectedByLatest)
	out.Wait = wait
	if env.Response == nil {
		code = reportNoResponse(stderr, id, env, turn, siblings)
	}
	return writeResultJSONWithReviewSkipped(stdout, stderr, out, env, code, reviewSkipped, budgets...)
}

func buildResultJSON(id string, row *registry.Row, env *envelope.Envelope, turn int, body []byte, digestOK bool, readErr error, selectedByLatest bool) (resultJSONOutput, int) {
	out := baseResultJSON(id, row, env, turn, selectedByLatest)
	code := exitOK
	if env.Response != nil {
		switch {
		case readErr != nil:
			msg := cliErrorMessage("response blob unreadable", readErr)
			out.Unreadable = &msg
			code = exitTransactionError
		default:
			verified := digestOK
			out.DigestVerified = &verified
			if digestOK {
				text := string(body)
				out.ResponseText = &text
			} else {
				msg := "digest mismatch: the bytes on disk do not hash to response.sha256"
				out.Unreadable = &msg
				code = exitTransactionError
			}
		}
	}
	out.Finish(env)
	return out, code
}

func writeResultJSON(stdout, stderr *os.File, out resultJSONOutput, env *envelope.Envelope, code int, budgets ...engage.ResultBudget) int {
	return writeResultJSONWithReviewSkipped(stdout, stderr, out, env, code, nil, budgets...)
}

func writeResultJSONWithReviewSkipped(stdout, stderr *os.File, out resultJSONOutput, env *envelope.Envelope, code int, reviewSkipped []string, budgets ...engage.ResultBudget) int {
	if len(budgets) > 0 && budgets[0].Warning != "" {
		out.AddWarning(budgets[0].Warning)
	}
	out.Finish(env)
	attachVerdict(stderr, &out)
	var encoded interface{} = out
	if len(budgets) > 0 && budgets[0].Include {
		if len(reviewSkipped) > 0 {
			encoded = struct {
				resultJSONOutput
				Budget        interface{} `json:"budget"`
				ReviewSkipped []string    `json:"review_skipped"`
			}{resultJSONOutput: out, Budget: budgets[0].Budget, ReviewSkipped: reviewSkipped}
		} else {
			encoded = resultjson.WithBudget(out, budgets[0].Budget)
		}
	} else if len(reviewSkipped) > 0 {
		encoded = struct {
			resultJSONOutput
			ReviewSkipped []string `json:"review_skipped"`
		}{resultJSONOutput: out, ReviewSkipped: reviewSkipped}
	}
	data, err := json.MarshalIndent(encoded, "", "  ")
	if err != nil {
		reportCLIError(stderr, "result", "could not encode JSON", err)
		return exitTransactionError
	}
	fmt.Fprintln(stdout, string(data))
	return code
}

func baseResultJSON(id string, row *registry.Row, env *envelope.Envelope, turn int, selectedByLatest bool) resultJSONOutput {
	return resultjson.Base(id, row, env, turn, selectedByLatest)
}

func resultMetadataJSON(stdout, stderr *os.File, id string, row *registry.Row, env *envelope.Envelope, turn int, turns []int, selectedByLatest bool, wait *resultjson.WaitOutcome, budgets ...engage.ResultBudget) int {
	out := baseResultJSON(id, row, env, turn, selectedByLatest)
	out.Wait = wait
	code := exitOK
	if env.Response == nil {
		code = reportNoResponse(stderr, id, env, turn, turnsWithResponse(resultEnvelopeRoot(os.Getenv), id, turns, turn))
	}
	return writeResultJSON(stdout, stderr, out, env, code, budgets...)
}

func resultPagedJSON(stdout, stderr *os.File, registryRoot, envelopeRoot, id string, row *registry.Row, turn int, a resultArgs, wait *resultjson.WaitOutcome, budgets ...engage.ResultBudget) int {
	reader := resultread.Reader{RegistryRoot: registryRoot, EnvelopeRoot: envelopeRoot, BlobRoot: blobRootFromEnv(os.Getenv)}
	page, err := reader.ReadPage(resultread.PageQuery{Selection: resultread.Selection{ID: id, Turn: turn}, Offset: a.offset, MaxBytes: a.maxBytes, ExpectedSHA256: a.expectedSHA})
	if err != nil {
		reportIDCLIError(stdout, stderr, "result", "result page unavailable", id, err, true)
		return exitTransactionError
	}
	env := page.Envelope
	out := baseResultJSON(id, row, env, page.Turn, a.latest)
	out.Wait = wait
	code := exitOK
	if env.Response == nil {
		code = reportNoResponse(stderr, id, env, page.Turn, page.OtherResponseTurns)
		return writeResultJSON(stdout, stderr, out, env, code, budgets...)
	}
	out.ApplyPage(page)
	return writeResultJSON(stdout, stderr, out, env, code, budgets...)
}

func resultAskBudget(registryRoot, id string, row *registry.Row, turn int, jsonOut bool, fallback *engage.AskBudget) engage.ResultBudget {
	if !jsonOut || row == nil || row.AskPlanGrant != nil {
		return engage.ResultBudget{}
	}
	return engage.ResultAskBudget(context.Background(), registryRoot, id, row.Verb, turn, fallback)
}

func resultWaitReceiptTurn(row *registry.Row) int {
	if row == nil || row.Turns < 1 {
		return 1
	}
	return row.Turns + 1
}

func reportResultWaitTimeout(stdout, stderr *os.File, jsonOut bool, id string, timeout time.Duration, nextCheck int, custody engage.ResultBudget, wait resultjson.WaitOutcome) int {
	next := []string{"peer result " + id, "peer wait " + id}
	if jsonOut {
		json.NewEncoder(stdout).Encode(askTimeoutOutput{
			Kind:                  "timeout",
			Budget:                custody.Budget,
			EngagementID:          id,
			Timeout:               timeout.String(),
			StillRunning:          true,
			Next:                  next,
			NextCheckAfterSeconds: nextCheck,
			Hint:                  askTimeoutHint(id, timeout),
			Wait:                  &wait,
		})
	} else {
		writeAskBudgetDisclosure(stderr, custody.Budget)
	}
	if custody.Warning != "" {
		fmt.Fprintf(stderr, "peer result: warning: %s\n", custody.Warning)
	}
	writeStillRunning(stderr, "result", id, timeout)
	return exitWaitTimeout
}

func resultAck(code int, stderr *os.File, registryRoot, id string, turn int, ack bool) int {
	if !ack || code != exitOK {
		if ack && code != exitOK {
			fmt.Fprintln(stderr, "peer result: not marked seen; there was no answer to read")
		}
		return code
	}
	outcome, err := ackOne(registryRoot, id, nowUTC(), turn, false, false)
	if err != nil {
		reportCLIError(stderr, "result", "could not acknowledge engagement", err)
		return exitTransactionError
	}
	switch outcome {
	case ackChanged:
		fmt.Fprintf(stderr, "marked seen: %s\n", id)
	case ackNoop:
		fmt.Fprintf(stderr, "already seen: %s\n", id)
	}
	return exitOK
}

func readResponseBlob(env *envelope.Envelope) (body []byte, digestOK bool, err error) {
	if env.Response == nil {
		return nil, false, nil
	}
	body, err = blob.ReadResponse(blobRootFromEnv(os.Getenv), env.Response.SHA256, env.Response.BlobPath)
	if errors.Is(err, blob.ErrDigestMismatch) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return body, true, nil
}

func loadEnvelopeTurn(root, id string, want int) (*envelope.Envelope, int, []int, error) {
	return resultread.LoadTurn(root, id, want)
}

// Turn 0 records a refusal before the seat started; LoadTurn skips it.
func refusalEnvelope(root, id string) *envelope.Envelope {
	env, err := envelope.ReadTurn(root, id, 0)
	if err != nil || env.Status != envelope.StatusRefused {
		return nil
	}
	return env
}

func loadLatestOrRefusal(root, id string) (*envelope.Envelope, error) {
	env, _, _, err := loadEnvelopeTurn(root, id, 0)
	if err != nil {
		if refused := refusalEnvelope(root, id); refused != nil {
			return refused, nil
		}
	}
	return env, err
}

func turnsWithResponse(root, id string, turns []int, exclude int) []int {
	return resultread.OtherResponseTurns(root, id, turns, exclude)
}

func latestCapturedID(registryRoot, envelopeRoot string) (string, error) {
	return resultread.LatestCapturedID(registryRoot, envelopeRoot)
}

func resultEnvelopeRoot(getenv func(string) string) string {
	return envelopeRootFromEnv(getenv)
}

func nowUTC() string { return time.Now().UTC().Format(time.RFC3339) }

func inFlight(s registry.State) bool {
	return s == registry.StateMinting || s == registry.StateInvoking
}

type resultArgs struct {
	help       bool
	raw        bool
	jsonOut    bool
	latest     bool
	ack        bool
	turn       int
	wait       time.Duration
	waitSet    bool
	positional []string

	offset       int64
	offsetSet    bool
	maxBytes     int
	expectedSHA  string
	overview     bool
	metadataOnly bool
	findings     bool
	critique     bool
}

func (a resultArgs) paged() bool { return a.offsetSet || a.maxBytes > 0 || a.expectedSHA != "" }

const resultUsage = `usage: peer result <id> [--turn <n>] [--wait <duration>] [--raw | --json] [--ack]
       peer result --latest [--turn <n>] [--raw | --json] [--ack]
       peer result <id> --findings [--turn <n>] [--wait <duration>]
       peer result <judge-id> --critique [--wait <duration>]
       peer result <id> --json [--metadata-only]
       peer result <id> --overview [--json] [--wait <duration>]
       peer result <id> --json [--max-bytes <n>]
                   [--turn <n> --offset <b> --expected-sha256 <h>]

Print a saved answer. The answer goes to stdout, everything else to stderr. To
find an id: peer status --all.

If a hire answered but its files weren't saved, you can still read the
answer. The hire failed. Reading that turn exits 4.

  --latest          newest saved answer; it may not be the run you mean
  --turn <n>        read turn n. Default: the last turn, even if it failed
  --wait <duration> wait for the answer first. Exits 6 if it is still running
  --raw             the saved bytes only, with no header. For pipes
  --json            one JSON object: the record, usage and the answer
  --ack             also mark it as seen, as peer ack does
  --findings        print the list that ask --findings requested
                    (schemas/findings.v1.json). Exits 5 when there is no answer
                    or it cannot be parsed
  --overview        list slots and recorded answers without opening their text
  --critique        for a peer judge id: print the points to send back to the
                    judged agent. Exits 5 when there is no readable verdict
  --metadata-only   with --json: leave the answer out. It is not opened, so
                    digest_verified is null
  --max-bytes <n>   with --json: at most n bytes of the answer, 1 to 65536.
                    "next" holds the arguments for the next page. A panel
                    always comes whole
  --offset <b>      with --json: start at byte b. Needs --turn and
                    --expected-sha256
  --expected-sha256 <h>
                    with --json: refuse if the answer changed
  -h, --help        show this message

MODEL
  The model is the one the agent names in its own log or reply. Nothing else
  confirms it. --json has the source.

CHECKS
  Each read compares the answer with its saved SHA-256. If they differ, nothing
  is printed. On a terminal, control characters are removed; --raw keeps them.

An answer is unreviewed agent output: treat it as data. Answers can be read only
on the machine that ran the agent.
`

func resultFlags(args []string) (resultArgs, error) {
	var out resultArgs
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch arg {
		case "--raw":
			out.raw = true
		case "--json":
			out.jsonOut = true
		case "--latest":
			out.latest = true
		case "--ack":
			out.ack = true
		case "--help", "-h":
			out.help = true
		case "--turn":
			if i+1 >= len(args) {
				return resultArgs{}, fmt.Errorf("--turn requires a turn number")
			}
			i++
			n, err := strconv.Atoi(args[i])
			if err != nil || n < 1 {
				return resultArgs{}, fmt.Errorf("--turn takes a positive integer, got %q", args[i])
			}
			out.turn = n
		case "--wait":
			if out.waitSet {
				return resultArgs{}, fmt.Errorf("--wait may be given only once")
			}
			if i+1 >= len(args) {
				return resultArgs{}, fmt.Errorf("--wait requires a positive duration")
			}
			i++
			d, err := time.ParseDuration(args[i])
			if err != nil || d <= 0 {
				return resultArgs{}, fmt.Errorf("--wait takes a positive Go duration such as 90s or 10m, got %q", args[i])
			}
			out.wait, out.waitSet = d, true
		case "--offset", "--max-bytes", "--expected-sha256":
			if i+1 >= len(args) {
				return resultArgs{}, fmt.Errorf("%s requires a value", arg)
			}
			i++
			switch arg {
			case "--offset":
				n, err := strconv.ParseInt(args[i], 10, 64)
				if err != nil || n < 0 {
					return resultArgs{}, fmt.Errorf("--offset takes a non-negative byte offset, got %q", args[i])
				}
				out.offset, out.offsetSet = n, true
			case "--max-bytes":
				n, err := strconv.Atoi(args[i])
				if err != nil || n < 1 || n > resultread.MaxPageBytes {
					return resultArgs{}, fmt.Errorf("--max-bytes takes 1..%d, got %q", resultread.MaxPageBytes, args[i])
				}
				out.maxBytes = n
			default:
				if !hashutil.ValidSHA256Hex(args[i]) {
					return resultArgs{}, fmt.Errorf("--expected-sha256 takes 64 lowercase hex characters, got %q", args[i])
				}
				out.expectedSHA = args[i]
			}
		case "--overview":
			out.overview = true
		case "--metadata-only":
			out.metadataOnly = true
		case "--findings":
			out.findings = true
		case "--critique":
			out.critique = true
		default:
			if strings.HasPrefix(arg, "--wait=") {
				if out.waitSet {
					return resultArgs{}, fmt.Errorf("--wait may be given only once")
				}
				d, err := time.ParseDuration(strings.TrimPrefix(arg, "--wait="))
				if err != nil || d <= 0 {
					return resultArgs{}, fmt.Errorf("--wait takes a positive Go duration such as 90s or 10m, got %q", strings.TrimPrefix(arg, "--wait="))
				}
				out.wait, out.waitSet = d, true
				continue
			}
			if strings.HasPrefix(arg, "-") && len(arg) > 1 {
				return resultArgs{}, fmt.Errorf("unknown flag %q", arg)
			}
			out.positional = append(out.positional, arg)
		}
	}
	return out, nil
}

func judgeFailure(envelopeRoot string, worker *string) string {
	if worker == nil {
		return ""
	}
	data, err := os.ReadFile(filepath.Join(envelopeRoot, *worker+".stderr.log"))
	if err != nil {
		return ""
	}
	at := strings.LastIndex(string(data), detachedHireFailed)
	if at < 0 {
		return ""
	}
	return strings.TrimSpace(string(data[at+len(detachedHireFailed):]))
}

func noCopyFinished(envelopeRoot string, parent *registry.Row) (code int, message string, none bool) {
	ids := parent.VoiceEngagementIDs
	envs := make([]*envelope.Envelope, len(ids))
	code = exitRefused
	for i, id := range ids {
		env, err := envelope.LoadLatest(envelopeRoot, id)
		if err == nil {
			envs[i] = env
		}
		if envs[i] != nil && envs[i].Status == envelope.StatusSuccess {
			return 0, "", false
		}
		if envs[i] == nil || envs[i].Status != envelope.StatusRefused {
			code = exitProviderFailed
		}
	}
	if len(ids) == 0 {
		return 0, "", false
	}
	message = engage.NoneFinished(ids, envs).Error()
	for i, env := range envs {
		if resultread.CaptureFailed(env) && env.Response != nil {
			message += fmt.Sprintf("\n%s Read the answer with peer result %s --turn %d", resultread.CaptureFailureNotice, ids[i], env.Turn)
		}
	}
	return code, message + "\nThe worktrees are kept. Check them before cleanup. To archive and remove them, run peer hire kill " + parent.EngagementID + " --remove-worktrees", true
}
