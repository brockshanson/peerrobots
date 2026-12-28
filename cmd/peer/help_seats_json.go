package main

import (
	"encoding/json"
	"io"
	"os"
	"runtime"

	"github.com/peerrobots/peerrobots/internal/peer/askseat"
	"github.com/peerrobots/peerrobots/internal/peer/driver/claude"
	"github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	"github.com/peerrobots/peerrobots/internal/peer/driver/copilot"
	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

const (
	seatsWhySchema        = "peer-help-seats-why.v1"
	seatsWhySchemaVersion = "1.2.0"
)

type seatsWhyDoc struct {
	Schema        string                `json:"schema"`
	SchemaVersion string                `json:"schema_version"`
	Posture       string                `json:"posture"`
	Entries       []seatsWhyEntry       `json:"entries"`
	Unavailable   []seatsWhyUnavailable `json:"unavailable"`
}

type seatsWhyEntry struct {
	Seat        string        `json:"seat"`
	Slat        string        `json:"slat"`
	Mode        string        `json:"mode"`
	Enforcement string        `json:"enforcement"`
	Class       string        `json:"class,omitempty"`
	Summary     string        `json:"summary"`
	How         string        `json:"how"`
	Reads       *seatsWhyRead `json:"reads,omitempty"`
	Evidence    *seatEvidence `json:"evidence,omitempty"`
	SubClaims   []seatsWhySub `json:"sub_claims,omitempty"`
}

type seatsWhyRead struct {
	Limited bool   `json:"limited"`
	Summary string `json:"summary"`
}

type seatEvidence struct {
	Platform            string  `json:"platform"`
	MeasuredPlatform    string  `json:"measured_platform"`
	CLIVersionMeasured  string  `json:"cli_version_measured"`
	CLIVersionInstalled *string `json:"cli_version_installed"`
	PinMatch            *bool   `json:"pin_match"`
	MeasuredOn          string  `json:"measured_on"`
}

type seatsWhySub struct {
	Name        string `json:"name"`
	Mode        string `json:"mode"`
	Enforcement string `json:"enforcement"`
	EnforcedBy  string `json:"enforced_by"`
	Class       string `json:"class,omitempty"`
	Summary     string `json:"summary"`
	How         string `json:"how"`
}

type seatsWhyUnavailable struct {
	Seat  string `json:"seat"`
	Error string `json:"error"`
}

func buildSeatsWhyDoc() seatsWhyDoc {
	return buildSeatsWhyDocWith(os.Getenv)
}

func buildSeatsWhyDocWith(getenv func(string) string) seatsWhyDoc {
	doc := seatsWhyDoc{Schema: seatsWhySchema, SchemaVersion: seatsWhySchemaVersion, Posture: "ask", Entries: []seatsWhyEntry{}, Unavailable: []seatsWhyUnavailable{}}
	if getenv == nil {
		getenv = os.Getenv
	}
	for _, seat := range askseat.AskSeats {
		reads, profile, lerr, ferr := seatAskProfile(seat, getenv)
		if err := firstErr(lerr, ferr); err != nil {
			doc.Unavailable = append(doc.Unavailable, seatsWhyUnavailable{Seat: seat, Error: err.Error()})
			continue
		}
		entries := seatsWhyEntries(seat, profile, reads)
		ev := evidenceForWith(seat, getenv, runtime.GOOS)
		for i := range entries {
			entries[i].Evidence = ev
		}
		doc.Entries = append(doc.Entries, entries...)
	}
	return doc
}

func seatsWhyEntries(seat string, p fence.Profile, readLimit string) []seatsWhyEntry {
	out := make([]seatsWhyEntry, 0, len(fence.AllSlats))
	for _, slat := range fence.AllSlats {
		sp, ok := p[slat]
		if !ok {
			continue
		}
		e := seatsWhyEntry{
			Seat:        seat,
			Slat:        string(slat),
			Mode:        sp.Mode,
			Enforcement: string(sp.Enforcement),
			Summary:     fence.PlainSummary(slat, sp),
			How:         fence.PlainHow(sp),
		}
		if slat == fence.SlatFS {
			_, summary := fence.ReadWords(readLimit)
			e.Reads = &seatsWhyRead{Limited: readLimit != "", Summary: summary}
		}
		if sp.Enforcement == fence.Honor {
			e.Class = string(sp.HonorReason)
		}
		for _, sub := range sp.SubClaims {
			s := seatsWhySub{
				Name:        string(sub.Name),
				Mode:        sub.Mode,
				Enforcement: string(sub.Enforcement),
				EnforcedBy:  string(sub.EnforcedBy),
				Summary:     fence.PlainSubSummary(slat, sub),
				How:         fence.PlainSubHow(sub),
			}
			if sub.Enforcement == fence.Honor {
				s.Class = string(sub.HonorReason)
			}
			e.SubClaims = append(e.SubClaims, s)
		}
		out = append(out, e)
	}
	return out
}

var seatMeasurements = map[string]struct {
	measurement func(platform string) (version, date, measuredPlatform string)
	installed   func(getenv func(string) string) string
}{
	"claude":  {claude.MeasurementFor, func(func(string) string) string { return claude.DetectClaudeVersion() }},
	"copilot": {func(string) (string, string, string) { return copilot.Measurement() }, func(func(string) string) string { return copilot.DetectCopilotVersion() }},
	"codex":   {codex.MeasurementFor, func(func(string) string) string { return codex.DetectCodexVersion() }},
	"gemini":  {gemini.MeasurementFor, gemini.DetectAgyVersionFor},
}

func evidenceFor(seat string) *seatEvidence {
	return evidenceForWith(seat, os.Getenv, runtime.GOOS)
}

func evidencePlatform(platform string) string {
	if platform == runtime.GOOS {
		return platform + "/" + runtime.GOARCH
	}
	return platform + "/unknown"
}

func evidenceForWith(seat string, getenv func(string) string, platform string) *seatEvidence {
	m, ok := seatMeasurements[seat]
	if !ok {
		return nil
	}
	version, date, measuredPlatform := m.measurement(platform)
	ev := &seatEvidence{Platform: evidencePlatform(platform), MeasuredPlatform: measuredPlatform, CLIVersionMeasured: version, MeasuredOn: date}
	installed := m.installed(getenv)
	if installed != "" {
		match := installed == version
		ev.CLIVersionInstalled, ev.PinMatch = &installed, &match
	}
	return ev
}

func seatVersionDriftNote(seat, platform string) string {
	switch seat {
	case "codex":
		return seatVersionDriftNoteFor(seat, platform, codex.DetectCodexVersion())
	case "claude":
		return seatVersionDriftNoteFor(seat, platform, claude.DetectClaudeVersion())
	}
	return ""
}

func seatVersionDriftNoteFor(seat, platform, installed string) string {
	switch seat {
	case "codex":
		d := codex.CheckCodexVersionFor(installed, platform)
		if d.Absent || d.Drifted {
			return d.DriftMessage()
		}
	case "claude":
		d := claude.CheckClaudeVersionFor(installed, platform)
		if d.Absent || d.Drifted {
			return d.DriftMessage()
		}
	}
	return ""
}

func firstErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func helpSeatsJSON(w io.Writer) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(buildSeatsWhyDoc())
}
