package role

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

var (
	agentField    = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9_-]*):[ \t]*(.*)$`)
	notInAName    = regexp.MustCompile(`[^a-z0-9]+`)
	editTools     = []string{"write", "edit", "multiedit", "notebookedit", "create", "apply_patch"}
	commandTools  = []string{"bash", "shell", "execute", "powershell"}
	webTools      = []string{"websearch", "webfetch", "web", "web_fetch", "web_search"}
	readOnlyTools = []string{"read", "grep", "glob", "search", "view", "ls", "todowrite", "todo"}
	carriedFields = []string{"name", "description", "tools", "disallowedtools"}
)

// ReadAgent turns a Claude Code or Copilot agent file into a role for a person
// to review. The notes say what the role leaves out or had to guess.
func ReadAgent(path, name string) (d Definition, notes []string, err error) {
	raw, err := readFile(path)
	if err != nil {
		return d, nil, &LoadError{path, err}
	}
	d, notes, err = agentRole(string(raw), path, name)
	if err != nil {
		return d, nil, &LoadError{path, err}
	}
	return d, notes, nil
}

func agentRole(text, path, name string) (Definition, []string, error) {
	text = strings.TrimPrefix(strings.ReplaceAll(text, "\r\n", "\n"), "\ufeff")
	rest, opened := strings.CutPrefix(text, "---\n")
	head, persona, closed := strings.Cut(rest, "\n---\n")
	if !opened || !closed {
		return Definition{}, nil, errors.New("not an agent file: it needs settings between two --- lines, then the prompt")
	}
	fields := agentFields(head)
	word := func(key string) string {
		s, _ := fields[key].(string)
		return strings.Join(strings.Fields(s), " ")
	}
	var notes []string
	note := func(format string, a ...any) { notes = append(notes, fmt.Sprintf(format, a...)) }

	if name == "" {
		name = word("name")
		if name == "" {
			base := filepath.Base(path)
			name, _, _ = strings.Cut(base, ".")
		}
		name = strings.Trim(notInAName.ReplaceAllString(strings.ToLower(name), "-"), "-")
	}
	if !ValidName(name) {
		return Definition{}, nil, fmt.Errorf("%q is not a role name; choose one with --name", name)
	}
	d := Definition{Name: name, Description: word("description"), Persona: strings.TrimSpace(persona), Limits: UnstatedLimits()}
	if d.Description == "" {
		d.Description = "Imported from " + filepath.Base(path) + "."
	}
	if len(d.Description) > maxDescriptionBytes {
		d.Description = shorten(d.Description, maxDescriptionBytes)
		note("the description was longer than %d bytes, so it was cut", maxDescriptionBytes)
	}

	tools, listed := toolNames(fields["tools"])
	all := !listed || slices.Contains(tools, "*")
	if all {
		tools = slices.Concat(editTools, commandTools, webTools)
	}
	denied, _ := toolNames(fields["disallowedtools"])
	tools = slices.DeleteFunc(tools, func(t string) bool { return slices.Contains(denied, t) })
	has := func(kind []string) bool {
		return slices.ContainsFunc(tools, func(t string) bool { return slices.Contains(kind, t) })
	}
	if has(commandTools) {
		d.Needs = append(d.Needs, NeedCommands)
	}
	if has(editTools) {
		d.Needs = append(d.Needs, NeedWorktree)
		if all {
			note("the file lists no tools, so the agent had all of them and the role needs a hire; for a reviewer, set write to scratch, ledger to none and needs to []")
		}
	} else {
		d.Limits["write"], d.Limits["ledger"] = "scratch", "none"
	}
	if has(webTools) {
		note("web stays off: the agent could search or open pages, and this role cannot")
	}
	var other []string
	for _, t := range tools {
		if !slices.Contains(slices.Concat(editTools, commandTools, webTools, readOnlyTools), t) {
			other = append(other, t)
		}
	}
	if len(other) > 0 {
		note("tools a role cannot give: %s", strings.Join(other, ", "))
	}
	var dropped []string
	for key := range fields {
		if !slices.Contains(carriedFields, key) {
			dropped = append(dropped, key)
		}
	}
	if len(dropped) > 0 {
		slices.Sort(dropped)
		note("settings left out: %s", strings.Join(dropped, ", "))
	}
	return d, notes, nil
}

func agentFields(head string) map[string]any {
	var parsed map[string]any
	fields := map[string]any{}
	if yaml.Unmarshal([]byte(head), &parsed) == nil {
		for key, value := range parsed {
			fields[strings.ToLower(key)] = value
		}
		return fields
	}
	last := ""
	for _, line := range strings.Split(head, "\n") {
		if m := agentField.FindStringSubmatch(line); m != nil {
			last = strings.ToLower(m[1])
			fields[last] = strings.Trim(m[2], `"'`)
			continue
		}
		item := strings.TrimSpace(line)
		if last == "" || item == "" || strings.HasPrefix(item, "#") {
			continue
		}
		so, _ := fields[last].(string)
		if entry, ok := strings.CutPrefix(item, "- "); ok {
			item = strings.Trim(entry, `"'`) + ","
		}
		fields[last] = strings.TrimSpace(so + " " + item)
	}
	return fields
}

func toolNames(value any) (names []string, listed bool) {
	var entries []string
	switch v := value.(type) {
	case string:
		depth := 0
		entries = strings.FieldsFunc(strings.Trim(v, "[]"), func(r rune) bool {
			switch r {
			case '(':
				depth++
			case ')':
				depth--
			}
			return depth == 0 && (r == ',' || r == '\n')
		})
	case []any:
		if len(v) == 0 {
			return nil, true
		}
		for _, e := range v {
			entries = append(entries, fmt.Sprint(e))
		}
	}
	for _, e := range entries {
		e, _, _ = strings.Cut(e, "(")
		if e = strings.ToLower(strings.Trim(e, " \t\"'")); e != "" && !slices.Contains(names, e) {
			names = append(names, e)
		}
	}
	return names, len(names) > 0
}

func shorten(text string, most int) string {
	cut := text[:most-3]
	for !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	if i := strings.LastIndex(cut, " "); i > 0 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,.;:") + "..."
}

func Save(dir string, r *Role) (string, error) {
	path := filepath.Join(dir, "roles", r.Name+".md")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(r.Text)
	return path, errors.Join(err, f.Close())
}
