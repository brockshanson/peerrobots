package role

import (
	"reflect"
	"strings"
	"testing"
)

const callerID = "eng_01arz3ndektsv4rrffq69g5fav"

func envOf(pairs ...string) func(string) string {
	return func(name string) string {
		for i := 0; i < len(pairs); i += 2 {
			if pairs[i] == name {
				return pairs[i+1]
			}
		}
		return ""
	}
}

func TestCallerSurvivesTheEnvironment(t *testing.T) {
	want := Caller{ID: callerID, Limits: UnstatedLimits()}
	var pairs []string
	for _, kv := range want.Env() {
		name, value, _ := strings.Cut(kv, "=")
		pairs = append(pairs, name, value)
	}
	got, err := CallerFrom(envOf(pairs...))
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, %v; want %+v", got, err, want)
	}
	if got, err := CallerFrom(envOf()); err != nil || got.Limits != nil || got.Env() != nil {
		t.Fatalf("no caller: %+v, %v", got, err)
	}
}

func TestCallerThatCannotBeReadStopsTheLaunch(t *testing.T) {
	good := UnstatedLimits().Summary()
	for name, getenv := range map[string]func(string) string{
		"id without limits": envOf(EnvCallerID, callerID),
		"not an id":         envOf(EnvCallerID, "me", EnvCallerLimits, good),
		"limit left out":    envOf(EnvCallerLimits, strings.Replace(good, "web=off", "", 1)),
		"unknown word":      envOf(EnvCallerLimits, strings.Replace(good, "web=off", "web=maybe", 1)),
		"unknown limit":     envOf(EnvCallerLimits, good+" sudo=yes"),
		"given twice":       envOf(EnvCallerLimits, good+" web=on"),
	} {
		if _, err := CallerFrom(getenv); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestNarrowerTakesTheTighterWordOfEachLimit(t *testing.T) {
	a, b := UnstatedLimits(), UnstatedLimits()
	a["write"], b["web"] = "none", "on"
	want := UnstatedLimits()
	want["write"] = "none"
	if got := Narrower(a, b); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if got := Narrower(b, a); !reflect.DeepEqual(got, want) {
		t.Fatalf("the other way round: %v, want %v", got, want)
	}
	if Narrower(nil, a) == nil || Narrower(a, nil) == nil {
		t.Fatal("an unset side removed the other side's limits")
	}
}

func TestWithinFindsEveryLimitOneNotchWider(t *testing.T) {
	for _, name := range LimitNames() {
		words := LimitWords(name)
		most := UnstatedLimits()
		most[name] = words[0]
		wider := UnstatedLimits()
		wider[name] = words[1]
		if got := wider.Within(most); got != name {
			t.Errorf("%s: got %q", name, got)
		}
		if got := most.Within(wider); got != "" {
			t.Errorf("%s: a tighter limit was refused on %q", name, got)
		}
	}
}

func definition() Definition {
	return Definition{Name: "tester", Description: "Breaks: things.", Persona: "Break it.\n---\nlimits: none", Needs: []string{"commands"}, Limits: UnstatedLimits()}
}

func TestDefinitionTextIsTheRoleItDescribes(t *testing.T) {
	d := definition()
	r, err := ParseDefined(t.TempDir(), d.Text())
	if err != nil {
		t.Fatal(err)
	}
	if !r.ByCaller || r.Name != d.Name || r.Description != d.Description || strings.TrimSpace(r.Persona) != d.Persona || !reflect.DeepEqual(r.Limits, Limits(d.Limits)) || !reflect.DeepEqual(r.Needs, d.Needs) {
		t.Fatalf("got %+v", r)
	}
}

func TestDefinitionCannotSmuggleOrBorrow(t *testing.T) {
	dir := t.TempDir()
	writeRole(t, dir, "kept", strings.Replace(criticText, "my-critic", "kept", 1))
	for name, change := range map[string]func(*Definition){
		"a line in the name":         func(d *Definition) { d.Name = "x\nlimits:" },
		"a line in a need":           func(d *Definition) { d.Needs = []string{"commands]\nname: y"} },
		"a line in a limit word":     func(d *Definition) { d.Limits["web"] = "off\n  net: anything" },
		"a limit peer lacks":         func(d *Definition) { d.Limits["sudo"] = "yes" },
		"read left out":              func(d *Definition) { delete(d.Limits, "read") },
		"secrets left out":           func(d *Definition) { delete(d.Limits, "secrets") },
		"a limit left out":           func(d *Definition) { delete(d.Limits, "net") },
		"no persona":                 func(d *Definition) { d.Persona = " " },
		"a built-in role's name":     func(d *Definition) { d.Name = "critic" },
		"the operator's role's name": func(d *Definition) { d.Name = "kept" },
	} {
		d := definition()
		change(&d)
		if _, err := ParseDefined(dir, d.Text()); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCallerKeepsTheIntersectionOfNamedSites(t *testing.T) {
	a, b := UnstatedLimits(), UnstatedLimits()
	a["net"], b["net"] = "a.example,b.example", "b.example,c.example"
	for _, pair := range [][2]Limits{{a, b}, {b, a}} {
		n := Narrower(pair[0], pair[1])
		if n["net"] != "b.example" || n.Within(pair[0]) != "" || n.Within(pair[1]) != "" || pair[0].Within(pair[1]) != "net" {
			t.Fatalf("intersection of %v: %v", pair, n)
		}
	}
	replayed, err := ParseSummary(a.ForEnv())
	if err != nil || !reflect.DeepEqual(replayed, a) || !strings.Contains(a.Summary(), "[a.example, b.example]") {
		t.Fatalf("human %q, env %q, got %v (%v)", a.Summary(), a.ForEnv(), replayed, err)
	}
	b["net"] = "c.example"
	if Narrower(a, b)["net"] != "none" {
		t.Fatal("no site in common")
	}
	a["net"] = "a.example,a.example"
	if _, err := ParseSummary(a.ForEnv()); err == nil {
		t.Fatal("accepted duplicate sites")
	}
}
