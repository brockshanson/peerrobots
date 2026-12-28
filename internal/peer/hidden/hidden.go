// Package hidden lists the credential files peer keeps from every seat.
//
// The list is closed and built in, and the hidden section of policy.yaml adds
// places or opens one. A place is hidden with everything under it, because no
// seat's CLI can reopen part of a folder it denies. Seat sign-ins are listed as
// files, since other tools keep worktrees in the same folders.
package hidden

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/authloc"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/role"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
)

// Files is what one launch hides.
type Files struct {
	// Paths holds every spelling to deny, absolute and sorted. On Linux it
	// holds only places that exist, by their real path: one missing path makes
	// Copilot's sandbox refuse to start (measured, 1.0.121).
	Paths []string
	// Also is what the operator added. A seat that cannot hide files must
	// refuse to start while it is not empty.
	Also []string
	// Opened is what the operator opened.
	Opened []string
	copies []string
	covers []Cover
	named  []string
}

// Source returns the current list. It is read again for every turn, so a
// nudge follows the policy as it stands.
type Source func() (Files, error)

// Get is the list, or an empty one from a nil Source.
func (s Source) Get() (Files, error) {
	if s == nil {
		return Files{}, nil
	}
	return s()
}

// From is the Source for this machine.
func From(getenv func(string) string) Source {
	return func() (Files, error) { return Load(getenv, runtime.GOOS) }
}

var inHome = []string{
	".ssh", ".aws", ".config/gcloud", ".config/gh", ".azure", ".kube", ".docker", ".gnupg",
	".netrc", ".npmrc", ".git-credentials", ".config/git/credentials",
	".cargo/credentials.toml", ".cargo/credentials", ".pypirc", ".config/pip/pip.conf", ".pip/pip.conf",
}

var inHomeOn = map[string][]string{
	"darwin": {
		"Library/Application Support/pip/pip.conf",
		"Library/Keychains", "Library/Cookies", "Library/Safari", "Library/Containers/com.apple.Safari",
		"Library/Application Support/Google/Chrome", "Library/Application Support/Chromium",
		"Library/Application Support/Firefox", "Library/Application Support/Microsoft Edge",
		"Library/Application Support/BraveSoftware", "Library/Application Support/Arc",
		"Library/Application Support/Vivaldi", "Library/Application Support/com.operasoftware.Opera",
	},
	"linux": {
		".local/share/keyrings", ".local/share/kwalletd", ".mozilla", ".config/google-chrome", ".config/chromium",
		".config/microsoft-edge", ".config/BraveSoftware", ".config/vivaldi", ".config/opera",
		"snap/firefox", "snap/chromium", ".var/app/org.mozilla.firefox", ".var/app/com.google.Chrome",
	},
	"windows": {
		"_netrc", "pip/pip.ini",
	},
}

var machineWide = map[string][]string{
	"darwin": {"/Library/Application Support/pip/pip.conf", "/opt/homebrew/share/pip/pip.conf", "/usr/local/share/pip/pip.conf"},
	"linux":  {"/etc/pip.conf", "/etc/xdg/pip/pip.conf"},
}

var inAppData = []struct {
	env, usual string
	names      []string
}{
	{"APPDATA", "AppData/Roaming", []string{
		"gcloud", "GitHub CLI", "gnupg", "Mozilla/Firefox", "Opera Software",
		"Microsoft/Credentials", "Microsoft/Protect", "Microsoft/Vault", "npm/etc/npmrc", "pip/pip.ini",
	}},
	{"LOCALAPPDATA", "AppData/Local", []string{
		"Google/Chrome", "Chromium", "Microsoft/Edge", "BraveSoftware", "Vivaldi",
		"Microsoft/Credentials", "Microsoft/Vault",
	}},
}

var inEnv = []struct{ name, file string }{
	{"AWS_SHARED_CREDENTIALS_FILE", ""}, {"AWS_CONFIG_FILE", ""}, {"CLOUDSDK_CONFIG", ""}, {"GH_CONFIG_DIR", ""},
	{"AZURE_CONFIG_DIR", ""}, {"DOCKER_CONFIG", ""}, {"GNUPGHOME", ""}, {"NETRC", ""}, {"NPM_CONFIG_USERCONFIG", ""},
	{"npm_config_userconfig", ""}, {"NPM_CONFIG_GLOBALCONFIG", ""}, {"npm_config_globalconfig", ""}, {"PIP_CONFIG_FILE", ""},
	{"CARGO_HOME", "credentials.toml"}, {"CARGO_HOME", "credentials"},
	{"CODEX_HOME", "auth.json"}, {"CLAUDE_CONFIG_DIR", ".credentials.json"}, {"COPILOT_HOME", "config.json"},
}

var besideTools = []struct {
	program, file string
	onWindows     []string
}{
	{"node", "../etc/npmrc", []string{"etc/npmrc"}},
	{"python3", "../pip.conf", []string{"pip.ini", "../pip.ini"}}, {"python", "../pip.conf", []string{"pip.ini", "../pip.ini"}},
}

func toolSettings(goos string, getenv func(string) string) []string {
	var out []string
	for _, dir := range filepath.SplitList(getenv("PATH")) {
		if !filepath.IsAbs(dir) {
			continue
		}
		for _, tool := range besideTools {
			program, files := tool.program, []string{tool.file}
			if goos == "windows" {
				program, files = program+".exe", tool.onWindows
			}
			program = filepath.Join(dir, program)
			real, err := seatfile.RealPath(program)
			if err != nil {
				continue
			}
			for _, p := range []string{program, real} {
				for _, file := range files {
					settings := filepath.Join(filepath.Dir(p), filepath.FromSlash(file))
					if _, err := os.Lstat(settings); err == nil || !strings.ContainsAny(filepath.ToSlash(settings), UnsafeCharacters) {
						out = append(out, settings)
					}
				}
			}
		}
	}
	return out
}

func places(home, goos string, getenv func(string) string) []string {
	rel := append(slices.Clone(inHome), inHomeOn[goos]...)
	for _, row := range authloc.Rows() {
		for _, l := range row.Locations {
			if l.Kind == authloc.File && (row.Platform == goos || row.Seat != authloc.SeatGemini) {
				rel = append(rel, l.Path)
			}
		}
	}
	out := slices.Clone(machineWide[goos])
	for _, r := range rel {
		out = append(out, filepath.Join(home, filepath.FromSlash(r)))
	}
	if goos == "windows" {
		shared := filepath.Join(getenv("ProgramData"), "pip", "pip.ini")
		if _, err := os.Lstat(shared); err == nil && filepath.IsAbs(shared) {
			out = append(out, shared)
		}
		for _, base := range inAppData {
			dirs := []string{filepath.Join(home, filepath.FromSlash(base.usual))}
			if v := getenv(base.env); filepath.IsAbs(v) {
				dirs = append(dirs, v)
			}
			for _, dir := range dirs {
				for _, name := range base.names {
					out = append(out, filepath.Join(dir, filepath.FromSlash(name)))
				}
			}
		}
	}
	out = append(out, toolSettings(goos, getenv)...)
	for _, e := range inEnv {
		if v := getenv(e.name); filepath.IsAbs(v) && v != os.DevNull {
			out = append(out, filepath.Join(v, e.file))
		}
	}
	for _, v := range filepath.SplitList(getenv("KUBECONFIG")) {
		if filepath.IsAbs(v) {
			out = append(out, filepath.Clean(v))
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// Load reads the policy and returns the list for one operating system. A
// setting that names no usable path is a role.LoadError.
func Load(getenv func(string) string, goos string) (Files, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	home := getenv("HOME")
	if goos == "windows" {
		// Git Bash sets HOME to a path that Windows programs do not use.
		home = getenv("USERPROFILE")
	}
	if home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return Files{}, fmt.Errorf("find the home folder whose credentials peer hides: %w", err)
		}
		home = h
	}
	dir, err := role.Dir(getenv)
	if err != nil {
		return Files{}, err
	}
	policy, file, err := role.LoadHidden(dir)
	if err != nil {
		return Files{}, err
	}
	fail := func(setting, path, why string) (Files, error) {
		return Files{}, &role.LoadError{Path: file, Err: fmt.Errorf("hidden.%s: %q %s", setting, path, why)}
	}
	list := places(home, goos, getenv)
	var out Files
	for _, p := range policy.Also {
		full, err := expand(p, home)
		if err != nil {
			return fail("also", p, err.Error())
		}
		if within(home, full) {
			return fail("also", p, "holds your whole home folder; name something inside it")
		}
		list = append(list, full)
		out.Also = append(out.Also, p)
		out.named = append(append(out.named, full), spellings(full, "")...)
	}
	for _, p := range policy.Open {
		full, err := expand(p, home)
		if err != nil {
			return fail("open", p, err.Error())
		}
		for _, l := range list {
			if !same(l, full) && within(full, l) {
				return fail("open", p, "is inside "+l+", which peer hides whole; open that instead")
			}
		}
		if !slices.ContainsFunc(list, func(l string) bool { return same(l, full) }) {
			return fail("open", p, "is not a place peer hides")
		}
		list = slices.DeleteFunc(list, func(l string) bool { return within(l, full) })
		out.Opened = append(out.Opened, p)
	}
	if goos == "linux" {
		out.covers = coversFor(list, home, getenv)
	}
	made, err := copies(home, goos, getenv)
	if err != nil {
		return Files{}, err
	}
	for _, l := range made {
		out.copies = append(out.copies, spellings(l, goos)...)
	}
	out.Paths = append(out.Paths, out.copies...)
	for _, l := range list {
		for _, p := range spellings(l, goos) {
			out.Paths = append(out.Paths, p)
		}
	}
	slices.Sort(out.Paths)
	out.Paths = slices.Compact(out.Paths)
	return out, nil
}

const UnsafeCharacters = "()[]{}*?!\"\\\n\r"

// Rules returns the paths for a seat whose settings write them as patterns,
// or an error when one holds a character that the seat misreads. They use /
// on Windows too, where a \\ rule for Claude matches nothing (measured, 2.1.345).
func (f Files) Rules(misread string) ([]string, error) {
	misread += "\n\r"
	if runtime.GOOS == "windows" {
		misread += UnsafeCharacters
	}
	var out []string
	for _, p := range f.Paths {
		rule := filepath.ToSlash(p)
		if strings.ContainsAny(rule, misread) || strings.HasPrefix(rule, "//") {
			start := "to start anyway, list the place under hidden.open in policy.yaml"
			if slices.Contains(f.copies, p) {
				start = "it can hold a copy of a sign-in, so point PEERROBOTS_DIR and TMPDIR at folders with plainer names"
			}
			return nil, fmt.Errorf("%q cannot be hidden from this seat, because its settings would misread the name; %s", p, start)
		}
		out = append(out, rule)
	}
	return out, nil
}

func Pattern(rule string) string {
	return strings.Map(func(r rune) rune {
		if strings.ContainsRune(UnsafeCharacters, r) {
			return '?'
		}
		return r
	}, rule)
}

func expand(p, home string) (string, error) {
	if rest, ok := strings.CutPrefix(filepath.ToSlash(p), "~/"); ok {
		return filepath.Join(home, filepath.FromSlash(rest)), nil
	}
	if !filepath.IsAbs(p) {
		if runtime.GOOS == "windows" {
			return "", errors.New(`must start with a drive such as C:\ or with ~/`)
		}
		return "", errors.New("must start with / or ~/")
	}
	return filepath.Clean(p), nil
}

func spellings(p, goos string) []string {
	real, err := seatfile.RealPath(p)
	switch {
	case err != nil && goos == "linux":
		return nil
	case err != nil:
		if parent, perr := seatfile.RealPath(filepath.Dir(p)); perr == nil {
			return []string{p, filepath.Join(parent, filepath.Base(p))}
		}
		return []string{p}
	case goos == "linux":
		return []string{real}
	}
	return []string{p, real}
}

func same(a, b string) bool {
	return a == b || runtime.GOOS == "windows" && strings.EqualFold(a, b)
}

func within(p, dir string) bool {
	dir = strings.TrimSuffix(dir, string(filepath.Separator)) + string(filepath.Separator)
	return same(p+string(filepath.Separator), dir) || len(p) > len(dir) && same(p[:len(dir)], dir)
}

// Holds returns the hidden place that dir is in, or "".
func (f Files) Holds(dir string) string {
	if dir == "" {
		return ""
	}
	names := []string{filepath.Clean(dir)}
	if real, err := seatfile.RealPath(dir); err == nil {
		names = append(names, real)
	}
	for _, p := range f.Paths {
		for _, n := range names {
			if within(n, p) {
				return p
			}
		}
	}
	return ""
}

func (f Files) Named() []string { return slices.Clone(f.named) }

func (f Files) NamedIn(dir string) string {
	names := []string{filepath.Clean(dir)}
	if real, err := seatfile.RealPath(dir); err == nil {
		names = append(names, real)
	}
	for _, p := range f.named {
		if slices.ContainsFunc(names, func(n string) bool { return within(p, n) }) {
			return p
		}
	}
	return ""
}

// Hider is a launcher that may be able to keep files from its seat.
// HidesFiles says whether that was measured for this launch.
type Hider interface{ HidesFiles() bool }

// Claim adds what is known about hidden files to the secrets limit. It never
// changes the limit's own word, which is about environment variables. held
// counts only where the write limit was also measured on this version.
func (s Source) Claim(c fence.Ceiling, held bool, how string) {
	if s == nil {
		return
	}
	p := c[fence.SlatSecrets]
	text := "nothing tested here keeps it from opening your credential files"
	if held && c[fence.SlatFS].Enforcement == fence.Enforced {
		text = "the credential files peer hides cannot be opened, by its commands or its file tools: " + how
	}
	p.How += "; " + text
	detail := text
	if p.Detail != nil {
		detail = *p.Detail + ". " + text
	}
	p.Detail = fence.Detail(detail)
	c[fence.SlatSecrets] = p
}
