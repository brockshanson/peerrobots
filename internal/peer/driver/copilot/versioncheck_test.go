package copilot

import (
	"strings"
	"testing"
)

func TestCheckCopilotVersionParsesOnlyMeasuredVersionLine(t *testing.T) {
	for _, tt := range []struct {
		name      string
		raw       string
		installed string
		absent    bool
		drifted   bool
	}{
		{"measured native output", "GitHub Copilot CLI 1.0.121.\nRun 'copilot update' to check for updates.", copilotVersionMeasured, false, false},
		{"drifted", "GitHub Copilot CLI 1.0.122.\nRun 'copilot update' to check for updates.", "1.0.122", false, true},
		{"DetectCopilotVersion output", copilotVersionMeasured, copilotVersionMeasured, false, false},
		{"unavailable", "", "", true, false},
		{"does not trust second line", "not a version\nGitHub Copilot CLI 1.0.121.", "", true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got := CheckCopilotVersion(tt.raw)
			if got.Measured != copilotVersionMeasured || got.Installed != tt.installed || got.Absent != tt.absent || got.Drifted != tt.drifted {
				t.Fatalf("CheckCopilotVersion(%q) = %+v", tt.raw, got)
			}
		})
	}

	drift := CheckCopilotVersion("GitHub Copilot CLI 1.0.122.")
	if message := drift.DriftMessage(); !strings.Contains(message, drift.Installed) || !strings.Contains(message, drift.Measured) {
		t.Fatalf("DriftMessage() = %q; want installed and measured versions", message)
	}
}

func TestCopilotMeasurementIsPinned(t *testing.T) {
	version, date, platform := Measurement()
	if version != copilotVersionMeasured || date != "2026-12-06" || platform != "darwin/arm64" {
		t.Fatalf("Measurement() = %q, %q, %q", version, date, platform)
	}
}
