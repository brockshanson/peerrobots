// Package filepattern turns the patterns in hidden.also into the files that exist (ADR 0034).
package filepattern

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
)

const (
	anyDepth   = "**"
	maxEntries = 200_000
	MaxFound   = 200
)

// Pattern ignores letter case: on macOS two spellings open one file, and elsewhere closing too much is safe.
type Pattern struct {
	Text  string
	roots []root
	segs  []string
}

type root struct{ dir, real string }

type List []Pattern

func Is(text string) bool { return strings.ContainsAny(text, "*?") }

// Parse reads a name alone, or a full path in which the caller has replaced a leading ~/.
func Parse(text string) (Pattern, error) {
	parts := strings.Split(filepath.ToSlash(text), "/")
	first := slices.IndexFunc(parts, Is)
	if first < 0 {
		return Pattern{}, errors.New("has no * or ?")
	}
	p := Pattern{Text: text, segs: parts[first:]}
	switch {
	case filepath.IsAbs(text):
		for _, dir := range spellings(filepath.Clean(filepath.FromSlash(strings.Join(parts[:first], "/") + "/"))) {
			real, err := seatfile.RealPath(dir)
			if err != nil {
				real = dir
			}
			p.roots = append(p.roots, root{dir, real})
		}
	case len(parts) > 1:
		return Pattern{}, errors.New(`must be a name alone, such as "*.pem", or start with / or ~/`)
	}
	for _, seg := range p.segs {
		switch {
		case seg == "" || seg == "." || seg == "..":
			return Pattern{}, errors.New("has an empty, . or .. part")
		case strings.Contains(seg, anyDepth) && seg != anyDepth:
			return Pattern{}, errors.New("uses ** inside a name; ** stands alone between slashes, for folders at any depth")
		case strings.ContainsAny(seg, "[]{}!\\"):
			return Pattern{}, errors.New("has a character that patterns here do not support; only *, ? and ** are special")
		case strings.ContainsFunc(seg, func(r rune) bool { return r < ' ' || r > '~' }):
			return Pattern{}, errors.New("has a letter outside plain ASCII, which one system can spell in two ways; write ? in its place")
		}
	}
	if strings.Trim(p.segs[len(p.segs)-1], "*?.") == "" {
		return Pattern{}, errors.New("would hide everything in a folder; name the folder itself, or part of the file's name")
	}
	return p, nil
}

func spellings(dir string) []string {
	parent := filepath.Dir(dir)
	if parent == dir {
		return []string{dir}
	}
	out := []string{dir}
	for _, up := range spellings(parent) {
		names := []string{filepath.Base(dir)}
		entries, _ := os.ReadDir(up)
		for _, entry := range entries {
			if strings.EqualFold(entry.Name(), names[0]) {
				names = append(names, entry.Name())
			}
		}
		for _, name := range names {
			at := filepath.Join(up, name)
			info, err := os.Stat(at)
			same := func(other string) bool {
				known, err := os.Stat(other)
				return other == at || err == nil && os.SameFile(info, known)
			}
			if err == nil && info.IsDir() && !slices.ContainsFunc(out, same) {
				out = append(out, at)
			}
		}
	}
	return out
}

func names(path string) []string {
	return strings.FieldsFunc(filepath.ToSlash(filepath.Clean(path)), func(r rune) bool { return r == '/' })
}

func below(dir, path string) ([]string, bool) {
	above, all := names(dir), names(path)
	if len(all) < len(above) || !slices.EqualFunc(above, all[:len(above)], strings.EqualFold) {
		return nil, false
	}
	return all[len(above):], true
}

func (p Pattern) NameOnly() bool { return len(p.roots) == 0 }

func matchName(seg, name string) bool {
	ok, err := path.Match(strings.ToLower(seg), strings.ToLower(name))
	return err == nil && ok
}

// rest returns what the pattern still asks for below names. An empty one hides that folder.
func rest(segs, names []string) [][]string {
	if len(segs) == 0 || len(names) == 0 {
		return [][]string{segs}
	}
	if segs[0] == anyDepth {
		return append(rest(segs[1:], names), rest(segs, names[1:])...)
	}
	if !matchName(segs[0], names[0]) {
		return nil
	}
	return rest(segs[1:], names[1:])
}

var literal = strings.NewReplacer("*", "\\*", "?", "\\?", "[", "\\[")

var loose = strings.NewReplacer("\\*", "*", "\\?", "*", "\\[", "*", "?", "*")

func (p Pattern) from(dir string) [][]string {
	if p.NameOnly() {
		return [][]string{{anyDepth, p.segs[0]}}
	}
	var out [][]string
	for _, r := range p.roots {
		for _, root := range slices.Compact([]string{r.dir, r.real}) {
			if inside, ok := below(root, dir); ok {
				out = append(out, rest(p.segs, inside)...)
			} else if between, ok := below(dir, root); ok {
				out = append(out, slices.Concat(strings.Split(literal.Replace(strings.Join(between, "/")), "/"), p.segs))
			}
		}
	}
	return out
}

func hides(segs, names []string) bool {
	return slices.ContainsFunc(rest(segs, names), func(left []string) bool { return len(left) == 0 })
}

// Under returns the first pattern that hides rel, a slash path inside dir, or a folder that holds it.
func (l List) Under(dir, rel string) (Pattern, bool) {
	names := strings.Split(rel, "/")
	for _, p := range l {
		for _, segs := range p.from(dir) {
			if hides(segs, names) {
				return p, true
			}
		}
	}
	return Pattern{}, false
}

func (l List) Name(name string) (Pattern, bool) {
	for _, p := range l {
		if p.NameOnly() && matchName(p.segs[0], name) {
			return p, true
		}
	}
	return Pattern{}, false
}

// Names returns the patterns that name no folder.
func (l List) Names() List {
	return slices.DeleteFunc(slices.Clone(l), func(p Pattern) bool { return !p.NameOnly() })
}

// GitSpecs can match more than the patterns, because Git's ? is one byte. Check each name with Under.
func (l List) GitSpecs(dir string) []string {
	var out []string
	for _, p := range l {
		for _, segs := range p.from(dir) {
			spec := loose.Replace(strings.Join(segs, "/"))
			if spec == "" {
				spec = "*"
			}
			out = append(out, ":(top,icase,glob)"+spec, ":(top,icase,glob)"+spec+"/**")
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

type visit struct {
	real string
	left int
}

type finder struct {
	seen  map[visit]bool
	left  int
	found []string
}

// Find follows links to folders, because an agent can open a file through one.
func (p Pattern) Find() ([]string, error) {
	if p.NameOnly() {
		return nil, nil
	}
	f := &finder{seen: map[visit]bool{}, left: maxEntries}
	for _, r := range p.roots {
		if err := f.look(r.dir, r.real, p.segs); err != nil {
			return nil, err
		}
	}
	slices.Sort(f.found)
	f.found = slices.Compact(f.found)
	if len(f.found) > MaxFound {
		return nil, fmt.Errorf("matches more than %d files; hide the folder that holds them instead", MaxFound)
	}
	return f.found, nil
}

// look visits a folder once for the same parts left, which also ends a loop of links.
func (f *finder) look(dir, real string, segs []string) error {
	at := visit{real, len(segs)}
	if f.seen[at] {
		return nil
	}
	f.seen[at] = true
	deep := segs[0] == anyDepth
	if deep {
		if err := f.look(dir, real, segs[1:]); err != nil {
			return err
		}
	}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("cannot be looked up: %w", err)
	}
	if f.left -= len(entries); f.left < 0 {
		return fmt.Errorf("needs a look through more than %d files; start it at a folder further down", maxEntries)
	}
	for _, entry := range entries {
		name := entry.Name()
		if !deep && !matchName(segs[0], name) {
			continue
		}
		child, realChild := filepath.Join(dir, name), filepath.Join(real, name)
		if !deep && len(segs) == 1 {
			f.found = append(f.found, child)
			if realChild != child {
				f.found = append(f.found, realChild)
			}
			continue
		}
		folder := entry.IsDir()
		if entry.Type()&fs.ModeSymlink != 0 {
			info, err := os.Stat(child)
			if err != nil || !info.IsDir() {
				continue
			}
			if realChild, err = seatfile.RealPath(child); err != nil {
				return fmt.Errorf("cannot be looked up: %w", err)
			}
			folder = true
		}
		if !folder {
			continue
		}
		left := segs[1:]
		if deep {
			left = segs
		}
		if err := f.look(child, realChild, left); err != nil {
			return err
		}
	}
	return nil
}

// In returns the first file inside dir that a pattern hides, or "".
func (l List) In(dir string) (string, error) {
	if len(l) == 0 {
		return "", nil
	}
	dirs := []string{dir}
	if real, err := seatfile.RealPath(dir); err == nil && real != dir {
		dirs = append(dirs, real)
	}
	left, found := maxEntries, ""
	err := filepath.WalkDir(dir, func(at string, d fs.DirEntry, err error) error {
		if err != nil {
			if at == dir && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if at == dir {
			return nil
		}
		if left--; left < 0 {
			return fmt.Errorf("%s holds more than %d files, too many to look through for them", dir, maxEntries)
		}
		rel, err := filepath.Rel(dir, at)
		if err != nil {
			return err
		}
		if rel == ".git" && d.IsDir() {
			return fs.SkipDir
		}
		for _, base := range dirs {
			if _, hidden := l.Under(base, filepath.ToSlash(rel)); hidden {
				found = at
				return fs.SkipAll
			}
		}
		return nil
	})
	return found, err
}
