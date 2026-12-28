package fence

import (
	"strings"
	"testing"
)

func profile(enf map[Slat]Enforcement) Profile {
	p := Profile{}
	for _, s := range AllSlats {
		e, ok := enf[s]
		if !ok {
			e = Enforced
		}
		p[s] = SlatProfile{Enforcement: e}
	}
	return p
}

func TestWarningLine_DistinguishesSeatsWithDifferentPostures(t *testing.T) {
	codexish := WarningLine("codex", profile(map[Slat]Enforcement{
		SlatLedger: Honor, SlatSecrets: Honor,
	}))
	consultish := WarningLine("claude", profile(map[Slat]Enforcement{
		SlatLedger: Honor, SlatNet: Honor,
		SlatServices: Honor, SlatSecrets: Honor,
	}))
	if codexish == consultish {
		t.Fatalf("two different postures produced the same warning: %s", codexish)
	}
	for _, want := range []string{"ledger", "secrets", "enforced: writes"} {
		if !strings.Contains(codexish, want) {
			t.Errorf("codex line missing %q: %s", want, codexish)
		}
	}
	if strings.Contains(codexish, "net") && !strings.Contains(codexish, "enforced: writes, net, services") {
		t.Errorf("net listed on the wrong side: %s", codexish)
	}
}

func TestWarningLine_DowngradeChangesTheLine(t *testing.T) {
	before := WarningLine("codex", profile(map[Slat]Enforcement{SlatSecrets: Honor}))
	after := WarningLine("codex", profile(map[Slat]Enforcement{SlatSecrets: Honor, SlatNet: Honor}))
	if before == after {
		t.Fatal("downgrading net to honor did not change the spawn-time warning")
	}
	if !strings.Contains(after, "net") {
		t.Errorf("downgraded slat unnamed: %s", after)
	}
}

func TestWarningLine_EmptyWhenNothingIsMerelyHonored(t *testing.T) {
	if got := WarningLine("codex", profile(map[Slat]Enforcement{SlatLedger: Brokered})); got != "" {
		t.Errorf("warned with no honor slat: %s", got)
	}
}

func TestWarningLine_KeepsTheContractualWarningShapeWithoutTheSelfCitation(t *testing.T) {
	got := WarningLine("codex", profile(map[Slat]Enforcement{SlatSecrets: Honor}))
	if !strings.HasPrefix(got, "peer: warning:") {
		t.Errorf("lost the contracts §5 warning shape: %s", got)
	}
	if strings.Contains(got, "contracts §5") {
		t.Errorf("sample0138 cut this token; it should not reappear: %s", got)
	}
	if !strings.Contains(got, "secrets") {
		t.Errorf("lost the honor-slat naming the citation used to trail: %s", got)
	}
}

func TestWarningLine_AgreesWithHasHonorSlat(t *testing.T) {
	for _, p := range []Profile{
		profile(nil),
		profile(map[Slat]Enforcement{SlatNet: Honor}),
		profile(map[Slat]Enforcement{SlatLedger: Brokered}),
	} {
		if HasHonorSlat(p) != (WarningLine("s", p) != "") {
			t.Errorf("HasHonorSlat=%v but WarningLine=%q", HasHonorSlat(p), WarningLine("s", p))
		}
	}
}

func TestWarningLine_LeavesOnlyTheKnownSecretsGapToTheReceipt(t *testing.T) {
	known := profile(map[Slat]Enforcement{SlatSecrets: Honor})
	secrets := known[SlatSecrets]
	secrets.HonorReason = ReasonUnbuilt
	known[SlatSecrets] = secrets
	if got := WarningLine("codex", known); got != "" || !OnlyKnownSecretsGap(known) {
		t.Fatalf("known macOS secrets gap still warns: %q", got)
	}
	secrets.HonorReason = ReasonUnmeasured
	known[SlatSecrets] = secrets
	if WarningLine("codex", known) == "" {
		t.Fatal("an unmeasured secrets limit must warn")
	}
	secrets.HonorReason = ReasonUnbuilt
	known[SlatSecrets] = secrets
	net := known[SlatNet]
	net.Enforcement = Honor
	known[SlatNet] = net
	if got := WarningLine("codex", known); !strings.Contains(got, "secrets") {
		t.Fatalf("a second unenforced limit must bring back the full warning: %q", got)
	}
}
