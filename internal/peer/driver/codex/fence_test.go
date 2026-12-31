package codex

import (
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func writeRequest() fence.Request {
	return fence.Request{
		fence.SlatFS:       "worktree",
		fence.SlatLedger:   "write",
		fence.SlatNet:      "deny",
		fence.SlatServices: "deny",
		fence.SlatSecrets:  "deny",
	}
}

func newOfflineFenceDriver(cfg Config) *Driver {
	if cfg.VersionProbe == nil {
		v := codexVersionMeasured
		if runtime.GOOS == "windows" {
			v = codexVersionMeasuredWindows
		}
		cfg.VersionProbe = func() string { return "codex-cli " + v }
	}
	return New(cfg)
}

func TestFence_HireRequestShape_GrantsAgainstRealFence(t *testing.T) {
	hireReq := fence.Request{
		fence.SlatFS:       "worktree",
		fence.SlatLedger:   "write",
		fence.SlatNet:      "deny",
		fence.SlatServices: "deny",
		fence.SlatSecrets:  "deny",
	}

	d := newOfflineFenceDriver(Config{WorkspaceWrite: true})
	granted, err := d.Fence(hireReq)
	if err != nil {
		t.Fatalf("a hire-shaped request was refused by codex's real Fence(): %v — this is exactly the silent-until-invoked "+
			"failure mode sample0084's review caught in hire.go:502; if this fails, either this package's ceiling "+
			"widened past what hire.go requests, or hire.go's mirrored literal above has drifted from the real one", err)
	}
	if granted[fence.SlatSecrets].Mode != "deny" {
		t.Fatalf("expected the granted secrets Mode to be %q, got %q", "deny", granted[fence.SlatSecrets].Mode)
	}
}

func TestFence_WorkspaceWrite_LedgerIsBrokered(t *testing.T) {
	d := newOfflineFenceDriver(Config{WorkspaceWrite: true})
	granted, err := d.Fence(writeRequest())
	if err != nil {
		t.Fatalf("unexpected refusal: %v", err)
	}
	ledger := granted[fence.SlatLedger]
	if ledger.Enforcement != fence.Brokered {
		t.Fatalf("expected ledger enforcement %q, got %q", fence.Brokered, ledger.Enforcement)
	}
	if ledger.Mode != "write" {
		t.Fatalf("expected ledger mode %q, got %q", "write", ledger.Mode)
	}
	if ledger.Detail == nil || !strings.Contains(*ledger.Detail, bead.IntentFileName) {
		t.Fatalf("expected a brokered slat to name its broker (the intent file path %q) in detail, got %v", bead.IntentFileName, ledger.Detail)
	}
}

func TestFence_ReadOnly_LedgerStaysEnforcedNone(t *testing.T) {
	if runtime.GOOS != measuredPlatform && runtime.GOOS != "linux" {
		t.Skip("host is not a platform this slat is measured on")
	}
	d := newOfflineFenceDriver(Config{WorkspaceWrite: false})
	req := writeRequest()
	req[fence.SlatFS] = "readonly"
	req[fence.SlatLedger] = "none"
	granted, err := d.Fence(req)
	if err != nil {
		t.Fatalf("unexpected refusal: %v", err)
	}
	ledger := granted[fence.SlatLedger]
	if ledger.Enforcement != fence.Enforced {
		t.Fatalf("expected ledger enforcement %q for the read-only ceiling, got %q", fence.Enforced, ledger.Enforcement)
	}
	if ledger.Mode != "none" {
		t.Fatalf("expected ledger mode %q, got %q", "none", ledger.Mode)
	}
}

func TestProtectedWorkspaceRoots_LiteralValueIsPinned(t *testing.T) {
	want := []string{".git/", ".agents/", ".codex/"}
	if len(protectedWorkspaceRoots) != len(want) {
		t.Fatalf("protectedWorkspaceRoots length drifted: got %v, want %v", protectedWorkspaceRoots, want)
	}
	for i, w := range want {
		if protectedWorkspaceRoots[i] != w {
			t.Fatalf("protectedWorkspaceRoots[%d] drifted: got %q, want %q — this is the exact set codex's sandbox denies; any change here must be re-measured by TestBehavioralFence_FS_ProtectedRootsAreReal, not hand-edited", i, protectedWorkspaceRoots[i], w)
		}
	}
}

func TestFence_WorkspaceWrite_FSDetailNamesProtectedRoots(t *testing.T) {
	d := newOfflineFenceDriver(Config{WorkspaceWrite: true})
	granted, err := d.Fence(writeRequest())
	if err != nil {
		t.Fatalf("unexpected refusal: %v", err)
	}
	fs := granted[fence.SlatFS]
	if fs.Enforcement != fence.Enforced {
		t.Fatalf("expected fs enforcement %q, got %q", fence.Enforced, fs.Enforcement)
	}
	if fs.Mode != "worktree" {
		t.Fatalf("expected fs mode %q, got %q", "worktree", fs.Mode)
	}
	if fs.Detail == nil {
		t.Fatal("expected fs Detail to be set")
	}
	detail := string(*fs.Detail)
	for _, want := range []string{".git/", ".agents/", ".codex/", "outside cwd"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("expected fs Detail to contain literal %q, got %q", want, detail)
		}
	}
}

func TestFence_ReadOnly_FSDetailUnchanged(t *testing.T) {
	d := newOfflineFenceDriver(Config{WorkspaceWrite: false})
	req := writeRequest()
	req[fence.SlatFS] = "readonly"
	req[fence.SlatLedger] = "none"
	granted, err := d.Fence(req)
	if err != nil {
		t.Fatalf("unexpected refusal: %v", err)
	}
	fs := granted[fence.SlatFS]
	baseDetail := sandboxText(runtime.GOOS, false)
	if fs.Detail == nil || !strings.HasPrefix(string(*fs.Detail), baseDetail) {
		t.Fatalf("expected fs Detail to start with the unchanged literal %q, got %v", baseDetail, fs.Detail)
	}
	switch runtime.GOOS {
	case "darwin":
		if *fs.Detail != baseDetail {
			t.Fatalf("expected the darwin Detail byte-identical to %q (measured platform, no downgrade suffix), got %q", baseDetail, *fs.Detail)
		}
	case "linux":
		if !strings.Contains(string(*fs.Detail), "Linux-confirmed") {
			t.Fatalf("expected the linux Detail to cite the Linux measurement (\"Linux-confirmed\"), got %q", *fs.Detail)
		}
	default:
		want := "unmeasured on this platform"
		if seatWindowsSandbox(runtime.GOOS) == windowsMeasuredMode {
			want = "Windows-confirmed"
		}
		if !strings.Contains(string(*fs.Detail), want) {
			t.Fatalf("expected a Detail containing %q on GOOS=%s, got %q", want, runtime.GOOS, *fs.Detail)
		}
	}
}

func TestFenceAdvisory_WorkspaceWrite_NamesProtectedRootsAndProhibition(t *testing.T) {
	d := New(Config{WorkspaceWrite: true})
	advisory := d.FenceAdvisory(writeRequest())
	for _, want := range []string{
		".agents/", ".git/", ".codex/",
		"EPERM",
		"Do NOT edit, skip, or delete a test",
		"$TMPDIR",
		"TMPPREFIX",
		"Apple's /bin/bash and /bin/sh 3.2",
	} {
		if !strings.Contains(advisory, want) {
			t.Fatalf("expected FenceAdvisory to contain literal %q, got:\n%s", want, advisory)
		}
	}
}

func TestFenceAdvisory_ReadOnly_Empty(t *testing.T) {
	d := newOfflineFenceDriver(Config{WorkspaceWrite: false})
	if got := d.FenceAdvisory(writeRequest()); got != "" {
		t.Fatalf("expected empty advisory for the read-only ceiling, got %q", got)
	}
}

func TestFence_ReadOnly_RefusesLedgerWrite(t *testing.T) {
	d := newOfflineFenceDriver(Config{WorkspaceWrite: false})
	req := writeRequest()
	req[fence.SlatFS] = "readonly"
	_, err := d.Fence(req)
	if err == nil {
		t.Fatal("expected a fence_violation refusal for ledger=write against the read-only ceiling")
	}
	if _, ok := err.(fence.Violation); !ok {
		t.Fatalf("expected a fence.Violation, got %T: %v", err, err)
	}
}

func TestFence_PlatformGateIsLiveOnTheProductionPath(t *testing.T) {
	askRequest := func() fence.Request {
		return fence.Request{
			fence.SlatFS:       "readonly",
			fence.SlatLedger:   "none",
			fence.SlatNet:      "deny",
			fence.SlatServices: "deny",
			fence.SlatSecrets:  "deny",
		}
	}

	cases := []struct {
		name               string
		platform           string
		wantLocal          fence.Enforcement
		wantDetailContains string
	}{
		{"darwin keeps its native enforced claim", "darwin", fence.Enforced, "probe-verified: TestBehavioralFence_Net"},
		{"linux is enforced but cites its OWN measurement", "linux", fence.Enforced, "Linux-confirmed: bubblewrap + seccomp, --unshare-net"},
		{"windows at a codex version other than its own pin downgrades", "windows", fence.Honor, `unmeasured on this platform (platform="windows";`},
		{"an unmeasured platform downgrades and says why", "freebsd", fence.Honor, `unmeasured on this platform (platform="freebsd";`},
	}

	if runtime.GOOS == "windows" {
		cases = append(cases, cases[2])
		last := &cases[len(cases)-1]
		last.name, last.wantLocal, last.wantDetailContains = "windows at another version that peer checks before each job", fence.Enforced, "on this computer before a job starts"
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, ww := range []bool{false, true} {
				d := newOfflineFenceDriver(Config{WorkspaceWrite: ww, VersionProbe: func() string { return "codex-cli " + codexVersionMeasured }})
				d.platform = c.platform
				if c.platform == "windows" && c.wantLocal == fence.Honor {
					d.checkJob = nil
				}

				req := askRequest()
				if ww {
					req = writeRequest()
				}
				granted, err := d.Fence(req)
				if err != nil {
					t.Fatalf("workspaceWrite=%v: unexpected refusal: %v", ww, err)
				}
				net := granted[fence.SlatNet]
				if net.Enforcement != c.wantLocal {
					t.Fatalf("workspaceWrite=%v platform=%q: parent net enforcement = %q, want %q (the net-local word)",
						ww, c.platform, net.Enforcement, c.wantLocal)
				}
				var local fence.SubClaim
				found := false
				for _, sub := range net.SubClaims {
					if sub.Name == fence.SubNetLocal {
						local = sub
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("workspaceWrite=%v platform=%q: net has no net-local sub-claim: %+v", ww, c.platform, net.SubClaims)
				}
				if local.Enforcement != c.wantLocal {
					t.Fatalf("workspaceWrite=%v platform=%q: net-local enforcement = %q, want %q — Fence()'s platform gate is not live",
						ww, c.platform, local.Enforcement, c.wantLocal)
				}
				if net.Detail == nil {
					t.Fatalf("workspaceWrite=%v platform=%q: parent net Detail is nil, want it to contain %q", ww, c.platform, c.wantDetailContains)
				}
				if !strings.Contains(*net.Detail, c.wantDetailContains) {
					t.Fatalf("workspaceWrite=%v platform=%q: parent net Detail = %q, want it to contain %q — the enforcement word alone does not prove which branch produced it",
						ww, c.platform, *net.Detail, c.wantDetailContains)
				}
			}
		})
	}
}

func TestFence_ProductionPlatformIsTheHostNotALiteral(t *testing.T) {
	measured, _, _ := MeasurementFor(runtime.GOOS)
	raw := "codex-cli " + measured
	d := New(Config{VersionProbe: func() string { return raw }})
	if d.platform != "" {
		t.Fatalf("New() should leave platform empty so deriveCodexCeiling resolves runtime.GOOS, got %q", d.platform)
	}

	granted, err := d.Fence(fence.Request{
		fence.SlatFS:       "readonly",
		fence.SlatLedger:   "none",
		fence.SlatNet:      "deny",
		fence.SlatServices: "deny",
		fence.SlatSecrets:  "deny",
	})
	if err != nil {
		t.Fatalf("unexpected refusal: %v", err)
	}

	want := deriveCodexCeilingMode(runtime.GOOS, false, okEnv(), windowsModeForVersion(runtime.GOOS, raw))
	for _, slat := range []fence.Slat{fence.SlatFS, fence.SlatLedger, fence.SlatNet, fence.SlatServices, fence.SlatSecrets} {
		g, w := granted[slat], want[slat]
		if g.Enforcement != w.Enforcement {
			t.Fatalf("slat %q on host %q: Fence() gave enforcement %q, the host's own derivation gives %q — Fence() is not using this host's platform",
				slat, runtime.GOOS, g.Enforcement, w.Enforcement)
		}
		if (g.Detail == nil) != (w.Detail == nil) || (g.Detail != nil && *g.Detail != *w.Detail) {
			t.Fatalf("slat %q on host %q: Fence() Detail does not match the host's own derivation — Fence() is not using this host's platform\n got: %v\nwant: %v",
				slat, runtime.GOOS, g.Detail, w.Detail)
		}
	}

	if runtime.GOOS != measuredPlatform {
		pinned := deriveCodexCeiling(measuredPlatform, false, okEnv())
		if granted[fence.SlatNet].Enforcement == pinned[fence.SlatNet].Enforcement &&
			*granted[fence.SlatNet].Detail == *pinned[fence.SlatNet].Detail {
			t.Fatalf("on host %q the production ceiling is byte-identical to the pinned-%s ceiling; the gate cannot be distinguished here",
				runtime.GOOS, measuredPlatform)
		}
	}
}
