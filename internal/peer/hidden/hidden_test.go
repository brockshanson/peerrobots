package hidden

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/role"
)

func realTemp(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("hidden_windows_test.go covers Windows")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func world(t *testing.T, policy string, env map[string]string) (string, func(string) string) {
	t.Helper()
	home := realTemp(t)
	privateHomes = func() (string, error) { return os.TempDir(), nil }
	linux := machineWide["linux"]
	machineWide["linux"] = []string{home + "/etc/pip.conf"}
	t.Cleanup(func() { machineWide["linux"], privateHomes = linux, PrivateHomes })
	vars := map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "cfg")}
	for k, v := range env {
		vars[k] = v
	}
	getenv := func(k string) string { return vars[k] }
	if policy != "" {
		dir, err := role.Dir(getenv)
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(dir, "policy.yaml"), policy)
	}
	return home, getenv
}

func TestBuiltInListCoversEachKindOfPlace(t *testing.T) {
	home, getenv := world(t, "", map[string]string{"CODEX_HOME": "/elsewhere/codex", "KUBECONFIG": "/k/one:/k/two", "GH_CONFIG_DIR": "relative", "CARGO_HOME": "/elsewhere/cargo"})
	files, err := Load(getenv, "darwin")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		home + "/.ssh", home + "/.aws", home + "/.config/gcloud", home + "/.config/gh", home + "/.azure", home + "/.kube", home + "/.docker",
		home + "/.gnupg", home + "/.netrc", home + "/.npmrc", home + "/.git-credentials", home + "/Library/Keychains",
		home + "/Library/Application Support/Google/Chrome", home + "/.codex/auth.json", home + "/.claude/.credentials.json",
		home + "/.copilot/config.json", home + "/.gemini/antigravity-unified-session", "/elsewhere/codex/auth.json", "/k/one", "/k/two",
		home + "/.cargo/credentials.toml", home + "/.cargo/credentials", "/elsewhere/cargo/credentials.toml", "/elsewhere/cargo/credentials",
		home + "/.pypirc", home + "/.config/pip/pip.conf", home + "/.pip/pip.conf", home + "/Library/Application Support/pip/pip.conf",
	} {
		if !slices.Contains(files.Paths, want) {
			t.Errorf("not hidden: %s", want)
		}
	}
	for _, p := range files.Paths {
		if !filepath.IsAbs(p) || p == home+"/.codex" || p == home+"/.claude" || p == home+"/.cargo" || p == "/elsewhere/cargo" {
			t.Errorf("hides %q", p)
		}
	}
	linux, err := Load(getenv, "linux")
	if err != nil || len(linux.Paths) != 0 {
		t.Fatalf("linux lists places that do not exist: %v, %v", linux.Paths, err)
	}
	write(t, home+"/.mozilla/x", "")
	if linux, _ = Load(getenv, "linux"); !slices.Equal(linux.Paths, []string{home + "/.mozilla"}) {
		t.Fatalf("linux = %v", linux.Paths)
	}
}

func TestPipsMachineWideFilesAreHidden(t *testing.T) {
	for goos, want := range map[string][]string{
		"darwin": {"/Library/Application Support/pip/pip.conf", "/opt/homebrew/share/pip/pip.conf", "/usr/local/share/pip/pip.conf"},
		"linux":  {"/etc/pip.conf", "/etc/xdg/pip/pip.conf"},
	} {
		listed := places("/h", goos, func(string) string { return "" })
		for _, p := range want {
			if !slices.Contains(listed, p) {
				t.Errorf("%s: not hidden: %s", goos, p)
			}
		}
	}
	shared := t.TempDir()
	windows := func() []string {
		return places("/h", "windows", func(k string) string { return map[string]string{"ProgramData": shared}[k] })
	}
	file := filepath.Join(shared, "pip", "pip.ini")
	if slices.Contains(windows(), file) {
		t.Error("Windows lists a machine-wide file that is not there")
	}
	write(t, file, "")
	if !slices.Contains(windows(), file) {
		t.Errorf("not hidden: %s", file)
	}
	home, getenv := world(t, "", nil)
	write(t, home+"/etc/pip.conf", "")
	if files, err := Load(getenv, "linux"); err != nil || !slices.Equal(files.Paths, []string{home + "/etc/pip.conf"}) {
		t.Errorf("an existing file on Linux: %v, %v", files.Paths, err)
	}
}

func TestALinkedPlaceIsHiddenWhereItReallyIs(t *testing.T) {
	home, getenv := world(t, "", nil)
	write(t, home+"/dotfiles/ssh/id", "")
	if err := os.Symlink(home+"/dotfiles/ssh", home+"/.ssh"); err != nil {
		t.Fatal(err)
	}
	mac, err := Load(getenv, "darwin")
	if err != nil || !slices.Contains(mac.Paths, home+"/.ssh") || !slices.Contains(mac.Paths, home+"/dotfiles/ssh") {
		t.Fatalf("macOS = %v, %v", mac.Paths, err)
	}
	linux, _ := Load(getenv, "linux")
	if !slices.Equal(linux.Paths, []string{home + "/dotfiles/ssh"}) {
		t.Fatalf("linux = %v", linux.Paths)
	}
	if got := mac.Holds(home + "/.ssh/deeper"); got == "" {
		t.Error("a folder reached through the link counts as outside")
	}
	if got := mac.Holds(home + "/.sshx"); got != "" {
		t.Errorf("%s holds a sibling", got)
	}
}

func TestPolicyAddsAndOpensPlaces(t *testing.T) {
	limits := "read: anything\nwrite: worktree\nweb: off\nnet: none\nservices: none\nledger: write\nsecrets: none\n"
	for _, text := range []string{"hidden: {also: [~/keys, /opt/k], open: [~/.aws]}\n", limits + "hidden:\n  also: [~/keys, /opt/k]\n  open: [~/.aws/]\n"} {
		home, getenv := world(t, text, map[string]string{"AWS_CONFIG_FILE": ""})
		files, err := Load(getenv, "darwin")
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Contains(files.Paths, home+"/keys") || !slices.Contains(files.Paths, "/opt/k") || slices.Contains(files.Paths, home+"/.aws") || !slices.Contains(files.Paths, home+"/.ssh") {
			t.Errorf("%q: %v", text, files.Paths)
		}
		if len(files.Also) != 2 || len(files.Opened) != 1 {
			t.Errorf("%q: also %v, opened %v", text, files.Also, files.Opened)
		}
	}
	home := realTemp(t)
	getenv := func(k string) string {
		return map[string]string{"HOME": home, "XDG_CONFIG_HOME": home + "/cfg", "AWS_SHARED_CREDENTIALS_FILE": home + "/.aws/credentials"}[k]
	}
	dir, _ := role.Dir(getenv)
	write(t, filepath.Join(dir, "policy.yaml"), "hidden: {open: [~/.aws]}\n")
	if files, err := Load(getenv, "darwin"); err != nil || slices.ContainsFunc(files.Paths, func(p string) bool { return strings.Contains(p, ".aws") }) {
		t.Errorf("opening a folder left a file in it hidden: %v, %v", files.Paths, err)
	}
	write(t, filepath.Join(dir, "policy.yaml"), "hidden: {open: [~/.aws/credentials]}\n")
	if _, err := Load(getenv, "darwin"); err == nil || !strings.Contains(err.Error(), "peer hides whole") {
		t.Errorf("opening a file whose folder stays hidden: %v", err)
	}
}

func TestPolicyThatCannotBeAppliedIsAnError(t *testing.T) {
	for text, want := range map[string]string{
		"hidden: {open: [~/projects]}\n":    "not a place peer hides",
		"hidden: {open: [~/.ssh/config]}\n": "peer hides whole",
		"hidden: {also: [keys]}\n":          "must start with",
		"hidden: {also: [\"~/\"]}\n":        "whole home folder",
		"hidden: {also: [/]}\n":             "whole home folder",
		"hidden: {also: ~/keys}\n":          "list of paths",
		"hidden: {closed: [~/keys]}\n":      "use also or open",
		"hidden: {}\n":                      "limits not stated",
		"hidden: {also: [[a]]}\n":           "plain text",
	} {
		_, getenv := world(t, text, nil)
		_, err := Load(getenv, "darwin")
		var load *role.LoadError
		if !errors.As(err, &load) || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want a load error with %q", text, err, want)
		}
	}
}

func TestAnUnusualNameKeepsItsRule(t *testing.T) {
	_, getenv := world(t, "hidden: {also: [\"~/k(1)[a]{b}*?\"]}\n", nil)
	files, err := Load(getenv, "darwin")
	if err != nil || len(files.Paths) == 0 {
		t.Fatalf("the list did not load: %v", err)
	}
	rules, err := files.Rules("")
	if runtime.GOOS == "windows" {
		if err == nil || !strings.Contains(err.Error(), "k(1)") || rules != nil {
			t.Errorf("rules %v, err %v", rules, err)
		}
	} else if err != nil || !slices.ContainsFunc(rules, func(r string) bool {
		return strings.HasSuffix(r, "/k(1)[a]{b}*?") && strings.HasSuffix(Pattern(r), "/k?1??a??b???")
	}) {
		t.Errorf("rules %q, err %v", rules, err)
	}
	files.Paths = append(files.Paths, "/a\nb")
	if rules, err := files.Rules(""); err == nil || !strings.Contains(err.Error(), "hidden.open") || rules != nil {
		t.Errorf("a name with a line break: %v, %v", rules, err)
	}
}

func TestSettingsBesideInstalledToolsAreHidden(t *testing.T) {
	home, getenv := world(t, "", nil)
	nvm, linked, odd := home+"/.nvm/versions/node/v1", home+"/tools", home+"/x(86)"
	for _, program := range []string{nvm + "/bin/node", nvm + "/python.exe", nvm + "/node.exe", home + "/venv/Scripts/python.exe", odd + "/bin/node"} {
		write(t, program, "")
	}
	write(t, linked+"/bin/python3", "")
	if err := os.Symlink(nvm+"/bin/node", linked+"/bin/node"); err != nil {
		t.Fatal(err)
	}
	with := func(vars map[string]string) func(string) string {
		return func(k string) string {
			if v, ok := vars[k]; ok {
				return v
			}
			return getenv(k)
		}
	}
	path := "relative:" + linked + "/bin:" + odd + "/bin"
	settings := []string{nvm + "/etc/npmrc", linked + "/etc/npmrc", linked + "/pip.conf"}
	for name, tc := range map[string]struct {
		goos       string
		vars       map[string]string
		want, miss []string
	}{
		"mac":     {"darwin", map[string]string{"PATH": path}, settings, []string{odd + "/etc/npmrc", nvm + "/bin/etc/npmrc", nvm}},
		"windows": {"windows", map[string]string{"PATH": nvm + ":" + home + "/venv/Scripts", "APPDATA": "/r", "USERPROFILE": home}, []string{home + "/venv/pip.ini", nvm + "/etc/npmrc", nvm + "/pip.ini", home + "/pip/pip.ini", "/r/pip/pip.ini", "/r/npm/etc/npmrc", home + "/AppData/Roaming/npm/etc/npmrc"}, []string{nvm + "/pip.conf"}},
		"named": {"darwin", map[string]string{"NPM_CONFIG_GLOBALCONFIG": "/n/a", "npm_config_globalconfig": "/n/b", "npm_config_userconfig": "/n/c", "PIP_CONFIG_FILE": os.DevNull},
			[]string{"/n/a", "/n/b", "/n/c"}, []string{os.DevNull}},
	} {
		files, err := Load(with(tc.vars), tc.goos)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range tc.want {
			if !slices.Contains(files.Paths, p) {
				t.Errorf("%s: not hidden: %s", name, p)
			}
		}
		for _, p := range tc.miss {
			if slices.Contains(files.Paths, p) {
				t.Errorf("%s: hides %s", name, p)
			}
		}
		if _, err := files.Rules(""); err != nil {
			t.Errorf("%s: a file that is not there stops the seat: %v", name, err)
		}
	}
	write(t, nvm+"/etc/npmrc", "//registry.example.invalid/:_authToken=made-up")
	if files, err := Load(with(map[string]string{"PATH": path}), "linux"); err != nil || !slices.Equal(files.Paths, []string{nvm + "/etc/npmrc"}) {
		t.Errorf("linux = %v, %v", files.Paths, err)
	}
}
