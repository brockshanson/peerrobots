package codex

import (
	"os"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func okEnv() envVerdict {
	return verifyEnvAllowlist(Env(os.Environ()))
}

func TestCodexUnverifiedSummaryKeepsTheSelectedWindowsSandboxMode(t *testing.T) {
	got := codexUnverifiedSummary(fence.SlatNet, "windows", "unelevated")
	want := "codex's sandbox for this has not been verified on Windows in codex's unelevated sandbox"
	if !strings.Contains(got, want) {
		t.Fatalf("codexUnverifiedSummary() = %q, want %q so the summary and explanation name the same Windows posture", got, want)
	}
}

func TestDeriveCodexCeiling_ProvenanceClassesAreDistinct(t *testing.T) {
	const probeMarker = "TestBehavioralFence_"
	const inferredMarker = "not independently measured"

	ask := deriveCodexCeiling("darwin", false, okEnv())
	hire := deriveCodexCeiling("darwin", true, okEnv())

	for _, tc := range []struct {
		name  string
		slat  fence.SlatProfile
		label string
	}{
		{"ask net", ask[fence.SlatNet], probeMarker},
		{"ask services", ask[fence.SlatServices], probeMarker},
		{"hire net", hire[fence.SlatNet], probeMarker},
		{"hire services", hire[fence.SlatServices], probeMarker},
		{"hire fs", hire[fence.SlatFS], probeMarker},
	} {
		if tc.slat.Detail == nil || !strings.Contains(string(*tc.slat.Detail), tc.label) {
			t.Fatalf("%s: expected Detail to name a %q probe, got %v", tc.name, tc.label, tc.slat.Detail)
		}
	}

	askFS := ask[fence.SlatFS]
	if askFS.Detail == nil || string(*askFS.Detail) != sandboxText(measuredPlatform, false) {
		t.Fatalf("expected ask fs Detail to remain the bare mechanism, got %v", askFS.Detail)
	}
	if askFS.Detail != nil && strings.Contains(string(*askFS.Detail), probeMarker) {
		t.Fatalf("ask fs Detail must NOT claim probe-verification (no read-only FS probe exists in this package), got %v", *askFS.Detail)
	}

	for _, tc := range []struct {
		name string
		slat fence.SlatProfile
	}{
		{"ask ledger", ask[fence.SlatLedger]},
	} {
		if tc.slat.Detail == nil || !strings.Contains(string(*tc.slat.Detail), inferredMarker) {
			t.Fatalf("%s: expected Detail to carry the mechanism-inferred marker %q, got %v", tc.name, inferredMarker, tc.slat.Detail)
		}
		if strings.Contains(string(*tc.slat.Detail), probeMarker) {
			t.Fatalf("%s: mechanism-inferred slat must NOT claim probe-verification, got %v", tc.name, *tc.slat.Detail)
		}
	}

	for _, tc := range []struct {
		name string
		slat fence.SlatProfile
	}{
		{"ask net", ask[fence.SlatNet]},
		{"hire net", hire[fence.SlatNet]},
	} {
		for _, want := range []string{
			"gitexfil_wsw_netfalse",
			"darwin under Seatbelt",
			"bubblewrap+seccomp",
			"file://",
			"x-git-upload-pack-advertisement",
		} {
			if tc.slat.Detail == nil || !strings.Contains(string(*tc.slat.Detail), want) {
				t.Fatalf("%s: net Detail must carry %q, the knowledge the dropped git-remote slat measured, got %v", tc.name, want, tc.slat.Detail)
			}
		}
		if strings.Contains(string(*tc.slat.Detail), "push is unreachable") {
			t.Fatalf("%s: net Detail must not state provider-side push as settled, got %v", tc.name, *tc.slat.Detail)
		}
	}

	hireLedger := hire[fence.SlatLedger]
	if hireLedger.Enforcement != fence.Brokered {
		t.Fatalf("expected hire ledger enforcement %q, got %q", fence.Brokered, hireLedger.Enforcement)
	}
	if hireLedger.Detail == nil || !strings.Contains(string(*hireLedger.Detail), bead.IntentFileName) {
		t.Fatalf("expected hire ledger Detail to name its broker %q, got %v", bead.IntentFileName, hireLedger.Detail)
	}
}

func TestDeriveCodexCeiling_PlatformDowngrade_O3(t *testing.T) {
	for _, ww := range []bool{false, true} {
		darwinCeil := deriveCodexCeiling("darwin", ww, okEnv())
		linuxCeil := deriveCodexCeiling("linux", ww, okEnv())

		for _, slat := range fence.AllSlats {
			dMode := darwinCeil[slat].Mode
			lMode := linuxCeil[slat].Mode
			if dMode != lMode {
				t.Fatalf("workspaceWrite=%v slat %q: Mode differs between darwin (%q) and linux (%q) — the platform downgrade must never change Mode (spec §4.2)", ww, slat, dMode, lMode)
			}
		}

		for _, slat := range []fence.Slat{fence.SlatFS, fence.SlatServices} {
			d := darwinCeil[slat]
			if d.Enforcement != fence.Enforced {
				t.Fatalf("workspaceWrite=%v slat %q: expected darwin cell Enforced, got %q", ww, slat, d.Enforcement)
			}
			l := linuxCeil[slat]
			if l.Enforcement != fence.Enforced {
				t.Fatalf("workspaceWrite=%v slat %q: expected linux cell Enforced (measured-confirmed, sample0083), got %q", ww, slat, l.Enforcement)
			}
			if l.Detail == nil || !strings.Contains(string(*l.Detail), "Linux-confirmed") {
				t.Fatalf("workspaceWrite=%v slat %q: expected linux cell Detail to cite the Linux measurement, got %v", ww, slat, l.Detail)
			}
		}

		for _, c := range []struct {
			name string
			slat fence.SlatProfile
		}{
			{"darwin net (parent)", darwinCeil[fence.SlatNet]},
			{"linux net (parent)", linuxCeil[fence.SlatNet]},
		} {
			if c.slat.Enforcement != fence.Enforced {
				t.Fatalf("workspaceWrite=%v %s: expected parent Enforcement enforced (both halves enforced), got %q", ww, c.name, c.slat.Enforcement)
			}
		}

		for _, c := range []struct {
			name  string
			slat  fence.SlatProfile
			cites string
		}{
			{"darwin net", darwinCeil[fence.SlatNet], "darwin under Seatbelt"},
			{"linux net", linuxCeil[fence.SlatNet], "bubblewrap+seccomp"},
		} {
			if c.slat.Detail == nil || !strings.Contains(string(*c.slat.Detail), "gitexfil_wsw_netfalse") {
				t.Fatalf("workspaceWrite=%v %s: expected the carried git scope clause to cite the decisive cell gitexfil_wsw_netfalse, got %v", ww, c.name, c.slat.Detail)
			}
			if !strings.Contains(string(*c.slat.Detail), c.cites) {
				t.Fatalf("workspaceWrite=%v %s: expected the carried git scope clause to cite %s, got %v", ww, c.name, c.cites, c.slat.Detail)
			}
		}

		if !ww {
			d := darwinCeil[fence.SlatLedger]
			if d.Enforcement != fence.Enforced {
				t.Fatalf("ask ledger: expected darwin cell Enforced, got %q", d.Enforcement)
			}
			l := linuxCeil[fence.SlatLedger]
			if l.Enforcement != fence.Enforced {
				t.Fatalf("ask ledger: expected linux cell Enforced (measured-confirmed, sample0083), got %q", l.Enforcement)
			}
			if l.Detail == nil || !strings.Contains(string(*l.Detail), "Linux-confirmed") {
				t.Fatalf("ask ledger: expected linux cell Detail to cite the Linux measurement, got %v", l.Detail)
			}
		} else {
			d := darwinCeil[fence.SlatLedger]
			l := linuxCeil[fence.SlatLedger]
			if d.Enforcement != fence.Brokered || l.Enforcement != fence.Brokered {
				t.Fatalf("hire ledger: expected Brokered on both platforms (nothing to downgrade), got darwin=%q linux=%q", d.Enforcement, l.Enforcement)
			}
		}
	}
}

func TestDeriveCodexCeiling_UnmeasuredPlatform_O3b(t *testing.T) {
	for _, ww := range []bool{false, true} {
		ceil := deriveCodexCeiling("windows", ww, okEnv())
		for _, slat := range []fence.Slat{fence.SlatFS, fence.SlatNet, fence.SlatServices} {
			got := ceil[slat]
			if got.Enforcement != fence.Honor {
				t.Fatalf("workspaceWrite=%v slat %q: expected Honor on an unmeasured platform, got %q", ww, slat, got.Enforcement)
			}
			if got.Detail == nil || !strings.Contains(string(*got.Detail), `platform="windows"`) {
				t.Fatalf("workspaceWrite=%v slat %q: expected Detail to name the unmeasured platform, got %v", ww, slat, got.Detail)
			}
			if got.Detail != nil && strings.Contains(string(*got.Detail), "Linux-confirmed") {
				t.Fatalf("workspaceWrite=%v slat %q: an unmeasured platform must not carry the Linux-confirmed citation, got %v", ww, slat, got.Detail)
			}
		}
		if !ww {
			l := ceil[fence.SlatLedger]
			if l.Enforcement != fence.Honor || l.Detail == nil || !strings.Contains(string(*l.Detail), `platform="windows"`) {
				t.Fatalf("ask ledger on windows: expected Honor with the unmeasured-platform reason, got %v / %v", l.Enforcement, l.Detail)
			}
		}
	}
}

func TestDeriveCodexCeiling_NoModeChangeNoEnforcementUpgrade_O5(t *testing.T) {
	type want struct {
		mode        string
		enforcement fence.Enforcement
	}
	cases := []struct {
		ww   bool
		slat fence.Slat
		want want
	}{
		{false, fence.SlatFS, want{"readonly", fence.Enforced}},
		{false, fence.SlatLedger, want{"none", fence.Enforced}},
		{false, fence.SlatNet, want{"deny", fence.Enforced}},
		{false, fence.SlatServices, want{"deny", fence.Enforced}},
		{false, fence.SlatSecrets, want{"deny", fence.Honor}},
		{true, fence.SlatFS, want{"worktree", fence.Enforced}},
		{true, fence.SlatLedger, want{"write", fence.Brokered}},
		{true, fence.SlatNet, want{"deny", fence.Enforced}},
		{true, fence.SlatServices, want{"deny", fence.Enforced}},
		{true, fence.SlatSecrets, want{"deny", fence.Honor}},
	}
	for _, c := range cases {
		ceil := deriveCodexCeiling("darwin", c.ww, okEnv())
		got := ceil[c.slat]
		if got.Mode != c.want.mode {
			t.Fatalf("workspaceWrite=%v slat %q: Mode drifted, got %q, want %q — this lane must change no Mode (spec §4.2/O5)", c.ww, c.slat, got.Mode, c.want.mode)
		}
		if got.Enforcement != c.want.enforcement {
			t.Fatalf("workspaceWrite=%v slat %q: Enforcement drifted, got %q, want %q — this lane must upgrade no Enforcement (spec §4.2/O5)", c.ww, c.slat, got.Enforcement, c.want.enforcement)
		}
	}
}

func TestDeriveCodexCeiling_Secrets_DegradesOnEnvVerificationFailure(t *testing.T) {
	failing := envVerdict{Reason: "subprocess env carries \"OPENAI_API_KEY\", which is outside the secrets allowlist (synthetic, for this test)"}

	for _, ww := range []bool{false, true} {
		passing := deriveCodexCeiling("darwin", ww, okEnv())
		degraded := deriveCodexCeiling("darwin", ww, failing)

		secrets := degraded[fence.SlatSecrets]
		if secrets.Enforcement != fence.Honor {
			t.Fatalf("workspaceWrite=%v: expected secrets Enforcement %q on a failing env rehearsal, got %q", ww, fence.Honor, secrets.Enforcement)
		}
		if secrets.Mode != "deny" {
			t.Fatalf("workspaceWrite=%v: expected secrets Mode to stay %q (the intended posture) even when degraded, got %q", ww, "deny", secrets.Mode)
		}
		if secrets.Detail == nil || !strings.Contains(string(*secrets.Detail), failing.Reason) {
			t.Fatalf("workspaceWrite=%v: expected secrets Detail to carry the rehearsal's Reason, got %v", ww, secrets.Detail)
		}
		if secrets.Detail != nil && strings.Contains(string(*secrets.Detail), "TestCodexFence_Secrets_EnvIsAllowlisted") {
			t.Fatalf("workspaceWrite=%v: a degraded (unverified) claim must not still cite the probe that backs the VERIFIED claim, got %v", ww, secrets.Detail)
		}

		for _, slat := range []fence.Slat{fence.SlatFS, fence.SlatLedger, fence.SlatNet, fence.SlatServices} {
			p, d := passing[slat], degraded[slat]
			if p.Mode != d.Mode || p.Enforcement != d.Enforcement || (p.Detail == nil) != (d.Detail == nil) || (p.Detail != nil && *p.Detail != *d.Detail) {
				t.Fatalf("workspaceWrite=%v slat %q: a secrets-only env failure must not change any other slat, got passing=%+v degraded=%+v", ww, slat, p, d)
			}
		}
	}
}
