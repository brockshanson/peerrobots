package status

import (
	"encoding/json"
	"time"
)

// Integers describe tracked HEAD residue plus nonignored regular text untracked
// files. Binary/submodule/unborn/deleted worktrees and bounded-read failures are
// unavailable. No effect observation implies progress or health. LastEffectAt
// dates a producer sample, not the underlying write; initial dirt is baseline.
type effectObservation struct {
	Availability string `json:"availability"`
	ObservedAt   string `json:"observed_at"`
	LastEffectAt string `json:"last_effect_at"`
	Added        *int   `json:"added"`
	Deleted      *int   `json:"deleted"`
	Basis        string `json:"basis"`
}

func (d *engagementDigest) absorbEffect(header admittedEvent, raw json.RawMessage) int {
	if header.eventType == "" || header.timestamp == "" || header.eventType == Unadmitted || header.timestamp == Unadmitted {
		return 0
	}
	var payload struct {
		Effect json.RawMessage `json:"effect_observation"`
	}
	if json.Unmarshal(raw, &payload) != nil || len(payload.Effect) == 0 {
		return 0
	}
	var e effectObservation
	if json.Unmarshal(payload.Effect, &e) != nil {
		return 1
	}
	if e.Availability == "unavailable" || e.Availability == "suppressed" {
		if e.Added != nil || e.Deleted != nil || e.LastEffectAt != "" || (e.Availability == "suppressed" && e.ObservedAt != "") {
			return 1
		}
		if e.Availability == "unavailable" {
			stamp, ok := admitTimestamp(e.ObservedAt)
			if !ok || stamp == "" {
				return 1
			}
			e.ObservedAt = stamp
		}
		if d.effect.ObservedAt == "" || compareTimestamps(e.ObservedAt, d.effect.ObservedAt) >= 0 {
			d.effect = e
		}
		return 0
	}
	if e.Availability != "available" || e.Added == nil || e.Deleted == nil || *e.Added < 0 || *e.Deleted < 0 || *e.Added > 8<<20 || *e.Deleted > 8<<20 {
		return 1
	}
	if e.Basis != "" && e.Basis != "head" && e.Basis != "base" {
		return 1
	}
	if e.Basis == "" {
		e.Basis = "head"
	}
	stamp, ok := admitTimestamp(e.ObservedAt)
	if !ok || stamp == "" {
		return 1
	}
	e.ObservedAt = stamp
	if e.LastEffectAt != "" {
		stamp, ok = admitTimestamp(e.LastEffectAt)
		if !ok {
			return 1
		}
		a, _ := time.Parse(time.RFC3339Nano, stamp)
		b, _ := time.Parse(time.RFC3339Nano, e.ObservedAt)
		if a.After(b) {
			return 1
		}
		e.LastEffectAt = stamp
	}
	if d.effect.ObservedAt == "" || compareTimestamps(e.ObservedAt, d.effect.ObservedAt) >= 0 {
		d.effect = e
	}
	return 0
}
