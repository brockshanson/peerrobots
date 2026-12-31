package claude

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
)

type policyValue struct {
	name string
	text []byte
}

type policy struct {
	present bool
	folders []string
	garbled string
	values  []policyValue
	unknown string
}

var registryKeys = []string{`HKLM\SOFTWARE\Policies\ClaudeCode`, `HKCU\SOFTWARE\Policies\ClaudeCode`}

var harmlessPolicy = map[string][]string{
	"": {"$schema", "allowManagedHooksOnly", "allowManagedMcpServersOnly", "allowManagedPermissionRulesOnly", "allowedMcpServers", "availableModels", "blockedMarketplaces",
		"cleanupPeriodDays", "companyAnnouncements", "deniedMcpServers", "disableAllHooks", "forceLoginMethod", "forceLoginOrgUUID", "managedSourcesBehavior", "model", "strictKnownMarketplaces", "wslInheritsWindowsSettings"},
	"permissions": {"allow", "ask", "deny", "disableAutoMode", "disableBypassPermissionsMode"},
	"env": {"ANTHROPIC_BASE_URL", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "DISABLE_AUTOUPDATER", "DISABLE_ERROR_REPORTING", "DISABLE_TELEMETRY",
		"HTTPS_PROXY", "HTTP_PROXY", "NODE_EXTRA_CA_CERTS", "NO_PROXY"},
}

func readPolicy(paths []string, values ...policyValue) (p policy) {
	p.values = values
	for _, v := range values {
		p.present = true
		p.addSettings(v.name, v.text)
	}
	for _, path := range paths {
		info, err := os.Stat(path)
		if _, lerr := os.Lstat(path); errors.Is(lerr, os.ErrNotExist) {
			continue
		}
		p.present = true
		switch {
		case err != nil:
			p.doubt(path + " cannot be read")
		case info.IsDir():
			p.addFolder(path)
		default:
			p.addFile(path)
		}
	}
	return p
}

func (p *policy) doubt(what string) {
	if p.unknown == "" {
		p.unknown = what
	}
}

func (p *policy) addFolder(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		p.doubt(dir + " cannot be read")
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		switch e.Name() {
		case "managed-settings.json":
			p.addFile(path)
		case "managed-settings.d":
			files, err := os.ReadDir(path)
			if err != nil {
				p.doubt(path + " cannot be read")
			}
			for _, f := range files {
				file := filepath.Join(path, f.Name())
				if info, err := os.Stat(file); strings.HasPrefix(f.Name(), ".") || filepath.Ext(file) != ".json" || err == nil && info.IsDir() {
					continue
				}
				p.addFile(file)
			}
		default:
			if e.IsDir() || filepath.Ext(path) == ".json" {
				p.doubt("peer does not know what " + path + " allows")
			}
		}
	}
}

func (p *policy) addFile(path string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		p.doubt(path + " cannot be read")
		return
	}
	if filepath.Ext(path) == ".plist" {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		raw, err = exec.CommandContext(ctx, "/usr/bin/plutil", "-convert", "json", "-o", "-", path).Output()
	}
	if err != nil {
		p.garbled = path
		return
	}
	p.addSettings(path, raw)
}

func (p *policy) addSettings(from string, raw []byte) {
	settings := map[string]json.RawMessage{}
	if err := json.Unmarshal(bytes.TrimPrefix(raw, []byte("\ufeff")), &settings); err != nil {
		p.garbled = from
		return
	}
	for name, value := range settings {
		inner := map[string]json.RawMessage{}
		if strings.HasPrefix(name, "policyHelper") {
			p.garbled = from
		}
		if name == "" || harmlessPolicy[name] == nil {
			if !slices.Contains(harmlessPolicy[""], name) {
				p.doubt(fmt.Sprintf("peer does not know what its setting %q allows", name))
			}
			continue
		}
		if json.Unmarshal(value, &inner) != nil {
			p.doubt(fmt.Sprintf("its setting %q cannot be read", name))
		}
		for key, value := range inner {
			if name == "permissions" && key == "additionalDirectories" {
				var folders []string
				if json.Unmarshal(value, &folders) != nil {
					folders = []string{string(value)}
				}
				p.folders = append(p.folders, folders...)
			} else if !slices.Contains(harmlessPolicy[name], key) {
				p.doubt(fmt.Sprintf("peer does not know what its setting %q allows", name+"."+key))
			}
		}
	}
}

func (p *policy) stops(tested bool) error {
	why := ""
	switch {
	case p.garbled != "":
		why = "it can't tell what the company policy in " + p.garbled + " lets Claude read"
	case tested:
		return nil
	case len(p.folders) > 0:
		why = "a company policy lets Claude read " + strings.Join(p.folders, ", ") + ", and peer can't test here that it closed that again"
	case p.unknown != "":
		why = p.unknown + ", and it can't test here that its sandbox holds under that company policy"
	default:
		return nil
	}
	return fmt.Errorf("peer did not start this job because %s. Use another agent", why)
}

func (p *policy) close(home, work, project string) ([]string, error) {
	real := func(path string) string {
		found, _ := seatfile.RealPath(path)
		return cmp.Or(found, path)
	}
	inside := func(dir, path string) bool {
		return dir != "" && (path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, string(filepath.Separator))+string(filepath.Separator)))
	}
	own := []string{real(work)}
	if project != "" {
		own = append(own, real(project))
	}
	var files hidden.Files
	for _, named := range p.folders {
		full := named
		if rest, ok := strings.CutPrefix(filepath.ToSlash(named), "~"); ok && (rest == "" || rest[0] == '/') {
			full = filepath.Join(home, rest)
		} else if !filepath.IsAbs(named) {
			full = filepath.Join(work, named)
		}
		full = filepath.Clean(full)
		at := real(full)
		if slices.ContainsFunc(own, func(dir string) bool { return inside(dir, at) }) {
			continue
		}
		if slices.ContainsFunc(own, func(dir string) bool { return inside(strings.ToLower(at), strings.ToLower(dir)) }) {
			return nil, fmt.Errorf("a company policy lets Claude read all of %s, which holds the job's own folder, so peer %w", named, errUnclosed)
		}
		files.Paths = append(files.Paths, full, at)
	}
	slices.Sort(files.Paths)
	files.Paths = slices.Compact(files.Paths)
	rules, err := files.Rules(hidden.UnsafeCharacters)
	if err != nil {
		return nil, fmt.Errorf("a company policy lets Claude read %s, which has a name that Claude's settings would misread, so peer %w", strings.Join(p.folders, ", "), errUnclosed)
	}
	return rules, nil
}

func (d *Driver) companyPolicy() *policy {
	if d.rules == nil {
		rules := d.cfg.policy()
		d.rules = &rules
	}
	return d.rules
}

func machinePolicy() policy { return readPolicy(policyPaths(runtime.GOOS), registryPolicies()...) }

func registryText(out []byte) []byte {
	for _, kind := range []string{"REG_SZ", "REG_EXPAND_SZ"} {
		if _, text, ok := bytes.Cut(out, []byte(kind)); ok {
			if bytes.ContainsFunc(text, func(r rune) bool { return r > 126 }) || kind == "REG_EXPAND_SZ" && bytes.Contains(text, []byte("%")) {
				return nil
			}
			return bytes.TrimSpace(text)
		}
	}
	return nil
}
