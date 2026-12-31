package codex

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envallow"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
	"github.com/peerrobots/peerrobots/internal/peer/version"
	"github.com/peerrobots/peerrobots/internal/peer/winshim"
)

const (
	codexVersionMeasured   = "0.175.0"
	codexMeasurementDate   = "2026-12-09"
	detectCodexVersionWait = 5 * time.Second
)

// CodexVersionMeasured exports the measured version for the release
// preflight.
func CodexVersionMeasured() string        { return codexVersionMeasured }
func CodexVersionMeasuredWindows() string { return codexVersionMeasuredWindows }

// Measurement is the CLI version, date and platform this seat's fence
// claims were last re-checked on.
func Measurement() (version, date, platform string) {
	return codexVersionMeasured, codexMeasurementDate, "darwin/arm64"
}

// MeasurementFor is Measurement on platform.
func MeasurementFor(platform string) (version, date, on string) {
	if platform == "windows" {
		return codexVersionMeasuredWindows, codexMeasurementDateWindows, "windows/amd64"
	}
	return Measurement()
}

// ClaimsEffect says what an unmeasured version does to the limits on platform.
func ClaimsEffect(platform string) string {
	if platform == "windows" {
		return "fence limits count as not enforced until this version is measured"
	}
	return "fence claims stand unchanged"
}

// DetectCodexVersion runs `codex --version` through the same winshim
// resolution the spawn uses and returns the normalized version, or "" when
// codex is absent, fails, or does not answer within detectCodexVersionWait.
func DetectCodexVersion() string { return detectCodexVersionWith(nil) }
func detectCodexVersionWith(getenv func(string) string) string {
	return detectCodexVersionAt(seatpaths.Command("codex", getenv))
}

func detectCodexVersionAt(path string) string {
	ctx, cancel := context.WithTimeout(context.Background(), detectCodexVersionWait)
	defer cancel()
	cmd := winshim.CommandContext(ctx, path, "--version")
	cmd.Env = envallow.VersionProbe(os.Environ())
	cmd.Dir = envallow.ProbeDir(cmd.Path)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return normalizeCodexVersion(string(out))
}

func normalizeCodexVersion(v string) string {
	v = strings.TrimSpace(v)
	if i := strings.IndexByte(v, '\n'); i >= 0 {
		v = v[:i]
	}
	v = strings.TrimPrefix(v, "codex-cli ")
	v = strings.TrimPrefix(v, "codex ")
	v = strings.TrimPrefix(v, "v")
	if i := strings.IndexAny(v, " \t"); i >= 0 {
		v = v[:i]
	}
	return strings.TrimSpace(v)
}

// CodexVersionDrift mirrors gemini.AgyVersionDrift for the codex seat.
type CodexVersionDrift struct {
	Measured  string
	Installed string
	Absent    bool
	Drifted   bool
	platform  string
}

// CheckCodexVersion classifies a raw `codex --version` output ("" when it
// could not be obtained) against codexVersionMeasured.
func CheckCodexVersion(installedRaw string) CodexVersionDrift {
	return CheckCodexVersionFor(installedRaw, "darwin")
}

// CheckCodexVersionFor is CheckCodexVersion against platform's own measured version.
func CheckCodexVersionFor(installedRaw, platform string) CodexVersionDrift {
	measured, _, _ := MeasurementFor(platform)
	d := CodexVersionDrift{Measured: measured, Installed: normalizeCodexVersion(installedRaw), platform: platform}
	d.Absent = d.Installed == ""
	d.Drifted = !d.Absent && version.Compare(d.Installed, measured) != version.Equal
	return d
}

// DriftMessage is the one-line wording the preflight and the Detail share.
func (d CodexVersionDrift) DriftMessage() string {
	_, date, _ := MeasurementFor(d.platform)
	switch {
	case d.Absent:
		return fmt.Sprintf("codex version could not be determined (codex absent or --version failed); claims were last measured on codex-cli %s (%s)", d.Measured, date)
	case d.Drifted:
		return version.DriftMessage("codex-cli "+d.Installed, "codex-cli "+d.Measured,
			ClaimsEffect(d.platform)+" (last measured "+date+")")
	default:
		return fmt.Sprintf("codex-cli %s matches the measured version", d.Installed)
	}
}

func discloseCodexVersion(c fence.Ceiling, d CodexVersionDrift) fence.Ceiling {
	if !d.Absent && !d.Drifted {
		return c
	}
	detailEffect, howEffect := "; claims stand unchanged", "; the enforcement claims stand"
	if d.platform == "windows" {
		detailEffect, howEffect = "", ""
		c = driver.Unmeasured(c, "peer has not tested this version of Codex's sandbox on Windows", fence.SlatSecrets)
	}
	note := " — version note: " + d.DriftMessage() + detailEffect
	out := make(fence.Ceiling, len(c))
	for slat, p := range c {
		base := ""
		if p.Detail != nil {
			base = *p.Detail
		}
		p.Detail = fence.Detail(base + note)
		if p.How != "" {
			p.How += "; " + d.DriftMessage() + howEffect
		}
		out[slat] = p
	}
	return out
}

func untestedVersionWarning(installed, platform string) string {
	tested, _, _ := MeasurementFor(platform)
	limits := "it still gets the same sandbox settings"
	if platform == "windows" {
		limits = "on Windows its sandbox is not enforced"
	}
	if installed == "" || installed == tested {
		return ""
	}
	return fmt.Sprintf("peer has not tested codex-cli %s, only %s; %s", installed, tested, limits)
}
