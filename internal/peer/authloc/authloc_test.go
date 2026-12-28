package authloc

import (
	"reflect"
	"testing"
)

func credential(kind Kind, path string, staging Staging) Location {
	return Location{Kind: kind, Path: path, Staging: staging, Role: Credential}
}

func state(kind Kind, path string, staging Staging) Location {
	return Location{Kind: kind, Path: path, Staging: staging, Role: State}
}

func requiredCredential(kind Kind, path string, staging Staging) Location {
	return Location{Kind: kind, Path: path, Staging: staging, Role: Credential, Required: true}
}

func requiredState(kind Kind, path string, staging Staging) Location {
	return Location{Kind: kind, Path: path, Staging: staging, Role: State, Required: true}
}

func TestRows_EachSeatPlatformCell(t *testing.T) {
	tests := []struct {
		name, seat, platform, version string
		versions                      VersionRange
		evidence                      Evidence
		locations                     []Location
	}{
		{"codex/darwin", SeatCodex, PlatformDarwin, "", VersionRange{}, SourceConfirmed, []Location{credential(File, ".codex/auth.json", Inherit)}},
		{"codex/linux", SeatCodex, PlatformLinux, "", VersionRange{}, SourceConfirmed, []Location{credential(File, ".codex/auth.json", Inherit)}},
		{"codex/windows", SeatCodex, PlatformWindows, "", VersionRange{}, Unmeasured, []Location{credential(File, ".codex/auth.json", Inherit)}},
		{"gemini/darwin/1.5.30", SeatGemini, PlatformDarwin, "1.5.30", VersionRange{MaxExclusive: "1.5.32"}, SourceConfirmed, []Location{credential(Keychain, "gemini/antigravity-unified", Link), credential(File, ".gemini/antigravity-cli/antigravity-oauth-token", LinkOrCopy), credential(File, ".gemini/antigravity-unified-session", LinkOrCopy), credential(File, "Library/Application Support/Antigravity/credential-user-scope", LinkOrCopy)}},
		{"gemini/darwin/1.5.32", SeatGemini, PlatformDarwin, "1.5.32", VersionRange{MinInclusive: "1.5.32", MaxExclusive: "1.5.33"}, SourceConfirmed, []Location{requiredCredential(Keychain, "gemini/antigravity-unified", Link), requiredState(File, ".gemini/antigravity-unified-session", Link)}},
		{"gemini/darwin/1.6.0", SeatGemini, PlatformDarwin, "1.6.0", VersionRange{MinInclusive: "1.6.0", MaxExclusive: "1.6.1"}, SourceConfirmed, []Location{requiredCredential(Keychain, "gemini/antigravity-unified", Link), requiredState(File, ".gemini/antigravity-unified-session", Link)}},
		{"gemini/darwin/1.6.2", SeatGemini, PlatformDarwin, "1.6.2", VersionRange{MinInclusive: "1.6.2", MaxExclusive: "1.6.5"}, SourceConfirmed, []Location{requiredCredential(Keychain, "gemini/antigravity-unified", Link), requiredState(File, ".gemini/antigravity-unified-session", Link)}},
		{"gemini/linux", SeatGemini, PlatformLinux, "", VersionRange{}, SourceConfirmed, []Location{credential(File, ".gemini/antigravity-cli/antigravity-oauth-token", LinkOrCopy)}},
		{"gemini/windows", SeatGemini, PlatformWindows, "", VersionRange{}, SourceConfirmed, []Location{credential(Keychain, "gemini/antigravity", Inherit)}},
		{"claude/darwin", SeatClaude, PlatformDarwin, "", VersionRange{}, SourceConfirmed, []Location{credential(Keychain, "claude.ai login for USER", Inherit)}},
		{"claude/linux", SeatClaude, PlatformLinux, "", VersionRange{}, SourceConfirmed, []Location{credential(File, ".claude/.credentials.json", Inherit)}},
		{"claude/windows", SeatClaude, PlatformWindows, "", VersionRange{}, Unmeasured, []Location{credential(File, ".claude/.credentials.json", Inherit)}},
		{"copilot/darwin", SeatCopilot, PlatformDarwin, "", VersionRange{}, SourceConfirmed, []Location{credential(File, ".copilot/config.json", Copy), credential(Keychain, "copilot-cli", Link)}},
		{"copilot/linux", SeatCopilot, PlatformLinux, "", VersionRange{}, SourceConfirmed, []Location{credential(File, ".copilot/config.json", Copy)}},
		{"copilot/windows", SeatCopilot, PlatformWindows, "", VersionRange{}, SourceConfirmed, []Location{credential(File, ".copilot/config.json", Copy), credential(Keychain, "copilot-cli", Inherit)}},
	}

	if got := len(Rows()); got != len(tests) {
		t.Fatalf("Rows count = %d, want %d", got, len(tests))
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			row, ok := FindForVersion(tc.seat, tc.platform, tc.version)
			if !ok {
				t.Fatal("missing row")
			}
			if row.Versions != tc.versions {
				t.Fatalf("Versions = %#v, want %#v", row.Versions, tc.versions)
			}
			if row.Evidence != tc.evidence {
				t.Fatalf("Evidence = %q, want %q", row.Evidence, tc.evidence)
			}
			if !reflect.DeepEqual(row.Locations, tc.locations) {
				t.Fatalf("Locations = %#v, want %#v", row.Locations, tc.locations)
			}
		})
	}
}

func TestGeminiDarwin1531SelectsLegacyLayout(t *testing.T) {
	row, ok := FindForVersion(SeatGemini, PlatformDarwin, "1.5.31")
	if !ok {
		t.Fatal("1.5.31 did not select the legacy Gemini layout")
	}
	want := []Location{
		credential(Keychain, "gemini/antigravity-unified", Link),
		credential(File, ".gemini/antigravity-cli/antigravity-oauth-token", LinkOrCopy),
		credential(File, ".gemini/antigravity-unified-session", LinkOrCopy),
		credential(File, "Library/Application Support/Antigravity/credential-user-scope", LinkOrCopy),
	}
	if row.Versions != (VersionRange{MaxExclusive: "1.5.32"}) || row.Evidence != SourceConfirmed || !reflect.DeepEqual(row.Locations, want) {
		t.Fatalf("1.5.31 row = %#v, want the source-confirmed legacy layout %#v", row, want)
	}
}

func TestGeminiDarwin160SelectsConfirmedLayout(t *testing.T) {
	row, ok := FindForVersion(SeatGemini, PlatformDarwin, "1.6.0")
	if !ok {
		t.Fatal("1.6.0 did not select a Gemini darwin layout")
	}
	want := []Location{
		requiredCredential(Keychain, "gemini/antigravity-unified", Link),
		requiredState(File, ".gemini/antigravity-unified-session", Link),
	}
	if row.Versions != (VersionRange{MinInclusive: "1.6.0", MaxExclusive: "1.6.1"}) || row.Evidence != SourceConfirmed || !reflect.DeepEqual(row.Locations, want) {
		t.Fatalf("1.6.0 row = %#v, want the source-confirmed layout %#v", row, want)
	}
}

func TestGeminiDarwinGapBetween1532And160IsUnmatched(t *testing.T) {
	for _, v := range []string{"1.5.33", "1.5.99", "1.5.999"} {
		if _, ok := FindForVersion(SeatGemini, PlatformDarwin, v); ok {
			t.Fatalf("%s matched a row; the 1.5.33-1.6.0 gap must stay unmeasured until a row covers it", v)
		}
	}
}

func TestLookupHelpers(t *testing.T) {
	if _, ok := Find("unknown", PlatformDarwin); ok {
		t.Fatal("Find returned a row for an unknown seat")
	}
	if _, ok := Find(SeatGemini, PlatformDarwin); ok {
		t.Fatal("Find selected a versioned Gemini layout without an agy version")
	}

	for _, tc := range []struct {
		seat, platform, version string
		want                    []Location
	}{
		{SeatGemini, PlatformDarwin, "1.5.30", []Location{credential(File, ".gemini/antigravity-cli/antigravity-oauth-token", LinkOrCopy), credential(File, ".gemini/antigravity-unified-session", LinkOrCopy), credential(File, "Library/Application Support/Antigravity/credential-user-scope", LinkOrCopy)}},
		{SeatGemini, PlatformDarwin, "1.5.31", []Location{credential(File, ".gemini/antigravity-cli/antigravity-oauth-token", LinkOrCopy), credential(File, ".gemini/antigravity-unified-session", LinkOrCopy), credential(File, "Library/Application Support/Antigravity/credential-user-scope", LinkOrCopy)}},
		{SeatGemini, PlatformDarwin, "1.5.32", []Location{requiredState(File, ".gemini/antigravity-unified-session", Link)}},
		{SeatGemini, PlatformDarwin, "1.5.33", nil},
		{SeatGemini, PlatformDarwin, "1.6.0", []Location{requiredState(File, ".gemini/antigravity-unified-session", Link)}},
		{SeatGemini, PlatformLinux, "", []Location{credential(File, ".gemini/antigravity-cli/antigravity-oauth-token", LinkOrCopy)}},
		{SeatGemini, PlatformWindows, "", nil},
		{SeatCopilot, PlatformDarwin, "", nil},
		{SeatCodex, PlatformDarwin, "", nil},
		{"unknown", PlatformDarwin, "", nil},
	} {
		t.Run(tc.seat+"/"+tc.platform+"/"+tc.version, func(t *testing.T) {
			if got := LinkedFiles(tc.seat, tc.platform, tc.version); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("LinkedFiles(%s, %s, %s) = %#v, want %#v", tc.seat, tc.platform, tc.version, got, tc.want)
			}
		})
	}
}

func TestRowsAndFindReturnIndependentLocations(t *testing.T) {
	rows := Rows()
	rows[3].Locations[1].Path = "mutated-from-Rows"
	row, ok := FindForVersion(SeatGemini, PlatformDarwin, "1.5.30")
	if !ok {
		t.Fatal("missing gemini/darwin row")
	}
	if row.Locations[1].Path != ".gemini/antigravity-cli/antigravity-oauth-token" {
		t.Fatalf("Rows mutation reached the canonical table: %#v", row.Locations)
	}

	row.Locations[1].Path = "mutated-from-Find"
	again, ok := FindForVersion(SeatGemini, PlatformDarwin, "1.5.30")
	if !ok {
		t.Fatal("gemini/darwin row disappeared")
	}
	if again.Locations[1].Path != ".gemini/antigravity-cli/antigravity-oauth-token" {
		t.Fatalf("Find mutation reached the canonical table: %#v", again.Locations)
	}
}
