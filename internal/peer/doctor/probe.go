package doctor

import (
	"context"
	"errors"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envallow"
	"github.com/peerrobots/peerrobots/internal/peer/winshim"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
)

// ProbeTimeout allows for a busy machine: Copilot took 4.2 seconds to answer.
const ProbeTimeout = 10 * time.Second

var probeTimeout = ProbeTimeout

const CaptureBytes = 65536
const ProbeWaitDelay = 100 * time.Millisecond

var probeCredentialEnvNotice sync.Once

func killingSignal(state *os.ProcessState) string {
	if state == nil {
		return ""
	}
	status, ok := state.Sys().(syscall.WaitStatus)
	if !ok || !status.Signaled() {
		return ""
	}
	return status.Signal().String()
}

// capture reports the full accepted write length to the pipe copier, while
// retaining at most CaptureBytes and explicitly remembering overflow.
type capture struct {
	data     []byte
	overflow bool
}

func (b *capture) Write(p []byte) (int, error) {
	n := len(p)
	remaining := CaptureBytes - len(b.data)
	if len(p) > remaining {
		p = p[:remaining]
		b.overflow = true
	}
	b.data = append(b.data, p...)
	return n, nil
}

// Probe is an offline subprocess boundary. Collect controls its fixed arguments;
// callers must not forward client-selected paths or arguments into this API.
func Probe(parent context.Context, path string, args ...string) (string, error) {
	return ProbeEnv(parent, nil, path, args...)
}

// ProbeWithEnv is Probe with the EXACT given environment, no scrubbing and
// no ambient merge: the caller (a driver's own scoped spawn-env builder) owns
// the safety of this environment already. Used for a seat's own zero-quota
// sign-in preflight, where the scoped environment it probes with is the same
// one it would spawn with.
func ProbeWithEnv(parent context.Context, env []string, path string, args ...string) (string, error) {
	return runProbe(parent, env, path, args...)
}

// ProbeEnv is Probe with extra environment entries appended to the inherited
// environment. Credential-shaped values are removed from the child rather
// than refusing doctor: an operator's own shell is evidence to inspect, not a
// seat environment a driver is allowed to hand through.
func ProbeEnv(parent context.Context, extra []string, path string, args ...string) (string, error) {
	env, err := driver.FinalizeSpawnEnv("doctor", append(os.Environ(), extra...))
	if err != nil {
		var secretErr *driver.SecretEnvError
		if !errors.As(err, &secretErr) {
			return "", err
		}
		probeCredentialEnvNotice.Do(func() {
			fmt.Fprintln(os.Stderr, "peer doctor: credential-shaped variables were removed from probe environments")
		})
	}
	return runProbe(parent, env, path, args...)
}

func runProbe(parent context.Context, env []string, path string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, probeTimeout)
	defer cancel()
	cmd := winshim.CommandContext(ctx, path, args...)
	if env != nil {
		cmd.Env = append([]string(nil), env...)
	}
	cmd.Dir = envallow.ProbeDir(cmd.Path)
	cmd.WaitDelay = ProbeWaitDelay
	detachFromTerminal(cmd)
	var out capture
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if signal := killingSignal(cmd.ProcessState); signal != "" {
		return "", fmt.Errorf("%s was killed (%s) before it answered: %w", path, signal, context.DeadlineExceeded)
	}
	if out.overflow {
		return "", fmt.Errorf("status output too large")
	}
	return strings.TrimSpace(string(out.data)), err
}
