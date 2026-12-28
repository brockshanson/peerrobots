package resultread

import (
	"errors"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"os"
	"path/filepath"
	"testing"
)

func TestM6UnavailableResultRetainsSecureAdmission(t *testing.T) {
	root := t.TempDir()
	b, e := os.ReadFile(filepath.Join("..", "registry", "testdata", "mcp_storage", "valid-single.json"))
	if e != nil {
		t.Fatal(e)
	}
	row, e := registry.DecodeStoredRow(b)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(root, row.EngagementID+".json"), b, 0600); e != nil {
		t.Fatal(e)
	}
	opens := 0
	r := Reader{RegistryRoot: root, EnvelopeRoot: root, BlobRoot: root, OpenBlob: func(string, string) (BlobFile, error) { opens++; return nil, errors.New("forbidden") }}
	snap, e := r.ReadMetadata(Selection{ID: row.EngagementID})
	if e == nil || snap != nil {
		t.Fatal("result unavailability lost")
	}
	var unavailable *MetadataUnavailable
	if !errors.As(e, &unavailable) || unavailable.Snapshot == nil || unavailable.Snapshot.Row == nil {
		t.Fatal("secure custody lost", e)
	}
	if _, ok := registry.MCPAdmissionOf(unavailable.Snapshot.Row); !ok {
		t.Fatal("original custody lost")
	}
	if unavailable.Snapshot.Envelope != nil || opens != 0 {
		t.Fatal("invented result/body", opens)
	}
	if _, e = r.ReadPage(PageQuery{Selection: Selection{ID: row.EngagementID}}); e == nil || opens != 0 {
		t.Fatal("page must remain unavailable")
	}
}

func TestM6MissingOrCorruptResultRetainsOnlyKnownRow(t *testing.T) {
	for _, kind := range []string{"missing-root", "missing-selected", "corrupt-selected", "wrong-identity"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			envroot := filepath.Join(root, "envelopes")
			b, e := os.ReadFile(filepath.Join("..", "registry", "testdata", "mcp_storage", "valid-single.json"))
			if e != nil {
				t.Fatal(e)
			}
			row, e := registry.DecodeStoredRow(b)
			if e != nil {
				t.Fatal(e)
			}
			if e = os.WriteFile(filepath.Join(root, row.EngagementID+".json"), b, 0600); e != nil {
				t.Fatal(e)
			}
			selection := Selection{ID: row.EngagementID, Turn: 2}
			if kind != "missing-root" {
				if e = os.MkdirAll(filepath.Join(envroot, row.EngagementID), 0700); e != nil {
					t.Fatal(e)
				}
				if e = os.WriteFile(filepath.Join(envroot, row.EngagementID, "1.json"), []byte(`{"engagement_id":"`+row.EngagementID+`","turn":1}`), 0600); e != nil {
					t.Fatal(e)
				}
				if kind == "corrupt-selected" {
					if e = os.WriteFile(filepath.Join(envroot, row.EngagementID, "2.json"), []byte("corrupt"), 0600); e != nil {
						t.Fatal(e)
					}
				}
				if kind == "wrong-identity" {
					if e = os.WriteFile(filepath.Join(envroot, row.EngagementID, "2.json"), []byte(`{"engagement_id":"eng_wrong","turn":2}`), 0600); e != nil {
						t.Fatal(e)
					}
				}
			}
			opens := 0
			r := Reader{RegistryRoot: root, EnvelopeRoot: envroot, BlobRoot: root, OpenBlob: func(string, string) (BlobFile, error) { opens++; return nil, errors.New("forbidden") }}
			snap, e := r.ReadMetadata(selection)
			var unavailable *MetadataUnavailable
			if e == nil || snap != nil || !errors.As(e, &unavailable) || unavailable.Snapshot == nil || unavailable.Snapshot.Row.EngagementID != row.EngagementID || unavailable.Snapshot.Envelope != nil {
				t.Fatal("lost known row or invented result", snap, e)
			}
			if _, e = r.ReadPage(PageQuery{Selection: selection}); e == nil || opens != 0 {
				t.Fatal("unavailable result body entered", opens)
			}
			if kind == "missing-root" {
				if _, e = os.Lstat(envroot); !os.IsNotExist(e) {
					t.Fatal("read created result root")
				}
			}
		})
	}
}
