package doctor

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	claudeDesktopRelativeRoot = "Library/Application Support/Claude"
	claudeDesktopExtensionID  = "local.mcpb.peerrobots.peer"
)

type registeredPeer struct {
	surface        string
	configPath     string
	command        string
	defaultCommand bool
}

func registeredPeerWarnings(deps Dependencies, probe func(string, ...string) (string, error)) []PeerWarning {
	warnings := make([]PeerWarning, 0)
	// A roster that deliberately excludes codex (and isn't darwin, where the
	// Desktop extension check applies regardless of roster) has no registered
	// surface to find here. Skip resolving the operator's home at all in that
	// case: a roster scoped to e.g. copilot alone must not touch credential-
	// shaped home paths for a concern it never asked about.
	if deps.Platform != "darwin" && !rosterWantsCodexMCPCheck(deps.Roster) {
		return warnings
	}
	cliPath, cliPathErr := deps.PeerCLIPath()
	cliPathKnown := cliPathErr == nil && filepath.IsAbs(cliPath)
	if !cliPathKnown {
		cliPath = ""
	}
	cliVersion := safeBuildVersion(deps.PeerCLIVersion)
	_, cliComparable := parsePeerRelease(cliVersion)
	home, err := deps.Home()
	if err != nil || home == "" {
		return warnings
	}

	for _, registered := range registeredPeers(deps, home) {
		warning := PeerWarning{
			Surface:       registered.surface,
			ConfigPath:    registered.configPath,
			CLIExecutable: cliPath,
			CLIVersion:    cliVersion,
		}
		path, reason := resolveRegisteredPeer(deps, registered)
		warning.Executable = path
		if reason != "" {
			warning.Comparison = "incomparable"
			warning.Reason = reason
			warnings = append(warnings, warning)
			continue
		}
		if !cliPathKnown {
			warning.Comparison = "incomparable"
			warning.Reason = "this peer executable could not be located"
			warnings = append(warnings, warning)
			continue
		}
		if !cliComparable {
			warning.Comparison = "incomparable"
			warning.Reason = "this peer has an unstamped or unrecognized version"
			warnings = append(warnings, warning)
			continue
		}
		raw, err := probe(path, "version", "--json")
		if err != nil {
			warning.Comparison = "incomparable"
			if errors.Is(err, context.DeadlineExceeded) {
				warning.Reason = "the registered peer version probe timed out"
			} else {
				warning.Reason = "the registered peer version probe failed"
			}
			warnings = append(warnings, warning)
			continue
		}
		version, ok := peerVersionJSON(raw)
		if !ok {
			warning.Comparison = "incomparable"
			warning.Reason = "the registered peer did not report a comparable release version"
			warnings = append(warnings, warning)
			continue
		}
		warning.Version = version
		comparison, comparable := comparePeerReleases(version, cliVersion)
		if !comparable {
			warning.Comparison = "incomparable"
			warning.Reason = "the registered peer and this peer did not report comparable release versions"
			warnings = append(warnings, warning)
			continue
		}
		if comparison >= 0 {
			continue
		}
		warning.Comparison = "older"
		warnings = append(warnings, warning)
	}
	sort.Slice(warnings, func(i, j int) bool {
		if warnings[i].ConfigPath != warnings[j].ConfigPath {
			return warnings[i].ConfigPath < warnings[j].ConfigPath
		}
		return warnings[i].Surface < warnings[j].Surface
	})
	return warnings
}

func resolveRegisteredPeer(deps Dependencies, registered registeredPeer) (string, string) {
	command := strings.TrimSpace(registered.command)
	if command == "" {
		return "", "the registration does not name a peer executable"
	}
	if registered.defaultCommand && filepath.Base(command) != "peer" {
		if path, err := deps.LookPath(command); err == nil && filepath.IsAbs(path) {
			return filepath.Clean(path), "the Desktop extension uses a default launcher, not a peer executable"
		}
		return command, "the Desktop extension uses a default launcher, not a peer executable"
	}
	if filepath.IsAbs(command) {
		return filepath.Clean(command), ""
	}
	if strings.ContainsRune(command, filepath.Separator) {
		return command, "the registered peer command is not an absolute path"
	}
	path, err := deps.LookPath(command)
	if err != nil || !filepath.IsAbs(path) {
		return command, "the registered peer command could not be resolved on PATH"
	}
	return filepath.Clean(path), ""
}

func registeredPeers(deps Dependencies, home string) []registeredPeer {
	registered := make([]registeredPeer, 0, 3)
	if deps.Platform == "darwin" {
		root := filepath.Join(home, claudeDesktopRelativeRoot)
		settings := filepath.Join(root, "Claude Extensions Settings", claudeDesktopExtensionID+".json")
		manifest := filepath.Join(root, "Claude Extensions", claudeDesktopExtensionID, "manifest.json")
		if command, defaultCommand, ok := desktopPeerCommand(deps, settings, manifest, home); ok {
			registered = append(registered, registeredPeer{surface: "Claude Desktop extension", configPath: settings, command: command, defaultCommand: defaultCommand})
		}
		config := filepath.Join(root, "claude_desktop_config.json")
		if command, ok := peerCommandFromMCPJSON(deps, config); ok {
			registered = append(registered, registeredPeer{surface: "Claude Desktop MCP", configPath: config, command: command})
		}
	}

	if rosterWantsCodexMCPCheck(deps.Roster) {
		codexHome := deps.Getenv("CODEX_HOME")
		if codexHome == "" {
			codexHome = filepath.Join(home, ".codex")
		}
		codexConfig := filepath.Join(codexHome, "config.toml")
		if command, ok := peerCommandFromCodexConfig(deps, codexConfig); ok {
			registered = append(registered, registeredPeer{surface: "Codex MCP", configPath: codexConfig, command: command})
		}
	}
	return registered
}

// rosterWantsCodexMCPCheck reports whether the Codex MCP registration should
// be inspected: either the roster is unscoped (nil or empty, meaning "check
// everything") or it explicitly names codex. A roster that deliberately
// narrows to other seats (e.g. just copilot) opts out.
func rosterWantsCodexMCPCheck(roster []string) bool {
	if len(roster) == 0 {
		return true
	}
	for _, seat := range roster {
		if seat == "codex" {
			return true
		}
	}
	return false
}

func desktopPeerCommand(deps Dependencies, settingsPath, manifestPath, home string) (string, bool, bool) {
	settings, err := readConfigFile(deps, settingsPath)
	if err != nil {
		return "", false, false
	}
	var config struct {
		IsEnabled  *bool `json:"isEnabled"`
		UserConfig struct {
			PeerPath string `json:"peer_path"`
		} `json:"userConfig"`
	}
	if json.Unmarshal(settings, &config) != nil || config.IsEnabled == nil || !*config.IsEnabled {
		return "", false, false
	}
	if path, ok := expandHomePath(config.UserConfig.PeerPath, home); ok {
		return path, false, true
	}
	manifest, err := readConfigFile(deps, manifestPath)
	if err != nil {
		return "", false, true
	}
	var extension struct {
		Server struct {
			MCPConfig struct {
				Command string `json:"command"`
			} `json:"mcp_config"`
		} `json:"server"`
	}
	if json.Unmarshal(manifest, &extension) != nil || strings.TrimSpace(extension.Server.MCPConfig.Command) == "" {
		return "", false, true
	}
	return extension.Server.MCPConfig.Command, true, true
}

func peerCommandFromMCPJSON(deps Dependencies, configPath string) (string, bool) {
	raw, err := readConfigFile(deps, configPath)
	if err != nil {
		return "", false
	}
	var config struct {
		Servers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	if json.Unmarshal(raw, &config) != nil {
		return "", false
	}
	peer, ok := config.Servers["peer"]
	if !ok || len(peer.Args) == 0 || peer.Args[0] != "mcp-serve" || strings.TrimSpace(peer.Command) == "" {
		return "", false
	}
	return strings.TrimSpace(peer.Command), true
}

func peerCommandFromCodexConfig(deps Dependencies, configPath string) (string, bool) {
	raw, err := readConfigFile(deps, configPath)
	if err != nil {
		return "", false
	}
	section := ""
	var command string
	argsServe := false
	scanner := bufio.NewScanner(strings.NewReader(string(raw)))
	for scanner.Scan() {
		line := strings.TrimSpace(stripTOMLComment(scanner.Text()))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[[") {
			section = ""
			continue
		}
		if header, ok := tomlHeader(line); ok {
			section = header
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		if section == "mcp_servers.peer" {
			switch key {
			case "command":
				command, _ = tomlString(value)
			case "args":
				argsServe = tomlArgsStartMCPServe(value)
			}
			continue
		}
		if section == "mcp_servers" && key == "peer" {
			command, argsServe = tomlInlinePeer(value)
		}
	}
	if command == "" || !argsServe {
		return "", false
	}
	return command, true
}

func tomlHeader(line string) (string, bool) {
	if !strings.HasPrefix(line, "[") || strings.HasPrefix(line, "[[") || !strings.HasSuffix(line, "]") {
		return "", false
	}
	header := strings.TrimSpace(line[1 : len(line)-1])
	header = strings.ReplaceAll(header, `"peer"`, "peer")
	return header, true
}

func tomlInlinePeer(value string) (string, bool) {
	if !strings.HasPrefix(strings.TrimSpace(value), "{") {
		return "", false
	}
	command := tomlNamedString(value, "command")
	return command, command != "" && tomlNamedMCPServe(value, "args")
}

func tomlNamedString(value, name string) string {
	re := regexp.MustCompile(`(?:^|[,{[:space:]])` + regexp.QuoteMeta(name) + `[[:space:]]*=[[:space:]]*([^,}]+)`)
	match := re.FindStringSubmatch(value)
	if len(match) != 2 {
		return ""
	}
	parsed, _ := tomlString(strings.TrimSpace(match[1]))
	return parsed
}

func tomlNamedMCPServe(value, name string) bool {
	re := regexp.MustCompile(`(?:^|[,{[:space:]])` + regexp.QuoteMeta(name) + `[[:space:]]*=[[:space:]]*(\[[^]]*\])`)
	match := re.FindStringSubmatch(value)
	return len(match) == 2 && tomlArgsStartMCPServe(match[1])
}

func tomlArgsStartMCPServe(value string) bool {
	value = strings.TrimSpace(value)
	if !strings.HasPrefix(value, "[") || !strings.HasSuffix(value, "]") {
		return false
	}
	value = strings.TrimSpace(value[1 : len(value)-1])
	first, _, _ := strings.Cut(value, ",")
	arg, ok := tomlString(strings.TrimSpace(first))
	return ok && arg == "mcp-serve"
}

func tomlString(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if len(value) < 2 {
		return "", false
	}
	if value[0] == '\'' {
		end := strings.IndexByte(value[1:], '\'')
		if end < 0 {
			return "", false
		}
		return value[1 : end+1], true
	}
	if value[0] != '"' {
		return "", false
	}
	parsed, err := strconv.Unquote(value)
	return parsed, err == nil
}

func stripTOMLComment(line string) string {
	quote := rune(0)
	escaped := false
	for i, r := range line {
		if escaped {
			escaped = false
			continue
		}
		if r == '\\' && quote == '"' {
			escaped = true
			continue
		}
		if (r == '"' || r == '\'') && (quote == 0 || quote == r) {
			if quote == 0 {
				quote = r
			} else {
				quote = 0
			}
			continue
		}
		if r == '#' && quote == 0 {
			return line[:i]
		}
	}
	return line
}

func readConfigFile(deps Dependencies, path string) ([]byte, error) {
	if info, err := deps.ConfigStat(path); err == nil && info.Size() > CaptureBytes {
		return nil, errConfigTooLarge
	}
	raw, err := deps.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(raw) > CaptureBytes {
		return nil, errConfigTooLarge
	}
	return raw, nil
}

var errConfigTooLarge = &configReadError{"configuration exceeds doctor capture limit"}

type configReadError struct{ message string }

func (e *configReadError) Error() string { return e.message }

func expandHomePath(path, home string) (string, bool) {
	path = strings.TrimSpace(path)
	if path == "~" {
		return home, true
	}
	if strings.HasPrefix(path, "~/") {
		return filepath.Join(home, path[2:]), true
	}
	if !filepath.IsAbs(path) {
		return "", false
	}
	return filepath.Clean(path), true
}

func peerVersionJSON(raw string) (string, bool) {
	var report struct {
		Version string `json:"version"`
	}
	if json.Unmarshal([]byte(raw), &report) != nil {
		return "", false
	}
	if _, ok := parsePeerRelease(report.Version); !ok {
		return "", false
	}
	return report.Version, true
}

var safeBuildVersionPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9._+-]{0,63}$`)

func safeBuildVersion(version string) string {
	version = strings.TrimSpace(version)
	if _, ok := parsePeerRelease(version); ok {
		return version
	}
	if safeBuildVersionPattern.MatchString(version) {
		return version
	}
	return ""
}

type peerRelease struct {
	major int
	minor int
	patch int
	rc    int
	final bool
}

var peerReleaseVersion = regexp.MustCompile(`^v([0-9]+)\.([0-9]+)\.([0-9]+)(?:-rc\.([1-9][0-9]*))?$`)

func parsePeerRelease(version string) (peerRelease, bool) {
	match := peerReleaseVersion.FindStringSubmatch(strings.TrimSpace(version))
	if match == nil {
		return peerRelease{}, false
	}
	major, _ := strconv.Atoi(match[1])
	minor, _ := strconv.Atoi(match[2])
	patch, _ := strconv.Atoi(match[3])
	parsed := peerRelease{major: major, minor: minor, patch: patch, final: match[4] == ""}
	if !parsed.final {
		parsed.rc, _ = strconv.Atoi(match[4])
	}
	return parsed, true
}

func comparePeerReleases(left, right string) (int, bool) {
	a, aok := parsePeerRelease(left)
	b, bok := parsePeerRelease(right)
	if !aok || !bok {
		return 0, false
	}
	for _, difference := range []int{a.major - b.major, a.minor - b.minor, a.patch - b.patch} {
		if difference < 0 {
			return -1, true
		}
		if difference > 0 {
			return 1, true
		}
	}
	if a.final == b.final {
		if a.rc < b.rc {
			return -1, true
		}
		if a.rc > b.rc {
			return 1, true
		}
		return 0, true
	}
	if a.final {
		return 1, true
	}
	return -1, true
}
