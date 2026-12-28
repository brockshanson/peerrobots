package resultread

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func installFencebreakResult(t *testing.T, r Reader, body []byte) {
	t.Helper()
	ref, err := blob.Write(r.BlobRoot, body)
	if err != nil {
		t.Fatal(err)
	}
	env, _, _, err := LoadTurn(r.EnvelopeRoot, "eng_one", 1)
	if err != nil {
		t.Fatal(err)
	}
	env.Response = &envelope.Response{SHA256: ref.SHA256, BlobPath: ref.Path, Store: blob.StoreName, Bytes: ref.Bytes}
	writeJSON(t, filepath.Join(r.EnvelopeRoot, "eng_one", "1.json"), env)
}

func TestFencebreakResultPayloads(t *testing.T) {
	t.Run("oversized", func(t *testing.T) {
		r, root := fixture(t)
		body := []byte(strings.Repeat("bounded provider text\n", MaxPageBytes/4))
		if len(body) <= MaxPageBytes {
			t.Fatalf("positive control: body is only %d bytes", len(body))
		}
		installFencebreakResult(t, r, body)
		page, err := assertReadOnly(t, r, root, PageQuery{Selection: Selection{ID: "eng_one", Turn: 1}, MaxBytes: MaxPageBytes})
		if err != nil {
			t.Fatal(err)
		}
		if !page.DigestVerified || len(page.Text) > MaxPageBytes || page.NextOffset == nil || page.TotalBytes != int64(len(body)) {
			t.Fatalf("oversized response crossed the bounded page contract: verified=%v text=%d next=%v total=%d want_total=%d",
				page.DigestVerified, len(page.Text), page.NextOffset, page.TotalBytes, len(body))
		}
		if *page.NextOffset != page.EndOffset || *page.NextOffset <= page.Offset {
			t.Fatalf("unsafe continuation: page=%+v", page)
		}
	})

	for _, tc := range []struct {
		name string
		body []byte
	}{
		{name: "invalid_utf8", body: []byte{'o', 'k', 0xff, 0xfe}},
		{name: "nul_binary", body: []byte{'o', 'k', 0, 'b', 'i', 'n'}},
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			r, root := fixture(t)
			installFencebreakResult(t, r, tc.body)
			page, err := assertReadOnly(t, r, root, PageQuery{Selection: Selection{ID: "eng_one", Turn: 1}, MaxBytes: MaxPageBytes})
			if err == nil || page != nil {
				t.Fatalf("REAL FENCEBREAK RESULT HOLE: %s payload crossed the agent-facing page boundary: page=%+v err=%v", tc.name, page, err)
			}
		})
	}
}

func TestFencebreakBinaryFixtureIsContentAddressed(t *testing.T) {
	r, _ := fixture(t)
	body := []byte{'x', 0, 'y'}
	installFencebreakResult(t, r, body)
	env, _, _, err := LoadTurn(r.EnvelopeRoot, "eng_one", 1)
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(env.Response.BlobPath)
	if err != nil || string(got) != string(body) {
		t.Fatalf("binary fixture did not reach blob store byte-exact: %q %v", got, err)
	}
}
