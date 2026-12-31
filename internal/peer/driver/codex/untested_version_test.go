package codex

import (
	"context"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestEveryTurnOnAnUntestedVersionSaysSo(t *testing.T) {
	for _, resume := range []bool{false, true} {
		var stderr strings.Builder
		runner := &fakeRunner{}
		d := New(Config{Runner: runner, Stderr: &stderr, VersionProbe: func() string { return "codex-cli 9.9.9" }, Getenv: func(string) string { return "" }})
		if _, err := d.Fence(fence.Request{fence.SlatFS: "readonly", fence.SlatLedger: "none", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"}); err != nil {
			t.Fatal(err)
		}
		if _, ok := any(d).(driver.UntestedVersionWarner); ok {
			t.Fatal("this seat must not opt out of the write-limit refusal")
		}
		e := &driver.Engagement{EngagementID: "eng_01m9s76v0000000000000000aa"}
		d.cfg.BlobRoot = t.TempDir()
		var env *envelope.Envelope
		if resume {
			env, _ = d.Resume(context.Background(), e, "hi")
		} else {
			d.cfg.WorkspaceWrite = true
			env, _ = d.Invoke(context.Background(), e, "hi")
		}
		n := 0
		for _, w := range env.Warnings {
			if w.Code == envelope.WarningCodeSeatVersionUntested && strings.Contains(w.Message, "codex-cli 9.9.9") {
				n++
			}
		}
		if n != 1 || strings.Count(stderr.String(), "peer has not tested codex-cli 9.9.9") != 1 {
			t.Fatalf("resume=%t: warnings=%+v stderr=%q", resume, env.Warnings, stderr.String())
		}
	}
}

func TestUntestedCodexWarningUsesThePlatformsTestedVersion(t *testing.T) {
	for _, tc := range []struct {
		platform, installed string
		want                bool
	}{
		{"linux", codexVersionMeasured, false},
		{"windows", codexVersionMeasuredWindows, false},
		{"windows", codexVersionMeasured, true},
		{"darwin", "9.9.9", true},
		{"darwin", "", false},
	} {
		if got := untestedVersionWarning(tc.installed, tc.platform); (got != "") != tc.want {
			t.Errorf("%s %q: %q", tc.platform, tc.installed, got)
		} else if tc.want && strings.Contains(got, "same sandbox settings") == (tc.platform == "windows") {
			t.Errorf("%s: the warning must say what holds there: %q", tc.platform, got)
		}
	}
}

func TestCodexDriftOnWindowsUsesItsOwnMeasuredVersion(t *testing.T) {
	if d := CheckCodexVersionFor("codex-cli "+codexVersionMeasuredWindows, "windows"); d.Drifted || d.Absent {
		t.Errorf("the version measured on Windows counts as untested there: %+v", d)
	}
	got := CheckCodexVersionFor("codex-cli "+codexVersionMeasured, "windows").DriftMessage()
	if !strings.Contains(got, codexVersionMeasuredWindows) || !strings.Contains(got, "not enforced") || strings.Contains(got, "stand unchanged") {
		t.Errorf("drift on Windows = %q", got)
	}
}

func TestCodexLinuxSecretsClaimCoversItsCommandsOnly(t *testing.T) {
	how := deriveCodexCeilingMode("linux", true, envVerdict{OK: true}, "")[fence.SlatSecrets].How
	if !strings.Contains(how, "the commands Codex runs also cannot read") || !strings.Contains(how, "Codex program itself is not stopped") {
		t.Fatalf("how = %q", how)
	}
}
