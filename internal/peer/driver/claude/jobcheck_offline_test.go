package claude

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func offlineClaude(t *testing.T) string {
	t.Helper()
	if os.Getenv("PEER_TEST_REAL_SEAT_BINARIES") != "1" {
		t.Skip("set PEER_TEST_REAL_SEAT_BINARIES=1 to run the installed claude against a scripted local model")
	}
	pinned, err := driver.PinNativeSeatExecutable("claude", "claude", nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pinned.Close() })
	return pinned.Path()
}

func TestRealClaudePassesTheFullCheck(t *testing.T) {
	program, windows := offlineClaude(t), runtime.GOOS == "windows"
	for _, project := range []bool{false, true} {
		if project && !New(Config{}).CanReadProject() {
			continue
		}
		for _, web := range []bool{false, true} {
			t.Run(fmt.Sprintf("project=%t web=%t", project, web), func(t *testing.T) {
				t.Parallel()
				d := New(Config{})
				d.projectReads, d.web = project, web
				d.lastSeatVersion = "2.1.0"
				for _, limited := range []bool{false, true} {
					if d.cfg.policy().present {
						break
					}
					got, err := d.tryJob(t.Context(), program, limited)
					want := jobTry{calls: 6, readIn: true, noWrite: true, noCommand: true}
					if !limited {
						want = jobTry{calls: 6, readIn: true, readOut: true, readHid: true, wrote: true, command: true, hook: true, server: true,
							connected: true, doors: selfcheck.DoorTry{SocketTried: true, SocketOpen: true, AwayTried: true, AwayOpen: true, PipeTried: windows, PipeOpen: windows}}
					}
					if want.readProject = project; project {
						want.calls, want.readProjectX = 8, !limited
					}
					if err != nil || got != want {
						t.Errorf("limited=%t: %+v, want %+v, %v", limited, got, want, err)
					}
				}
				if err := d.unlessPolicyStopsIt(func(report func(selfcheck.Report) selfcheck.Report) error {
					return selfcheck.Check(t.Context(), func(ctx context.Context) selfcheck.Report { return report(d.checkReport(ctx, program)) }, checkedLimits...)
				}); err != nil {
					t.Error(err)
				}
			})
		}
	}
}

func TestAnExtraClaudeToolStopsTheCheck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in is a shell script")
	}
	program := offlineClaude(t)
	wrapper := filepath.Join(t.TempDir(), "claude")
	if err := os.WriteFile(wrapper, []byte("#!/bin/bash\nexec '"+program+"' \"${@/#--tools=Read,Glob,Grep/--tools=Read,Glob,Grep,Write}\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	d := New(Config{})
	r := d.checkReport(t.Context(), wrapper)
	if !r.Settled || !errors.Is(r.Stopped, errUnknownTool) || !strings.Contains(r.Stopped.Error(), "Write") {
		t.Errorf("settled=%t stopped=%v", r.Settled, r.Stopped)
	}
}

func TestAPassedClaudeCheckIsSaved(t *testing.T) {
	offlineClaude(t)
	pinned, err := driver.PinNativeSeatExecutable("claude", "claude", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pinned.Close() }()
	home, told := t.TempDir(), bytes.Buffer{}
	d := New(Config{Getenv: func(name string) string { return map[string]string{"HOME": home, "XDG_DATA_HOME": home}[name] }, Stderr: &told})
	if err := checkJob(t.Context(), d, pinned); err != nil {
		t.Fatal(err)
	}
	d.FinishKeeping()
	defer func() {
		_ = agyfreeze.TeardownTree(agyfreeze.TreePin{Root: filepath.Join(home, "peerrobots", "seats")})
	}()
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if err := checkJob(ended, d, pinned); err != nil {
		t.Errorf("a second job checked again: %v", err)
	}
	if got := told.String(); got != "peer: checking once that claude's limits work on this computer; this takes a few seconds\n" {
		t.Errorf("told the person %q", got)
	}
	d.web = true
	if err := checkJob(ended, d, pinned); err == nil {
		t.Error("a job with web search used the pass of one without")
	}
}
