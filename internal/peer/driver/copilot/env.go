package copilot

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/driver/signin"
	"github.com/peerrobots/peerrobots/internal/peer/envallow"
)

const noCompileCacheVar = "NODE_DISABLE_COMPILE_CACHE"

var secretsAllowlist = []string{
	"PATH", "HOME", "USER", "TMPDIR", "TERM", "LANG", "LC_ALL", "LC_CTYPE", "COPILOT_HOME",
	"COPILOT_CACHE_HOME", "GOCACHE", "GOTMPDIR", "GOMODCACHE", "GIT_CONFIG_NOSYSTEM", "COPILOT_AUTO_UPDATE", "BROWSER",
	noCompileCacheVar,
}

var secretsAllowlistSet = envallow.NewSet(secretsAllowlist...)

// Not envallow.NewSet: that adds the names Windows programs need, and an ask drops everything listed here.
var workspaceForcedEnv = map[string]bool{"GOCACHE": true, "GOTMPDIR": true, "GOMODCACHE": true, "GIT_CONFIG_NOSYSTEM": true, noCompileCacheVar: true}

func spawnEnv(base []string, home, binDir string) []string {
	out := make([]string, 0, len(secretsAllowlist))
	for _, kv := range base {
		name, _, ok := strings.Cut(kv, "=")
		if !ok || strings.EqualFold(name, "PATH") || strings.EqualFold(name, "HOME") || strings.EqualFold(name, "COPILOT_HOME") ||
			strings.EqualFold(name, "COPILOT_CACHE_HOME") || strings.EqualFold(name, "COPILOT_AUTO_UPDATE") {
			continue
		}
		if allowedEnvName(name) && !envallow.Has(workspaceForcedEnv, name) {
			out = append(out, scopedProfile(kv, home))
		}
	}
	out = append(out, "PATH="+binDir, "HOME="+home, "COPILOT_HOME="+home, "COPILOT_AUTO_UPDATE=false")
	return out
}

// On Windows node reads USERPROFILE, not HOME, so the real one would expose the
// user's own agent configuration to the seat.
func scopedProfile(kv, home string) string {
	if name, _, _ := strings.Cut(kv, "="); strings.EqualFold(name, "USERPROFILE") {
		return name + "=" + home
	}
	return kv
}

// ScopedStatusEnv is the closed environment used by the zero-quota status
// probe. Doctor supplies the directory holding the same sanitized config the
// leg would receive; the executable is still invoked by absolute path.
func ScopedStatusEnv(base []string, home, binDir string) []string {
	return spawnEnv(base, home, binDir)
}

func hireSpawnEnv(base []string, home *scopedHome, worktree string) []string {
	out := make([]string, 0, len(secretsAllowlist))
	for _, kv := range base {
		name, _, ok := strings.Cut(kv, "=")
		if !ok || strings.EqualFold(name, "PATH") || strings.EqualFold(name, "HOME") ||
			strings.EqualFold(name, "COPILOT_HOME") || strings.EqualFold(name, "COPILOT_CACHE_HOME") || strings.EqualFold(name, "TMPDIR") ||
			envallow.Has(workspaceForcedEnv, name) ||
			strings.EqualFold(name, "COPILOT_AUTO_UPDATE") {
			continue
		}
		if allowedEnvName(name) {
			out = append(out, scopedProfile(kv, home.root))
		}
	}
	// HOME is the scoped one, so go would look for its modules there.
	if modules := jobplaces.GoModules(envValue(base)); modules != "" {
		out = append(out, "GOMODCACHE="+modules)
	}
	return append(out,
		"PATH="+home.hirePath(),
		"HOME="+home.root,
		"COPILOT_HOME="+home.root,
		"COPILOT_CACHE_HOME="+home.cacheDir,
		"TMPDIR="+home.tmpDir(),
		noCompileCacheVar+"=1",
		"GOCACHE="+workspaceGoBuildDir(worktree),
		"GOTMPDIR="+workspaceGoTmpDir(worktree),
		"COPILOT_AUTO_UPDATE=false",
	)
}

type envVerdict struct {
	OK     bool
	Reason string
}

func verifyEnvAllowlist(env []string, home, binDir string) envVerdict {
	return verifyEnvAllowlistForPlatform(env, home, binDir, runtime.GOOS)
}

func verifyEnvAllowlistForPlatform(env []string, home, binDir, platform string) envVerdict {
	seen := map[string]string{}
	for _, kv := range env {
		name, value, ok := strings.Cut(kv, "=")
		if !ok {
			return envVerdict{Reason: fmt.Sprintf("subprocess env carries malformed entry %q", kv)}
		}
		if !allowedEnvName(name) {
			return envVerdict{Reason: fmt.Sprintf("subprocess env carries %q outside the allowlist", name)}
		}
		if strings.EqualFold(name, "BROWSER") && !signin.IsBrowserNoop(name, value, platform) {
			return envVerdict{Reason: "subprocess BROWSER must be peer's Linux no-op"}
		}
		key := envallow.Key(name)
		if _, duplicate := seen[key]; duplicate {
			return envVerdict{Reason: fmt.Sprintf("subprocess env carries duplicate %q", name)}
		}
		seen[key] = value
	}
	if seen[envallow.Key("PATH")] != binDir {
		return envVerdict{Reason: fmt.Sprintf("subprocess PATH is %q, not driver-authored bin directory %q", seen[envallow.Key("PATH")], binDir)}
	}
	if seen[envallow.Key("HOME")] != home || seen[envallow.Key("COPILOT_HOME")] != home {
		return envVerdict{Reason: "subprocess HOME and COPILOT_HOME must both name the scoped home"}
	}
	if profile, ok := seen[envallow.Key("USERPROFILE")]; ok && profile != home {
		return envVerdict{Reason: "subprocess USERPROFILE must name the scoped home"}
	}
	return envVerdict{OK: true}
}

func verifyWorkspaceGoCaches(env []string, workspaceWrite bool, worktree string) envVerdict {
	want := map[string]string{}
	if workspaceWrite {
		want = map[string]string{
			"GOCACHE":  workspaceGoBuildDir(worktree),
			"GOTMPDIR": workspaceGoTmpDir(worktree),
		}
	}
	for _, name := range []string{"GOCACHE", "GOTMPDIR"} {
		var got []string
		for _, kv := range env {
			actual, value, ok := strings.Cut(kv, "=")
			if ok && strings.EqualFold(actual, name) {
				got = append(got, value)
			}
		}
		if value, expected := want[name]; expected {
			if len(got) != 1 || got[0] != value {
				return envVerdict{Reason: fmt.Sprintf("subprocess env carries %s=%v, want exactly %q inside the worktree", name, got, value)}
			}
			continue
		}
		if len(got) != 0 {
			return envVerdict{Reason: fmt.Sprintf("read-only subprocess env carries %s=%v; parent Go caches must be dropped", name, got)}
		}
	}
	return envVerdict{OK: true}
}

func verifySpawnEnv(env []string, home, binDir string, workspaceWrite bool, worktree string) envVerdict {
	return verifySpawnEnvForPlatform(env, home, binDir, workspaceWrite, worktree, runtime.GOOS)
}

func verifySpawnEnvForPlatform(env []string, home, binDir string, workspaceWrite bool, worktree, platform string) envVerdict {
	if v := verifyEnvAllowlistForPlatform(env, home, binDir, platform); !v.OK {
		return v
	}
	return verifyWorkspaceGoCaches(env, workspaceWrite, worktree)
}

func verifyHireEnv(env []string, home *scopedHome, worktree string) envVerdict {
	if v := verifyWorkspaceGoCaches(env, true, worktree); !v.OK {
		return v
	}
	values := map[string]string{}
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		values[envallow.Key(name)] = value
	}
	if values[envallow.Key("COPILOT_CACHE_HOME")] != home.cacheDir {
		return envVerdict{Reason: fmt.Sprintf("COPILOT_CACHE_HOME is %q, not scoped cache %q", values[envallow.Key("COPILOT_CACHE_HOME")], home.cacheDir)}
	}
	if values[envallow.Key("TMPDIR")] != home.tmpDir() {
		return envVerdict{Reason: fmt.Sprintf("TMPDIR is %q, not scoped temp %q", values[envallow.Key("TMPDIR")], home.tmpDir())}
	}
	if executableOnPath(values[envallow.Key("PATH")], "gh") {
		return envVerdict{Reason: "hire PATH can execute gh, reopening Copilot's measured gh token fallback"}
	}
	return envVerdict{OK: true}
}

func executableOnPath(path, name string) bool {
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			continue
		}
		candidates := []string{name}
		if runtime.GOOS == "windows" && filepath.Ext(name) == "" {
			candidates = append(candidates, name+".com", name+".exe", name+".bat", name+".cmd")
		}
		for _, candidate := range candidates {
			fi, err := os.Stat(filepath.Join(dir, candidate))
			if err != nil || fi.IsDir() {
				continue
			}
			if runtime.GOOS == "windows" || fi.Mode().Perm()&0o111 != 0 {
				return true
			}
		}
	}
	return false
}

func allowedEnvName(name string) bool {
	return envallow.Has(secretsAllowlistSet, name) || strings.HasPrefix(envallow.Key(name), "LC_")
}
