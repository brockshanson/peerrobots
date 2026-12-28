package driver

import "github.com/peerrobots/peerrobots/internal/peer/fence"

func Unmeasured(c fence.Ceiling, why string, slats ...fence.Slat) fence.Ceiling {
	out := make(fence.Ceiling, len(c))
	for slat, p := range c {
		out[slat] = p
	}
	for _, slat := range slats {
		p, ok := out[slat]
		if !ok || p.Enforcement == fence.Honor {
			continue
		}
		p.Enforcement, p.HonorReason, p.Summary = fence.Honor, fence.ReasonUnmeasured, fence.UnenforcedSummary(slat, why)
		subs := make([]fence.SubClaim, len(p.SubClaims))
		for i, s := range p.SubClaims {
			if s.Enforcement != fence.Honor {
				s.Enforcement, s.HonorReason, s.EnforcedBy, s.Scope = fence.Honor, fence.ReasonUnmeasured, fence.EnforcerNone, nil
				s.Summary = p.Summary
			}
			subs[i] = s
		}
		if p.SubClaims != nil {
			p.SubClaims = subs
		}
		out[slat] = p
	}
	return out
}
