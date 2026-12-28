//go:build !windows

package gemini

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"
)

func writeMarkerAgy(t *testing.T, path, name, version, marker string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake agy is a shell script; windows behaviour unverified, compile-only")
	}
	if err := os.WriteFile(path, []byte(markerAgyScript(name, version, marker)), 0o755); err != nil {
		t.Fatalf("write fake agy: %v", err)
	}
}

func markerAgyScript(name, version, marker string) string {
	return "#!/bin/sh\n" +
		"if [ \"$1\" = \"--version\" ]; then echo '" + name + " probe' >> '" + marker + "'; echo '" + version + "'; exit 0; fi\n" +
		"echo '" + name + " spawn' >> '" + marker + "'\n" +
		"echo '{\"conversation_id\":\"conv-1\",\"status\":\"SUCCESS\",\"response\":\"ok\"}'\n"
}

func selfUpdatingAgyScript(version, marker string) string {
	return "#!/bin/sh\n" +
		"if [ \"$1\" = \"--version\" ]; then echo '" + version + "'; exit 0; fi\n" +
		"replacement=\"$0.replacement\"\n" +
		"cp \"$0\" \"$replacement\"\n" +
		"mv \"$replacement\" \"$0\" 2>/dev/null\n" +
		"update_rc=$?\n" +
		"printf 'spawn=%s update_rc=%s\\n' \"$0\" \"$update_rc\" >> '" + marker + "'\n" +
		"echo '{\"conversation_id\":\"conv-1\",\"status\":\"SUCCESS\",\"response\":\"ok\"}'\n"
}

func readMarker(t *testing.T, marker string) string {
	t.Helper()
	b, err := os.ReadFile(marker)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

func agyTestDriver(t *testing.T, env map[string]string) *Driver {
	t.Helper()
	return New(Config{
		Runner:   ExecRunner{},
		BlobRoot: filepath.Join(t.TempDir(), "blobs"),

		SessionRoot: seedSession(t.TempDir()),
		NestProber:  fakeNestProber(nestProbeResult{Platform: runtime.GOOS}),
		Getenv: func(k string) string {
			if v, ok := env[k]; ok {
				return v
			}
			return os.Getenv(k)
		},
		freezeAgy: func(bin agyBinary) (frozenAgy, error) { return frozenAgy{binary: bin}, nil },
	})
}

func fakeAgyDirOnPath(t *testing.T, name, version, marker string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "agy")
	writeMarkerAgy(t, p, name, version, marker)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv(agyBinEnv, "")
	return p
}

func hermeticAgyOnPath(t *testing.T, name, version, marker string) string {
	t.Helper()
	isolateAgyLookup(t)
	return fakeAgyDirOnPath(t, name, version, marker)
}

func realPath(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestAgyResolve_EnvWins(t *testing.T) {
	resetAgyVersionCache(t)
	marker := filepath.Join(t.TempDir(), "marker")
	hermeticAgyOnPath(t, "pathagy", hostAgyPin, marker)
	envAgy := filepath.Join(t.TempDir(), "agy-pinned")
	writeMarkerAgy(t, envAgy, "envagy", hostAgyPin, marker)

	d := agyTestDriver(t, map[string]string{agyBinEnv: envAgy})
	ceil := d.boundCeiling()
	if d.boundAgy.Source != agySourceEnv || d.boundAgy.Path != realPath(t, envAgy) {
		t.Fatalf("bound %+v, want the PEER_AGY_BIN binary with Source=env", d.boundAgy)
	}
	if _, err := d.Invoke(context.Background(), testEngagement(), "ping"); err != nil {
		t.Fatal(err)
	}
	got := readMarker(t, marker)
	if !strings.Contains(got, "envagy probe") || !strings.Contains(got, "envagy spawn") || strings.Contains(got, "pathagy") {
		t.Fatalf("marker = %q, want probe and spawn both from the PEER_AGY_BIN binary and nothing from PATH", got)
	}
	for slat, p := range ceil {
		if p.Detail == nil || !strings.Contains(*p.Detail, "agy from PEER_AGY_BIN") {
			t.Errorf("slat %s Detail lacks the source clause: %v", slat, p.Detail)
		}
		if p.Detail != nil && strings.Contains(*p.Detail, filepath.Dir(envAgy)) {
			t.Errorf("slat %s Detail prints the binary's path: %q", slat, *p.Detail)
		}
	}
}

func TestAgyResolve_EnvInvalidIsHonorNotFallback(t *testing.T) {
	notExec := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(notExec, []byte("#!/bin/sh\necho 1.3.0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"relative":       "agy",
		"missing":        filepath.Join(t.TempDir(), "nope", "agy"),
		"not-executable": notExec,
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			resetAgyVersionCache(t)
			marker := filepath.Join(t.TempDir(), "marker")
			hermeticAgyOnPath(t, "pathagy", hostAgyPin, marker)

			d := agyTestDriver(t, map[string]string{agyBinEnv: value})
			for slat, p := range d.boundCeiling() {
				if p.Enforcement != fence.Honor {
					t.Errorf("slat %s = %s, want honor", slat, p.Enforcement)
				}
				if p.Detail == nil || !strings.Contains(*p.Detail, agyBinEnv) {
					t.Errorf("slat %s Detail does not name %s: %v", slat, agyBinEnv, p.Detail)
				} else if filepath.IsAbs(value) && strings.Contains(*p.Detail, value) {
					t.Errorf("slat %s Detail prints the value: %q", slat, *p.Detail)
				}
			}
			env, err := d.Invoke(context.Background(), testEngagement(), "ping")
			if err != nil {
				t.Fatal(err)
			}
			if env.Status != envelope.StatusError || env.Error == nil || env.Error.Code != "fence_setup_failed" {
				t.Fatalf("Invoke = %+v, want fence_setup_failed", env.Error)
			}
			if got := readMarker(t, marker); got != "" {
				t.Fatalf("the PATH agy ran (%q); an unusable PEER_AGY_BIN must never fall back to PATH", got)
			}
		})
	}
}

func TestAgyResolve_ProbeAndSpawnSameBinary(t *testing.T) {
	resetAgyVersionCache(t)
	marker := filepath.Join(t.TempDir(), "marker")
	first := hermeticAgyOnPath(t, "first", hostAgyPin, marker)

	d := agyTestDriver(t, nil)
	d.boundCeiling()
	if d.boundAgy.Path != realPath(t, first) || d.boundAgy.Source != agySourcePath {
		t.Fatalf("bound %+v, want the first agy on PATH", d.boundAgy)
	}
	fakeAgyDirOnPath(t, "second", "9.9.9", marker)
	oldMasks := linuxSocketMasksFn
	linuxSocketMasksFn = func() []string { return nil }
	t.Cleanup(func() { linuxSocketMasksFn = oldMasks })
	spawn, err := buildLinuxSpawn(fenceReadOnly, "", d.boundAgy.spawnPath(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if spawn.Path != d.boundAgy.Path {
		t.Fatalf("unwrapped spawn path = %q, want the bound agy %q", spawn.Path, d.boundAgy.Path)
	}
	if _, err := d.Invoke(context.Background(), testEngagement(), "ping"); err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if got := readMarker(t, marker); got != "first probe\nfirst spawn\n" {
		t.Fatalf("marker = %q, want the probed agy to be the one spawned", got)
	}
}

func TestAgyFreeze_PreventsSelfUpdateBeforeSpawn(t *testing.T) {
	for _, call := range []struct {
		name string
		run  func(*Driver) (*envelope.Envelope, error)
	}{
		{"invoke", func(d *Driver) (*envelope.Envelope, error) {
			return d.Invoke(context.Background(), testEngagement(), "ping")
		}},
		{"resume", func(d *Driver) (*envelope.Envelope, error) {
			return d.Resume(context.Background(), resumeEngagement(), "again")
		}},
	} {
		t.Run(call.name, func(t *testing.T) {
			resetAgyVersionCache(t)
			marker := filepath.Join(t.TempDir(), "marker")
			original := filepath.Join(t.TempDir(), "agy")
			if err := os.WriteFile(original, []byte(selfUpdatingAgyScript(hostAgyPin, marker)), 0o755); err != nil {
				t.Fatal(err)
			}
			d := agyTestDriver(t, map[string]string{agyBinEnv: original})
			d.cfg.freezeAgy = nil
			d.boundCeiling()

			env, err := call.run(d)
			if err != nil {
				t.Fatal(err)
			}
			if env.Status != envelope.StatusSuccess {
				t.Fatalf("%s = %+v, want the fake's successful envelope", call.name, env.Error)
			}
			got := readMarker(t, marker)
			if strings.Contains(got, "spawn="+original) {
				t.Fatalf("spawned the mutable source instead of a private copy: %q", got)
			}
			if !strings.Contains(got, "update_rc=1") {
				t.Fatalf("the frozen copy accepted the fake self-update: %q", got)
			}
		})
	}
}

func TestAgyFreeze_TamperedCopyRefusesBeforeRunner(t *testing.T) {
	for _, call := range []struct {
		name string
		run  func(*Driver) (*envelope.Envelope, error)
	}{
		{"invoke", func(d *Driver) (*envelope.Envelope, error) {
			return d.Invoke(context.Background(), testEngagement(), "ping")
		}},
		{"resume", func(d *Driver) (*envelope.Envelope, error) {
			return d.Resume(context.Background(), resumeEngagement(), "again")
		}},
	} {
		t.Run(call.name, func(t *testing.T) {
			fake := filepath.Join(t.TempDir(), "agy")
			writeMarkerAgy(t, fake, "source", hostAgyPin, filepath.Join(t.TempDir(), "marker"))
			tampered := filepath.Join(t.TempDir(), "frozen-agy")
			if err := os.WriteFile(tampered, []byte("not the attested bytes"), 0o755); err != nil {
				t.Fatal(err)
			}
			runner := &fakeRunner{stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"unreachable"}`)}
			d := newTestDriver(Config{
				Runner: runner, BlobRoot: t.TempDir(), Stderr: io.Discard,
				Getenv: func(key string) string {
					if key == agyBinEnv {
						return fake
					}
					return ""
				},
				freezeAgy: func(bin agyBinary) (frozenAgy, error) {
					return frozenAgy{binary: bin, pin: agyfreeze.Pin{Path: tampered, SHA: strings.Repeat("0", 64)}}, nil
				},
			})

			env, err := call.run(d)
			if err != nil {
				t.Fatal(err)
			}
			if env.Error == nil || env.Error.Code != "driver_contract_violation" || !strings.Contains(env.Error.Message, "got ") || !strings.Contains(env.Error.Message, "want ") {
				t.Fatalf("%s = %+v, want an attestation refusal naming actual and expected hashes", call.name, env.Error)
			}
			if runner.gotArgs != nil {
				t.Fatalf("Runner ran despite a pre-spawn SHA mismatch: args=%v", runner.gotArgs)
			}
		})
	}
}

func TestAgyFreeze_PostRunHashMismatchDowngradesFenceToHonor(t *testing.T) {
	for _, call := range []struct {
		name string
		run  func(*Driver, *driver.Engagement) (*envelope.Envelope, error)
	}{
		{"invoke", func(d *Driver, e *driver.Engagement) (*envelope.Envelope, error) {
			return d.Invoke(context.Background(), e, "ping")
		}},
		{"resume", func(d *Driver, e *driver.Engagement) (*envelope.Envelope, error) {
			return d.Resume(context.Background(), e, "again")
		}},
	} {
		t.Run(call.name, func(t *testing.T) {
			platformPin := agyPinFor(runtime.GOOS)
			fake := filepath.Join(t.TempDir(), "agy")
			writeMarkerAgy(t, fake, "source", platformPin, filepath.Join(t.TempDir(), "marker"))
			attested := filepath.Join(t.TempDir(), "frozen-agy")
			if err := os.WriteFile(attested, []byte("before"), 0o755); err != nil {
				t.Fatal(err)
			}
			sha, err := agyfreeze.SHA256File(attested)
			if err != nil {
				t.Fatal(err)
			}
			runner := &fakeRunner{stdout: []byte(`{"conversation_id":"conv-1","status":"SUCCESS","response":"retained"}`)}
			runner.onRun = func() {
				if err := os.WriteFile(attested, []byte("after"), 0o755); err != nil {
					t.Fatalf("tamper frozen copy after runner start: %v", err)
				}
			}
			d := newTestDriver(Config{
				Runner: runner, BlobRoot: t.TempDir(), Stderr: io.Discard,
				WorkspaceWrite: true,
				VersionProbe:   func() string { return platformPin },
				Getenv: func(key string) string {
					if key == agyBinEnv {
						return fake
					}
					return ""
				},
				freezeAgy: func(bin agyBinary) (frozenAgy, error) {
					return frozenAgy{binary: bin, pin: agyfreeze.Pin{Path: attested, SHA: sha}}, nil
				},
			})
			d.lastFence, d.lastFenceSet = fenceVerdict{Verified: true}, true
			request := fence.Request{
				fence.SlatFS:       "readonly",
				fence.SlatLedger:   "none",
				fence.SlatNet:      "deny",
				fence.SlatServices: "deny",
				fence.SlatSecrets:  "deny",
			}
			grant, err := d.Fence(request)
			if err != nil {
				t.Fatalf("Fence: %v", err)
			}
			enforced := 0
			for _, slat := range fence.AllSlats {
				if grant[slat].Enforcement == fence.Enforced {
					enforced++
				}
			}
			if enforced == 0 {
				t.Skipf("%s platform ceiling has no enforced cell: %+v", runtime.GOOS, grant)
			}
			var e *driver.Engagement
			if call.name == "resume" {
				e = resumeEngagement()
			} else {
				e = testEngagement()
			}
			e.Fence = grant

			env, err := call.run(d, e)
			if err != nil {
				t.Fatal(err)
			}
			if env.Status != envelope.StatusSuccess || env.Response == nil || env.Continuation.ID == nil || *env.Continuation.ID != "conv-1" {
				t.Fatalf("post-run mismatch discarded provider result: %+v", env)
			}
			if env.FenceBasis != fence.BasisApplied {
				t.Fatalf("FenceBasis = %q, want %q for a completed provider run", env.FenceBasis, fence.BasisApplied)
			}
			if env.FenceDowngrade == nil || env.FenceDowngrade.Reason != envelope.FenceDowngradeReasonBinaryIdentityChanged || len(env.FenceDowngrade.Slats) != len(fence.AllSlats) {
				t.Fatalf("FenceDowngrade = %+v, want typed binary identity evidence for every slat", env.FenceDowngrade)
			}
			for _, slat := range fence.AllSlats {
				profile, ok := env.Fence[slat]
				if !ok {
					t.Errorf("Fence lacks %s after post-run hash mismatch", slat)
					continue
				}
				if profile.Mode != request[slat] {
					t.Errorf("Fence[%s].Mode = %q, want original grant %q", slat, profile.Mode, request[slat])
				}
				if profile.Enforcement != fence.Honor || profile.HonorReason != fence.ReasonUnmeasured {
					t.Errorf("Fence[%s] = %+v, want honor/unmeasured after the attested binary changed", slat, profile)
				}
				if profile.Detail == nil || !strings.Contains(*profile.Detail, "got ") || !strings.Contains(*profile.Detail, "want ") {
					t.Errorf("Fence[%s].Detail = %v, want the SHA mismatch evidence", slat, profile.Detail)
				}
				if profile.Summary != "" || profile.How != "" {
					t.Errorf("Fence[%s] retained stale human text: summary=%q how=%q", slat, profile.Summary, profile.How)
				}
				if len(profile.SubClaims) != 0 {
					t.Errorf("Fence[%s] retained stale sub-claims: %+v", slat, profile.SubClaims)
				}
				if got := fence.PlainSummary(slat, profile); !strings.HasPrefix(got, "Not enforced:") {
					t.Errorf("PlainSummary(%s) = %q, want generic not-enforced text", slat, got)
				}
				if got := fence.PlainHow(profile); !strings.HasPrefix(got, "nothing enforces this:") {
					t.Errorf("PlainHow(%s) = %q, want generic honor text", slat, got)
				}
			}
			warning, ok := warningByCode(env.Warnings, warningCodeFrozenAgyHashChanged)
			if !ok || !strings.Contains(warning.Message, "got ") || !strings.Contains(warning.Message, "want ") {
				t.Fatalf("Warnings = %+v, want retained-result SHA mismatch warning naming both hashes", env.Warnings)
			}

			wire, err := json.Marshal(env)
			if err != nil {
				t.Fatalf("marshal result envelope: %v", err)
			}
			var delivered struct {
				FenceBasis     fence.Basis `json:"fence_basis"`
				FenceDowngrade *struct {
					Reason string `json:"reason"`
					Slats  []struct {
						Slat string `json:"slat"`
					} `json:"slats"`
				} `json:"fence_downgrade"`
				Fence map[string]struct {
					Mode        string            `json:"mode"`
					Enforcement fence.Enforcement `json:"enforcement"`
					HonorReason fence.HonorReason `json:"honor_reason"`
				} `json:"fence"`
			}
			if err := json.Unmarshal(wire, &delivered); err != nil {
				t.Fatalf("unmarshal result envelope wire output: %v", err)
			}
			if delivered.FenceBasis != fence.BasisApplied {
				t.Errorf("wire fence_basis = %q, want %q", delivered.FenceBasis, fence.BasisApplied)
			}
			if delivered.FenceDowngrade == nil || delivered.FenceDowngrade.Reason != string(envelope.FenceDowngradeReasonBinaryIdentityChanged) || len(delivered.FenceDowngrade.Slats) != len(fence.AllSlats) {
				t.Errorf("wire fence_downgrade = %+v, want typed binary-identity evidence for every slat", delivered.FenceDowngrade)
			}
			for _, slat := range fence.AllSlats {
				profile, ok := delivered.Fence[string(slat)]
				if !ok || profile.Mode != request[slat] || profile.Enforcement != fence.Honor || profile.HonorReason != fence.ReasonUnmeasured {
					t.Errorf("wire fence[%s] = %+v, want %q/honor/unmeasured", slat, profile, request[slat])
				}
			}
		})
	}
}

func TestAgyFreeze_PostRunHashMismatchWithoutGrantDoesNotInventModes(t *testing.T) {
	env := &envelope.Envelope{Status: envelope.StatusError, Error: &envelope.Error{Code: "provider_failed", Message: "retained"}}
	got := newTestDriver(Config{Stderr: io.Discard}).downgradeFrozenAgyHashResult(&driver.Engagement{}, env, errors.New("fixture SHA mismatch"))
	if got != env || got.Status != envelope.StatusError || got.Error == nil || got.Error.Code != "provider_failed" {
		t.Fatalf("downgrade lost failure payload: %+v", got)
	}
	if !fence.IsComplete(got.Fence) || got.FenceBasis != "" {
		t.Fatalf("downgrade must retain a schema-valid honor fence without inventing a basis: fence=%+v basis=%q", got.Fence, got.FenceBasis)
	}
	for _, slat := range fence.AllSlats {
		profile := got.Fence[slat]
		if profile.Mode != fence.ModeUnknown || profile.Enforcement != fence.Honor {
			t.Errorf("fence[%s] = %+v, want unknown/honor without a complete grant", slat, profile)
		}
	}
	if _, ok := warningByCode(got.Warnings, warningCodeFrozenAgyHashChanged); !ok {
		t.Fatalf("warnings = %+v, want retained post-run SHA warning", got.Warnings)
	}
	if got.FenceDowngrade == nil || got.FenceDowngrade.Reason != envelope.FenceDowngradeReasonBinaryIdentityChanged || len(got.FenceDowngrade.Slats) != 0 {
		t.Fatalf("FenceDowngrade = %+v, want typed mismatch evidence without invented slats", got.FenceDowngrade)
	}
}

func TestAgyFreeze_PostRunHashMismatchFailureWithGrantKeepsBasisApplied(t *testing.T) {
	grant := fence.Profile{}
	for _, slat := range fence.AllSlats {
		grant[slat] = fence.SlatProfile{Mode: "deny", Enforcement: fence.Enforced}
	}
	env := &envelope.Envelope{Status: envelope.StatusError, Error: &envelope.Error{Code: "provider_failed", Message: "retained"}}
	got := newTestDriver(Config{Stderr: io.Discard}).downgradeFrozenAgyHashResult(&driver.Engagement{Fence: grant}, env, errors.New("fixture SHA mismatch"))
	if got.Status != envelope.StatusError || got.Error == nil || got.Error.Code != "provider_failed" || got.FenceBasis != fence.BasisApplied {
		t.Fatalf("downgrade changed failure receipt or fence basis: %+v", got)
	}
	for _, slat := range fence.AllSlats {
		profile := got.Fence[slat]
		if profile.Mode != "deny" || profile.Enforcement != fence.Honor || profile.HonorReason != fence.ReasonUnmeasured {
			t.Errorf("fence[%s] = %+v, want deny/honor/unmeasured", slat, profile)
		}
	}
	if got.FenceDowngrade == nil || got.FenceDowngrade.Reason != envelope.FenceDowngradeReasonBinaryIdentityChanged || len(got.FenceDowngrade.Slats) != len(fence.AllSlats) {
		t.Fatalf("FenceDowngrade = %+v, want typed evidence for the complete grant", got.FenceDowngrade)
	}
}

func TestAgyFreeze_RehearseFenceReportsSHA(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin freeze rehearsal; portable freeze is covered by TestAgyFreeze_PreventsSelfUpdateBeforeSpawn")
	}
	fake := filepath.Join(t.TempDir(), "agy")
	writeMarkerAgy(t, fake, "source", hostAgyPin, filepath.Join(t.TempDir(), "marker"))
	d := New(Config{
		BlobRoot:   t.TempDir(),
		Stderr:     io.Discard,
		RealHome:   t.TempDir(),
		NestProber: fakeNestProber(nestProbeResult{Platform: runtime.GOOS}),
		Getenv: func(key string) string {
			if key == agyBinEnv {
				return fake
			}
			return os.Getenv(key)
		},
	})
	check := d.RehearseFence()
	if !check.Verified || len(check.FrozenSHA256) != 64 {
		t.Fatalf("RehearseFence = %+v, want a verified 64-hex frozen SHA", check)
	}
	for _, r := range check.FrozenSHA256 {
		if !strings.ContainsRune("0123456789abcdef", r) {
			t.Fatalf("RehearseFence SHA = %q, want lowercase hex", check.FrozenSHA256)
		}
	}
}

func TestAgyFreeze_SweepsDeadFrozenCopies(t *testing.T) {
	tmp := t.TempDir()
	dir := filepath.Join(tmp, frozenAgyPrefix+"dead")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(dir, "agy")
	if err := os.WriteFile(bin, []byte("stale"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "peer-owner.pid"), []byte("4242"), 0o600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "darwin" {
		if err := os.Chmod(bin, 0o555); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
	}
	orig := pidAlive
	pidAlive = func(int) bool { return false }
	t.Cleanup(func() { pidAlive = orig })
	t.Setenv("TMPDIR", tmp)
	_ = New(Config{})
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("dead frozen agy copy survived startup sweep: %v", err)
	}
}

func inode(t *testing.T, p string) uint64 {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return uint64(fi.Sys().(*syscall.Stat_t).Ino)
}

func TestAgyBinding_ReplacedAfterFenceRefusesSpawn(t *testing.T) {
	rewrites := map[string]func(t *testing.T, p, marker string){
		"rename-over": func(t *testing.T, p, marker string) {
			before := inode(t, p)
			tmp := filepath.Join(filepath.Dir(p), "agy.new")
			writeMarkerAgy(t, tmp, "replaced", "1.3.3", marker)
			if err := os.Rename(tmp, p); err != nil {
				t.Fatal(err)
			}
			if inode(t, p) == before {
				t.Fatal("rename-over kept the inode; the shape under test did not happen")
			}
		},
		"in-place": func(t *testing.T, p, marker string) {
			before, _ := os.Stat(p)
			ino := inode(t, p)
			time.Sleep(20 * time.Millisecond)
			f, err := os.OpenFile(p, os.O_WRONLY|os.O_TRUNC, 0)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.WriteString(markerAgyScript("replaced", sameLengthOtherVersion(), marker)); err != nil {
				t.Fatal(err)
			}
			f.Close()
			after, _ := os.Stat(p)
			if inode(t, p) != ino || after.Size() != before.Size() {
				t.Fatalf("in-place rewrite changed inode or size (ino %d->%d, size %d->%d); the shape under test did not happen",
					ino, inode(t, p), before.Size(), after.Size())
			}
		},
	}
	for name, rewrite := range rewrites {
		t.Run(name, func(t *testing.T) {
			resetAgyVersionCache(t)
			marker := filepath.Join(t.TempDir(), "marker")
			p := hermeticAgyOnPath(t, "original", hostAgyPin, marker)
			d := agyTestDriver(t, nil)
			d.cfg.freezeAgy = nil
			d.boundCeiling()
			rewrite(t, p, marker)

			env, err := d.Invoke(context.Background(), testEngagement(), "ping")
			if err != nil {
				t.Fatal(err)
			}
			if env.Error == nil || env.Error.Code != "driver_contract_violation" || !strings.Contains(env.Error.Message, "changed after its fence was derived") {
				t.Fatalf("Invoke error = %+v, want driver_contract_violation naming the change", env.Error)
			}
			if got := readMarker(t, marker); strings.Contains(got, "spawn") {
				t.Fatalf("marker = %q: agy ran after its identity changed", got)
			}
			env, err = d.Resume(context.Background(), resumeEngagement(), "again")
			if err != nil {
				t.Fatal(err)
			}
			if env.Error == nil || env.Error.Code != "driver_contract_violation" {
				t.Fatalf("Resume error = %+v, want driver_contract_violation", env.Error)
			}
		})
	}
}

func TestAgyCache_IdentityChangeReprobes(t *testing.T) {
	resetAgyVersionCache(t)
	marker := filepath.Join(t.TempDir(), "marker")
	p := hermeticAgyOnPath(t, "old", hostAgyPin, marker)
	d := agyTestDriver(t, nil)

	mismatch := "is not the measured version"
	for slat, c := range d.boundCeiling() {
		if c.Detail != nil && strings.Contains(*c.Detail, mismatch) {
			t.Fatalf("slat %s: the pinned fake already reads as a mismatch: %q", slat, *c.Detail)
		}
	}
	if runtime.GOOS == shippedPlatform {
		enforced := 0
		for _, c := range d.boundCeiling() {
			if c.Enforcement == fence.Enforced {
				enforced++
			}
		}
		if enforced == 0 {
			t.Fatal("pinned fake on the shipped platform derived no enforced slat; the positive control did not take")
		}
	}

	tmp := filepath.Join(filepath.Dir(p), "agy.new")
	writeMarkerAgy(t, tmp, "new", "9.9.9", marker)
	if err := os.Rename(tmp, p); err != nil {
		t.Fatal(err)
	}
	// Off the shipped platform the platform gate names itself first and
	// masks the version Detail, so only darwin can check the wording; the
	// re-probe itself is proven on every platform by the marker below.
	wantDetail := runtime.GOOS == shippedPlatform
	for slat, c := range d.boundCeiling() {
		if c.Enforcement != fence.Honor || (wantDetail && (c.Detail == nil || !strings.Contains(*c.Detail, "agy 9.9.9 is not"))) {
			t.Errorf("slat %s after replacement = %s %q, want honor naming 9.9.9", slat, c.Enforcement, derefDetail(c.Detail))
		}
	}
	if got := readMarker(t, marker); !strings.Contains(got, "new probe") {
		t.Fatalf("marker = %q, want the replaced binary re-probed", got)
	}
}

func TestAgySymlinkTargetIdentity(t *testing.T) {
	resetAgyVersionCache(t)
	marker := filepath.Join(t.TempDir(), "marker")
	target := filepath.Join(t.TempDir(), "agy-real")
	writeMarkerAgy(t, target, "target", hostAgyPin, marker)
	isolateAgyLookup(t)
	linkDir := t.TempDir()
	if err := os.Symlink(target, filepath.Join(linkDir, "agy")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", linkDir)
	t.Setenv(agyBinEnv, "")

	d := agyTestDriver(t, nil)
	d.cfg.freezeAgy = nil
	d.boundCeiling()
	if d.boundAgy.Path != realPath(t, target) {
		t.Fatalf("bound %q, want the symlink's target %q", d.boundAgy.Path, realPath(t, target))
	}
	tmp := target + ".new"
	writeMarkerAgy(t, tmp, "rewritten", "1.3.3", marker)
	if err := os.Rename(tmp, target); err != nil {
		t.Fatal(err)
	}
	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatal(err)
	}
	if env.Error == nil || env.Error.Code != "driver_contract_violation" {
		t.Fatalf("Invoke error = %+v, want driver_contract_violation after the symlink target was rewritten", env.Error)
	}
	if got := readMarker(t, marker); strings.Contains(got, "spawn") {
		t.Fatalf("marker = %q: agy ran after its target changed", got)
	}
}

func TestDetectAgyVersion_ReadsEnvAndPath(t *testing.T) {
	resetAgyVersionCache(t)
	marker := filepath.Join(t.TempDir(), "marker")
	hermeticAgyOnPath(t, "pathagy", "1.0.1", marker)
	if got := DetectAgyVersion(); got != "1.0.1" {
		t.Fatalf("DetectAgyVersion() = %q, want the PATH agy's 1.0.1", got)
	}
	envAgy := filepath.Join(t.TempDir(), "agy")
	writeMarkerAgy(t, envAgy, "envagy", "1.0.2", marker)
	t.Setenv(agyBinEnv, envAgy)
	if got := DetectAgyVersion(); got != "1.0.2" {
		t.Fatalf("DetectAgyVersion() = %q, want PEER_AGY_BIN's 1.0.2", got)
	}
	t.Setenv(agyBinEnv, "relative/agy")
	if got := DetectAgyVersion(); got != "" {
		t.Fatalf("DetectAgyVersion() = %q, want \"\" for an unusable PEER_AGY_BIN", got)
	}
}

func TestBindAgyPathRefusesWindowsSideOnWSL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agy.exe")
	writeMarkerAgy(t, path, "windows-side", hostAgyPin, filepath.Join(t.TempDir(), "marker"))
	_, err := bindAgyPathForWSL(path, agySourcePath, wsl.Info{Detected: true})
	var refusal *driver.SeatBinaryError
	if !errors.As(err, &refusal) || refusal.Reason != driver.SeatBinaryWindowsSide {
		t.Fatalf("bindAgyPathForWSL error = %v, want windows-side refusal", err)
	}
}

func TestResolveAgyWithPropagatesWindowsSideRefusalFromEverySource(t *testing.T) {
	previous := agyWSLInfo
	agyWSLInfo = func() wsl.Info { return wsl.Info{Detected: true} }
	t.Cleanup(func() { agyWSLInfo = previous })

	root := t.TempDir()
	windowsAgy := filepath.Join(root, "agy.exe")
	if err := os.WriteFile(windowsAgy, []byte("MZ Windows fixture"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		getenv func(string) string
		lookup func(string) (string, error)
	}{
		{
			name: "PEER_AGY_BIN",
			getenv: func(key string) string {
				if key == agyBinEnv {
					return windowsAgy
				}
				return ""
			},
			lookup: func(string) (string, error) { return "", os.ErrNotExist },
		},
		{
			name: "setup-recorded path",
			getenv: func(key string) string {
				if key == "XDG_CONFIG_HOME" {
					return root
				}
				return ""
			},
			lookup: func(string) (string, error) { return "", os.ErrNotExist },
		},
		{
			name: "PATH",
			getenv: func(key string) string {
				if key == "XDG_CONFIG_HOME" {
					return filepath.Join(root, "empty-config")
				}
				return ""
			},
			lookup: func(string) (string, error) { return windowsAgy, nil },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.name == "setup-recorded path" {
				path, err := seatpaths.ConfigPath(tc.getenv, nil)
				if err != nil {
					t.Fatal(err)
				}
				if err := seatpaths.Write(path, map[string]string{"agy": windowsAgy}); err != nil {
					t.Fatal(err)
				}
			}
			_, err := resolveAgyWith(tc.getenv, tc.lookup)
			var refusal *driver.SeatBinaryError
			if !errors.As(err, &refusal) || refusal.Reason != driver.SeatBinaryWindowsSide {
				t.Fatalf("resolveAgyWith %s error = %v, want windows-side refusal", tc.name, err)
			}
		})
	}
}

func derefDetail(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

func sameLengthOtherVersion() string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return '9'
		}
		return r
	}, hostAgyPin)
}
