package role

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

type Problem struct {
	Setting string `json:"setting"`
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
	Fix     string `json:"fix"`
}

type Draft struct {
	Kind      string
	Role      *Role
	Policy    Limits
	Hidden    Hidden
	Allowed   Allowed
	HireReads []string
	Problems  []Problem
}

func ReadDraft(dir, text string) Draft {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if strings.HasPrefix(text, "---\n") {
		return readRoleDraft(dir, text)
	}
	d := Draft{Kind: InPolicy}
	p, err := policyFrom(text)
	if err != nil {
		saved, _ := loadPolicy(dir)
		d.Problems = problemsIn(text, 0, true, saved.limits, err)
	}
	d.Policy, d.Hidden, d.Allowed, d.HireReads = p.limits, p.hidden, p.allowed, p.hireReads
	return d
}

func (d Draft) Stated() map[string]string {
	stated := map[string]string{keyHireReads: strings.Join(d.HireReads, ", "), "hidden.also": strings.Join(d.Hidden.Also, ", "), "hidden.open": strings.Join(d.Hidden.Open, ", ")}
	for name, word := range d.Policy {
		stated[name] = words(word)
	}
	for key, lists := range map[string]map[string][]string{keyModel: d.Allowed.Model, keyEffort: d.Allowed.Effort} {
		var parts []string
		for _, seat := range slices.Sorted(maps.Keys(lists)) {
			parts = append(parts, seat+": "+strings.Join(lists[seat], ", "))
		}
		stated[key] = strings.Join(parts, "; ")
	}
	return stated
}

func readRoleDraft(dir, text string) Draft {
	d := Draft{Kind: InRole}
	r, err := Parse([]byte(text))
	if err != nil {
		front, _, _ := strings.Cut(strings.TrimPrefix(text, "---\n"), "\n---\n")
		d.Problems = problemsIn(front, 1, false, nil, err)
		return d
	}
	if slices.Contains(Builtin(), r.Name) || slices.Contains(reservedNames, r.Name) {
		d.Problems = []Problem{{Setting: "name", Message: fmt.Sprintf("%q is a built-in role, and peer would ignore a file with that name", r.Name), Fix: "Choose another name."}}
		return d
	}
	r.Source = filepath.Join(dir, "roles", r.Name+".md")
	d.Role = r
	return d
}

func SavedPolicy(dir string) (Draft, error) {
	p, err := loadPolicy(dir)
	return Draft{Kind: InPolicy, Policy: p.limits, Hidden: p.hidden, Allowed: p.allowed, HireReads: p.hireReads}, err
}

// policyFrom uses a real file, so a draft can't pass what the saved one would fail.
func policyFrom(text string) (policy, error) {
	dir, err := os.MkdirTemp("", "peer-draft-")
	if err != nil {
		return policy{}, err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, policyFile), []byte(text), 0o600); err != nil {
		return policy{}, err
	}
	p, err := loadPolicy(dir)
	var load *LoadError
	if errors.As(err, &load) {
		err = load.Err
	}
	return p, err
}

func problemsIn(front string, above int, policy bool, saved Limits, whole error) []Problem {
	m, err := parseMapping([]byte(front))
	if err != nil {
		return []Problem{{Setting: "file", Message: whole.Error(), Fix: shapeFix(policy)}}
	}
	var found []Problem
	add := func(setting string, node *yaml.Node, message, fix string) {
		p := Problem{Setting: setting, Message: message, Fix: fix}
		if node != nil {
			p.Line = node.Line + above
		}
		found = append(found, p)
	}
	if policy {
		if saved == nil {
			saved = Limits{}
		}
		if node := m.values["limits"]; node != nil {
			add("limits", node, "policy.yaml has no limits: section; only a role does", "Write each `setting: value` line at the left edge, without limits: above them.")
			return found
		}
		for _, key := range []string{keyModel, keyEffort} {
			if node := m.take(key); node != nil {
				if _, err := parseAllowed(key, node); err != nil {
					add(key, node, err.Error(), choiceFix(key, "[%s]"))
				}
			}
		}
		if _, err := takeHidden(&m); err != nil {
			add("hidden", m.values["hidden"], err.Error(), "Write hidden: with also: and open:, each a list of paths, such as also: [~/work/keys].")
		}
		reads, readsErr := takeHireReads(&m)
		if readsErr != nil {
			add(keyHireReads, nil, readsErr.Error(), "Write a list of whole paths, such as hire_reads: [~/work/shared-lib].")
		}
		if read := m.values["read"]; len(reads) > 0 && read != nil && (read.Value == ReadWorktree || read.Value == ReadProject) {
			add(keyHireReads, nil, "hire_reads opens folders to a hire, and read: "+read.Value+" closes everything but its worktree", "Take out hire_reads, or take out read.")
		}
		limitProblems(m, policyMayLeaveOut(m), "a policy that states any limit besides read and secrets must state them all, except those two", saved, add)
	} else {
		roleProblems(m, add)
	}
	if len(found) == 0 {
		found = []Problem{{Setting: "file", Message: whole.Error(), Fix: shapeFix(policy)}}
	}
	return found
}

func choiceFix(key, form string) string {
	word, agents := "gpt-6.1-terra", ModelSeats()
	if key == keyEffort {
		word, agents = "high", EffortSeats()
	}
	return fmt.Sprintf("Name the agent, such as %s: {codex: "+form+"}. Agents: %s.", key, word, strings.Join(agents, ", "))
}

func shapeFix(policy bool) string {
	if policy {
		return "Write one `setting: value` line for each setting, with nothing before the first."
	}
	return "Write a --- line, the settings, another --- line, then the text that tells the agent who it is."
}

type addProblem func(setting string, node *yaml.Node, message, fix string)

func roleProblems(m mapping, add addProblem) {
	known := []string{"name", "description", "needs", "limits"}
	for _, key := range m.keys {
		node := m.values[key]
		switch key {
		case "name":
			if name, err := scalar(key, node); err != nil || !namePattern.MatchString(name) {
				add(key, node, fmt.Sprintf("%q is not a role name", name), "Use lowercase letters, digits and hyphens, starting with a letter.")
			}
		case "description":
			if text, err := scalar(key, node); err != nil || text == "" || len(text) > maxDescriptionBytes || strings.ContainsAny(text, "\n\r") {
				add(key, node, "description is not one line of plain text", fmt.Sprintf("Write one line of 1 to %d bytes.", maxDescriptionBytes))
			}
		case "needs":
			if _, err := parseNeeds(node); err != nil {
				add(key, node, err.Error(), "Use a list with any of "+strings.Join(needWords, ", ")+", or [] for nothing.")
			}
		case "limits":
			limits, err := mappingOf(key, node)
			if err != nil {
				add(key, node, err.Error(), "Indent one `setting: value` line under limits: for each setting.")
				continue
			}
			limitProblems(limits, mayLeaveOut, "a role states every limit except read and secrets", nil, add)
			if stated, err := limitsFrom(limits, LimitNames()...); err == nil {
				r := &Role{Limits: stated}
				if r.SearchesWeb() || len(r.Sites()) > 0 {
					for _, name := range r.leftOut() {
						add(name, nil, name+" is not stated, and this role can send what it reads to the web or to a site", fmt.Sprintf("Add %s: %s under limits.", name, limitWords(name)[0]))
					}
				}
			}
		case keyModel, keyEffort:
			if _, err := parseChoice(key, node); err != nil {
				add(key, node, err.Error(), choiceFix(key, "%s"))
			}
		default:
			add(key, node, fmt.Sprintf("unknown setting %q", key), "Remove it, or use one of "+strings.Join(append(known, keyModel, keyEffort), ", ")+". The limits go under limits:.")
		}
	}
	for _, key := range known {
		if m.values[key] == nil {
			add(key, nil, key+" is missing", map[string]string{
				"name": "Add name: <role-name>.", "description": "Add description: <one line>.", "needs": "Add needs: [], or list what the job can't do without.", "limits": "Add limits: with one indented line for each setting.",
			}[key])
		}
	}
}

func limitProblems(m mapping, optional []string, rule string, saved Limits, add addProblem) {
	for _, key := range m.keys {
		one := mapping{keys: []string{key}, values: m.values}
		if _, err := limitsFrom(one, LimitNames()...); err != nil {
			fix := "Remove it, or use one of " + strings.Join(LimitNames(), ", ") + "."
			if key == "net" {
				fix = "Use net: none, or a list of exact site names such as net: [go.dev]."
			} else if words := limitWords(key); words != nil {
				fix = fmt.Sprintf("Use one of %s, narrowest first.", strings.Join(words, ", "))
			}
			add(key, m.values[key], err.Error(), fix)
		}
	}
	for _, name := range LimitNames() {
		if m.values[name] == nil && !slices.Contains(optional, name) {
			fix := fmt.Sprintf("Add %s: %s for the narrowest value.", name, limitWords(name)[0])
			if saved[name] != "" {
				fix = fmt.Sprintf("Add %s: %s to keep the saved value.", name, words(saved[name]))
			} else if saved != nil {
				fix = fmt.Sprintf("Add %s: %s to leave it open, or a narrower value: %s.", name, widest(name), strings.Join(LimitWords(name), ", "))
			} else if name == "ledger" {
				fix = "Add ledger: none, or ledger: write if a Codex hire will use this role."
			}
			add(name, nil, name+" is not stated; "+rule, fix)
		}
	}
}
