package codex

import "testing"

func TestDefaultModel_IsSet(t *testing.T) {
	if DefaultModel == "" {
		t.Fatal("DefaultModel must not be empty")
	}
}
