package codex

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func codexNet(t *testing.T, platform string, workspaceWrite bool) fence.SlatProfile {
	t.Helper()
	net, ok := deriveCodexCeiling(platform, workspaceWrite, okEnv())[fence.SlatNet]
	if !ok {
		t.Fatalf("deriveCodexCeiling(%q, %v) has no net slat at all", platform, workspaceWrite)
	}
	if len(net.SubClaims) != 2 {
		t.Fatalf("codex must decompose net into exactly its two measured halves; got %d: %+v",
			len(net.SubClaims), net.SubClaims)
	}
	return net
}

func subByName(t *testing.T, slat fence.SlatProfile, name fence.SubClaimName) fence.SubClaim {
	t.Helper()
	for _, sub := range slat.SubClaims {
		if sub.Name == name {
			return sub
		}
	}
	t.Fatalf("no %q sub-claim in %+v", name, slat.SubClaims)
	return fence.SubClaim{}
}

func TestCodexNetSubClaims_MediatedHalfIsOmittedOnEveryPlatform(t *testing.T) {
	for _, platform := range []string{"darwin", "linux", "windows", "plan9"} {
		for _, workspaceWrite := range []bool{false, true} {
			net := codexNet(t, platform, workspaceWrite)
			mediated := subByName(t, net, fence.SubNetMediated)
			if mediated.Enforcement != fence.Enforced || mediated.EnforcedBy != fence.EnforcerPeer || mediated.HonorReason != "" {
				t.Fatalf("platform=%s workspaceWrite=%v: net-mediated = %s/%s/%q, want enforced/peer with no honor reason",
					platform, workspaceWrite, mediated.Enforcement, mediated.EnforcedBy, mediated.HonorReason)
			}
			if mediated.Mode != "deny" {
				t.Fatalf("platform=%s: net-mediated mode must stay %q, got %q", platform, "deny", mediated.Mode)
			}
			if mediated.Detail == nil || !strings.Contains(*mediated.Detail, webSearchOmitFlag) ||
				!strings.Contains(*mediated.Detail, "TestCodexFence_Net_WebSearchDisabledOmitsTool") {
				t.Fatalf("platform=%s: net-mediated must name the argv flag and the probe that measured it; got %v",
					platform, mediated.Detail)
			}
		}
	}
}

func TestCodexInvoke_ArgvCarriesTheOmissionFlag(t *testing.T) {
	got := toolOmissionArgs()
	want := []string{"-c", `web_search="disabled"`, "-c", "features.apps=false",
		"-c", "features.image_generation=false", "-c", "features.plugins=false", "-c", "features.tool_suggest=false",
		"-c", "features.remote_plugin=false", "-c", "features.skill_mcp_dependency_install=false"}
	if !slices.Equal(got, want) {
		t.Fatalf("toolOmissionArgs() = %q, want %q (the TOP-LEVEL web_search key, since tools.web_search is discarded by codex; and apps off, since codex_apps carries its own web tool)", got, want)
	}
}

func TestCodexNetSubClaims_LocalHalfTracksTheParentAndNamesItsProbe(t *testing.T) {
	cases := []struct {
		platform       string
		workspaceWrite bool
		wantProbe      string
		wantLocal      fence.Enforcement
	}{
		{"darwin", false, "TestBehavioralFence_Net_ReadOnly_DenyIsReal", fence.Enforced},
		{"darwin", true, "TestBehavioralFence_Net_WorkspaceWrite_DenyIsReal", fence.Enforced},
		{"linux", false, "TestBehavioralFence_Net_ReadOnly_DenyIsReal", fence.Enforced},
		{"plan9", false, "TestBehavioralFence_Net_ReadOnly_DenyIsReal", fence.Honor},
	}
	for _, tc := range cases {
		net := codexNet(t, tc.platform, tc.workspaceWrite)
		local := subByName(t, net, fence.SubNetLocal)
		if local.Enforcement != tc.wantLocal {
			t.Fatalf("platform=%s workspaceWrite=%v: net-local claims %s, want %s (the platform-derived word, not the parent's — sample0020 decoupled them)",
				tc.platform, tc.workspaceWrite, local.Enforcement, tc.wantLocal)
		}
		wantEnforcer := fence.EnforcerPeer
		if local.Enforcement == fence.Honor {
			wantEnforcer = fence.EnforcerNone
		}
		if local.EnforcedBy != wantEnforcer {
			t.Fatalf("platform=%s: net-local is %s but names enforcer %q, want %q",
				tc.platform, local.Enforcement, local.EnforcedBy, wantEnforcer)
		}
		if local.Detail == nil || !strings.Contains(*local.Detail, tc.wantProbe) {
			t.Fatalf("platform=%s workspaceWrite=%v: net-local must name %s; got %v",
				tc.platform, tc.workspaceWrite, tc.wantProbe, local.Detail)
		}
	}
}

func TestCodexNetSubClaims_ParentOverClaimIsDetected(t *testing.T) {
	ceiling := deriveCodexCeiling("darwin", false, okEnv())
	net := ceiling[fence.SlatNet]
	if net.Enforcement != fence.Enforced {
		t.Fatalf("expected darwin net parent enforced once both halves are, got %s", net.Enforcement)
	}

	findings := fence.CheckSubClaims(map[fence.Slat]fence.SlatProfile(ceiling))
	for _, f := range findings {
		if f.Slat == fence.SlatNet {
			t.Fatalf("sample0020 corrected the parent's own Enforcement to its weakest half — CheckSubClaims "+
				"should report nothing on net any more, got: %s", f.Error())
		}
	}

	for _, slat := range []fence.Slat{fence.SlatFS, fence.SlatLedger, fence.SlatServices, fence.SlatSecrets} {
		for _, f := range findings {
			if f.Slat == slat {
				t.Fatalf("unexpected finding on an undecomposed slat %q: %s", slat, f.Error())
			}
		}
	}
}

func TestInvoke_PassesTheWebSearchOmissionFlag(t *testing.T) {
	for _, ww := range []bool{false, true} {
		fr := &fakeRunner{}
		d := New(Config{Runner: fr, WorkspaceWrite: ww, BlobRoot: t.TempDir()})
		dir := t.TempDir()
		e := &driver.Engagement{EngagementID: "e1", Turn: 1, Workdir: &dir}
		if _, err := d.Invoke(context.Background(), e, "do a thing"); err != nil {
			t.Fatalf("workspaceWrite=%v: Invoke returned error: %v", ww, err)
		}
		idx := -1
		for i, a := range fr.gotArgs {
			if a == "-c" && i+1 < len(fr.gotArgs) && fr.gotArgs[i+1] == webSearchOmitFlag {
				idx = i
			}
		}
		if idx == -1 || idx > len(fr.gotArgs)-3 {
			t.Fatalf("workspaceWrite=%v: expected \"-c %s\" before the brief, got %v", ww, webSearchOmitFlag, fr.gotArgs)
		}
	}
}

func TestInvoke_IgnoresUserConfig(t *testing.T) {
	for _, ww := range []bool{false, true} {
		fr := &fakeRunner{}
		d := New(Config{Runner: fr, WorkspaceWrite: ww, BlobRoot: t.TempDir()})
		dir := t.TempDir()
		e := &driver.Engagement{EngagementID: "e1", Turn: 1, Workdir: &dir}
		if _, err := d.Invoke(context.Background(), e, "do a thing"); err != nil {
			t.Fatalf("workspaceWrite=%v: Invoke returned error: %v", ww, err)
		}
		if !slices.Contains(fr.gotArgs, "--ignore-user-config") {
			t.Fatalf("workspaceWrite=%v: --ignore-user-config missing from %v", ww, fr.gotArgs)
		}
	}
}

func TestInvoke_WorkspaceWriteExcludesTmp(t *testing.T) {
	for _, ww := range []bool{false, true} {
		fr := &fakeRunner{}
		d := New(Config{Runner: fr, WorkspaceWrite: ww, BlobRoot: t.TempDir(), Environ: func() []string { return []string{"TMPDIR=/tmp", "TMPPREFIX=/tmp/evil", "PATH=/bin"} }})
		dir := t.TempDir()
		e := &driver.Engagement{EngagementID: "e1", Turn: 1, Workdir: &dir}
		if _, err := d.Invoke(context.Background(), e, "do a thing"); err != nil {
			t.Fatalf("workspaceWrite=%v: %v", ww, err)
		}
		hasFlags := strings.Contains(strings.Join(fr.gotArgs, " "), `":slash_tmp"="read"`)
		if runtime.GOOS == "windows" {
			hasFlags = strings.Contains(strings.Join(fr.gotArgs, " "), `permissions.peer={extends=":workspace"`)
		}
		wantTmp := "TMPDIR=" + filepath.Join(dir, workspaceTmpDirName)
		wantPrefix := "TMPPREFIX=" + filepath.Join(dir, workspaceTmpDirName, "zsh")
		if ww {
			if !hasFlags || !slices.Contains(fr.gotEnv, wantTmp) || !slices.Contains(fr.gotEnv, wantPrefix) || slices.Contains(fr.gotEnv, "TMPDIR=/tmp") || slices.Contains(fr.gotEnv, "TMPPREFIX=/tmp/evil") {
				t.Fatalf("workspace-write: want both exclusions and driver-owned %s / %s only, got args %v env %v", wantTmp, wantPrefix, fr.gotArgs, fr.gotEnv)
			}
			if _, err := os.Stat(filepath.Join(dir, workspaceTmpDirName)); err == nil {
				t.Fatal("workspace TMPDIR left behind after the turn")
			}
		} else if hasFlags || slices.Contains(fr.gotEnv, wantTmp) || slices.Contains(fr.gotEnv, wantPrefix) || slices.Contains(fr.gotEnv, "TMPPREFIX=/tmp/evil") {
			t.Fatalf("read-only: tmp exclusions or worktree TMPDIR present: %v %v", fr.gotArgs, fr.gotEnv)
		}
	}
}
