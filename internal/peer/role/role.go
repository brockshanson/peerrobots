// Package role loads role files and the operator's policy, and decides whether
// a launch stays inside them. It never changes a launch to make it fit.
package role

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
)

//go:embed builtin/*.md
var builtinFiles embed.FS

const (
	maxFileBytes        = 32 << 10
	maxDescriptionBytes = 200
	policyFile          = "policy.yaml"
)

var namePattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,63}$`)

var reservedNames = []string{"verifier"}

var limitDefs = []struct {
	name  string
	words []string
}{
	{"read", []string{ReadWorktree, ReadProject, "anything"}},
	{"write", []string{"none", "scratch", "worktree", "anything"}},
	{"web", []string{"off", "on"}},
	{"net", []string{"none", "anything"}},
	{"services", []string{"none", "anything"}},
	{"ledger", []string{"none", "read", "write"}},
	{"secrets", []string{"none", "anything"}},
}

const (
	NeedCommands = "commands"
	NeedScratch  = "scratch"
	NeedWorktree = "worktree"
)

const (
	// ReadWorktree limits file reads to the folder the peer was given.
	ReadWorktree = "worktree"
	// ReadProject adds the project the ask is about. An ask starts with it.
	ReadProject = "project"
)

var mayLeaveOut = []string{"read", "secrets"}

var needWords = []string{NeedCommands, NeedScratch, NeedWorktree}

// Limits maps each limit name to one of its words. A policy may state only read or secrets, and may leave out secrets; a role may leave out both.
type Limits map[string]string

// LimitNames lists the limits from first checked to last.
func LimitNames() []string {
	names := make([]string, len(limitDefs))
	for i, d := range limitDefs {
		names[i] = d.name
	}
	return names
}

func limitWords(name string) []string {
	for _, d := range limitDefs {
		if d.name == name {
			return d.words
		}
	}
	return nil
}

func rank(limit, word string) int {
	i := slices.Index(limitWords(limit), word)
	switch {
	case limit != "net" || i == 0:
		return i
	case i > 0:
		return i + 1
	case len(siteList(word)) > 0:
		return 1
	}
	return i
}

func widest(limit string) string {
	words := limitWords(limit)
	return words[len(words)-1]
}

// Role is one loaded role file.
type Role struct {
	Name        string
	Description string
	Needs       []string
	Limits      Limits
	Persona     string
	// SHA256 covers the parsed fields and the persona, not the file's bytes.
	SHA256 string
	// Text is the file as loaded. Parse(Text) gives the same role back.
	Text string
	// Source is the file's path, or SourceBuiltin.
	Source string
}

// SourceBuiltin is the Source of a role that ships with peer.
const SourceBuiltin = "built in"

// LoadError means a role or policy could not be read as written.
type LoadError struct {
	Path string
	Err  error
}

func (e *LoadError) Error() string { return fmt.Sprintf("%s: %v", e.Path, e.Err) }

func (e *LoadError) Unwrap() error { return e.Err }

// Dir returns the config folder that holds seat-paths.json, policy.yaml and
// roles/. It returns "" for a lookup that names no home while the process has
// one, because that lookup describes a test's empty world.
func Dir(getenv func(string) string) (string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	homes := []string{"XDG_CONFIG_HOME", "HOME", "USERPROFILE", "APPDATA"}
	named := slices.ContainsFunc(homes, func(k string) bool { return getenv(k) != "" })
	real := slices.ContainsFunc(homes, func(k string) bool { return os.Getenv(k) != "" })
	if !named && real {
		return "", nil
	}
	path, err := seatpaths.ConfigPath(getenv, nil)
	if err != nil {
		return "", &LoadError{"config folder", err}
	}
	return filepath.Dir(path), nil
}

// Load returns the named role: a built-in one, or roles/<name>.md in dir.
func Load(dir, name string) (*Role, error) {
	if !namePattern.MatchString(name) {
		return nil, fmt.Errorf("role name %q: use lowercase letters, digits and hyphens, starting with a letter", name)
	}
	if raw, err := builtinFiles.ReadFile("builtin/" + name + ".md"); err == nil {
		return parseNamed(raw, name, SourceBuiltin)
	}
	if slices.Contains(reservedNames, name) {
		return nil, fmt.Errorf("role %q: the name is reserved for a built-in role that has not shipped", name)
	}
	if dir == "" {
		return nil, fmt.Errorf("no role named %q", name)
	}
	path := filepath.Join(dir, "roles", name+".md")
	raw, err := readFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("no role named %q; built in: %s. To add it, write %s", name, strings.Join(Builtin(), ", "), path)
	}
	if err != nil {
		return nil, &LoadError{path, err}
	}
	return parseNamed(raw, name, path)
}

func parseNamed(raw []byte, name, source string) (*Role, error) {
	r, err := Parse(raw)
	if err != nil {
		return nil, &LoadError{source, err}
	}
	if r.Name != name {
		return nil, &LoadError{source, fmt.Errorf("name is %q; it must match the file name, %q", r.Name, name)}
	}
	r.Source = source
	return r, nil
}

// Builtin lists the built-in role names.
func Builtin() []string {
	entries, _ := builtinFiles.ReadDir("builtin")
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = strings.TrimSuffix(e.Name(), ".md")
	}
	return names
}

// Names lists every role that can be named: built in first, then dir's.
func Names(dir string) ([]string, error) {
	names := Builtin()
	if dir == "" {
		return names, nil
	}
	entries, err := os.ReadDir(filepath.Join(dir, "roles"))
	if errors.Is(err, fs.ErrNotExist) {
		return names, nil
	}
	if err != nil {
		return nil, err
	}
	var own []string
	for _, e := range entries {
		if name, ok := strings.CutSuffix(e.Name(), ".md"); ok && !slices.Contains(names, name) {
			own = append(own, name)
		}
	}
	sort.Strings(own)
	return append(names, own...), nil
}

func readFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxFileBytes {
		return nil, fmt.Errorf("larger than %d bytes", maxFileBytes)
	}
	return raw, nil
}

// Parse reads a role file: YAML front matter between two --- lines, then the
// persona.
func Parse(raw []byte) (*Role, error) {
	if len(raw) > maxFileBytes {
		return nil, fmt.Errorf("larger than %d bytes", maxFileBytes)
	}
	if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		return nil, errors.New("must be UTF-8 text without NUL")
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return nil, errors.New("must start with a --- line")
	}
	front, persona, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		return nil, errors.New("no closing --- line, or no persona after it")
	}
	r := &Role{Text: text, Persona: strings.TrimSpace(persona)}
	if r.Persona == "" {
		return nil, errors.New("the persona after the second --- is empty")
	}
	fields, err := parseMapping([]byte(front))
	if err != nil {
		return nil, err
	}
	for _, key := range fields.keys {
		node := fields.values[key]
		switch key {
		case "name":
			r.Name, err = scalar(key, node)
		case "description":
			r.Description, err = scalar(key, node)
		case "needs":
			r.Needs, err = parseNeeds(node)
		case "limits":
			r.Limits, err = parseLimits(node)
		default:
			err = fmt.Errorf("unknown key %q; keys are name, description, needs and limits", key)
		}
		if err != nil {
			return nil, err
		}
	}
	for _, key := range []string{"name", "description", "needs", "limits"} {
		if fields.values[key] == nil {
			return nil, fmt.Errorf("%s is missing", key)
		}
	}
	if !namePattern.MatchString(r.Name) {
		return nil, fmt.Errorf("name %q: use lowercase letters, digits and hyphens, starting with a letter", r.Name)
	}
	if r.Description == "" || len(r.Description) > maxDescriptionBytes || strings.ContainsAny(r.Description, "\n\r") {
		return nil, fmt.Errorf("description must be one line of 1 to %d bytes", maxDescriptionBytes)
	}
	r.SHA256 = r.digest()
	return r, nil
}

func (r *Role) digest() string {
	limits := make([][2]string, len(limitDefs))
	for i, d := range limitDefs {
		limits[i] = [2]string{d.name, r.Limits[d.name]}
	}
	raw, _ := json.Marshal([]any{"peer-role-v1", r.Name, r.Description, r.Needs, limits, r.Persona})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

type mapping struct {
	keys   []string
	values map[string]*yaml.Node
}

func parseMapping(raw []byte) (mapping, error) {
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return mapping{}, errors.New("no settings found")
		}
		return mapping{}, err
	}
	if err := dec.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return mapping{}, errors.New("more than one YAML document")
	}
	return mappingOf("the file", doc.Content[0])
}

func mappingOf(what string, node *yaml.Node) (mapping, error) {
	m := mapping{values: map[string]*yaml.Node{}}
	if node.Kind != yaml.MappingNode {
		return m, fmt.Errorf("%s must be a list of key: value lines", what)
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, err := scalar("key", node.Content[i])
		if err != nil {
			return m, err
		}
		if m.values[key] != nil {
			return m, fmt.Errorf("%q is given twice", key)
		}
		m.keys = append(m.keys, key)
		m.values[key] = node.Content[i+1]
	}
	return m, nil
}

func scalar(key string, node *yaml.Node) (string, error) {
	if node.Kind != yaml.ScalarNode {
		return "", fmt.Errorf("%s must be plain text", key)
	}
	return node.Value, nil
}

func parseNeeds(node *yaml.Node) ([]string, error) {
	if node.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("needs must be a list, such as [] or [commands]")
	}
	needs := []string{}
	for _, item := range node.Content {
		need, err := scalar("needs", item)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(needWords, need) {
			return nil, fmt.Errorf("unknown need %q; needs are %s", need, strings.Join(needWords, ", "))
		}
		if slices.Contains(needs, need) {
			return nil, fmt.Errorf("need %q is given twice", need)
		}
		needs = append(needs, need)
	}
	sort.Strings(needs)
	return needs, nil
}

func parseLimits(node *yaml.Node) (Limits, error) {
	m, err := mappingOf("limits", node)
	if err != nil {
		return nil, err
	}
	limits, err := limitsFrom(m, mayLeaveOut...)
	if err != nil {
		return nil, err
	}
	r := &Role{Limits: limits}
	if out := r.leftOut(); len(out) > 0 && (r.SearchesWeb() || len(r.Sites()) > 0) {
		return nil, fmt.Errorf("limits not stated: %s; a role with web: on or named sites must state them, because it can send out what it reads", strings.Join(out, ", "))
	}
	return limits, nil
}

func limitsFrom(m mapping, optional ...string) (Limits, error) {
	limits := Limits{}
	for _, key := range m.keys {
		words := limitWords(key)
		if words == nil {
			return nil, fmt.Errorf("unknown limit %q; limits are %s", key, strings.Join(LimitNames(), ", "))
		}
		if key == "net" && m.values[key].Kind == yaml.SequenceNode {
			sites, err := parseSites(m.values[key])
			if err != nil {
				return nil, err
			}
			limits[key] = sites
			continue
		}
		word, err := scalar(key, m.values[key])
		if err != nil {
			return nil, err
		}
		if key == "net" && word == "open" {
			return nil, errors.New("net: open is not offered: with an open network a job could send anything it can read to anyone; list the sites it needs, such as net: [go.dev]")
		}
		if key == "net" && !slices.Contains(words, word) {
			return nil, fmt.Errorf("net: unknown value %q; use none, anything, or a list of sites such as [go.dev]", word)
		}
		if !slices.Contains(words, word) {
			return nil, fmt.Errorf("%s: unknown value %q; use %s", key, word, strings.Join(words, ", "))
		}
		limits[key] = word
	}
	var missing []string
	for _, name := range LimitNames() {
		if limits[name] == "" && !slices.Contains(optional, name) {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("limits not stated: %s", strings.Join(missing, ", "))
	}
	return limits, nil
}

// Hidden is the operator's changes to the files peer hides from every seat:
// more places to hide, and listed places to leave open.
type Hidden struct {
	Also []string
	Open []string
}

// LoadPolicy returns the operator's limits for every launch, or nil when dir
// has no policy file or the file states only hidden files.
func LoadPolicy(dir string) (Limits, error) {
	limits, _, err := loadPolicy(dir)
	return limits, err
}

// LoadHidden returns the hidden section of the same file, and the file's path.
func LoadHidden(dir string) (Hidden, string, error) {
	_, hidden, err := loadPolicy(dir)
	return hidden, filepath.Join(dir, policyFile), err
}

func StrayPolicy(dir string) string {
	stray := filepath.Join(dir, "roles", policyFile)
	if _, err := os.Lstat(stray); dir == "" || err != nil {
		return ""
	}
	return fmt.Sprintf("warning: %s is ignored; peer reads the policy only from %s", stray, filepath.Join(dir, policyFile))
}

func loadPolicy(dir string) (Limits, Hidden, error) {
	if dir == "" {
		return nil, Hidden{}, nil
	}
	path := filepath.Join(dir, policyFile)
	fail := func(err error) (Limits, Hidden, error) { return nil, Hidden{}, &LoadError{path, err} }
	raw, err := readFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		if _, lerr := os.Lstat(path); lerr == nil {
			return fail(errors.New("is a link to a file that does not exist"))
		}
		return nil, Hidden{}, nil
	}
	if err != nil {
		return fail(err)
	}
	m, err := parseMapping(raw)
	if err != nil {
		return fail(err)
	}
	hidden, err := takeHidden(&m)
	if err != nil {
		return fail(err)
	}
	if len(m.keys) == 0 && (len(hidden.Also) > 0 || len(hidden.Open) > 0) {
		return nil, hidden, nil
	}
	optional := []string{"secrets"}
	if len(m.keys) > 0 && !slices.ContainsFunc(m.keys, func(k string) bool { return !slices.Contains(mayLeaveOut, k) }) {
		optional = LimitNames()
	}
	limits, err := limitsFrom(m, optional...)
	if err != nil {
		return fail(err)
	}
	return limits, hidden, nil
}

func takeHidden(m *mapping) (Hidden, error) {
	var h Hidden
	node := m.values["hidden"]
	if node == nil {
		return h, nil
	}
	m.keys = slices.DeleteFunc(m.keys, func(k string) bool { return k == "hidden" })
	section, err := mappingOf("hidden", node)
	if err != nil {
		return h, err
	}
	for _, key := range section.keys {
		list := &h.Also
		switch key {
		case "also":
		case "open":
			list = &h.Open
		default:
			return h, fmt.Errorf("unknown setting hidden.%s; use also or open", key)
		}
		if section.values[key].Kind != yaml.SequenceNode {
			return h, fmt.Errorf("hidden.%s must be a list of paths", key)
		}
		for _, item := range section.values[key].Content {
			path, err := scalar("hidden."+key, item)
			if err != nil {
				return h, err
			}
			*list = append(*list, path)
		}
	}
	return h, nil
}

// Compose puts the role's persona ahead of the request.
func (r *Role) Compose(request string) string {
	if r == nil {
		return request
	}
	text := "## Your role\n" + r.Persona
	if sites := r.Sites(); len(sites) > 0 {
		text += "\n\nCommands you run can connect only to these sites, over HTTPS, through the proxy already set in the environment: " + strings.Join(sites, ", ") + "."
	}
	return text + "\n\n---\n\n" + request
}
