package claude

import (
	"context"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestAnUntestedVersionSaysSoOnlyWhereNothingChecksIt(t *testing.T) {
	passes := func(context.Context, *Driver, driver.PinnedExecutable) error { return nil }
	for name, tc := range map[string]struct {
		platform string
		check    func(context.Context, *Driver, driver.PinnedExecutable) error
		want     int
	}{"windows": {"windows", passes, map[bool]int{false: 1}[runtime.GOOS == "windows"]}, "no check": {"darwin", nil, 1}, "macOS": {"darwin", passes, 0}, "Linux": {"linux", passes, 0}} {
		for _, resume := range []bool{false, true} {
			var stderr strings.Builder
			runner, dir := &countingRunner{}, t.TempDir()
			d := New(Config{Runner: runner, Platform: tc.platform, checkJob: tc.check, BlobRoot: t.TempDir(), Stderr: &stderr, policy: func() policy { return policy{} },
				VersionProbe: func() string { return "9.9.9 (Claude Code)" }, Getenv: func(string) string { return "" }})
			if _, err := d.Fence(fence.Request{fence.SlatFS: "readonly", fence.SlatLedger: "none", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"}); err != nil {
				t.Fatal(err)
			}
			if got := any(d).(driver.UntestedVersionWarner).UntestedVersionWarning(); (got != "") != (name == "windows" && tc.want == 1) {
				t.Fatalf("%s: runs without its write limit: %q", name, got)
			}
			e := &driver.Engagement{EngagementID: "eng_01m9s76v0000000000000000aa", Turn: 1, Workdir: &dir}
			var env *envelope.Envelope
			if resume {
				env, _ = d.Resume(context.Background(), e, "hi")
			} else {
				env, _ = d.Invoke(context.Background(), e, "hi")
			}
			n := 0
			for _, w := range env.Warnings {
				if w.Code == envelope.WarningCodeSeatVersionUntested && strings.Contains(w.Message, "Claude Code 9.9.9") {
					n++
				}
			}
			if n != tc.want || strings.Count(stderr.String(), "peer has not tested Claude Code 9.9.9") != tc.want {
				t.Errorf("%s resume=%t: warnings=%+v stderr=%q", name, resume, env.Warnings, stderr.String())
			}
		}
	}
}
