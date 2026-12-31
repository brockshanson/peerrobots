package gemini

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func TestWindowsHoldsTheReadLimitWithAgysOwnRules(t *testing.T) {
	stubPlatform(t, "windows")
	oldProbe := linuxBwrapProber
	linuxBwrapProber = func() usernsProbe { return usernsProbe{Ran: true} }
	t.Cleanup(func() { linuxBwrapProber = oldProbe })
	for _, ask := range []bool{true, false} {
		d := New(Config{WorkspaceWrite: true, Ask: ask, checkJob: func(context.Context, *Driver, *selfcheck.Store, selfcheck.Key, string) error { return nil }})
		if d.LimitReads() != ask || d.LimitJobReads() == ask {
			t.Fatalf("ask=%v: a limit for the other verb was accepted, or this one was refused", ask)
		}
		if ask {
			d.LimitReads()
		}
		if d.walled() || !d.agyLimit {
			t.Fatalf("ask=%v: walled=%v agyLimit=%v; opening agy's own rules here would open every file", ask, d.walled(), d.agyLimit)
		}
		d.lastSeatVersion = agyReadsMeasuredWindows
		if v := d.verifyAgyLimit(fenceVerdict{Verified: true}); !v.Verified {
			t.Errorf("ask=%v: refused a measured launch: %s", ask, v.Reason)
		}
		if v := d.verifyAgyLimit(fenceVerdict{Reason: "drift"}); !v.HardRefuse {
			t.Errorf("ask=%v: an unverified launch would start", ask)
		}
		d.lastSeatVersion = "9.9.9"
		if v := d.verifyAgyLimit(fenceVerdict{Verified: true}); v.HardRefuse != !d.checked() {
			t.Errorf("ask=%v: checked=%v, refused=%v; only the check on this PC may stand in for a tested agy", ask, d.checked(), v.HardRefuse)
		}
		if d.checked() != (runtime.GOOS == "windows") {
			t.Errorf("ask=%v: checked=%v on %s", ask, d.checked(), runtime.GOOS)
		}
		d.cfg.checkJob = nil
		if v := d.verifyAgyLimit(fenceVerdict{Verified: true}); !v.HardRefuse {
			t.Errorf("ask=%v: an untested agy would start without a check", ask)
		}
	}
	if New(Config{Ask: true}).CanLimitReads() {
		t.Error("the read-only mode was never measured on Windows")
	}
	fs := windowsReadLimitedFS(deriveGeminiCeiling(agyVersionMeasuredWindows, fenceVerdict{Verified: true}, true, "windows")[fence.SlatFS])
	if fs.Mode != "worktree" || !strings.Contains(fs.Summary, "open only files there") {
		t.Errorf("got %+v", fs)
	}
}

func TestWindowsHidesTheFilesAndWarnsTheSeat(t *testing.T) {
	stubPlatform(t, "windows")
	ws := t.TempDir()
	source := hidden.Source(func() (hidden.Files, error) { return hidden.Files{Paths: []string{"/h/.ssh"}}, nil })
	d := New(Config{WorkspaceWrite: true, RealHome: t.TempDir(), Hidden: source, VersionProbe: func() string { return agyVersionMeasuredWindows }})
	sh, err := d.prepareFence(ws)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sh.Close)
	settings, err := os.ReadFile(filepath.Join(sh.Root, settingsRelPath))
	if err != nil || !strings.Contains(string(settings), "/h/.ssh)") || !strings.Contains(string(settings), `"allowNonWorkspaceAccess": false`) {
		t.Errorf("%v\n%s", err, settings)
	}
	if agent := string(wantAgentFrontmatter(sh.Mode, "x")); !strings.Contains(agent, "ends your whole turn") {
		t.Errorf("the seat is not told that an outside read ends its turn:\n%s", agent)
	}
}
