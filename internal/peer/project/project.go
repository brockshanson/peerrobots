// Package project finds the folder that a plain ask is about, and what inside
// it stays closed to the peer that reads it.
package project

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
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
	if holds(dir, home) {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), gitWait)
	defer cancel()
	out, err := worktree.CallerGit(ctx, dir, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir").Output()
	lines := strings.Split(strings.TrimRight(string(out), "\r\n"), "\n")
	if err != nil || len(lines) != 2 {
		return &Place{Dir: dir}, nil
	}
	top, topErr := seatfile.RealPath(filepath.FromSlash(strings.TrimSpace(lines[0])))
	git, gitErr := seatfile.RealPath(filepath.FromSlash(strings.TrimSpace(lines[1])))
	if topErr != nil || gitErr != nil || holds(top, home) {
		return &Place{Dir: dir}, nil
	}
	return &Place{Dir: top, Git: git}, nil
}

// Look lists what p keeps closed. state is peer's own folder.
func Look(p Place, state string, credentials ...string) (View, error) {
	v := View{Place: p, Found: p}
	found, err := scan(p.Dir)
	if err != nil {
		return View{}, err
	}
	v.Hide, v.GoSums = append(found.hide, found.repos...), found.sums
	if len(found.repos) > 0 {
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
		why := gitSecret(p.Git)
		if why == "" {
			if path, err := Committed(p.Git, credentials); err != nil {
				why = err.Error()
			} else if path != "" {
				why = fmt.Sprintf("a commit holds %q, which is hidden", filepath.Base(path))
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
		return View{}, errors.New("a seat's settings would misread a character in its path")
	}
	for i, path := range v.Hide {
		for misread(path) {
			path = filepath.Dir(path)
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
	return strings.ContainsFunc(filepath.ToSlash(path), func(r rune) bool { return unicode.IsControl(r) || strings.ContainsRune("()[]{}*?!\"`\\", r) })
}

type findings struct {
	hide, sums, repos, packages, closed []string
	linked                              []linkedFile
}

func scan(dir string) (findings, error) {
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
		if d.IsDir() {
			switch {
			case path == dir:
			case name == ".git" && filepath.Dir(path) == dir:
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
		from := packages(dir, path)
		if name == "go.sum" || name == "go.work.sum" {
			out.sums = append(out.sums, path)
		}
		if secretName(name) || maybeSecret(name) && holdsSecret(path) {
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

var secretFolders = []string{".ssh", ".aws", ".gnupg", ".kube", ".azure"}

var secretNames = []string{
	".netrc", "_netrc", ".git-credentials", ".pypirc", ".dockercfg", ".htpasswd", ".vault-token", ".pgpass",
	"id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "terraform.tfstate", "terraform.tfstate.backup", "settings.local.json",
}

var secretEndings = []string{".p12", ".pfx", ".jks", ".keystore", ".kdbx", ".tfvars"}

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
	return envFile(lower) || slices.Contains(secretNames, lower) || hasEnding(lower, secretEndings)
}

func maybeSecret(name string) bool {
	lower := strings.ToLower(name)
	if slices.Contains([]string{".npmrc", ".yarnrc.yml", "pip.conf", "nuget.config"}, lower) || hasEnding(lower, []string{".pem", ".key"}) {
		return true
	}
	return filepath.Ext(lower) == ".json" && (strings.Contains(lower, "credential") || strings.Contains(lower, "service") || strings.Contains(lower, "secret"))
}

var secretText = regexp.MustCompile(`(?i)PRIVATE KEY|_auth|_password|authToken|cleartextpassword|"private_key"|"client_secret"|://[^/\s:@]*:[^/\s@]+@`)

func holdsSecret(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return true
	}
	defer f.Close()
	text, err := io.ReadAll(io.LimitReader(f, maxKeyBytes+1))
	return err != nil || len(text) > maxKeyBytes || secretText.Match(text)
}

var gitCredential = regexp.MustCompile(`(?im)https?://[^/\s:@]*:[^/\s@]+@|https?://(gh[a-z]_|github_pat_|glpat-)[^/\s@]*@|https?://[^/\s@]{30,}@|^\s*[^#;\n]*(password|passwd|token|secret|extraheader)\s*=\s*\S`)

func gitSecret(git string) string {
	configs, repos := []string{filepath.Join(git, "config"), filepath.Join(git, "config.worktree")}, []string{git}
	trees, _ := os.ReadDir(filepath.Join(git, "worktrees"))
	for _, tree := range trees {
		configs = append(configs, filepath.Join(git, "worktrees", tree.Name(), "config.worktree"))
	}
	_ = filepath.WalkDir(filepath.Join(git, "modules"), func(path string, d fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return fs.SkipDir
		case d.IsDir() && slices.Contains([]string{"objects", "refs", "logs"}, d.Name()):
			return fs.SkipDir
		case !d.IsDir() && strings.HasPrefix(d.Name(), "config"):
			configs = append(configs, path)
		case d.Name() == "HEAD":
			repos = append(repos, filepath.Dir(path))
		}
		return nil
	})
	for _, file := range configs {
		text, err := os.ReadFile(file)
		if err == nil && gitCredential.Match(text) || err != nil && !errors.Is(err, fs.ErrNotExist) {
			return "its Git settings hold a password or token"
		}
	}
	for _, repo := range repos {
		if why := committedEnv(repo); why != "" {
			return why
		}
	}
	return ""
}

func committedEnv(git string) string {
	ctx, cancel := context.WithTimeout(context.Background(), gitWait)
	defer cancel()
	out, err := seatfile.GitAt(ctx, git, "log", "--all", "--full-history", "-m", "--diff-filter=AMR", "--format=", "--name-only", "-z", "--",
		":(top,icase,glob)**/.env", ":(top,icase,glob)**/.env.*", ":(top,icase,glob)**/.envrc").Output()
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
	list, err := seatfile.GitAt(ctx, git, "worktree", "list", "--porcelain").Output()
	if err != nil {
		return "", unknown
	}
	asked := map[string]bool{}
	for _, line := range strings.Split(string(list), "\n") {
		dir, ok := strings.CutPrefix(strings.TrimSuffix(line, "\r"), "worktree ")
		if !ok {
			continue
		}
		dirs := []string{filepath.FromSlash(dir)}
		if real, err := seatfile.RealPath(dirs[0]); err == nil {
			dirs = append(dirs, real)
		}
		for _, dir := range dirs {
			for _, path := range paths {
				rel, err := filepath.Rel(dir, path)
				if err != nil || rel == "." || !filepath.IsLocal(rel) || asked[rel] {
					continue
				}
				asked[rel] = true
				args := append([]string{"log", "--all", "--full-history", "-1", "--format=%H"}, commits...)
				out, err := seatfile.GitAt(ctx, git, append(args, "--", ":(top,literal,icase)"+filepath.ToSlash(rel))...).Output()
				if err != nil {
					return "", unknown
				}
				if len(bytes.TrimSpace(out)) > 0 {
					return path, nil
				}
			}
		}
	}
	return "", nil
}

func holds(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && filepath.IsLocal(rel)
}
