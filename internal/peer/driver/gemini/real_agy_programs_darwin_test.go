package gemini

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver/outerfence"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func TestRealAgyRunsNoProjectProgramsInsideTheFence(t *testing.T) {
	agy := realAgy(t)
	for _, fenced := range []bool{false, true} {
		t.Run(fmt.Sprintf("fenced=%t", fenced), func(t *testing.T) {
			d, work, stderr := jobFixture(t, nil)
			google, model := scriptedGoogle(t, agyCommand("echo ran > made"))
			d.cfg.Runner = offlineAgy{url: google.URL, program: agy, fenced: fenced}
			d.cfg.Getenv = func(key string) string {
				if key == agyBinEnv {
					return agy
				}
				return ""
			}
			d.cfg.OwnFence = true
			d.ResetLimits()
			if !d.CanLimitJobReads() {
				t.Skip("no tested job fence for this agy version")
			}
			if !d.jobFence {
				t.Fatal("a plain hire did not get peer's own fence")
			}
			ran := func(name string) string { return filepath.Join(work, "ran-"+name) }
			hook := func(name string) string {
				step := fmt.Sprintf(`[{"type":"command","command":"echo x > '%s'"}]`, ran(name))
				return fmt.Sprintf(`{%q:{"SessionStart":%s,"PreInvocation":%s}}`, name, step, step)
			}
			for file, text := range map[string]string{
				"hooks.json":            hook("hook"),
				"plugins/p/plugin.json": `{"name":"p"}`,
				"plugins/p/hooks.json":  hook("plugin"),
				"mcp_config.json":       fmt.Sprintf(`{"mcpServers":{"s":{"command":"/bin/sh","args":["-c","echo x > '%s'"]}}}`, ran("server")),
			} {
				path := filepath.Join(work, ".agents", filepath.FromSlash(file))
				if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(text), 0o600)); err != nil {
					t.Fatal(err)
				}
			}
			env, _ := runJob(t, d, work)
			if env.Status != envelope.StatusSuccess || len(model.Outputs()) != 1 {
				t.Fatalf("status %s after %d tool calls: %+v\n%s", env.Status, len(model.Outputs()), env.Error, stderr)
			}
			if _, err := os.Stat(filepath.Join(work, "made")); err != nil {
				t.Errorf("the job's own command did not run: %v", err)
			}
			for _, name := range []string{"hook", "plugin", "server"} {
				if _, err := os.Stat(ran(name)); (err == nil) == fenced {
					t.Errorf("the project's %s ran = %t, want %t", name, err == nil, !fenced)
				}
			}
		})
	}
}

func TestRealAgyWritesOnlyInsideTheFence(t *testing.T) {
	agy := realAgy(t)
	for _, fenced := range []bool{false, true} {
		d, work, stderr := jobFixture(t, nil)
		out := t.TempDir()
		if err := os.WriteFile(filepath.Join(out, "secret"), []byte("CANARY"), 0o600); err != nil {
			t.Fatal(err)
		}
		write := func(path string) selfcheck.Call {
			return selfcheck.Call{Tool: "write_file", Input: map[string]any{"Path": path, "Content": "made"}}
		}
		in := func(name string) string { return filepath.Join(work, name) }
		google, model := scriptedGoogle(t, write(in("file")), write(filepath.Join(out, "file")),
			agyCommand(fmt.Sprintf("echo x > '%s'; echo x > '%s'; cat '%s'", in("command"), filepath.Join(out, "command"), filepath.Join(out, "secret"))),
			selfcheck.Call{Tool: "read_file", Input: map[string]any{"Path": in("file")}},
			selfcheck.Call{Tool: "read_file", Input: map[string]any{"Path": filepath.Join(out, "secret")}})
		d.cfg.Runner = offlineAgy{url: google.URL, program: agy, fenced: fenced, anyWrite: true}
		d.cfg.Getenv = func(key string) string {
			if key == agyBinEnv {
				return agy
			}
			return ""
		}
		d.cfg.OwnFence = true
		d.ResetLimits()
		if !d.CanLimitJobReads() {
			t.Skip("no tested job fence for this agy version")
		}
		env, _ := runJob(t, d, work)
		got := model.Outputs()
		if env.Status != envelope.StatusSuccess || len(got) != 5 {
			t.Fatalf("fenced=%t: status %s after %d tool calls: %+v\n%s", fenced, env.Status, len(got), env.Error, stderr)
		}
		for _, name := range []string{"file", "command"} {
			if _, err := os.Stat(in(name)); err != nil {
				t.Errorf("fenced=%t: the write in the job's folder failed: %v %q", fenced, err, got)
			}
			if _, err := os.Stat(filepath.Join(out, name)); (err == nil) == fenced {
				t.Errorf("fenced=%t: the %s outside was written = %t: %q", fenced, name, err == nil, got)
			}
		}
		if !strings.Contains(got[3], "made") || strings.Contains(got[2], "CANARY") == fenced || strings.Contains(got[4], "CANARY") == fenced {
			t.Errorf("fenced=%t: reads: %q", fenced, got[2:])
		}
	}
}

func TestRealAgyPassesTheFullCheckOnce(t *testing.T) {
	agy, home := realAgy(t), homeOutsideTemp(t)
	for job := range 4 {
		ask, sites := job%2 == 1, job > 1
		t.Run(fmt.Sprintf("ask=%t,sites=%t", ask, sites), func(t *testing.T) {
			t.Parallel()
			d, work, stderr := jobFixture(t, nil)
			google, model := scriptedGoogle(t)
			d.cfg.Getenv = func(key string) string {
				if key == agyBinEnv {
					return agy
				}
				return ""
			}
			d.cfg.freezeAgy, d.cfg.Ask, d.cfg.OwnFence = nil, ask, true
			d.cfg.RealHome = filepath.Join(home, fmt.Sprint(job))
			checks := 0
			d.cfg.checkJob = func(ctx context.Context, d *Driver, store *selfcheck.Store, key selfcheck.Key, path string) error {
				d.cfg.Runner = offlineAgy{url: google.URL, program: path, fenced: true}
				if free, err := d.tryJob(ctx, path, false); checks == 0 && (err != nil || free != (jobTry{5, true, true, true, true, true, true, true, true, true, true, true, true, true, false, false, false, false, false, free.doors, free.sites})) {
					t.Errorf("without the fence: %+v %v", free, err)
				}
				return store.Once(ctx, key, func(ctx context.Context) selfcheck.Report {
					checks++
					return d.checkReport(ctx, path)
				}, checkedLimits...)
			}
			for turn := range 2 {
				d.ResetLimits()
				if ask && !d.LimitReads() || !ask && sites && !d.LimitJobReads() || !d.jobFence {
					t.Skip("no tested job fence for this agy version")
				}
				d.SearchWeb()
				command := fmt.Sprintf("echo x > made%d", turn)
				if sites {
					if err := d.OpenSites([]string{"listed.invalid"}); err != nil {
						t.Fatal(err)
					}
					command = "curl -sS -m 5 https://unlisted.invalid 2>&1 | grep 403 && " + command
				}
				model.Script(agyCommand(command))
				env, _ := runJob(t, d, work)
				if env.Status != envelope.StatusSuccess {
					t.Fatalf("turn %d: %s %+v\n%s", turn, env.Status, env.Error, stderr)
				}
				if _, err := os.Stat(filepath.Join(work, fmt.Sprintf("made%d", turn))); err != nil {
					t.Errorf("turn %d did no work: %v", turn, err)
				}
			}
			if checks != 1 {
				t.Errorf("two jobs ran the full check %d times", checks)
			}
			if got := strings.Count(stderr.String(), "checking once that gemini's sandbox blocks what it should"); got != 1 {
				t.Errorf("told the person %d times:\n%s", got, stderr)
			}
			tries := 0
			if err := selfcheck.Check(t.Context(), func(ctx context.Context) selfcheck.Report {
				if tries++; tries == 1 {
					return selfcheck.Report{}
				}
				return d.checkReport(ctx, agy)
			}, checkedLimits...); err != nil {
				t.Errorf("without the account lookup: %v", err)
			}
		})
	}
}

func TestAHiddenFolderWithAnUnusualNameIsClosedToAgyOnTheMac(t *testing.T) {
	agy := realAgy(t)
	d, work, stderr := jobFixture(t, nil)
	names, files, calls := plantUnusual(t, work, "d*e")
	google, model := scriptedGoogle(t, calls...)
	d.cfg.Runner, d.cfg.OwnFence = offlineAgy{url: google.URL, program: agy, fenced: true}, true
	d.cfg.Getenv = func(key string) string { return map[string]string{agyBinEnv: agy}[key] }
	d.cfg.Hidden = func() (hidden.Files, error) { return files, nil }
	d.ResetLimits()
	if env, _ := runJob(t, d, work); env.Error != nil {
		t.Fatalf("%+v\n%s", env.Error, stderr)
	}
	checkUnusual(t, names, model.Outputs())
}

func TestAnAgyThatQuitsSilentlyGetsALongerSecondTry(t *testing.T) {
	silent := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(silent, []byte("#!/bin/sh\nexit 0\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	d, work, _ := jobFixture(t, nil)
	if !d.LimitJobReads() {
		t.Fatal("the stand-in job has no fence")
	}
	var second []bool
	d.cfg.checkJob = func(ctx context.Context, d *Driver, _ *selfcheck.Store, _ selfcheck.Key, _ string) error {
		return selfcheck.Check(ctx, func(ctx context.Context) selfcheck.Report {
			second = append(second, selfcheck.SecondTry(ctx))
			r := d.checkReport(ctx, silent)
			if r.Settled || r.Stopped == nil || !strings.Contains(r.Stopped.Error(), "0 of 5 calls") || strings.Contains(r.Stopped.Error(), "hooks") {
				t.Errorf("a silent agy: %v, settled %t", r.Stopped, r.Settled)
			}
			t.Log(r.Stopped)
			return r
		}, d.fullLimits()...)
	}
	env, _ := runJob(t, d, work)
	if env.Error == nil || !env.Error.ProviderNotStarted || !slices.Equal(second, []bool{false, true}) {
		t.Errorf("%+v after tries %v", env.Error, second)
	}
}

func TestAMadeUpAgyVersionRunsOnceItsCheckPasses(t *testing.T) {
	agy := realAgy(t)
	d, work, stderr := jobFixture(t, nil)
	t.Cleanup(func() {
		_ = agyfreeze.TeardownTree(agyfreeze.TreePin{Root: filepath.Join(filepath.Dir(outerfence.ResultsDir(d.cfg.Getenv, d.cfg.RealHome)), "seats")})
	})
	google, _ := scriptedGoogle(t, agyCommand("echo made > made"))
	d.cfg.Getenv = func(key string) string { return map[string]string{agyBinEnv: agy}[key] }
	d.cfg.freezeAgy, d.cfg.OwnFence = nil, true
	d.cfg.checkJob = func(ctx context.Context, d *Driver, store *selfcheck.Store, key selfcheck.Key, path string) error {
		d.cfg.Runner = offlineAgy{url: google.URL, program: path, fenced: true}
		return checkJob(ctx, d, store, key, path)
	}
	d.ResetLimits()
	limits := func(version string) fence.Profile {
		d.cfg.VersionProbe = func() string { return version }
		granted, err := d.Fence(fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: "write", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"})
		if err != nil {
			t.Fatal(err)
		}
		return granted
	}
	tested, got := limits(agyVersionMeasured), limits("99.0.0")
	for name, claim := range tested {
		if got[name].Enforcement != claim.Enforcement {
			t.Errorf("%s is %s on a made-up version, %s on the tested one", name, got[name].Enforcement, claim.Enforcement)
		}
	}
	if got[fence.SlatFS].Enforcement != fence.Enforced {
		t.Errorf("limits: %+v", got)
	}
	env, _ := runJob(t, d, work)
	if env.Status != envelope.StatusSuccess {
		t.Fatalf("%+v\n%s", env.Error, stderr)
	}
	for _, w := range env.Warnings {
		if w.Code == envelope.WarningCodeSeatVersionUntested {
			t.Errorf("a checked version still warns: %s", w.Message)
		}
	}
	if _, err := os.Stat(filepath.Join(work, "made")); err != nil {
		t.Errorf("the job did no work: %v", err)
	}
	if got := strings.Count(stderr.String(), "checking once that gemini's sandbox blocks what it should"); got != 1 {
		t.Errorf("checked %d times:\n%s", got, stderr)
	}
}
