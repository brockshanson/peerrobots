package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/pricing"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultjson"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
	"github.com/peerrobots/peerrobots/internal/peer/status"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

const finishedWindow = 24 * time.Hour

const (
	sectionNeedsYou = "NEEDS YOU"
	sectionRunning  = "RUNNING"
	sectionFinished = "FINISHED"
)

type statusLine struct {
	section, state, tone, age, took, tokens, note string
	snap                                          *status.Snapshot
	turn                                          int
}

func statusLineOf(s *status.Snapshot, envelopeRoot string, now time.Time) statusLine {
	l := statusLine{snap: s, section: sectionFinished, state: string(s.State), tokens: "-", took: "-", turn: s.Turns}
	var env *envelope.Envelope
	if s.State.Terminal() {
		if env, _, _, _ = loadEnvelopeTurn(envelopeRoot, s.EngagementID, 0); env == nil {
			env = refusalEnvelope(envelopeRoot, s.EngagementID)
		} else {
			l.turn = max(l.turn, env.Turn)
			if followUpDied(s.State, env) {
				l.turn++
			}
		}
	}
	last := parseStamp(s.CreatedAt)
	if !s.FinishedAt.IsZero() {
		last = s.FinishedAt
	}
	l.age = ageSince(last, now)
	if s.ElapsedKnown {
		l.took = humanElapsed(time.Duration(s.ElapsedSeconds) * time.Second)
	}
	if u := s.RunningUsage; u != nil && u.TokensIn+u.TokensOut > 0 {
		l.tokens = groupDigits(int64(u.TokensIn + u.TokensOut))
	}
	if env != nil {
		if ms := resultjson.ElapsedOf(env); ms != nil {
			l.took = humanElapsed(time.Duration(*ms) * time.Millisecond)
		}
		if n := pricing.Of(env.Seat, env.Model, env.Usage, resultjson.Now()).Tokens; n != nil {
			l.tokens = groupDigits(*n)
		}
	}
	switch {
	case s.LeaseState == supervisor.StateAbandoned:
		l.section, l.state, l.tone, l.note = sectionNeedsYou, "lost", toneFailed, "worker process is gone"
	case s.LeaseState == supervisor.StateSuspect:
		l.section, l.state, l.tone, l.note = sectionNeedsYou, "lost", toneFailed, "worker stopped reporting"
	case s.State == registry.StateError:
		l.state, l.tone = "failed", toneFailed
		if env != nil && env.Status != envelope.StatusSuccess {
			l.state, l.tone = turnState(env, s.Harvested)
			if env.Error != nil {
				l.note = env.Error.Code
			}
		}
		if s.FailureReason != "" {
			l.note = s.FailureReason
		}
		if resultread.CaptureFailed(env) {
			l.note = resultread.CaptureFailureNotice
		}
		if resultread.CaptureFailed(env) {
			l.note = resultread.CaptureFailureNotice
		}
		if !s.Harvested {
			l.section = sectionNeedsYou
		}
	case s.Judge != nil && s.Judge.Verdict != "":
		l.state, l.note = s.Judge.Verdict, "on "+shortID(s.Judge.JudgedEngagementID)
		if s.Judge.Open {
			l.section, l.tone = sectionNeedsYou, verdictTone(s.Judge.Verdict)
		} else if !s.Harvested && !last.IsZero() && now.Sub(last) < finishedWindow {
			l.section = sectionNeedsYou
		}
	case s.Judge != nil && s.Judge.Open:
		l.section, l.state, l.tone = sectionNeedsYou, "unreadable", toneFailed
		l.note = "the saved verdict on " + shortID(s.Judge.JudgedEngagementID) + " can't be read"
	case s.State == registry.StateIdle:
		l.state = "done"
		if s.Harvested {
			l.state = "seen"
		} else if !last.IsZero() && now.Sub(last) < finishedWindow {
			l.section, l.tone = sectionNeedsYou, toneLook
		}
	case s.State == registry.StateRetired:
		l.state, l.note = "removed", s.RetireReason
		if s.Verb == "hire" {
			l.state = "not picked"
		}
	case s.Disposition.NeedsAttention():
		l.section, l.state, l.tone, l.note = sectionNeedsYou, "failing", toneFailed, "the agent reported a failure"
	case s.State == registry.StateMinting:
		l.section, l.state = sectionRunning, "starting"
	default:
		l.section, l.state = sectionRunning, "working"
		switch {
		case s.AttentionReason != "":
			l.state, l.tone = "quiet", toneLook
			l.note = "no output for " + shortSpan(time.Duration(s.AttentionElapsedSeconds)*time.Second)
		case s.Disposition == status.DispositionStale && s.SecondsSinceLastEventKnown:
			l.state, l.tone = "quiet", toneLook
			l.note = "no output for " + shortSpan(time.Duration(s.SecondsSinceLastEvent)*time.Second)
		case s.Disposition == status.DispositionStale:
			l.state, l.tone, l.note = "quiet", toneLook, "no events recorded"
		}
	}
	return l
}

func parseStamp(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

func ageSince(t, now time.Time) string {
	if t.IsZero() || t.After(now) {
		return "-"
	}
	return shortSpan(now.Sub(t))
}

func shortSpan(d time.Duration) string {
	switch {
	case d < time.Minute:
		return strconv.Itoa(int(d/time.Second)) + "s"
	case d < time.Hour:
		return strconv.Itoa(int(d/time.Minute)) + "m"
	case d < 48*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + "h"
	}
	return strconv.Itoa(int(d/(24*time.Hour))) + "d"
}

func reportTime(report *status.Report) time.Time {
	if t := parseStamp(report.Freshness.CheckedAt); !t.IsZero() {
		return t
	}
	return time.Now()
}

func writeStatusList(w *os.File, report *status.Report, envelopeRoot string) {
	if report.Unchanged {
		fmt.Fprintln(w, "unchanged")
		return
	}
	now := reportTime(report)
	sections, listID := map[string][]statusLine{}, listIDs(report.Snapshots)
	idWidth, seatWidth := len("ID"), len("copilot")
	for _, s := range report.DisplayRows() {
		l := statusLineOf(s, envelopeRoot, now)
		if parent := s.PanelID(); parent != "" {
			label := listID[parent]
			if label == "" {
				label = parent
			}
			l.note = strings.TrimSpace(l.note + "  panel " + label)
		}
		sections[l.section] = append(sections[l.section], l)
		idWidth, seatWidth = max(idWidth, len(listID[s.EngagementID])), max(seatWidth, len(s.SeatLabel()))
	}
	if len(report.Snapshots) == 0 {
		fmt.Fprintln(w, "no engagements")
	} else {
		row := func(id, seat, verb, state, tone, age, took, tokens, note string) {
			pad := strings.Repeat(" ", max(9-len(state), 0))
			line := fmt.Sprintf("%-*s  %-*s  %-5s  %s%s  %-6s  %-7s  %9s", idWidth, id, seatWidth, seat, verb, paint(w, tone, state), pad, age, took, tokens)
			if note != "" {
				line += "   " + note
			}
			fmt.Fprintln(w, strings.TrimRight(line, " "))
		}
		row("ID", "AGENT", "VERB", "STATE", toneNone, "AGE", "TIME", "TOKENS", "")
		for _, name := range []string{sectionNeedsYou, sectionRunning, sectionFinished} {
			if len(sections[name]) == 0 {
				continue
			}
			fmt.Fprintf(w, "\n%s\n", paint(w, toneBold, name))
			for _, l := range sections[name] {
				row(listID[l.snap.EngagementID], l.snap.SeatLabel(), l.snap.Verb, l.state, l.tone, l.age, l.took, l.tokens, l.note)
			}
		}
	}
	var foot []labelled
	for _, o := range report.PathOverlaps {
		ids := make([]string, len(o.EngagementIDs))
		for i, id := range o.EngagementIDs {
			ids[i] = listID[id]
			if ids[i] == "" {
				ids[i] = shortID(id)
			}
		}
		foot = append(foot, labelled{label: "overlap", text: fileName(o.Path) + " (" + strings.Join(ids, ", ") + ")"})
	}
	foot = append(foot, reportGaps(report)...)
	if n := report.HiddenIdle + report.HiddenRetired + report.HarvestedHidden; n > 0 {
		foot = append(foot, labelled{label: strconv.Itoa(n) + " older", text: "peer status --all", command: true})
	}
	if len(foot) > 0 {
		fmt.Fprintln(w)
		writeLabelled(w, foot...)
	}
}

func listIDs(rows []status.Snapshot) map[string]string {
	seen := map[string]int{}
	for i := range rows {
		seen[shortID(rows[i].EngagementID)]++
	}
	out := map[string]string{}
	for i := range rows {
		id := rows[i].EngagementID
		if out[id] = shortID(id); seen[out[id]] > 1 {
			out[id] = id
		}
	}
	return out
}

// A short listing must not be taken for a complete one.
func reportGaps(report *status.Report) []labelled {
	var rows []labelled
	if report.PathOverlapsIncomplete {
		rows = append(rows, labelled{label: "overlap", text: "not checked for every hire"})
	}
	if report.EventLogMissing && len(report.Snapshots) > 0 {
		rows = append(rows, labelled{label: "event log", text: "missing; activity unknown"})
	}
	if n := report.EventParseErrors + report.EventFieldsRejected; n > 0 {
		rows = append(rows, labelled{label: "event log", text: fmt.Sprintf("%d unreadable; activity may be incomplete", n)})
	}
	return rows
}

func writeStatusDetail(w *os.File, report *status.Report, envelopeRoot string) {
	if report.Unchanged || len(report.Snapshots) == 0 {
		writeStatusList(w, report, envelopeRoot)
		return
	}
	s := &report.Snapshots[0]
	l := statusLineOf(s, envelopeRoot, reportTime(report))
	left := []string{s.SeatLabel(), s.Verb}
	if s.Turns > 1 {
		left = append(left, fmt.Sprintf("%d turns", s.Turns))
	}
	writeHeader(w, left, l.state, l.tone, shortID(s.EngagementID))
	fmt.Fprintln(w)
	rows := []labelled{
		{label: "id", text: s.EngagementID, command: true},
		{label: "age", text: l.age},
		{label: "time", text: l.took},
		{label: "tokens", text: l.tokens},
	}
	add := func(label, text string) {
		if text != "" {
			rows = append(rows, labelled{label: label, text: text})
		}
	}
	if parent := s.PanelID(); parent != "" {
		rows = append(rows, labelled{label: "panel", text: "peer status " + parent, command: true})
	}
	add("note", l.note)
	if s.ActiveToolPresent {
		add("tool", status.ToolLabel(s))
	}
	if u := s.RunningUsage; u != nil {
		var credits []string
		if u.NanoAIU != nil {
			credits = append(credits, groupDigits(*u.NanoAIU)+" nano-AIU")
		}
		if u.PremiumRequests != nil {
			credits = append(credits, fmt.Sprintf("%d premium", *u.PremiumRequests))
		}
		add("credits", strings.Join(credits, ", "))
	}
	if s.RunningUsage != nil && s.RunningUsage.Quota != nil && s.RunningUsage.Quota.UsedPercent != nil {
		add("quota", fmt.Sprintf("%.0f%% used", *s.RunningUsage.Quota.UsedPercent))
	}
	if s.Verb == "hire" && s.HireParent == nil {
		if s.ChangedPaths == nil {
			add("files", "unavailable; if the hire's folder still exists, run peer status in its project")
		} else if len(s.ChangedPaths) == 0 {
			add("files", "none changed")
		}
		for i, p := range s.ChangedPaths {
			label := ""
			if i == 0 {
				label = "files"
			}
			rows = append(rows, labelled{label: label, text: fileName(p.Path), command: true})
		}
	}
	if s.Outcome != nil && s.Outcome.CaptureSHA != "" {
		add("commit", s.Outcome.CaptureSHA)
	}
	for _, o := range report.PathOverlaps {
		var others []string
		mine := false
		for _, id := range o.EngagementIDs {
			if id == s.EngagementID {
				mine = true
			} else {
				others = append(others, shortID(id))
			}
		}
		if mine && len(others) > 0 {
			add("overlap", fileName(o.Path)+" also changed by "+strings.Join(others, ", "))
		}
	}
	rows = append(rows, statusVoices(w, s)...)
	if p := s.HireParent; p != nil && p.Stuck {
		add("stuck", p.StuckReason)
	}
	for _, o := range s.RepeatedToolTargets {
		add("repeat", o.Evidence)
	}
	rows = append(rows, reportGaps(report)...)
	writeLabelled(w, rows...)
	fmt.Fprintln(w)
	writeLabelled(w, statusNext(s, l, hintID(w, s.EngagementID))...)
}

func statusNext(s *status.Snapshot, l statusLine, id string) []labelled {
	switch {
	case l.state == "lost" || l.state == "failing":
		return []labelled{{label: "events", text: "peer events " + id, command: true}}
	case s.State.Terminal():
		next := []labelled{{label: "read", text: "peer result " + id, command: true}}
		if s.Judge != nil && s.Judge.Open && s.Judge.Verdict != "" {
			judged := s.Judge.JudgedEngagementID
			if id != s.EngagementID {
				judged = shortID(judged)
			}
			return append(next,
				labelled{label: "done", text: resultjson.AckCommand(judged, s.Judge.JudgedTurn), command: true},
				labelled{text: resultjson.AckCommand(id, l.turn), command: true})
		}
		if !s.Harvested && s.State != registry.StateRetired {
			next = append(next, labelled{label: "done", text: resultjson.AckCommand(id, l.turn), command: true})
		}
		return next
	}
	next := []labelled{{label: "wait", text: "peer wait " + id, command: true}}
	if s.Verb == "ask" || s.Verb == "hire" {
		next = append(next, labelled{label: "stop", text: "peer " + s.Verb + " kill " + id, command: true})
	}
	return next
}
