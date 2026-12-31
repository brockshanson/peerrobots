package role

import (
	"fmt"
	"slices"
	"strings"
)

const (
	CodeOverPolicy    = "role_over_policy"
	CodeLimitNotHeld  = "role_limit_not_held"
	CodeNeedUnmet     = "role_need_unmet"
	CodePolicyNotHeld = "policy_limit_not_held"
	CodeFolderHidden  = "folder_hidden"
)

// Bound is the most a launch can touch for one limit. Held is false when
// nothing keeps the peer to Word.
type Bound struct {
	Word string
	Held bool
}

// Reach is what one launch can touch and do.
type Reach struct {
	Seat     string
	Verb     string
	Bounds   map[string]Bound
	Commands bool
	// Advice is how to get limits that are not held.
	Advice       string
	Searches     bool
	OpensNoFiles bool
	Sites        []string
	NoSites      string
	NoSecrets    string
}

// Refusal says which limit or need stopped a launch.
type Refusal struct {
	Code    string
	Role    string
	Seat    string
	Verb    string
	Subject string
	Reason  string
	// By and Policy are what the launch was checked against.
	By     *Role
	Policy Limits
	Caller Limits
}

func (r *Refusal) Error() string {
	if r.Code == CodeFolderHidden {
		return fmt.Sprintf("%s refused: %s", r.Seat, r.Reason)
	}
	if r.Role == "" && r.Code == CodeCallerNotHeld {
		return fmt.Sprintf("%s refused by the caller's limits: %s", r.Seat, r.Reason)
	}
	if r.Role == "" {
		return fmt.Sprintf("%s refused by policy.yaml: %s", r.Seat, r.Reason)
	}
	return fmt.Sprintf("%s refused on %s: %s", r.Role, r.Seat, r.Reason)
}

// Check returns nil when everything the launch can reach is inside the role
// and the policy. Either may be nil. A limit at its widest word always holds.
func Check(r *Role, policy Limits, reach Reach) *Refusal {
	return CheckFor(r, policy, nil, reach)
}

func CheckFor(r *Role, policy, caller Limits, reach Reach) *Refusal {
	refuse := func(code, subject, reason string) *Refusal {
		name := ""
		if r != nil {
			name = r.Name
		}
		return &Refusal{Code: code, Role: name, Seat: reach.Seat, Verb: reach.Verb, Subject: subject, Reason: reason, By: r, Policy: policy, Caller: caller}
	}
	if r != nil && policy != nil {
		for _, name := range LimitNames() {
			if policy[name] != "" && over(name, r.Limits[name], policy[name]) {
				reason := fmt.Sprintf("%s is %s; policy.yaml allows %s", name, words(r.Limits[name]), words(policy[name]))
				if name == "web" {
					reason += "; whoever runs peer can allow it with web: on in policy.yaml"
				}
				return refuse(CodeOverPolicy, name, reason)
			}
		}
	}
	if r != nil && caller != nil {
		if name := r.Limits.Within(caller); name != "" {
			return refuse(CodeOverCaller, name, fmt.Sprintf("%s is %s; its caller is allowed %s", name, r.Limits[name], caller[name]))
		}
	}
	for _, exit := range []struct {
		limit, how string
		on         bool
	}{{"web", "web: on", r.SearchesWeb()}, {"net", "net with named sites", len(r.Sites()) > 0}} {
		for _, open := range []struct{ limit, leak, instead string }{
			{"read", "files outside its own folder", ReadWorktree}, {"secrets", "another program's secrets", "none"},
		} {
			if exit.on && r.Limits[open.limit] != open.instead && rank(open.limit, policy[open.limit]) < rank(open.limit, r.Limits[open.limit]) {
				return refuse(CodeOverPolicy, exit.limit, fmt.Sprintf("%s and %s: %s together could send out %s; use %s: %s, or allow both in policy.yaml", exit.how, open.limit, r.Limits[open.limit], open.leak, open.limit, open.instead))
			}
		}
	}
	if r.SearchesWeb() && !reach.Searches {
		return refuse(CodeNeedUnmet, "web", reach.advise(fmt.Sprintf("web is on; peer cannot give %s web search here", reach.Seat)))
	}
	if r.SearchesWeb() && reach.Verb == "hire" && reach.OpensNoFiles {
		return refuse(CodeNeedUnmet, "web", fmt.Sprintf("web is on; %s searches without a shell here, so a hire could not read the repo. Ask it first with web: on and put the answer in the brief, or hire gemini", reach.Seat))
	}
	if sites := r.Sites(); len(sites) > 0 && reach.NoSites != "" {
		return refuse(CodeNeedUnmet, "net", "net names sites; "+reach.NoSites)
	} else if r != nil && !slices.Equal(reach.Sites, sites) {
		return refuse(CodeNeedUnmet, "net", reach.advise(fmt.Sprintf("net names sites; peer cannot hold %s to them here", reach.Seat)))
	}
	if r != nil {
		if name, reason := exceeds(r.Limits, reach); name != "" {
			return refuse(CodeLimitNotHeld, name, reason)
		}
	}
	if policy != nil {
		if name, reason := exceeds(policy, reach); name != "" {
			return refuse(CodePolicyNotHeld, name, reason)
		}
	}
	if caller != nil {
		if name, reason := exceeds(caller, reach); name != "" {
			return refuse(CodeCallerNotHeld, name, reason)
		}
	}
	if r != nil {
		for _, need := range r.Needs {
			if !reach.meets(need) {
				return refuse(CodeNeedUnmet, need, needReason(need, reach))
			}
		}
	}
	return nil
}

func exceeds(limits Limits, reach Reach) (string, string) {
	name, reason := firstExceeded(limits, reach)
	if name == "" {
		return "", ""
	}
	if name == "secrets" && reach.NoSecrets != "" {
		return name, reason + ": " + reach.NoSecrets
	}
	return name, reach.advise(reason)
}

func (r Reach) advise(reason string) string {
	if r.Advice != "" {
		reason += "; " + r.Advice
	}
	return reason
}

func firstExceeded(limits Limits, reach Reach) (string, string) {
	for _, name := range LimitNames() {
		limit := limits[name]
		if limit == "" || limit == widest(name) {
			continue
		}
		bound, known := reach.Bounds[name]
		switch {
		case !known || !bound.Held:
			return name, fmt.Sprintf("%s limit is %s; peer cannot enforce it on %s here", name, words(limit), reach.Seat)
		case rank(name, bound.Word) < 0 || over(name, bound.Word, limit):
			return name, fmt.Sprintf("%s limit is %s; %s can reach %s", name, words(limit), reach.Seat, words(bound.Word))
		}
	}
	return "", ""
}

func (r Reach) meets(need string) bool {
	write := rank("write", r.Bounds["write"].Word)
	switch need {
	case NeedCommands:
		return r.Commands
	case NeedScratch:
		return write >= rank("write", "scratch")
	case NeedWorktree:
		return write >= rank("write", "worktree")
	}
	return false
}

func needReason(need string, reach Reach) string {
	switch need {
	case NeedCommands:
		return fmt.Sprintf("it needs to run commands; %s cannot on %s", reach.Seat, reach.Verb)
	default:
		return fmt.Sprintf("it needs to write to its %s; %s cannot on %s", need, reach.Seat, reach.Verb)
	}
}

func (r *Role) SearchesWeb() bool { return r != nil && r.Limits["web"] == "on" }

// Applied is the value that holds for a limit the role leaves out.
type Applied struct {
	Limit string `json:"limit"`
	Value string `json:"value"`
	From  string `json:"from"`
}

func (r *Role) leftOut() []string {
	return slices.DeleteFunc(slices.Clone(mayLeaveOut), func(name string) bool { return r.Limits[name] != "" })
}

var whenLeftOut = map[string]string{"read": "project for an ask and the worktree with build tools for a hire where the agent can hold it, otherwise anything", "secrets": "none for Codex and for Copilot hires on macOS, otherwise anything"}

// LeftOut lists what holds under policy for each limit the role leaves out.
func (r *Role) LeftOut(policy Limits) []Applied {
	applied := []Applied{}
	for _, name := range r.leftOut() {
		a := Applied{Limit: name, Value: policy[name], From: policyFile}
		if a.Value == "" {
			a.Value, a.From = whenLeftOut[name], "default"
		}
		applied = append(applied, a)
	}
	return applied
}

// Summary puts limits on one line in checking order.
func (l Limits) Summary() string {
	parts := make([]string, 0, len(l))
	for _, name := range LimitNames() {
		if l[name] != "" {
			parts = append(parts, name+"="+words(l[name]))
		}
	}
	return strings.Join(parts, " ")
}
