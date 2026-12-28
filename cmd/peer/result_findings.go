package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/findings"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
)

func printFindings(stdout, stderr *os.File, id string, turn int, env *envelope.Envelope) int {
	var resp *findings.Response
	answer := ""
	if env.Response != nil {
		body, ok, err := resultread.ReadBlobIn(blobRootFromEnv(os.Getenv), env)
		if err != nil || !ok {
			reportCLIError(stderr, "result", "could not read a verified answer", fmt.Errorf("%v (digest verified: %v)", err, ok))
			return exitTransactionError
		}
		resp, answer = &findings.Response{SHA256: env.Response.SHA256, Bytes: env.Response.Bytes}, string(body)
	}
	doc := findings.Build(id, turn, resp, answer)
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		reportCLIError(stderr, "result", "could not encode JSON", err)
		return exitTransactionError
	}
	fmt.Fprintln(stdout, string(data))
	if doc.Status == findings.StatusParsed {
		writeFindingsHuman(stderr, "peer result: ", doc, outputWidth())
	}
	if doc.Status != findings.StatusParsed {
		fmt.Fprintf(stderr, "peer result: %s turn %d: findings %s: %s\n", id, turn, doc.Status, seatText(stderr, doc.Error))
		return exitTransactionError
	}
	return exitOK
}

func extractFindingsFlag(args []string) (bool, []string) {
	out := make([]string, 0, len(args))
	set := false
	for i, arg := range args {
		if arg == "--" {
			return set, append(out, args[i:]...)
		}
		if arg == "--findings" {
			set = true
			continue
		}
		out = append(out, arg)
	}
	return set, out
}

func extractAskUnfencedFlags(args []string) (bool, []string, error) {
	out := make([]string, 0, len(args))
	unfenced, confirmed := false, false
	for i, arg := range args {
		if arg == "--" {
			out = append(out, args[i:]...)
			break
		}
		switch arg {
		case "--unfenced":
			unfenced = true
		case "--confirm-unfenced":
			confirmed = true
		default:
			out = append(out, arg)
		}
	}
	if unfenced != confirmed {
		return false, nil, errors.New("--unfenced and --confirm-unfenced go together")
	}
	return unfenced, out, nil
}

var askPrintsFindings bool

func writeAskFindings(stderr *os.File, result *engage.AskResult) {
	env := result.Envelope
	if env.Response == nil {
		return
	}
	data, err := blob.ReadResponse(blobRootFromEnv(os.Getenv), env.Response.SHA256, env.Response.BlobPath)
	if err != nil {
		writeWrapped(stderr, "peer ask: ", "findings unavailable: "+err.Error(), outputWidth())
		return
	}
	doc := findings.Build(result.EngagementID, env.Turn, &findings.Response{SHA256: env.Response.SHA256, Bytes: env.Response.Bytes}, string(data))
	if findings.StatusParsed != doc.Status {
		writeWrapped(stderr, "peer ask: ", "findings "+doc.Status+": "+doc.Error, outputWidth())
		return
	}
	writeFindingsHuman(stderr, "peer ask: ", doc, outputWidth())
}
