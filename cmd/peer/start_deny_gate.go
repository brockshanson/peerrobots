package main

import (
	"context"
	"io"
	"os"
	"slices"

	"github.com/peerrobots/peerrobots/internal/peer/denygate"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

func startDenyRefusal(verb string, stderr io.Writer, attachments []string) *denygate.Refusal {
	refusal := denygate.Check("", attachments)
	if refusal != nil {
		reportCLIError(stderr, verb, "start refused", refusal)
	}
	return refusal
}

func refuseUntrustedFolder(verb string, stderr io.Writer) error {
	err := worktree.CheckCaller(context.Background(), ".")
	if err != nil {
		reportCLIError(stderr, verb, "start refused", err)
	}
	return err
}

var (
	folderVerbs = []string{"hire", "nudge", "reap", "promote", "trust"}
	recordVerbs = []string{"status", "result", "receipt", "wait", "watch", "events", "ack", "role", accessVerb}
)

func folderRefused(verb string, args []string, stdout, stderr *os.File) bool {
	if !slices.Contains(folderVerbs, verb) && (os.Getenv("PEERROBOTS_DIR") != "" || !slices.Contains(recordVerbs, verb)) {
		return false
	}
	return withJSONErrorGuard(verb, args, stdout, stderr, func(_ []string, _, errs *os.File) int {
		if refuseUntrustedFolder(verb, errs) != nil {
			return exitRefused
		}
		return exitOK
	}) != exitOK
}

func plannedDenyRefusal(refusal *denygate.Refusal) plannedHireStart {
	out := plannedHireRefusal("", refusal.Code)
	out.Failure.Precondition = "operator_start_gate"
	out.Warnings = []string{refusal.Error()}
	return out
}
