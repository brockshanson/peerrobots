package fence

import (
	"fmt"
	"slices"
	"strings"
)

// OpenSites records that a seat's commands can connect only to sites. It changes
// nothing where peer does not hold their network.
func (p Profile) OpenSites(seat string, sites []string, how string) {
	net := p[SlatNet]
	i := slices.IndexFunc(net.SubClaims, func(s SubClaim) bool {
		return s.Name == SubNetLocal && s.Mode == "deny" && s.Enforcement == Enforced
	})
	if i < 0 || len(sites) == 0 {
		return
	}
	names, searches := strings.Join(sites, ", "), SearchOnly(net)
	net.SubClaims = slices.Clone(net.SubClaims)
	sub := &net.SubClaims[i]
	sub.Mode, sub.Scope, sub.How, sub.Detail = "allow", slices.Clone(sites), how, Detail(how)
	sub.Summary = clip(fmt.Sprintf("Allowed by the role: commands %s runs can connect only to these sites' servers, on port 443: %s", seat, names))
	summary := fmt.Sprintf("Named sites only: commands %s runs can connect only to the servers of %s, on port 443.", seat, names)
	if len(summary) > MaxSummaryLen {
		summary = fmt.Sprintf("Named sites only: commands %s runs can connect only to the servers of the %d sites the role lists, on port 443.", seat, len(sites))
	}
	if searches {
		summary += " It can also search the web."
	}
	net.How = how + "; for the provider's tools: " + PlainHow(net)
	net.Mode, net.Summary = "allow", summary
	if net.Enforcement == Honor {
		net.Summary = UnenforcedSummary(SlatNet, ClassWords(net.HonorReason))
	}
	p[SlatNet] = net
}

func clip(s string) string {
	if len(s) <= MaxSummaryLen {
		return s
	}
	return s[:MaxSummaryLen-3] + "..."
}

// SitesOnly lists the sites commands are held to, or nil where they are not
// held to a list.
func SitesOnly(p SlatProfile) []string {
	for _, sub := range p.SubClaims {
		if sub.Name == SubNetLocal && sub.Mode == "allow" && sub.Enforcement == Enforced {
			return sub.Scope
		}
	}
	return nil
}

func netWords(p SlatProfile) string {
	sites := SitesOnly(p)
	words := strings.Join(sites, ", ")
	if len(sites) > 2 {
		words = fmt.Sprintf("%d named sites", len(sites))
	}
	switch search := SearchOnly(p); {
	case search && words != "":
		return words + " and web search only"
	case search:
		return "web search only"
	case words != "":
		return words + " only"
	}
	return ""
}
