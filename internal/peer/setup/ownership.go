package setup

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/hashutil"
	"github.com/peerrobots/peerrobots/internal/peer/lockfile"
	"github.com/peerrobots/peerrobots/internal/peer/pluginpkg"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

// LockBridgeOutput keeps the lock outside the tree that setup can remove.
// Claude's CLI output is nested inside the marketplace owned by setup.
func LockBridgeOutput(dir string) (func(), error) {
	out, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	nested := string(filepath.Separator) + filepath.FromSlash(pluginpkg.Installers["claude"].PluginDirRel)
	if root, ok := strings.CutSuffix(out, nested); ok && filepath.Base(root) == BridgePluginName && filepath.Base(filepath.Dir(root)) == pluginsSubdir {
		out = root
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o700); err != nil {
		return nil, err
	}
	return lockfile.Acquire(out+".peer-emit.lock", 2*time.Minute)
}

// ReplacedRelPath is outside every host's plugins folder, where a saved copy would be detected as a second bridge.
const ReplacedRelPath = ".peerrobots/replaced"

func bridgeIsPeers(host, dir string, current Target, opts ApplyOptions, planned Detection, env Env) bool {
	if current.SHA256 == "" {
		return false
	}
	if opts.Prior != nil && opts.Prior.Verb == "apply" {
		if t, claim := recordedBridgeTarget(*opts.Prior, host, dir); claim == claimInstalled && t.SHA256 == current.SHA256 {
			return true
		}
	}
	want, err := bridgeTreeSum(env, host, opts, planned)
	return err == nil && want == current.SHA256
}

func bridgeTreeSum(env Env, host string, opts ApplyOptions, planned Detection) (string, error) {
	tmp, err := os.MkdirTemp("", "peer-setup-compare-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	dir := filepath.Join(tmp, BridgePluginName)
	if _, hand := pluginpkg.HandMaintainedHosts[host]; hand {
		src, err := resolvedCodex(env, opts)
		if err != nil {
			return "", err
		}
		if err := writeCheckedInBridge(src, host, dir, opts); err != nil {
			return "", err
		}
	} else {
		src, err := resolvedPayload(env, opts)
		if err != nil {
			return "", err
		}
		if _, err := writeEmittedBridge(src, host, dir, opts, planned); err != nil {
			return "", err
		}
	}
	return hashTarget(dir).SHA256, nil
}

func clearForBridge(env Env, host, dir string, current Target, opts ApplyOptions, planned Detection) (string, error) {
	note := ""
	occupied := !current.Missing && current.SHA256 != hashutil.SHA256Hex(nil)
	if occupied && !bridgeIsPeers(host, dir, current, opts, planned, env) {
		if findCapabilityDoc(dir) == "" {
			return "", fmt.Errorf("%s is not a peer plugin, so nothing there was changed; move it somewhere else, then run plan and apply again", dir)
		}
		saved, err := keepReplaced(env, host, dir)
		if err != nil {
			return "", fmt.Errorf("%s holds files setup did not write, and they could not be copied aside, so nothing there was replaced: %w", dir, err)
		}
		note = fmt.Sprintf("%s held files setup did not write; they are saved in %s", dir, saved)
	}
	if err := os.RemoveAll(dir); err != nil {
		return "", fmt.Errorf("cannot clear %s before installing into it: %w", dir, err)
	}
	return note, nil
}

func keepReplaced(env Env, host, target string) (string, error) {
	home, err := env.HomeDir()
	if err != nil {
		return "", err
	}
	root := filepath.Join(home, filepath.FromSlash(ReplacedRelPath))
	if err := stateroot.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	holder, err := os.MkdirTemp(root, host+"-"+env.Now().UTC().Format("20060102-150405")+"-")
	if err != nil {
		return "", err
	}
	saved := filepath.Join(holder, filepath.Base(target))
	info, err := os.Stat(target)
	if err != nil {
		return "", err
	}
	if info.IsDir() {
		return saved, copyTree(target, saved)
	}
	return saved, copyFile(target, saved)
}

func recordExistingBridge(env Env, s Step, e Entry, opts ApplyOptions, planned Detection) Entry {
	dir, err := bridgeInstallDir(env, s.Host)
	if err != nil {
		e.Message = appendEntryMessage(e.Message, err.Error())
		return e
	}
	t := hashTarget(dir)
	if !t.Missing && !bridgeIsPeers(s.Host, dir, t, opts, planned, env) {
		t.SHA256 = ""
		e.Message = appendEntryMessage(e.Message, fmt.Sprintf(
			"%s has files setup did not write, so uninstall will keep it unless you add --force", dir))
	}
	e.Targets = append(e.Targets, t)
	return e
}
