package gemini

import (
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestWebSearchIsTheOnlyToolARoleAdds(t *testing.T) {
	prev := tmpdirPlatform
	t.Cleanup(func() { tmpdirPlatform = prev })
	tmpdirPlatform = "darwin"
	for _, mode := range []fenceMode{fenceReadOnly, fenceWorkspaceWrite} {
		plain, web := toolsFor(mode, false), toolsFor(mode, true)
		if !slices.Equal(web, append(slices.Clone(plain), webSearchTool)) || slices.Contains(plain, webSearchTool) {
			t.Errorf("mode %v: %q then %q", mode, plain, web)
		}
		if bad := unsafePlainScalars(agentText(mode, "3f9a1b2c-4d5e-4f60-8a7b-9c1d2e3f4a5b", true)); len(bad) > 0 {
			t.Errorf("mode %v: agy cannot parse %q", mode, bad)
		}
	}
}

func TestWebSearchOnWindowsTakesTheShellAway(t *testing.T) {
	openSavedVariables(t)
	prev := tmpdirPlatform
	t.Cleanup(func() { tmpdirPlatform = prev })
	tmpdirPlatform = "windows"
	if got := toolsFor(fenceWorkspaceWrite, true); !slices.Equal(got, []string{"read_file", "write_file", webSearchTool}) {
		t.Errorf("tools with search = %q", got)
	}
	d := New(Config{WorkspaceWrite: true})
	for _, version := range []string{agyVersionMeasuredWindows, "0.0.1"} {
		for _, on := range []bool{false, true} {
			d.web = on
			ceiling := deriveGeminiCeiling(version, fenceVerdict{Verified: true}, true, "windows")
			d.claimShellOff(ceiling)
			want := on && version == agyVersionMeasuredWindows
			if held := ceiling[fence.SlatSecrets].Enforcement == fence.Enforced; held != want || d.LaunchReach().RunsCommands == on {
				t.Errorf("agy %s on=%v: secrets held=%v commands=%v", version, on, held, d.LaunchReach().RunsCommands)
			}
			if errs := fence.CheckProfileText(fence.SlatSecrets, ceiling[fence.SlatSecrets]); len(errs) != 0 {
				t.Error(errs)
			}
		}
	}
}

func TestTheFenceCheckExpectsTheAgentThatWasWritten(t *testing.T) {
	for _, on := range []bool{false, true} {
		workspace := t.TempDir()
		sh, err := newScopedHome(fenceReadOnly, t.TempDir(), workspace)
		if err != nil {
			t.Fatal(err)
		}
		defer sh.Close()
		if err := sh.offerWebSearch(on); err != nil {
			t.Fatal(err)
		}
		text, err := os.ReadFile(sh.AgentPath)
		if err != nil || strings.Contains(string(text), webSearchTool) != on {
			t.Fatalf("on=%v: agent %s err %v", on, text, err)
		}
		args := fenceRelevantArgs(fenceReadOnly, workspace, sh.AgentID)
		if v := verifyFence(args, fenceReadOnly, sh, workspace); !v.Verified {
			t.Fatalf("on=%v: %s", on, v.Reason)
		}
		sh.web = !on
		if v := verifyFence(args, fenceReadOnly, sh, workspace); v.Verified || !v.HardRefuse {
			t.Fatalf("on=%v: an agent with the other tool list passed", on)
		}
	}
}
