package codex

import (
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestCodexCeilingUserText(t *testing.T) {
	platforms := []struct{ goos, winMode string }{
		{"darwin", ""}, {"linux", ""}, {"windows", windowsMeasuredMode}, {"windows", "elevated"}, {"windows", ""}, {"freebsd", ""},
	}
	envs := []envVerdict{
		{OK: true},
		{Reason: "env carries FOO"},
		{Reason: "env carries FOO\nand a second line"},
	}
	drifts := []CodexVersionDrift{
		CheckCodexVersion("codex-cli " + codexVersionMeasured),
		CheckCodexVersion("codex-cli 0.1.0"),
		CheckCodexVersion(""),
	}
	for _, p := range platforms {
		for _, ww := range []bool{false, true} {
			for _, env := range envs {
				for _, d := range drifts {
					ceil := discloseCodexVersion(deriveCodexCeilingMode(p.goos, ww, env, p.winMode), d)
					for _, slat := range fence.AllSlats {
						for _, e := range fence.CheckProfileText(slat, ceil[slat]) {
							t.Errorf("%s/%s ww=%v env=%+v drift=%+v: %v", p.goos, p.winMode, ww, env, d, e)
						}
					}
				}
			}
		}
	}
}

func TestCodexUnverifiedPlatformSummaryNamesThePlatform(t *testing.T) {
	ceil := deriveCodexCeilingMode("freebsd", true, envVerdict{OK: true}, "")
	for _, slat := range []fence.Slat{fence.SlatFS, fence.SlatNet, fence.SlatServices} {
		got := ceil[slat]
		if got.Enforcement != fence.Honor {
			t.Fatalf("freebsd %s enforcement = %q, want honor", slat, got.Enforcement)
		}
		if !strings.Contains(got.Summary, "freebsd") {
			t.Errorf("freebsd %s summary does not name the platform: %q", slat, got.Summary)
		}
	}
	for _, platform := range []string{"darwin", "linux"} {
		services := deriveCodexCeilingMode(platform, true, envVerdict{OK: true}, "")[fence.SlatServices]
		if !strings.Contains(services.Summary, "Unix sockets") {
			t.Errorf("%s services summary drops the measured AF_UNIX deny: %q", platform, services.Summary)
		}
	}
	if how := deriveCodexCeilingMode("linux", false, envVerdict{OK: true}, "")[fence.SlatSecrets].How; !strings.Contains(how, "the commands Codex runs also cannot read") {
		t.Errorf("linux secrets How drops the measured /proc result: %q", how)
	}
	windows := deriveCodexCeilingMode("windows", true, envVerdict{OK: true}, windowsMeasuredMode)
	ws := windows[fence.SlatServices]
	for _, want := range []string{"named pipes", "AF_UNIX"} {
		if !strings.Contains(ws.Summary, want) {
			t.Errorf("windows services summary missing %q: %q", want, ws.Summary)
		}
	}
	if !strings.Contains(ws.How, windowsMeasuredMode) || strings.Contains(ws.How, "macOS only") {
		t.Errorf("windows services how does not reflect mxc measurement: %q", ws.How)
	}
}

func TestCodexFSSummaryDescribesWritesOnly(t *testing.T) {
	for _, workspaceWrite := range []bool{false, true} {
		fs := deriveCodexCeilingMode("darwin", workspaceWrite, envVerdict{OK: true}, "")[fence.SlatFS]
		if strings.Contains(strings.ToLower(fs.Summary), "read scope") {
			t.Errorf("workspaceWrite=%v fs Summary mixes reads into the write limit: %q", workspaceWrite, fs.Summary)
		}
	}
}

func TestCodexFSUserTextKeepsMechanism(t *testing.T) {
	if !strings.Contains(codexFSReadOnlyText("darwin").how, "codex runs it inside its read-only OS sandbox") {
		t.Errorf("readonly fs How loses its mechanism: %q", codexFSReadOnlyText("darwin").how)
	}
	if worktree := codexFSWorktreeText("darwin"); !strings.Contains(worktree.how, "codex's OS sandbox refuses writes anywhere else; it can still read other files your account can read") {
		t.Errorf("worktree fs How loses its mechanism/read scope: %q", worktree.how)
	}
}

func TestCodexSecretsHowPinsGoCacheHandlingPerCeiling(t *testing.T) {
	cases := []struct {
		name           string
		workspaceWrite bool
		want           string
		dontWant       string
	}{
		{
			name:           "ask drops parent cache names",
			workspaceWrite: false,
			want:           "GOCACHE and GOTMPDIR are dropped from the parent environment",
			dontWant:       "GOCACHE and GOTMPDIR are set to worktree paths by the driver",
		},
		{
			name:           "hire sets worktree cache paths",
			workspaceWrite: true,
			want:           "GOCACHE and GOTMPDIR are set to worktree paths by the driver",
			dontWant:       "GOCACHE and GOTMPDIR are dropped from the parent environment",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := newOfflineFenceDriver(Config{WorkspaceWrite: tc.workspaceWrite})
			req := writeRequest()
			if !tc.workspaceWrite {
				req[fence.SlatFS] = "readonly"
				req[fence.SlatLedger] = "none"
			}
			profile, err := d.Fence(req)
			if err != nil {
				t.Fatalf("workspaceWrite=%v Fence: %v", tc.workspaceWrite, err)
			}
			got := profile[fence.SlatSecrets].How
			if !strings.Contains(got, tc.want) {
				t.Fatalf("workspaceWrite=%v secrets How omits %q: %q", tc.workspaceWrite, tc.want, got)
			}
			if strings.Contains(got, tc.dontWant) {
				t.Fatalf("workspaceWrite=%v secrets How falsely says %q: %q", tc.workspaceWrite, tc.dontWant, got)
			}
		})
	}
}
