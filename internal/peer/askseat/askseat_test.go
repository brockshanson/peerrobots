package askseat

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	claudedriver "github.com/peerrobots/peerrobots/internal/peer/driver/claude"
	codexdriver "github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	copilotdriver "github.com/peerrobots/peerrobots/internal/peer/driver/copilot"
	geminidriver "github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/role"
	"github.com/peerrobots/peerrobots/internal/peer/seats"
)

func installOfflineSeatProbes(launcher driver.Launcher) {
	if c, ok := launcher.(*codexdriver.Driver); ok {
		c.SetVersionProbe(func() string { return "" })
	}
	if g, ok := launcher.(*geminidriver.Driver); ok {
		g.SetVersionProbe(func() string { return "" })
		g.SetNestProber(func() geminidriver.NestProbeResult { return geminidriver.NestProbeResult{} })
	}
}

func TestResolveHireLauncher_RosterAndPosture(t *testing.T) {
	getenv := func(name string) string {
		return map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": "sk-ant-oat01-fake-fake-fake-fake-fake"}[name]
	}

	for _, seat := range HireSeats {
		launcher, model, _, err := ResolveHireLauncher(seat, "", "", getenv, io.Discard)
		if err != nil {
			t.Fatalf("seat %q is on HireSeats but does not resolve: %v", seat, err)
		}
		if model == "" {
			t.Errorf("seat %q resolved no model", seat)
		}
		installOfflineSeatProbes(launcher)
		// The posture is observable through the fence, but only if the
		// REQUEST asks for the worktree: Grant returns the intersection of
		// request and ceiling, so MinimalRequest's readonly would come back
		// readonly from an ask ceiling and a hire ceiling alike and the
		// test would pass on both for the wrong reason.
		req := fence.MinimalRequest()
		req[fence.SlatFS] = "worktree"
		profile, ferr := launcher.Fence(req)
		if ferr != nil {
			t.Fatalf("seat %q: a hire launcher must grant a writable worktree, got: %v", seat, ferr)
		}
		if got := profile[fence.SlatFS].Mode; got != "worktree" {
			t.Errorf("seat %q was not built in the workspace-write posture: fs mode is %q, want %q — a hire seat built "+
				"for ask gets a worktree it cannot write to", seat, got, "worktree")
		}
	}
}

func TestResolveHireLauncher_RefusalNamesBothRosters(t *testing.T) {
	_, _, _, err := ResolveHireLauncher("nonesuch", "", "", func(string) string { return "" }, io.Discard)
	if err == nil {
		t.Fatal("nonesuch is not on HireSeats and must be refused for hire")
	}
	for _, want := range []string{"nonesuch", "Hire: codex, gemini", "Ask: codex, gemini, claude"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the hire refusal must contain %q, got: %v", want, err)
		}
	}
}

func TestClaudeIsHiredWhereItsSandboxWorks(t *testing.T) {
	none := func(string) string { return "" }
	token := func(name string) string {
		return map[string]string{"CLAUDE_CODE_OAUTH_TOKEN": "sk-ant-oat01-fake-fake-fake-fake-fake"}[name]
	}
	for _, tc := range []struct {
		platform string
		getenv   func(string) string
		want     string
	}{{"linux", token, ""}, {"darwin", token, ""}, {"linux", none, "claude setup-token"}, {"darwin", none, "claude setup-token"}, {"windows", token, "Use peer ask claude"}} {
		launcher, model, _, err := resolveHireLauncherForPlatform(tc.platform, "claude", "", "", tc.getenv, io.Discard)
		if tc.want != "" {
			if err == nil || !strings.Contains(err.Error(), tc.want) || launcher != nil {
				t.Errorf("%s: %v, want %q", tc.platform, err, tc.want)
			}
			continue
		}
		d, ok := launcher.(*claudedriver.Driver)
		if err != nil || !ok || model != claudedriver.DefaultModel || !d.LaunchReach().RunsCommands || d.NoFSWriteTool() {
			t.Errorf("%s: %T, %q, %v", tc.platform, launcher, model, err)
		}
	}
}

func TestResolveLauncher_CopilotRoutesAutomaticallyAndHires(t *testing.T) {
	launcher, model, _, err := ResolveLauncher("copilot", "", "", func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := launcher.(*copilotdriver.Driver); !ok {
		t.Fatalf("launcher = %T, want Copilot driver", launcher)
	}
	if model != copilotdriver.DefaultModel {
		t.Fatalf("model = %q, want Copilot automatic routing", model)
	}
	_, model, _, err = ResolveLauncher("copilot", "", "", func(key string) string {
		if key == "PEER_MODEL_COPILOT" {
			return "copilot-model-override"
		}
		return ""
	}, io.Discard)
	if err != nil || model != "copilot-model-override" {
		t.Fatalf("PEER_MODEL_COPILOT = %q, %v", model, err)
	}

	hire, _, _, err := ResolveHireLauncher("copilot", "", "", func(string) string { return "" }, io.Discard)
	if runtime.GOOS == "windows" {
		var refusal *seats.HireRefusal
		if hire != nil || !errors.As(err, &refusal) || refusal.Reason != seats.HireRefusalNativeWindowsUnfenced {
			t.Fatalf("native Windows copilot hire = %T, %v; want the native-Windows write-boundary refusal", hire, err)
		}
		return
	}
	if err != nil {
		t.Fatalf("copilot hire refused: %v", err)
	}
	if d, ok := hire.(*copilotdriver.Driver); !ok || d.NoFSWriteTool() {
		t.Fatalf("hire launcher = %T, want the write-capable Copilot hire driver", hire)
	}
}

func TestResolveHireLauncher_RefusesCopilotOnNativeWindows(t *testing.T) {
	launcher, model, effort, err := resolveHireLauncherForPlatform("windows", "copilot", "", "", func(string) string { return "" }, io.Discard)
	if launcher != nil || model != "" || effort != "" || err == nil {
		t.Fatalf("native Windows copilot hire = %T, %q, %q, %v; want typed refusal before a provider resolves", launcher, model, effort, err)
	}
	var refusal *seats.HireRefusal
	if !errors.As(err, &refusal) || refusal.Reason != seats.HireRefusalNativeWindowsUnfenced {
		t.Fatalf("native Windows copilot hire error = %T %v; want reason %q", err, err, seats.HireRefusalNativeWindowsUnfenced)
	}
}

func TestResolveHireLauncher_NativeWindowsPosturePrecedesEffortRefusal(t *testing.T) {
	launcher, model, effort, err := resolveHireLauncherForPlatform("windows", "copilot", "", "high", func(string) string { return "" }, io.Discard)
	if launcher != nil || model != "" || effort != "" || err == nil {
		t.Fatalf("native Windows copilot --effort = %T, %q, %q, %v; want the native-Windows posture refusal before effort validation", launcher, model, effort, err)
	}
	var refusal *seats.HireRefusal
	if !errors.As(err, &refusal) || refusal.Reason != seats.HireRefusalNativeWindowsUnfenced {
		t.Fatalf("native Windows refusal must win over an irrelevant --effort error, got %T %v", err, err)
	}
}

func TestResolveHireLauncher_ClaudeTakesNoEffort(t *testing.T) {
	launcher, model, effort, err := resolveHireLauncherForPlatform("linux", "claude", "", "high", func(string) string { return "" }, io.Discard)
	if launcher != nil || model != "" || effort != "" || err == nil || !strings.Contains(err.Error(), "--effort is not supported") {
		t.Fatalf("claude hire --effort = %T, %q, %q, %v", launcher, model, effort, err)
	}
}

func TestResolveLauncher_DeprecatedAliasRejected(t *testing.T) {
	for _, resolver := range []struct {
		name string
		fn   func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error)
	}{
		{"ask", ResolveLauncher}, {"hire", ResolveHireLauncher},
	} {
		t.Run(resolver.name, func(t *testing.T) {
			var stderr bytes.Buffer
			launcher, model, _, err := resolver.fn("claude-consult", "", "", func(string) string { return "" }, &stderr)
			if err == nil || launcher != nil || model != "" {
				t.Fatalf("retired alias admitted: launcher=%v model=%q err=%v", launcher, model, err)
			}
			if !strings.Contains(err.Error(), `use "claude" instead`) {
				t.Fatalf("missing replacement in rejection: %v", err)
			}
			if stderr.Len() != 0 {
				t.Fatalf("removed alias emitted compatibility warning: %s", &stderr)
			}
		})
	}
}

func TestResolveLauncher_CanonicalSeatDoesNotWarn(t *testing.T) {
	var stderr bytes.Buffer
	_, _, _, err := ResolveLauncher("claude", "", "", func(string) string { return "" }, &stderr)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if stderr.Len() != 0 {
		t.Fatalf("the canonical seat name must not warn, got: %q", stderr.String())
	}
}

func TestResolveLauncher_EffortFlagWinsOverEnv(t *testing.T) {
	getenv := func(key string) string {
		if key == CodexEffortEnvVar {
			return "medium"
		}
		return ""
	}
	_, _, effort, err := ResolveLauncher("codex", "", "low", getenv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if effort != "low" {
		t.Fatalf("effort = %q, want the --effort flag (\"low\") to win over %s=%q", effort, CodexEffortEnvVar, "medium")
	}
}

func TestResolveLauncher_EffortEnvFallback(t *testing.T) {
	getenv := func(key string) string {
		if key == CodexEffortEnvVar {
			return "ultra"
		}
		return ""
	}
	_, _, effort, err := ResolveLauncher("codex", "", "", getenv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if effort != "ultra" {
		t.Fatalf("effort = %q, want %s=%q honoured with no --effort flag", effort, CodexEffortEnvVar, "ultra")
	}
}

func TestResolveLauncher_EffortDefault(t *testing.T) {
	getenv := func(string) string { return "" }
	_, _, effort, err := ResolveLauncher("codex", "", "", getenv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if effort != codexdriver.DefaultEffort {
		t.Fatalf("effort = %q, want the driver default %q", effort, codexdriver.DefaultEffort)
	}
}

func TestResolveLauncher_EffortRejectedForNonCodexSeat(t *testing.T) {
	for _, resolver := range []struct {
		name string
		fn   func(string, string, string, func(string) string, io.Writer) (driver.Launcher, string, string, error)
	}{
		{"ask", ResolveLauncher}, {"hire", ResolveHireLauncher},
	} {
		t.Run(resolver.name, func(t *testing.T) {
			seat := "copilot"
			if resolver.name == "hire" && runtime.GOOS == "windows" {
				seat = "gemini"
			}
			_, _, _, err := resolver.fn(seat, "", "high", func(string) string { return "" }, io.Discard)
			if err == nil {
				t.Fatal("--effort on a non-codex seat must be refused, not silently ignored")
			}
			for _, want := range []string{seat, "not supported", "codex"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("refusal must contain %q, got: %v", want, err)
				}
			}
		})
	}
}

func TestValidateEffort_RejectsEmptyAndWhitespace(t *testing.T) {
	for _, bad := range []string{"", "   ", "\t"} {
		if err := ValidateEffort(bad); err == nil {
			t.Errorf("ValidateEffort(%q) must be rejected", bad)
		}
	}
}

func TestResolveLauncher_EffortRejectsMalformedValue(t *testing.T) {
	for _, bad := range []string{"High!", "xhigh medium", "x\thigh"} {
		if _, _, _, err := ResolveLauncher("codex", "", bad, func(string) string { return "" }, io.Discard); err == nil {
			t.Errorf("--effort %q must be rejected", bad)
		}
	}
}

func TestHireSeatsIsASubsetOfAskSeats(t *testing.T) {
	for _, seat := range HireSeats {
		if !slices.Contains(AskSeats, seat) {
			t.Errorf("seat %q is hireable but not askable; hire is the more privileged verb and cannot have the wider roster", seat)
		}
	}
}

func TestOnlyTheRealGeminiAskCanLimitReads(t *testing.T) {
	getenv := func(string) string { return "" }
	ask, _, _, err := ResolveLauncher("gemini", "", "", getenv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	limiter, want := ask.(driver.ReadLimiter), runtime.GOOS == "darwin"
	if runtime.GOOS == "linux" {
		want = limiter.CanLimitReads()
	}
	if got := limiter.LimitReads(); got != want {
		t.Fatalf("the launcher peer ask uses limits reads = %v, want %v", got, want)
	}
	hire, _, _, err := ResolveHireLauncher("gemini", "", "", getenv, io.Discard)
	if err != nil {
		if runtime.GOOS == "windows" {
			return
		}
		t.Fatal(err)
	}
	if got := hire.(driver.ReadLimiter).LimitReads(); got && runtime.GOOS == "darwin" {
		t.Error("a hire took the read limit for asks")
	}
	if !hire.(driver.ReachReporter).LaunchReach().WritesWorkdir {
		t.Fatal("a hire lost its write tools to the read limit")
	}
}

func TestEveryLauncherIsGivenTheHiddenFiles(t *testing.T) {
	home := t.TempDir()
	getenv := func(k string) string {
		return map[string]string{"HOME": home, "XDG_CONFIG_HOME": filepath.Join(home, "cfg")}[k]
	}
	dir, err := role.Dir(getenv)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "policy.yaml"), []byte("hidden: {open: [~/.aws]}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for verb, names := range map[string][]string{"ask": AskSeats, "hire": HireSeats} {
		for _, seat := range names {
			var stderr bytes.Buffer
			resolve := ResolveLauncher
			if verb == "hire" {
				resolve = ResolveHireLauncher
			}
			launcher, _, _, err := resolve(seat, "", "", getenv, &stderr)
			if err != nil {
				t.Logf("%s %s: %v", verb, seat, err)
				continue
			}
			if _, ok := launcher.(hidden.Hider); !ok {
				t.Errorf("%s %s cannot say whether it hides files", verb, seat)
			}
			if !strings.Contains(stderr.String(), "lets this peer read ~/.aws") {
				t.Errorf("%s %s does not say what the policy opened: %q", verb, seat, stderr.String())
			}
			installOfflineSeatProbes(launcher)
			profile, err := launcher.Fence(fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: "none", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"})
			if err != nil {
				t.Errorf("%s %s: %v", verb, seat, err)
			} else if !strings.Contains(profile[fence.SlatSecrets].How, "credential files") {
				t.Errorf("%s %s was built without the list: %q", verb, seat, profile[fence.SlatSecrets].How)
			}
		}
	}
}

func TestAGeminiHireOnMacStartsInPeersOwnFence(t *testing.T) {
	launcher, _, _, err := ResolveHireLauncher("gemini", "", "", func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	g := launcher.(*geminidriver.Driver)
	g.SetVersionProbe(func() string { return geminidriver.CheckAgyVersionFor("", "darwin").Pin })
	g.SetNestProber(func() geminidriver.NestProbeResult { return geminidriver.NestProbeResult{} })
	if runtime.GOOS != "darwin" || !g.CanLimitJobReads() {
		t.Skip("peer's own fence for gemini is macOS only")
	}
	req := fence.MinimalRequest()
	req[fence.SlatFS] = "worktree"
	profile, err := g.Fence(req)
	if err != nil {
		t.Fatal(err)
	}
	if got := profile[fence.SlatFS].Summary; !strings.Contains(got, "installed programs") {
		t.Errorf("a plain hire was not built with peer's own fence: %q", got)
	}
}
