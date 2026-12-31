package role

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
)

const (
	// EnvCallerLimits carries the limits of whoever is starting this launch.
	EnvCallerLimits = "PEER_CALLER_LIMITS"
	// EnvCallerID names the engagement that is starting this launch.
	EnvCallerID = "PEER_PARENT_ENGAGEMENT_ID"
)

const (
	CodeOverCaller    = "role_over_caller"
	CodeCallerNotHeld = "caller_limit_not_held"
)

var callerIDPattern = regexp.MustCompile(`^eng_[0-9abcdefghjkmnpqrstvwxyz]{26}$`)

// Caller is whoever is starting a launch. Limits is nil when nothing caps it.
type Caller struct {
	ID     string
	Limits Limits
}

// CallerFrom reads the caller from the environment. A caller that names itself
// without its limits, or states limits peer cannot read, stops the launch.
func CallerFrom(getenv func(string) string) (Caller, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	fail := func(name string, err error) (Caller, error) { return Caller{}, &LoadError{name, err} }
	id, text := getenv(EnvCallerID), getenv(EnvCallerLimits)
	if id != "" && !callerIDPattern.MatchString(id) {
		return fail(EnvCallerID, fmt.Errorf("%q is not an engagement id", id))
	}
	if text == "" {
		if id != "" {
			return fail(EnvCallerLimits, fmt.Errorf("is not set, but %s names a caller", EnvCallerID))
		}
		return Caller{}, nil
	}
	limits, err := ParseSummary(text)
	if err != nil {
		return fail(EnvCallerLimits, err)
	}
	return Caller{ID: id, Limits: limits}, nil
}

func (c Caller) Env() []string {
	if c.Limits == nil {
		return nil
	}
	env := []string{EnvCallerLimits + "=" + c.Limits.ForEnv()}
	if c.ID != "" {
		env = append(env, EnvCallerID+"="+c.ID)
	}
	return env
}

// The human summary adds spaces between sites. The environment separates
// limits with spaces, so keep the site's canonical comma-separated spelling.
func (l Limits) ForEnv() string {
	parts := make([]string, 0, len(l))
	for _, name := range LimitNames() {
		if word := l[name]; word != "" {
			parts = append(parts, name+"="+word)
		}
	}
	return strings.Join(parts, " ")
}

func ParseSummary(text string) (Limits, error) {
	limits := Limits{}
	for _, part := range strings.Fields(text) {
		name, word, _ := strings.Cut(part, "=")
		if _, twice := limits[name]; twice {
			return nil, fmt.Errorf("%q is given twice", name)
		}
		limits[name] = word
	}
	return limits, limits.Validate()
}

func (l Limits) Validate() error {
	for name, word := range l {
		words := limitWords(name)
		if words == nil {
			return fmt.Errorf("unknown limit %q; limits are %s", name, strings.Join(LimitNames(), ", "))
		}
		if name == "net" {
			sites := siteList(word)
			slices.Sort(sites)
			if len(sites) > maxSites || len(slices.Compact(sites)) != len(sites) {
				return fmt.Errorf("net: list each site once, up to %d sites", maxSites)
			}
		}
		if rank(name, word) < 0 {
			return fmt.Errorf("%s: unknown value %q; use %s", name, word, strings.Join(words, ", "))
		}
	}
	var missing []string
	for _, name := range LimitNames() {
		if l[name] == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("limits not stated: %s", strings.Join(missing, ", "))
	}
	return nil
}

// Narrower returns the tighter word of a and b for each limit. A nil side sets
// no limit.
func Narrower(a, b Limits) Limits {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	out := Limits{}
	for _, name := range LimitNames() {
		if name == "net" && len(siteList(a[name])) > 0 && len(siteList(b[name])) > 0 {
			left, right := siteList(a[name]), siteList(b[name])
			common := slices.DeleteFunc(left, func(site string) bool { return !slices.Contains(right, site) })
			out[name] = "none"
			if len(common) > 0 {
				out[name] = SitesWord(common)
			}
			continue
		}
		out[name] = a[name]
		if rank(name, b[name]) < rank(name, a[name]) {
			out[name] = b[name]
		}
	}
	return out
}

// Wider returns the looser word of a and b for each limit, or both sets of sites.
func Wider(a, b Limits) Limits {
	out := Limits{}
	for _, name := range LimitNames() {
		out[name] = a[name]
		left, right := siteList(a[name]), siteList(b[name])
		switch {
		case name == "net" && len(left) > 0 && len(right) > 0:
			all := slices.Concat(left, right)
			slices.Sort(all)
			out[name] = SitesWord(slices.Compact(all))
		case rank(name, b[name]) > rank(name, a[name]):
			out[name] = b[name]
		}
	}
	return out
}

// Within returns the first limit that l sets wider than most, or "".
func (l Limits) Within(most Limits) string {
	for _, name := range LimitNames() {
		if over(name, l[name], most[name]) {
			return name
		}
	}
	return ""
}

// UnstatedLimits caps a role that an agent wrote when whoever started the
// agent set no cap. It is what a launch with no role gets, so writing a role
// never opens a new web or service route. The policy and each seat’s own
// project and secrets limits still apply.
func UnstatedLimits() Limits {
	return Limits{"read": "anything", "write": "worktree", "web": "off", "net": "none", "services": "none", "ledger": "write", "secrets": "anything"}
}

// Grant returns what the launch was held to, limit by limit. A limit nothing
// enforces still counts at its stated word, so a child cannot inherit the gap.
func (r Reach) Grant() Limits {
	grant := Limits{}
	for _, name := range LimitNames() {
		grant[name] = limitWords(name)[0]
		if bound, ok := r.Bounds[name]; ok && rank(name, bound.Word) >= 0 {
			grant[name] = bound.Word
		}
	}
	return grant
}
