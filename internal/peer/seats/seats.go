// Package seats owns the roster shared by Peer-facing surfaces.
package seats

import (
	"fmt"
	"runtime"
)

// Seat records where one named seat is available. LedgerPool is separate so
// future seats may share a provider quota without adding a second pool row.
type Seat struct {
	Name       string
	Ask        bool
	Hire       bool
	LedgerPool string
}

// Registry preserves declaration order because that order is public CLI and
// MCP output.
type Registry []Seat

// HireRefusalReason identifies a platform restriction before a provider is
// resolved, so callers can distinguish a withheld seat from an unknown one.
type HireRefusalReason string

const HireRefusalNativeWindowsUnfenced HireRefusalReason = "native_windows_unfenced"

// HireRefusal is a typed preflight refusal for an otherwise known hire seat.
type HireRefusal struct {
	Seat     string
	Platform string
	Reason   HireRefusalReason
}

func (e *HireRefusal) Error() string {
	if e.Seat == "claude" {
		return fmt.Sprintf("peer hire claude is unavailable on native %s (%s): Claude's own sandbox does not work there, so nothing would hold its commands. "+
			"Use peer ask claude, or hire codex", e.Platform, e.Reason)
	}
	return fmt.Sprintf("peer hire %s is unavailable on native %s (%s): with the network off, %s's own sandbox there still lets a command look up DNS names, "+
		"which is enough to send your code out. Use peer ask %s, or hire codex", e.Seat, e.Platform, e.Reason, e.Seat, e.Seat)
}

var defaultRegistry = Registry{
	{Name: "codex", Ask: true, Hire: true, LedgerPool: "codex"},
	{Name: "gemini", Ask: true, Hire: true, LedgerPool: "gemini"},
	{Name: "claude", Ask: true, Hire: true, LedgerPool: "claude"},
	{Name: "copilot", Ask: true, Hire: true, LedgerPool: "copilot"},
}

// Canonical returns the name peer uses and saves for a seat the user named.
// Antigravity's program is agy, so agy is accepted wherever gemini is.
func Canonical(name string) string {
	if name == "agy" {
		return "gemini"
	}
	return name
}

func TakesEffort(name string) bool { return name == "codex" }

// Default returns the roster for the native platform.
func Default() Registry { return DefaultForPlatform(runtime.GOOS) }

// DefaultForPlatform returns a copy of the platform-specific roster.
func DefaultForPlatform(platform string) Registry {
	roster := append(Registry(nil), defaultRegistry...)
	for i := range roster {
		if HireRefusalFor(roster[i].Name, platform) != nil {
			roster[i].Hire = false
		}
	}
	return roster
}

// HireRefusalFor reports why a known seat is withheld from hire on a platform.
func HireRefusalFor(seat, platform string) *HireRefusal {
	if (seat == "copilot" || seat == "claude") && platform == "windows" {
		return &HireRefusal{Seat: seat, Platform: platform, Reason: HireRefusalNativeWindowsUnfenced}
	}
	return nil
}

// Names returns every seat in registry order.
func (r Registry) Names() []string {
	out := make([]string, 0, len(r))
	for _, seat := range r {
		out = append(out, seat.Name)
	}
	return out
}

// AskNames returns the seats available to peer ask in registry order.
func (r Registry) AskNames() []string {
	out := make([]string, 0, len(r))
	for _, seat := range r {
		if seat.Ask {
			out = append(out, seat.Name)
		}
	}
	return out
}

// HireNames returns the seats measured for peer hire in registry order.
func (r Registry) HireNames() []string {
	out := make([]string, 0, len(r))
	for _, seat := range r {
		if seat.Hire {
			out = append(out, seat.Name)
		}
	}
	return out
}

// LedgerPools returns distinct quota pools in first-seat order.
func (r Registry) LedgerPools() []string {
	out := make([]string, 0, len(r))
	seen := make(map[string]struct{}, len(r))
	for _, seat := range r {
		if seat.LedgerPool != "" {
			if _, duplicate := seen[seat.LedgerPool]; !duplicate {
				seen[seat.LedgerPool] = struct{}{}
				out = append(out, seat.LedgerPool)
			}
		}
	}
	return out
}
