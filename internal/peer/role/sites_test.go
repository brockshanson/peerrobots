package role

import (
	"slices"
	"strings"
	"testing"
)

func withNet(net string) (*Role, error) {
	text := strings.NewReplacer("net: none", "net: "+net, "read: anything", "read: worktree").Replace(criticText)
	return Parse([]byte(text))
}

func TestNetTakesExactSites(t *testing.T) {
	r, err := withNet("[proxy.golang.org, go.dev]")
	if err != nil || !slices.Equal(r.Sites(), []string{"go.dev", "proxy.golang.org"}) {
		t.Fatalf("sites %v err %v", r.Sites(), err)
	}
	if got := r.Limits.Summary(); !strings.Contains(got, "net=[go.dev, proxy.golang.org] ") {
		t.Errorf("summary = %s", got)
	}
	if !strings.Contains(r.Compose("brief"), "environment: go.dev, proxy.golang.org.") {
		t.Errorf("the peer is not told its sites: %s", r.Compose("brief"))
	}
	if other, err := withNet("[go.dev, proxy.golang.org]"); err != nil || other.SHA256 != r.SHA256 {
		t.Errorf("the order of the list changed the role: %v", err)
	}
	for net, want := range map[string]string{
		"[]": "use none", "[none]": "not a site", "['*.go.dev']": "not a site", "[https://go.dev]": "not a site", "['go.dev:443']": "not a site",
		"[Go.dev]": "not a site", "[127.0.0.1]": "not a site", "[localhost]": "not a site", "['go.dev,evil.com']": "not a site",
		"[go.dev, go.dev]": "given twice", "go.dev": "a list of sites", "open": "could send anything it can read",
		"[" + strings.Repeat("a.b, ", 40) + "c.d]": "given twice",
	} {
		if _, err := withNet(net); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("net: %s: %v, want %q", net, err, want)
		}
	}
}

func TestNamedSitesAreHeldExactly(t *testing.T) {
	r, err := withNet("[go.dev]")
	if err != nil {
		t.Fatal(err)
	}
	reach := func(sites ...string) Reach {
		got := fullReach()
		got.Bounds["read"], got.Bounds["ledger"] = Bound{Word: "worktree", Held: true}, Bound{Word: "none", Held: true}
		got.Bounds["write"], got.Bounds["net"] = Bound{Word: "scratch", Held: true}, Bound{Word: "none", Held: true}
		if got.Sites = sites; len(sites) > 0 {
			got.Bounds["net"] = Bound{Word: SitesWord(sites), Held: true}
		}
		return got
	}
	policy := func(net string) Limits {
		p := Limits{}
		for _, name := range LimitNames() {
			p[name] = widest(name)
		}
		p["net"] = net
		return p
	}
	unable := reach()
	unable.NoSites = "the reason"
	for name, tc := range map[string]struct {
		policy Limits
		reach  Reach
		code   string
		want   string
	}{
		"held":                   {reach: reach("go.dev")},
		"not opened":             {reach: reach(), code: CodeNeedUnmet, want: "cannot hold codex"},
		"opened wider":           {reach: reach("go.dev", "x.com"), code: CodeNeedUnmet, want: "cannot hold codex"},
		"the seat says why":      {reach: unable, code: CodeNeedUnmet, want: "the reason"},
		"policy lists it":        {policy: policy("go.dev,x.com"), reach: reach("go.dev")},
		"policy allows anything": {policy: policy("anything"), reach: reach("go.dev")},
		"policy lists another":   {policy: policy("x.com"), reach: reach("go.dev"), code: CodeOverPolicy, want: "policy.yaml allows x.com"},
		"policy allows none":     {policy: policy("none"), reach: reach("go.dev"), code: CodeOverPolicy, want: "policy.yaml allows none"},
	} {
		got := Check(r, tc.policy, tc.reach)
		if (got == nil) != (tc.code == "") || got != nil && (got.Code != tc.code || got.Subject != "net" || !strings.Contains(got.Reason, tc.want)) {
			t.Errorf("%s: %+v", name, got)
		}
	}
	for limit, leak := range map[string]string{"read": "files outside its own folder", "secrets": "another program's secrets"} {
		wide := *r
		wide.Limits = Limits{}
		for k, v := range r.Limits {
			wide.Limits[k] = v
		}
		wide.Limits[limit] = "anything"
		if got := Check(&wide, nil, reach("go.dev")); got == nil || got.Code != CodeOverPolicy || !strings.Contains(got.Reason, leak) {
			t.Errorf("%s: anything with a site: %+v", limit, got)
		}
		if got := Check(&wide, policy("anything"), reach("go.dev")); got != nil {
			t.Errorf("%s: anything that policy.yaml allows: %+v", limit, got)
		}
	}
	if got := Check(nil, policy("x.com"), reach("go.dev")); got == nil || got.Code != CodePolicyNotHeld {
		t.Errorf("a launch that reaches a site the policy leaves out: %+v", got)
	}
	if got := Check(nil, policy("x.com"), reach()); got != nil {
		t.Errorf("an offline launch under a policy with sites: %+v", got)
	}
}

func TestARoleWithAWayOutSaysSo(t *testing.T) {
	for net, want := range map[string]string{"none": "", "anything": "", "[go.dev]": "to the sites it names."} {
		r, err := withNet(net)
		if err != nil || !strings.HasSuffix(r.Leaves(), want) || (want == "") != (r.Leaves() == "") {
			t.Errorf("net: %s: %q err %v", net, r.Leaves(), err)
		}
	}
	r, err := Load("", "researcher")
	if err != nil || !strings.Contains(r.Leaves(), "anything it can read, including attachments, to the web.") {
		t.Errorf("researcher: %q err %v", r.Leaves(), err)
	}
}
