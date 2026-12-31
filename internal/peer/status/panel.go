package status

import (
	"errors"
	"io/fs"
	"strconv"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

const (
	// PanelVoiceNotStarted is a planned voice with no row yet. A synthesis
	// stays here until the voices it reads have finished.
	PanelVoiceNotStarted = "not_started"
	// PanelVoiceUnreadable is a voice whose row exists but cannot be trusted.
	PanelVoiceUnreadable = "unreadable"
	// PanelVoiceSupplied is an answer the caller read from a file. No seat ran.
	PanelVoiceSupplied = "supplied"
)

// Panel is an ask panel parent's voices, in plan order.
type Panel struct {
	// PlanError says why the plan could not be read. Voices then holds the
	// reserved ids alone, so a damaged plan never looks like an empty panel.
	PlanError string
	Voices    []PanelVoice
}

// PanelVoice is one planned voice. EngagementID is empty for a supplied voice.
type PanelVoice struct {
	EngagementID string
	Seat         string
	// Label is the persona a voice was given, or a supplied answer's name.
	Label string
	// State is the row's registry state, or one of the PanelVoice constants.
	State         string
	Terminal      bool
	Synthesis     bool
	LeaseState    string
	HasOutput     bool
	FailureReason string
	Timing        *registry.TurnTiming
}

func buildPanel(row *registry.Row, opts Options, now time.Time) *Panel {
	envelopeRoot := opts.EnvelopeRoot
	if envelopeRoot == "" {
		envelopeRoot = stateroot.Path("envelopes")
	}
	planned, err := engage.PlannedAskVoices(row)
	panel := &Panel{Voices: make([]PanelVoice, 0, len(planned))}
	if err != nil {
		panel.PlanError = err.Error()
		var fileErr *fs.PathError
		if errors.As(err, &fileErr) {
			panel.PlanError = "ask plan manifest unreadable"
		}
	}
	synthesis, synthesisErr := registry.LoadPanelSynthesis(opts.RegistryRoot, row.EngagementID)

	for _, p := range planned {
		voice := PanelVoice{EngagementID: p.EngagementID, Seat: p.Seat, Synthesis: p.Synthesis}
		if p.Voice != nil {
			voice.Label = p.Voice.Persona
		}
		if synthesis != nil && synthesis.EngagementID != "" && synthesis.EngagementID == p.EngagementID {
			voice.Synthesis = true
		}
		if p.External != nil {
			voice.Label = p.External.Label
			voice.State, voice.Terminal, voice.HasOutput = PanelVoiceSupplied, true, true
			panel.Voices = append(panel.Voices, voice)
			continue
		}
		child, err := opts.readRow(opts.RegistryRoot, p.EngagementID)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			voice.State = PanelVoiceNotStarted
			if voice.Synthesis && synthesisErr != nil {
				voice.State, voice.Terminal, voice.FailureReason = PanelVoiceUnreadable, true, synthesisErr.Error()
			} else if voice.Synthesis && synthesis != nil {
				voice.State, voice.Terminal, voice.FailureReason = string(registry.StateError), true, synthesis.Error
			}
		case err != nil:
			voice.State, voice.Terminal, voice.FailureReason = PanelVoiceUnreadable, true, "voice record unreadable"
		case child.ParentEngagementID == nil || *child.ParentEngagementID != row.EngagementID:
			voice.State, voice.Terminal, voice.FailureReason = PanelVoiceUnreadable, true, "the record belongs to another panel"
		default:
			voice.Seat, voice.State, voice.Terminal = child.Seat, string(child.State), child.State.Terminal()
			voice.Timing = child.LatestTiming()
			if !voice.Terminal {
				lease, _ := supervisor.LoadLease(opts.LeaseDir, p.EngagementID)
				voice.LeaseState = voiceLeaseState(child, lease, opts, now)
			}
			if env, err := opts.readEnvelope(envelopeRoot, p.EngagementID); err == nil && env != nil {
				voice.HasOutput = env.Response != nil
			}
			if child.State == registry.StateError || child.State == registry.StateRetired {
				voice.FailureReason = opts.failureCode(envelopeRoot, p.EngagementID)
			}
		}
		panel.Voices = append(panel.Voices, voice)
	}
	return panel
}

func writePanelVersion(b *strings.Builder, p *Panel) {
	if p == nil {
		return
	}
	writeField(b, "panel_plan_error", p.PlanError)
	writeField(b, "panel_voices", strconv.Itoa(len(p.Voices)))
	for _, v := range p.Voices {
		writeField(b, "panel_voice", v.EngagementID)
		writeField(b, "panel_voice_seat", v.Seat)
		writeField(b, "panel_voice_label", v.Label)
		writeField(b, "panel_voice_synthesis", strconv.FormatBool(v.Synthesis))
		writeField(b, "panel_voice_terminal", strconv.FormatBool(v.Terminal))
		writeTimingVersion(b, v.Timing)
		writeField(b, "panel_voice_state", v.State)
		writeField(b, "panel_voice_lease", v.LeaseState)
		writeField(b, "panel_voice_output", strconv.FormatBool(v.HasOutput))
		writeField(b, "panel_voice_failure", v.FailureReason)
	}
}

func writeTimingVersion(b *strings.Builder, t *registry.TurnTiming) {
	if t == nil {
		return
	}
	writeField(b, "turn_timing", strconv.Itoa(t.Turn))
	writeField(b, "started_at", t.StartedAt)
	writeField(b, "first_output_at", t.FirstOutputAt)
	writeField(b, "ended_at", t.EndedAt)
}

type jsonPanel struct {
	PlanError string           `json:"plan_error,omitempty"`
	Voices    []jsonPanelVoice `json:"voices"`
}

type jsonPanelVoice struct {
	EngagementID  *string     `json:"engagement_id"`
	Seat          string      `json:"seat"`
	Label         string      `json:"label,omitempty"`
	State         string      `json:"state"`
	Terminal      bool        `json:"terminal"`
	Synthesis     bool        `json:"synthesis,omitempty"`
	LeaseState    string      `json:"lease_state,omitempty"`
	HasOutput     bool        `json:"has_output"`
	FailureReason string      `json:"failure_reason,omitempty"`
	Timing        *jsonTiming `json:"timing,omitempty"`
}

func jsonPanelOf(p *Panel) *jsonPanel {
	if p == nil {
		return nil
	}
	out := &jsonPanel{PlanError: p.PlanError, Voices: []jsonPanelVoice{}}
	for _, v := range p.Voices {
		voice := jsonPanelVoice{
			Seat: v.Seat, Label: v.Label, State: v.State, Terminal: v.Terminal, Synthesis: v.Synthesis,
			LeaseState: v.LeaseState, HasOutput: v.HasOutput, FailureReason: v.FailureReason,
			Timing: jsonTimingOf(v.Timing),
		}
		if v.EngagementID != "" {
			id := v.EngagementID
			voice.EngagementID = &id
		}
		out.Voices = append(out.Voices, voice)
	}
	return out
}

type jsonTiming struct {
	Turn          int    `json:"turn"`
	StartedAt     string `json:"started_at"`
	FirstOutputAt string `json:"first_output_at,omitempty"`
	EndedAt       string `json:"ended_at,omitempty"`
}

func jsonTimingOf(t *registry.TurnTiming) *jsonTiming {
	if t == nil {
		return nil
	}
	timing := jsonTiming(*t)
	return &timing
}

// Orchestrator remains the stored and JSON seat. It is not a model the reader can ask.
func (s *Snapshot) SeatLabel() string {
	if s.Panel != nil {
		return "panel"
	}
	return s.Seat
}

func (s *Snapshot) PanelID() string {
	if a := s.Admission; a != nil && a.Role == "child" && resultread.ValidID(a.PlanID) && a.PlanID != s.EngagementID {
		return a.PlanID
	}
	return ""
}
