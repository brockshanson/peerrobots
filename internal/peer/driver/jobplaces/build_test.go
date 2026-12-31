package jobplaces

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func buildWorld(t *testing.T) (home, checkout string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home = filepath.Join(root, "home")
	checkout = filepath.Join(home, "work", "app")
	if err := os.MkdirAll(checkout, 0o755); err != nil {
		t.Fatal(err)
	}
	return home, checkout
}

func put(t *testing.T, path, text string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func link(t *testing.T, to, at string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs links")
	}
	if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(to, at); err != nil {
		t.Fatal(err)
	}
}

func opensPath(open []string, path string) bool {
	return slices.ContainsFunc(open, func(dir string) bool { return Within(path, dir) })
}

func TestBuildOpensToolsAndCachesButNoSignIn(t *testing.T) {
	home, checkout := buildWorld(t)
	getenv := func(name string) string {
		return map[string]string{"HOME": home, "USERPROFILE": home, "PATH": filepath.Join(home, ".tools", "bin")}[name]
	}
	open := []string{
		".cargo/registry/x", ".rustup/toolchains/x", ".m2/repository/x", ".npm/_cacache/x", ".local/share/uv/python/x", ".gradle/caches/x",
		".tools/bin/x", "sdk/go1.26.0/bin/go", "work/app/node_modules/x", "work/app/.venv/x", "work/app/vendor/bundle/x",
	}
	closed := []string{
		".cargo/credentials.toml", ".cargo/credentials", ".cargo/config.toml", ".m2/settings.xml", ".m2/settings-security.xml", ".npmrc", ".npm/_logs/x",
		".local/share/uv/credentials/x", ".local/share/keyrings/x", ".gradle/gradle.properties", ".gem/credentials", ".bundle/config", ".hex/hex.config",
		".ivy2/.credentials", ".sbt/1.0/credentials", ".dotnet/corefx/x", ".nuget/NuGet/NuGet.Config", ".pub-cache/credentials.json", ".pypirc",
		".ssh/id", ".config/gh/hosts.yml", ".docker/config.json", ".codex/auth.json", ".conda/.condarc", ".tools/token", "notes",
		"work/app/.env", "work/app/target/classes/application.yml", "work/app/vendor/x", "work/app/src/x", "work/other/x", "sdk/notes", ".condarc", ".yarnrc.yml",
	}
	for _, name := range slices.Concat(open, closed) {
		put(t, filepath.Join(home, name), "password = x")
	}
	for name, text := range map[string]string{".cargo/config": "[build]\njobs = 4\n", ".gemrc": "gem: --no-document\n"} {
		put(t, filepath.Join(home, name), text)
		open = append(open, name)
	}
	for _, platform := range []string{"linux", "darwin"} {
		got := Build(getenv, platform, checkout, "")
		for _, name := range open {
			if !opensPath(got, filepath.Join(home, name)) {
				t.Errorf("%s: %s is closed", platform, name)
			}
		}
		for _, name := range closed {
			if opensPath(got, filepath.Join(home, name)) {
				t.Errorf("%s: %s is open", platform, name)
			}
		}
	}
}

func TestBuildFollowsTheUsersLinksAndNoneFromTheCheckout(t *testing.T) {
	home, checkout := buildWorld(t)
	elsewhere := filepath.Join(filepath.Dir(home), "data", "cargo")
	put(t, filepath.Join(elsewhere, "x"), "")
	link(t, elsewhere, filepath.Join(home, ".cargo", "registry"))
	link(t, home, filepath.Join(home, ".nvm"))
	documents := filepath.Join(home, "documents")
	put(t, filepath.Join(documents, "bundle", "x"), "")
	link(t, documents, filepath.Join(checkout, "node_modules"))
	link(t, documents, filepath.Join(checkout, "vendor"))
	venv := filepath.Join(home, "envs", "one")
	put(t, filepath.Join(venv, "pyvenv.cfg"), "")
	put(t, filepath.Join(venv, "bin", "python"), "")
	put(t, filepath.Join(venv, "lib", "x"), "")
	put(t, filepath.Join(venv, ".env"), "")
	path := strings.Join([]string{"bin", "/", home, checkout, filepath.Join(venv, "bin")}, string(filepath.ListSeparator))
	got := Build(func(name string) string { return map[string]string{"HOME": home, "PATH": path}[name] }, "linux", checkout, "")
	for _, want := range []string{elsewhere, filepath.Join(home, ".cargo", "registry"), filepath.Join(venv, "bin"), filepath.Join(venv, "lib"), filepath.Join(venv, "pyvenv.cfg")} {
		if !slices.Contains(got, want) {
			t.Errorf("%s is closed: %q", want, got)
		}
	}
	for _, closed := range []string{filepath.Join(venv, ".env"), filepath.Join(checkout, "node_modules", "bundle"), filepath.Join(checkout, "vendor", "bundle"), filepath.Join(documents, "bundle", "x"), filepath.Join(home, "x"), filepath.Join(checkout, "x")} {
		if opensPath(got, closed) {
			t.Errorf("%s is open: %q", closed, got)
		}
	}
}

func TestBuildOpensOnlyTheStoresInsideTheProject(t *testing.T) {
	home, checkout := buildWorld(t)
	first, second := filepath.Join(home, "a", ".git", "objects"), filepath.Join(home, "b", ".git", "objects")
	git := filepath.Join(checkout, ".git")
	put(t, filepath.Join(git, "objects", "info", "alternates"), "# a comment\n"+first+"\n"+filepath.Join(home, "work")+"\n")
	put(t, filepath.Join(first, "info", "alternates"), "../../../b/.git/objects\n"+filepath.Join(git, "objects")+"\n")
	put(t, filepath.Join(second, "info", "alternates"), first+"\n")
	got := Build(func(name string) string { return map[string]string{"HOME": home}[name] }, "linux", checkout, git)
	if stores := Alternates(git); !slices.Equal(stores, []string{first, second}) {
		t.Errorf("borrows from %q", stores)
	}
	for _, closed := range []string{first, second, filepath.Join(home, "a", ".git", "config"), filepath.Join(home, "work", "x")} {
		if opensPath(got, closed) {
			t.Errorf("%s is open", closed)
		}
	}
}
