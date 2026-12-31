package claude

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envallow"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
	"github.com/peerrobots/peerrobots/internal/peer/version"
	"github.com/peerrobots/peerrobots/internal/peer/winshim"
)

var claudeVersionPattern = regexp.MustCompile(`\d+\.\d+\.\d+`)
var claudeUnparseableVersionPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._+]*-[A-Za-z0-9._+-]+$`)

// DetectClaudeVersion returns the installed claude CLI's version, or ""
// when it is absent, fails, or does not answer within five seconds.
func DetectClaudeVersion() string {
	return detectClaudeVersionAt(seatpaths.Command("claude", nil))
}

func detectClaudeVersionAt(path string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := winshim.CommandContext(ctx, path, "--version")
	cmd.Env = envallow.VersionProbe(os.Environ())
	cmd.Dir = envallow.ProbeDir(cmd.Path)
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return claudeVersionPattern.FindString(string(out))
}

// ClaudeVersionDrift mirrors codex.CodexVersionDrift. A mismatch warns and
// runs; ADR 0027 says where it also changes the labels.
type ClaudeVersionDrift struct {
	Measured        string
	MeasurementDate string
	Installed       string
	Absent          bool
	Drifted         bool
	platform        string
}

// CheckClaudeVersion classifies a raw `claude --version` output against the
// measurement for this host. Call CheckClaudeVersionFor when another platform
// is in scope, as Fence, doctor, and help do.
func CheckClaudeVersion(installedRaw string) ClaudeVersionDrift {
	return CheckClaudeVersionFor(installedRaw, runtime.GOOS)
}

// CheckClaudeVersionFor classifies a raw `claude --version` output against
// the platform's measured CLI version. Drift lowers a claim only where
// ClaimsEffect says so.
func CheckClaudeVersionFor(installedRaw, platform string) ClaudeVersionDrift {
	installed := claudeVersionPattern.FindString(installedRaw)
	if installed == "" {
		if fields := strings.Fields(installedRaw); len(fields) > 0 && (fields[0] == "unparseable" || claudeUnparseableVersionPattern.MatchString(fields[0])) {
			installed = fields[0]
		}
	}
	measured, date, _ := MeasurementFor(platform)
	if installed == "" {
		return ClaudeVersionDrift{Measured: measured, MeasurementDate: date, Absent: true, platform: platform}
	}
	relation := version.Compare(installed, measured)
	return ClaudeVersionDrift{Measured: measured, MeasurementDate: date, Installed: installed, Drifted: relation != version.Equal, platform: platform}
}

func (d ClaudeVersionDrift) DriftMessage() string {
	switch {
	case d.Absent:
		return fmt.Sprintf("claude version could not be determined (claude absent or --version failed); claims were last measured on claude CLI %s (%s)", d.Measured, d.MeasurementDate)
	case d.Drifted:
		return version.DriftMessage("claude CLI "+d.Installed, "claude CLI "+d.Measured,
			ClaimsEffect(d.platform)+" (last measured "+d.MeasurementDate+")")
	default:
		return fmt.Sprintf("claude CLI %s matches the measured version", d.Installed)
	}
}

func discloseClaudeVersion(c fence.Ceiling, d ClaudeVersionDrift) fence.Ceiling {
	if !d.Absent && !d.Drifted {
		return c
	}
	detailEffect, howEffect := "; claims stand unchanged", "; the enforcement claims stand"
	if d.platform == "windows" {
		detailEffect, howEffect = "", ""
		c = driver.Unmeasured(c, d.unmeasured(), fence.AllSlats...)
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

func (d ClaudeVersionDrift) unmeasured() string {
	if d.Absent {
		return "peer could not tell which version of Claude Code this is"
	}
	return "peer has not tested Claude Code " + d.Installed + " on Windows"
}

func ClaimsEffect(platform string) string {
	if platform == "windows" {
		return "fence limits count as not enforced until this version is measured"
	}
	return "fence claims stand unchanged"
}

func (d ClaudeVersionDrift) untestedWarning() string {
	if !d.Drifted {
		return ""
	}
	limits := "it still gets the same sandbox settings"
	if d.platform == "windows" {
		limits = "on Windows its sandbox is not enforced"
	}
	return fmt.Sprintf("peer has not tested Claude Code %s, only %s; %s", d.Installed, d.Measured, limits)
}
