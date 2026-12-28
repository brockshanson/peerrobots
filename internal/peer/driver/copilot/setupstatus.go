package copilot

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
)

// CopilotInstallFix is deliberately pinned: installing a newer binary would
// otherwise look like a remedy while weakening the measured-version claim.
const CopilotInstallFix = "npm i -g @github/copilot@" + copilotVersionMeasured

// LocateCopilotForSetup resolves only the configured executable. It never
// runs a host CLI, so peer-setup detect can remain a lookup-only operation.
func LocateCopilotForSetup(getenv func(string) string, lookPath func(string) (string, error)) (path, note string) {
	path, err := resolveCopilotForSetup(getenv, lookPath)
	if err != nil {
		return "", fmt.Sprintf("copilot not installed; %s or brew install copilot-cli", CopilotInstallFix)
	}
	return path, ""
}

// DetectCopilotForSetup shares the bounded read-only version probe with the
// driver. Callers that only need presence should use LocateCopilotForSetup.
func DetectCopilotForSetup(getenv func(string) string, lookPath func(string) (string, error)) (path, version, note string) {
	return DetectCopilotForSetupWithProbe(getenv, lookPath, probeCopilotVersion)
}

// DetectCopilotForSetupWithProbe permits setup and doctor tests to supply an
// offline probe. The probe receives only the resolved executable and
// --version, never model, login, or credential arguments.
func DetectCopilotForSetupWithProbe(getenv func(string) string, lookPath func(string) (string, error), probe func(string, ...string) (string, error)) (path, version, note string) {
	path, err := resolveCopilotForSetup(getenv, lookPath)
	if err != nil {
		return "", "", fmt.Sprintf("copilot not installed; %s or brew install copilot-cli", CopilotInstallFix)
	}
	if probe != nil {
		if raw, err := probe(path, "--version"); err == nil {
			version = normalizeCopilotVersion(raw)
		}
	}
	drift := checkCopilotVersion(version)
	switch {
	case drift.Absent:
		note = fmt.Sprintf("copilot installed version unavailable vs measured %s; pin disclosure is advisory", drift.Measured)
	case drift.Drifted:
		note = drift.DriftMessage()
	}
	return path, version, note
}

func resolveCopilotForSetup(getenv func(string) string, lookPath func(string) (string, error)) (string, error) {
	if getenv != nil {
		if path := getenv("PEER_COPILOT_BIN"); path != "" {
			if !filepath.IsAbs(path) {
				return "", fmt.Errorf("PEER_COPILOT_BIN must name an absolute executable")
			}
			info, err := os.Stat(path)
			if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode()&0o111 == 0) {
				return "", fmt.Errorf("PEER_COPILOT_BIN must name an executable file")
			}
			return path, nil
		}
		if path := seatpaths.Stored("copilot", getenv); path != "" {
			return path, nil
		}
	}
	if lookPath == nil {
		return "", fmt.Errorf("copilot lookup unavailable")
	}
	return lookPath("copilot")
}

func probeCopilotVersion(path string, args ...string) (string, error) {
	if len(args) != 1 || args[0] != "--version" {
		return "", fmt.Errorf("copilot version probe accepts only --version")
	}
	return probeCopilotVersionAt(path)
}
