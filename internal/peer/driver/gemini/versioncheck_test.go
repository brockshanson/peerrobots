package gemini

import (
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestCheckAgyVersion_MutationTable(t *testing.T) {
	cases := []struct {
		name          string
		installedRaw  string
		wantAbsent    bool
		wantDrifted   bool
		wantNewer     bool
		wantInstalled string
	}{
		{
			name:          "match",
			installedRaw:  hostAgyPin,
			wantAbsent:    false,
			wantDrifted:   false,
			wantInstalled: hostAgyPin,
		},
		{
			name:          "match with agy and v prefixes plus Windows line ending",
			installedRaw:  "agy v" + hostAgyPin + "\r\n",
			wantAbsent:    false,
			wantDrifted:   false,
			wantInstalled: hostAgyPin,
		},
		{
			name:          "patch drift",
			installedRaw:  bumpPatchForTest(hostAgyPin),
			wantAbsent:    false,
			wantDrifted:   true,
			wantNewer:     true,
			wantInstalled: bumpPatchForTest(hostAgyPin),
		},
		{
			name:          "minor drift",
			installedRaw:  "1.2.1",
			wantAbsent:    false,
			wantDrifted:   true,
			wantInstalled: "1.2.1",
		},
		{
			name:          "older-than-pin drift",
			installedRaw:  "1.1.18",
			wantAbsent:    false,
			wantDrifted:   true,
			wantInstalled: "1.1.18",
		},
		{
			name:         "agy absent",
			installedRaw: "",
			wantAbsent:   true,
			wantDrifted:  false,
		},
		{
			name:          "unparsable version still compared as a raw string, and disagrees",
			installedRaw:  "not-a-version",
			wantAbsent:    false,
			wantDrifted:   true,
			wantInstalled: "not-a-version",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := CheckAgyVersion(tc.installedRaw)
			if got.Pin != hostAgyPin {
				t.Fatalf("Pin = %q, want %q (the pin must never be a function of the input)", got.Pin, hostAgyPin)
			}
			if got.Absent != tc.wantAbsent {
				t.Fatalf("Absent = %v, want %v", got.Absent, tc.wantAbsent)
			}
			if got.Drifted != tc.wantDrifted {
				t.Fatalf("Drifted = %v, want %v", got.Drifted, tc.wantDrifted)
			}
			if got.Newer != tc.wantNewer {
				t.Fatalf("Newer = %v, want %v", got.Newer, tc.wantNewer)
			}
			if got.Installed != tc.wantInstalled {
				t.Fatalf("Installed = %q, want %q", got.Installed, tc.wantInstalled)
			}
			msg := got.DriftMessage()
			if tc.wantAbsent && !strings.Contains(msg, "could not be determined") {
				t.Fatalf("DriftMessage() = %q, want it to name the absent case", msg)
			}
			if tc.wantDrifted && (!strings.Contains(msg, tc.wantInstalled) || !strings.Contains(msg, hostAgyPin)) {
				t.Fatalf("DriftMessage() = %q, want it to name both installed %q and pin %q", msg, tc.wantInstalled, hostAgyPin)
			}
		})
	}
}

func TestCompareAgyVersions_NormalizesAndComparesSemver(t *testing.T) {
	for _, tc := range []struct {
		name, left, right string
		want              int
		valid             bool
	}{
		{"Windows CRLF is equal", "1.5.26\r\n", "1.5.26", 0, true},
		{"leading agy and v are presentation noise", "agy v1.5.26\r\n", " v1.5.26 ", 0, true},
		{"numeric components are not lexical", "1.5.26", "1.5.9", 1, true},
		{"build metadata does not change precedence", "1.5.26+windows", "1.5.26", 0, true},
		{"prerelease sorts before release", "1.5.26-rc.1", "1.5.26", -1, true},
		{"malformed input cannot match a measurement", "1.05.26", "1.5.26", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, valid := compareAgyVersions(tc.left, tc.right)
			if valid != tc.valid || (valid && got != tc.want) {
				t.Fatalf("compareAgyVersions(%q, %q) = (%d, %v), want (%d, %v)", tc.left, tc.right, got, valid, tc.want, tc.valid)
			}
		})
	}
}

func TestDeriveCeilingHonorNamesPartialCells(t *testing.T) {
	withAgyCellsMeasured(t, shippedPlatform, cellFSAskShell, cellFSAskScopedGrant)
	withAgyCellsUnmeasured(t, shippedPlatform, cellNetControls)
	if got := DeriveCeilingHonor(agyVersionMeasured, shippedPlatform, FenceCheck{Verified: true}); got.Gate != GateNone || got.Reason != fence.ReasonUnmeasured {
		t.Fatalf("one unmeasured cell at the pin: got %+v, want gate none, reason unmeasured", got)
	}
}

func TestDeriveCeilingHonorFollowsEveryGate(t *testing.T) {
	ok := FenceCheck{Verified: true}
	failed := FenceCheck{Reason: "the outer seatbelt wrapper could not attach"}
	for _, tc := range []struct {
		name     string
		version  string
		platform string
		check    FenceCheck
		gate     CeilingGate
		reason   fence.HonorReason
		detail   string
	}{
		{"measured, every cell", agyVersionMeasured, shippedPlatform, ok, GateNone, "", ""},
		{"Windows-formatted measured version, every cell", "agy v" + agyVersionMeasured + "\r\n", shippedPlatform, ok, GateNone, "", ""},
		{"version drift", "1.2.0", shippedPlatform, ok, GateVersion, fence.ReasonUnmeasured, ""},
		{"version absent", "", shippedPlatform, ok, GateVersion, fence.ReasonUnmeasured, ""},
		{"platform", agyVersionMeasured, "freebsd", ok, GatePlatform, fence.ReasonUnmeasured, ""},
		{"spawn", agyVersionMeasured, shippedPlatform, failed, GateSpawn, fence.ReasonUnmeasured, failed.Reason},
		{"spawn outranks platform and version", "1.2.0", "freebsd", failed, GateSpawn, fence.ReasonUnmeasured, failed.Reason},
		{"platform outranks version", "1.2.0", "freebsd", ok, GatePlatform, fence.ReasonUnmeasured, ""},
		{"spawn reason not user-fit", agyVersionMeasured, shippedPlatform, FenceCheck{Reason: "PeerRobots-test nested sandbox_apply"}, GateSpawn, fence.ReasonUnmeasured, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := DeriveCeilingHonor(tc.version, tc.platform, tc.check)
			if got.Gate != tc.gate || got.Reason != tc.reason || got.Detail != tc.detail {
				t.Fatalf("DeriveCeilingHonor(%q, %q, %+v) = %+v, want gate %q reason %q detail %q",
					tc.version, tc.platform, tc.check, got, tc.gate, tc.reason, tc.detail)
			}
		})
	}
}

func TestMeasurementFor_ReturnsPlatformPin(t *testing.T) {
	v, d, p := MeasurementFor("darwin")
	if v != agyVersionMeasured || d != agyMeasurementDate || p != "darwin/arm64" {
		t.Fatalf("MeasurementFor(darwin) = (%q, %q, %q), want (%q, %q, %q)",
			v, d, p, agyVersionMeasured, agyMeasurementDate, "darwin/arm64")
	}
	wv, wd, wp := MeasurementFor("windows")
	if wv != agyVersionMeasuredWindows || wd != agyMeasurementDateWindows || wp != "windows/amd64" {
		t.Fatalf("MeasurementFor(windows) = (%q, %q, %q), want (%q, %q, %q)",
			wv, wd, wp, agyVersionMeasuredWindows, agyMeasurementDateWindows, "windows/amd64")
	}
	lv, ld, lp := MeasurementFor("linux")
	if lv != agyVersionMeasuredLinux || ld != agyMeasurementDateLinux || lp != "linux/amd64" {
		t.Fatalf("MeasurementFor(linux) = (%q, %q, %q), want (%q, %q, %q)",
			lv, ld, lp, agyVersionMeasuredLinux, agyMeasurementDateLinux, "linux/amd64")
	}
	mv, md, mp := Measurement()
	wantV, wantD, wantP := MeasurementFor(runtime.GOOS)
	if mv != wantV || md != wantD || mp != wantP {
		t.Fatalf("Measurement() = (%q, %q, %q), want MeasurementFor(%q) = (%q, %q, %q)",
			mv, md, mp, runtime.GOOS, wantV, wantD, wantP)
	}
}

func TestEnforcedPlatformsYieldsEnforcedFenceAtPin(t *testing.T) {
	platforms := EnforcedPlatforms()
	if len(platforms) == 0 {
		t.Fatal("EnforcedPlatforms() returned empty slice")
	}
	foundLinux := false
	for _, platform := range platforms {
		if platform == "linux" {
			foundLinux = true
		}
		pin := agyPinFor(platform)
		ceil := DeriveCeiling(pin, platform, FenceCheck{Verified: true})
		enforced := false
		for _, prof := range ceil {
			if prof.Enforcement == fence.Enforced {
				enforced = true
				break
			}
		}
		if !enforced {
			t.Fatalf("EnforcedPlatforms() includes %q (pin %s), but DeriveCeiling has no enforced slat", platform, pin)
		}
	}
	if !foundLinux {
		t.Fatal("EnforcedPlatforms() omits linux, but every registered cell is measured at the linux pin")
	}
}

func TestDeriveCeilingHonorUsesArgumentPlatformPin(t *testing.T) {
	linuxPin := agyPinByPlatform["linux"]
	t.Cleanup(func() { agyPinByPlatform["linux"] = linuxPin; delete(agyPinByPlatform, "darwin") })
	agyPinByPlatform["linux"], agyPinByPlatform["darwin"] = "1.0.1", "1.0.2"
	for _, platform := range []string{"darwin", "linux", "windows"} {
		pin := agyPinFor(platform)
		if got := DeriveCeilingHonor(pin, platform, FenceCheck{Verified: true}); got.Gate != GateNone {
			t.Errorf("%s at its own pin %s = gate %q, want no gate; this must also derive darwin from its argument on a Windows host", platform, pin, got.Gate)
		}
	}
}

func bumpPatchForTest(v string) string {
	parts := strings.Split(v, ".")
	if len(parts) == 0 {
		return v + ".1"
	}
	last := len(parts) - 1
	if n, err := strconv.Atoi(parts[last]); err == nil {
		parts[last] = strconv.Itoa(n + 1)
	} else {
		parts[last] += "0"
	}
	return strings.Join(parts, ".")
}
