package codex

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver/procwall"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestWindowsSandboxMode_ReadsTheWindowsTable(t *testing.T) {
	home := t.TempDir()
	write := func(body string) {
		if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("model = \"x\"\n[windows]\nsandbox = \"unelevated\" # chosen by setup\n[other]\nsandbox = \"elevated\"\n")
	if got := windowsSandboxMode("windows", home); got != "unelevated" {
		t.Fatalf("mode = %q, want unelevated", got)
	}
	if got := windowsSandboxMode("darwin", home); got != "" {
		t.Fatalf("off windows the mode must be empty, got %q", got)
	}
	write("[other]\nsandbox = \"elevated\"\n")
	if got := windowsSandboxMode("windows", home); got != "" {
		t.Fatalf("a sandbox key outside [windows] must not count, got %q", got)
	}
	if got := windowsSandboxMode("windows", filepath.Join(home, "absent")); got != "" {
		t.Fatalf("no config means unknown, got %q", got)
	}
}

func TestDeriveCodexCeiling_WindowsMXC(t *testing.T) {
	openSavedVariables(t)
	for _, ww := range []bool{false, true} {
		ceil := deriveCodexCeilingMode("windows", ww, okEnv(), windowsMeasuredMode)
		for _, slat := range []fence.Slat{fence.SlatFS, fence.SlatNet, fence.SlatServices} {
			got := ceil[slat]
			if got.Enforcement != fence.Enforced || got.Detail == nil || !strings.Contains(string(*got.Detail), "Windows-confirmed") {
				t.Fatalf("ww=%v: %s = %v / %v, want enforced with the Windows citation", ww, slat, got.Enforcement, got.Detail)
			}
		}
		if got := ceil[fence.SlatSecrets]; got.Enforcement != fence.Honor || !strings.Contains(got.Summary, "setx") {
			t.Fatalf("ww=%v: codex runs commands, so secrets = %+v", ww, got)
		}
		wantLedger := fence.Enforced
		if ww {
			wantLedger = fence.Brokered
		}
		if got := ceil[fence.SlatLedger].Enforcement; got != wantLedger {
			t.Fatalf("ww=%v: ledger = %v, want %v", ww, got, wantLedger)
		}
		for _, mode := range []string{"", "unelevated", "elevated"} {
			c := deriveCodexCeilingMode("windows", ww, okEnv(), mode)
			for _, slat := range []fence.Slat{fence.SlatFS, fence.SlatNet, fence.SlatServices} {
				if got := c[slat].Enforcement; got != fence.Honor {
					t.Fatalf("ww=%v mode=%q: %s = %v, want honor", ww, mode, slat, got)
				}
			}
		}
	}
}

func TestWindowsSandboxArgs_SelectMXCOnlyOnWindows(t *testing.T) {
	got := strings.Join(windowsSandboxArgs("windows"), " ")
	if got != `-c windows.sandbox="mxc"` {
		t.Fatalf("windows argv = %q, want the mxc selector", got)
	}
	if seatWindowsSandbox("windows") != windowsMeasuredMode {
		t.Fatal("the ceiling must key on the mode the argv selects")
	}
	for _, p := range []string{"darwin", "linux"} {
		if a := windowsSandboxArgs(p); a != nil {
			t.Fatalf("%s argv = %v, want nothing added", p, a)
		}
		if seatWindowsSandbox(p) != "" {
			t.Fatalf("%s: seat mode must be empty", p)
		}
	}
}

func TestFence_WindowsClaimsOnlyAtTheMeasuredCodexVersion(t *testing.T) {
	for _, tc := range []struct {
		raw  string
		want fence.Enforcement
	}{
		{"codex-cli " + codexVersionMeasuredWindows, fence.Enforced},
		{"codex-cli 0.163.0", fence.Honor},
		{"codex-cli " + codexVersionMeasured, fence.Honor},
		{"", fence.Honor},
	} {
		for _, ww := range []bool{false, true} {
			d := newOfflineFenceDriver(Config{WorkspaceWrite: ww, VersionProbe: func() string { return tc.raw }})
			d.platform = "windows"
			req := fence.MinimalRequest()
			if ww {
				req = writeRequest()
			}
			granted, err := d.Fence(req)
			if err != nil {
				t.Fatalf("raw=%q ww=%v: %v", tc.raw, ww, err)
			}
			for _, slat := range []fence.Slat{fence.SlatFS, fence.SlatNet, fence.SlatServices} {
				if strings.Contains(granted[slat].How, "claims stand") {
					t.Fatalf("raw=%q ww=%v %s says that the claims stand: %q", tc.raw, ww, slat, granted[slat].How)
				}
				if got := granted[slat].Enforcement; got != tc.want {
					t.Fatalf("raw=%q ww=%v %s = %q, want %q", tc.raw, ww, slat, got, tc.want)
				}
			}
			if got := granted[fence.SlatSecrets]; got.Enforcement != tc.want {
				t.Fatalf("raw=%q ww=%v secrets = %q, want %q", tc.raw, ww, got.Enforcement, tc.want)
			}
			if tc.want == fence.Honor && !strings.Contains(granted[fence.SlatFS].How, "measured: codex-cli "+codexVersionMeasuredWindows) {
				t.Fatalf("raw=%q: honor How must name the measured version, got %q", tc.raw, granted[fence.SlatFS].How)
			}
		}
	}
}

func openSavedVariables(t *testing.T) {
	t.Helper()
	old := procwall.CheckSaved
	t.Cleanup(func() { procwall.CheckSaved = old })
	procwall.CheckSaved = func() error { return errors.New("saved variables are open") }
}
