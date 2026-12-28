package copilot

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDetectCopilotForSetupHonorsOverrideAndBoundedProbe(t *testing.T) {
	override := filepath.Join(t.TempDir(), "copilot")
	if err := os.WriteFile(override, []byte("offline fake"), 0o755); err != nil {
		t.Fatal(err)
	}
	lookups, probes := 0, 0
	path, version, note := DetectCopilotForSetupWithProbe(func(key string) string {
		if key == "PEER_COPILOT_BIN" {
			return override
		}
		return ""
	}, func(string) (string, error) {
		lookups++
		return "/path/copilot", nil
	}, func(path string, args ...string) (string, error) {
		probes++
		if path != override || len(args) != 1 || args[0] != "--version" {
			t.Fatalf("probe = %q %q", path, args)
		}
		return "GitHub Copilot CLI 1.0.121.\nRun 'copilot update' to check for updates.", nil
	})
	if path != override || version != copilotVersionMeasured || note != "" || lookups != 0 || probes != 1 {
		t.Fatalf("detection = %q, %q, %q; lookups=%d probes=%d", path, version, note, lookups, probes)
	}
}

func TestDetectCopilotForSetupReportsAbsentAndDriftWithoutProvisioning(t *testing.T) {
	for _, tt := range []struct {
		name   string
		getenv func(string) string
		lookup func(string) (string, error)
		probe  func(string, ...string) (string, error)
		want   []string
	}{
		{
			name:   "absent",
			getenv: func(string) string { return "" },
			lookup: func(string) (string, error) { return "", errors.New("not found") },
			want:   []string{"not installed", "npm i -g @github/copilot@" + copilotVersionMeasured},
		},
		{
			name:   "drift",
			getenv: func(string) string { return "" },
			lookup: func(string) (string, error) { return "/path/copilot", nil },
			probe:  func(string, ...string) (string, error) { return "GitHub Copilot CLI 9.9.9.", nil },
			want:   []string{"9.9.9", copilotVersionMeasured, "is not the measured version"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path, version, note := DetectCopilotForSetupWithProbe(tt.getenv, tt.lookup, tt.probe)
			if tt.name == "absent" && (path != "" || version != "") {
				t.Fatalf("absent detection = %q, %q, %q", path, version, note)
			}
			for _, want := range tt.want {
				if !strings.Contains(note, want) {
					t.Errorf("note %q does not contain %q", note, want)
				}
			}
		})
	}
}

func TestDetectCopilotForSetupRejectsInvalidOverrideWithoutPATHFallback(t *testing.T) {
	lookups := 0
	path, version, note := DetectCopilotForSetupWithProbe(func(key string) string {
		if key == "PEER_COPILOT_BIN" {
			return "relative-copilot"
		}
		return ""
	}, func(string) (string, error) {
		lookups++
		return "/path/copilot", nil
	}, func(string, ...string) (string, error) {
		t.Fatal("invalid override must not reach the version probe")
		return "", nil
	})
	if path != "" || version != "" || lookups != 0 || !strings.Contains(note, "not installed") {
		t.Fatalf("invalid override = %q, %q, %q; lookups=%d", path, version, note, lookups)
	}
}
