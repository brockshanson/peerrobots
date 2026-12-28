package main

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/term"
	"github.com/mattn/go-runewidth"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/findings"
)

var modelSources = map[string]string{
	"rollout_turn_context":    "codex's own session log",
	"assistant_message_model": "claude's own reply",
	"agy_log_file":            "agy's own log file",
	"model.call_final_result": "copilot's own event stream",
}

func writeModelProvenance(w io.Writer, prefix string, m envelope.Model) {
	if m.Observed == nil || m.Source == nil {
		return
	}
	where, ok := modelSources[*m.Source]
	if !ok {
		where = "the seat's own " + *m.Source
	}
	writeWrapped(w, prefix, "observed: from "+where+", not an independent check", outputWidth())
}

func outputWidth() int {
	if n, err := strconv.Atoi(os.Getenv("COLUMNS")); err == nil && n > 0 {
		return max(n, 40)
	}
	if isTerminal(os.Stderr) {
		if n, err := terminalWidth(os.Stderr); err == nil && n > 0 {
			return max(n, 40)
		}
	}
	return 80
}

var isTerminal = func(f *os.File) bool { return term.IsTerminal(f.Fd()) }

var terminalWidth = func(f *os.File) (int, error) {
	n, _, err := term.GetSize(f.Fd())
	return n, err
}

var csiSequence = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)

func terminalSafe(s string) string {
	s = csiSequence.ReplaceAllString(s, "")
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(s)
	return strings.Map(func(r rune) rune {
		if (unicode.IsControl(r) && r != '\n' && r != '\t') || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, s)
}

// fileName escapes what a name could use to hide or fake a line, on a pipe as well.
func fileName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp) || r == unicode.ReplacementChar {
			b.WriteString(strings.Trim(strconv.QuoteRuneToASCII(r), "'"))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func seatText(w io.Writer, s string) string {
	if f, ok := w.(*os.File); ok && isTerminal(f) {
		return terminalSafe(s)
	}
	return s
}

func writeAnswer(stdout *os.File, data []byte) {
	text := seatText(stdout, string(data))
	io.WriteString(stdout, text)
	if !strings.HasSuffix(text, "\n") {
		fmt.Fprintln(stdout)
	}
}

func writeWrapped(w io.Writer, prefix, text string, width int) {
	words := strings.Fields(seatText(w, text))
	firstW := width - displayWidth(prefix)
	indent := strings.Repeat(" ", displayWidth(prefix))
	for _, word := range words {
		if n := displayWidth(word); n > firstW && n <= width-2 {
			indent = "  "
			break
		}
	}
	first, i := "", 0
	for ; i < len(words); i++ {
		n := displayWidth(words[i])
		if (first == "" && n > firstW) || (first != "" && displayWidth(first)+1+n > firstW) {
			break
		}
		if first == "" {
			first = words[i]
		} else {
			first += " " + words[i]
		}
	}
	fmt.Fprintln(w, strings.TrimRight(prefix+first, " "))
	if i < len(words) {
		for _, line := range wrapWords(strings.Join(words[i:], " "), width-displayWidth(indent)) {
			fmt.Fprintf(w, "%s%s\n", indent, line)
		}
	}
}

func displayWidth(s string) int { return runewidth.StringWidth(s) }

func writeFindingsHuman(w io.Writer, prefix string, doc findings.Document, width int) {
	n := len(doc.Findings)
	noun := "findings"
	if n == 1 {
		noun = "finding"
	}
	fmt.Fprintf(w, "%s%d %s\n", prefix, n, noun)
	sevWidth := 0
	for _, f := range doc.Findings {
		if len(f.Severity) > sevWidth {
			sevWidth = len(f.Severity)
		}
	}
	indent := strings.Repeat(" ", 2+sevWidth+2)
	body := width - len(indent)
	for _, f := range doc.Findings {
		where := "(no file)"
		if f.File != nil {
			where = *f.File
			if f.Line != nil {
				where += ":" + strconv.Itoa(*f.Line)
			}
		}
		for i, line := range wrapWords(seatText(w, where), body) {
			if i == 0 {
				fmt.Fprintf(w, "  %-*s  %s\n", sevWidth, f.Severity, line)
				continue
			}
			fmt.Fprintf(w, "%s%s\n", indent, line)
		}
		for _, line := range wrapWords(seatText(w, f.Claim), body) {
			fmt.Fprintf(w, "%s%s\n", indent, line)
		}
		if note := findingNote(f); note != "" {
			for _, line := range wrapWords(seatText(w, note), body) {
				fmt.Fprintf(w, "%s%s\n", indent, line)
			}
		}
	}
}

func findingNote(f findings.Finding) string {
	switch {
	case f.Confidence != "" && f.Evidence != "":
		return "(" + f.Confidence + " confidence) " + f.Evidence
	case f.Confidence != "":
		return "(" + f.Confidence + " confidence)"
	case f.Evidence != "":
		return "(evidence) " + f.Evidence
	}
	return ""
}

func wrapList(text string, width int) []string {
	const sep = " · "
	var lines []string
	for _, item := range strings.Split(text, sep) {
		if n := len(lines); n > 0 && displayWidth(lines[n-1]+sep+item) <= width {
			lines[n-1] += sep + item
			continue
		}
		lines = append(lines, item)
	}
	return lines
}

func wrapWords(text string, width int) []string {
	if width < 10 {
		width = 10
	}
	// Two spaces separate fields, so a line that fits keeps its spacing.
	if !strings.ContainsAny(text, "\n\t") && text != "" && displayWidth(text) <= width {
		return []string{text}
	}
	var lines []string
	cur := ""
	for _, word := range strings.Fields(text) {
		for displayWidth(word) > width {
			if cur != "" {
				lines = append(lines, cur)
				cur = ""
			}
			line, rest := splitDisplayWidth(word, width)
			lines = append(lines, line)
			word = rest
		}
		switch {
		case cur == "":
			cur = word
		case displayWidth(cur)+1+displayWidth(word) <= width:
			cur += " " + word
		default:
			lines = append(lines, cur)
			cur = word
		}
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

func splitDisplayWidth(s string, width int) (string, string) {
	lastBoundary := 0
	for boundary := range s {
		if boundary == 0 {
			continue
		}
		if displayWidth(s[:boundary]) > width {
			return s[:lastBoundary], s[lastBoundary:]
		}
		lastBoundary = boundary
	}
	return s[:lastBoundary], s[lastBoundary:]
}
