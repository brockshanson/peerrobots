package codex

import (
	"context"
	"slices"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestWebSearchIsTheOnlyToolARoleAdds(t *testing.T) {
	openSavedVariables(t)
	thread := "t1"
	for _, platform := range []string{"darwin", "linux", "windows"} {
		for _, on := range []bool{false, true} {
			for _, resume := range []bool{false, true} {
				fr := &fakeRunner{}
				d := New(Config{Runner: fr, BlobRoot: t.TempDir(), VersionProbe: func() string { version, _, _ := MeasurementFor(platform); return "codex-cli " + version }})
				d.platform = platform
				d.startSplit = func(_ context.Context, _ *Driver, p launchPlan) (launch, error) {
					return launch{path: "/fence", args: p.args, env: p.env, stop: func() {}}, nil
				}
				offered := on && d.SearchWeb()
				if offered != on {
					t.Fatalf("%s: SearchWeb = %v", platform, offered)
				}
				run := d.Invoke
				if resume {
					run = d.Resume
				}
				if _, err := run(context.Background(), &driver.Engagement{EngagementID: "e1", Turn: 1, Continuation: &driver.EngagementContinuation{Kind: "thread", ID: &thread}}, "q"); err != nil {
					t.Fatal(err)
				}
				if slices.Contains(fr.gotArgs, webSearchFlag) != offered || slices.Contains(fr.gotArgs, webSearchOmitFlag) == offered || !slices.Contains(fr.gotArgs, appsOmitFlag) {
					t.Errorf("%s on=%v resume=%v: %q", platform, on, resume, fr.gotArgs)
				}
				shell := !offered || platform != "windows"
				if slices.Contains(fr.gotArgs, shellOmitFlag) == shell || d.LaunchReach().RunsCommands != shell || d.LaunchReach().OpensNoFiles == shell {
					t.Errorf("%s on=%v resume=%v: shell should be %v: %q", platform, on, resume, shell, fr.gotArgs)
				}
				granted, err := d.Fence(fence.Request{fence.SlatFS: "readonly", fence.SlatLedger: "none", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"})
				if err != nil || fence.SearchOnly(granted[fence.SlatNet]) != offered {
					t.Errorf("%s on=%v: net=%+v err=%v", platform, on, granted[fence.SlatNet], err)
				}
				if held := granted[fence.SlatSecrets].Enforcement == fence.Enforced; platform != "linux" && held != offered {
					t.Errorf("on=%v: secrets=%+v", on, granted[fence.SlatSecrets])
				}
			}
		}
	}
}
