package outerfence

import (
	"errors"
	"os/exec"
	"runtime"
	"sync"
)

// NestProbeLeg records one sandbox-exec probe invocation.
type NestProbeLeg struct {
	RC  int
	Ran bool
	Err error
}

// NestProbeResult records the single-level control and nested Seatbelt probes.
type NestProbeResult struct {
	Platform string
	Single   NestProbeLeg
	Two      NestProbeLeg
}

// NestProber obtains a cached or injected nested-Seatbelt measurement.
type NestProber func() NestProbeResult

// NestSandboxApplyRefusedRC is macOS's refusal code for a nested sandbox_apply.
const NestSandboxApplyRefusedRC = 71

var (
	nestProbeOnce   sync.Once
	nestProbeCached NestProbeResult
)

// DefaultNestProber runs the cached process probe for the current platform.
func DefaultNestProber() NestProbeResult {
	nestProbeOnce.Do(func() {
		nestProbeCached = RunSandboxNestProbe(runtime.GOOS)
	})
	return nestProbeCached
}

// RunSandboxNestProbe measures whether macOS permits sandbox-exec nesting.
func RunSandboxNestProbe(platform string) NestProbeResult {
	if platform != "darwin" {
		return NestProbeResult{}
	}
	return NestProbeResult{
		Platform: platform,
		Single:   runSandboxExecLeg("(version 1)(allow default)"),
		Two:      runNestedSandboxExecLeg("(version 1)(allow default)", "(version 1)(allow default)(deny network*)"),
	}
}

// IsNestedSeatbeltRefusal reports only the measured single-level refusal shape.
func IsNestedSeatbeltRefusal(result NestProbeResult) bool {
	return result.Single.Ran && result.Single.RC == NestSandboxApplyRefusedRC
}

func resolveSandboxExecPath() string {
	if path, err := exec.LookPath("sandbox-exec"); err == nil {
		return path
	}
	return "/usr/bin/sandbox-exec"
}

func classifyProbeExecErr(err error) NestProbeLeg {
	if err == nil {
		return NestProbeLeg{RC: 0, Ran: true}
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return NestProbeLeg{RC: exitErr.ExitCode(), Ran: true}
	}
	return NestProbeLeg{Err: err}
}

func runSandboxExecLeg(profile string) NestProbeLeg {
	cmd := exec.Command(resolveSandboxExecPath(), "-p", profile, "/usr/bin/true")
	return classifyProbeExecErr(cmd.Run())
}

func runNestedSandboxExecLeg(outerProfile, innerProfile string) NestProbeLeg {
	sandboxExec := resolveSandboxExecPath()
	cmd := exec.Command(sandboxExec, "-p", outerProfile, sandboxExec, "-p", innerProfile, "/usr/bin/true")
	return classifyProbeExecErr(cmd.Run())
}
