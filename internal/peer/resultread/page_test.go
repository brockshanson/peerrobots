package resultread

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func assertReadOnly(t *testing.T, r Reader, root string, q PageQuery) (*Page, error) {
	t.Helper()
	before := inventory(t, root)
	p, err := r.ReadPage(q)
	if !reflect.DeepEqual(before, inventory(t, root)) {
		t.Fatal("read changed store")
	}
	return p, err
}
func TestPageReconstructsVerifiedUTF8(t *testing.T) {
	r, root := fixture(t)
	body := strings.Repeat("é☃界abc\n", 9000)
	ref, err := blob.Write(r.BlobRoot, []byte(body))
	if err != nil {
		t.Fatal(err)
	}
	env, _, _, _ := LoadTurn(r.EnvelopeRoot, "eng_one", 1)
	env.Response = &envelope.Response{SHA256: ref.SHA256, BlobPath: ref.Path, Store: blob.StoreName, Bytes: ref.Bytes}
	writeJSON(t, filepath.Join(r.EnvelopeRoot, "eng_one", "1.json"), env)
	q := PageQuery{Selection: Selection{Latest: true}, MaxBytes: 997}
	var out strings.Builder
	for {
		page, err := assertReadOnly(t, r, root, q)
		if err != nil {
			t.Fatal(err)
		}
		if !page.DigestVerified || len(page.Text) > q.MaxBytes {
			t.Fatalf("unbounded/unverified page: %+v", page)
		}
		out.WriteString(page.Text)
		if page.NextOffset == nil {
			break
		}
		q = PageQuery{Selection: Selection{ID: page.EngagementID, Turn: page.Turn}, Offset: *page.NextOffset, MaxBytes: 997, ExpectedSHA256: page.Envelope.Response.SHA256}
	}
	if out.String() != body {
		t.Fatal("paged body differs from original")
	}
}
func TestPageRejectsTraversalAndStaleContinuation(t *testing.T) {
	r, root := fixture(t)
	good := PageQuery{Selection: Selection{ID: "eng_one"}, MaxBytes: 5}
	p, err := assertReadOnly(t, r, root, good)
	if err != nil || p.Text != "exact" {
		t.Fatalf("positive control failed: %+v %v", p, err)
	}
	for _, id := range []string{"../eng_one", "eng_../one", "eng_%2e%2e", "eng_one/other", "--ack", "eng_one\\other"} {
		q := good
		q.ID = id
		if _, err := assertReadOnly(t, r, root, q); err == nil {
			t.Fatalf("path accepted: %s", id)
		}
	}
	for _, q := range []PageQuery{
		{Selection: Selection{ID: "eng_one"}, Offset: 5},
		{Selection: Selection{ID: "eng_one", Turn: 1}, Offset: 5, ExpectedSHA256: strings.Repeat("0", 64)},
		{Selection: Selection{Latest: true}, Offset: 5, ExpectedSHA256: p.Envelope.Response.SHA256},
		{Selection: Selection{ID: "eng_one"}, Offset: -1},
		{Selection: Selection{ID: "eng_one"}, MaxBytes: MaxPageBytes + 1},
		{Selection: Selection{ID: "eng_one"}, Offset: 500, ExpectedSHA256: p.Envelope.Response.SHA256},
	} {
		if _, err := assertReadOnly(t, r, root, q); err == nil {
			t.Fatalf("invalid query accepted: %+v", q)
		}
	}
}
func TestPageRejectsSymlinkEscapesAndForgedIdentities(t *testing.T) {
	for _, kind := range []string{"registry", "envelope", "blob", "row_identity", "envelope_identity", "winner"} {
		t.Run(kind, func(t *testing.T) {
			r, root := fixture(t)
			q := PageQuery{Selection: Selection{ID: "eng_one"}}
			p, err := assertReadOnly(t, r, root, q)
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(r.RegistryRoot, "eng_one.json")
			switch kind {
			case "registry", "envelope", "blob":
				if kind == "envelope" {
					path = filepath.Join(r.EnvelopeRoot, "eng_one", "1.json")
				}
				if kind == "blob" {
					path = p.Envelope.Response.BlobPath
				}
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				outside := filepath.Join(t.TempDir(), "outside")
				if err = os.WriteFile(outside, data, 0600); err != nil {
					t.Fatal(err)
				}
				if err = os.Remove(path); err != nil {
					t.Fatal(err)
				}
				requireResultreadSymlink(t, outside, path)
			case "row_identity":
				p.Row.EngagementID = "eng_other"
				writeJSON(t, path, p.Row)
			case "envelope_identity":
				p.Envelope.Turn = 2
				writeJSON(t, filepath.Join(r.EnvelopeRoot, "eng_one", "1.json"), p.Envelope)
			case "winner":
				p.Row.FenceBasis = "no_invocation"
				winner := "eng_other"
				p.Row.WinnerEngagementID = &winner
				writeJSON(t, path, p.Row)
			}
			if page, err := assertReadOnly(t, r, root, q); err == nil || page != nil {
				t.Fatalf("escape/forgery returned bytes: %+v %v", page, err)
			}
		})
	}
}
func TestPageRejectsMismatchAndMalformedUTF8(t *testing.T) {
	for _, body := range []string{"wrong answer\n", string([]byte{0xff, 0xfe})} {
		t.Run(body, func(t *testing.T) {
			r, root := fixture(t)
			q := PageQuery{Selection: Selection{ID: "eng_one"}}
			p, err := assertReadOnly(t, r, root, q)
			if err != nil {
				t.Fatal(err)
			}
			if body == "wrong answer\n" {
				if err = os.WriteFile(p.Envelope.Response.BlobPath, []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			} else {
				ref, err := blob.Write(r.BlobRoot, []byte(body))
				if err != nil {
					t.Fatal(err)
				}
				p.Envelope.Response = &envelope.Response{SHA256: ref.SHA256, BlobPath: ref.Path, Bytes: ref.Bytes}
				writeJSON(t, filepath.Join(r.EnvelopeRoot, "eng_one", "1.json"), p.Envelope)
			}
			if page, err := assertReadOnly(t, r, root, q); err == nil || page != nil {
				t.Fatalf("unverified bytes returned: %+v %v", page, err)
			}
		})
	}
}
