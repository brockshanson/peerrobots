package main

import (
	"cmp"
	"fmt"
	"io"
	"runtime"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/doctor"
	"github.com/peerrobots/peerrobots/internal/peer/driver/claude"
	"github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	"github.com/peerrobots/peerrobots/internal/peer/driver/copilot"
	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
)

var doctorWords = map[string]struct{ word, tone string }{
	"ready":         {"ready", toneNone},
	"not signed in": {"signed out", toneLook},
	"not ready":     {"blocked", toneFailed},
	"not installed": {"missing", toneNone},
	"unknown":       {"unknown", toneLook},
}

func testedVersion(seat, platform string) string {
	version := "-"
	switch seat {
	case "codex":
		version, _, _ = codex.MeasurementFor(platform)
	case "claude":
		version, _, _ = claude.MeasurementFor(platform)
	case "copilot":
		version, _, _ = copilot.Measurement()
	case "gemini":
		version, _, _ = gemini.MeasurementFor(platform)
	}
	return version
}

func doctorLines(w io.Writer, r doctor.Report) []string {
	platform := doctorPlatform
	if platform == "" {
		platform = runtime.GOOS
	}
	wide := 9
	for _, s := range r.Seats {
		wide = max(wide, displayWidth(s.Version))
	}
	lines := []string{fmt.Sprintf("%-7s  %-10s  %-*s  %s", "AGENT", "STATE", wide, "VERSION", "TESTED")}
	var install, fix, limits, checks, notes []labelled
	for _, s := range r.Seats {
		state, ok := doctorWords[s.Status]
		if !ok {
			state.word = s.Status
		}
		version, tested := s.Version, testedVersion(s.Seat, platform)
		switch {
		case strings.Contains(s.Note, "did not answer"):
			version = "no answer"
		case version == "":
			version = "-"
		}
		lines = append(lines, fmt.Sprintf("%-7s  %s%s  %-*s  %s", s.Seat,
			paint(w, state.tone, state.word), strings.Repeat(" ", max(10-len(state.word), 0)), wide, version, tested))
		// Codex and claude keep their limits on another version; these two do not.
		pinned := s.ClaimsUnmeasured && (s.Seat == "gemini" || s.Seat == "copilot")
		checked := s.SelfCheck != nil && s.SelfCheck.Problem == "" && len(s.SelfCheck.Jobs) > 0 && len(s.SelfCheck.NotCovered) == 0
		if (s.HonorReason != "" || pinned) && s.Status != "not installed" && (!checked || !s.ClaimsUnmeasured) {
			why := s.Warning
			switch {
			case s.ClaimsUnmeasured && s.Version == "":
				why = "version unknown; its sandbox was tested on " + tested
			case s.Status == "ready" && (s.Seat == "gemini" && gemini.UntestedVersionWarning(s.Version, platform) != "" ||
				s.Seat == "copilot" && strings.HasPrefix(platform, "darwin") && copilot.UntestedVersionWarning(s.Version) != ""):
				why = "warns and runs: sandbox not tested on " + version + ", only on " + tested
			case s.ClaimsUnmeasured && s.Status != "not ready":
				why = "sandbox not tested on " + version + ", only on " + tested
			}
			limits = append(limits, labelled{label: s.Seat, text: why})
		}
		if c := s.SelfCheck; c != nil {
			checks = append(checks, labelled{label: s.Seat, text: selfCheckText(c)})
		}
		if s.SignIn != "" {
			notes = append(notes, labelled{label: s.Seat, text: s.SignIn})
		}
		if _, why, blocked := strings.Cut(s.Note, cantHireClaude); blocked {
			notes = append(notes, labelled{label: s.Seat, text: cantHireClaude + why})
		}
		if s.SandboxFix != "" {
			fix = append(fix, labelled{label: s.Seat, text: cmp.Or(s.SandboxWhy, "Ubuntu stops its sandbox, so it can't run commands. To allow it:")})
			fix = append(fix, commandRows(s.Seat, s.SandboxFix)...)
		}
		switch s.Status {
		case "ready":
			continue
		case "not installed":
			install = append(install, commandRows(s.Seat, s.Fix)...)
			continue
		case "unknown":
			note := withoutDrift(s.Note)
			if s.SignIn != "" {
				note = strings.TrimPrefix(strings.Replace(note, s.SignIn, "", 1), "; ")
			}
			if s.HonorReason == "" && note != "" {
				fix = append(fix, labelled{label: s.Seat, text: strings.TrimPrefix(note, s.Seat+" ")})
			}
		case "not ready":
			if s.SandboxFix != "" && s.SandboxWhy != "" {
				continue
			}
			if s.HonorReason == "" {
				fix = append(fix, labelled{label: s.Seat, text: strings.TrimPrefix(s.Warning, s.Seat+" ")})
			}
		}
		fix = append(fix, commandRows(s.Seat, s.Fix)...)
	}
	for _, p := range r.PeerWarnings {
		text := fmt.Sprintf("runs peer %s, older than this one (%s): %s", p.Version, p.CLIVersion, p.ConfigPath)
		if p.Comparison != "older" {
			text = fmt.Sprintf("peer version unknown (%s): %s", p.Reason, p.ConfigPath)
		}
		notes = append(notes, labelled{label: p.Surface, text: text})
	}
	for _, n := range r.RateNotices {
		text := "list price ends " + n.ValidUntil + "; update peer"
		if n.Expired {
			text = "list price expired " + n.ValidUntil + "; update peer"
		}
		notes = append(notes, labelled{label: n.Model, text: text})
	}
	if g := r.StartDenyGate; g.Present || g.CWDDenied {
		var parts []string
		if g.Present && !g.Valid {
			parts = append(parts, "invalid, so nothing can start: "+g.ListPath)
		} else if g.Present {
			parts = append(parts, counted(g.RuleCount, "rule")+" in "+g.ListPath)
		}
		if g.CWDDenied {
			parts = append(parts, "agents can't start in this folder")
		}
		text := strings.Join(parts, "; ")
		notes = append(notes, labelled{label: "deny list", text: text})
	}
	if r.GitWarning != "" {
		notes = append(notes, labelled{label: "git", text: r.GitWarning})
	}
	if note := strings.TrimSpace(strings.TrimSuffix(r.PlatformNote, r.GitWarning)); note != "" {
		notes = append(notes, labelled{label: "wsl", text: note})
	}
	for _, block := range []struct {
		name string
		rows []labelled
	}{{"INSTALL", install}, {"FIX", fix}, {"CHECKED JUST NOW", checks}, {"NOT ENFORCED", limits}, {"NOTES", notes}} {
		if len(block.rows) == 0 {
			continue
		}
		var b strings.Builder
		writeLabelled(&b, block.rows...)
		lines = append(lines, "", paint(w, toneBold, block.name))
		lines = append(lines, strings.Split(strings.TrimRight(b.String(), "\n"), "\n")...)
	}
	return lines
}

func withoutDrift(note string) string {
	if i := strings.Index(note, "); "); i > 0 && strings.HasPrefix(note, "installed ") {
		return note[i+3:]
	}
	return note
}

func commandRows(label, commands string) []labelled {
	var rows []labelled
	for _, line := range strings.Split(commands, "\n") {
		if line == "" {
			continue
		}
		rows = append(rows, labelled{label: label, text: line, command: true})
		label = ""
	}
	return rows
}
