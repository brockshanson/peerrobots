package registry

import (
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"os"
	"path/filepath"
	"testing"
)

func TestRootCanonicalRefusedLoserCanRecordRetirement(t *testing.T) {
	raw, e := os.ReadFile(filepath.Join("testdata", "mcp_storage", "valid-voice-two-0.json"))
	if e != nil {
		t.Fatal(e)
	}
	row, e := DecodeStoredRow(raw)
	if e != nil {
		t.Fatal(e)
	}
	row.State = StateError
	row.FenceBasis = fence.BasisRefusedCeiling
	row.Turns = 0
	if _, e = EncodeStoredRow(row); e != nil {
		t.Fatalf("canonical refused birth positive invalid: %v", e)
	}
	at, reason := "2026-10-17T10:00:00Z", "competing-hire loser: original refusal retained"
	row.State = StateRetired
	row.RetiredAt = &at
	row.RetireReason = &reason
	if _, e = EncodeStoredRow(row); e != nil {
		t.Fatalf("canonical refused loser cannot record existing archive retirement: %v", e)
	}
}
