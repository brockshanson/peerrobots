package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultjson"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
)

func runReceipt(args []string, stdout, stderr *os.File) int {
	jsonOut, id, help, err := receiptArgs(args)
	if err != nil {
		reportCLIError(stderr, "receipt", "command failed", err)
		return exitUsage
	}
	if help {
		verbUsage(stdout, "receipt")
		return exitOK
	}

	id, code, ok := resolveCLIDelegationID(stdout, stderr, "receipt", registryRootFromEnv(os.Getenv), id, jsonOut)
	if !ok {
		return code
	}
	reader := resultread.Reader{
		RegistryRoot: registryRootFromEnv(os.Getenv),
		EnvelopeRoot: resultEnvelopeRoot(os.Getenv),
		BlobRoot:     blobRootFromEnv(os.Getenv),
	}
	snap, err := reader.ReadMetadata(resultread.Selection{ID: id})
	if err != nil {
		if row, loadErr := registry.LoadForReading(registryRootFromEnv(os.Getenv), id); loadErr == nil {
			if hint := panelVoicesHint(registryRootFromEnv(os.Getenv), row, "receipt"); hint != nil {
				reportIDCLIError(stdout, stderr, "receipt", "this is a panel", id, hint, jsonOut)
				return exitUsage
			}
		}
		reportIDCLIError(stdout, stderr, "receipt", "receipt unavailable", id, err, jsonOut)
		return exitTransactionError
	}
	// ReadMetadata leaves ReadError empty, so this fail-closed backstop is not
	// reachable today. It keeps an accidental body-reader substitution from
	// laundering its failed blob access into a successful receipt.
	if snap.ReadError != nil {
		reportIDCLIError(stdout, stderr, "receipt", "receipt unavailable", id, snap.ReadError, jsonOut)
		return exitTransactionError
	}
	metadata := resultjson.Base(snap.EngagementID, snap.Row, snap.Envelope, snap.Turn, false)
	budget := resultAskBudget(registryRootFromEnv(os.Getenv), snap.EngagementID, snap.Row, snap.Turn, true, nil)
	if budget.Warning != "" {
		metadata.AddWarning(budget.Warning)
	}
	metadata.Finish(snap.Envelope)
	var receipt resultjson.MetadataReceipt
	if budget.Include {
		receipt = resultjson.SafeMetadata(metadata, budget.Budget)
	} else {
		receipt = resultjson.SafeMetadata(metadata)
	}
	if snap.Row != nil {
		receipt.BeadActor = snap.Row.BeadActor
		receipt.Source = snap.Row.Source
		for _, attachment := range snap.Row.Attachments {
			name := attachment.Name
			if strings.ContainsAny(name, `/\\`) {
				name = ""
			}
			receipt.Attachments = append(receipt.Attachments, resultjson.ReceiptAttachment{
				Name: name, SHA256: attachment.SHA256, Bytes: attachment.Size,
			})
		}
	}
	if jsonOut {
		data, err := json.MarshalIndent(receipt, "", "  ")
		if err != nil {
			reportCLIError(stderr, "receipt", "could not encode JSON", err)
			return exitTransactionError
		}
		fmt.Fprintln(stdout, string(data))
		return exitOK
	}
	writeReceiptHuman(stdout, snap, receipt)
	return exitOK
}

func receiptArgs(args []string) (jsonOut bool, id string, help bool, err error) {
	for _, arg := range args {
		switch arg {
		case "--json":
			jsonOut = true
		case "--help", "-h":
			help = true
		default:
			if len(arg) > 1 && arg[0] == '-' {
				return false, "", false, fmt.Errorf("unknown flag %q", arg)
			}
			if id != "" {
				return false, "", false, fmt.Errorf("name one <id>")
			}
			id = arg
		}
	}
	if !help && id == "" {
		return false, "", false, fmt.Errorf("name one <id>; peer status --all lists them")
	}
	if help && id != "" {
		return false, "", false, fmt.Errorf("--help takes no <id>")
	}
	return jsonOut, id, help, nil
}

func writeReceiptHuman(w *os.File, snap *resultread.Snapshot, r resultjson.MetadataReceipt) {
	state, tone := turnState(&envelope.Envelope{Status: envelope.Status(r.Status)}, r.HarvestedAt != nil)
	writeHeader(w, []string{r.Seat, r.Verb, fmt.Sprintf("turn %d", r.Turn)}, state, tone, shortID(r.EngagementID))
	fmt.Fprintln(w)
	rows := []labelled{{label: "id", text: r.EngagementID, command: true}}
	add := func(label, text string) { rows = append(rows, labelled{label: label, text: text}) }
	if snap.FollowedWinner {
		add("winner of", snap.RequestedID)
	}
	add("model", modelField(r.Model))
	if r.EffortRequested != "" {
		add("effort", r.EffortRequested)
	}
	if r.ElapsedMS != nil {
		add("time", humanElapsed(time.Duration(*r.ElapsedMS)*time.Millisecond))
	}
	add("usage", receiptUsageLine(r.Usage))
	if r.Cost.Tokens != nil {
		add("total", groupDigits(*r.Cost.Tokens)+" tokens")
	}
	if c := r.Cost.ChargedMicros; c != nil {
		add("charged", dollars(*c))
	}
	if c := r.Cost.ListEquivalentMicros; c != nil {
		add("list price", dollars(*c))
	}
	if r.ErrorCode != "" {
		add("error", r.ErrorCode)
	}
	if r.Response != nil {
		add("answer", fmt.Sprintf("%s bytes, not checked", groupDigits(r.Response.Bytes)))
		rows = append(rows, labelled{label: "sha256", text: r.Response.SHA256, command: true})
	}
	if r.Source != nil {
		head := "none"
		if r.Source.Head != nil {
			head = *r.Source.Head
		}
		if r.Source.Dirty {
			head += " with changes"
		}
		rows = append(rows, labelled{label: "source", text: head, command: true})
		if r.Source.DiffSHA256 != "" {
			rows = append(rows, labelled{label: "diff sha256", text: r.Source.DiffSHA256, command: true})
		}
	}
	for i, attachment := range r.Attachments {
		name := attachment.Name
		if name == "" {
			name = fmt.Sprintf("file %d", i+1)
		}
		rows = append(rows, labelled{label: "attached", text: fmt.Sprintf("%s  %s bytes  %s", name, groupDigits(attachment.Bytes), attachment.SHA256), command: true})
	}
	if r.BeadActor != "" {
		add("bead actor", r.BeadActor)
	}
	if r.Fence != nil && len(r.Fence.Honor) > 0 {
		add("not enforced", limitNames(r.Fence))
	}
	if r.Verb == "hire" && r.Status == string(envelope.StatusSuccess) {
		add("gates", gatesNotRun)
	}
	writeLabelled(w, rows...)
}

func receiptUsageLine(u envelope.Usage) string {
	if u.Availability != envelope.UsageReported {
		return "unavailable"
	}
	var parts []string
	for _, f := range []struct {
		name string
		n    *int64
	}{{"in", u.Input}, {"out", u.Output}, {"thinking", u.Thinking}, {"cache read", u.CacheRead}, {"cache write", u.CacheWrite}} {
		if f.n != nil {
			parts = append(parts, groupDigits(*f.n)+" "+f.name)
		}
	}
	return strings.Join(parts, ", ")
}

const receiptUsage = `usage: peer receipt <id> [--json]

Print what was recorded about the last turn: status, model, usage, source and
attachments. Never prints the answer, local paths or provider errors.

  --json      one JSON object
  -h, --help  show this message

The answer is not opened, so its digest is not checked. peer result <id> checks
it.
`
