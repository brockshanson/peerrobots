package gemini

import "fmt"

// DetectAgyForSetup reports the binary the driver would actually use. It
// shares the resolver, identity cache and bounded --version probe; setup
// must not report a different PATH binary when PEER_AGY_BIN is set. The
// note is path-free; path is separate structured installation data.
func DetectAgyForSetup(getenv func(string) string, lookPath func(string) (string, error)) (path, version, note string) {
	return detectAgyForSetupWithProbe(getenv, lookPath, probeBoundAgyVersion)
}

// DetectAgyForSetupWithProbe shares setup resolution and disclosure while allowing
// read-only callers to enforce their own stricter timeout/output/pipe bounds.
// The probe receives only the bound executable and --version, never model args.
func DetectAgyForSetupWithProbe(getenv func(string) string, lookPath func(string) (string, error), probe func(string, ...string) (string, error)) (path, version, note string) {
	evidence := DetectAgyForSetupEvidenceWithProbe(getenv, lookPath, probe)
	return evidence.Path, evidence.Version, evidence.Note
}

// AgySetupEvidence is the bounded, path-resolved evidence doctor and setup
// share for the agy executable. Source is intentionally a stable label rather
// than a filesystem path: PEER_AGY_BIN, setup-saved, or PATH.
type AgySetupEvidence struct {
	Path    string
	Version string
	Note    string
	Source  string
}

// DetectAgyForSetupEvidenceWithProbe reports both the binary and how the
// resolver found it. It preserves the existing resolver order: explicit env,
// setup-recorded executable, then PATH.
func DetectAgyForSetupEvidenceWithProbe(getenv func(string) string, lookPath func(string) (string, error), probe func(string, ...string) (string, error)) AgySetupEvidence {
	return DetectAgyForSetupEvidenceWithProbeForPlatform(getenv, lookPath, probe, "")
}

// DetectAgyForSetupEvidenceWithProbeForPlatform is the platform-explicit
// form used by callers which already report against an injected platform.
// Without it, doctor can compare an injected Darwin/Linux report to the
// native Windows pin simply because the test host differs from the report.
func DetectAgyForSetupEvidenceWithProbeForPlatform(getenv func(string) string, lookPath func(string) (string, error), probe func(string, ...string) (string, error), platform string) AgySetupEvidence {
	var evidence AgySetupEvidence
	path, version, note, source := detectAgyForSetupEvidenceWithProbeForPlatform(getenv, lookPath, platform, func(b agyBinary) string {
		if probe == nil {
			return ""
		}
		raw, err := probe(b.Path, "--version")
		if err != nil || b.checkUnchanged() != nil {
			return ""
		}
		return normalizeAgyVersion(raw)
	})
	evidence.Path, evidence.Version, evidence.Note, evidence.Source = path, version, note, source
	return evidence
}

func detectAgyForSetupWithProbe(getenv func(string) string, lookPath func(string) (string, error), probe func(agyBinary) string) (path, version, note string) {
	path, version, note, _ = detectAgyForSetupEvidenceWithProbeForPlatform(getenv, lookPath, "", probe)
	return
}

func detectAgyForSetupEvidenceWithProbe(getenv func(string) string, lookPath func(string) (string, error), probe func(agyBinary) string) (path, version, note, source string) {
	return detectAgyForSetupEvidenceWithProbeForPlatform(getenv, lookPath, "", probe)
}

func detectAgyForSetupEvidenceWithProbeForPlatform(getenv func(string) string, lookPath func(string) (string, error), platform string, probe func(agyBinary) string) (path, version, note, source string) {
	b, err := resolveAgyWith(getenv, lookPath)
	if err != nil {
		return "", "", fmt.Sprintf("%v; measured agy %s: gemini's limits count as not enforced. Set PEER_AGY_BIN to an executable measured copy; peer-setup does not provision agy.", err, agyPinFor(platform)), ""
	}
	if !b.resolved() {
		return "", "", fmt.Sprintf("agy not installed; measured agy %s: gemini's limits count as not enforced. Install agy or set PEER_AGY_BIN to an executable measured copy; peer-setup does not provision agy.", agyPinFor(platform)), ""
	}
	version = probe(b)
	d := CheckAgyVersionFor(version, platform)
	if d.Absent {
		note = fmt.Sprintf("agy installed version unavailable vs measured %s: gemini's limits count as not enforced. Set PEER_AGY_BIN to an executable measured copy; peer-setup does not provision agy.", d.Pin)
	} else if d.Drifted {
		note = d.DriftMessage() + "; gemini's limits count as not enforced. Set PEER_AGY_BIN to an executable measured copy; peer-setup does not provision agy."
	}
	return b.Path, version, note, b.sourceName()
}
