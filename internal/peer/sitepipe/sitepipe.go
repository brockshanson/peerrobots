package sitepipe

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/siteproxy"
)

type Config struct {
	Sites []string
	Root  string
	Log   func(siteproxy.Event)
	Warn  func(string)

	source string
}

const HeldBy = "the agent's own sandbox gives commands no other network, and only this job's processes may use the pipe to that proxy"

func Root(getenv func(string) string) string {
	return filepath.Join(getenv("LOCALAPPDATA"), "PeerRobots", "site-helpers")
}

type notAdmitted struct{ error }

func (j *Job) Watch(ctx context.Context, next func(int)) (context.Context, func(int)) {
	if j == nil {
		return ctx, next
	}
	ctx, cancel := context.WithCancelCause(ctx)
	return ctx, func(pid int) {
		if err := j.Admit(pid); err != nil {
			cancel(notAdmitted{errors.New("peer could not tie this job's sites to the program it started: " + err.Error())})
		}
		if next != nil {
			next(pid)
		}
	}
}

func Reason(ctx context.Context, err error) error {
	if stopped := (notAdmitted{}); errors.As(context.Cause(ctx), &stopped) {
		return stopped
	}
	return err
}

type hookWitness interface{ HookRan() bool }

func (j *Job) Missed(ranCommands bool, sites []string, why string) []envelope.Warning {
	if j == nil {
		return nil
	}
	return missed(j, ranCommands, sites, why)
}

func missed(j hookWitness, ranCommands bool, sites []string, why string) []envelope.Warning {
	if !ranCommands || j.HookRan() {
		return nil
	}
	return []envelope.Warning{{Code: envelope.WarningCodeNamedSitesMissing, Message: "This job's commands could not reach " + strings.Join(sites, ", ") +
		". peer opens named sites through a hook, and the hook never ran. The commands had no network at all. " + why}}
}

func headRequest(host, address string) []string {
	return []string{"-q", "-s", "-I", "-o", "NUL", "--proto", "=https", "--noproxy", "*", "--resolve", host + ":443:" + address, "https://" + host + "/"}
}
