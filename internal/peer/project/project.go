// Package project finds the folder that a plain ask is about, and what inside
// it stays closed to the peer that reads it.
package project

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/peerrobots/peerrobots/internal/peer/driver/jobplaces"
	"github.com/peerrobots/peerrobots/internal/peer/filepattern"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"
)

// Place is a project and its Git folder. Git is "" when there is none.
type Place struct {
	Dir string `json:"dir"`
	Git string `json:"git,omitempty"`
}

// View is what one turn may read of a Place.
type View struct {
	Place
	// Found is the Place peer looked at. Its Git stays set when Place's is closed.
	Found Place
	// Hide lists files and folders to refuse, each by its real path. The ask's own folder can lie inside one and stays open.
	Hide []string
	// GoSums lists the project's go.sum files.
	GoSums []string
	// Notes says what was closed and why, for the person who asked.
	Notes []string
	// Patterns are the operator's patterns that Hide and Git were checked against.
	Patterns filepattern.List
	named    []string
	foreign  bool
}

type Rules struct {
	Patterns    filepattern.List
	Credentials []string
	Lenders     []string
}

const (
	gitWait       = 10 * time.Second
	maxEntries    = 1_000_000
	maxHidden     = 200
	maxInFolder   = 20
	maxInPackages = 100
	maxKeyBytes   = 8 << 20
)

// Find returns the project around cwd: the top of its Git checkout, or cwd
// itself. It returns nil for a folder that holds the home folder.
func Find(cwd, home string) (*Place, error) {
	dir, err := seatfile.RealPath(cwd)
	if err != nil {
		return nil, fmt.Errorf("find the project folder: %w", err)
	}
	if home, err = seatfile.RealPath(home); err != nil {
		return nil, fmt.Errorf("find the home folder: %w", err)
	}
	if holds(dir, home) || aroundWindowsHome(dir) {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitWait)
	defer cancel()
	cmd := worktree.CallerGit(ctx, dir, "rev-parse", "--path-format=absolute", "--show-toplevel", "--absolute-git-dir", "--git-common-dir")
	cmd.Env = slices.DeleteFunc(cmd.Env, movesGit)
	out, err := cmd.Output()
	lines := strings.Split(strings.TrimRight(string(out), "\r\n"), "\n")
	if err != nil || len(lines) != 3 {
		return &Place{Dir: dir}, nil
	}
	var real [3]string
	for i, line := range lines {
		if real[i], err = seatfile.RealPath(filepath.FromSlash(strings.TrimSpace(line))); err != nil {
			return &Place{Dir: dir}, nil
		}
	}
	top, admin, git := real[0], real[1], real[2]
	if holds(top, home) || aroundWindowsHome(top) || !holds(top, dir) || !same(gitNamedIn(top), admin) {
		return &Place{Dir: dir}, nil
	}
	if !belongs(ctx, top, admin, git) {
		return &Place{Dir: top}, nil
	}
	return &Place{Dir: top, Git: git}, nil
}

var onWSL = func() bool { return wsl.Current().Detected }

var windowsHome = regexp.MustCompile(`(?i)^/mnt(/[a-z](/users(/[^/]+)?)?)?$`)

func aroundWindowsHome(dir string) bool {
	if !windowsHome.MatchString(dir) || !onWSL() {
		return false
	}
	if strings.Count(dir, "/") == 2 {
		_, err := os.Stat(filepath.Join(dir, "Users"))
		return err == nil
	}
	return true
}

func movesGit(kv string) bool {
	name, _, _ := strings.Cut(kv, "=")
	return slices.Contains([]string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES"}, strings.ToUpper(name))
}

func gitNamedIn(top string) string {
	link := filepath.Join(top, ".git")
	if text, err := os.ReadFile(link); err == nil {
		name, ok := strings.CutPrefix(strings.TrimRight(string(text), "\r\n"), "gitdir: ")
		if !ok {
			return ""
		}
		if link = filepath.FromSlash(name); !filepath.IsAbs(link) {
			link = filepath.Join(top, link)
		}
	}
	real, _ := seatfile.RealPath(link)
	return real
}

func belongs(ctx context.Context, top, admin, git string) bool {
	if holds(top, git) {
		return true
	}
	if same(filepath.Dir(admin), filepath.Join(git, "worktrees")) {
		text, err := os.ReadFile(filepath.Join(admin, "gitdir"))
		back := filepath.FromSlash(strings.TrimSpace(string(text)))
		if !filepath.IsAbs(back) {
			back = filepath.Join(admin, back)
		}
		real, backErr := seatfile.RealPath(filepath.Dir(back))
		return err == nil && backErr == nil && same(real, top)
	}
	if !same(admin, git) {
		return false
	}
	out, err := gitAt(ctx, git, "config", "--get", "core.worktree").Output()
	back := filepath.FromSlash(strings.TrimSpace(string(out)))
	if err != nil || back == "" {
		return false
	}
	if !filepath.IsAbs(back) {
		back = filepath.Join(git, back)
	}
	real, err := seatfile.RealPath(back)
	return err == nil && same(real, top)
}

// Look lists what p keeps closed. state is peer's own folder.
func Look(p Place, state string, credentials ...string) (View, error) {
	return LookHiding(p, state, nil, credentials...)
}

// LookHiding also closes what the operator's patterns match in p.
func LookHiding(p Place, state string, patterns filepattern.List, credentials ...string) (View, error) {
	return LookUnder(p, state, Rules{Patterns: patterns, Credentials: credentials})
}

func LookUnder(p Place, state string, rules Rules) (View, error) {
	patterns, credentials := rules.Patterns, rules.Credentials
	v := View{Place: p, Found: p, Patterns: patterns, named: slices.Clone(credentials)}
	if p.Git == "" && insideGitFolder(p.Dir) {
		return View{}, errors.New("it is inside a repository's own Git folder")
	}
	found, err := scan(p, patterns.Names())
	if err != nil {
		return View{}, err
	}
	credentialsHere := slices.DeleteFunc(slices.Clone(found.hide), func(path string) bool { return filepath.Base(path) == ".peerrobots" })
	v.Hide, v.GoSums = append(found.hide, found.repos...), found.sums
	if _, err := os.Lstat(filepath.Join(p.Dir, ".git")); err == nil && p.Git == "" {
		v.Notes = append(v.Notes, "Git history is closed to this ask: peer could not confirm that this folder is a checkout of it. See why with `git status`. If that works, `git worktree repair` or `git config core.worktree <this folder>` links them")
	} else if top := checkoutAbove(p.Dir); err != nil && p.Git == "" && top != "" {
		v.Notes = append(v.Notes, fmt.Sprintf("Git history is closed to this ask, and it can read only this folder: peer could not confirm that this folder is part of the checkout in %q. See why with `git status`", top))
	} else if len(found.repos) > 0 {
		v.Notes = append(v.Notes, "Git history is closed to this ask in the repositories inside this one.")
	}
	for _, from := range found.closed {
		v.Notes = append(v.Notes, fmt.Sprintf("%q is closed to this ask: it holds more than %d files that look like credentials", from, maxInPackages))
	}
	for _, own := range []string{state, filepath.Join(p.Dir, ".peerrobots")} {
		if real, err := seatfile.RealPath(own); err == nil && (holds(p.Dir, real) || p.Git != "" && holds(p.Git, real)) {
			v.Hide = append(v.Hide, real)
		}
	}
	if p.Git != "" {
		why := foreignWhy(p, rules.Lenders)
		v.foreign = why != ""
		if why == "" {
			why = gitSecret(p.Git, credentialsHere)
		}
		if why == "" {
			if path, err := Committed(p.Git, credentials); err != nil {
				why = err.Error()
			} else if path != "" {
				why = fmt.Sprintf("a commit holds %q, which is hidden", filepath.Base(path))
			} else if path, err := CommittedMatch(p.Git, patterns); err != nil {
				why = err.Error()
			} else if path != "" {
				why = fmt.Sprintf("it holds %q, which policy.yaml hides", path)
			} else if stores, _ := jobplaces.Stores(filepath.Join(p.Git, "objects")); len(stores) > 0 {
				why = fmt.Sprintf("it borrows objects from %q, which an ask can't open", stores[0])
			}
		}
		if why != "" {
			v.Git = ""
			v.Hide = append(v.Hide, p.Git)
			if link := filepath.Join(p.Dir, ".git"); link != p.Git {
				if _, err := os.Lstat(link); err == nil {
					v.Hide = append(v.Hide, link)
				}
			}
			v.Notes = append(v.Notes, "Git history is closed to this ask: "+why)
		}
	}
	names, err := otherNames(v.Place, found, v.Hide, append(slices.Clone(credentials), state))
	if err != nil {
		return View{}, err
	}
	v.Hide = append(v.Hide, names...)
	if misread(p.Dir) || misread(p.Git) {
		return View{}, errors.New("an agent's settings would misread a character in its path")
	}
	for i, path := range v.Hide {
		for misread(path) {
			path = filepath.Dir(path)
		}
		if path == p.Dir {
			return View{}, fmt.Errorf("an agent's settings would misread a character in the name of %q, which looks like a credential; rename it or move it into a folder of its own", v.Hide[i])
		}
		v.Hide[i] = path
	}
	slices.Sort(v.Hide)
	v.Hide = slices.Compact(v.Hide)
	if len(v.Hide) > maxHidden {
		return View{}, fmt.Errorf("it holds more than %d files that look like credentials", maxHidden)
	}
	return v, nil
}

func misread(path string) bool {
	return strings.ContainsFunc(filepath.ToSlash(path), func(r rune) bool { return unicode.IsControl(r) || strings.ContainsRune("()[]{}*?!\"`\\", r) }) || !utf8.ValidString(path)
}

type findings struct {
	hide, sums, repos, packages, closed []string
	linked                              []linkedFile
}

func scan(p Place, patterns filepattern.List) (findings, error) {
	dir := p.Dir
	var out findings
	inFolder, inPackages := map[string][]string{}, map[string]int{}
	entries := 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if path == dir {
				return err
			}
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entries++; entries > maxEntries {
			return errTooMany
		}
		name := d.Name()
		_, hidden := patterns.Name(name)
		if d.IsDir() {
			switch {
			case path == dir:
			case hidden:
				out.hide = append(out.hide, path)
				return fs.SkipDir
			case path == p.Git:
				return fs.SkipDir
			case name == ".git" || strings.HasSuffix(name, ".git"):
				out.repos = append(out.repos, path)
				return fs.SkipDir
			case name == "node_modules" && packages(dir, path) == "":
				out.packages = append(out.packages, path)
			case name == ".peerrobots" || slices.Contains(secretFolders, strings.ToLower(name)):
				out.hide = append(out.hide, path)
				return fs.SkipDir
			}
			return nil
		}
		if name == "HEAD" && isGitFolder(filepath.Dir(path)) {
			out.repos = append(out.repos, filepath.Dir(path))
			return fs.SkipDir
		}
		from := packages(dir, path)
		if name == "go.sum" || name == "go.work.sum" {
			out.sums = append(out.sums, path)
		}
		if hidden || secretName(name) || slices.Contains(secretFolders, strings.ToLower(name)) || maybeSecret(name) && holdsSecret(path) {
			parent := filepath.Dir(path)
			if from != "" {
				inPackages[from]++
			}
			inFolder[parent] = append(inFolder[parent], path)
			if real, err := seatfile.RealPath(path); err == nil && real != path {
				out.hide = append(out.hide, real)
			}
		} else if from == "" && d.Type().IsRegular() {
			switch id, links, err := identify(path); {
			case errors.Is(err, fs.ErrNotExist):
			case err != nil:
				out.hide = append(out.hide, path)
			case links > 1:
				out.linked = append(out.linked, linkedFile{path, id, links})
			}
		}
		return nil
	})
	if err != nil {
		return findings{}, err
	}
	for parent, files := range inFolder {
		if len(files) > maxInFolder && parent != dir {
			files = []string{parent}
		}
		out.hide = append(out.hide, files...)
	}
	for from, count := range inPackages {
		if count > maxInPackages {
			out.hide = append(slices.DeleteFunc(out.hide, func(p string) bool { return holds(from, p) }), from)
			out.closed = append(out.closed, from)
		}
	}
	return out, nil
}

func packages(dir, path string) string {
	rel, _ := filepath.Rel(dir, path)
	parts := strings.Split(rel, string(filepath.Separator))
	if i := slices.Index(parts, "node_modules"); i >= 0 && i < len(parts)-1 {
		return filepath.Join(append([]string{dir}, parts[:i+1]...)...)
	}
	return ""
}

func gitAt(ctx context.Context, git string, args ...string) *exec.Cmd {
	cmd := seatfile.GitAt(ctx, git, args...)
	cmd.Dir = git
	cmd.Env = append(cmd.Env, "GIT_GRAFT_FILE="+os.DevNull)
	return cmd
}

var secretFolders = []string{".ssh", ".aws", ".gnupg", ".kube", ".azure"}

var secretNames = []string{
	".netrc", "_netrc", ".git-credentials", ".pypirc", ".dockercfg", ".htpasswd", ".vault-token", ".pgpass",
	"id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "terraform.tfstate", "terraform.tfstate.backup", "settings.local.json",
}

var secretEndings = []string{".p12", ".pfx", ".jks", ".keystore", ".kdbx", ".tfvars", ".tfvars.json", ".tfstate"}

var keyFiles = []string{".pem", ".key", ".der", ".p8"}

var exampleEndings = []string{".example", ".sample", ".template", ".dist", ".defaults"}

func hasEnding(name string, endings []string) bool {
	return slices.ContainsFunc(endings, func(end string) bool { return strings.HasSuffix(name, end) })
}

func envFile(name string) bool {
	name = strings.ToLower(name)
	return (name == ".env" || name == ".envrc" || strings.HasPrefix(name, ".env.")) && !hasEnding(name, exampleEndings)
}

func secretName(name string) bool {
	lower := strings.ToLower(name)
	return envFile(lower) || strings.Contains(lower, ".tfstate.") || slices.Contains(secretNames, lower) || hasEnding(lower, secretEndings)
}

func maybeSecret(name string) bool {
	lower := strings.ToLower(name)
	if slices.Contains([]string{".npmrc", ".yarnrc.yml", "pip.conf", "nuget.config"}, lower) || hasEnding(lower, keyFiles) {
		return true
	}
	return filepath.Ext(lower) == ".json" && (strings.Contains(lower, "credential") || strings.Contains(lower, "service") || strings.Contains(lower, "secret"))
}

var secretText = regexp.MustCompile(`(?i)PRIVATE KEY|_auth|_password|authToken|npmAuthIdent|"private_key"|"client_secret"|key\s*=\s*"(cleartext)?password"|://[^/\s@"]+@`)

var secretField = regexp.MustCompile(`(?i)"[^"]*(password|passwd|passphrase|secret|token|credential|(api|access|private|account|encryption|signing)[_-]?key)[^"]*"\s*:\s*"[^"]`)

var accountName = regexp.MustCompile(`(?i)credential|secret|service[-_. ]?account`)

func secretIn(name string, text []byte) bool {
	text = bytes.ReplaceAll(text, []byte{0}, nil)
	switch filepath.Ext(strings.ToLower(name)) {
	case ".key":
		return !bytes.Contains(text, []byte("PUBLIC KEY")) || secretText.Match(text)
	case ".json":
		return secretText.Match(text) || accountName.MatchString(filepath.Base(name)) && secretField.Match(text)
	}
	return secretText.Match(text)
}

var gitCredential = regexp.MustCompile(`(?im)[a-z][a-z0-9+.-]*://[^/\s:@]*:[^/\s@]+@|https?://(gh[a-z]_|github_pat_|glpat-)[^/\s@]*@|https?://[^/\s@]{30,}@|^\s*[^#;\n]*(\bpass|smtppass|password|passwd|passphrase|token|secret|extraheader)\s*=\s*\S`)

var (
	addressSecret = regexp.MustCompile(`(?i)[a-z][a-z0-9+.-]*://[^/\s:@]*:[^/\s@]+@|https?://(gh[a-z]_|github_pat_|glpat-)[^/\s@]*@|https?://[^/\s@]{30,}@`)
	loggedRemote  = regexp.MustCompile(`\t(pull|fetch|clone)\b`)
)

const maxGitNote, maxGitNotes, maxGitNoteBytes = 8 << 20, 20000, 64 << 20

var notNotes = []string{"objects", "refs", "modules", "lfs", "annex", "rr-cache", "reftable", "rebase-merge", "rebase-apply", "sequencer"}

func gitSecret(git string, closed []string) string {
	configs, repos := gitFolders(git)
	for _, file := range configs {
		text, err := os.ReadFile(file)
		if err == nil && gitCredential.Match(text) || err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "its Git settings hold a password or token"
		}
	}
	for _, repo := range repos {
		if why := noteSecret(repo); why != "" {
			return why
		}
	}
	for _, index := range indexesOf(repos) {
		if why := includedSecret(index); why != "" {
			return why
		}
	}
	for _, repo := range repos {
		if why := committedEnv(repo); why != "" {
			return why
		}
	}
	return stagedSecret(git, repos, closed)
}

func noteSecret(repo string) (why string) {
	files, size := 0, int64(0)
	err := filepath.WalkDir(repo, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return fs.SkipDir
		}
		name, rel := d.Name(), filepath.ToSlash(strings.TrimPrefix(path, repo))
		log := strings.Contains(rel, "/logs/")
		if d.IsDir() {
			_, checkout := os.Lstat(filepath.Join(path, ".git"))
			if path != repo && (!log && slices.Contains(notNotes, name) || checkout == nil) {
				return fs.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxGitNote || !log && slices.Contains([]string{"index", "packed-refs", "COMMIT_EDITMSG", "MERGE_MSG", "SQUASH_MSG", "TAG_EDITMSG"}, name) {
			return nil
		}
		files, size = files+1, size+info.Size()
		if files > maxGitNotes || size > maxGitNoteBytes {
			why = "its Git folder holds too many extra files to check for a password"
			return fs.SkipAll
		}
		text, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			why = "peer could not read every file in its Git folder"
			return fs.SkipAll
		}
		for line := range bytes.Lines(text) {
			if bytes.Contains(line, []byte("://")) && bytes.IndexByte(line, '@') >= 0 && (!log || loggedRemote.Match(line)) && addressSecret.Match(line) {
				why = "its Git folder holds an address with a password or token"
				return fs.SkipAll
			}
		}
		return nil
	})
	if err != nil && why == "" {
		return "peer could not read its Git folder"
	}
	return why
}

func includedSecret(repo string) string {
	ctx, cancel := context.WithTimeout(context.Background(), gitWait)
	defer cancel()
	out, err := gitAt(ctx, repo, "config", "--includes", "--show-scope", "--list", "-z").Output()
	if err != nil {
		return "peer could not read its Git settings"
	}
	words := strings.Split(string(out), "\x00")
	for i := 1; i < len(words); i += 2 {
		setting := words[i]
		if scope := words[i-1]; (scope == "local" || scope == "worktree") && gitCredential.MatchString(strings.Replace(setting, "\n", " = ", 1)) {
			return "its Git settings hold a password or token"
		}
	}
	return ""
}

func stagedSecret(git string, repos, closed []string) string {
	ctx, cancel := context.WithTimeout(context.Background(), gitWait)
	defer cancel()
	dirs, err := checkouts(ctx, git)
	if err != nil {
		return "peer could not check it for staged credentials"
	}
	key := func(path string) string {
		if runtime.GOOS == "windows" {
			return strings.ToLower(path)
		}
		return path
	}
	shut := map[string]bool{}
	for _, path := range closed {
		shut[key(path)] = true
	}
	isShut := func(dir, name string) bool {
		for ; name != "."; name = path.Dir(name) {
			if shut[key(filepath.Join(dir, filepath.FromSlash(name)))] {
				return true
			}
		}
		return false
	}
	dirs = slices.DeleteFunc(dirs, func(dir string) bool {
		return !slices.ContainsFunc(closed, func(h string) bool { return holds(dir, h) })
	})
	for _, index := range indexesOf(repos) {
		out, err := gitAt(ctx, index, "ls-files", "--stage", "--full-name", "-z").Output()
		if err != nil {
			return "peer could not check it for staged credentials"
		}
		var unsure []stagedFile
		for _, entry := range strings.Split(string(out), "\x00") {
			about, name, _ := strings.Cut(entry, "\t")
			f := strings.Fields(about)
			if len(f) != 3 || name == "" {
				continue
			}
			if strings.HasPrefix(f[0], "100") && maybeSecret(path.Base(name)) {
				unsure = append(unsure, stagedFile{f[1], name})
			}
			parts := strings.Split(strings.ToLower(name), "/")
			if secretName(path.Base(name)) || slices.ContainsFunc(parts, func(part string) bool { return slices.Contains(secretFolders, part) }) || slices.ContainsFunc(dirs, func(dir string) bool { return isShut(dir, name) }) {
				return fmt.Sprintf("it holds %q, which looks like a credential", name)
			}
		}
		if why, err := secretBlob(ctx, index, unsure); err != nil {
			return "peer could not check it for staged credentials"
		} else if why != "" {
			return why
		}
	}
	return ""
}

func indexesOf(repos []string) (out []string) {
	for _, repo := range repos {
		out = append(out, repo)
		trees, _ := os.ReadDir(filepath.Join(repo, "worktrees"))
		for _, tree := range trees {
			out = append(out, filepath.Join(repo, "worktrees", tree.Name()))
		}
	}
	return out
}

func gitFolders(git string) (configs, repos []string) {
	configs, repos = []string{filepath.Join(git, "config"), filepath.Join(git, "config.worktree")}, []string{git}
	modules := []string{filepath.Join(git, "modules")}
	trees, _ := os.ReadDir(filepath.Join(git, "worktrees"))
	for _, tree := range trees {
		configs = append(configs, filepath.Join(git, "worktrees", tree.Name(), "config.worktree"))
		modules = append(modules, filepath.Join(git, "worktrees", tree.Name(), "modules"))
	}
	look := func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return fs.SkipDir
		case d.IsDir() && slices.Contains([]string{"objects", "refs", "logs"}, d.Name()) && isGitFolder(filepath.Dir(path)):
			return fs.SkipDir
		case !d.IsDir() && strings.HasPrefix(d.Name(), "config"):
			configs = append(configs, path)
		case d.Name() == "HEAD":
			repos = append(repos, filepath.Dir(path))
		}
		return nil
	}
	for _, dir := range modules {
		_ = filepath.WalkDir(dir, look)
	}
	return configs, repos
}

func logged(args ...string) []string {
	return append([]string{"--no-replace-objects", "-c", "log.showSignature=false", "-c", "log.showRoot=true", "-c", "diff.relative=false", "-c", "log.diffMerges=separate",
		"log", "--full-history", "-m", "--no-renames", "--format=", "--name-only", "-z"}, args...)
}

func committedEnv(git string) string {
	ctx, cancel := context.WithTimeout(context.Background(), gitWait)
	defer cancel()
	out, err := gitAt(ctx, git, logged("--all", "--reflog", "--diff-filter=AMT", "--",
		":(top,icase,glob)**/.env", ":(top,icase,glob)**/.env.*", ":(top,icase,glob)**/.envrc")...).Output()
	for _, name := range bytes.Split(out, []byte{0}) {
		if file := strings.TrimSpace(string(name)); envFile(filepath.Base(filepath.FromSlash(file))) {
			return fmt.Sprintf("a commit holds %q", file)
		}
	}
	if err != nil {
		return "peer could not check it for committed .env files"
	}
	return ""
}

func GitOf(dir string) string {
	ctx, cancel := context.WithTimeout(context.Background(), gitWait)
	defer cancel()
	out, err := worktree.CallerGit(ctx, dir, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil {
		return ""
	}
	return filepath.FromSlash(strings.TrimRight(string(out), "\r\n"))
}

func Committed(git string, paths []string, commits ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), gitWait)
	defer cancel()
	unknown := errors.New("peer could not check it for committed hidden files")
	if git == "" || len(paths) == 0 {
		return "", nil
	}
	dirs, err := checkouts(ctx, git)
	if err != nil {
		return "", unknown
	}
	look := func(repo string, dirs []string, commits ...string) (string, error) {
		asked := map[string]bool{}
		for _, dir := range dirs {
			for _, path := range paths {
				rel, err := filepath.Rel(dir, path)
				if err != nil || rel == "." || !filepath.IsLocal(rel) || asked[rel] {
					continue
				}
				asked[rel] = true
				args := append([]string{"--no-replace-objects", "-c", "log.showSignature=false", "log", "--all", "--reflog", "--full-history", "-1", "--format=%H"}, commits...)
				out, err := gitAt(ctx, repo, append(args, "--", ":(top,literal,icase)"+filepath.ToSlash(rel))...).Output()
				if err != nil {
					return "", unknown
				}
				if len(bytes.TrimSpace(out)) > 0 {
					return path, nil
				}
			}
		}
		return "", nil
	}
	if path, err := look(git, dirs, commits...); path != "" || err != nil {
		return path, err
	}
	lent, err := lenders(ctx, git)
	if err != nil {
		return "", unknown
	}
	for _, repo := range lent {
		if path, err := look(repo.git, slices.Concat(dirs, repo.dirs)); path != "" || err != nil {
			return path, err
		}
	}
	return "", nil
}

type lender struct {
	git  string
	dirs []string
}

// lenders lists the repositories whose objects git borrows, which its own refs don't lead to. git log --alternate-refs would run a command from git's config, and passes over a lender that it can't read.
func lenders(ctx context.Context, git string) (out []lender, err error) {
	seen := map[string]bool{}
	for _, store := range jobplaces.Alternates(git) {
		real, err := jobplaces.Resolve(store)
		if err != nil {
			return nil, err
		}
		repo := lender{git: filepath.Dir(real)}
		if seen[repo.git] {
			continue
		}
		seen[repo.git] = true
		refs, err := gitAt(ctx, repo.git, "for-each-ref", "--count=1").Output()
		if err != nil || len(refs) == 0 {
			return nil, fmt.Errorf("no refs in %s: %w", repo.git, errors.Join(err, fs.ErrNotExist))
		}
		if repo.dirs, err = checkouts(ctx, repo.git); err != nil {
			return nil, err
		}
		out = append(out, repo)
	}
	return out, nil
}

// CommittedUnder is Committed and CommittedMatch for every repository in dir, or around it.
func CommittedUnder(dir string, paths []string, patterns filepattern.List) (found string, err error) {
	if len(paths) == 0 && len(patterns) == 0 {
		return "", nil
	}
	check := func(git string) (bool, error) {
		if !isGitFolder(git) {
			return false, nil
		}
		if found, err = Committed(git, paths); found == "" && err == nil {
			found, err = CommittedMatch(git, patterns)
		}
		return true, err
	}
	for at := filepath.Dir(dir); found == "" && !os.IsPathSeparator(at[len(at)-1]); at = filepath.Dir(at) {
		if _, err := check(at); err != nil {
			return "", err
		}
	}
	if found != "" {
		return found, nil
	}
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		git, err := check(path)
		switch {
		case err != nil:
			return err
		case found != "":
			return fs.SkipAll
		case git:
			return fs.SkipDir
		}
		return nil
	})
	return found, err
}

func insideGitFolder(dir string) bool {
	for !isGitFolder(dir) {
		up := filepath.Dir(dir)
		if len(up) >= len(dir) {
			return false
		}
		dir = up
	}
	return true
}

func isGitFolder(dir string) bool {
	for _, name := range []string{"HEAD", "objects"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			return false
		}
	}
	return true
}

// CommittedMatch returns a file that a pattern hides and Git holds: in any
// branch or tag, in the commits named, or staged. A
// submodule's files count only for patterns without a folder, because its
// history does not say where it is checked out.
func CommittedMatch(git string, patterns filepattern.List, commits ...string) (string, error) {
	if git == "" || len(patterns) == 0 {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitWait)
	defer cancel()
	unknown := errors.New("peer could not check it for files that policy.yaml hides")
	dirs, err := checkouts(ctx, git)
	if err != nil {
		return "", unknown
	}
	search := func(repo string, patterns filepattern.List, dirs []string, args ...string) (string, error) {
		var specs []string
		for _, dir := range dirs {
			specs = append(specs, patterns.GitSpecs(dir)...)
		}
		if len(specs) == 0 {
			return "", nil
		}
		slices.Sort(specs)
		out, err := gitAt(ctx, repo, slices.Concat(args, []string{"--"}, slices.Compact(specs))...).Output()
		if err != nil {
			return "", unknown
		}
		for _, name := range strings.Split(string(out), "\x00") {
			name = strings.TrimPrefix(name, "\n")
			if name == "" {
				continue
			}
			for _, dir := range dirs {
				if _, hidden := patterns.Under(dir, name); hidden {
					return name, nil
				}
			}
		}
		return "", nil
	}
	history := logged("--all", "--reflog", "--diff-filter=AMT")
	staged := []string{"ls-files", "--cached", "--full-name", "-z"}
	look := func(repo string, dirs []string, commits ...string) (string, error) {
		if path, err := search(repo, patterns, dirs, append(slices.Clone(history), commits...)...); path != "" || err != nil {
			return path, err
		}
		for _, index := range indexesOf([]string{repo}) {
			if path, err := search(index, patterns, dirs, staged...); path != "" || err != nil {
				return path, err
			}
		}
		return "", nil
	}
	if path, err := look(git, dirs, commits...); path != "" || err != nil {
		return path, err
	}
	lent, err := lenders(ctx, git)
	if err != nil {
		return "", unknown
	}
	for _, repo := range lent {
		if path, err := look(repo.git, slices.Concat(dirs, repo.dirs)); path != "" || err != nil {
			return path, err
		}
	}
	_, repos := gitFolders(git)
	for _, repo := range repos[1:] {
		for _, args := range [][]string{history, staged} {
			if path, err := search(repo, patterns.Names(), []string{repo}, args...); path != "" || err != nil {
				return path, err
			}
		}
	}
	return "", nil
}

func checkouts(ctx context.Context, git string) (dirs []string, err error) {
	list, err := gitAt(ctx, git, "worktree", "list", "--porcelain").Output()
	if err != nil {
		return nil, fmt.Errorf("list the checkouts: %w", err)
	}
	for _, line := range strings.Split(string(list), "\n") {
		if dir, ok := strings.CutPrefix(strings.TrimSuffix(line, "\r"), "worktree "); ok {
			dir = filepath.FromSlash(dir)
			dirs = append(dirs, dir)
			if real, err := seatfile.RealPath(dir); err == nil && real != dir {
				dirs = append(dirs, real)
			}
		}
	}
	return dirs, nil
}

func same(a, b string) bool { return holds(a, b) && holds(b, a) }

func holds(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}
