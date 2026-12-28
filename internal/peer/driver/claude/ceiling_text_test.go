package claude

import (
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestClaudeCeilingUserText(t *testing.T) {
	for _, platform := range []string{"darwin", "linux", "windows", "plan9"} {
		t.Run(platform, func(t *testing.T) {
			granted, err := New(Config{Platform: platform}).Fence(fence.MinimalRequest())
			if err != nil {
				t.Fatalf("Fence: %v", err)
			}
			for _, slat := range fence.AllSlats {
				for _, e := range fence.CheckProfileText(slat, granted[slat]) {
					t.Error(e)
				}
			}
		})
	}
	failed := secretsProfileFor(secretsVerdict{Reason: "synthetic leak of FOO"})
	if failed.Enforcement != fence.Honor {
		t.Fatalf("failed rehearsal secrets enforcement = %q, want honor", failed.Enforcement)
	}
	for _, e := range fence.CheckProfileText(fence.SlatSecrets, failed) {
		t.Error(e)
	}
}

func TestClaudeSecretsFailedHowDoesNotEchoUnsafeRehearsalReason(t *testing.T) {
	const unsafeReason = "raw secrets-rehearsal reason\nwith a second line"
	got := claudeSecretsFailedHow(unsafeReason)
	if strings.Contains(got, unsafeReason) {
		t.Fatalf("failed-secrets How echoed unsafe rehearsal reason: %q", got)
	}
	if err := fence.CheckUserText(got, 0); err != nil {
		t.Fatalf("failed-secrets How is not safe user text: %v\n%q", err, got)
	}
}

func TestClaudeNetSummaryTracksThePlatformGate(t *testing.T) {
	on, _ := New(Config{Platform: "darwin"}).Fence(fence.MinimalRequest())
	off, _ := New(Config{Platform: "plan9"}).Fence(fence.MinimalRequest())
	if on[fence.SlatNet].Summary == off[fence.SlatNet].Summary {
		t.Errorf("net summary identical on a measured and an unmeasured platform: %q", on[fence.SlatNet].Summary)
	}
	for _, sub := range off[fence.SlatNet].SubClaims {
		if sub.Name == fence.SubNetLocal && sub.Summary == claudeNetLocalSummary("darwin") {
			t.Errorf("unmeasured net-local carries the measured platform's summary: %q", sub.Summary)
		}
	}
}

func TestClaudeFSUserTextDisclosesProviderTransmission(t *testing.T) {
	const clause = "its file tools open only the ask's folder, and every byte read is transmitted to the provider."
	fs, err := New(Config{Platform: "darwin"}).Fence(fence.MinimalRequest())
	if err != nil {
		t.Fatalf("Fence: %v", err)
	}
	if got := fs[fence.SlatFS]; strings.Contains(strings.ToLower(got.Summary), "read scope") || !strings.Contains(strings.ToLower(got.How), clause) {
		t.Errorf("fs summary must describe writes only, and How must disclose transmission: summary=%q how=%q", got.Summary, got.How)
	}
}

func TestClaudeHowUsesThePlatformMeasurement(t *testing.T) {
	profile, err := New(Config{Platform: "windows", VersionProbe: func() string { return claudeVersionMeasuredWindows }}).Fence(fence.MinimalRequest())
	if err != nil {
		t.Fatal(err)
	}
	for _, slat := range []fence.Slat{fence.SlatFS, fence.SlatLedger, fence.SlatServices, fence.SlatSecrets} {
		if got := profile[slat].How; !strings.Contains(got, "claude CLI "+claudeVersionMeasuredWindows) ||
			!strings.Contains(got, "Windows ("+claudeMeasurementDateWindows+" UTC)") {
			t.Errorf("%s How uses the wrong measurement: %q", slat, got)
		}
	}
	for _, sub := range profile[fence.SlatNet].SubClaims {
		if sub.Name == fence.SubNetMediated && (!strings.Contains(sub.How, "claude CLI "+claudeVersionMeasuredWindows) ||
			!strings.Contains(sub.How, "Windows ("+claudeMeasurementDateWindows+" UTC)")) {
			t.Errorf("net-mediated How uses the wrong measurement: %q", sub.How)
		}
	}
}

func TestClaudeHowOnLinuxNamesBothMeasurements(t *testing.T) {
	got := claudeMeasuredFor("linux")
	for _, want := range []string{"macOS arm64 (" + claudeMeasurementDate + ")", "Linux amd64 (" + claudeMeasurementDateLinux + ")"} {
		if !strings.Contains(got, want) {
			t.Errorf("Linux measurement %q omits %q", got, want)
		}
	}
	if mac := claudeMeasuredFor("darwin"); strings.Contains(mac, "Linux") {
		t.Errorf("macOS measurement names Linux: %q", mac)
	}
}
