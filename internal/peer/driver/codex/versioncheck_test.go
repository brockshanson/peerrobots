package codex

import (
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestNormalizeCodexVersion(t *testing.T) {
	for in, want := range map[string]string{
		"codex-cli 0.149.1\n":                  "0.149.1",
		"codex-cli 0.154.0":                    "0.154.0",
		"0.162.1":                              "0.162.1",
		"codex-cli 0.150.0\nWARNING: update\n": "0.150.0",
		"":                                     "",
	} {
		if got := normalizeCodexVersion(in); got != want {
			t.Errorf("normalizeCodexVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestDetectCodexVersion_RealSeatBinariesOptIn(t *testing.T) {
	requireRealSeatBinaries(t, "--version probe")
	if got := DetectCodexVersion(); got == "" {
		t.Fatal("real codex --version returned no recognizable version")
	}
}

func fenceWithProbe(t *testing.T, raw string) fence.Profile {
	t.Helper()
	d := New(Config{VersionProbe: func() string { return raw }})
	d.checkJob = nil
	p, err := d.Fence(fence.Request{
		fence.SlatFS:       "readonly",
		fence.SlatLedger:   "none",
		fence.SlatNet:      "deny",
		fence.SlatServices: "deny",
		fence.SlatSecrets:  "deny",
	})
	if err != nil {
		t.Fatalf("Fence: %v", err)
	}
	return p
}

func TestCodexVersion_DriftIsDisclosedAndClaimsStand(t *testing.T) {
	measured, _, _ := MeasurementFor(runtime.GOOS)
	matched := fenceWithProbe(t, "codex-cli "+measured)
	drifted := fenceWithProbe(t, "codex-cli 9.9.9")
	for slat, m := range matched {
		dr := drifted[slat]
		if runtime.GOOS != "windows" && dr.Enforcement != m.Enforcement {
			t.Errorf("slat %s: drift changed enforcement %s -> %s; the ruling is disclose, not downgrade", slat, m.Enforcement, dr.Enforcement)
		}
		if dr.Detail == nil || !strings.Contains(*dr.Detail, "installed codex-cli 9.9.9") || !strings.Contains(*dr.Detail, measured) {
			t.Errorf("slat %s: drifted Detail does not name both versions: %v", slat, dr.Detail)
		}
		if m.Detail != nil && strings.Contains(*m.Detail, "version note") {
			t.Errorf("slat %s: a matching version added a note: %q", slat, *m.Detail)
		}
	}
}

func TestCodexVersion_AbsentIsDisclosed(t *testing.T) {
	for slat, p := range fenceWithProbe(t, "") {
		if p.Detail == nil || !strings.Contains(*p.Detail, "could not be determined") {
			t.Errorf("slat %s: absent codex not disclosed: %v", slat, p.Detail)
		}
	}
}
