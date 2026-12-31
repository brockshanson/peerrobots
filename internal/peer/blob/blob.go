// Package blob implements the content-addressed store the brief and the
// captured response both live in (contracts §1.4, §3). It is the Go side of
// lib/response-capture.sh's capture_archive_raw layout — same root default,
// same `<root>/sha256/<hash>.raw` path shape — so a human inspecting
// .peerrobots/blobs never has to know which language wrote a given blob.
package blob

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/hashutil"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

// DefaultRoot matches lib/response-capture.sh's capture_archive_raw default.
const DefaultRoot = ".peerrobots/blobs"

// StoreName is the stable name of the blob-store root persisted in
// envelope.response.store (schemas/envelope.v1.json), so a reader resolves
// a blob without ambient run context.
const StoreName = "peerrobots-blobs"

// Ref is a content-addressed pointer: everything a reader needs to retrieve
// the exact bytes without ambient context.
type Ref struct {
	SHA256 string
	Path   string
	Bytes  int64
}

// ErrDigestMismatch means the store yielded bytes other than the bytes the
// envelope attests to. Callers must never return those bytes to a user.
var ErrDigestMismatch = errors.New("blob: response digest mismatch")

// ReadResponse retrieves an envelope response from the active blob root.
//
// BlobPath is historical location metadata, not authority to read an arbitrary
// file. Restoring a state package at a new absolute location leaves that field
// pointing at the old package, so the content-addressed path is always tried
// first. A legacy fallback is permitted only for a path physically contained
// by the active state root (the parent of the blob root); this keeps old
// in-root layouts readable without turning an envelope into a capability to
// read elsewhere on the host.
func ReadResponse(root, digest, recordedPath string) ([]byte, error) {
	if root == "" {
		root = stateroot.Path("blobs")
	}
	if !hashutil.ValidSHA256Hex(digest) {
		return nil, fmt.Errorf("blob: invalid response digest %q", digest)
	}

	stateRoot := filepath.Dir(root)
	canonical := filepath.Join(root, "sha256", digest+".raw")
	body, err := readWithinRoot(stateRoot, canonical)
	if err == nil {
		return verifyResponse(body, digest)
	}
	canonicalErr := err

	if recordedPath == "" {
		return nil, fmt.Errorf("blob: read response at canonical path: %w", canonicalErr)
	}
	body, err = readWithinRoot(stateRoot, recordedPath)
	if err != nil {
		return nil, fmt.Errorf("blob: read response at canonical path: %w", canonicalErr)
	}
	return verifyResponse(body, digest)
}

func verifyResponse(body []byte, digest string) ([]byte, error) {
	if hashutil.SHA256Hex(body) != digest {
		return nil, ErrDigestMismatch
	}
	return body, nil
}

func readWithinRoot(root, candidate string) ([]byte, error) {
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return nil, fmt.Errorf("resolve active state root: %w", err)
	}
	resolvedRoot, err = filepath.Abs(resolvedRoot)
	if err != nil {
		return nil, fmt.Errorf("make active blob root absolute: %w", err)
	}
	resolvedCandidate, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return nil, err
	}
	resolvedCandidate, err = filepath.Abs(resolvedCandidate)
	if err != nil {
		return nil, fmt.Errorf("make response path absolute: %w", err)
	}
	rel, err := filepath.Rel(resolvedRoot, resolvedCandidate)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return nil, fmt.Errorf("response path is outside active blob root")
	}
	return fsutil.ReadLimited(resolvedCandidate, fsutil.MaxSaved)
}

// Write content-addresses data under root/sha256/<hash>.raw. Idempotent by
// construction (contracts §1.4): identical bytes hash identically, so a
// repeat write of the same brief or response is a no-op, never a duplicate.
func Write(root string, data []byte) (Ref, error) {
	if root == "" {
		root = stateroot.Path("blobs")
	}
	dir := filepath.Join(root, "sha256")
	if err := stateroot.MkdirAll(dir, 0o700); err != nil {
		return Ref{}, fmt.Errorf("blob: mkdir %s: %w", dir, err)
	}
	hash := hashutil.SHA256Hex(data)
	path := filepath.Join(dir, hash+".raw")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		// Same-process fan-out may capture identical answers simultaneously.
		// A pid-derived temporary name aliases those independent writes.
		f, err := os.CreateTemp(dir, hash+".raw.tmp.*")
		if err != nil {
			return Ref{}, fmt.Errorf("blob: create temporary: %w", err)
		}
		tmp := f.Name()
		defer os.Remove(tmp)
		n, writeErr := f.Write(data)
		closeErr := f.Close()
		if writeErr != nil || closeErr != nil || n != len(data) {
			return Ref{}, fmt.Errorf("blob: write temporary failed")
		}
		if err := fsutil.RenameReplace(tmp, path); err != nil {
			_ = os.Remove(tmp)
			return Ref{}, fmt.Errorf("blob: rename %s -> %s: %w", tmp, path, err)
		}
	} else if err != nil {
		return Ref{}, fmt.Errorf("blob: stat %s: %w", path, err)
	}
	return Ref{SHA256: hash, Path: path, Bytes: int64(len(data))}, nil
}
