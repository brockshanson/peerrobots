package role

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Definition is a role written for one launch, before it is checked.
type Definition struct {
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Persona     string            `json:"persona"`
	Needs       []string          `json:"needs"`
	Limits      map[string]string `json:"limits"`
	Model       Choice            `json:"model,omitempty"`
	Effort      Choice            `json:"effort,omitempty"`
}

// Text renders the definition as a role file. Parse decides whether it is one,
// so a role an agent writes meets the same rules as a file.
func (d Definition) Text() string {
	quote := func(v string) string {
		raw, _ := json.Marshal(v)
		return string(raw)
	}
	needs := make([]string, len(d.Needs))
	for i, need := range d.Needs {
		needs[i] = bare(need, quote)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "---\nname: %s\ndescription: %s\nneeds: [%s]\nlimits:\n", bare(d.Name, quote), quote(d.Description), strings.Join(needs, ", "))
	stated := LimitNames()
	for name := range d.Limits {
		if !slices.Contains(stated, name) {
			stated = append(stated, name)
		}
	}
	slices.Sort(stated[len(limitDefs):])
	for _, name := range stated {
		if word, ok := d.Limits[name]; ok {
			fmt.Fprintf(&b, "  %s: %s\n", bare(name, quote), bare(word, quote))
		}
	}
	for _, c := range []struct {
		key string
		of  Choice
	}{{keyModel, d.Model}, {keyEffort, d.Effort}} {
		if len(c.of) == 0 {
			continue
		}
		fmt.Fprintf(&b, "%s:\n", c.key)
		for _, seat := range slices.Sorted(maps.Keys(c.of)) {
			fmt.Fprintf(&b, "  %s: %s\n", bare(seat, quote), quote(c.of[seat]))
		}
	}
	fmt.Fprintf(&b, "---\n%s\n", strings.TrimSpace(d.Persona))
	return b.String()
}

func bare(v string, quote func(string) string) string {
	if namePattern.MatchString(v) {
		return v
	}
	return quote(v)
}

// ParseDefined reads a role written for one launch. Its name may not be one
// the operator could have meant: a built-in role or a file in dir.
func ParseDefined(dir, text string) (*Role, error) {
	const source = "defined role"
	r, err := Parse([]byte(text))
	if err != nil {
		return nil, &LoadError{source, err}
	}
	if err := r.Limits.Validate(); err != nil {
		return nil, &LoadError{source, err}
	}
	names, err := Names(dir)
	if err != nil {
		return nil, err
	}
	if slices.Contains(names, r.Name) || slices.Contains(reservedNames, r.Name) {
		return nil, &LoadError{source, fmt.Errorf("the name %q is taken; peer role list shows the names in use", r.Name)}
	}
	r.Source, r.ByCaller = source, true
	return r, nil
}

func LimitWords(name string) []string {
	return slices.DeleteFunc(slices.Clone(limitWords(name)), func(word string) bool { return word == ReadBuild })
}

func NeedWords() []string { return slices.Clone(needWords) }
