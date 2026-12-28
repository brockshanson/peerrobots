package version

import "testing"

func TestCompareSemanticVersions(t *testing.T) {
	for _, tc := range []struct {
		name                string
		installed, measured string
		want                Relation
	}{
		{"older numeric patch", "1.5.9", "1.5.26", Older},
		{"newer numeric patch", "1.5.26", "1.5.9", Newer},
		{"prerelease before release", "1.5.26-rc.1", "1.5.26", Older},
		{"metadata does not affect precedence", "1.5.26+darwin", "1.5.26", Equal},
		{"leading zero is invalid", "1.05.26", "1.5.26", Uncomparable},
		{"unparseable installed", "not-a-version", "1.5.26", Uncomparable},
		{"unparseable measured", "1.5.26", "measured", Uncomparable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := Compare(tc.installed, tc.measured); got != tc.want {
				t.Fatalf("Compare(%q, %q) = %v, want %v", tc.installed, tc.measured, got, tc.want)
			}
		})
	}
}

func TestDriftMessageUsesDirectionOnlyWhenComparable(t *testing.T) {
	for _, tc := range []struct {
		name, installed, measured, consequence, want string
	}{
		{"older", "codex-cli 0.154.0", "codex-cli 0.174.0", "fence claims stand unchanged", "installed codex-cli 0.154.0 is older than measured codex-cli 0.174.0; fence claims stand unchanged"},
		{"newer", "agy 1.5.27", "agy 1.5.26", "fence limits count as not enforced", "installed agy 1.5.27 is newer than measured agy 1.5.26; fence limits count as not enforced"},
		{"unparseable", "claude CLI not-a-version", "claude CLI 2.1.352", "fence claims stand unchanged", "installed claude CLI not-a-version differs from measured claude CLI 2.1.352; fence claims stand unchanged"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := DriftMessage(tc.installed, tc.measured, tc.consequence); got != tc.want {
				t.Fatalf("DriftMessage() = %q, want %q", got, tc.want)
			}
		})
	}
}
