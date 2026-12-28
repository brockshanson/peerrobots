package procwall

import (
	"errors"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestClaimFollowsTheWallOnLinuxOnly(t *testing.T) {
	old := Check
	t.Cleanup(func() { Check = old })
	p := fence.SlatProfile{Mode: "deny", Enforcement: fence.Enforced, Summary: "Enforced: x.", How: "how"}

	Check = func() error { return ErrUnavailable }
	if got := Claim(p, "darwin"); got.Enforcement != p.Enforcement || got.How != p.How {
		t.Errorf("macOS claim changed: %+v", got)
	}
	got := Claim(p, "linux")
	if got.Enforcement != fence.Honor || got.HonorReason == "" || !strings.Contains(got.Summary, "other programs' environment") {
		t.Errorf("Linux without a wall still claims secrets: %+v", got)
	}
	if fence.LimitWords(fence.SlatSecrets, got) != "not enforced" {
		t.Errorf("limit words = %q", fence.LimitWords(fence.SlatSecrets, got))
	}

	Check = func() error { return nil }
	if got := Claim(p, "linux"); got.Enforcement != fence.Enforced || !strings.Contains(got.How, How) {
		t.Errorf("Linux with a wall: %+v", got)
	}
}

func TestShellClaimIsNeverEnforcedOnMacOS(t *testing.T) {
	p := fence.SlatProfile{Mode: "deny", Enforcement: fence.Enforced, Summary: "Enforced: x.", How: "how"}
	for _, measured := range []bool{true, false} {
		got := ShellClaim(p, "darwin", measured)
		if got.Enforcement != fence.Honor || got.HonorReason != fence.ReasonUnbuilt || strings.Contains(got.Summary, "may be able") == measured {
			t.Errorf("measured=%v: %+v", measured, got)
		}
		if got := ShellClaim(p, "linux", measured); got.Enforcement != fence.Enforced {
			t.Errorf("Linux claim changed: %+v", got)
		}
	}
}

func TestWindowsHoldsSecretsOnlyWhileSavedVariablesAreClosed(t *testing.T) {
	old := CheckSaved
	t.Cleanup(func() { CheckSaved = old })
	p := fence.SlatProfile{Mode: "deny", Enforcement: fence.Enforced, Summary: "Enforced: x.", How: "how"}
	CheckSaved = func() error { return nil }
	if got := ShellClaim(p, "windows", true); got.Enforcement != fence.Enforced || !strings.Contains(got.How, "saved for the whole PC") {
		t.Errorf("closed: %+v", got)
	}
	CheckSaved = func() error { return errors.New("run once: peer-setup windows") }
	if got := ShellClaim(p, "windows", true); got.Enforcement != fence.Honor || !strings.HasSuffix(got.How, "run once: peer-setup windows") {
		t.Errorf("open: %+v", got)
	}
}
