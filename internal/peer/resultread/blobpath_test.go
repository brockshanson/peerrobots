package resultread

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func movedFixture(t *testing.T) Reader {
	t.Helper()
	_, root := fixture(t)
	moved := filepath.Join(t.TempDir(), "moved")
	if err := os.Rename(root, moved); err != nil {
		t.Fatal(err)
	}
	return Reader{RegistryRoot: filepath.Join(moved, "registry"), EnvelopeRoot: filepath.Join(moved, "envelopes"), BlobRoot: filepath.Join(moved, "blobs")}
}

func TestMovedStateDirPageAndBoundedReadsSucceed(t *testing.T) {
	r := movedFixture(t)
	p, err := r.ReadPage(PageQuery{Selection: Selection{ID: "eng_one"}})
	if err != nil {
		t.Fatalf("ReadPage after move: %v", err)
	}
	if !filepath.IsAbs(p.Envelope.Response.BlobPath) || strings.HasPrefix(p.Envelope.Response.BlobPath, filepath.Dir(r.BlobRoot)+string(filepath.Separator)) {
		t.Fatalf("precondition: recorded blob_path should still name the old tree, got %q", p.Envelope.Response.BlobPath)
	}
	if !p.DigestVerified || p.Text != "exact answer\n" {
		t.Fatalf("page = %+v", p)
	}
	ref := p.Envelope.Response
	body, err := blob.ReadResponse(r.BlobRoot, ref.SHA256, ref.BlobPath)
	if err != nil || string(body) != "exact answer\n" {
		t.Fatalf("ReadResponse after move = %q, %v", body, err)
	}
	s, err := r.ReadBodyLimited(context.Background(), Selection{ID: "eng_one", Turn: 1}, ref.SHA256, 1<<20)
	if err != nil || string(s.Body) != "exact answer\n" {
		t.Fatalf("ReadBodyLimited after move: %+v %v", s, err)
	}
}

func TestMissingBlobIsNamed(t *testing.T) {
	r := movedFixture(t)
	if err := os.RemoveAll(r.BlobRoot); err != nil {
		t.Fatal(err)
	}
	_, err := r.ReadPage(PageQuery{Selection: Selection{ID: "eng_one"}})
	var bm *BlobMissingError
	if !errors.As(err, &bm) || !strings.Contains(err.Error(), "blob not found under state root") {
		t.Fatalf("want BlobMissingError, got %v", err)
	}
	if errors.Unwrap(err) != nil {
		t.Fatal("BlobMissingError must not Unwrap: the CLI scrubs private causes it can reach")
	}
}

func TestResponseBlobFallbackContracts(t *testing.T) {
	const answer = "exact answer\n"
	for _, tc := range []struct {
		name, canonical, location string
		full, bounded, page       string
	}{
		{name: "canonical_preferred", canonical: "good", location: "blob"},
		{name: "recorded_under_blob_root", location: "blob"},
		{name: "recorded_under_state_root", location: "state", bounded: "missing", page: "missing"},
		{name: "recorded_outside_state_root", location: "outside", full: "canonical missing", bounded: "missing", page: "missing"},
		{name: "recorded_symlink_outside_state_root", location: "symlink", full: "canonical missing", bounded: "missing", page: "missing"},
		{name: "canonical_is_directory", canonical: "directory", location: "blob", bounded: "bounded_blob_length", page: "response must be a regular file"},
		{name: "canonical_digest_mismatch", canonical: "corrupt", location: "blob", full: "digest mismatch", bounded: "bounded_blob_digest", page: "response digest mismatch"},
		{name: "canonical_is_dangling_symlink", canonical: "dangling", location: "blob", bounded: "missing", page: "missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, root := fixture(t)
			env, _, _, err := LoadTurn(r.EnvelopeRoot, "eng_one", 1)
			if err != nil {
				t.Fatal(err)
			}
			canonical := env.Response.BlobPath
			dir := r.BlobRoot
			switch tc.location {
			case "state":
				dir = root
			case "outside", "symlink":
				dir = t.TempDir()
			}
			legacy := filepath.Join(dir, "recorded.raw")
			legacyBody := answer
			if tc.canonical == "good" {
				legacyBody = strings.Repeat("x", len(answer))
			}
			if err := os.WriteFile(legacy, []byte(legacyBody), 0600); err != nil {
				t.Fatal(err)
			}
			if tc.location == "symlink" {
				link := filepath.Join(r.BlobRoot, "link.raw")
				fixtureBlobSymlink(t, legacy, link)
				legacy = link
			}
			if tc.canonical != "good" {
				if err := os.Remove(canonical); err != nil {
					t.Fatal(err)
				}
			}
			switch tc.canonical {
			case "directory":
				if err := os.Mkdir(canonical, 0700); err != nil {
					t.Fatal(err)
				}
			case "corrupt":
				if err := os.WriteFile(canonical, []byte(strings.Repeat("x", len(answer))), 0600); err != nil {
					t.Fatal(err)
				}
			case "dangling":
				fixtureBlobSymlink(t, "absent.raw", canonical)
			}
			env.Response.BlobPath = legacy
			writeJSON(t, filepath.Join(r.EnvelopeRoot, "eng_one", "1.json"), env)
			assertResponseBlobReads(t, r, env.Response, PageQuery{Selection: Selection{ID: "eng_one", Turn: 1}}, len(answer), answer, tc.full, tc.bounded, tc.page)
		})
	}
}

func fixtureBlobSymlink(t *testing.T, target, link string) {
	t.Helper()
	requireResultreadSymlink(t, target, link)
}

func TestBoundedBlobCancellationPrecedesValidationAndOpen(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := Reader{OpenBlob: func(root, path string) (BlobFile, error) {
		t.Fatal("cancelled bounded read reached the opener")
		return nil, nil
	}}
	body, err := r.ReadVerifiedBlobLimited(ctx, "recorded.raw", "bad-digest", 1, 0)
	if body != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled bounded read = %q, %v, want context.Canceled", body, err)
	}
}

func TestResponseBlobErrorOrder(t *testing.T) {
	const answer = "exact answer\n"
	for _, tc := range []struct {
		name, contents, digest, expected string
		recordedBytes, offset            int64
		max                              int
		full, bounded, page              string
		opens                            int
	}{
		{name: "limits_and_stored_digest_before_open", digest: "bad-digest", expected: "stale", max: 0, full: `blob: invalid response digest "bad-digest"`, bounded: "bounded_blob_limit", page: "invalid response digest"},
		{name: "bounded_stored_digest_before_open", digest: "bad-digest", max: len(answer), full: `blob: invalid response digest "bad-digest"`, bounded: "bounded_blob_digest", page: "invalid response digest"},
		{name: "stale_digest_before_page_open", expected: "stale", max: 0, bounded: "bounded_blob_limit", page: "stale continuation: response digest changed"},
		{name: "uppercase_digest_reaches_both_rooted_opens", digest: "uppercase", max: len(answer), full: "uppercase rejected", bounded: "bounded_blob_digest", page: "response digest mismatch", opens: 2},
		{name: "page_encoding_before_digest_bounded_length_first", contents: "\xff", offset: 100, max: len(answer), full: "digest mismatch", bounded: "bounded_blob_length", page: "response is not valid UTF-8", opens: 2},
		{name: "page_digest_before_length_and_offset", contents: "short", offset: 100, max: len(answer), full: "digest mismatch", bounded: "bounded_blob_length", page: "response digest mismatch", opens: 2},
		{name: "page_length_before_offset", recordedBytes: int64(len(answer) + 1), offset: 100, max: len(answer) + 1, bounded: "bounded_blob_length", page: "recorded response byte length mismatch", opens: 2},
		{name: "verified_binary_is_returned_only_by_full_read", contents: "\xff", digest: "recompute", max: 1, bounded: "bounded_blob_digest", page: "response is not valid UTF-8", opens: 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := fixture(t)
			env, _, _, err := LoadTurn(r.EnvelopeRoot, "eng_one", 1)
			if err != nil {
				t.Fatal(err)
			}
			ref := env.Response
			wantBody := answer
			switch tc.digest {
			case "uppercase":
				ref.SHA256 = strings.ToUpper(ref.SHA256)
				if ref.SHA256 == strings.ToLower(ref.SHA256) {
					t.Fatal("uppercase control requires letters in the digest")
				}
			case "recompute":
				stored, err := blob.Write(r.BlobRoot, []byte(tc.contents))
				if err != nil {
					t.Fatal(err)
				}
				ref.SHA256, ref.BlobPath, ref.Bytes = stored.SHA256, stored.Path, stored.Bytes
				wantBody = tc.contents
			case "":
			default:
				ref.SHA256 = tc.digest
			}
			if tc.contents != "" && tc.digest != "recompute" {
				if err := os.WriteFile(ref.BlobPath, []byte(tc.contents), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if tc.recordedBytes != 0 {
				ref.Bytes = tc.recordedBytes
			}
			writeJSON(t, filepath.Join(r.EnvelopeRoot, "eng_one", "1.json"), env)
			opens := 0
			r.OpenBlob = func(root, path string) (BlobFile, error) {
				opens++
				return openResponseBlob(root, path)
			}
			q := PageQuery{Selection: Selection{ID: "eng_one", Turn: 1}, Offset: tc.offset, ExpectedSHA256: tc.expected}
			if q.Offset != 0 {
				q.ExpectedSHA256 = ref.SHA256
			}
			assertResponseBlobReads(t, r, ref, q, tc.max, wantBody, tc.full, tc.bounded, tc.page)
			if opens != tc.opens {
				t.Fatalf("rooted opens = %d, want %d", opens, tc.opens)
			}
		})
	}
}

func TestRootedBlobOpenUsesSelectedPathOnce(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		removeCanonical, emptyRoot bool
		cause                      error
	}{
		{name: "canonical_open_error", cause: os.ErrPermission},
		{name: "recorded_missing_error", removeCanonical: true, cause: os.ErrNotExist},
		{name: "empty_root_keeps_recorded_path", emptyRoot: true, cause: os.ErrPermission},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := fixture(t)
			env, _, _, err := LoadTurn(r.EnvelopeRoot, "eng_one", 1)
			if err != nil {
				t.Fatal(err)
			}
			ref := env.Response
			canonical := ref.BlobPath
			ref.BlobPath = filepath.Join(r.BlobRoot, "recorded.raw")
			if err := os.WriteFile(ref.BlobPath, []byte("exact answer\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if tc.removeCanonical {
				if err := os.Remove(canonical); err != nil {
					t.Fatal(err)
				}
			}
			if tc.emptyRoot {
				r.BlobRoot = ""
			}
			selected := canonical
			if tc.removeCanonical || tc.emptyRoot {
				selected = ref.BlobPath
			}
			writeJSON(t, filepath.Join(r.EnvelopeRoot, "eng_one", "1.json"), env)
			cause := &os.PathError{Op: "open", Path: "private-fixture", Err: tc.cause}
			opens := 0
			r.OpenBlob = func(root, path string) (BlobFile, error) {
				opens++
				if root != r.BlobRoot || path != selected {
					t.Errorf("opener received (%q, %q), want (%q, %q)", root, path, r.BlobRoot, selected)
				}
				return nil, cause
			}
			assertOpenFailure := func(err error) {
				t.Helper()
				if tc.cause == os.ErrNotExist {
					got := assertMissingResponseBlob(t, err, ref.SHA256)
					if got.Cause != cause {
						t.Fatalf("debug cause = %v, want original %v", got.Cause, cause)
					}
				} else if err != cause {
					t.Fatalf("open error = %v, want original %v", err, cause)
				}
			}
			body, err := r.ReadVerifiedBlobLimited(context.Background(), ref.BlobPath, ref.SHA256, ref.Bytes, int(ref.Bytes))
			assertOpenFailure(err)
			if body != nil || opens != 1 {
				t.Fatalf("bounded body = %q, opens = %d", body, opens)
			}
			page, err := r.ReadPage(PageQuery{Selection: Selection{ID: "eng_one", Turn: 1}})
			assertOpenFailure(err)
			if page != nil || opens != 2 {
				t.Fatalf("page = %+v, cumulative opens = %d", page, opens)
			}
		})
	}
}

func assertResponseBlobReads(t *testing.T, r Reader, ref *envelope.Response, q PageQuery, max int, wantBody, wantFull, wantBounded, wantPage string) {
	t.Helper()
	check := func(mode string, body []byte, err error, want string) {
		t.Helper()
		if want == "" {
			if err != nil || string(body) != wantBody {
				t.Errorf("%s read = %q, %v, want %q", mode, body, err, wantBody)
			}
			return
		}
		if body != nil {
			t.Errorf("%s failed read returned bytes: %q", mode, body)
		}
		switch want {
		case "missing":
			assertMissingResponseBlob(t, err, ref.SHA256)
		case "canonical missing":
			if !errors.Is(err, os.ErrNotExist) || !strings.HasPrefix(err.Error(), "blob: read response at canonical path:") {
				t.Errorf("%s error = %v, want canonical not-exist error", mode, err)
			}
		case "digest mismatch":
			if err != blob.ErrDigestMismatch {
				t.Errorf("%s error = %v, want ErrDigestMismatch", mode, err)
			}
		case "uppercase rejected":
			if err == nil || err.Error() != "blob: invalid response digest "+strconv.Quote(ref.SHA256) {
				t.Errorf("%s error = %v, want invalid digest", mode, err)
			}
		default:
			if err == nil || err.Error() != want {
				t.Errorf("%s error = %v, want %q", mode, err, want)
			}
		}
	}
	full, err := blob.ReadResponse(r.BlobRoot, ref.SHA256, ref.BlobPath)
	check("full", full, err, wantFull)
	bounded, err := r.ReadVerifiedBlobLimited(context.Background(), ref.BlobPath, ref.SHA256, ref.Bytes, max)
	check("bounded", bounded, err, wantBounded)
	page, err := r.ReadPage(q)
	var paged []byte
	if page != nil {
		paged = []byte(page.Text)
	}
	check("page", paged, err, wantPage)
}

func assertMissingResponseBlob(t *testing.T, err error, digest string) *BlobMissingError {
	t.Helper()
	var missing *BlobMissingError
	want := "blob not found under state root (response sha256 " + digest + "; was the state dir moved without its blobs?)"
	if !errors.As(err, &missing) || missing.Digest != digest || err.Error() != want || errors.Unwrap(err) != nil || missing.Cause == nil {
		t.Fatalf("missing blob error = %v, want %q with a hidden cause", err, want)
	}
	return missing
}
