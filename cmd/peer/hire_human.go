package main

import (
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/gate"
	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
)

func shortOID(oid string) string {
	if len(oid) == 40 || len(oid) == 64 {
		return oid[:9]
	}
	return oid
}

func diffWords(d engage.HarvestDiffstat) string {
	return fmt.Sprintf("%s  +%d -%d", counted(d.Files, "file"), d.Insertions, d.Deletions)
}

func counted(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func beadRow(id, note string) []labelled {
	if id == "" || id == "none" || id == "null" {
		return nil
	}
	return []labelled{{label: "bead", text: strings.TrimSpace(id + "  " + note), command: true}}
}

func reportCaptureFailure(stderr io.Writer, env *envelope.Envelope) {
	if resultread.CaptureFailed(env) {
		fmt.Fprintln(stderr, resultread.CaptureFailureNotice)
	}
}

// A pipe keeps the "peer: hire voice" lines, which callers parse.
func writeHireHuman(stdout, stderr *os.File, result *engage.HireResult, blobRoot, beadID, parentID string) {
	winner := ""
	if result.GateDecision != nil {
		winner = result.Voices[result.GateDecision.WinnerIndex].EngagementID
	}
	for i, v := range result.Voices {
		if i > 0 {
			fmt.Fprintln(stderr)
		}
		if v.Envelope == nil {
			writeCodedError(stderr, "hire", "unknown", "no record was saved for "+v.EngagementID)
			continue
		}
		writeTurnHeader(stderr, v.Envelope, v.Envelope.Turn, v.EngagementID, false)
		reportCaptureFailure(stderr, v.Envelope)
		if v.Envelope.Response != nil && (v.Envelope.Status == envelope.StatusSuccess || resultread.CaptureFailed(v.Envelope)) {
			writeRule(stderr)
			if data, err := blob.ReadResponse(blobRoot, v.Envelope.Response.SHA256, v.Envelope.Response.BlobPath); err != nil {
				reportCLIError(stderr, "hire", "saved answer unreadable", err)
			} else {
				writeAnswer(stdout, data)
			}
			writeRule(stderr)
			fmt.Fprintln(stderr, spendLine(v.Envelope))
		}
		rows := turnNotes(v.Envelope, "hire")
		if v.EngagementID == winner {
			rows = append([]labelled{{label: "suggested", text: result.GateDecision.Reasoning}}, rows...)
		}
		if v.Envelope.Error != nil {
			rows = append(rows, labelled{label: "error", text: v.Envelope.Error.Code + ": " + v.Envelope.Error.Message})
		}
		if archived := result.ArchivedLosers[v.EngagementID]; archived != nil {
			rows = append(rows, labelled{label: "archive", text: archived.Bundle.TarPath, command: true})
		} else if v.Workdir != "" {
			rows = append(rows, labelled{label: "worktree", text: v.Workdir, command: true})
		}
		writeLabelled(stderr, rows...)
	}
	fmt.Fprintln(stderr)
	id := hintID(stderr, parentID)
	next := beadRow(beadID, "")
	if noneFinished(result) {
		writeLabelled(stderr, append(next, labelled{label: "gate", text: gate.ErrNoneFinished.Error()}, labelled{label: "clean up", text: "peer reap", command: true})...)
		return
	}
	if hireExitCode(result.Voices) == exitOK {
		if canAsk(stderr) {
			writeLabelled(stderr, append(next, labelled{label: "review and land", text: "peer hire land " + id, command: true})...)
			return
		}
		next = append(next, labelled{label: "land", text: "peer hire land " + id + " --preview", command: true})
	}
	writeLabelled(stderr, append(next, labelled{label: "review", text: "peer hire harvest " + id, command: true})...)
}

func writeHireStarted(w io.Writer, id, beadID string, voices int) {
	rows := beadRow(beadID, "")
	if voices > 1 {
		rows = append(rows, labelled{label: "voices", text: fmt.Sprint(voices)})
	}
	writeLabelled(w, append(rows,
		labelled{label: "watch", text: "peer status " + id, command: true},
		labelled{label: "stop", text: "peer hire kill " + id, command: true})...)
}

func hireStateWord(state string) (string, string) {
	switch registry.State(state) {
	case registry.StateMinting:
		return "starting", toneNone
	case registry.StateInvoking:
		return "working", toneNone
	case registry.StateIdle:
		return "done", toneNone
	case registry.StateError:
		return "failed", toneFailed
	case registry.StateRetired:
		return "not picked", toneNone
	}
	return state, toneNone
}

func writeHarvestHuman(w *os.File, r *engage.HarvestResult) {
	state, tone := hireStateWord(r.ParentState)
	writeHeader(w, []string{"hire", counted(len(r.Voices), "voice")}, state, tone, shortID(r.ParentEngagementID))
	fmt.Fprintln(w)
	base := r.BaseRef
	if r.BaseOID != nil {
		base = strings.TrimSpace(base + "  " + shortOID(*r.BaseOID))
	}
	if r.BaseError != nil {
		base = strings.TrimSpace(base + "  unreadable: " + r.BaseError.Message)
	}
	rows := append([]labelled{{label: "id", text: r.ParentEngagementID, command: true}}, beadRow(printableString(r.BeadID), "")...)
	rows = append(rows, labelled{label: "base", text: base})
	if r.WinnerEngagementID != nil {
		rows = append(rows, labelled{label: "winner", text: hintID(w, *r.WinnerEngagementID), command: true})
	}
	writeLabelled(w, rows...)
	for _, v := range r.Voices {
		state, tone := hireStateWord(v.State)
		fmt.Fprintln(w)
		writeHeader(w, []string{"voice"}, state, tone, shortID(v.EngagementID))
		rows := []labelled{{label: "branch", text: v.Branch, command: true}}
		switch {
		case v.CommitsAheadOfBase == nil:
			rows = append(rows, labelled{label: "commits", text: "unknown"})
		default:
			text := fmt.Sprint(*v.CommitsAheadOfBase)
			if v.HeadOID != nil {
				text += "  " + shortOID(*v.HeadOID)
			}
			rows = append(rows, labelled{label: "commits", text: text})
		}
		if v.Diffstat != nil {
			rows = append(rows, labelled{label: "changes", text: diffWords(*v.Diffstat)})
		}
		if v.WorktreeMissing {
			rows = append(rows, labelled{label: "worktree", text: "missing"})
		}
		if !v.HasResponse {
			rows = append(rows, labelled{label: "answer", text: "none"})
		} else {
			rows = append(rows, labelled{label: "answer", text: "peer result " + hintID(w, v.EngagementID), command: true})
		}
		if v.Error != nil {
			rows = append(rows, labelled{label: "error", text: v.Error.Operation + ": " + v.Error.Message})
		}
		writeLabelled(w, rows...)
	}
	if d := r.Diff; d != nil {
		fmt.Fprintln(w)
		writeHarvestDiff(w, d)
	}
}

func writeHarvestDiff(w *os.File, d *engage.HarvestDiffPage) {
	writeHeader(w, []string{"diff", shortOID(d.BaseOID) + ".." + shortOID(d.HeadOID)}, "bytes from "+groupDigits(int64(d.Offset)), toneNone, shortID(d.EngagementID))
	writeRule(w)
	data, err := base64.StdEncoding.DecodeString(d.ContentBase64)
	if err != nil {
		fmt.Fprintln(w, "unreadable diff")
	} else {
		writeAnswer(w, data)
	}
	writeRule(w)
	if d.Truncated && d.NextOffset != nil {
		writeLabelled(w, labelled{label: "more", text: fmt.Sprintf("--diff-voice %s --offset %d", hintID(w, d.EngagementID), *d.NextOffset), command: true})
	}
}

func writeLandPreview(w *os.File, id string, r *engage.HireLandPreview) {
	writeHeader(w, []string{"land preview", r.BaseRef}, "nothing changed", toneNone, shortID(r.VoiceEngagementID))
	fmt.Fprintln(w)
	rows := append([]labelled{{label: "move", text: shortOID(r.BaseOID) + " to " + shortOID(r.VoiceOID) + "  " + diffWords(r.Diffstat)}},
		beadRow(printableString(r.BeadID), r.BeadAction)...)
	for _, tree := range r.Worktrees {
		rows = append(rows, labelled{label: "worktree", text: hintID(w, tree.EngagementID) + "  " + tree.Disposition})
	}
	writeLabelled(w, append(rows, labelled{label: "expires", text: r.ExpiresAt})...)
	fmt.Fprintln(w)
	writeLabelled(w, labelled{label: "apply", text: fmt.Sprintf("peer hire land %s --apply %s", hintID(w, id), r.PreviewID), command: true})
}

func writeLandReceipt(w *os.File, r *engage.HireLandReceipt) {
	writeHeader(w, []string{"land", r.BaseRef}, r.Outcome, toneNone, shortID(r.VoiceEngagementID))
	fmt.Fprintln(w)
	rows := append([]labelled{{label: "moved", text: shortOID(r.BaseOIDBefore) + " to " + shortOID(r.BaseOIDAfter)}},
		beadRow(printableString(r.Bead.ID), r.Bead.Status)...)
	if r.Bead.Error != nil {
		rows = append(rows, labelled{label: "bead error", text: *r.Bead.Error})
	}
	for _, tree := range r.Worktrees {
		text := hintID(w, tree.EngagementID) + "  " + tree.Status
		if tree.Reason != nil {
			text += ": " + *tree.Reason
		}
		rows = append(rows, labelled{label: "worktree", text: text})
	}
	writeLabelled(w, rows...)
}

func writeKillHuman(w *os.File, r *engage.KillResult) {
	bead := ""
	switch {
	case r.NoOp:
		fmt.Fprintf(w, "peer hire kill: %s had already ended\n", hintID(w, r.ParentEngagementID))
	case r.Outcome == "idle":
		fmt.Fprintf(w, "peer hire kill: every voice of %s had ended, so the gate ran instead\n", hintID(w, r.ParentEngagementID))
	default:
		fmt.Fprintf(w, "stopped %s\n", hintID(w, r.ParentEngagementID))
		bead = "released, still open"
	}
	rows := beadRow(printableString(r.BeadID), bead)
	for _, v := range r.Voices {
		state, _ := hireStateWord(v.StateAfter)
		if v.Signalled {
			state = "stopped"
		}
		text := hintID(w, v.EngagementID) + "  " + state

		switch {
		case v.Worktree.Removed:
			text += "  worktree removed"
		case v.Worktree.PreservedDirty:
			text += "  worktree kept, it has changes"
		case v.Worktree.AlreadyGone:
			text += "  worktree already gone"
		}
		rows = append(rows, labelled{label: "voice", text: text})
		if v.Worktree.ArchivedAt != nil {
			rows = append(rows, labelled{label: "archive", text: *v.Worktree.ArchivedAt, command: true})
		}
	}
	writeLabelled(w, rows...)
}

func writeReapEntry(w *os.File, e reapJSONEntry) {
	verdict := strings.ReplaceAll(e.Verdict, "_", " ")
	fmt.Fprintf(w, "%-12s %s  %9s  %s\n", verdict, hintID(w, e.EngagementID), humanBytes(e.SizeBytes), seatText(w, e.Reason))
}

func writeReapTotals(w *os.File, r *reaper.WorktreeReapResult, dryRun bool) {
	if r.Removed+r.WouldRemove+r.Preserved+r.Skipped == 0 {
		fmt.Fprintln(w, "no hire worktrees")
		return
	}
	verb, n, size := "removed", r.Removed, r.ReclaimedBytes
	if dryRun {
		verb, n, size = "would remove", r.WouldRemove, r.ReclaimableBytes
	}
	fmt.Fprintf(w, "\n%s %d (%s)  kept %d  skipped %d\n", verb, n, humanBytes(size), r.Preserved, r.Skipped)
}
