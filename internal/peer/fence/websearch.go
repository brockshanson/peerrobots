package fence

import "fmt"

const webSearchScope = "web search"

func (p Profile) OpenWebSearch(seat, how string) { p.openSearch(seat, "its provider", how) }

func (p Profile) OpenBorrowedSearch(seat, by, how string) {
	p.openSearch(seat, by+", which peer asks for it", how)
}

func (p Profile) openSearch(seat, through, how string) {
	net, ok := p[SlatNet]
	if !ok || net.Mode != "deny" {
		return
	}
	subs := make([]SubClaim, len(net.SubClaims))
	copy(subs, net.SubClaims)
	opened := false
	for i := range subs {
		if subs[i].Name != SubNetMediated || subs[i].Enforcement != Enforced {
			continue
		}
		opened = true
		subs[i].Mode, subs[i].Scope, subs[i].Detail = "allow", []string{webSearchScope}, Detail(how)
		subs[i].Summary = fmt.Sprintf("Allowed by the role: %s can search the web through %s. It cannot open an address itself.", seat, through)
		subs[i].How = how
	}
	if !opened {
		return
	}
	net.Mode, net.SubClaims, net.How = "allow", subs, how+"; for commands: "+PlainHow(net)
	net.Summary = fmt.Sprintf("Web search only: %s can search through %s, and commands it runs cannot reach the network.", seat, through)
	if net.Enforcement == Honor {
		net.Summary = UnenforcedSummary(SlatNet, ClassWords(net.HonorReason))
	}
	p[SlatNet] = net
}

func SearchOnly(p SlatProfile) bool {
	for _, sub := range p.SubClaims {
		if sub.Name == SubNetMediated {
			return sub.Mode == "allow" && sub.Enforcement == Enforced && len(sub.Scope) == 1 && sub.Scope[0] == webSearchScope
		}
	}
	return false
}
