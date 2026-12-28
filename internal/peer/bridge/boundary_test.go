package bridge

import (
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/status"
)

func TestUnadmittedMatchesStatusConstant(t *testing.T) {
	if Unadmitted != status.Unadmitted {
		t.Fatalf("bridge.Unadmitted %q != status.Unadmitted %q — if this divergence is intended, change this test with a reason", Unadmitted, status.Unadmitted)
	}
}

func admittedFixtureHost() Host {
	return Host{ID: "codex-cli", Version: "0.146.0", Display: "Codex CLI"}
}

func TestAdmitReceiptPassesCleanHost(t *testing.T) {
	var rep Report
	in := Receipt{Host: admittedFixtureHost()}
	out := AdmitReceipt(in, &rep)
	if out.Host != in.Host {
		t.Fatalf("clean host block was altered: %+v", out.Host)
	}
	if rep.HostFieldsRejected != 0 {
		t.Fatalf("clean host block counted %d rejections", rep.HostFieldsRejected)
	}
}

func TestAdmitReceiptRejectsAndCounts(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Host)
		field  func(Host) string
	}{
		{"id outside charset", func(h *Host) { h.ID = "Codex CLI!" }, func(h Host) string { return h.ID }},
		{"id leading hyphen", func(h *Host) { h.ID = "-codex" }, func(h Host) string { return h.ID }},
		{"version control chars", func(h *Host) { h.Version = "0.146.0\x1b[2Jcls" }, func(h Host) string { return h.Version }},
		{"version overlong", func(h *Host) { h.Version = string(make([]byte, 65)) }, func(h Host) string { return h.Version }},
		{"version empty", func(h *Host) { h.Version = "" }, func(h Host) string { return h.Version }},
		{"display newline", func(h *Host) { h.Display = "Codex\nCLI" }, func(h Host) string { return h.Display }},
		{"version invalid utf8", func(h *Host) { h.Version = "\xff\xfe" }, func(h Host) string { return h.Version }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var rep Report
			in := Receipt{Host: admittedFixtureHost()}
			tc.mutate(&in.Host)
			rejectedValue := tc.field(in.Host)
			out := AdmitReceipt(in, &rep)
			if got := tc.field(out.Host); got != Unadmitted {
				t.Fatalf("expected %q, got %q", Unadmitted, got)
			}
			if rep.HostFieldsRejected != 1 {
				t.Fatalf("expected 1 rejection counted, got %d", rep.HostFieldsRejected)
			}
			if rejectedValue != "" && out.Host.ID+out.Host.Version+out.Host.Display == rejectedValue {
				t.Fatal("rejected bytes crossed the boundary")
			}
			if got := tc.field(in.Host); got != rejectedValue {
				t.Fatal("AdmitReceipt mutated its argument")
			}
		})
	}
}

func TestAdmitReceiptEmptyDisplayIsAbsentNotRejected(t *testing.T) {
	var rep Report
	in := Receipt{Host: Host{ID: "codex-cli", Version: "0.146.0"}}
	out := AdmitReceipt(in, &rep)
	if out.Host.Display != "" || rep.HostFieldsRejected != 0 {
		t.Fatalf("an absent optional display must pass untouched: %+v (%d rejections)", out.Host, rep.HostFieldsRejected)
	}
}
