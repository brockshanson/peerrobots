package resultread

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"io"
	"path/filepath"
	"strconv"
	"unicode/utf8"
)

const MaxBoundedBodyBytes = 2 << 20

// ReadVerifiedBlobLimited shares rooted acquisition with paging; no prefix becomes a candidate.
func (r Reader) ReadVerifiedBlobLimited(ctx context.Context, path, digest string, size int64, max int) ([]byte, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if max < 0 || max > MaxBoundedBodyBytes || size < 0 || size > int64(max) {
		return nil, errors.New("bounded_blob_limit")
	}
	d, e := hex.DecodeString(digest)
	if e != nil || len(d) != sha256.Size {
		return nil, errors.New("bounded_blob_digest")
	}
	f, e := r.openBlob(digest, path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Size() != size || st.Size() > int64(max) {
		return nil, errors.New("bounded_blob_length")
	}
	b := make([]byte, 0, int(size))
	buf := make([]byte, 32<<10)
	limited := io.LimitReader(f, int64(max)+1)
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		n, e := limited.Read(buf)
		if n > 0 {
			if len(b)+n > max {
				return nil, errors.New("bounded_blob_limit")
			}
			b = append(b, buf[:n]...)
		}
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, e
		}
		if n == 0 {
			return nil, io.ErrNoProgress
		}
	}
	if int64(len(b)) != size {
		return nil, errors.New("bounded_blob_length")
	}
	h := sha256.Sum256(b)
	if hex.EncodeToString(h[:]) != digest || !utf8.Valid(b) {
		return nil, errors.New("bounded_blob_digest")
	}
	return b, nil
}

// ReadEnvelopeAt bounds exact initial-turn metadata without enumerating a history directory.
func (r Reader) ReadEnvelopeAt(ctx context.Context, id string, turn int) (*envelope.Envelope, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if !ValidID(id) || turn < 0 {
		return nil, errors.New("bounded_selection_invalid")
	}
	var env envelope.Envelope
	if e := readRecord(r.EnvelopeRoot, filepath.Join(id, strconv.Itoa(turn)+".json"), &env); e != nil {
		return nil, e
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if env.EngagementID != id || env.Turn != turn {
		return nil, errors.New("bounded_selection_changed")
	}
	return &env, nil
}
func (r Reader) ReadBodyLimited(ctx context.Context, q Selection, expectedDigest string, max int) (*Snapshot, error) {
	if q.Latest || q.ID == "" || q.Turn < 0 || expectedDigest == "" {
		return nil, errors.New("bounded_selection_invalid")
	}
	row, e := r.secureRow(q.ID)
	if e != nil {
		return nil, e
	}
	env, e := r.ReadEnvelopeAt(ctx, q.ID, q.Turn)
	if e != nil {
		return nil, e
	}
	s := &Snapshot{RequestedID: q.ID, EngagementID: q.ID, Row: row, Envelope: env, Turn: q.Turn}
	if s == nil || s.Envelope == nil || s.Envelope.Response == nil || s.Envelope.Response.SHA256 != expectedDigest {
		return nil, errors.New("bounded_selection_changed")
	}
	ref := s.Envelope.Response
	s.Body, e = r.ReadVerifiedBlobLimited(ctx, ref.BlobPath, ref.SHA256, ref.Bytes, max)
	if e != nil {
		return nil, e
	}
	s.DigestVerified = true
	return s, nil
}
