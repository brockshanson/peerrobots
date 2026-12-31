package role

import (
	"slices"
	"strings"
)

// Setting is the one description that peer access, its MCP tool and the docs share.
type Setting struct {
	Name     string   `json:"name"`
	Values   []string `json:"values"`
	In       []string `json:"in"`
	Required []string `json:"required_in"`
	Unstated string   `json:"unstated"`
	Means    string   `json:"means"`
}

const (
	InRole   = "role"
	InPolicy = "policy"
)

var limitMeanings = map[string]struct{ means, unstated string }{
	"read":     {"Which files the agent can open. worktree is only the job's own folder, not your project; anything is all your account can read, except hidden files. A hire that states nothing shows build: its worktree, the Git history, installed programs, package caches and the project's installed dependencies.", whenLeftOut["read"]},
	"write":    {"Where the agent can create or change files. Only a hire has a worktree, a copy of your project; an ask with write: worktree gets scratch.", "scratch for an ask, worktree for a hire"},
	"web":      {"Whether the agent can use its vendor's web search.", "off"},
	"net":      {"Which sites the commands it runs can connect to: none, a list such as [go.dev], or anything.", "none"},
	"services": {"Whether its commands can reach local ports and sockets, such as a database or Docker.", "none"},
	"ledger":   {"Whether it can read or change the Beads tracker. A Codex hire can always change it, so a role for one needs write.", "none for an ask, write for a hire"},
	"secrets":  {"Whether its commands can read other programs' environment variables, where tokens often are.", whenLeftOut["secrets"]},
}

func Settings() []Setting {
	var out []Setting
	for _, d := range limitDefs {
		s := Setting{Name: d.name, Values: LimitWords(d.name), In: []string{InRole, InPolicy}, Means: limitMeanings[d.name].means, Unstated: limitMeanings[d.name].unstated}
		if d.name == "net" {
			s.Values = []string{"none", "[site, ...]", "anything"}
		}
		s.Required = []string{InRole, InPolicy}
		if slices.Contains(mayLeaveOut, d.name) {
			s.Required = []string{}
		}
		out = append(out, s)
	}
	return append(out,
		Setting{Name: keyModel, Values: []string{}, In: []string{InRole, InPolicy}, Required: []string{}, Unstated: "the call's --model, then PEER_MODEL_<AGENT>, then the agent's default", Means: "In a role, the model each agent uses, such as {codex: gpt-6.1-terra}. In policy.yaml, the only models an agent may use, such as {codex: [gpt-6.1-terra]}; an agent left out may use any."},
		Setting{Name: keyEffort, Values: []string{}, In: []string{InRole, InPolicy}, Required: []string{}, Unstated: "the call's --effort, then PEER_EFFORT_CODEX, then the default", Means: "How long the model thinks, for " + strings.Join(EffortSeats(), " and ") + " only. Written like model. In policy.yaml each allowed word is listed: high does not include medium."},
		Setting{Name: keyHireReads, Values: []string{}, In: []string{InPolicy}, Required: []string{}, Unstated: "nothing more is opened", Means: "More folders that a hire with the default read limit can open: whole paths such as ~/work/shared-lib. It has no effect on a job whose role or caller states read."},
		Setting{Name: "hidden.also", Values: []string{}, In: []string{InPolicy}, Required: []string{}, Unstated: "only the credential files peer already hides", Means: "More files or folders that no agent can open: whole paths such as ~/work/keys, or patterns such as \"*.pem\"."},
		Setting{Name: "hidden.open", Values: []string{}, In: []string{InPolicy}, Required: []string{}, Unstated: "nothing is opened", Means: "Credential files that peer hides and you want agents to be able to open."},
	)
}

type Effect string

const (
	EffectWider    Effect = "wider"
	EffectNarrower Effect = "narrower"
	EffectSame     Effect = "same"
	EffectText     Effect = "text"
)

type Change struct {
	Setting string `json:"setting"`
	Now     string `json:"now"`
	Draft   string `json:"draft"`
	Effect  Effect `json:"effect"`
}

const unstatedWord = "not stated"

// place puts an unstated read or secrets below anything: a policy that says anything turns the default protection off.
func place(limit, word string) int {
	if word != "" {
		return 2 * rank(limit, word)
	}
	if slices.Contains(mayLeaveOut, limit) {
		return 2*rank(limit, widest(limit)) - 1
	}
	return 2 * rank(limit, widest(limit))
}

func EffectOf(limit, now, draft string) Effect {
	switch {
	case now == draft:
		return EffectSame
	case now != "" && draft != "" && over(limit, draft, now), place(limit, draft) > place(limit, now):
		return EffectWider
	case place(limit, draft) < place(limit, now), now != "" && draft != "" && over(limit, now, draft):
		return EffectNarrower
	}
	return EffectSame
}

func limitChanges(now, draft Limits) []Change {
	changes := []Change{}
	for _, name := range LimitNames() {
		if now[name] == draft[name] {
			continue
		}
		changes = append(changes, Change{Setting: name, Now: said(now[name]), Draft: said(draft[name]), Effect: EffectOf(name, now[name], draft[name])})
	}
	return changes
}

func said(word string) string {
	if word == "" {
		return unstatedWord
	}
	return words(word)
}

func allowedChanges(key string, now, draft map[string][]string) []Change {
	var changes []Change
	for _, seat := range seatNames() {
		before, after := now[seat], draft[seat]
		c := Change{Setting: key + "." + seat, Now: "any", Draft: "any", Effect: EffectNarrower}
		if len(before) > 0 {
			c.Now = strings.Join(before, ", ")
		}
		if len(after) > 0 {
			c.Draft = strings.Join(after, ", ")
		}
		added := slices.ContainsFunc(after, func(w string) bool { return !slices.Contains(before, w) })
		dropped := slices.ContainsFunc(before, func(w string) bool { return !slices.Contains(after, w) })
		switch {
		case !added && !dropped:
			continue
		case len(before) > 0 && (len(after) == 0 || added):
			c.Effect = EffectWider
		}
		changes = append(changes, c)
	}
	return changes
}

func PolicyChanges(now, draft Draft) []Change {
	changes := limitChanges(now.Policy, draft.Policy)
	changes = append(changes, allowedChanges(keyModel, now.Allowed.Model, draft.Allowed.Model)...)
	changes = append(changes, allowedChanges(keyEffort, now.Allowed.Effort, draft.Allowed.Effort)...)
	list := func(setting string, before, after []string, added, removed Effect) {
		for _, p := range after {
			if !slices.Contains(before, p) {
				changes = append(changes, Change{Setting: setting, Now: "not listed", Draft: p, Effect: added})
			}
		}
		for _, p := range before {
			if !slices.Contains(after, p) {
				changes = append(changes, Change{Setting: setting, Now: p, Draft: "not listed", Effect: removed})
			}
		}
	}
	list(keyHireReads, now.HireReads, draft.HireReads, EffectWider, EffectNarrower)
	list("hidden.also", now.Hidden.Also, draft.Hidden.Also, EffectNarrower, EffectWider)
	list("hidden.open", now.Hidden.Open, draft.Hidden.Open, EffectWider, EffectNarrower)
	return changes
}

func RoleChanges(now, draft *Role) []Change {
	if now == nil {
		stated := UnstatedLimits()
		for _, name := range mayLeaveOut {
			delete(stated, name)
		}
		return limitChanges(stated, draft.Limits)
	}
	changes := limitChanges(now.Limits, draft.Limits)
	text := func(setting, before, after string) {
		if before != after {
			changes = append(changes, Change{Setting: setting, Now: before, Draft: after, Effect: EffectText})
		}
	}
	text("description", now.Description, draft.Description)
	text("needs", strings.Join(now.Needs, ", "), strings.Join(draft.Needs, ", "))
	text(keyModel, now.Model.String(), draft.Model.String())
	text(keyEffort, now.Effort.String(), draft.Effort.String())
	if now.Persona != draft.Persona {
		changes = append(changes, Change{Setting: "persona", Now: "saved text", Draft: "new text", Effect: EffectText})
	}
	return changes
}

func Widens(changes []Change) bool {
	return slices.ContainsFunc(changes, func(c Change) bool { return c.Effect == EffectWider })
}
