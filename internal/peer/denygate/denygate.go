// Package denygate decides whether an operator has prohibited a new seat start.
package denygate

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	pathpkg "path"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	CodeMarker  = "start_denied_marker"
	CodeGlob    = "start_denied_glob"
	CodeInvalid = "start_deny_list_invalid"
)

var denyListPath = platformDenyListPath()
var denyListOwnership = checkDenyListOwnership

// Refusal names the stable code, affected path, and operator rule for a denied start.
type Refusal struct {
	Code string
	Path string
	Rule string
}

func (r *Refusal) Error() string {
	switch r.Code {
	case CodeMarker:
		return fmt.Sprintf("%s: path %q is denied by marker %q", r.Code, filepath.ToSlash(r.Path), filepath.ToSlash(r.Rule))
	case CodeGlob:
		return fmt.Sprintf("%s: path %q matches deny rule %q", r.Code, filepath.ToSlash(r.Path), filepath.ToSlash(r.Rule))
	default:
		return fmt.Sprintf("%s: deny list %q is invalid: %s", r.Code, r.Path, r.Rule)
	}
}

// Status is the doctor-facing condition of the operator deny list at one working directory.
type Status struct {
	ListPath  string `json:"list_path"`
	Present   bool   `json:"present"`
	Valid     bool   `json:"valid"`
	RuleCount int    `json:"rule_count"`
	CWDDenied bool   `json:"cwd_denied"`
}

type rule struct {
	raw string
	re  *regexp.Regexp
}

type list struct {
	present bool
	rules   []rule
	err     error
}

// Check resolves the working directory and attachment paths and returns a refusal before a seat starts.
func Check(cwd string, attachments []string) *Refusal {
	l := loadList()
	if l.err != nil {
		return &Refusal{Code: CodeInvalid, Path: denyListPath, Rule: l.err.Error()}
	}
	targets, err := targetsFor(cwd, attachments)
	if err != nil {
		return &Refusal{Code: CodeInvalid, Path: denyListPath, Rule: fmt.Sprintf("resolve start path: %v", err)}
	}
	if refusal := markerRefusal(targets); refusal != nil {
		return refusal
	}
	for _, target := range targets {
		for _, candidate := range target.matchPaths() {
			for _, r := range l.rules {
				if r.re.MatchString(filepath.ToSlash(candidate)) {
					return &Refusal{Code: CodeGlob, Path: candidate, Rule: r.raw}
				}
			}
		}
	}
	return nil
}

// Inspect reports the deny-list condition without changing it or starting a seat.
func Inspect(cwd string) Status {
	l := loadList()
	status := Status{ListPath: denyListPath, Present: l.present, Valid: l.err == nil, RuleCount: len(l.rules)}
	if l.err != nil {
		return status
	}
	targets, err := targetsFor(cwd, nil)
	if err != nil {
		return status
	}
	if markerRefusal(targets) != nil {
		status.CWDDenied = true
		return status
	}
	for _, target := range targets {
		for _, candidate := range target.matchPaths() {
			for _, r := range l.rules {
				if r.re.MatchString(filepath.ToSlash(candidate)) {
					status.CWDDenied = true
					return status
				}
			}
		}
	}
	return status
}

func loadList() list {
	info, err := os.Lstat(denyListPath)
	if errors.Is(err, os.ErrNotExist) {
		return list{}
	}
	if err != nil {
		return list{present: true, err: err}
	}
	if !info.Mode().IsRegular() {
		return list{present: true, err: errors.New("not a regular file")}
	}
	if err := denyListOwnership(info); err != nil {
		return list{present: true, err: err}
	}
	data, err := os.ReadFile(denyListPath)
	if err != nil {
		return list{present: true, err: err}
	}
	rules := make([]rule, 0)
	for lineNo, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		re, err := compile(line)
		if err != nil {
			return list{present: true, err: fmt.Errorf("line %d: %w", lineNo+1, err)}
		}
		rules = append(rules, rule{raw: line, re: re})
	}
	return list{present: true, rules: rules}
}

type target struct {
	path     string
	startDir bool
}

func targetsFor(cwd string, attachments []string) ([]target, error) {
	if cwd == "" {
		var err error
		cwd, err = os.Getwd()
		if err != nil {
			return nil, err
		}
	}
	resolvedCWD, err := resolve(cwd, "")
	if err != nil {
		return nil, err
	}
	targets := []target{{path: resolvedCWD, startDir: true}}
	for _, attachment := range attachments {
		resolved, err := resolve(attachment, resolvedCWD)
		if err != nil {
			return nil, err
		}
		info, statErr := os.Stat(resolved)
		targets = append(targets, target{path: resolved, startDir: statErr == nil && info.IsDir()})
	}
	return targets, nil
}

func resolve(path, base string) (string, error) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(base, path)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err == nil || !errors.Is(err, fs.ErrNotExist) {
		return resolved, err
	}
	parts := make([]string, 0)
	for current := abs; ; current = filepath.Dir(current) {
		resolved, err = filepath.EvalSymlinks(current)
		if err == nil {
			for i := len(parts) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, parts[i])
			}
			return resolved, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(current)
		if parent == current {
			return current, nil
		}
		parts = append(parts, filepath.Base(current))
	}
}

func (t target) ancestors() []string {
	current := t.path
	if !t.startDir {
		current = filepath.Dir(current)
	}
	var paths []string
	for {
		paths = append(paths, current)
		parent := filepath.Dir(current)
		if parent == current {
			return paths
		}
		current = parent
	}
}

func (t target) matchPaths() []string {
	if t.startDir {
		return t.ancestors()
	}
	return append([]string{t.path}, t.ancestors()...)
}

func markerRefusal(targets []target) *Refusal {
	for _, target := range targets {
		for _, directory := range target.ancestors() {
			marker := filepath.Join(directory, ".peerrobots.deny")
			if _, err := os.Lstat(marker); err == nil {
				return &Refusal{Code: CodeMarker, Path: directory, Rule: marker}
			} else if !errors.Is(err, os.ErrNotExist) {
				return &Refusal{Code: CodeMarker, Path: directory, Rule: marker + " (unreadable)"}
			}
		}
	}
	return nil
}

func compile(pattern string) (*regexp.Regexp, error) {
	if strings.ContainsRune(pattern, 0) || !filepath.IsAbs(pattern) {
		return nil, errors.New("rule must be an absolute non-empty glob")
	}
	if _, err := pathpkg.Match(strings.ReplaceAll(filepath.ToSlash(pattern), "**", "*"), ""); err != nil {
		return nil, fmt.Errorf("malformed glob: %w", err)
	}
	pattern = filepath.ToSlash(pattern)
	var out strings.Builder
	out.WriteByte('^')
	for i := 0; i < len(pattern); {
		switch pattern[i] {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				if i+2 < len(pattern) && pattern[i+2] == '/' {
					out.WriteString("(?:.*/)?")
					i += 3
					continue
				}
				out.WriteString(".*")
				i += 2
				continue
			}
			out.WriteString("[^/]*")
		case '?':
			out.WriteString("[^/]")
		case '[':
			end := i + 1
			if end < len(pattern) && (pattern[end] == '!' || pattern[end] == '^') {
				end++
			}
			if end < len(pattern) && pattern[end] == ']' {
				end++
			}
			for end < len(pattern) && pattern[end] != ']' {
				end++
			}
			if end == len(pattern) {
				return nil, errors.New("malformed glob: missing ]")
			}
			class := pattern[i+1 : end]
			if strings.HasPrefix(class, "!") {
				class = "^" + class[1:]
			}
			out.WriteByte('[')
			out.WriteString(class)
			out.WriteByte(']')
			i = end
		case '\\':
			if i+1 == len(pattern) {
				return nil, errors.New("malformed glob: trailing escape")
			}
			i++
			out.WriteString(regexp.QuoteMeta(string(pattern[i])))
		default:
			out.WriteString(regexp.QuoteMeta(string(pattern[i])))
		}
		i++
	}
	out.WriteByte('$')
	re, err := regexp.Compile(out.String())
	if err != nil {
		return nil, fmt.Errorf("malformed glob: %w", err)
	}
	return re, nil
}
