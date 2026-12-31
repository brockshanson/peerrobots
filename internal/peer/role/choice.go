package role

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/peerrobots/peerrobots/internal/peer/seats"
)

const (
	keyModel  = "model"
	keyEffort = "effort"
)

const CodeModelOverPolicy = "model_over_policy"

var (
	modelPattern  = regexp.MustCompile(`^[!-,.-~][!-~]{0,127}$`)
	effortPattern = regexp.MustCompile(`^[a-z0-9_-]{1,64}$`)
)

type Choice map[string]string

// Allowed lists what each agent may use. An agent that is not in a list may use any.
type Allowed struct {
	Model, Effort map[string][]string
}

func (r *Role) ModelFor(seat string) string {
	if r == nil {
		return ""
	}
	return r.Model[seat]
}

func (r *Role) EffortFor(seat string) string {
	if r == nil {
		return ""
	}
	return r.Effort[seat]
}

func (c Choice) String() string {
	var parts []string
	for _, seat := range seatNames() {
		if c[seat] != "" {
			parts = append(parts, seat+" "+c[seat])
		}
	}
	return strings.Join(parts, ", ")
}

func (a Allowed) empty() bool { return len(a.Model) == 0 && len(a.Effort) == 0 }

func (a Allowed) String() string {
	var parts []string
	for _, list := range []struct {
		key string
		of  map[string][]string
	}{{keyModel, a.Model}, {keyEffort, a.Effort}} {
		for _, seat := range seatNames() {
			if words := list.of[seat]; len(words) > 0 {
				parts = append(parts, seat+" "+list.key+" "+strings.Join(words, " or "))
			}
		}
	}
	return strings.Join(parts, "; ")
}

func (a Allowed) Check(r *Role, verb, seat, model, effort string) *Refusal {
	for _, c := range []struct {
		key, word, named string
		list             []string
	}{{keyModel, model, r.ModelFor(seat), a.Model[seat]}, {keyEffort, effort, r.EffortFor(seat), a.Effort[seat]}} {
		if len(c.list) == 0 || slices.Contains(c.list, c.word) {
			continue
		}
		refusal := &Refusal{Code: CodeModelOverPolicy, Seat: seat, Verb: verb, Subject: c.key,
			Reason: fmt.Sprintf("%s %s is %q; policy.yaml allows %s", seat, c.key, c.word, strings.Join(c.list, ", "))}
		if c.word == "" {
			refusal.Reason = fmt.Sprintf("peer does not know which %s %s would use; policy.yaml allows %s", c.key, seat, strings.Join(c.list, ", "))
		}
		if c.named != "" && c.named == c.word {
			refusal.Role = r.Name
		}
		return refusal
	}
	return nil
}

func LoadAllowed(dir string) (Allowed, error) {
	p, err := loadPolicy(dir)
	return p.allowed, err
}

func seatNames() []string { return seats.Default().Names() }

func ModelSeats() []string { return seatNames() }

func EffortSeats() []string {
	return slices.DeleteFunc(seatNames(), func(seat string) bool { return !seats.TakesEffort(seat) })
}

func seatKey(key, name string) (string, error) {
	seat := seats.Canonical(name)
	if !slices.Contains(seatNames(), seat) {
		return "", fmt.Errorf("%s: unknown agent %q; agents are %s", key, name, strings.Join(seatNames(), ", "))
	}
	if key == keyEffort && !seats.TakesEffort(seat) {
		reason := "peer cannot set an effort for " + seat + ", only for codex"
		if seat == "gemini" {
			reason += "; a Gemini model's name says its effort, such as gemini-4-hydrogen-medium"
		}
		return "", errors.New("effort: " + reason)
	}
	return seat, nil
}

func choiceWord(key, seat string, node *yaml.Node) (string, error) {
	word, err := scalar(key+"."+seat, node)
	if err != nil {
		return "", err
	}
	pattern, want := modelPattern, "one model name without spaces"
	if key == keyEffort {
		pattern, want = effortPattern, "one level, such as high"
	}
	if strings.ContainsAny(word, "*?") {
		return "", fmt.Errorf("%s.%s: %q has a * or ?, which means nothing here; write each name in full", key, seat, word)
	}
	if node.Tag == "!!null" || !pattern.MatchString(word) {
		return "", fmt.Errorf("%s.%s: %q is not usable; give %s", key, seat, word, want)
	}
	return word, nil
}

func eachSeat(key string, node *yaml.Node, each func(seat string, node *yaml.Node) error) error {
	example := "{codex: gpt-6.1-terra}"
	if key == keyEffort {
		example = "{codex: high}"
	}
	if node.Kind != yaml.MappingNode || len(node.Content) == 0 {
		return fmt.Errorf("%s: say which agent it is for, such as %s: %s", key, key, example)
	}
	m, err := mappingOf(key, node)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, name := range m.keys {
		seat, err := seatKey(key, name)
		if err != nil {
			return err
		}
		if seen[seat] {
			return fmt.Errorf("%s: %s is given twice", key, seat)
		}
		seen[seat] = true
		if err := each(seat, m.values[name]); err != nil {
			return err
		}
	}
	return nil
}

func parseChoice(key string, node *yaml.Node) (Choice, error) {
	c := Choice{}
	return c, eachSeat(key, node, func(seat string, node *yaml.Node) (err error) {
		c[seat], err = choiceWord(key, seat, node)
		return err
	})
}

func parseAllowed(key string, node *yaml.Node) (map[string][]string, error) {
	lists := map[string][]string{}
	return lists, eachSeat(key, node, func(seat string, node *yaml.Node) error {
		items := []*yaml.Node{node}
		if node.Kind == yaml.SequenceNode {
			items = node.Content
		}
		if len(items) == 0 {
			return fmt.Errorf("%s.%s: the list is empty; name what %s may use, or leave %s out", key, seat, seat, seat)
		}
		for _, item := range items {
			word, err := choiceWord(key, seat, item)
			if err != nil {
				return err
			}
			lists[seat] = append(lists[seat], word)
		}
		return nil
	})
}

func takeAllowed(m *mapping) (a Allowed, err error) {
	for _, list := range []struct {
		key string
		to  *map[string][]string
	}{{keyModel, &a.Model}, {keyEffort, &a.Effort}} {
		if node := m.take(list.key); node != nil {
			if *list.to, err = parseAllowed(list.key, node); err != nil {
				return Allowed{}, err
			}
		}
	}
	return a, nil
}
