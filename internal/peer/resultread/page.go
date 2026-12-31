package resultread

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

const DefaultPageBytes = 16384
const MaxPageBytes = 65536
const maxRecordBytes = 1024 * 1024

var exactID = regexp.MustCompile(`^eng_[A-Za-z0-9_-]+$`)

func ValidID(id string) bool { return len(id) <= 160 && exactID.MatchString(id) }

type PageQuery struct {
	Selection
	Offset         int64
	MaxBytes       int
	ExpectedSHA256 string
}
type Page struct {
	*Snapshot
	Text       string
	Offset     int64
	EndOffset  int64
	NextOffset *int64
	MaxBytes   int
	TotalBytes int64
}

// readRecordBytes uses os.Root's traversal-resistant open, so a symlink replacement
// cannot redirect a previously checked path outside its server-configured root.
func readRecordBytes(root, name string) ([]byte, error) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	f, err := fsutil.OpenReplaced(func() (*os.File, error) { return dir.Open(name) })
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("artifact must be a regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxRecordBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxRecordBytes {
		return nil, fmt.Errorf("artifact metadata exceeds limit")
	}
	return b, nil
}
func readRecord(root, name string, dst interface{}) error {
	b, err := readRecordBytes(root, name)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}
func (r Reader) secureRow(id string) (*registry.Row, error) {
	if !ValidID(id) {
		return nil, fmt.Errorf("invalid engagement id")
	}
	b, err := readRecordBytes(r.RegistryRoot, id+".json")
	if err != nil {
		return nil, err
	}
	row, err := registry.DecodeForReading(r.RegistryRoot, id, b)
	if err != nil {
		return nil, err
	}
	if row.EngagementID != id {
		return nil, fmt.Errorf("registry identity mismatch")
	}
	return row, nil
}
func (r Reader) secureLatest() (string, error) {
	dir, err := os.OpenRoot(r.RegistryRoot)
	if err != nil {
		return "", err
	}
	defer dir.Close()
	f, err := dir.Open(".")
	if err != nil {
		return "", err
	}
	defer f.Close()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return "", err
	}
	sort.Strings(names)
	bestID, bestAt := "", ""
	for _, name := range names {
		if !strings.HasSuffix(name, ".json") {
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		if !ValidID(id) {
			continue
		}
		row, err := r.secureRow(id)
		if err != nil {
			return "", err
		}
		turns, err := r.secureTurns(id)
		if err != nil {
			return "", err
		}
		if len(turns) == 0 {
			continue
		}
		at := row.CreatedAt
		if row.LastTurnAt != nil && *row.LastTurnAt > at {
			at = *row.LastTurnAt
		}
		if at > bestAt {
			bestAt, bestID = at, id
		}
	}
	if bestID == "" {
		return "", fmt.Errorf("no engagement has a captured result yet")
	}
	return bestID, nil
}
func (r Reader) secureTurns(id string) ([]int, error) {
	root, err := os.OpenRoot(r.EnvelopeRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(id)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return nil, err
	}
	var turns []int
	for _, name := range names {
		n, err := strconv.Atoi(strings.TrimSuffix(name, ".json"))
		if err == nil && n > 0 && name == strconv.Itoa(n)+".json" {
			turns = append(turns, n)
		}
	}
	sort.Ints(turns)
	return turns, nil
}

// ReadMetadata selects exact rooted registry/envelope records and a recorded
// winner without inspecting BlobRoot, response paths or their symlink targets.
// Recorded digest/length are testimony; DigestVerified remains false here.
func (r Reader) ReadMetadata(q Selection) (*Snapshot, error) {
	if q.Latest && q.ID != "" || !q.Latest && q.ID == "" || q.Turn < 0 {
		return nil, fmt.Errorf("invalid metadata selection")
	}
	id := q.ID
	if q.Latest {
		var err error
		id, err = r.secureLatest()
		if err != nil {
			return nil, err
		}
	}
	row, err := r.secureRow(id)
	if err != nil {
		return nil, err
	}
	snap := &Snapshot{RequestedID: id, EngagementID: id, Row: row}
	if admission, ok := registry.MCPAdmissionOf(row); ok {
		if admission.RowRole == "parent" {
			for _, member := range row.VoiceEngagementIDs {
				child, e := r.secureOptionalRow(member)
				if e != nil {
					return nil, e
				}
				if child != nil && registry.ValidateMCPAdmissionFamily(row, child) != nil {
					return nil, fmt.Errorf("recorded hire admission family mismatch")
				}
			}
		} else if row.ParentEngagementID != nil {
			parent, e := r.secureOptionalRow(*row.ParentEngagementID)
			if e != nil {
				return nil, e
			}
			if parent != nil && registry.ValidateMCPAdmissionFamily(parent, row) != nil {
				return nil, fmt.Errorf("recorded hire admission family mismatch")
			}
		}
	}
	winner, parent := Winner(row)
	if parent {
		if !ValidID(winner) {
			return nil, unavailableMetadata(snap, fmt.Errorf("parent has no valid recorded winner"))
		}
		member := false
		for _, voice := range row.VoiceEngagementIDs {
			if voice == winner {
				member = true
			}
		}
		if !member {
			return nil, fmt.Errorf("recorded winner is not a parent voice")
		}
		child, err := r.secureRow(winner)
		if err != nil {
			return nil, err
		}
		if child.ParentEngagementID == nil || *child.ParentEngagementID != id {
			return nil, fmt.Errorf("winner parent identity mismatch")
		}
		if registry.ValidateMCPAdmissionFamily(row, child) != nil {
			return nil, fmt.Errorf("recorded hire admission family mismatch")
		}
		snap.FollowedWinner = true
		snap.EngagementID = winner
		snap.Row = child
		id = winner
	}
	turns, err := r.secureTurns(id)
	if err != nil {
		return nil, unavailableMetadata(snap, err)
	}
	if len(turns) == 0 {
		return nil, unavailableMetadata(snap, fmt.Errorf("no envelope captured yet"))
	}
	turn := q.Turn
	if turn == 0 {
		turn = turns[len(turns)-1]
	}
	var env envelope.Envelope
	if err = readRecord(r.EnvelopeRoot, filepath.Join(id, strconv.Itoa(turn)+".json"), &env); err != nil {
		return nil, unavailableMetadata(snap, err)
	}
	if env.EngagementID != id || env.Turn != turn {
		return nil, unavailableMetadata(snap, fmt.Errorf("envelope identity mismatch"))
	}
	snap.Envelope = &env
	snap.Turn = turn
	snap.AvailableTurns = turns
	if env.Response == nil {
		for _, other := range turns {
			if other == turn {
				continue
			}
			var sibling envelope.Envelope
			if readRecord(r.EnvelopeRoot, filepath.Join(id, strconv.Itoa(other)+".json"), &sibling) == nil && sibling.EngagementID == id && sibling.Turn == other && sibling.Response != nil {
				snap.OtherResponseTurns = append(snap.OtherResponseTurns, other)
			}
		}
		return snap, nil
	}
	return snap, nil
}

// ReadPage applies the stricter MCP boundary while Read preserves historical CLI
// recovery. A full-file hash and UTF-8 check precedes delivery of every page.
func (r Reader) ReadPage(q PageQuery) (*Page, error) {
	if q.Latest && q.ID != "" || !q.Latest && q.ID == "" {
		return nil, fmt.Errorf("name one id or latest exclusively")
	}
	if q.Turn < 0 || q.Offset < 0 || q.MaxBytes < 0 || q.MaxBytes > MaxPageBytes {
		return nil, fmt.Errorf("invalid turn or page bounds")
	}
	if q.Offset > 0 && (q.Latest || q.Turn <= 0 || q.ExpectedSHA256 == "") {
		return nil, fmt.Errorf("continuation requires exact id, turn and expected_sha256")
	}
	if q.MaxBytes == 0 {
		q.MaxBytes = DefaultPageBytes
	}
	snap, err := r.ReadMetadata(q.Selection)
	if err != nil {
		return nil, err
	}
	env := snap.Envelope
	page := &Page{Snapshot: snap, Offset: q.Offset, MaxBytes: q.MaxBytes}
	if env.Response == nil {
		return page, nil
	}
	digest, err := hex.DecodeString(env.Response.SHA256)
	if err != nil || len(digest) != sha256.Size {
		return nil, fmt.Errorf("invalid response digest")
	}
	if q.ExpectedSHA256 != "" && q.ExpectedSHA256 != env.Response.SHA256 {
		return nil, fmt.Errorf("stale continuation: response digest changed")
	}
	f, err := r.openBlob(env.Response.SHA256, env.Response.BlobPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("response must be a regular file")
	}
	hash := sha256.New()
	reader := bufio.NewReader(io.TeeReader(f, hash))
	var kept strings.Builder
	var pos, end int64
	offsetBoundary := q.Offset == 0
	for {
		ch, size, err := reader.ReadRune()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if ch == utf8.RuneError && size == 1 {
			return nil, fmt.Errorf("response is not valid UTF-8")
		}
		if ch == 0 && size == 1 {
			return nil, fmt.Errorf("response contains a NUL byte")
		}
		if pos == q.Offset {
			offsetBoundary = true
		}
		if pos >= q.Offset && pos+int64(size)-q.Offset <= int64(q.MaxBytes) {
			kept.WriteRune(ch)
			end = pos + int64(size)
		}
		pos += int64(size)
	}
	if hex.EncodeToString(hash.Sum(nil)) != env.Response.SHA256 {
		return nil, fmt.Errorf("response digest mismatch")
	}
	if pos != env.Response.Bytes {
		return nil, fmt.Errorf("recorded response byte length mismatch")
	}
	if q.Offset > pos {
		return nil, fmt.Errorf("offset exceeds response length")
	}
	if q.Offset == pos {
		offsetBoundary = true
		end = pos
	}
	if !offsetBoundary {
		return nil, fmt.Errorf("offset splits a UTF-8 code point")
	}
	if end == 0 && pos > q.Offset {
		return nil, fmt.Errorf("page too small for UTF-8 code point")
	}
	page.Text = kept.String()
	page.EndOffset = end
	page.TotalBytes = pos
	page.DigestVerified = true
	if end < pos {
		page.NextOffset = &end
	}
	return page, nil
}

// SecureRow and SecureLatestEnvelope adapt the canonical status reducer's I/O;
// the projection and its trust policy remain in status, never duplicated here.
func (r Reader) SecureRow(id string) (*registry.Row, error) { return r.secureRow(id) }
func (r Reader) SecureLatestEnvelope(id string) (*envelope.Envelope, error) {
	if !ValidID(id) {
		return nil, fmt.Errorf("invalid engagement id")
	}
	turns, err := r.secureTurns(id)
	if err != nil {
		return nil, err
	}
	if len(turns) == 0 {
		return nil, fmt.Errorf("no envelope captured")
	}
	turn := turns[len(turns)-1]
	var env envelope.Envelope
	if err = readRecord(r.EnvelopeRoot, filepath.Join(id, strconv.Itoa(turn)+".json"), &env); err != nil {
		return nil, err
	}
	if env.EngagementID != id || env.Turn != turn {
		return nil, fmt.Errorf("envelope identity mismatch")
	}
	return &env, nil
}

func (r Reader) ValidateRegistry() error {
	root, err := os.OpenRoot(r.RegistryRoot)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := root.Open(".")
	if err != nil {
		return err
	}
	defer f.Close()
	names, err := f.Readdirnames(-1)
	if err != nil {
		return err
	}
	for _, name := range names {
		if !registry.IsRowFileName(name) {
			continue
		}
		if _, err = r.secureRow(strings.TrimSuffix(name, ".json")); err != nil {
			return err
		}
	}
	return nil
}

// BlobFile is the body-I/O boundary. Tests can count actual opens, Stats and
// reads; metadata selection never invokes it. Hashing consumes this Reader.
type BlobFile interface {
	io.Reader
	io.Closer
	Stat() (os.FileInfo, error)
}

func openResponseBlob(rootPath, path string) (BlobFile, error) {
	// Both sides are compared physically: a planned hire records its blob
	// under the resolved state path (hireauth.Physical), while the reader's
	// root may arrive through a symlink (macOS /var -> /private/var), and a
	// lexical Rel between the two reads as an escape.
	// Only the directory is resolved; the final name still opens through
	// os.Root, so a swapped-in symlink at the blob itself stays confined.
	base, err := physicalDir(rootPath)
	if err != nil {
		return nil, err
	}
	dir, err := physicalDir(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	rel, err := filepath.Rel(base, filepath.Join(dir, filepath.Base(path)))
	if err != nil {
		return nil, err
	}
	return root.Open(rel)
}

func physicalDir(path string) (string, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(absolute)
}

// secureOptionalRow distinguishes an absent planned member from an unreadable
// or dangling entry while retaining the exact secure canonical decoder.
func (r Reader) secureOptionalRow(id string) (*registry.Row, error) {
	row, e := r.secureRow(id)
	if e == nil {
		return row, nil
	}
	if !errors.Is(e, os.ErrNotExist) {
		return nil, e
	}
	root, re := os.OpenRoot(r.RegistryRoot)
	if re != nil {
		return nil, re
	}
	defer root.Close()
	if _, le := root.Lstat(id + ".json"); errors.Is(le, os.ErrNotExist) {
		return nil, nil
	}
	return nil, fmt.Errorf("recorded hire member unavailable")
}
