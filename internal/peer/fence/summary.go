package fence

import (
	"fmt"
	"strings"
)

// MaxSummaryLen bounds one Summary sentence. A line longer than this has
// stopped being one sentence a user reads and become a paragraph they skip.
const MaxSummaryLen = 200

var userTextForbidden = []string{"PeerRobots-", "Test", ".agents/", ".context/"}

// CheckUserText reports why s is not fit to print as user-facing fence text,
// or nil. maxLen <= 0 means no length bound (How carries no cap; Summary is
// checked with MaxSummaryLen).
func CheckUserText(s string, maxLen int) error {
	if strings.TrimSpace(s) == "" {
		return fmt.Errorf("empty")
	}
	if maxLen > 0 && len(s) > maxLen {
		return fmt.Errorf("%d chars, over the %d-char bound", len(s), maxLen)
	}
	if strings.ContainsAny(s, "\n\r") {
		return fmt.Errorf("contains a line break")
	}
	for _, bad := range userTextForbidden {
		if strings.Contains(s, bad) {
			return fmt.Errorf("contains %q, which is maintainer provenance, not user text", bad)
		}
	}
	return nil
}

// Exposure says, per slat, what a seat may be able to do when nothing holds
// that slat — the half of an honor sentence that tells a user what to assume.
func Exposure(slat Slat) string {
	switch slat {
	case SlatFS:
		return "write anywhere your account can"
	case SlatLedger:
		return "change the issue ledger directly"
	case SlatNet:
		return "reach the network"
	case SlatServices:
		return "connect to services running on this machine"
	case SlatSecrets:
		return "read your environment variables"
	}
	return "act outside the requested boundary"
}

// ClassWords renders a HonorReason in plain words, for the generic sentence
// and for readers who do not know the class vocabulary.
func ClassWords(r HonorReason) string {
	switch r {
	case ReasonUnmeasured:
		return "a mechanism is wired but has not been verified here"
	case ReasonUnset:
		return "a control exists but peer does not switch it on here"
	case ReasonUnbuilt:
		return "no mechanism exists for this agent"
	case ReasonUnderived:
		return "it follows from the other limits"
	case ReasonStructural:
		return "nothing can enforce it"
	}
	return "no mechanism backs it"
}

// UnenforcedSummary is the sentence for a slat that falls to honor for a
// reason the user should hear: "Not enforced: <why>; treat the seat as able
// to <exposure>." why is a short clause in user terms.
func UnenforcedSummary(slat Slat, why string) string {
	return fmt.Sprintf("Not enforced: %s; treat the agent as able to %s.", why, Exposure(slat))
}

// PlainSummary is the one sentence the help surface prints for a slat: the
// driver's own Summary when it wrote one, otherwise a generic sentence built
// only from the structured fields. It never falls back to Detail.
func PlainSummary(slat Slat, p SlatProfile) string {
	if p.Summary != "" {
		return p.Summary
	}
	if p.Mode == ModeUnknown {
		return "Unknown: no fence was derived for this run, so nothing is enforced."
	}
	switch p.Enforcement {
	case Enforced:
		return fmt.Sprintf("Enforced: a mechanism peer sets up holds this agent to %q.", p.Mode)
	case Brokered:
		return "Brokered: the agent cannot act on this directly; peer applies its requests when you harvest."
	}
	return UnenforcedSummary(slat, ClassWords(p.HonorReason))
}

// PlainHow is the mechanism text for a slat: the driver's How, or a generic
// line naming the enforcement kind when it wrote none.
func PlainHow(p SlatProfile) string {
	if p.How != "" {
		return p.How
	}
	return genericHow(p.Enforcement, p.HonorReason)
}

// PlainSubSummary is PlainSummary for one half of a slat.
func PlainSubSummary(slat Slat, s SubClaim) string {
	if s.Summary != "" {
		return s.Summary
	}
	return PlainSummary(slat, SlatProfile{Mode: s.Mode, Enforcement: s.Enforcement, HonorReason: s.HonorReason})
}

// PlainSubHow is PlainHow for one half of a slat.
func PlainSubHow(s SubClaim) string {
	if s.How != "" {
		return s.How
	}
	return genericHow(s.Enforcement, s.HonorReason)
}

func genericHow(e Enforcement, r HonorReason) string {
	switch e {
	case Enforced:
		return "enforced by the agent's driver; no mechanism description recorded"
	case Brokered:
		return "brokered: the agent records intents and peer applies them on harvest"
	}
	return "nothing enforces this: " + ClassWords(r)
}

var summaryLead = map[Enforcement]string{
	Enforced: "Enforced:",
	Brokered: "Brokered:",
	Honor:    "Not enforced:",
}

// CheckProfileText reports every way one slat's user-facing text falls
// short: a Summary or How the driver did not write, text that is not fit to
// print (CheckUserText), or a Summary whose lead word disagrees with the
// slat's own enforcement. The same checks run on every sub-claim. Drivers
// pin it over every ceiling they can derive.
func CheckProfileText(slat Slat, p SlatProfile) []error {
	var errs []error
	errs = append(errs, checkText(string(slat), p.Enforcement, p.Summary, p.How)...)
	for _, sub := range p.SubClaims {
		errs = append(errs, checkText(string(slat)+"/"+string(sub.Name), sub.Enforcement, sub.Summary, sub.How)...)
	}
	return errs
}

func checkText(label string, e Enforcement, summary, how string) []error {
	var errs []error
	if err := CheckUserText(summary, MaxSummaryLen); err != nil {
		errs = append(errs, fmt.Errorf("%s: summary %q: %v", label, summary, err))
	}
	if err := CheckUserText(how, 0); err != nil {
		errs = append(errs, fmt.Errorf("%s: how %q: %v", label, how, err))
	}
	if lead := summaryLead[e]; summary != "" && !strings.HasPrefix(summary, lead) {
		errs = append(errs, fmt.Errorf("%s: enforcement %q but summary does not open with %q: %q", label, e, lead, summary))
	}
	return errs
}

// PlatformName renders a GOOS value the way a user names the platform.
func PlatformName(goos string) string {
	switch goos {
	case "darwin":
		return "macOS"
	case "linux":
		return "Linux"
	case "windows":
		return "Windows"
	case "":
		return "an unknown platform"
	}
	return goos
}
