package fence

import (
	"strings"
	"testing"
)

func searchProfile(local, mediated Enforcement) Profile {
	half := func(name SubClaimName, e Enforcement) SubClaim {
		if e == Honor {
			return SubClaim{Name: name, Mode: "deny", Enforcement: e, HonorReason: ReasonUnmeasured, EnforcedBy: EnforcerNone}
		}
		return SubClaim{Name: name, Mode: "deny", Enforcement: e, EnforcedBy: EnforcerPeer}
	}
	net := SlatProfile{Mode: "deny", Enforcement: Enforced, SubClaims: []SubClaim{half(SubNetLocal, local), half(SubNetMediated, mediated)}}
	if local == Honor || mediated == Honor {
		net.Enforcement, net.HonorReason = Honor, ReasonUnmeasured
	}
	return Profile{SlatNet: net}
}

func TestOpenWebSearchOpensOnlyTheProvidersHalf(t *testing.T) {
	for _, local := range []Enforcement{Enforced, Honor} {
		before := searchProfile(local, Enforced)
		p := Profile{SlatNet: before[SlatNet]}
		p.OpenWebSearch("codex", "a search flag")
		net := p[SlatNet]
		if !SearchOnly(net) || net.SubClaims[0].Mode != "deny" || net.SubClaims[0].Enforcement != local || before[SlatNet].SubClaims[1].Mode != "deny" {
			t.Fatalf("local %s: %+v", local, net)
		}
		if found := CheckSubClaims(p); len(found) != 0 {
			t.Errorf("local %s: %v", local, found)
		}
		if found := CheckHonorReasons(p); len(found) != 0 {
			t.Errorf("local %s: %v", local, found)
		}
		if err := CheckUserText(net.Summary, MaxSummaryLen); err != nil {
			t.Error(err)
		}
		want := map[Enforcement]string{Enforced: "web search only", Honor: "not enforced"}[local]
		if got := LimitWords(SlatNet, net); got != want {
			t.Errorf("local %s: the limits line says %q, want %q", local, got, want)
		}
		if strings.HasPrefix(net.Summary, "Web search only") != (local == Enforced) {
			t.Errorf("local %s: summary %q", local, net.Summary)
		}
	}
	p := searchProfile(Enforced, Honor)
	p.OpenWebSearch("codex", "a search flag")
	if SearchOnly(p[SlatNet]) || p[SlatNet].Mode != "deny" {
		t.Fatal("search was reported as the only opening where nothing holds the web tools")
	}
}
