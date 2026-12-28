package claude

import (
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/fence"
)

func TestClaudeVersionMismatchWarnsWithoutChangingClaims(t *testing.T) {
	req := fence.Request{fence.SlatFS: "worktree", fence.SlatLedger: "none", fence.SlatNet: "deny",
		fence.SlatServices: "deny", fence.SlatSecrets: "deny"}
	match := New(Config{Platform: "darwin", VersionProbe: func() string { return claudeVersionMeasured + " (Claude Code)" }})
	drift := New(Config{Platform: "darwin", VersionProbe: func() string { return "9.9.9 (Claude Code)" }})
	pm, err := match.Fence(req)
	if err != nil {
		t.Fatal(err)
	}
	pd, err := drift.Fence(req)
	if err != nil {
		t.Fatal(err)
	}
	for slat, m := range pm {
		d := pd[slat]
		if d.Enforcement != m.Enforcement {
			t.Errorf("%s: a version mismatch changed enforcement %v -> %v; the ruling is warn, not gate", slat, m.Enforcement, d.Enforcement)
		}
		if d.Detail == nil || !strings.Contains(*d.Detail, "is newer than measured claude CLI "+claudeVersionMeasured) || !strings.Contains(*d.Detail, "fence claims stand unchanged") {
			t.Errorf("%s: drift not disclosed in Detail", slat)
		}
		if m.Detail != nil && strings.Contains(*m.Detail, "version note") {
			t.Errorf("%s: matching version must not carry a note", slat)
		}
	}
}

func TestCheckClaudeVersion(t *testing.T) {
	if d := CheckClaudeVersion(""); !d.Absent {
		t.Errorf("empty output must read absent: %+v", d)
	}
	if d := CheckClaudeVersion("2.1.400 (Claude Code)"); !d.Drifted || d.Installed != "2.1.400" {
		t.Errorf("drift: %+v", d)
	}
}

func TestAnUntestedClaudeOnWindowsHoldsNoLimit(t *testing.T) {
	req := fence.MinimalRequest()
	match := New(Config{Platform: "windows", VersionProbe: func() string {
		return claudeVersionMeasuredWindows + " (Claude Code)"
	}})
	drift := New(Config{Platform: "windows", VersionProbe: func() string {
		return claudeVersionMeasured + " (Claude Code)"
	}})
	match.cfg.checkJob, drift.cfg.checkJob = nil, nil
	pm, err := match.Fence(req)
	if err != nil {
		t.Fatal(err)
	}
	pd, err := drift.Fence(req)
	if err != nil {
		t.Fatal(err)
	}
	for slat, m := range pm {
		d := pd[slat]
		if m.Enforcement != fence.Enforced || d.Enforcement != fence.Honor || d.HonorReason != fence.ReasonUnmeasured {
			t.Errorf("%s: %v (%s) became %v (%s)", slat, m.Enforcement, m.HonorReason, d.Enforcement, d.HonorReason)
		}
		for _, s := range d.SubClaims {
			if s.Enforcement != fence.Honor {
				t.Errorf("%s: part %s still says %v", slat, s.Name, s.Enforcement)
			}
		}
		if text := d.Summary + d.How; strings.Contains(text, "claims stand") || !strings.HasPrefix(d.Summary, "Not enforced: peer has not tested Claude Code "+claudeVersionMeasured) {
			t.Errorf("%s: %q", slat, text)
		}
		if d.Detail == nil || !strings.Contains(*d.Detail, "measured claude CLI "+claudeVersionMeasuredWindows) || !strings.Contains(*d.Detail, "last measured "+claudeMeasurementDateWindows) {
			t.Errorf("%s: Windows drift did not name its own measurement: %v", slat, d.Detail)
		}
		if m.Detail != nil && strings.Contains(*m.Detail, "version note") {
			t.Errorf("%s: matching Windows version must not carry a note", slat)
		}
	}

	if err := fence.CheckSubClaims(pd); err != nil {
		t.Error(err)
	}
	if w := drift.UntestedVersionWarning(); !strings.Contains(w, "on Windows its limits are not enforced") || match.UntestedVersionWarning() != "" {
		t.Errorf("warning %q", w)
	}
	unknown := New(Config{Platform: "windows", VersionProbe: func() string { return "" }})
	unknown.cfg.checkJob = nil
	if got, err := unknown.Fence(req); err != nil || got[fence.SlatFS].Enforcement != fence.Honor || unknown.UntestedVersionWarning() != "" {
		t.Errorf("a version that peer cannot read must refuse: %v %v %q", err, got[fence.SlatFS].Enforcement, unknown.UntestedVersionWarning())
	}

	v, date, platform := MeasurementFor("windows")
	if v != claudeVersionMeasuredWindows || date != claudeMeasurementDateWindows || platform != "windows/amd64" {
		t.Fatalf("MeasurementFor(windows) = (%q, %q, %q)", v, date, platform)
	}
}
