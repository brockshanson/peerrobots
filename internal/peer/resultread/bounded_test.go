package resultread

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestBoundedBlobExactDigestLengthAndAcquisition(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "body")
	body := []byte("a🙂z")
	os.WriteFile(p, body, 0600)
	digest := fmt.Sprintf("%x", sha256.Sum256(body))
	r := Reader{BlobRoot: root}
	got, e := r.ReadVerifiedBlobLimited(context.Background(), p, digest, int64(len(body)), len(body))
	if e != nil || string(got) != string(body) {
		t.Fatal("positive", e)
	}
	for _, tc := range []struct {
		name, path, digest string
		size               int64
		max                int
	}{{"limit", p, digest, int64(len(body)), len(body) - 1}, {"digest", p, fmt.Sprintf("%064d", 0), int64(len(body)), len(body)}, {"length", p, digest, int64(len(body) - 1), len(body)}, {"escape", filepath.Join(t.TempDir(), "other"), digest, int64(len(body)), len(body)}} {
		t.Run(tc.name, func(t *testing.T) {
			if _, e = r.ReadVerifiedBlobLimited(context.Background(), tc.path, tc.digest, tc.size, tc.max); e == nil {
				t.Fatal("invalid candidate accepted")
			}
		})
	}
	link := filepath.Join(root, "link")
	outside := filepath.Join(t.TempDir(), "body")
	os.WriteFile(outside, body, 0600)
	requireResultreadSymlink(t, outside, link)
	if _, e = r.ReadVerifiedBlobLimited(context.Background(), link, digest, int64(len(body)), len(body)); e == nil {
		t.Fatal("symlink escaped root")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e = r.ReadVerifiedBlobLimited(ctx, p, digest, int64(len(body)), len(body)); e == nil {
		t.Fatal("cancellation ignored")
	}
}
