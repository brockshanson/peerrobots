package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/gate"
)

const landDiffLines = 300

var errLandNeedsTerminal = errors.New("land asks before it changes anything, so without a flag it needs a terminal. Elsewhere, pass --preview, then --apply <preview-id>")

var landStdin = os.Stdin

var loadHireLandPreview = engage.LoadHireLandPreview

func canAsk(out *os.File) bool { return isTerminal(landStdin) && isTerminal(out) }

func branchLabel(ref string) string { return strings.TrimPrefix(ref, "refs/heads/") }

func runHireLandAsk(opts engage.HireOptions, id string, lo engage.HireLandOptions, stdout, stderr *os.File) int {
	ctx := context.Background()
	in := bufio.NewReader(landStdin)
	claimed, finished, err := engage.ClaimedHireLand(opts, id)
	if err != nil {
		return reportLandFailure(stdout, stderr, false, err)
	}
	if finished {
		fmt.Fprintln(stdout, "This hire has already landed. Nothing changed now.")
		return applyLand(ctx, opts, id, claimed, lo, false, stdout, stderr)
	}
	if claimed != "" {
		preview, err := loadHireLandPreview(opts, claimed)
		if err != nil {
			return reportLandFailure(stdout, stderr, false, err)
		}
		if lo.Voice != "" && lo.Voice != preview.VoiceEngagementID {
			return reportLandFailure(stdout, stderr, false, &engage.HireLandRefusal{Code: engage.LandFamilyClaimed, Message: "an earlier land of " + preview.VoiceEngagementID + " stopped partway, so no other attempt can land. Leave out --voice to finish it"})
		}
		if code := writeLandPage(stdout, stderr, opts, preview, true); code != exitOK {
			return code
		}
		if !askYes(in, stdout, "An earlier land of this was approved but stopped partway. Finish it?") {
			return landNotDone(stdout, "Nothing changed now.")
		}
		return applyLand(ctx, opts, id, claimed, lo, true, stdout, stderr)
	}
	preview, err := previewHireLand(ctx, opts, id, lo)
	if err != nil {
		return reportLandFailure(stdout, stderr, false, err)
	}
	if code := writeLandPage(stdout, stderr, opts, preview, true); code != exitOK {
		return code
	}
	if !askYes(in, stdout, "Land this on "+branchLabel(preview.BaseRef)+"?") {
		return landNotDone(stdout, "Not landed. Nothing changed.")
	}
	fmt.Fprintln(stdout)
	return applyLand(ctx, opts, id, preview.PreviewID, lo, true, stdout, stderr)
}

func landNotDone(stdout *os.File, text string) int {
	fmt.Fprintln(stdout, text)
	return exitRefused
}

func askYes(in *bufio.Reader, out io.Writer, question string) bool {
	fmt.Fprint(out, question+" [y/N] ")
	line, err := in.ReadString('\n')
	if err != nil {
		fmt.Fprintln(out)
		return false
	}
	answer := strings.ToLower(strings.TrimSpace(line))
	return answer == "y" || answer == "yes"
}

func applyLand(ctx context.Context, opts engage.HireOptions, id, previewID string, lo engage.HireLandOptions, undo bool, stdout, stderr *os.File) int {
	receipt, err := applyHireLand(ctx, opts, id, previewID, lo)
	if err != nil {
		return reportLandFailure(stdout, stderr, false, err)
	}
	rows := []labelled{{label: "landed", text: fmt.Sprintf("%s moved from %s to %s. Nothing was pushed.", branchLabel(receipt.BaseRef), shortOID(receipt.BaseOIDBefore), shortOID(receipt.BaseOIDAfter))}}
	rows = append(rows, beadRow(printableString(receipt.Bead.ID), receipt.Bead.Status)...)
	if receipt.Bead.Error != nil {
		rows = append(rows, labelled{label: "bead error", text: *receipt.Bead.Error})
	}
	for _, tree := range receipt.Worktrees {
		if tree.EngagementID == receipt.VoiceEngagementID && tree.Status == "kept" && tree.Reason != nil {
			rows = append(rows, labelled{label: "worktree", text: *tree.Reason})
		}
		if tree.EngagementID == receipt.VoiceEngagementID && tree.Archive != nil {
			rows = append(rows, labelled{label: "archive", text: tree.Archive.TarPath, command: true})
		}
	}
	if undo {
		rows = append(rows, labelled{label: "undo", text: "git reset --keep " + shortOID(receipt.BaseOIDBefore), command: true})
	}
	writeLabelled(stdout, rows...)
	return exitOK
}

func reportLandFailure(stdout, stderr *os.File, asJSON bool, err error) int {
	if refusal, ok := engage.AsHireLandRefusal(err); ok && refusal.MergeBranch != "" && !asJSON {
		writeCodedError(stderr, "hire land", refusal.Code, "Your branch has commits that this work wasn't built on, so peer can't fast-forward it. Nothing changed. You can merge the work yourself.",
			labelled{label: "read", text: "git diff ..." + refusal.MergeBranch, command: true},
			labelled{label: "merge", text: "git merge " + refusal.MergeBranch, command: true},
			labelled{label: "clean up", text: "peer reap", command: true})
		return exitRefused
	}
	if code, ok := engage.HireLandRefusalCode(err); ok {
		reportHireLandError(stdout, stderr, asJSON, code, err)
		return exitRefused
	}
	reportHireLandError(stdout, stderr, asJSON, "transaction_failed", err)
	return exitTransactionError
}

func writeLandPage(stdout, stderr *os.File, opts engage.HireOptions, p *engage.HireLandPreview, asking bool) int {
	ctx := context.Background()
	diff, truncated, err := engage.HireLandDiff(ctx, p)
	if err != nil {
		return reportLandFailure(stdout, stderr, false, fmt.Errorf("read the diff: %w", err))
	}
	writeHeader(stdout, []string{"land on " + branchLabel(p.BaseRef), diffWords(p.Diffstat)}, "not landed", toneLook, shortID(p.VoiceEngagementID))
	writeRule(stdout)
	shown, left := firstLines(diff, landDiffLines)
	writeAnswer(stdout, shown)
	writeRule(stdout)
	var rows []labelled
	if left > 0 || truncated {
		rows = append(rows, labelled{label: "more", text: fmt.Sprintf("the diff continues for %s. To read it all:", moreLines(left, truncated))},
			labelled{label: "", text: "git diff " + shortOID(p.BaseOID) + " " + shortOID(p.VoiceOID), command: true})
	}
	if text := string(shown); terminalSafe(text) != strings.ReplaceAll(text, "\r\n", "\n") {
		rows = append(rows, labelled{label: "hidden", text: "the diff holds control or text-direction characters that a terminal doesn't show. Check it in an editor."})
	}
	rows = append(rows, landAttempts(ctx, stdout, opts, p)...)
	for _, tree := range p.Worktrees {
		if tree.EngagementID == p.VoiceEngagementID && tree.Path != "" {
			rows = append(rows, labelled{label: "tests", text: "peer didn't run any. The files are in:"}, labelled{label: "", text: tree.Path, command: true})
		}
	}
	if asking {
		rows = append(rows, beadRow(printableString(p.BeadID), "closes when this lands")...)
		rows = append(rows, labelled{label: "if yes", text: landEffectWords(p)})
	}
	writeLabelled(stdout, rows...)
	fmt.Fprintln(stdout)
	return exitOK
}

func landEffectWords(p *engage.HireLandPreview) string {
	text := fmt.Sprintf("%s moves from %s to %s. Nothing is pushed.", branchLabel(p.BaseRef), shortOID(p.BaseOID), shortOID(p.VoiceOID))
	for _, tree := range p.Worktrees {
		if tree.EngagementID == p.VoiceEngagementID && tree.Disposition == "archive_and_remove" {
			text += " The hire's folder is archived and removed."
		}
	}
	return text
}

func moreLines(left int, truncated bool) string {
	if truncated {
		return "more than " + counted(left, "line")
	}
	return counted(left, "line")
}

func firstLines(data []byte, limit int) ([]byte, int) {
	at := 0
	for n := 0; n < limit; n++ {
		next := bytes.IndexByte(data[at:], '\n')
		if next < 0 {
			return data, 0
		}
		at += next + 1
	}
	if at == len(data) {
		return data, 0
	}
	left := bytes.Count(data[at:], []byte("\n"))
	if data[len(data)-1] != '\n' {
		left++
	}
	return data[:at], left
}

func landAttempts(ctx context.Context, w io.Writer, opts engage.HireOptions, p *engage.HireLandPreview) []labelled {
	if len(p.Worktrees) < 2 {
		return nil
	}
	harvest, err := engage.HarvestParentHire(ctx, opts, p.FamilyEngagementID)
	if err != nil {
		return []labelled{{label: "attempts", text: "unreadable: " + cliErrorMessage("", err)}}
	}
	var rows []labelled
	for _, v := range harvest.Voices {
		text := hintID(w, v.EngagementID)
		if v.Diffstat != nil {
			text += "  " + diffWords(*v.Diffstat)
		}
		if !v.Healthy && v.State != "retired" {
			text += "  failed"
		}
		if v.EngagementID == p.VoiceEngagementID {
			text += "  shown above"
		}
		rows = append(rows, labelled{label: "attempt", text: text})
	}
	if p.RecordedWinner != nil {
		rows = append(rows, labelled{label: "suggested", text: hintID(w, *p.RecordedWinner) + ", by " + pickedBy(opts, p.FamilyEngagementID, harvest.GateSource)})
	}
	return append(rows, labelled{label: "compare", text: "peer hire land " + hintID(w, p.FamilyEngagementID) + " --voice <attempt>", command: true})
}

func pickedBy(opts engage.HireOptions, family string, source *string) string {
	if source != nil {
		switch *source {
		case "single-success":
			return "peer: no other attempt finished"
		case gate.SourceClaude, gate.SourceAgent:
			judge, err := engage.LoadHireJudge(opts.RegistryRoot, family)
			if err != nil {
				return "a judge whose record is unreadable"
			}
			text := judgeName(judge) + readWords(judge.Read)
			if judge.Reasoning != "" {
				text += ": " + judge.Reasoning
			}
			return text
		}
	}
	return "peer: the first that finished"
}

func judgeName(j *engage.HireJudge) string {
	if j.Model == "" {
		return seatName(j.Seat)
	}
	return seatName(j.Seat) + " (" + j.Model + ")"
}

func readWords(read string) string {
	switch read {
	case gate.ReadCode:
		return ", which read the code changes"
	case gate.ReadPart:
		return ", which read only part of the code changes"
	}
	return ", which read the reports and not the code"
}
