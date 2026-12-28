// Package authloc records where each supported seat obtains its login state.
//
// It is deliberately a Go table: these locations are implementation facts that
// drivers consume, not operator-supplied configuration. A data-file format can
// wait until the certificate channel owns its schema and verification.
package authloc

import "github.com/peerrobots/peerrobots/internal/peer/version"

const (
	SeatCodex   = "codex"
	SeatGemini  = "gemini"
	SeatClaude  = "claude"
	SeatCopilot = "copilot"

	PlatformDarwin  = "darwin"
	PlatformLinux   = "linux"
	PlatformWindows = "windows"
)

// Evidence says whether the row has been measured on its named platform.
// Unmeasured is intentional information, never a claim that the same location
// works on a platform merely because it works somewhere else.
type Evidence string

const (
	SourceConfirmed Evidence = "source-confirmed"
	Inferred        Evidence = "inferred"
	Unmeasured      Evidence = "unmeasured"
	// CarriedForward names a row whose locations are the newest MEASURED ones
	// for this seat and platform, offered for a LATER provider version that
	// nobody has measured. It is never written in the table: FindForVersion
	// derives it, so a reader of the table sees only what was measured.
	//
	// It exists because the provider self-updates and its old builds stop
	// being downloadable, so a table that stops at the last measured version
	// stops the seat for every new user at the vendor's next release. A
	// carried-forward row names EXACTLY the measured locations and never a new
	// one; if the vendor moved the credential, the staging finds
	// nothing and the seat refuses to start, as it does with no row at all.
	// It says nothing about enforcement: the version-drift gate still reports
	// every limit as unenforced on an unmeasured version.
	CarriedForward Evidence = "carried-forward"
)

// Kind distinguishes a home-relative file from a system keychain item.
type Kind string

const (
	File     Kind = "file"
	Keychain Kind = "keychain"
)

// Role distinguishes material that proves a signed-in session from ancillary
// provider state. Sign-in checks must never promote state-file visibility to
// credential evidence; a Required state file can instead be a necessary marker
// alongside independently checked credential material.
type Role string

const (
	Credential Role = "credential"
	State      Role = "state"
)

// Staging records how Peer currently makes an auth location available to a
// launched seat. It describes the current driver, rather than prescribing a
// future credential-broker design.
type Staging string

const (
	Inherit    Staging = "inherit"
	Link       Staging = "link"
	LinkOrCopy Staging = "link-or-copy"
	Copy       Staging = "copy"
)

// Location names one auth input. Path is slash-separated and relative to the
// real home for File locations; it is a service/account identifier for
// Keychain locations.
type Location struct {
	Kind     Kind
	Path     string
	Staging  Staging
	Role     Role
	Required bool
}

// VersionRange bounds a provider version's known credential layout. Empty
// bounds apply to every version. The upper bound is exclusive.
type VersionRange struct {
	MinInclusive string
	MaxExclusive string
}

// Contains reports whether v falls in the range. A versioned row never
// matches an absent or unparseable version: selecting an auth layout by guess
// risks exposing the wrong session material to a provider process.
func (r VersionRange) Contains(v string) bool {
	if r.MinInclusive == "" && r.MaxExclusive == "" {
		return true
	}
	if v == "" {
		return false
	}
	if r.MinInclusive != "" {
		switch version.Compare(v, r.MinInclusive) {
		case version.Older, version.Uncomparable:
			return false
		}
	}
	if r.MaxExclusive != "" {
		switch version.Compare(v, r.MaxExclusive) {
		case version.Newer, version.Equal, version.Uncomparable:
			return false
		}
	}
	return true
}

// Row describes one supported seat/platform/version-layout combination.
type Row struct {
	Seat      string
	Platform  string
	Versions  VersionRange
	Evidence  Evidence
	Locations []Location
}

var rows = []Row{
	{Seat: SeatCodex, Platform: PlatformDarwin, Evidence: SourceConfirmed, Locations: []Location{{Kind: File, Path: ".codex/auth.json", Staging: Inherit, Role: Credential}}},
	{Seat: SeatCodex, Platform: PlatformLinux, Evidence: SourceConfirmed, Locations: []Location{{Kind: File, Path: ".codex/auth.json", Staging: Inherit, Role: Credential}}},
	{Seat: SeatCodex, Platform: PlatformWindows, Evidence: Unmeasured, Locations: []Location{{Kind: File, Path: ".codex/auth.json", Staging: Inherit, Role: Credential}}},

	{Seat: SeatGemini, Platform: PlatformDarwin, Versions: VersionRange{MaxExclusive: "1.5.32"}, Evidence: SourceConfirmed, Locations: []Location{
		{Kind: Keychain, Path: "gemini/antigravity-unified", Staging: Link, Role: Credential},
		{Kind: File, Path: ".gemini/antigravity-cli/antigravity-oauth-token", Staging: LinkOrCopy, Role: Credential},
		{Kind: File, Path: ".gemini/antigravity-unified-session", Staging: LinkOrCopy, Role: Credential},
		{Kind: File, Path: "Library/Application Support/Antigravity/credential-user-scope", Staging: LinkOrCopy, Role: Credential},
	}},
	{Seat: SeatGemini, Platform: PlatformDarwin, Versions: VersionRange{MinInclusive: "1.5.32", MaxExclusive: "1.5.33"}, Evidence: SourceConfirmed, Locations: []Location{
		{Kind: Keychain, Path: "gemini/antigravity-unified", Staging: Link, Role: Credential, Required: true},
		{Kind: File, Path: ".gemini/antigravity-unified-session", Staging: Link, Role: State, Required: true},
	}},
	{Seat: SeatGemini, Platform: PlatformDarwin, Versions: VersionRange{MinInclusive: "1.6.0", MaxExclusive: "1.6.1"}, Evidence: SourceConfirmed, Locations: []Location{
		{Kind: Keychain, Path: "gemini/antigravity-unified", Staging: Link, Role: Credential, Required: true},
		{Path: ".gemini/antigravity-unified-session", Kind: File, Staging: Link, Role: State, Required: true},
	}},
	{Seat: SeatGemini, Platform: PlatformDarwin, Versions: VersionRange{MinInclusive: "1.6.2", MaxExclusive: "1.6.5"}, Evidence: SourceConfirmed, Locations: []Location{
		{Kind: Keychain, Path: "gemini/antigravity-unified", Staging: Link, Role: Credential, Required: true},
		{Path: ".gemini/antigravity-unified-session", Kind: File, Staging: Link, Role: State, Required: true},
	}},
	{Seat: SeatGemini, Platform: PlatformLinux, Evidence: SourceConfirmed, Locations: []Location{{Kind: File, Path: ".gemini/antigravity-cli/antigravity-oauth-token", Staging: LinkOrCopy, Role: Credential}}},
	{Seat: SeatGemini, Platform: PlatformWindows, Evidence: SourceConfirmed, Locations: []Location{{Kind: Keychain, Path: "gemini/antigravity", Staging: Inherit, Role: Credential}}},

	{Seat: SeatClaude, Platform: PlatformDarwin, Evidence: SourceConfirmed, Locations: []Location{{Kind: Keychain, Path: "claude.ai login for USER", Staging: Inherit, Role: Credential}}},
	{Seat: SeatClaude, Platform: PlatformLinux, Evidence: SourceConfirmed, Locations: []Location{{Kind: File, Path: ".claude/.credentials.json", Staging: Inherit, Role: Credential}}},
	{Seat: SeatClaude, Platform: PlatformWindows, Evidence: Unmeasured, Locations: []Location{{Kind: File, Path: ".claude/.credentials.json", Staging: Inherit, Role: Credential}}},

	{Seat: SeatCopilot, Platform: PlatformDarwin, Evidence: SourceConfirmed, Locations: []Location{
		{Kind: File, Path: ".copilot/config.json", Staging: Copy, Role: Credential},
		{Kind: Keychain, Path: "copilot-cli", Staging: Link, Role: Credential},
	}},
	{Seat: SeatCopilot, Platform: PlatformLinux, Evidence: SourceConfirmed, Locations: []Location{{Kind: File, Path: ".copilot/config.json", Staging: Copy, Role: Credential}}},
	{Seat: SeatCopilot, Platform: PlatformWindows, Evidence: SourceConfirmed, Locations: []Location{
		{Kind: File, Path: ".copilot/config.json", Staging: Copy, Role: Credential},
		{Kind: Keychain, Path: "copilot-cli", Staging: Inherit, Role: Credential},
	}},
}

// Rows returns a deep copy so callers cannot rewrite the canonical table. The
// owner's 2026-12-18 zero-quota agy usage bisection established that the
// Gemini/darwin/1.5.32 empty-permitted marker and Keychain item are both
// required; the full live fence re-measure recorded in
// .agents/lane-reports/agy-1532-remeasure/ promoted its row to SourceConfirmed.
func Rows() []Row {
	out := make([]Row, len(rows))
	for i, row := range rows {
		out[i] = row
		out[i].Locations = append([]Location(nil), row.Locations...)
	}
	return out
}

// Find returns the unversioned row for seat and platform. Callers that launch
// a versioned provider must use FindForVersion instead.
func Find(seat, platform string) (Row, bool) {
	return FindForVersion(seat, platform, "")
}

// FindForVersion returns one independent row copy for seat, platform, and
// provider version. The canonical table must have at most one matching row.
func FindForVersion(seat, platform, providerVersion string) (Row, bool) {
	var match *Row
	for _, row := range rows {
		if row.Seat != seat || row.Platform != platform || !row.Versions.Contains(providerVersion) {
			continue
		}
		if match != nil {
			return Row{}, false
		}
		copy := row
		match = &copy
	}
	if match == nil {
		return carryForward(seat, platform, providerVersion)
	}
	match.Locations = append([]Location(nil), match.Locations...)
	return *match, true
}

// carryForward returns the newest measured row at or below providerVersion,
// labelled CarriedForward; an unbounded row means none exists to carry.
func carryForward(seat, platform, providerVersion string) (Row, bool) {
	if providerVersion == "" {
		return Row{}, false
	}
	var best *Row
	for _, row := range rows {
		if row.Seat != seat || row.Platform != platform || row.Evidence == Unmeasured {
			continue
		}
		if row.Versions.MinInclusive == "" || len(row.Locations) == 0 {
			continue
		}
		// A row above says the layout moved there; uncomparable is a guess.
		switch version.Compare(row.Versions.MinInclusive, providerVersion) {
		case version.Newer, version.Uncomparable:
			return Row{}, false
		}
		if best == nil || version.Compare(row.Versions.MinInclusive, best.Versions.MinInclusive) == version.Newer {
			candidate := row
			best = &candidate
		}
	}
	if best == nil {
		return Row{}, false
	}
	best.Evidence = CarriedForward
	best.Locations = append([]Location(nil), best.Locations...)
	return *best, true
}

// LinkedFiles returns the file locations the scoped-home driver must stage for
// a specific provider version. Keychain entries are handled by the platform
// keychain carrier, not by treating a Keychain item as a filesystem path.
func LinkedFiles(seat, platform, providerVersion string) []Location {
	row, ok := FindForVersion(seat, platform, providerVersion)
	if !ok {
		return nil
	}
	var locations []Location
	for _, location := range row.Locations {
		if location.Kind == File && (location.Staging == Link || location.Staging == LinkOrCopy) {
			locations = append(locations, location)
		}
	}
	return locations
}
