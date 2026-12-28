package resultread

import (
	"bytes"
	"encoding/json"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"os"
	"path/filepath"
	"testing"
)

func TestRootSecureRowRejectsLegacyFallbackLaundering(t *testing.T) {
	const id = "eng_root_no_fallback"
	root := t.TempDir()
	path := filepath.Join(root, id+".json")
	plain := []byte(`{"engagement_id":"` + id + `"}`)
	if err := os.WriteFile(path, plain, 0600); err != nil {
		t.Fatal(err)
	}
	if row, err := (Reader{RegistryRoot: root}).SecureRow(id); err != nil || row == nil || row.EngagementID != id {
		t.Fatal("plain positive", err)
	}
	for _, field := range []string{"encoding", "row", "admission"} {
		t.Run(field, func(t *testing.T) {
			raw := []byte(`{"engagement_id":"` + id + `","` + field + `":{}}`)
			var permissive registry.Row
			if err := json.Unmarshal(raw, &permissive); err != nil || permissive.EngagementID != id {
				t.Fatal("fallback positive did not accept fixture", err)
			}
			if row, err := registry.DecodeStoredRow(raw); err == nil || row != nil {
				t.Fatal("canonical negative did not reject fixture")
			}
			if err := os.WriteFile(path, raw, 0600); err != nil {
				t.Fatal(err)
			}
			if row, err := (Reader{RegistryRoot: root}).SecureRow(id); err == nil || row != nil {
				t.Fatal("rejected storage was laundered through legacy fallback")
			}
			after, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(raw, after) {
				t.Fatal("refusal changed stored evidence", err)
			}
		})
	}
}
