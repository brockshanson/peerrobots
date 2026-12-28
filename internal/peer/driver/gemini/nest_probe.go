package gemini

import (
	"fmt"
	"os"

	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
)

func (d *Driver) nestProber() nestProber {
	if d.cfg.NestProber != nil {
		return d.cfg.NestProber
	}
	return DefaultNestProber
}

func (d *Driver) verifyNestSafety() fenceVerdict {
	result := d.nestProber()()
	if diag := nestProbeDiagnostic(result); diag != "" && os.Getenv("PEER_DEBUG") == "1" {
		fmt.Fprintf(d.cfg.Stderr, "peer: gemini nest probe (diagnostic): %s\n", diag)
	}
	return checkNestRefusal(func() nestProbeResult { return result })
}

type nestProbeLeg = outerfence.NestProbeLeg
type nestProbeResult = outerfence.NestProbeResult
type nestProber = outerfence.NestProber

const nestSandboxApplyRefusedRC = outerfence.NestSandboxApplyRefusedRC

// Exported aliases let resolver and caller fixtures inject per-driver probes
// without exposing a second result representation.
type NestProbeLeg = nestProbeLeg
type NestProbeResult = nestProbeResult
type NestProber = nestProber

// DefaultNestProber is the real cached process probe. Resolvers wire it
// explicitly; a bare Driver's nil configuration retains this same default.
func DefaultNestProber() NestProbeResult { return defaultNestProber() }

// SetNestProber configures one resolved instance. Set it before the driver's
// first use or any concurrent access; nil restores the real cached default.
func (d *Driver) SetNestProber(prober NestProber) { d.cfg.NestProber = prober }

var defaultNestProber nestProber = outerfence.DefaultNestProber

func runSandboxNestProbe(platform string) nestProbeResult {
	return outerfence.RunSandboxNestProbe(platform)
}

func checkNestRefusal(prober nestProber) fenceVerdict {
	if prober == nil {
		prober = defaultNestProber
	}
	result := prober()
	if !outerfence.IsNestedSeatbeltRefusal(result) {
		return fenceVerdict{Verified: true}
	}
	return fenceVerdict{
		Reason: fmt.Sprintf(
			"peer is already inside a macOS Seatbelt sandbox, and agy cannot start its own inside it (sandbox-exec exit %d). "+
				"Run peer outside the sandbox", result.Single.RC),
		HardRefuse: true,
	}
}

func nestProbeDiagnostic(result nestProbeResult) string {
	if result.Platform == "" {
		return ""
	}
	if !result.Two.Ran {
		reason := "environment absence"
		if result.Two.Err != nil {
			reason = result.Two.Err.Error()
		}
		return fmt.Sprintf("two-level sandbox-exec nest probe did not run (%s) — recorded only, never acted on", reason)
	}
	verdict := fmt.Sprintf("rc=%d REFUSED", result.Two.RC)
	if result.Two.RC == 0 {
		verdict = "rc=0 ALLOWED — NOT silently widened; the outer wrapper this composition matches (wrapper) ships inert " +
			"regardless (wrapperWrapperShipped), so this changes no behaviour"
	}
	return fmt.Sprintf("two-level sandbox-exec nest probe %s — recorded only, never acted on", verdict)
}
