package resultread

import (
	"encoding/json"
	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func fixture(t *testing.T) (Reader, string) {
	t.Helper()
	root := t.TempDir()
	r := Reader{RegistryRoot: filepath.Join(root, "registry"), EnvelopeRoot: filepath.Join(root, "envelopes"), BlobRoot: filepath.Join(root, "blobs")}
	writeJSON(t, filepath.Join(r.RegistryRoot, "eng_one.json"), &registry.Row{EngagementID: "eng_one", State: registry.StateIdle, CreatedAt: "2026-10-16T00:00:00Z", Verb: "ask"})
	if _, err := registry.TrustAll(r.RegistryRoot); err != nil {
		t.Fatal(err)
	}
	ref, err := blob.Write(r.BlobRoot, []byte("exact answer\n"))
	if err != nil {
		t.Fatal(err)
	}
	env := &envelope.Envelope{EngagementID: "eng_one", Turn: 1, Status: envelope.StatusSuccess, Model: envelope.UnverifiedModel("fixture"), Usage: envelope.Usage{Availability: envelope.UsageUnreported}, Response: &envelope.Response{SHA256: ref.SHA256, BlobPath: ref.Path, Store: blob.StoreName, Bytes: ref.Bytes}}
	writeJSON(t, filepath.Join(r.EnvelopeRoot, "eng_one", "1.json"), env)
	return r, root
}
func writeJSON(t *testing.T, path string, value interface{}) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
}
func inventory(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			b, e := os.ReadFile(p)
			if e != nil {
				return e
			}
			info, e := d.Info()
			if e != nil {
				return e
			}
			out[p] = string(b) + info.ModTime().String() + info.Mode().String()
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}
func TestReaderSelectionIntegrityAndNoWrites(t *testing.T) {
	r, root := fixture(t)
	before := inventory(t, root)
	for _, q := range []Selection{{ID: "eng_one"}, {Latest: true}, {ID: "eng_one", Turn: 1}} {
		got, err := r.Read(q)
		if err != nil || !got.DigestVerified || string(got.Body) != "exact answer\n" || got.Envelope.Usage.ChargedMicros != nil {
			t.Fatalf("exact read failed: %+v %v", got, err)
		}
	}
	if !reflect.DeepEqual(before, inventory(t, root)) {
		t.Fatal("reading changed store")
	}
	got, _ := r.Read(Selection{ID: "eng_one"})
	if err := os.WriteFile(got.Envelope.Response.BlobPath, []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	bad, err := r.Read(Selection{ID: "eng_one"})
	if err != nil || bad.DigestVerified || len(bad.Body) != 0 {
		t.Fatalf("unverified body returned: %+v %v", bad, err)
	}
	if err = os.Remove(got.Envelope.Response.BlobPath); err != nil {
		t.Fatal(err)
	}
	bad, err = r.Read(Selection{ID: "eng_one"})
	if err != nil || bad.ReadError == nil || len(bad.Body) != 0 {
		t.Fatalf("missing blob success: %+v %v", bad, err)
	}
}
func TestReaderLastFailureDoesNotSubstituteOldSuccess(t *testing.T) {
	r, _ := fixture(t)
	writeJSON(t, filepath.Join(r.EnvelopeRoot, "eng_one", "2.json"), &envelope.Envelope{EngagementID: "eng_one", Turn: 2, Status: envelope.StatusRefused, Error: &envelope.Error{Code: "refused", Message: "fixture"}})
	got, err := r.Read(Selection{ID: "eng_one"})
	if err != nil || got.Turn != 2 || len(got.Body) != 0 || !reflect.DeepEqual(got.OtherResponseTurns, []int{1}) {
		t.Fatalf("failure substituted: %+v %v", got, err)
	}
	got, err = r.Read(Selection{ID: "eng_one", Turn: 1})
	if err != nil || string(got.Body) != "exact answer\n" {
		t.Fatalf("historical recovery lost: %+v %v", got, err)
	}
	if _, err = r.Read(Selection{ID: "eng_unknown"}); err == nil {
		t.Fatal("unknown id succeeded")
	}
	writeJSON(t, filepath.Join(r.RegistryRoot, "eng_empty.json"), &registry.Row{EngagementID: "eng_empty"})
	if _, err = r.Read(Selection{ID: "eng_empty"}); err == nil {
		t.Fatal("no envelope succeeded")
	}
}
func TestReaderFollowsOnlyRecordedWinner(t *testing.T) {
	r, root := fixture(t)
	winner := "eng_one"
	parent := &registry.Row{EngagementID: "eng_parent", FenceBasis: fence.BasisNoInvocation, WinnerEngagementID: &winner, VoiceEngagementIDs: []string{winner}}
	writeJSON(t, filepath.Join(r.RegistryRoot, "eng_parent.json"), parent)
	before := inventory(t, root)
	got, err := r.Read(Selection{ID: "eng_parent"})
	if err != nil || got.RequestedID != "eng_parent" || got.EngagementID != winner || !got.FollowedWinner || string(got.Body) != "exact answer\n" {
		t.Fatalf("winner not followed: %+v %v", got, err)
	}
	if !reflect.DeepEqual(before, inventory(t, root)) {
		t.Fatal("winner read mutated stores")
	}
	parent.WinnerEngagementID = nil
	writeJSON(t, filepath.Join(r.RegistryRoot, "eng_parent.json"), parent)
	if _, err = r.Read(Selection{ID: "eng_parent"}); err == nil {
		t.Fatal("guessed winner")
	}
}
