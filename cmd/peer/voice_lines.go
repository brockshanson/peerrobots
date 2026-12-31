package main

import (
	"fmt"
	"io"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
	"github.com/peerrobots/peerrobots/internal/peer/status"
)

type voiceList struct {
	out            io.Writer
	hire, terminal bool
	winner         string
	seen           map[string]int
	rows           []labelled
}

func (l *voiceList) add(index int, v status.PanelVoice) {
	tag := fmt.Sprintf("[%d]", index)
	name := v.Seat
	switch {
	case v.State == status.PanelVoiceSupplied:
		tag, name = "file", v.Label
		if name == "" {
			name = "File"
		}
	case v.Synthesis:
		name = "Synthesis"
		if v.Seat != "" {
			name += " · " + seatName(v.Seat)
		}
	default:
		name = seatName(v.Seat)
		if l.seen == nil {
			l.seen = make(map[string]int)
		}
		l.seen[name]++
		if n := l.seen[name]; n > 1 {
			name += fmt.Sprintf(" %d", n)
		}
		if v.Label != "" {
			name += " · " + v.Label
		}
	}
	text := strings.Join(strings.Fields(name), " ") + " · " + l.word(v)
	if v.EngagementID != "" {
		text += "  " + hintID(l.out, v.EngagementID)
	}
	l.rows = append(l.rows, labelled{label: tag, text: text, command: true})
}

func seatName(s string) string {
	if s == "" {
		return "Voice"
	}
	if s[0] >= 'a' && s[0] <= 'z' {
		return strings.ToUpper(s[:1]) + s[1:]
	}
	return s
}

func (l *voiceList) word(v status.PanelVoice) string {
	switch v.State {
	case status.PanelVoiceSupplied:
		return "From a file"
	case status.PanelVoiceUnreadable, "unavailable":
		return "Unreadable"
	case status.PanelVoiceNotStarted, "missing":
		if v.Synthesis && v.FailureReason == "synthesis_skipped" {
			return "Did not run"
		}
		if l.terminal {
			return "Not started"
		}
		if v.Synthesis {
			return "Waits for all"
		}
		return "Starting"
	case "idle":
		if l.hire {
			if v.EngagementID != "" && v.EngagementID == l.winner {
				return "Picked"
			}
			return "Finished"
		}
		return "Answered"
	case "retired":
		if v.FailureReason == "" {
			if l.hire {
				return "Not picked"
			}
			return "Cancelled"
		}
		fallthrough
	case "error":
		reason := strings.ToLower(v.FailureReason)
		switch {
		case strings.Contains(strings.NewReplacer("_", "", "-", "", " ", "").Replace(reason), "signin") || strings.Contains(reason, "auth") || strings.Contains(reason, "login"):
			return "Sign-in failed"
		case strings.Contains(reason, "timeout") || strings.Contains(reason, "time_out") || strings.Contains(reason, "deadline"):
			return "Timed out"
		case reason == resultread.CaptureFailureCode:
			return "Failed · files weren't saved"
		case reason == "cancelled":
			return "Cancelled"
		case v.Synthesis && v.Timing == nil && strings.HasPrefix(reason, "synthesis "):
			return "Did not run"
		}
		return "Failed"
	}
	switch v.LeaseState {
	case "abandoned":
		return "Lost contact"
	case "suspect":
		return "No heartbeat"
	}
	switch v.State {
	case "minting":
		return "Starting"
	case "invoking":
		if v.Timing == nil {
			return "Running"
		}
		if v.Timing.FirstOutputAt == "" {
			return "No output yet"
		}
		return "Working"
	}
	return "Unknown"
}

func statusVoices(out io.Writer, s *status.Snapshot) []labelled {
	l := voiceList{out: out, terminal: s.State.Terminal()}
	if p := s.Panel; p != nil {
		if p.PlanError != "" {
			l.rows = append(l.rows, labelled{label: "plan", text: "Unreadable. Showing the reserved voices."})
		}
		index := 0
		for _, synthesis := range []bool{false, true} {
			for _, v := range p.Voices {
				if v.Synthesis != synthesis {
					continue
				}
				l.add(index, v)
				if v.State != status.PanelVoiceSupplied {
					index++
				}
			}
		}
	} else if h := s.HireParent; h != nil {
		l.hire, l.winner = true, h.WinnerEngagementID
		for i, id := range h.VoiceEngagementIDs {
			v := status.PanelVoice{EngagementID: id.EngagementID, State: status.PanelVoiceUnreadable}
			for _, d := range h.VoiceDetail {
				if d.EngagementID == v.EngagementID {
					v.Seat, v.State, v.Timing, v.LeaseState, v.FailureReason = d.Seat, string(d.State), d.Timing, d.LeaseState, d.FailureReason
					break
				}
			}
			l.add(i, v)
		}
	}
	return l.rows
}

func overviewVoices(out io.Writer, o *resultread.Overview) []labelled {
	l := voiceList{out: out, hire: o.Parent.Verb == "hire", terminal: registry.State(o.Parent.State).Terminal()}
	if id := o.Parent.WinnerEngagementID; id != nil {
		l.winner = *id
	}
	for _, s := range o.Slots {
		v := status.PanelVoice{Seat: s.Seat, Label: s.Label, Synthesis: s.Synthesis, EngagementID: s.EngagementID, State: s.State, FailureReason: s.FailureReason}
		if v.Label == "" && s.RoleName != "" {
			v.Label = "@" + s.RoleName
		}
		if v.FailureReason == "" && registry.State(v.State).Terminal() && s.ObservedState != "success" {
			v.FailureReason = s.ObservedState
		}
		l.add(s.RequestedSlot, v)
	}
	return l.rows
}
