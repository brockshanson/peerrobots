package codex

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/envallow"
	"github.com/peerrobots/peerrobots/internal/peer/winshim"
)

const toolServersOn = "whoever manages this computer set up tool servers for Codex, and peer could not turn them off. They run outside the sandbox, so this job's limits do not hold them: "

func toolServersOff(ctx context.Context, program string, env []string, settings string) (args []string, warning string) {
	if !anyFile(settings, "config.toml", "managed_config.toml") {
		return nil, ""
	}
	names, err := toolServers(ctx, program, env, nil)
	if err != nil {
		return nil, toolServersOn + "Codex did not list them (" + err.Error() + "). They are in " + settings
	}
	if len(names) == 0 {
		return nil, ""
	}
	var off []string
	for _, name := range names {
		quoted, _ := json.Marshal(name)
		off = append(off, string(quoted)+"={enabled=false}")
	}
	args = []string{"-c", "mcp_servers={" + strings.Join(off, ",") + "}"}
	left, err := toolServers(ctx, program, env, args)
	if err != nil {
		return nil, toolServersOn + strings.Join(names, ", ")
	}
	if len(left) > 0 {
		return args, toolServersOn + strings.Join(left, ", ")
	}
	return args, ""
}

func anyFile(dir string, names ...string) bool {
	for _, name := range names {
		if _, err := os.Stat(filepath.Join(dir, name)); !errors.Is(err, fs.ErrNotExist) {
			return true
		}
	}
	return false
}

// --ignore-user-config still loads the settings of the whole computer. The empty CODEX_HOME leaves out the user's own servers, because Codex rejects a setting for a server that it did not load.
func toolServers(ctx context.Context, program string, env, args []string) ([]string, error) {
	home, err := os.MkdirTemp("", "peer-codex-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(home) }()
	ctx, cancel := context.WithTimeout(ctx, listFeaturesWait)
	defer cancel()
	cmd := winshim.CommandContext(ctx, program, append([]string{"mcp", "list", "--json"}, args...)...)
	cmd.Env = append(envallow.VersionProbe(env), "CODEX_HOME="+home)
	cmd.Dir, cmd.WaitDelay = envallow.ProbeDir(cmd.Path), time.Second
	listed, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	var servers []struct {
		Name    string `json:"name"`
		Enabled bool   `json:"enabled"`
	}
	if err := json.Unmarshal(listed, &servers); err != nil {
		return nil, err
	}
	var names []string
	for _, s := range servers {
		if s.Enabled {
			names = append(names, s.Name)
		}
	}
	return names, nil
}
