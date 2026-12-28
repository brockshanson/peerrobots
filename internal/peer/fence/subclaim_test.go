package fence

import (
	"encoding/json"
	"strings"
	"testing"
)

func honestNetSubClaims() []SubClaim {
	return []SubClaim{
		{Name: SubNetLocal, Mode: "deny", Enforcement: Enforced, EnforcedBy: EnforcerPeer},
		{Name: SubNetMediated, Mode: "deny", Enforcement: Honor, EnforcedBy: EnforcerNone},
	}
}

func netWith(mode string, enf Enforcement, subs []SubClaim) map[Slat]SlatProfile {
	return map[Slat]SlatProfile{
		SlatNet: {Mode: mode, Enforcement: enf, SubClaims: subs},
	}
}

func findingKinds(findings []SubClaimFinding) string {
	parts := make([]string, len(findings))
	for i, f := range findings {
		parts[i] = f.Error()
	}
	return strings.Join(parts, " | ")
}

func TestCheckSubClaims_SilenceAndHonestyBothPass(t *testing.T) {
	silent := map[Slat]SlatProfile{}
	for _, slat := range AllSlats {
		silent[slat] = SlatProfile{Mode: "deny", Enforcement: Honor}
	}
	if got := CheckSubClaims(silent); len(got) != 0 {
		t.Fatalf("a profile with no sub-claims anywhere must be clean; got %s", findingKinds(got))
	}

	if got := CheckSubClaims(netWith("deny", Honor, honestNetSubClaims())); len(got) != 0 {
		t.Fatalf("honest decomposition flagged: %s", findingKinds(got))
	}
}

func TestCheckSubClaims_EnforcementOverClaim(t *testing.T) {
	got := CheckSubClaims(netWith("deny", Enforced, honestNetSubClaims()))
	if len(got) != 1 {
		t.Fatalf("want exactly one finding for an enforced parent over an honor half; got %d: %s", len(got), findingKinds(got))
	}
	if got[0].Kind != "over-claim" {
		t.Fatalf("want kind over-claim, got %q (%s)", got[0].Kind, got[0].Error())
	}
	if !strings.Contains(got[0].Message, string(SubNetMediated)) {
		t.Fatalf("the finding must name the weakest half so a reader knows which one caps the slat; got %q", got[0].Message)
	}

	if got := CheckSubClaims(netWith("deny", Brokered, honestNetSubClaims())); len(got) != 1 {
		t.Fatalf("a brokered parent over an honor half is an over-claim; got %d findings: %s", len(got), findingKinds(got))
	}
	bothBrokered := []SubClaim{
		{Name: SubNetLocal, Mode: "deny", Enforcement: Brokered, EnforcedBy: EnforcerPeer},
		{Name: SubNetMediated, Mode: "deny", Enforcement: Brokered, EnforcedBy: EnforcerProvider},
	}
	if got := CheckSubClaims(netWith("deny", Brokered, bothBrokered)); len(got) != 0 {
		t.Fatalf("a brokered parent over two brokered halves is honest; got %s", findingKinds(got))
	}
	if got := CheckSubClaims(netWith("deny", Honor, bothBrokered)); len(got) != 0 {
		t.Fatalf("an honor parent over brokered halves under-claims, which is honest; got %s", findingKinds(got))
	}
}

func TestCheckSubClaims_ModeOverClaim(t *testing.T) {
	subs := honestNetSubClaims()
	subs[1].Mode = "allow"
	got := CheckSubClaims(netWith("deny", Honor, subs))
	if len(got) != 1 || got[0].Kind != "over-claim" || got[0].Name != SubNetMediated {
		t.Fatalf("want one over-claim naming %q; got %s", SubNetMediated, findingKinds(got))
	}

	if got := CheckSubClaims(netWith("allow", Honor, subs)); len(got) != 0 {
		t.Fatalf("a half no wider than its parent is honest; got %s", findingKinds(got))
	}
}

func TestCheckSubClaims_PartialDecompositionIsAFinding(t *testing.T) {
	only := honestNetSubClaims()[:1]
	got := CheckSubClaims(netWith("deny", Enforced, only))
	var sawMissing bool
	for _, f := range got {
		if f.Name == SubNetMediated && f.Kind == "malformed" && strings.Contains(f.Message, "missing") {
			sawMissing = true
		}
	}
	if !sawMissing {
		t.Fatalf("a decomposition naming only %q must flag %q as missing; got %s", SubNetLocal, SubNetMediated, findingKinds(got))
	}
}

func TestCheckSubClaims_Malformed(t *testing.T) {
	cases := []struct {
		name  string
		slats map[Slat]SlatProfile
		want  string
	}{
		{
			name:  "a slat outside the closed decomposable set may not decompose at all",
			slats: map[Slat]SlatProfile{SlatFS: {Mode: "readonly", Enforcement: Honor, SubClaims: honestNetSubClaims()}},
			want:  "not decomposable",
		},
		{
			name: "unknown sub-claim name",
			slats: netWith("deny", Honor, []SubClaim{
				{Name: "net-telepathic", Mode: "deny", Enforcement: Honor, EnforcedBy: EnforcerNone},
				honestNetSubClaims()[0], honestNetSubClaims()[1],
			}),
			want: "unknown sub-claim name",
		},
		{
			name: "the same half declared twice",
			slats: netWith("deny", Honor, []SubClaim{
				honestNetSubClaims()[0], honestNetSubClaims()[0], honestNetSubClaims()[1],
			}),
			want: "declared more than once",
		},
		{
			name: "a mode outside the parent slat's own enum",
			slats: netWith("deny", Honor, []SubClaim{
				{Name: SubNetLocal, Mode: "worktree", Enforcement: Enforced, EnforcedBy: EnforcerPeer},
				honestNetSubClaims()[1],
			}),
			want: "unknown mode",
		},
		{
			name: "an enforcement outside the lattice",
			slats: netWith("deny", Honor, []SubClaim{
				{Name: SubNetLocal, Mode: "deny", Enforcement: "sandboxed", EnforcedBy: EnforcerPeer},
				honestNetSubClaims()[1],
			}),
			want: "unknown enforcement",
		},
		{
			name: "honor naming an enforcer it does not have",
			slats: netWith("deny", Honor, []SubClaim{
				honestNetSubClaims()[0],
				{Name: SubNetMediated, Mode: "deny", Enforcement: Honor, EnforcedBy: EnforcerProvider},
			}),
			want: "must carry enforced_by",
		},
		{
			name: "enforced naming no enforcer",
			slats: netWith("deny", Honor, []SubClaim{
				{Name: SubNetLocal, Mode: "deny", Enforcement: Enforced, EnforcedBy: EnforcerNone},
				honestNetSubClaims()[1],
			}),
			want: "names no enforcer",
		},
		{
			name: "an enforcer outside the closed set",
			slats: netWith("deny", Honor, []SubClaim{
				{Name: SubNetLocal, Mode: "deny", Enforcement: Enforced, EnforcedBy: "openai"},
				honestNetSubClaims()[1],
			}),
			want: "unknown enforced_by",
		},
		{
			name: "a scope with nobody to enforce it is prose",
			slats: netWith("deny", Honor, []SubClaim{
				honestNetSubClaims()[0],
				{Name: SubNetMediated, Mode: "deny", Enforcement: Honor, EnforcedBy: EnforcerNone,
					Scope: []string{"api.github.com"}},
			}),
			want: "an unenforced scope is prose",
		},
		{
			name: "an empty scope target",
			slats: netWith("deny", Honor, []SubClaim{
				{Name: SubNetLocal, Mode: "deny", Enforcement: Enforced, EnforcedBy: EnforcerPeer,
					Scope: []string{"api.github.com", "  "}},
				honestNetSubClaims()[1],
			}),
			want: "scope carries an empty target",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := CheckSubClaims(tc.slats)
			if len(got) == 0 {
				t.Fatalf("want a finding containing %q, got none", tc.want)
			}
			if !strings.Contains(findingKinds(got), tc.want) {
				t.Fatalf("want a finding containing %q; got %s", tc.want, findingKinds(got))
			}
		})
	}
}

func TestCheckSubClaims_ScopeIsAcceptedWhenSomethingEnforcesIt(t *testing.T) {
	scoped := []SubClaim{
		honestNetSubClaims()[0],
		{Name: SubNetMediated, Mode: "allow", Enforcement: Enforced, EnforcedBy: EnforcerProvider,
			Scope: []string{"docs.anthropic.com", "pkg.go.dev"}},
	}
	if got := CheckSubClaims(netWith("allow", Honor, scoped)); len(got) != 0 {
		t.Fatalf("a provider-enforced, domain-scoped allow must validate today; got %s", findingKinds(got))
	}
}

func TestCheckSubClaims_IsDeterministic(t *testing.T) {
	slats := map[Slat]SlatProfile{
		SlatNet: {Mode: "deny", Enforcement: Enforced, SubClaims: honestNetSubClaims()},
		SlatFS:  {Mode: "readonly", Enforcement: Honor, SubClaims: honestNetSubClaims()},
	}
	first := findingKinds(CheckSubClaims(slats))
	for i := 0; i < 8; i++ {
		if got := findingKinds(CheckSubClaims(slats)); got != first {
			t.Fatalf("CheckSubClaims is not deterministic across runs:\n first: %s\n  then: %s", first, got)
		}
	}
	if !strings.HasPrefix(first, `fence: limit "fs"`) {
		t.Fatalf("findings must come back in AllSlats order (fs before net); got %s", first)
	}
}

func TestGrant_CarriesSubClaimsAndClampsTheirMode(t *testing.T) {
	ceil := Ceiling{}
	for _, slat := range AllSlats {
		ceil[slat] = SlatProfile{Mode: MinimalRequest()[slat], Enforcement: Enforced}
	}
	ceil[SlatNet] = SlatProfile{Mode: "allow", Enforcement: Honor, SubClaims: []SubClaim{
		{Name: SubNetLocal, Mode: "allow", Enforcement: Enforced, EnforcedBy: EnforcerPeer},
		{Name: SubNetMediated, Mode: "allow", Enforcement: Honor, EnforcedBy: EnforcerNone},
	}}

	granted, err := Grant(MinimalRequest(), ceil)
	if err != nil {
		t.Fatalf("Grant: %v", err)
	}
	net := granted[SlatNet]
	if len(net.SubClaims) != 2 {
		t.Fatalf("granted profile dropped the ceiling's sub-claims; got %+v", net.SubClaims)
	}
	for _, sub := range net.SubClaims {
		if sub.Mode != "deny" {
			t.Fatalf("sub-claim %q kept mode %q after a narrower grant of %q — a granted profile must never carry a "+
				"half wider than its own parent", sub.Name, sub.Mode, net.Mode)
		}
	}
	if net.SubClaims[0].Enforcement != Enforced || net.SubClaims[1].Enforcement != Honor {
		t.Fatalf("Grant altered an enforcement claim while narrowing a mode: %+v", net.SubClaims)
	}
	if got := CheckSubClaims(map[Slat]SlatProfile(granted)); len(got) != 0 {
		t.Fatalf("a granted profile must be self-consistent; got %s", findingKinds(got))
	}

	if ceil[SlatNet].SubClaims[0].Mode != "allow" {
		t.Fatalf("Grant mutated the caller's ceiling in place; sub-claim mode is now %q", ceil[SlatNet].SubClaims[0].Mode)
	}
}

func TestSlatProfile_SubClaimsAreOmittedWhenEmpty(t *testing.T) {
	out, err := json.Marshal(SlatProfile{Mode: "deny", Enforcement: Honor})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(out), "sub_claims") {
		t.Fatalf("an undecomposed slat must not emit sub_claims at all; got %s", out)
	}
	if string(out) != `{"mode":"deny","enforcement":"honor"}` {
		t.Fatalf("the silent shape changed; got %s", out)
	}

	out, err = json.Marshal(SlatProfile{Mode: "deny", Enforcement: Honor, SubClaims: honestNetSubClaims()})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, want := range []string{`"sub_claims"`, `"name":"net-local"`, `"enforced_by":"peer"`, `"enforced_by":"none"`} {
		if !strings.Contains(string(out), want) {
			t.Fatalf("decomposed slat JSON is missing %s; got %s", want, out)
		}
	}
	if strings.Contains(string(out), `"scope"`) {
		t.Fatalf("an unscoped sub-claim must omit scope; got %s", out)
	}
}

func TestRequestHasNoSubClaimSurface(t *testing.T) {
	out, err := json.Marshal(MinimalRequest())
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(out), "sub_claim") {
		t.Fatalf("fence.Request must gain nothing from sample0061 — no caller can control net-mediated on any "+
			"seat, so a request field for it could be neither honored nor refused. Got %s", out)
	}
	var round map[string]map[string]any
	if err := json.Unmarshal(out, &round); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for slat, obj := range round {
		if len(obj) != 1 {
			t.Fatalf("request slat %q carries %d keys, want exactly one (`mode`): %v", slat, len(obj), obj)
		}
	}
}
