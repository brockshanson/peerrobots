package jobplaces

import (
	"bytes"
	"encoding/xml"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// A search for words like "token" misses a sign-in under any other name.
type settingsFile struct {
	path   string
	format func(text []byte) (names []string, ok bool)
	known  string
}

const (
	cargoKnown = "build net term profile target registries source registry http jobs target-dir rustc-wrapper rustflags rustdocflags incremental " +
		"git-fetch-with-cli offline retry color verbose linker runner index protocol default replace-with directory git branch opt-level debug lto " +
		"codegen-units strip panic split-debuginfo check-revoke cainfo timeout multiplexing"
	goKnown = "GOFLAGS GOPROXY GOPRIVATE GONOPROXY GONOSUMDB GOSUMDB GOTOOLCHAIN GOPATH GOBIN GOMODCACHE GOCACHE GOTMPDIR GOEXPERIMENT GO111MODULE " +
		"GOOS GOARCH GOINSECURE GOVCS GOTELEMETRY CGO_ENABLED CGO_CFLAGS CGO_CXXFLAGS CGO_LDFLAGS CC CXX"
	mavenKnown = "settings localRepository interactiveMode offline pluginGroups pluginGroup mirrors mirror id name url mirrorOf mirrorOfLayouts layout blocked " +
		"profiles profile activation activeByDefault jdk activeProfiles activeProfile repositories repository pluginRepositories pluginRepository " +
		"releases snapshots enabled updatePolicy checksumPolicy"
)

var homeSettings = []settingsFile{
	{".cargo/config.toml", tomlNames, cargoKnown}, {".cargo/config", tomlNames, cargoKnown},
	{".m2/settings.xml", xmlNames, mavenKnown},
	{".m2/toolchains.xml", xmlNames, "toolchains toolchain type provides id version vendor purpose configuration jdkHome"},
	{".gradle/gradle.properties", pairNames, "org.gradle.jvmargs org.gradle.parallel org.gradle.caching org.gradle.daemon org.gradle.configureondemand " +
		"org.gradle.configuration-cache org.gradle.workers.max org.gradle.java.home org.gradle.java.installations.auto-detect " +
		"org.gradle.java.installations.auto-download org.gradle.java.installations.paths org.gradle.warning.mode org.gradle.console " +
		"org.gradle.logging.level org.gradle.vfs.watch org.gradle.priority org.gradle.daemon.idletimeout kotlin.code.style kotlin.daemon.jvmargs " +
		"android.useAndroidX android.enableJetifier"},
	{".gemrc", yamlNames, "gem install update sources backtrace bulk_threshold verbose update_sources benchmark concurrent_downloads"},
	{".yarnrc", wordNames, "registry yarn-offline-mirror yarn-offline-mirror-pruning lastUpdateCheck network-timeout prefix disable-self-update-check"},
	{".yarnrc.yml", yamlNames, "nodeLinker enableGlobalCache globalFolder cacheFolder compressionLevel enableTelemetry enableScripts npmRegistryServer yarnPath nmMode nmHoistingLimits checksumBehavior pnpMode"},
	{".bunfig.toml", tomlNames, "telemetry install exact production optional dev peer frozenLockfile registry globalDir globalBinDir cache dir disable"},
	{".tool-versions", wordNames, "*"},
	{".config/mise/config.toml", tomlNames, "tools.* settings experimental legacy_version_file idiomatic_version_file idiomatic_version_file_enable_tools jobs yes not_found_auto_install auto_install"},
	{".config/uv/uv.toml", tomlNames, "index url name default explicit index-url extra-index-url native-tls system-certs python-preference python-downloads cache-dir link-mode offline compile-bytecode"},
	{".config/pnpm/rc", pairNames, "store-dir registry prefer-offline offline strict-peer-dependencies auto-install-peers node-linker shamefully-hoist package-import-method virtual-store-dir cache-dir state-dir"},
	{".config/go/env", pairNames, goKnown}, {"Library/Application Support/go/env", pairNames, goKnown},
}

var (
	secretWord = regexp.MustCompile(`(?i)token|pass|pwd|secret|credential|auth|key|/t/|//[^\s"'<>]*[@?]|[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}`)
	longWord   = regexp.MustCompile(`[A-Za-z0-9]{20,}`)
	pairLine   = regexp.MustCompile(`^["']?([\w.@:/+-]+?)["']?\s*=\s*(.*)$`)
	wordLine   = regexp.MustCompile(`^([\w./:+-]+)((?:\s+(?:"[^"\s]*"|[\w./:@+-]+))+)$`)
	tomlTable  = regexp.MustCompile(`^\[{1,2}\s*([\w-]+)[^\[\]{}]*\]{1,2}$`)
	tomlValue  = regexp.MustCompile(`^(?:"[^"]*"|'[^']*'|[\w.+-]+|\[[^\[\]{}]*\])\s*(?:#.*)?$`)
)

const maxSettings = 64 << 10

func (s settingsFile) harmless(file string) bool {
	info, err := os.Stat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxSettings {
		return false
	}
	text, err := os.ReadFile(file)
	if err != nil || secretWord.Match(text) || slices.ContainsFunc(longWord.FindAll(text, -1), looksRandom) {
		return false
	}
	names, ok := s.format(text)
	known := strings.Fields(s.known)
	return ok && !slices.ContainsFunc(names, func(name string) bool { return !slices.Contains(known, name) && !slices.Contains(known, "*") })
}

func looksRandom(word []byte) bool {
	return bytes.ContainsAny(word, "0123456789") && bytes.ContainsAny(bytes.ToLower(word), "abcdefghijklmnopqrstuvwxyz")
}

func settingLines(text []byte, name func(line string) ([]string, bool)) ([]string, bool) {
	var out []string
	for line := range strings.Lines(string(text)) {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		names, ok := name(line)
		if !ok {
			return nil, false
		}
		out = append(out, names...)
	}
	return out, true
}

func pairNames(text []byte) ([]string, bool) {
	return settingLines(text, func(line string) ([]string, bool) {
		found := pairLine.FindStringSubmatch(line)
		return found[min(1, len(found)):min(2, len(found))], found != nil && !strings.HasSuffix(line, `\`)
	})
}

func wordNames(text []byte) ([]string, bool) {
	return settingLines(text, func(line string) ([]string, bool) {
		found := wordLine.FindStringSubmatch(line)
		return found[min(1, len(found)):min(2, len(found))], found != nil
	})
}

func tomlNames(text []byte) ([]string, bool) {
	table := ""
	return settingLines(text, func(line string) ([]string, bool) {
		if found := tomlTable.FindStringSubmatch(line); found != nil {
			if table = found[1]; table == "tools" {
				table = "tools.*"
			}
			return []string{table}, true
		}
		found := pairLine.FindStringSubmatch(line)
		if found == nil || !tomlValue.MatchString(found[2]) {
			return nil, false
		}
		if table == "tools.*" {
			return nil, true
		}
		return []string{found[1]}, true
	})
}

func yamlNames(text []byte) ([]string, bool) {
	var root yaml.Node
	if err := yaml.Unmarshal(text, &root); err != nil || len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return nil, false
	}
	var out []string
	for i, node := range root.Content[0].Content {
		switch {
		case i%2 == 0:
			out = append(out, strings.TrimPrefix(node.Value, ":"))
		case node.Kind != yaml.ScalarNode && (node.Kind != yaml.SequenceNode || slices.ContainsFunc(node.Content, func(n *yaml.Node) bool { return n.Kind != yaml.ScalarNode })):
			return nil, false
		}
	}
	return out, true
}

func xmlNames(text []byte) ([]string, bool) {
	var out []string
	for reader := xml.NewDecoder(bytes.NewReader(text)); ; {
		part, err := reader.Token()
		if err != nil {
			return out, errors.Is(err, io.EOF)
		}
		if element, ok := part.(xml.StartElement); ok {
			out = append(out, element.Name.Local)
			for _, a := range element.Attr {
				if a.Name.Space != "xmlns" && a.Name.Local != "xmlns" && a.Name.Local != "schemaLocation" {
					out = append(out, a.Name.Local+"=")
				}
			}
		}
	}
}

var (
	signInNames   = []string{"pip.conf", "pip.ini", "npmrc", ".npmrc", ".pypirc", ".netrc", "_netrc", ".condarc", "condarc"}
	packageStores = []string{"node_modules", "site-packages", "dist-packages", "_cacache", "content-v2", "archive-v0", "pkgs", "registry", "__pycache__", ".git"}
)

const signInDepth = 5

func SignIns(place string) ([]string, error) {
	root, err := Resolve(place)
	if err != nil || root == "/nix/store" {
		return nil, err
	}
	var out []string
	add := func(path string) {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			out = append(out, path)
		}
	}
	err = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		switch {
		case errors.Is(err, fs.ErrPermission), errors.Is(err, fs.ErrNotExist):
			return nil
		case err != nil:
			return err
		case path == root:
			return nil
		case !entry.IsDir():
			if slices.Contains(signInNames, strings.ToLower(entry.Name())) {
				add(path)
			}
			return nil
		case slices.Contains(packageStores, entry.Name()):
			add(filepath.Join(path, "npm", "npmrc"))
			return filepath.SkipDir
		}
		if below, _ := filepath.Rel(root, path); strings.Count(below, string(filepath.Separator)) >= signInDepth {
			return filepath.SkipDir
		}
		return nil
	})
	return out, err
}
