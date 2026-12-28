package gemini

import (
	"errors"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestGeminiCeilingUserText(t *testing.T) {
	prev := omissionAgentShipped
	t.Cleanup(func() { omissionAgentShipped = prev })

	type cell struct {
		name string
		ceil func() fence.Ceiling
	}
	var cells []cell
	for _, omission := range []bool{true, false} {
		for _, ww := range []bool{false, true} {
			for _, c := range []struct {
				name     string
				version  string
				verified fenceVerdict
				platform string
			}{
				{"measured", agyVersionMeasured, fenceVerdict{Verified: true}, shippedPlatform},
				{"not verified", agyVersionMeasured, fenceVerdict{Reason: "env carries FOO, see .context/x"}, shippedPlatform},
				{"not verified, clean reason", agyVersionMeasured, fenceVerdict{Reason: "--sandbox is absent from the invocation"}, shippedPlatform},
				{"unmeasured platform", agyVersionMeasured, fenceVerdict{Verified: true}, "freebsd"},
				{"windows", agyVersionMeasured, fenceVerdict{Verified: true}, "windows"},
				{"version mismatch", "9.9.9", fenceVerdict{Verified: true}, shippedPlatform},
				{"version unknown", "", fenceVerdict{Verified: true}, shippedPlatform},
			} {
				omission, ww, c := omission, ww, c
				cells = append(cells, cell{
					name: c.name + map[bool]string{true: "/hire", false: "/ask"}[ww] + map[bool]string{true: "/agent-on", false: "/agent-off"}[omission],
					ceil: func() fence.Ceiling {
						omissionAgentShipped = omission
						return deriveGeminiCeiling(c.version, c.verified, ww, c.platform)
					},
				})
			}
		}
	}
	cells = append(cells, cell{"agy unresolvable", func() fence.Ceiling {
		return withCollapseText(honorEverything(true, "x"), "peer could not find a usable agy binary",
			resolveFailedHow(errors.New("PEER_AGY_BIN names a directory")))
	}})
	cells = append(cells, cell{"source annotated", func() fence.Ceiling {
		omissionAgentShipped = true
		c := deriveGeminiCeiling(agyVersionMeasured, fenceVerdict{Verified: true}, true, shippedPlatform)
		annotateAgySource(c, agyBinary{Source: agySourceEnv})
		return c
	}})

	for _, c := range cells {
		t.Run(c.name, func(t *testing.T) {
			ceil := c.ceil()
			for _, slat := range fence.AllSlats {
				p, ok := ceil[slat]
				if !ok {
					t.Fatalf("ceiling has no %q slat", slat)
				}
				for _, e := range fence.CheckProfileText(slat, p) {
					t.Error(e)
				}
			}
		})
	}
}

func TestGeminiFSUserTextKeepsMechanism(t *testing.T) {
	if !strings.Contains(geminiFSWorktreeText.how, "its shell runs in an OS sandbox and its file tools refuse paths outside the workspace") {
		t.Errorf("worktree fs How loses its mechanism: %q", geminiFSWorktreeText.how)
	}
	if !strings.Contains(geminiFSReadOnlyText.how, "agy refuses every shell command and every file write in this mode") {
		t.Errorf("readonly fs How loses its mechanism: %q", geminiFSReadOnlyText.how)
	}
}

func TestGeminiFSClaimsCapturePinningNotGitPointerReadOnlyOnMacOSAndWindows(t *testing.T) {
	for _, platform := range []string{"darwin", "windows"} {
		fs := deriveGeminiCeiling(agyPinFor(platform), fenceVerdict{Verified: true}, true, platform)[fence.SlatFS]
		if !strings.Contains(fs.How, "ships no outer wrapper that makes a linked-worktree .git pointer read-only") {
			t.Errorf("%s fs How does not disclaim the absent .git write fence: %q", platform, fs.How)
		}
		if !strings.Contains(fs.How, "operator-side capture pinning") {
			t.Errorf("%s fs How does not name capture pinning as the protection: %q", platform, fs.How)
		}
	}
}

func TestGeminiCollapseSummaryNamesTheGate(t *testing.T) {
	v := deriveGeminiCeiling("9.9.9", fenceVerdict{Verified: true}, false, shippedPlatform)
	if got := v[fence.SlatFS].Summary; !strings.Contains(got, "9.9.9") || !strings.Contains(got, agyVersionMeasured) {
		t.Errorf("version-gate summary does not name installed and verified agy versions: %q", got)
	}
	p := deriveGeminiCeiling(agyVersionMeasured, fenceVerdict{Verified: true}, false, "freebsd")
	if got := p[fence.SlatFS].Summary; !strings.Contains(got, "freebsd") {
		t.Errorf("platform-gate summary does not name this platform: %q", got)
	}
	n := deriveGeminiCeiling(agyVersionMeasured, fenceVerdict{Reason: "--sandbox is absent from the invocation"}, false, shippedPlatform)
	if got := n[fence.SlatFS].How; !strings.Contains(got, "--sandbox is absent") {
		t.Errorf("verify-gate how drops a clean runtime reason: %q", got)
	}
}

func TestDeriveCeiling_LinuxVersionGateDisclosesLinuxMeasurement(t *testing.T) {
	withDistinctAgyPins(t)
	linuxPin := agyPinFor("linux")
	installed := bumpPatchForTest(linuxPin)
	ceil := DeriveCeiling(installed, "linux", FenceCheck{Verified: true})
	for slat, profile := range ceil {
		if profile.Enforcement != fence.Honor {
			t.Errorf("%s enforcement = %q, want honor at drifted Linux agy %s", slat, profile.Enforcement, installed)
		}
		for _, want := range []string{
			"measured on Linux amd64 with agy " + linuxPin + " (" + agyMeasurementDateLinux + ")",
			"peer claims nothing at any other version",
			"install agy " + linuxPin,
		} {
			if !strings.Contains(profile.How, want) {
				t.Errorf("%s version-gate How omits %q: %q", slat, want, profile.How)
			}
		}
		if strings.Contains(profile.How, agyVersionMeasured) {
			t.Errorf("%s version-gate How mentions the shared macOS pin %s: %q", slat, agyVersionMeasured, profile.How)
		}
		if strings.Contains(profile.How, "macOS arm64") {
			t.Errorf("%s version-gate How attributes Linux to macOS: %q", slat, profile.How)
		}
	}
}

func TestGeminiFSProfileDisclosesProviderTransmission(t *testing.T) {
	const clause = "agy's file tool refuses other folders; every byte read is transmitted to the provider."
	for _, workspaceWrite := range []bool{false, true} {
		fs := deriveGeminiCeiling(agyVersionMeasured, fenceVerdict{Verified: true}, workspaceWrite, shippedPlatform)[fence.SlatFS]
		if strings.Contains(strings.ToLower(fs.Summary), "read scope") {
			t.Errorf("workspaceWrite=%v fs Summary mixes reads into the write limit: %q", workspaceWrite, fs.Summary)
		}
		if fs.Detail == nil || !strings.Contains(strings.ToLower(string(*fs.Detail)), clause) {
			t.Errorf("workspaceWrite=%v fs Detail omits transmission disclosure: %v", workspaceWrite, fs.Detail)
		}
	}
}
