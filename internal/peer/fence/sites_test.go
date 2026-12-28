package fence

import (
	"slices"
	"strings"
	"testing"
)

func TestOpenSitesClaimsAListOnlyWhereCommandsAreHeld(t *testing.T) {
	many := make([]string, 32)
	for i := range many {
		many[i] = strings.Repeat("a", 40) + string(rune('a'+i%26)) + ".example.com"
	}
	for name, tc := range map[string]struct {
		local, mediated Enforcement
		sites           []string
		search          bool
		want            string
	}{
		"one":               {Enforced, Enforced, []string{"go.dev"}, false, "go.dev only"},
		"two and search":    {Enforced, Enforced, []string{"go.dev", "x.com"}, true, "go.dev, x.com and web search only"},
		"many":              {Enforced, Enforced, many, false, "32 named sites only"},
		"provider not held": {Enforced, Honor, []string{"go.dev"}, false, "not enforced"},
		"commands not held": {Honor, Enforced, []string{"go.dev"}, false, "not enforced"},
		"none":              {Enforced, Enforced, nil, false, "blocked"},
	} {
		before := searchProfile(tc.local, tc.mediated)
		p := Profile{SlatNet: before[SlatNet]}
		if tc.search {
			p.OpenWebSearch("codex", "a search flag")
		}
		p.OpenSites("codex", tc.sites, "a proxy")
		net := p[SlatNet]
		held := tc.sites
		if tc.local != Enforced {
			held = nil
		}
		if !slices.Equal(SitesOnly(net), held) || before[SlatNet].SubClaims[0].Mode != "deny" {
			t.Errorf("%s: %+v", name, net)
		}
		if got := LimitWords(SlatNet, net); !strings.HasPrefix(got, tc.want) {
			t.Errorf("%s: words = %q, want %q", name, got, tc.want)
		}
		if found := CheckSubClaims(p); len(found) != 0 {
			t.Errorf("%s: %v", name, found)
		}
		if found := CheckHonorReasons(p); len(found) != 0 {
			t.Errorf("%s: %v", name, found)
		}
		if held != nil {
			for _, text := range []string{net.Summary, net.SubClaims[0].Summary} {
				if err := CheckUserText(text, MaxSummaryLen); err != nil {
					t.Errorf("%s: %v", name, err)
				}
			}
		}
	}
}
