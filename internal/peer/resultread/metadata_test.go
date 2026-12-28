package resultread

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type blobCounts struct{ Open, Stat, Read int }
type countedBlob struct {
	BlobFile
	counts *blobCounts
}

func (f *countedBlob) Stat() (os.FileInfo, error) { f.counts.Stat++; return f.BlobFile.Stat() }
func (f *countedBlob) Read(p []byte) (int, error) { f.counts.Read++; return f.BlobFile.Read(p) }

func TestMetadataSelectorNeverTouchesBlob(t *testing.T) {
	r, root := fixture(t)
	counts := &blobCounts{}
	r.OpenBlob = func(root, path string) (BlobFile, error) {
		counts.Open++
		f, err := openResponseBlob(root, path)
		if err != nil {
			return nil, err
		}
		return &countedBlob{BlobFile: f, counts: counts}, nil
	}
	positive, err := r.ReadPage(PageQuery{Selection: Selection{ID: "eng_one"}, MaxBytes: 5})
	if err != nil || positive.Text != "exact" || !positive.DigestVerified || counts.Open == 0 || counts.Stat == 0 || counts.Read == 0 {
		t.Fatalf("body positive control did not open/stat/read/hash: %+v %v", counts, err)
	}
	b, err := os.ReadFile(filepath.Join(r.EnvelopeRoot, "eng_one", "1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var env envelope.Envelope
	if err = json.Unmarshal(b, &env); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/unavailable/response", "invalid\x00path", filepath.Join(root, "missing-blob")} {
		env.Response.BlobPath = path
		writeJSON(t, filepath.Join(r.EnvelopeRoot, "eng_one", "1.json"), env)
		*counts = blobCounts{}
		before := inventory(t, root)
		meta, err := r.ReadMetadata(Selection{ID: "eng_one"})
		if err != nil || meta.Envelope == nil || meta.Body != nil || meta.DigestVerified || *counts != (blobCounts{}) {
			t.Fatalf("metadata touched blob for %q: %+v %v", path, counts, err)
		}
		if !reflect.DeepEqual(before, inventory(t, root)) {
			t.Fatal("metadata changed stores")
		}
	}
	t.Log("positive body: rooted open/stat/read and full-file digest observed; metadata poisoned paths: open0/stat0/read0, no hash input")
}

func TestMetadataSelectorRecordedWinnerAndFailedTurn(t *testing.T) {
	r, _ := fixture(t)
	parent := "eng_parent"
	winner := "eng_one"
	row, err := registry.Load(r.RegistryRoot, winner)
	if err != nil {
		t.Fatal(err)
	}
	row.ParentEngagementID = &parent
	writeJSON(t, filepath.Join(r.RegistryRoot, winner+".json"), row)
	p := registry.Row{EngagementID: parent, FenceBasis: fence.BasisNoInvocation, WinnerEngagementID: &winner, VoiceEngagementIDs: []string{winner}}
	writeJSON(t, filepath.Join(r.RegistryRoot, parent+".json"), p)
	meta, err := r.ReadMetadata(Selection{ID: parent})
	if err != nil || meta.RequestedID != parent || meta.EngagementID != winner || !meta.FollowedWinner {
		t.Fatal("recorded parent selection lost", err)
	}
	foreign := "eng_foreign"
	foreignRow := *row
	foreignRow.EngagementID = foreign
	writeJSON(t, filepath.Join(r.RegistryRoot, foreign+".json"), foreignRow)
	env := *meta.Envelope
	env.EngagementID = foreign
	writeJSON(t, filepath.Join(r.EnvelopeRoot, foreign, "1.json"), env)
	p.WinnerEngagementID = &foreign
	writeJSON(t, filepath.Join(r.RegistryRoot, parent+".json"), p)
	if _, err = r.ReadMetadata(Selection{ID: parent}); err == nil {
		t.Fatal("foreign recorded winner bypassed parent membership")
	}
	p.WinnerEngagementID = &winner
	writeJSON(t, filepath.Join(r.RegistryRoot, parent+".json"), p)
	wrong := "eng_other_parent"
	row.ParentEngagementID = &wrong
	writeJSON(t, filepath.Join(r.RegistryRoot, winner+".json"), row)
	if _, err = r.ReadMetadata(Selection{ID: parent}); err == nil {
		t.Fatal("winner backlink mismatch accepted")
	}
	row.ParentEngagementID = &parent
	writeJSON(t, filepath.Join(r.RegistryRoot, winner+".json"), row)
	env = *meta.Envelope
	env.Turn = 2
	env.Response = nil
	env.Status = envelope.StatusError
	env.Error = &envelope.Error{Code: "provider_failed", Message: "secret provider prose"}
	writeJSON(t, filepath.Join(r.EnvelopeRoot, winner, "2.json"), env)
	failed, err := r.ReadMetadata(Selection{ID: parent})
	if err != nil || failed.Turn != 2 || failed.Envelope.Response != nil || !reflect.DeepEqual(failed.OtherResponseTurns, []int{1}) {
		t.Fatal("latest failure silently substituted older body", err)
	}
	env.EngagementID = foreign
	writeJSON(t, filepath.Join(r.EnvelopeRoot, winner, "2.json"), env)
	if _, err = r.ReadMetadata(Selection{ID: winner, Turn: 2}); err == nil {
		t.Fatal("foreign envelope accepted")
	}
}
