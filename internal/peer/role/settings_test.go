package role

import (
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestSettingsDescribesEverythingTheParserReads(t *testing.T) {
	described := map[string]bool{}
	for _, s := range Settings() {
		if s.Means == "" || s.Unstated == "" || len(s.In) == 0 {
			t.Errorf("%s has no meaning, default or file: %+v", s.Name, s)
		}
		described[s.Name] = true
	}
	for _, name := range LimitNames() {
		if !described[name] {
			t.Errorf("limit %s isn't described", name)
		}
	}
	aboutTheRole := []string{"name", "description", "needs", "limits", "persona", "source", "sha256", "text", "bycaller", "hidden", "allowed"}
	for prefix, v := range map[string]any{"": Role{}, "hidden.": Hidden{}, " ": Allowed{}, "  ": policy{}} {
		typ := reflect.TypeOf(v)
		for i := range typ.NumField() {
			name := strings.TrimSpace(prefix) + strings.ToLower(strings.ReplaceAll(typ.Field(i).Name, "hireReads", "hire_reads"))
			if !described[name] && !slices.Contains(aboutTheRole, name) {
				t.Errorf("%s.%s is read from a file and Settings doesn't describe it", typ.Name(), typ.Field(i).Name)
			}
		}
	}
}

func TestEffectOfReadsAnUnstatedLimitAsWhatHoldsWithoutIt(t *testing.T) {
	for _, c := range []struct {
		limit, now, draft string
		want              Effect
	}{
		{"web", "off", "on", EffectWider}, {"web", "on", "off", EffectNarrower}, {"web", "", "on", EffectSame}, {"web", "off", "", EffectWider},
		{"read", "", "anything", EffectWider}, {"read", "anything", "", EffectNarrower}, {"secrets", "none", "", EffectWider},
		{"net", "none", "go.dev", EffectWider}, {"net", "go.dev", "pkg.go.dev", EffectWider}, {"net", "anything", "go.dev", EffectNarrower},
	} {
		if got := EffectOf(c.limit, c.now, c.draft); got != c.want {
			t.Errorf("%s: %q to %q is %s, want %s", c.limit, c.now, c.draft, got, c.want)
		}
	}
}

func TestPolicyChangesTreatsAnAllowedListAsNamesNotAnOrder(t *testing.T) {
	list := func(words ...string) Draft {
		if len(words) == 0 {
			return Draft{}
		}
		return Draft{Allowed: Allowed{Effort: map[string][]string{"codex": words}}}
	}
	for _, c := range []struct {
		now, draft Draft
		widens     bool
	}{
		{list("high"), list("high", "low"), true}, {list("high", "low"), list("high"), false}, {list("high"), list(), true}, {list(), list("high"), false}, {list("high"), list("low"), true},
	} {
		changes := PolicyChanges(c.now, c.draft)
		if len(changes) != 1 || Widens(changes) != c.widens {
			t.Errorf("%v to %v: %+v", c.now.Allowed, c.draft.Allowed, changes)
		}
	}
	open, also := Draft{Hidden: Hidden{Open: []string{"~/.aws"}}}, Draft{Hidden: Hidden{Also: []string{"~/keys"}}}
	if !Widens(PolicyChanges(Draft{}, open)) || Widens(PolicyChanges(open, Draft{})) || Widens(PolicyChanges(Draft{}, also)) || !Widens(PolicyChanges(also, Draft{})) {
		t.Error("hidden.open must widen when it grows, and hidden.also when it shrinks")
	}
}
