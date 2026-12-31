package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"github.com/peerrobots/peerrobots/internal/peer/status"
)

// Only a failed registry row read may construct this error. A missing
// envelope, blob, executable, or brief is a different failure.
type missingEngagementError struct {
	ID    string
	Cause error
}

func (e *missingEngagementError) Error() string {
	return "no engagement " + e.ID + " (peer status lists them)"
}
func (e *missingEngagementError) Unwrap() error { return e.Cause }

func loadCLIEngagement(root, id string) (*registry.Row, error) {
	row, err := registry.LoadForReading(root, id)
	if errors.Is(err, os.ErrNotExist) {
		return nil, &missingEngagementError{ID: id, Cause: err}
	}
	if err == nil {
		row.PanelSynthesis, err = findPanelSynthesis(root, id)
	}
	return row, err
}

func loadCLIEngagementToChange(root, id string) (*registry.Row, error) {
	row, err := loadCLIEngagement(root, id)
	if err == nil {
		err = row.RefuseChange()
	}
	return row, err
}

func cliErrorMessage(context string, err error) string {
	var linked *stateroot.LinkedError
	if errors.As(err, &linked) {
		return linked.Error()
	}
	var absent *missingEngagementError
	if errors.As(err, &absent) {
		if os.Getenv("PEER_DEBUG") == "1" && absent.Cause != nil {
			return absent.Error() + ": " + absent.Cause.Error()
		}
		return absent.Error()
	}
	var blobMissing *resultread.BlobMissingError
	if errors.As(err, &blobMissing) {
		msg := blobMissing.Error()
		if os.Getenv("PEER_DEBUG") == "1" && blobMissing.Cause != nil {
			msg += ": " + blobMissing.Cause.Error()
		}
		if context != "" {
			return context + ": " + msg
		}
		return msg
	}
	var notFound *status.ErrNotFound
	if errors.As(err, &notFound) {
		return (&missingEngagementError{ID: notFound.EngagementID}).Error()
	}
	if err == nil {
		return context
	}
	if os.Getenv("PEER_DEBUG") == "1" {
		if context != "" {
			return context + ": " + err.Error()
		}
		return err.Error()
	}
	var ledger *bead.CommandError
	if errors.As(err, &ledger) {
		if context != "" {
			return context + ": " + ledger.Public()
		}
		return ledger.Public()
	}
	var newer *registry.NewerRecordError
	var foreign *registry.ForeignRecordError
	var refused error
	if errors.As(err, &newer) {
		refused = newer
	} else if errors.As(err, &foreign) {
		refused = foreign
	}
	if refused != nil {
		if context != "" {
			return context + ": " + refused.Error()
		}
		return refused.Error()
	}
	var pathError *os.PathError
	if cliPrivateCause(err) || errors.As(err, &pathError) {
		if context != "" {
			return context + " (set PEER_DEBUG=1 for details)"
		}
		return "operation failed (set PEER_DEBUG=1 for details)"
	}
	for {
		cause := errors.Unwrap(err)
		adviceFollows := cause != nil && !strings.HasSuffix(err.Error(), cause.Error())
		if cause == nil || adviceFollows {
			break
		}
		err = cause
	}
	message := err.Error()
	// These are known helper namespaces, never arbitrary colon splitting:
	// user text and Windows drive letters must retain their punctuation.
	for _, prefix := range []string{"peer: ", "status: ", "promote: ", "nudge: ", "registry: ", "result: ", "events: ", "hire: "} {
		message = strings.TrimPrefix(message, prefix)
	}
	if context != "" && context != "command failed" {
		return context + ": " + message
	}
	return message
}
func reportCLIError(stderr io.Writer, verb, context string, err error) string {
	message := cliErrorMessage(context, err)
	fmt.Fprintf(stderr, "peer %s: %s\n", verb, strings.ReplaceAll(seatText(stderr, message), "\n", "\n  "))
	return message
}
func reportIDCLIError(stdout, stderr *os.File, verb, context, id string, err error, jsonOut bool) {
	message := reportCLIError(stderr, verb, context, err)
	if jsonOut {
		writeAskCLIError(stdout, "transaction_failed", message, id)
	}
}

func cliPrivateCause(err error) bool {
	if err == nil {
		return false
	}
	var path *os.PathError
	var syscall *os.SyscallError
	var link *os.LinkError
	if errors.As(err, &path) || errors.As(err, &syscall) || errors.As(err, &link) {
		return true
	}
	for _, prefix := range []string{"registry:", "envelope:", "blob:", "fsutil:", "mcpinstall:"} {
		if strings.HasPrefix(err.Error(), prefix) {
			return true
		}
	}
	if joined, ok := err.(interface{ Unwrap() []error }); ok {
		for _, child := range joined.Unwrap() {
			if cliPrivateCause(child) {
				return true
			}
		}
	}
	return cliPrivateCause(errors.Unwrap(err))
}
