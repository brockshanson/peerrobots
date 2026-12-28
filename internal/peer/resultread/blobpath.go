package resultread

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// BlobMissingError means a recorded response could not be opened from the
// active blob root, under its digest or its recorded path. Its message is
// safe to show without PEER_DEBUG; the cause (which names host paths) is
// kept for debug output only and deliberately not returned by Unwrap, so a
// caller's private-cause scrub does not swallow the remedy.
type BlobMissingError struct {
	Digest string
	Cause  error
}

func (e *BlobMissingError) Error() string {
	return "blob not found under state root (response sha256 " + e.Digest + "; was the state dir moved without its blobs?)"
}

func responseBlobPath(blobRoot, digest, recorded string) string {
	if blobRoot != "" && digest != "" {
		canonical := filepath.Join(blobRoot, "sha256", digest+".raw")
		if _, err := os.Lstat(canonical); err == nil {
			return canonical
		}
	}
	return recorded
}

func (r Reader) openBlob(digest, recorded string) (BlobFile, error) {
	open := r.OpenBlob
	if open == nil {
		open = openResponseBlob
	}
	f, err := open(r.BlobRoot, responseBlobPath(r.BlobRoot, digest, recorded))
	if err == nil {
		return f, nil
	}
	if errors.Is(err, fs.ErrNotExist) || isEscape(err) {
		return nil, &BlobMissingError{Digest: digest, Cause: err}
	}
	return nil, err
}

func isEscape(err error) bool {
	for e := err; e != nil; e = errors.Unwrap(e) {
		if strings.Contains(e.Error(), "path escapes from parent") {
			return true
		}
	}
	return false
}
