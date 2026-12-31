package setup

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/peerrobots/peerrobots/internal/peer/brewpath"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
)

func resolvePeerCommand(env Env, d Detection) (string, string) {
	if self, err := env.Executable(); err == nil {
		name := "peer"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		sibling := filepath.Join(filepath.Dir(self), name)
		if info, err := os.Stat(sibling); err == nil && !info.IsDir() && (runtime.GOOS == "windows" || info.Mode()&0111 != 0) {
			if abs, err := filepath.Abs(sibling); err == nil {
				return brewpath.Stable(abs), "peer-setup executable sibling"
			}
		}
	}
	if filepath.IsAbs(d.Runtime.Path) {
		return brewpath.Stable(filepath.Clean(d.Runtime.Path)), "detected peer on PATH"
	}
	if path, err := env.LookPath("peer"); err == nil {
		if abs, err := filepath.Abs(path); err == nil {
			return brewpath.Stable(abs), "peer resolved on PATH"
		}
	}
	return "", "peer executable unavailable; install peer beside peer-setup or add it to PATH and re-plan"
}
func rewritePeerMCP(path, command string) error {
	if !filepath.IsAbs(command) {
		return fmt.Errorf("absolute peer command unavailable; re-plan after installing peer")
	}
	raw, err := fsutil.ReadFile(path)
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return err
	}
	servers, ok := doc["mcpServers"].(map[string]any)
	if !ok {
		return fmt.Errorf("MCP configuration lacks mcpServers object")
	}
	entry, ok := servers["peer"].(map[string]any)
	if !ok {
		return fmt.Errorf("MCP configuration lacks peer object")
	}
	entry["command"] = command
	data, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFile(path, append(data, '\n'), 0644)
}
