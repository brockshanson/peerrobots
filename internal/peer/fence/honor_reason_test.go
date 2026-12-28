package fence

import (
	"strings"
	"testing"
)

func honorFindingKinds(findings []HonorReasonFinding) string {
	parts := make([]string, len(findings))
	for i, f := range findings {
		parts[i] = f.Error()
	}
	return strings.Join(parts, " | ")
}

func TestCheckHonorReasons_CleanProfilesProduceNoFindings(t *testing.T) {
	cases := map[string]map[Slat]SlatProfile{
		"enforced, no reason": {
			SlatFS: {Mode: "readonly", Enforcement: Enforced},
		},
		"brokered, no reason": {
			SlatLedger: {Mode: "write", Enforcement: Brokered},
		},
		"honor with reason": {
			SlatSecrets: {Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnmeasured},
		},
		"degenerate profile — mode unknown exempts honor with no reason": {
			SlatFS: {Mode: ModeUnknown, Enforcement: Honor},
		},
		"honor parent with a single honor sub-claim — reason matches roll-up": {
			SlatNet: {Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnbuilt, SubClaims: []SubClaim{
				{Name: SubNetLocal, Mode: "deny", Enforcement: Enforced, EnforcedBy: EnforcerPeer},
				{Name: SubNetMediated, Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnbuilt, EnforcedBy: EnforcerNone},
			}},
		},
		"honor parent, BOTH halves honor and disagree — parent takes the farther class": {
			SlatNet: {Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnbuilt, SubClaims: []SubClaim{
				{Name: SubNetLocal, Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnmeasured, EnforcedBy: EnforcerNone},
				{Name: SubNetMediated, Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnbuilt, EnforcedBy: EnforcerNone},
			}},
		},
	}
	for name, profile := range cases {
		t.Run(name, func(t *testing.T) {
			if findings := CheckHonorReasons(profile); len(findings) != 0 {
				t.Fatalf("expected zero findings, got: %s", honorFindingKinds(findings))
			}
		})
	}
}

func TestCheckHonorReasons_HonorWithNoReasonIsAFinding(t *testing.T) {
	profile := map[Slat]SlatProfile{
		SlatFS: {Mode: "worktree", Enforcement: Honor},
	}
	findings := CheckHonorReasons(profile)
	if len(findings) != 1 || findings[0].Kind != "missing" {
		t.Fatalf("expected exactly one 'missing' finding, got: %s", honorFindingKinds(findings))
	}
}

func TestCheckHonorReasons_ModeUnknownExemptsTheMissingRule(t *testing.T) {
	profile := map[Slat]SlatProfile{
		SlatFS: {Mode: ModeUnknown, Enforcement: Honor},
	}
	if findings := CheckHonorReasons(profile); len(findings) != 0 {
		t.Fatalf("expected mode:unknown to exempt the missing-reason rule, got: %s", honorFindingKinds(findings))
	}
}

func TestCheckHonorReasons_ReasonOnANonHonorCellIsAFinding(t *testing.T) {
	profile := map[Slat]SlatProfile{
		SlatFS: {Mode: "readonly", Enforcement: Enforced, HonorReason: ReasonUnmeasured},
	}
	findings := CheckHonorReasons(profile)
	if len(findings) != 1 || findings[0].Kind != "unpaired" {
		t.Fatalf("expected exactly one 'unpaired' finding, got: %s", honorFindingKinds(findings))
	}
}

func TestCheckHonorReasons_SubClaimMissingReasonIsAFinding(t *testing.T) {
	profile := map[Slat]SlatProfile{
		SlatNet: {Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnbuilt, SubClaims: []SubClaim{
			{Name: SubNetLocal, Mode: "deny", Enforcement: Enforced, EnforcedBy: EnforcerPeer},
			{Name: SubNetMediated, Mode: "deny", Enforcement: Honor, EnforcedBy: EnforcerNone},
		}},
	}
	findings := CheckHonorReasons(profile)
	if len(findings) != 1 || findings[0].Kind != "missing" || findings[0].Name != SubNetMediated {
		t.Fatalf("expected exactly one 'missing' finding on net-mediated, got: %s", honorFindingKinds(findings))
	}
}

func TestCheckHonorReasons_SubClaimReasonOnNonHonorIsAFinding(t *testing.T) {
	profile := map[Slat]SlatProfile{
		SlatNet: {Mode: "deny", Enforcement: Enforced, SubClaims: []SubClaim{
			{Name: SubNetLocal, Mode: "deny", Enforcement: Enforced, HonorReason: ReasonUnset, EnforcedBy: EnforcerPeer},
			{Name: SubNetMediated, Mode: "deny", Enforcement: Enforced, EnforcedBy: EnforcerPeer},
		}},
	}
	findings := CheckHonorReasons(profile)
	if len(findings) != 1 || findings[0].Kind != "unpaired" || findings[0].Name != SubNetLocal {
		t.Fatalf("expected exactly one 'unpaired' finding on net-local, got: %s", honorFindingKinds(findings))
	}
}

func TestCheckHonorReasons_UnderivedOnASubClaimIsAFinding(t *testing.T) {
	profile := map[Slat]SlatProfile{
		SlatNet: {Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnderived, SubClaims: []SubClaim{
			{Name: SubNetLocal, Mode: "deny", Enforcement: Enforced, EnforcedBy: EnforcerPeer},
			{Name: SubNetMediated, Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnderived, EnforcedBy: EnforcerNone},
		}},
	}
	findings := CheckHonorReasons(profile)
	var got []string
	for _, f := range findings {
		got = append(got, f.Kind)
	}
	found := false
	for _, k := range got {
		if k == "underived-on-subclaim" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected an 'underived-on-subclaim' finding, got: %s", honorFindingKinds(findings))
	}
}

func TestCheckHonorReasons_RollupMismatchIsAFinding(t *testing.T) {
	profile := map[Slat]SlatProfile{
		SlatNet: {Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnset, SubClaims: []SubClaim{
			{Name: SubNetLocal, Mode: "deny", Enforcement: Enforced, EnforcedBy: EnforcerPeer},
			{Name: SubNetMediated, Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnbuilt, EnforcedBy: EnforcerNone},
		}},
	}
	findings := CheckHonorReasons(profile)
	if len(findings) != 1 || findings[0].Kind != "rollup-mismatch" {
		t.Fatalf("expected exactly one 'rollup-mismatch' finding, got: %s", honorFindingKinds(findings))
	}
}

func TestCheckHonorReasons_RollupPicksFartherClassOnDisagreement(t *testing.T) {
	wrongParent := map[Slat]SlatProfile{
		SlatNet: {Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnmeasured, SubClaims: []SubClaim{
			{Name: SubNetLocal, Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnset, EnforcedBy: EnforcerNone},
			{Name: SubNetMediated, Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnmeasured, EnforcedBy: EnforcerNone},
		}},
	}
	if findings := CheckHonorReasons(wrongParent); len(findings) == 0 {
		t.Fatal("expected a rollup-mismatch finding when the parent picks the nearer-to-enforced class")
	}

	rightParent := map[Slat]SlatProfile{
		SlatNet: {Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnset, SubClaims: []SubClaim{
			{Name: SubNetLocal, Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnset, EnforcedBy: EnforcerNone},
			{Name: SubNetMediated, Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnmeasured, EnforcedBy: EnforcerNone},
		}},
	}
	if findings := CheckHonorReasons(rightParent); len(findings) != 0 {
		t.Fatalf("expected zero findings when the parent picks the farther-from-enforced class, got: %s", honorFindingKinds(findings))
	}
}

func TestHonorReasonTally_ZeroClassesPinned(t *testing.T) {
	if ReasonStructural != "structural" {
		t.Fatalf("ReasonStructural = %q, want %q", ReasonStructural, "structural")
	}
	if ReasonUnderived != "underived" {
		t.Fatalf("ReasonUnderived = %q, want %q", ReasonUnderived, "underived")
	}
}

func TestGrant_CarriesHonorReasonFromCeiling(t *testing.T) {
	ceil := Ceiling{
		SlatFS:       {Mode: "readonly", Enforcement: Enforced},
		SlatLedger:   {Mode: "none", Enforcement: Enforced},
		SlatNet:      {Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnbuilt},
		SlatServices: {Mode: "deny", Enforcement: Enforced},
		SlatSecrets:  {Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnmeasured},
	}
	granted, err := Grant(MinimalRequest(), ceil)
	if err != nil {
		t.Fatalf("Grant: %v", err)
	}
	if got := granted[SlatNet].HonorReason; got != ReasonUnbuilt {
		t.Errorf("granted net HonorReason = %q, want %q", got, ReasonUnbuilt)
	}
	if got := granted[SlatSecrets].HonorReason; got != ReasonUnmeasured {
		t.Errorf("granted secrets HonorReason = %q, want %q", got, ReasonUnmeasured)
	}
	if got := granted[SlatFS].HonorReason; got != "" {
		t.Errorf("granted fs HonorReason = %q, want empty (enforced carries no reason)", got)
	}
}

func TestHonorSlats_SecondReturnIsEnforcedNotHonor(t *testing.T) {
	p := Profile{
		SlatFS:       {Mode: "readonly", Enforcement: Enforced},
		SlatLedger:   {Mode: "write", Enforcement: Brokered},
		SlatNet:      {Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnbuilt},
		SlatServices: {Mode: "deny", Enforcement: Enforced},
		SlatSecrets:  {Mode: "deny", Enforcement: Honor, HonorReason: ReasonUnmeasured},
	}
	honor, enforced := HonorSlats(p)
	if len(honor) != 2 {
		t.Fatalf("honor = %v, want 2 slats (net, secrets)", honor)
	}
	if len(enforced) != 3 {
		t.Fatalf("enforced = %v, want 3 slats (fs, ledger, services)", enforced)
	}
}
