package main

import (
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/pricing"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultjson"
)

// A state at the far edge of a wide terminal reads as unrelated.
const layoutWidth = 72

const (
	toneNone   = ""
	toneBold   = "1"
	toneDim    = "2"
	toneFailed = "31"
	toneLook   = "33"
)

func pageWidth() int { return min(outputWidth(), layoutWidth) }

var colourOn = func(f *os.File) bool {
	if !isTerminal(f) || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	return runtime.GOOS != "windows" || os.Getenv("WT_SESSION") != ""
}

func paint(w io.Writer, tone, s string) string {
	if f, ok := w.(*os.File); !ok || tone == toneNone || s == "" || !colourOn(f) {
		return s
	}
	return "\x1b[" + tone + "m" + s + "\x1b[0m"
}

// Rules on stderr can bracket an answer on stdout only when both streams meet.
func sameScreen(stdout, stderr *os.File) bool {
	if isTerminal(stdout) && isTerminal(stderr) {
		return true
	}
	a, errA := stdout.Stat()
	b, errB := stderr.Stat()
	return errA == nil && errB == nil && os.SameFile(a, b)
}

func shortID(id string) string {
	if strings.HasPrefix(id, "eng_") && len(id) == 30 {
		return id[len(id)-6:]
	}
	return id
}

// A pipe gets the whole id: a kept short one may stop being unique.
func hintID(w io.Writer, id string) string {
	if f, ok := w.(*os.File); ok && isTerminal(f) {
		return shortID(id)
	}
	return id
}

func writeHeader(w io.Writer, left []string, state, tone, id string) {
	width := pageWidth()
	line, right := strings.Join(left, "  "), state+"  "+id
	painted := paint(w, tone, state) + "  " + id
	gap := width - displayWidth(line) - displayWidth(right)
	if gap >= 2 {
		fmt.Fprintln(w, line+strings.Repeat(" ", gap)+painted)
		return
	}
	for _, part := range wrapWords(line, width) {
		fmt.Fprintln(w, part)
	}
	fmt.Fprintln(w, strings.Repeat(" ", max(width-displayWidth(right), 0))+painted)
}

func writeRule(w io.Writer) {
	fmt.Fprintln(w, paint(w, toneDim, strings.Repeat("─", pageWidth())))
}

type labelled struct {
	label, text string
	// A command stays on one line however long it is, so it can be copied.
	command bool
}

func writeLabelled(w io.Writer, rows ...labelled) {
	pad := 0
	for _, r := range rows {
		pad = max(pad, displayWidth(r.label))
	}
	for _, r := range rows {
		label := fmt.Sprintf("%-*s  ", pad, r.label)
		if r.command {
			fmt.Fprintln(w, paint(w, toneDim, label)+seatText(w, r.text))
			continue
		}
		for i, line := range wrapWords(seatText(w, r.text), pageWidth()-pad-2) {
			if i > 0 {
				label = strings.Repeat(" ", pad+2)
			}
			fmt.Fprintln(w, paint(w, toneDim, label)+line)
		}
	}
}

func writeCodedError(w io.Writer, verb, code, message string, next ...labelled) {
	fmt.Fprintf(w, "peer %s: %s\n", verb, paint(w, toneFailed, code))
	writeWrapped(w, "", message, pageWidth())
	if len(next) > 0 {
		fmt.Fprintln(w)
		writeLabelled(w, next...)
	}
}

func turnState(env *envelope.Envelope, seen bool) (string, string) {
	switch env.Status {
	case envelope.StatusSuccess:
		if seen {
			return "seen", toneNone
		}
		return "unreviewed", toneLook
	case envelope.StatusTruncated:
		return "truncated", toneLook
	case envelope.StatusRefused:
		return "refused", toneFailed
	case envelope.StatusTimeout:
		return "timed out", toneFailed
	case envelope.StatusCancelled:
		return "cancelled", toneFailed
	}
	return "failed", toneFailed
}

func modelField(m envelope.Model) string {
	switch {
	case m.Observed == nil || m.Verification == envelope.Unverified:
		if m.Requested == "" {
			return "model unconfirmed"
		}
		return m.Requested + " (unconfirmed)"
	case m.Requested != "" && *m.Observed != m.Requested:
		return *m.Observed + ", asked " + m.Requested
	}
	return *m.Observed
}

func writeTurnHeader(w io.Writer, env *envelope.Envelope, turn int, id string, seen bool) {
	left := []string{env.Seat, seatText(w, modelField(env.Model))}
	if ms := resultjson.ElapsedOf(env); ms != nil {
		left = append(left, humanElapsed(time.Duration(*ms)*time.Millisecond))
	}
	if turn > 1 {
		left = append(left, "turn "+strconv.Itoa(turn))
	}
	state, tone := turnState(env, seen)
	writeHeader(w, left, state, tone, shortID(id))
}

func rowSeen(row *registry.Row) bool {
	return row != nil && row.HarvestedAt != nil && *row.HarvestedAt != ""
}

func humanElapsed(d time.Duration) string {
	if d < time.Second {
		return "<1s"
	}
	d = d.Round(time.Second)
	if d < time.Minute {
		return strconv.Itoa(int(d/time.Second)) + "s"
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm%02ds", int(d/time.Minute), int(d%time.Minute/time.Second))
	}
	if d < 48*time.Hour {
		return fmt.Sprintf("%dh%02dm", int(d/time.Hour), int(d%time.Hour/time.Minute))
	}
	return shortSpan(d)
}

func groupDigits(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func tokensField(c pricing.Cost) string {
	if c.Tokens == nil {
		return "tokens unavailable"
	}
	return groupDigits(*c.Tokens) + " tokens"
}

func dollars(micros int64) string { return fmt.Sprintf("$%.4f", float64(micros)/1e6) }

func spendLine(env *envelope.Envelope) string {
	c := pricing.Of(env.Seat, env.Model, env.Usage, resultjson.Now())
	parts := []string{tokensField(c)}
	if c.ChargedMicros != nil && *c.ChargedMicros > 0 {
		parts = append(parts, dollars(*c.ChargedMicros)+" charged")
	} else if c.ListEquivalentMicros != nil {
		parts = append(parts, dollars(*c.ListEquivalentMicros)+" list")
	}
	return strings.Join(parts, "  ")
}

const gatesNotRun = "not run; run them before you land this"

func turnNotes(env *envelope.Envelope, verb string) []labelled {
	var rows []labelled
	for _, w := range env.Warnings {
		if w.Code == envelope.WarningCodeSeatVersionUntested || w.Code == envelope.WarningCodeNamedSitesMissing || w.Code == envelope.WarningCodeKeptCopyUsed || w.Code == envelope.WarningCodeNoSandbox || w.Code == envelope.WarningCodeSetupTokenIgnored || w.Code == envelope.WarningCodeNoComparison {
			rows = append(rows, labelled{label: "warning", text: w.Message})
		}
		if w.Code == envelope.WarningCodeSearchedThroughPeer {
			rows = append(rows, labelled{label: "searched", text: w.Message})
		}
		if w.Code == envelope.WarningCodeNoGitIdentity {
			rows = append(rows, labelled{label: "author", text: w.Message})
		}
	}
	if unenforced := resultjson.HonorSummary(env.Fence); unenforced != nil {
		rows = append(rows, labelled{label: "not enforced", text: limitNames(unenforced)})
	}
	if verb == "hire" && env.Status == envelope.StatusSuccess {
		rows = append(rows, labelled{label: "gates", text: gatesNotRun})
	}
	return rows
}

func noAnswerRows(w io.Writer, env *envelope.Envelope, id string, siblings []int) []labelled {
	var rows []labelled
	if len(siblings) > 0 {
		rows = append(rows, labelled{label: "earlier", text: fmt.Sprintf("peer result %s --turn %d", hintID(w, id), siblings[len(siblings)-1]), command: true})
	}
	if env.Error != nil && env.Error.ProviderHandle != nil {
		rows = append(rows, labelled{label: "provider id", text: *env.Error.ProviderHandle, command: true})
	}
	return rows
}

func refusalRows(code, message string) []labelled {
	if code != "fence_unenforced" {
		return nil
	}
	rows := []labelled{{label: "check", text: "peer doctor", command: true}}
	if strings.Contains(message, gemini.WorktreeInTempDir) {
		rows = []labelled{{label: "keep limit", text: `export PEERROBOTS_DIR="$HOME/.peerrobots"`, command: true}}
	}
	return append(rows, labelled{label: "drop limit", text: "add --unfenced --confirm-unfenced", command: true})
}

func writeStillRunning(w io.Writer, verb, id string, waited time.Duration) {
	fmt.Fprintf(w, "peer %s: %s is still running after %s\n\n", verb, id, waited)
	writeLabelled(w,
		labelled{label: "wait", text: "peer wait " + hintID(w, id), command: true},
		labelled{label: "read", text: "peer result " + hintID(w, id), command: true})
}

func limitNames(f *resultjson.FenceSummary) string {
	var names []string
	for _, h := range f.Honor {
		names = append(names, fence.Label(h.Slat))
	}
	return strings.Join(names, ", ")
}
