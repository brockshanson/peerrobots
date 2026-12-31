package jobplaces

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// No entry may hold a sign-in, so only parts of ~/.cargo, ~/.m2 and the like are here.
var homeTools = []string{
	".local/bin", ".local/lib", ".local/share/fnm", ".local/share/mise/installs", ".local/share/mise/shims",
	".local/share/pipx", ".local/pipx", ".local/share/pnpm", ".local/share/uv/python", ".local/share/uv/tools", ".local/share/gem/ruby",
	".nvm", ".fnm", ".nodenv", ".volta/bin", ".volta/tools", ".bun/bin", ".bun/install", ".deno/bin",
	".npm/_cacache", ".npm-global", ".cache/node/corepack", ".cache/yarn", ".yarn/berry/cache", ".cache/deno",
	".cache/ms-playwright", ".cache/puppeteer", ".cache/Cypress",
	".pyenv", ".rye/py", ".rye/shims", ".rye/tools", ".cache/pip", ".cache/uv", ".cache/pypoetry", ".conda/envs", ".conda/pkgs",
	".cargo/bin", ".cargo/registry", ".cargo/git", ".rustup",
	".asdf", ".rbenv", ".rvm", ".gem/ruby", ".bundle/cache", "go/bin", ".goenv",
	".sdkman/candidates", ".jenv", ".m2/repository", ".m2/wrapper", ".gradle/caches", ".gradle/wrapper",
	".ivy2/cache", ".sbt/boot", ".cache/coursier", ".ghcup", ".cabal/packages", ".elan/toolchains", ".mix/archives", ".hex/packages",
	".dotnet/sdk", ".dotnet/shared", ".dotnet/host", ".dotnet/packs", ".dotnet/tools", ".dotnet/dotnet", ".nuget/packages",
	".cache/composer", ".pub-cache/hosted", "flutter", "Android/Sdk",
}

var homeToolsOn = map[string][]string{
	"darwin": {
		"Library/pnpm", "Library/Python", "Library/Android/sdk", "Library/Application Support/fnm", "Library/Application Support/Coursier",
		"Library/Caches/pip", "Library/Caches/uv", "Library/Caches/pypoetry", "Library/Caches/Yarn", "Library/Caches/deno", "Library/Caches/pnpm",
		"Library/Caches/ms-playwright", "Library/Caches/Cypress", "Library/Caches/CocoaPods", "Library/Caches/Coursier", "Library/Caches/composer",
	},
	"windows": {
		"scoop/apps", "scoop/shims", "AppData/Local/Programs", "AppData/Roaming/npm", "AppData/Local/npm-cache/_cacache", "AppData/Local/pnpm",
		"AppData/Roaming/nvm", "AppData/Roaming/fnm", "AppData/Local/Volta/bin", "AppData/Local/Volta/tools", "AppData/Roaming/uv/python", "AppData/Roaming/uv/tools",
		"AppData/Local/uv/cache", "AppData/Local/pip/cache", "AppData/Local/Yarn/Cache", "AppData/Local/NuGet/v3-cache", "AppData/Local/ms-playwright",
	},
}

// python -m venv can turn a whole project into an environment, so only these open.
var venvParts = []string{"pyvenv.cfg", "lib", "lib64", "include", "share"}

var condaHomes = []string{"miniconda3", "miniforge3", "mambaforge", "anaconda3", "micromamba"}

const linuxbrew = "/home/linuxbrew/.linuxbrew"

var machineTools = map[string][]string{
	"linux": {"/opt", "/nix/store", "/snap", "/usr/local", "/usr/lib/jvm", linuxbrew + "/Cellar", linuxbrew + "/opt", linuxbrew + "/bin",
		linuxbrew + "/lib", linuxbrew + "/include", linuxbrew + "/share"},
	"darwin": {"/nix/store", "/Library/Java", "/Library/Frameworks", "/Library/TeX", "/usr/local/bin", "/usr/local/lib", "/usr/local/include", "/usr/local/share",
		"/usr/local/Cellar", "/usr/local/opt", "/usr/local/go", "/opt/local/bin", "/opt/local/lib", "/opt/local/libexec", "/opt/local/include", "/opt/local/share"},
}

var installed = []string{"node_modules", ".venv", "venv", "vendor/bundle"}

func Build(getenv func(string) string, platform, checkout, gitDir string) []string {
	var out []string
	add := func(places ...string) {
		for _, place := range places {
			out = append(out, Openable(place, homeOf(getenv, platform), checkout)...)
		}
	}
	add(machineTools[platform]...)
	if home := homeOf(getenv, platform); home != "" {
		for _, name := range slices.Concat(homeTools, homeToolsOn[platform]) {
			add(filepath.Join(home, filepath.FromSlash(name)))
		}
		for _, settings := range homeSettings {
			if file := filepath.Join(home, filepath.FromSlash(settings.path)); settings.harmless(file) {
				add(file)
			}
		}
		sdks, _ := filepath.Glob(filepath.Join(home, "sdk", "go*"))
		add(sdks...)
		for _, conda := range condaHomes {
			for _, name := range []string{"bin", "condabin", "conda-meta", "envs", "etc", "include", "lib", "pkgs", "share", "ssl"} {
				add(filepath.Join(home, conda, name))
			}
		}
	}
	if platform == "windows" {
		if shared := getenv("ProgramData"); filepath.IsAbs(shared) {
			add(filepath.Join(shared, "chocolatey"))
		}
	}
	for _, dir := range filepath.SplitList(getenv("PATH")) {
		if !filepath.IsAbs(dir) {
			continue
		}
		add(dir)
		if platform == "linux" && filepath.Base(dir) == "bin" && strings.HasPrefix(dir, "/opt/") {
			add(filepath.Dir(dir))
		}
		if venv := filepath.Dir(dir); len(Existing([]string{filepath.Join(venv, "pyvenv.cfg")})) > 0 {
			for _, name := range venvParts {
				add(filepath.Join(venv, name))
			}
		}
	}
	for _, name := range installed {
		out = append(out, ownFolder(checkout, name)...)
	}
	if root, err := Resolve(checkout); err == nil && checkout != "" {
		for _, store := range Alternates(gitDir) {
			if real, err := Resolve(store); err == nil && Within(real, root) {
				out = append(out, store)
			}
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

func homeOf(getenv func(string) string, platform string) string {
	if platform == "windows" {
		return getenv("USERPROFILE")
	}
	return getenv("HOME")
}

// Openable returns nothing for a place that is missing, or holds home or checkout.
func Openable(place, home, checkout string) []string {
	real, err := Resolve(place)
	if err != nil || os.IsPathSeparator(real[len(real)-1]) {
		return nil
	}
	for _, whole := range []string{home, checkout} {
		if whole == "" {
			continue
		}
		if whole, err := Resolve(whole); err != nil || Within(whole, real) {
			return nil
		}
	}
	return slices.Compact([]string{filepath.Clean(place), real})
}

func Within(path, dir string) bool {
	below, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(below)
}

// A commit can hold a link named node_modules, so a link here opens nothing.
func ownFolder(checkout, name string) []string {
	root, err := Resolve(checkout)
	if checkout == "" || err != nil {
		return nil
	}
	want := filepath.Join(root, filepath.FromSlash(name))
	if real, err := Resolve(want); err != nil || !Within(real, want) {
		return nil
	}
	return []string{want}
}

func Alternates(gitDir string) []string {
	if gitDir == "" {
		return nil
	}
	stores, _ := Stores(filepath.Join(gitDir, "objects"))
	return slices.DeleteFunc(stores, func(store string) bool { return filepath.Base(store) != "objects" })
}

const maxStores = 16

func Stores(objects string) ([]string, error) {
	own, _ := Resolve(objects)
	var out []string
	for next := []string{objects}; len(next) > 0; next = next[1:] {
		text, err := os.ReadFile(filepath.Join(next[0], "info", "alternates"))
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return out, fmt.Errorf("read which objects it borrows: %w", err)
		}
		for line := range strings.Lines(string(text)) {
			store, err := storeNamed(strings.TrimSuffix(line, "\n"))
			if err != nil {
				return out, err
			}
			if store == "" {
				continue
			}
			if !filepath.IsAbs(store) {
				base, err := Resolve(next[0])
				if err != nil {
					return out, fmt.Errorf("find the objects it borrows: %w", err)
				}
				store = filepath.Join(base, store)
			}
			real, err := Resolve(store)
			if errors.Is(err, fs.ErrNotExist) || real == own || slices.Contains(out, real) {
				continue
			}
			if err != nil {
				return out, fmt.Errorf("find the objects it borrows: %w", err)
			}
			if len(out) == maxStores {
				return out, fmt.Errorf("it borrows objects from more than %d places", maxStores)
			}
			out, next = append(out, real), append(next, real)
		}
	}
	return out, nil
}

func storeNamed(line string) (string, error) {
	if strings.HasPrefix(line, "#") {
		return "", nil
	}
	path := filepath.FromSlash(line)
	parts := strings.Split(path, string(filepath.Separator))
	if named := slices.IndexFunc(parts, func(part string) bool { return part != ".." }); strings.HasPrefix(line, `"`) || slices.Contains(parts[max(named, 0):], "..") {
		return "", fmt.Errorf("it borrows objects from %q, and peer reads only plain paths there", line)
	}
	return path, nil
}
