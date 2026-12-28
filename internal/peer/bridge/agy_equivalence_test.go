package bridge

import "testing"

func TestAgyFixtureHostIDNeedsNoSchemaChange(t *testing.T) {
	claude := loadReceipt(t, "claude.json")
	agy := loadReceipt(t, "agy.json")

	if err := agy.Validate(); err != nil {
		t.Fatalf("agy fixture invalid: %v", err)
	}
	if agy.Host.ID != "antigravity" {
		t.Fatalf("fixture host.id changed out from under this test: got %q", agy.Host.ID)
	}

	var rep Report
	admitted := AdmitReceipt(agy, &rep)
	if admitted.Host.ID != agy.Host.ID {
		t.Fatalf("host.id %q failed admission unexpectedly: %v", agy.Host.ID, rep)
	}
	if rep.HostFieldsRejected != 0 {
		t.Fatalf("expected zero host-authored rejections for a well-formed agy host block, got %d", rep.HostFieldsRejected)
	}

	if diffs := EquivalentReceipts(claude, agy); len(diffs) != 0 {
		t.Fatalf("claude and agy fixtures for the same logical engagement are not equivalent: %v", diffs)
	}

	if claude.Host == agy.Host {
		t.Error("claude and agy fixtures share a host block — vary it so host-authored freedom is exercised")
	}
	if claude.Lineage == agy.Lineage {
		t.Error("claude and agy fixtures share lineage — vary it so host-variant freedom is exercised")
	}
}
