package codex

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envallow"
	"github.com/peerrobots/peerrobots/internal/peer/winshim"
)

const listFeaturesWait = 5 * time.Second

var toolSwitches = map[string]string{
	"new_context":                "token_budget",
	"send_message_to_user_async": "send_message_to_user_async",
}

func toolsOff(ctx context.Context, program string, env []string) (args []string) {
	ctx, cancel := context.WithTimeout(ctx, listFeaturesWait)
	defer cancel()
	cmd := winshim.CommandContext(ctx, program, "features", "list")
	cmd.Env, cmd.Dir = envallow.VersionProbe(env), envallow.ProbeDir(cmd.Path)
	cmd.WaitDelay = time.Second
	listed, err := cmd.Output()
	if err != nil {
		return nil
	}
	var features []string
	for line := range strings.Lines(string(listed)) {
		if f := strings.Fields(line); len(f) > 2 && !slices.Contains(f, "removed") {
			features = append(features, f[0])
		}
	}
	slices.Sort(features)
	for _, name := range slices.Compact(features) {
		for _, feature := range toolSwitches {
			if name == feature {
				args = append(args, "--disable", name)
			}
		}
	}
	return args
}
