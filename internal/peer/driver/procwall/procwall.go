// Package procwall starts a seat so that it cannot read the environment of
// the user's other programs. On Linux any process may read
// /proc/<pid>/environ of another process with the same user.
//
// macOS has the same exposure through sysctl KERN_PROCARGS2, for any seat
// that can run a command. A Seatbelt profile can refuse it, by denying both
// process-info of other processes and sysctl reads under kern.proc, but the
// seats with a shell start their own Seatbelt sandbox and macOS does not nest
// them. ShellClaim therefore withdraws the limit. On Windows
// the sandboxes refuse to open other processes, but a command can read the
// variables Windows has saved, so CheckSaved looks through those.
//
// A Landlock domain refuses that read without extra packages or user
// namespaces. Landlock ABI 1 (kernels 5.13 to 5.18) also refuses renames
// between directories, which seats need, so older kernels use a bubblewrap
// PID namespace when bwrap can start.
package procwall

import (
	"errors"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

// ErrUnavailable means this host can neither use Landlock ABI 2 nor start bwrap.
var ErrUnavailable = errors.New("this kernel is older than 5.19 or has Landlock off, and bubblewrap cannot start here")

// Exposed is the plain reason a seat's secrets limit is not enforced without the wall.
const Exposed = "this Linux host cannot keep the agent from reading your other programs' environment variables"

// Check reports whether Start can put up the wall on this host. Tests replace it.
var Check = check

// Claim withdraws an enforced secrets limit on Linux when Check fails.
func Claim(p fence.SlatProfile, platform string) fence.SlatProfile {
	if platform != "linux" || p.Enforcement != fence.Enforced {
		return p
	}
	if err := Check(); err != nil {
		return Withdraw(p, err)
	}
	p.How += "; " + How
	return p
}

// ShellClaim withdraws an enforced secrets limit from a seat that can run
// commands on macOS, and on Windows when CheckSaved refuses.
func ShellClaim(p fence.SlatProfile, platform string, measured bool) fence.SlatProfile {
	if platform != "darwin" && platform != "windows" || p.Enforcement != fence.Enforced {
		return p
	}
	if platform == "windows" {
		return windowsClaim(p)
	}
	p.Enforcement, p.HonorReason = fence.Honor, fence.ReasonUnbuilt
	why, detail := "a command the agent runs on macOS may be able to read your other programs' environment variables", "UNMEASURED on this seat: the CLI's own macOS sandbox was not tried against sysctl KERN_PROCARGS2"
	if measured {
		why, detail = "a command the agent runs on macOS can read your other programs' environment variables", "MEASURED 2026-12-24, macOS 27.3: a command under the CLI's own sandbox read a fake value from another process's environment through sysctl KERN_PROCARGS2"
	}
	p.Summary = fence.UnenforcedSummary(fence.SlatSecrets, why)
	p.How += "; peer does not hide your other programs from the agent on macOS, because the agent's CLI starts its own sandbox there and macOS does not nest a second one"
	p.Detail = withDetail(p.Detail, detail)
	return p
}

func withDetail(old *string, detail string) *string {
	if old != nil {
		detail = *old + ". " + detail
	}
	return fence.Detail(detail)
}

// How says what holds the Linux half of the secrets limit.
const How = "on Linux the agent also cannot read your other programs' environment variables"

// Withdraw marks p not enforced because of err.
func Withdraw(p fence.SlatProfile, err error) fence.SlatProfile {
	p.Enforcement, p.HonorReason = fence.Honor, fence.ReasonUnset
	p.Summary = fence.UnenforcedSummary(fence.SlatSecrets, Exposed)
	p.How = "peer still starts the agent with only an allowlist of environment variables; " + err.Error() +
		". Installing bubblewrap fixes this on most hosts"
	detail := "not enforced on this host: " + err.Error()
	if p.Detail != nil {
		detail = *p.Detail + ". " + detail
	}
	p.Detail = fence.Detail(detail)
	return p
}
