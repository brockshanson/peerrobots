package gemini

import (
	"fmt"
	"runtime"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/version"
)

// AgyVersionDrift is the pure, exported comparison needed outside this
// package: the release preflight and the floor's fast agy-pin-drift check
// both need "does the installed agy match agyVersionMeasured" without
// spawning agy themselves or importing test-only helpers
// (fence_probe_test.go's requireVersionMatchesPin is a *testing.T helper,
// not callable from a `main` or a shell step). This is the
// production-facing twin of that test-suite guard, and is mutation-tested
// in versioncheck_test.go rather than only exercised through a live probe.
type AgyVersionDrift struct {
	// Pin is the selected platform's measurement pin.
	Pin string
	// Installed is the normalized version string the caller supplied, or ""
	// if the caller could not determine one (agy absent from PATH, or
	// `agy --version` failed to run).
	Installed string
	// Absent is true when Installed is empty — a distinct case from Drifted:
	// the caller could not measure at all, which is not evidence of
	// agreement OR disagreement.
	Absent bool
	// Drifted is true exactly when Installed is non-empty and differs from
	// Pin. Never true when Absent is true.
	Drifted bool
	// Newer is true when Installed and Pin are valid semantic versions and
	// Installed is newer. It distinguishes an update from an old or malformed
	// build without treating the newer build as a failed installation.
	Newer bool
}

// CheckAgyVersion classifies a raw `agy --version` output (or "" if the
// caller could not obtain one) against this host's pin. Use
// CheckAgyVersionFor when the caller has a platform in scope. installedRaw is
// normalized with the same normalizeAgyVersion this package's own version gate
// uses, so a caller does not need to duplicate that parsing to get a
// consistent answer.
func CheckAgyVersion(installedRaw string) AgyVersionDrift {
	return CheckAgyVersionFor(installedRaw, runtime.GOOS)
}

func CheckAgyVersionFor(installedRaw, platform string) AgyVersionDrift {
	installed := normalizeAgyVersion(installedRaw)
	pin := normalizeAgyVersion(agyPinFor(platform))
	if installed == "" {
		return AgyVersionDrift{Pin: pin, Absent: true}
	}
	relation := version.Compare(installed, pin)
	return AgyVersionDrift{
		Pin:       pin,
		Installed: installed,
		Drifted:   relation != version.Equal,
		Newer:     relation == version.Newer,
	}
}

// UntestedVersionWarning is the notice for a run on an agy version peer has
// not tested, or "" when the version is tested, missing or unreadable.
func UntestedVersionWarning(installedRaw, platform string) string {
	d := CheckAgyVersionFor(installedRaw, platform)
	if order, ok := compareAgyVersions(d.Installed, d.Pin); !ok || order == 0 {
		return ""
	}
	return fmt.Sprintf("peer has not tested its limits on Gemini CLI (agy) %s, only on %s, so they may not hold: "+
		"the seat could change files outside its folder, use the network or reach local services", d.Installed, d.Pin)
}

func compareAgyVersions(leftRaw, rightRaw string) (int, bool) {
	switch relation := version.Compare(normalizeAgyVersion(leftRaw), normalizeAgyVersion(rightRaw)); relation {
	case version.Older:
		return -1, true
	case version.Equal:
		return 0, true
	case version.Newer:
		return 1, true
	default:
		return 0, false
	}
}

// FenceCheck is the spawn-time fence verification, carried outside this
// package. Driver.RehearseFence produces it with the same rehearsal Fence()
// runs before ask obtains a grant; a test can supply one directly.
type FenceCheck struct {
	Verified     bool
	Reason       string
	FrozenSHA256 string
}

func Measurement() (version, date, platform string) {
	return MeasurementFor(runtime.GOOS)
}

const (
	agyVersionMeasuredLinux = "1.6.4"
	agyMeasurementDateLinux = "2026-12-24"
)

// MeasurementFor returns the measured agy version, measurement date, and
// platform label for platform (defaulting to runtime.GOOS when empty).
func MeasurementFor(platform string) (version, date, measuredPlatform string) {
	if platform == "" {
		platform = runtime.GOOS
	}
	switch platform {
	case "windows":
		return agyVersionMeasuredWindows, agyMeasurementDateWindows, "windows/amd64"
	case "linux":
		return agyVersionMeasuredLinux, agyMeasurementDateLinux, "linux/amd64"
	default:
		return agyVersionMeasured, agyMeasurementDate, shippedPlatform + "/arm64"
	}
}

var enforcedPlatforms = []string{shippedPlatform, "linux", "windows"}

// EnforcedPlatforms returns the GOOS values on which gemini has at least
// one enforced fence slat at its pinned agy version, in display order.
func EnforcedPlatforms() []string {
	out := make([]string, len(enforcedPlatforms))
	copy(out, enforcedPlatforms)
	return out
}

// MeasuredPlatform is the one GOOS gemini's fence cells were measured on.
const MeasuredPlatform = shippedPlatform

// CeilingGate names the first gate that collapsed gemini's ceiling to honor.
type CeilingGate string

const (
	GateNone     CeilingGate = ""
	GateSpawn    CeilingGate = "spawn"
	GatePlatform CeilingGate = "platform"
	// GateVersion: the installed agy is missing or not the measured version.
	GateVersion CeilingGate = "version"
)

// CeilingHonor is what ask would claim for gemini on this host, reduced to
// what doctor reports: which gate collapsed the ceiling, the honor reason
// the fence derivation assigns, and for GateSpawn the failed check in words
// fit for a user ("" when the driver's own reason is not).
type CeilingHonor struct {
	Gate   CeilingGate
	Reason fence.HonorReason
	Detail string
}

// DeriveCeiling is the workspace-write ceiling DeriveCeilingHonor reduces.
func DeriveCeiling(installedRaw, platform string, check FenceCheck) fence.Ceiling {
	if platform == "" {
		platform = runtime.GOOS
	}
	return deriveGeminiCeiling(installedRaw, fenceVerdict{Verified: check.Verified, Reason: check.Reason}, true, platform)
}

// DeriveCeilingHonor runs deriveGeminiCeiling, the function Driver.boundCeiling
// calls before ask obtains a grant, with all three of its gates live: the
// spawn-time check, the platform and the agy version. The posture is
// workspace-write because every shipped caller, ask included, constructs
// the driver that way (askseat.ResolveLauncher).
func DeriveCeilingHonor(installedRaw, platform string, check FenceCheck) CeilingHonor {
	if platform == "" {
		platform = runtime.GOOS
	}
	verdict := fenceVerdict{Verified: check.Verified, Reason: check.Reason}
	ceiling := deriveGeminiCeiling(installedRaw, verdict, true, platform)
	var reason fence.HonorReason
	for _, slat := range fence.AllSlats {
		if ceiling[slat].HonorReason == fence.ReasonUnmeasured {
			reason = ceiling[slat].HonorReason
			break
		}
	}
	h := CeilingHonor{Gate: collapseGate(installedRaw, verdict, platform), Reason: reason}
	if h.Gate == GateSpawn {
		h.Detail = clean(check.Reason)
	}
	return h
}

// DriftMessage renders the single-line, named message every drift-facing
// surface (release preflight, floor, this package's own test guard) should
// converge on wording for — pin and installed always both present in one
// place; refusal/red messages should print pin, installed, and the
// override flag where applicable.
func (d AgyVersionDrift) DriftMessage() string {
	if d.Absent {
		return fmt.Sprintf(
			"agy version could not be determined (agy absent from PATH or --version failed); "+
				"agyVersionMeasured (ceiling.go) is pinned to %q and cannot be confirmed to match", d.Pin)
	}
	if !d.Drifted {
		return fmt.Sprintf("agy %s matches agyVersionMeasured (ceiling.go) pin %s", d.Installed, d.Pin)
	}
	return version.DriftMessage("agy "+d.Installed, "agy "+d.Pin,
		"fence limits count as not enforced until this version is measured")
}
