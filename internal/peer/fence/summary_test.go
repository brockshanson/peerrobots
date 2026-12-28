package fence

import (
	"strings"
	"testing"
)

func TestPlainSummaryFallbackStandsOnItsOwn(t *testing.T) {
	const provenance = "probe-verified: TestSomething — .agents/lane-reports/x.md"
	reasons := []HonorReason{ReasonUnset, ReasonUnbuilt, ReasonUnmeasured, ReasonUnderived, ReasonStructural, ""}
	for _, slat := range AllSlats {
		for _, e := range []Enforcement{Enforced, Brokered, Honor} {
			for _, r := range reasons {
				p := SlatProfile{Mode: "deny", Enforcement: e, HonorReason: r, Detail: Detail(provenance)}
				filled := p
				filled.Summary, filled.How = PlainSummary(slat, p), PlainHow(p)
				for _, err := range CheckProfileText(slat, filled) {
					t.Errorf("slat=%s enforcement=%s reason=%q: %v", slat, e, r, err)
				}
			}
		}
		for slat2, p := range DegenerateProfile() {
			if got := PlainSummary(slat2, p); CheckUserText(got, MaxSummaryLen) != nil || !strings.HasPrefix(got, "Unknown:") {
				t.Errorf("degenerate %s summary = %q", slat2, got)
			}
		}
	}
}

func TestPlainSummaryPrefersTheDriversOwn(t *testing.T) {
	p := SlatProfile{Mode: "deny", Enforcement: Enforced, Summary: "Enforced: mine.", How: "my how"}
	if got := PlainSummary(SlatNet, p); got != "Enforced: mine." {
		t.Errorf("PlainSummary = %q", got)
	}
	if got := PlainHow(p); got != "my how" {
		t.Errorf("PlainHow = %q", got)
	}
	sub := SubClaim{Name: SubNetLocal, Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnset, EnforcedBy: EnforcerNone}
	if got := PlainSubSummary(SlatNet, sub); !strings.HasPrefix(got, "Not enforced:") {
		t.Errorf("PlainSubSummary fallback = %q", got)
	}
	sub.Summary, sub.How = "Not enforced: x.", "y"
	if PlainSubSummary(SlatNet, sub) != "Not enforced: x." || PlainSubHow(sub) != "y" {
		t.Errorf("sub-claim text not preferred: %q / %q", PlainSubSummary(SlatNet, sub), PlainSubHow(sub))
	}
}

func TestCheckUserTextRejectsMaintainerText(t *testing.T) {
	for _, bad := range []string{
		"Enforced: see PeerRobots-test.",
		"Enforced: probe TestFoo passed.",
		"Enforced: see .agents/lane-reports/x.md.",
		"Enforced: see .context/notes.",
		"Enforced: two\nlines.",
		"",
		"Enforced: " + strings.Repeat("x", MaxSummaryLen),
	} {
		if CheckUserText(bad, MaxSummaryLen) == nil {
			t.Errorf("CheckUserText accepted %q", bad)
		}
	}
	if err := CheckUserText("Enforced: the seat cannot write files.", MaxSummaryLen); err != nil {
		t.Errorf("CheckUserText refused ordinary text: %v", err)
	}
	if err := CheckUserText(strings.Repeat("x", 3*MaxSummaryLen), 0); err != nil {
		t.Errorf("maxLen 0 should not bound length: %v", err)
	}
}

func TestCheckProfileTextCatchesAnOverClaimingSentence(t *testing.T) {
	over := SlatProfile{Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnset, Summary: "Enforced: no network.", How: "h"}
	if len(CheckProfileText(SlatNet, over)) == 0 {
		t.Error("an Enforced: sentence on a honor slat passed")
	}
	sub := SlatProfile{Mode: "deny", Enforcement: Enforced, Summary: "Enforced: ok.", How: "h",
		SubClaims: []SubClaim{{Name: SubNetMediated, Mode: "deny", Enforcement: Honor, Summary: "Enforced: tools withheld.", How: "h"}}}
	if len(CheckProfileText(SlatNet, sub)) == 0 {
		t.Error("an Enforced: sentence on a honor sub-claim passed")
	}
	noHow := SlatProfile{Mode: "deny", Enforcement: Enforced, Summary: "Enforced: ok."}
	if len(CheckProfileText(SlatNet, noHow)) == 0 {
		t.Error("a slat with no How passed")
	}
}

func TestGrantCarriesUserText(t *testing.T) {
	ceil := Ceiling{}
	for _, slat := range AllSlats {
		ceil[slat] = SlatProfile{Mode: MinimalRequest()[slat], Enforcement: Enforced,
			Summary: "Enforced: " + string(slat) + ".", How: "how " + string(slat)}
	}
	granted, err := Grant(MinimalRequest(), ceil)
	if err != nil {
		t.Fatalf("Grant: %v", err)
	}
	for _, slat := range AllSlats {
		if got := granted[slat]; got.Summary != ceil[slat].Summary || got.How != ceil[slat].How {
			t.Errorf("%s: granted summary/how = %q / %q, want the ceiling's %q / %q",
				slat, got.Summary, got.How, ceil[slat].Summary, ceil[slat].How)
		}
	}
}
