package resultread

import (
	"errors"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"os"
	"path/filepath"
	"testing"
)

func TestRootMissingEnvelopeRootRetainsCanonicalCustody(t *testing.T) {
	raw, e := os.ReadFile(filepath.Join("..", "registry", "testdata", "mcp_storage", "valid-single.json"))
	if e != nil {
		t.Fatal(e)
	}
	row, e := registry.DecodeStoredRow(raw)
	if e != nil {
		t.Fatal(e)
	}
	root := t.TempDir()
	reg := filepath.Join(root, "registry")
	if e = os.Mkdir(reg, 0700); e != nil {
		t.Fatal(e)
	}
	if e = registry.Create(reg, row); e != nil {
		t.Fatal(e)
	}
	env := filepath.Join(root, "envelopes")
	if e = os.Mkdir(env, 0700); e != nil {
		t.Fatal(e)
	}
	r := Reader{RegistryRoot: reg, EnvelopeRoot: env}
	known, e := r.SecureRow(row.EngagementID)
	if e != nil {
		t.Fatal(e)
	}
	if _, ok := registry.MCPAdmissionOf(known); !ok {
		t.Fatal("positive custody not read")
	}
	for _, missingRoot := range []bool{false, true} {
		if missingRoot {
			if e = os.Remove(env); e != nil {
				t.Fatal(e)
			}
		}
		_, e = r.ReadMetadata(Selection{ID: row.EngagementID})
		var unavailable *MetadataUnavailable
		if !errors.As(e, &unavailable) || unavailable.Snapshot == nil || unavailable.Snapshot.Row == nil {
			t.Fatalf("missingRoot=%v: securely read original custody lost: %T %v", missingRoot, e, e)
		}
		if unavailable.Snapshot.Row.EngagementID != row.EngagementID {
			t.Fatal("custody identity drift")
		}
	}
}
