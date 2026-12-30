package copilot

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envallow"
	"github.com/peerrobots/peerrobots/internal/peer/winshim"
)

const (
	copilotVersionMeasured   = "1.0.121"
	copilotMeasurementDate   = "2026-12-06"
	detectCopilotVersionWait = 5 * time.Second
)

var copilotVersionLine = regexp.MustCompile(`^GitHub Copilot CLI ([0-9]+\.[0-9]+\.[0-9]+(?:[-+][A-Za-z0-9.-]+)?)\.?$`)

// Measurement is the CLI version, date and platform that the Copilot
// behavior evidence names.
func Measurement() (version, date, platform string) {
	return copilotVersionMeasured, copilotMeasurementDate, "darwin/arm64"
}

// DetectCopilotVersion performs the bounded read-only version probe used by
// release preflight. It deliberately does not consult gh or credential env.
func DetectCopilotVersion() string {
	return detectCopilotVersionWith(os.Getenv, exec.LookPath)
}

func detectCopilotVersionWith(getenv func(string) string, lookPath func(string) (string, error)) string {
	path, err := resolveCopilotForSetup(getenv, lookPath)
	if err != nil {
		return ""
	}
	raw, err := probeCopilotVersionAt(path)
	if err != nil {
		return ""
	}
	return normalizeCopilotVersion(raw)
}

func probeCopilotVersionAt(path string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), detectCopilotVersionWait)
	defer cancel()
	cmd := winshim.CommandContext(ctx, path, "--version")
	cmd.Env = envallow.VersionProbe(os.Environ())
	cmd.Dir = envallow.ProbeDir(cmd.Path)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func normalizeCopilotVersion(raw string) string {
	line, _, _ := strings.Cut(raw, "\n")
	line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
	m := copilotVersionLine.FindStringSubmatch(line)
	if len(m) != 2 {
		return ""
	}
	return m[1]
}

// CopilotVersionDrift is the pin comparison shared by doctor, setup and the
// release gate. Version mismatch is disclosed rather than silently treated as
// evidence for a version that was not measured.
type CopilotVersionDrift struct {
	Measured  string
	Installed string
	Absent    bool
	Drifted   bool
}

// CheckCopilotVersion classifies raw `copilot --version` output. Copilot
// prints an update notice on a second line, which is intentionally ignored.
func CheckCopilotVersion(raw string) CopilotVersionDrift {
	if v := strings.TrimSpace(raw); bareCopilotVersion.MatchString(v) {
		return checkCopilotVersion(v)
	}
	return checkCopilotVersion(normalizeCopilotVersion(raw))
}

var bareCopilotVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(?:[-+][A-Za-z0-9.-]+)?$`)

func checkCopilotVersion(installed string) CopilotVersionDrift {
	if installed == "" {
		return CopilotVersionDrift{Measured: copilotVersionMeasured, Absent: true}
	}
	return CopilotVersionDrift{
		Measured:  copilotVersionMeasured,
		Installed: installed,
		Drifted:   installed != copilotVersionMeasured,
	}
}

func UntestedVersionWarning(installed string) string {
	if installed == "" || installed == copilotVersionMeasured {
		return ""
	}
	return fmt.Sprintf("peer has not tested its limits on GitHub Copilot CLI %s, only on %s, so they may not hold: "+
		"the seat could change files outside its folder, use the network or reach local services", installed, copilotVersionMeasured)
}

// DriftMessage is safe operator-facing wording for every pin outcome.
func (d CopilotVersionDrift) DriftMessage() string {
	switch {
	case d.Absent:
		return fmt.Sprintf("copilot version could not be determined (copilot absent or --version failed); measured version is %s (%s)", d.Measured, copilotMeasurementDate)
	case d.Drifted:
		return fmt.Sprintf("copilot %s is not the measured version %s (%s)", d.Installed, d.Measured, copilotMeasurementDate)
	default:
		return fmt.Sprintf("copilot %s matches the measured version", d.Installed)
	}
}
