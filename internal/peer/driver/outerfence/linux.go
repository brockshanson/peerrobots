package outerfence

import (
	"os"

	"github.com/peerrobots/peerrobots/internal/peer/wsl"
)

// WSLGuardPathExists is an injected stat seam for the WSL interop directory.
var WSLGuardPathExists = func(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// WSLInteropGuard records the actual outer-fence condition. A Microsoft
// kernel alone does not establish that a child can dispatch to Windows.
type WSLInteropGuard struct {
	Reachable  bool
	HasRunMask bool
}

// WSLInteropGuardFor obtains one shared observation for wrapper selection and
// argv construction. The binfmt entry requires bwrap even if a container has
// hidden /run/WSL; only an existing directory can receive the tmpfs mask.
func WSLInteropGuardFor(info wsl.Info) WSLInteropGuard {
	hasRunMask := info.Detected && WSLGuardPathExists("/run/WSL")
	return WSLInteropGuard{Reachable: info.InteropPresent || hasRunMask, HasRunMask: hasRunMask}
}

// LinuxBwrapArgv returns bubblewrap arguments that reap the wrapped process tree.
func LinuxBwrapArgv(masks, readonly []string, program string) []string {
	return LinuxBwrapArgvWithWSL(masks, readonly, program, false)
}

// LinuxBwrapArgvWithWSL returns bubblewrap arguments for an inherited-root
// sandbox. WSL interop reaches the Windows host through /init and a socket
// below /run/WSL, neither of which a normal Linux socket mask covers.
func LinuxBwrapArgvWithWSL(masks, readonly []string, program string, wsl bool) []string {
	return LinuxBwrapArgvWithWSLGuard(masks, readonly, program, WSLInteropGuard{Reachable: wsl, HasRunMask: wsl && WSLGuardPathExists("/run/WSL")})
}

// LinuxBwrapArgvWithWSLGuard applies the already-observed WSL guard state.
func LinuxBwrapArgvWithWSLGuard(masks, readonly []string, program string, guard WSLInteropGuard) []string {
	args := []string{"--dev-bind", "/", "/", "--unshare-pid", "--proc", "/proc", "--die-with-parent"}
	for _, p := range readonly {
		args = append(args, "--ro-bind", p, p)
	}
	for _, mask := range masks {
		args = append(args, "--ro-bind", "/dev/null", mask)
	}
	args = appendWSLInteropGuards(args, guard.HasRunMask)
	return append(args, "--", program)
}

// LinuxWriteFenceArgv returns bubblewrap arguments that mount the whole
// filesystem read-only and bind only the given paths writable, with the same
// pid-namespace reaping as LinuxBwrapArgv.
func LinuxWriteFenceArgv(writable, readonly, masks []string, program string) []string {
	return LinuxWriteFenceArgvWithWSL(writable, readonly, masks, program, false)
}

// LinuxWriteFenceArgvWithWSL is LinuxWriteFenceArgv plus the WSL guards that
// have to follow root and writable binds: an earlier mask would be re-exposed
// by either bind.
func LinuxWriteFenceArgvWithWSL(writable, readonly, masks []string, program string, wsl bool) []string {
	return LinuxWriteFenceArgvWithWSLGuard(writable, readonly, masks, program, WSLInteropGuard{Reachable: wsl, HasRunMask: wsl && WSLGuardPathExists("/run/WSL")})
}

// LinuxWriteFenceArgvWithWSLGuard applies the already-observed WSL guard
// state after every inherited-root and writable bind.
func LinuxWriteFenceArgvWithWSLGuard(writable, readonly, masks []string, program string, guard WSLInteropGuard) []string {
	args := []string{"--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--unshare-pid", "--die-with-parent"}
	for _, dir := range writable {
		args = append(args, "--bind", dir, dir)
	}
	for _, p := range readonly {
		args = append(args, "--ro-bind", p, p)
	}
	for _, mask := range masks {
		args = append(args, "--ro-bind", "/dev/null", mask)
	}
	args = appendWSLInteropGuards(args, guard.HasRunMask)
	return append(args, "--", program)
}

func appendWSLInteropGuards(args []string, hasRunMask bool) []string {
	if !hasRunMask {
		return args
	}
	// /run is inherited from the host root above. An empty tmpfs hides the WSL
	// interop socket and its discovery directory. Do not bind over /init: WSL's
	// binfmt F flag keeps that interpreter open when registered, so the bind did
	// not block dispatch in the live probe.
	return append(args, "--tmpfs", "/run/WSL")
}
