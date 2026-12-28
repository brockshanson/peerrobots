package resultread

import (
	"bytes"
	"errors"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

func requireResultreadSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
			t.Skipf("creating a symlink requires Windows Developer Mode or SeCreateSymbolicLinkPrivilege: %v", err)
		}
		t.Fatal(err)
	}
}

func TestDraftSecureRowCanonicalStorage(t *testing.T) {
	for _, name := range []string{"valid-single.json", "valid-parent-two.json", "valid-voice-two-0.json", "valid-cli-plain.json"} {
		t.Run(name, func(t *testing.T) {
			raw, e := os.ReadFile(filepath.Join("..", "registry", "testdata", "mcp_storage", name))
			if e != nil {
				t.Fatal(e)
			}
			expected, e := registry.DecodeStoredRow(raw)
			if e != nil {
				t.Fatal(e)
			}
			root := t.TempDir()
			p := filepath.Join(root, expected.EngagementID+".json")
			if e = os.WriteFile(p, raw, 0600); e != nil {
				t.Fatal(e)
			}
			got, e := (Reader{RegistryRoot: root}).SecureRow(expected.EngagementID)
			if e != nil || got.EngagementID != expected.EngagementID {
				t.Fatal(e)
			}
			_, wantAdmission := registry.MCPAdmissionOf(expected)
			_, hasAdmission := registry.MCPAdmissionOf(got)
			if wantAdmission != hasAdmission {
				t.Fatal("lost canonical custody")
			}
			after, _ := os.ReadFile(p)
			if !bytes.Equal(raw, after) {
				t.Fatal("secure read wrote record")
			}
		})
	}
}
func TestDraftSecureRowNoFallbackOrIdentityEscape(t *testing.T) {
	const id = "eng_00000000000000000000000002"
	for _, name := range []string{"unknown-encoding.json", "duplicate-escaped-key.json", "wrong-member.json", "unknown-inner-field.json", "oversize-record.json"} {
		t.Run(name, func(t *testing.T) {
			raw, e := os.ReadFile(filepath.Join("..", "registry", "testdata", "mcp_storage", name))
			if e != nil {
				t.Fatal(e)
			}
			root := t.TempDir()
			p := filepath.Join(root, id+".json")
			if e = os.WriteFile(p, raw, 0600); e != nil {
				t.Fatal(e)
			}
			got, e := (Reader{RegistryRoot: root}).SecureRow(id)
			if e == nil || got != nil {
				t.Fatal("invalid storage accepted", e)
			}
			after, _ := os.ReadFile(p)
			if !bytes.Equal(raw, after) {
				t.Fatal("rejection wrote record")
			}
		})
	}
	root := t.TempDir()
	raw := []byte(`{"engagement_id":"eng_different"}`)
	if e := os.WriteFile(filepath.Join(root, id+".json"), raw, 0600); e != nil {
		t.Fatal(e)
	}
	if got, e := (Reader{RegistryRoot: root}).SecureRow(id); e == nil || got != nil {
		t.Fatal("plain secure identity weakened")
	}
	if got, e := (Reader{RegistryRoot: root}).SecureRow("../escape"); e == nil || got != nil {
		t.Fatal("traversal accepted")
	}
	outside := filepath.Join(t.TempDir(), "outside")
	if e := os.WriteFile(outside, []byte(`{"engagement_id":"`+id+`"}`), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Remove(filepath.Join(root, id+".json")); e != nil {
		t.Fatal(e)
	}
	requireResultreadSymlink(t, outside, filepath.Join(root, id+".json"))
	if got, e := (Reader{RegistryRoot: root}).SecureRow(id); e == nil || got != nil {
		t.Fatal("outside symlink accepted")
	}
}

func TestDraftSecureRowAcquisitionStillBoundsPlain(t *testing.T) {
	const id = "eng_plain_large"
	root := t.TempDir()
	p := filepath.Join(root, id+".json")
	raw := append([]byte(`{"engagement_id":"`+id+`","name":"`), bytes.Repeat([]byte("x"), 1024*1024)...)
	raw = append(raw, []byte(`"}`)...)
	if got, e := registry.DecodeStoredRow(raw); e != nil || got == nil {
		t.Fatal("plain codec positive", e)
	}
	if e := os.WriteFile(p, raw, 0600); e != nil {
		t.Fatal(e)
	}
	if got, e := (Reader{RegistryRoot: root}).SecureRow(id); e == nil || got != nil {
		t.Fatal("bounded acquisition weakened")
	}
	if e := os.Remove(p); e != nil {
		t.Fatal(e)
	}
	if e := os.Mkdir(p, 0700); e != nil {
		t.Fatal(e)
	}
	if got, e := (Reader{RegistryRoot: root}).SecureRow(id); e == nil || got != nil {
		t.Fatal("nonregular accepted")
	}
	if e := os.Remove(p); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(root, "target"), []byte(`{"engagement_id":"`+id+`"}`), 0600); e != nil {
		t.Fatal(e)
	}
	requireResultreadSymlink(t, "target", p)
	if got, e := (Reader{RegistryRoot: root}).SecureRow(id); e != nil || got == nil {
		t.Fatal("contained symlink legacy behavior changed", e)
	}
}
