package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/findings"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

// Scan all tokens before reporting malformed values: a later --json still
// owns the output format. Option values and the protected tail are data.
func classifyAskTokens(args []string) (bool, []string, error) {
	return classifyCLITokens(args, "ask")
}

func classifyCLITokens(args []string, verb string) (jsonOut bool, rest []string, err error) {
	var values, equals, switches []string
	jsonAllowed := verb != "hire"
	switch verb {
	case "ask":
		values = []string{"--model", "--effort", "--role", "--define-role", "--net", "--brief-file", "--timeout", "--at", "--attach", "--review", "--seats", "--voice", "--voice-file", "--context", "--answer-format", "--synthesize", "--synthesis-brief", "--idempotency-key"}
		equals = values
		switches = []string{"--detach", "--findings", "--review-diff-only", "--unfenced", "--confirm-unfenced"}
	case "hire":
		values = []string{"--model", "--effort", "--role", "--define-role", "--base-ref", "--brief-file", "--voices", "--parent", "--actor", "--judge"}
		equals = []string{"--model", "--effort", "--role", "--define-role", "--base-ref", "--brief-file", "--actor", "--judge"}
		switches = []string{"--detach", "--unfenced", "--confirm-unfenced"}
	case "ledger":
		values = []string{"--dir", "--since"}
		equals = values
	}
	contains := func(options []string, arg string) bool {
		for _, option := range options {
			if option == arg {
				return true
			}
		}
		return false
	}
	record := func(message string) {
		if err == nil {
			err = fmt.Errorf("%s", message)
		}
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		if arg == "--json" && jsonAllowed {
			if jsonOut {
				record("--json may be given only once")
			}
			jsonOut = true
			continue
		}
		rest = append(rest, arg)
		if contains(values, arg) {
			if i+1 >= len(args) || args[i+1] == "" || strings.HasPrefix(args[i+1], "-") {
				if verb == "ledger" {
					record(arg + " requires a nonempty immediate value not beginning with - (use equals form for a leading dash)")
				} else {
					record(arg + " requires a nonempty value not beginning with - (use equals form for a leading dash)")
				}
			} else {
				i++
				rest = append(rest, args[i])
			}
			continue
		}
		knownEquals := false
		if equalAt := strings.IndexByte(arg, '='); equalAt >= 0 {
			knownEquals = contains(equals, arg[:equalAt])
		}
		if strings.HasPrefix(arg, "-") && arg != "-" && !contains(switches, arg) && !knownEquals {
			record("unknown flag " + arg)
		}
	}
	return
}

type askDetachedOutput struct {
	Budget        *engage.AskBudget `json:"budget"`
	EngagementID  string            `json:"engagement_id"`
	ReviewSkipped []string          `json:"review_skipped,omitempty"`
	// Hint carries the next step as a field: a host that shows the model
	// only structuredContent never sees the text guidance.
	Hint string `json:"hint"`
}

func detachedHint(id string) string {
	return fmt.Sprintf("Started in the background; no answer yet. Check progress with peer_status (CLI: peer status) and read the answer with peer_result id %s once it finishes (CLI: peer result %s).", id, id)
}

type askCLIError struct {
	Budget *engage.AskBudget `json:"budget"`
	Kind   string            `json:"kind"`
	Error  struct {
		Code      string  `json:"code"`
		Message   string  `json:"message"`
		Setting   string  `json:"setting,omitempty"`
		Fix       string  `json:"fix,omitempty"`
		AskPerson string  `json:"ask_person,omitempty"`
		RunsOn    []jobOn `json:"runs_on,omitempty"`
	} `json:"error"`
	EngagementID string `json:"engagement_id,omitempty"`
}

func writeRefusedStart(stdout *os.File, message, id string, facts refusalFacts) {
	out := askCLIError{Kind: "cli_error", EngagementID: id}
	out.Error.Code, out.Error.Message, out.Error.Setting = facts.Code, message, facts.Setting
	out.Error.Fix, out.Error.AskPerson, out.Error.RunsOn = facts.Fix, facts.AskPerson, facts.RunsOn
	json.NewEncoder(stdout).Encode(out)
}

func writeAskCLIError(stdout *os.File, code, message, id string, budgets ...*engage.AskBudget) {
	out := askCLIError{Kind: "cli_error", EngagementID: id}
	if len(budgets) > 0 {
		out.Budget = budgets[0]
	}
	out.Error.Code = code
	out.Error.Message = message
	json.NewEncoder(stdout).Encode(out)
}

func writeAskCompleted(stdout, stderr *os.File, result *engage.AskResult) int {
	return writeAskCompletedWithReviewSkipped(stdout, stderr, result, nil)
}

func writeAskCompletedWithReviewSkipped(stdout, stderr *os.File, result *engage.AskResult, reviewSkipped []string) int {
	return writeCompletedTurn(stdout, stderr, result, true, reviewSkipped...)
}

func writeCompletedTurn(stdout, stderr *os.File, result *engage.AskResult, askCustody bool, reviewSkipped ...string) int {
	id, env := result.EngagementID, result.Envelope
	row, err := registry.LoadForReading(registryRootFromEnv(os.Getenv), id)
	if err != nil {
		reportAskTransaction(stdout, stderr, true, &engage.AskTransactionError{Cause: err, Budget: result.Budget, EngagementID: id})
		return exitTransactionError
	}
	body, digestOK, readErr := readResponseBlob(env)
	var budgets []engage.ResultBudget
	if askCustody && row.AskPlanGrant == nil {
		budgets = append(budgets, engage.ResultBudget{Budget: result.Budget, Include: true})
	}
	out, code := buildResultJSON(id, row, env, env.Turn, body, digestOK, readErr, false)
	if env.Response == nil {
		code = reportNoResponse(stderr, id, env, env.Turn, []int{})
	} else if askPrintsFindings && out.ResponseText != nil {
		doc := findings.Build(id, env.Turn, &findings.Response{SHA256: env.Response.SHA256, Bytes: env.Response.Bytes}, *out.ResponseText)
		out.Findings = &doc
	}
	code = writeResultJSONWithReviewSkipped(stdout, stderr, out, env, code, reviewSkipped, budgets...)
	if code == exitTransactionError {
		return code
	}
	if result.Refused {
		return exitRefused
	}
	if env.Status == envelope.StatusTruncated && env.Response != nil {
		return exitOK
	}
	if result.Failed {
		return exitProviderFailed
	}
	return code
}
