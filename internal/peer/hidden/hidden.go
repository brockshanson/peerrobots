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
	"strconv"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/authloc"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/filepattern"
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
	Also     []string
	Opened   []string
	copies   []string
	covers   []Cover
	named    []string
	Patterns filepattern.List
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
	"linux":  {"/etc/pip.conf", "/etc/xdg/pip/pip.conf", "/mnt/wslg/distro"},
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
	{"npm_config_userconfig", ""}, {"NPM_CONFIG_PREFIX", "etc/npmrc"}, {"npm_config_prefix", "etc/npmrc"}, {"NPM_CONFIG_GLOBALCONFIG", ""}, {"npm_config_globalconfig", ""}, {"PIP_CONFIG_FILE", ""},
	{"CARGO_HOME", "credentials.toml"}, {"CARGO_HOME", "credentials"},
	{"CODEX_HOME", "auth.json"}, {"CLAUDE_CONFIG_DIR", ".credentials.json"}, {"COPILOT_HOME", "config.json"},
}

var movedFolders = []struct{ name, usual string }{{"XDG_CONFIG_HOME", ".config"}, {"XDG_DATA_HOME", ".local/share"}}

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
	for _, m := range movedFolders {
		for _, r := range rel {
			if name, ok := strings.CutPrefix(r, m.usual+"/"); ok && filepath.IsAbs(getenv(m.name)) {
				out = append(out, filepath.Join(getenv(m.name), filepath.FromSlash(name)))
			}
		}
	}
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
	files, _, err := load(getenv, goos, true)
	return files, err
}

// LoadDraft reads a policy that nobody saved. It looks at no file the draft names, because its answer goes to whoever wrote
// the draft, who may not be allowed to know which files exist. unsure lists the entries that depend on that.
func LoadDraft(getenv func(string) string, goos string) (files Files, unsure []string, err error) {
	return load(getenv, goos, false)
}

func load(getenv func(string) string, goos string, look bool) (Files, []string, error) {
	var unsure []string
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
			return Files{}, nil, fmt.Errorf("find the home folder whose credentials peer hides: %w", err)
		}
		home = h
	}
	dir, err := role.Dir(getenv)
	if err != nil {
		return Files{}, nil, err
	}
	policy, file, err := role.LoadHidden(dir)
	if err != nil {
		return Files{}, nil, err
	}
	fail := func(setting, path, why string) (Files, []string, error) {
		return Files{}, nil, &role.LoadError{Path: file, Err: fmt.Errorf("hidden.%s: %q %s", setting, path, why)}
	}
	list := places(home, goos, getenv)
	var out Files
	for _, p := range policy.Also {
		full, err := expand(p, home)
		exists := err == nil
		if exists && look {
			_, lerr := os.Lstat(full)
			exists = lerr == nil
		}
		if filepattern.Is(p) {
			pattern, perr := parsePattern(p, home, goos)
			if perr == nil {
				out.Patterns, out.Also = append(out.Patterns, pattern), append(out.Also, p)
				continue
			}
			// A file can really have such a name, and then the entry means that file.
			if !exists {
				return fail("also", p, perr.Error())
			}
			if !look {
				unsure = append(unsure, p)
			}
		}
		if err != nil {
			return fail("also", p, err.Error())
		}
		if !exists && strings.ContainsAny(p, "[]{}") {
			return fail("also", p, "does not exist, and [ ] { } have no special meaning here; a pattern can use only *, ? and **")
		}
		if within(home, full) {
			return fail("also", p, "holds your whole home folder; name something inside it")
		}
		if !look && strings.ContainsAny(p, "[]{}") && !slices.Contains(unsure, p) {
			unsure = append(unsure, p)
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
		if pattern, hides := out.Patterns.Under(filepath.Dir(full), filepath.Base(full)); hides {
			return fail("open", p, "is also hidden by "+strconv.Quote(pattern.Text)+" under hidden.also; peer cannot do both")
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
	if !look {
		for _, pattern := range out.Patterns {
			unsure = append(unsure, pattern.Text)
		}
		return out, unsure, nil
	}
	for _, pattern := range out.Patterns {
		found, err := pattern.Find()
		if err != nil {
			return fail("also", pattern.Text, err.Error())
		}
		for _, f := range found {
			for _, real := range spellings(f, "") {
				if within(home, real) {
					return fail("also", pattern.Text, "matches "+f+", a link to a folder that holds your whole home folder")
				}
			}
			// bubblewrap cannot cover a file in a folder that it covers already.
			if !slices.ContainsFunc(list, func(l string) bool { return within(f, l) }) {
				list = append(list, f)
			}
		}
	}
	if goos == "linux" {
		out.covers = coversFor(list, home, getenv)
	}
	made, err := copies(home, goos, getenv)
	if err != nil {
		return Files{}, nil, err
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
	return out, nil, nil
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
			return nil, fmt.Errorf("%q cannot be hidden from this agent, because its settings would misread the name; %s", p, start)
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

func parsePattern(p, home, goos string) (filepattern.Pattern, error) {
	if goos == "windows" {
		return filepattern.Pattern{}, errors.New("is a pattern, and patterns do not work on native Windows; list whole paths, or run peer in WSL2")
	}
	if strings.HasPrefix(p, "~/") {
		full, err := expand(p, home)
		if err != nil {
			return filepattern.Pattern{}, err
		}
		p = full
	}
	folder, _, _ := strings.Cut(p, "*")
	if filepath.IsAbs(p) && strings.Contains(p, "**") && within(home, filepath.Dir(folder+"x")) {
		return filepattern.Pattern{}, errors.New("would search your whole home folder; name a folder inside it")
	}
	return filepattern.Parse(p)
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

func (f Files) With(more []string) Files {
	f.Paths = slices.Clone(f.Paths)
	for _, p := range more {
		if f.Holds(p) == "" {
			f.Paths = append(f.Paths, spellings(p, runtime.GOOS)...)
		}
	}
	slices.Sort(f.Paths)
	f.Paths = slices.Compact(f.Paths)
	return f
}

func (f Files) Named() []string { return slices.Clone(f.named) }

// Added returns the entry of hidden.also that hides path, or "". Names without a folder are about folder.
func (f Files) Added(folder, path string) string {
	for _, p := range f.named {
		if within(path, p) {
			return p
		}
	}
	for _, base := range []string{folder, string(filepath.Separator)} {
		patterns := f.Patterns
		rel, err := filepath.Rel(base, path)
		if err != nil || !filepath.IsLocal(rel) {
			patterns, rel = f.Patterns.Names(), filepath.Base(path)
		} else if base != folder {
			patterns = slices.DeleteFunc(slices.Clone(patterns), filepattern.Pattern.NameOnly)
		}
		if p, hides := patterns.Under(base, filepath.ToSlash(rel)); hides {
			return p.Text
		}
	}
	return ""
}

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
