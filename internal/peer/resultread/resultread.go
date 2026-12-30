// Package resultread owns read-only result selection and integrity checks shared
// by CLI and MCP. Rendering and acknowledgement remain outside this package.
package resultread

import (
	"errors"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"os"
	"sort"
	"strconv"
	"strings"
)

// ReadBlob reads from the default blob root; see ReadBlobIn.
func ReadBlob(env *envelope.Envelope) (body []byte, digestOK bool, err error) {
	return ReadBlobIn("", env)
}

// ReadBlobIn resolves the response by digest inside root rather than trusting
// the envelope's recorded path, matching `peer result`. A digest mismatch is
// reported as unverified, not as an I/O error.
func ReadBlobIn(root string, env *envelope.Envelope) (body []byte, digestOK bool, err error) {
	if env.Response == nil {
		return nil, false, nil
	}
	body, err = blob.ReadResponse(root, env.Response.SHA256, env.Response.BlobPath)
	if errors.Is(err, blob.ErrDigestMismatch) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return body, true, nil
}

func LoadTurn(root, id string, want int) (*envelope.Envelope, int, []int, error) {
	turns, err := envelope.Turns(root, id)
	if err != nil {
		return nil, 0, nil, err
	}
	if len(turns) == 0 {
		return nil, 0, nil, fmt.Errorf("nothing recorded for %s; looked in %s", id, root)
	}
	turn := turns[len(turns)-1]
	if want > 0 {
		found := false
		for _, t := range turns {
			if t == want {
				found = true
			}
		}
		if !found {
			return nil, 0, nil, fmt.Errorf("no turn %d; recorded turns: %s", want, joinInts(turns))
		}
		turn = want
	}
	env, err := envelope.ReadTurn(root, id, turn)
	if err != nil {
		return nil, turn, turns, err
	}
	return env, turn, turns, nil
}

func OtherResponseTurns(root, id string, turns []int, exclude int) []int {
	var out []int
	for _, t := range turns {
		if t == exclude {
			continue
		}
		env, err := envelope.ReadTurn(root, id, t)
		if err != nil || env.Response == nil {
			continue
		}
		out = append(out, t)
	}
	return out
}

func LatestCapturedID(registryRoot, envelopeRoot string) (string, error) {
	root := registryRoot
	if root == "" {
		root = registry.DefaultRoot
	}
	ids, err := listRegistry(root)
	if err != nil {
		return "", fmt.Errorf("registry unreadable: %w", err)
	}
	bestID, bestAt := "", ""
	for _, id := range ids {
		turns, err := envelope.Turns(envelopeRoot, id)
		if err != nil || len(turns) == 0 {
			continue
		}
		row, err := registry.LoadForReading(root, id)
		if err != nil {
			continue
		}
		at := row.CreatedAt
		if row.LastTurnAt != nil && *row.LastTurnAt > at {
			at = *row.LastTurnAt
		}
		if at > bestAt {
			bestID, bestAt = id, at
		}
	}
	if bestID == "" {
		return "", fmt.Errorf("no engagement has a captured result yet; name one explicitly once something has finished")
	}
	return bestID, nil
}

func joinInts(ns []int) string {
	parts := make([]string, len(ns))
	for i, n := range ns {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ", ")
}
func listRegistry(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, e := range entries {
		n := e.Name()
		if !e.IsDir() && registry.IsRowFileName(n) {
			ids = append(ids, strings.TrimSuffix(n, ".json"))
		}
	}
	sort.Strings(ids)
	return ids, nil
}

// Winner only follows a recorded election; it never guesses from available voices.
func Winner(row *registry.Row) (string, bool) {
	if row.FenceBasis != fence.BasisNoInvocation {
		return row.EngagementID, false
	}
	if row.WinnerEngagementID == nil {
		return "", true
	}
	return *row.WinnerEngagementID, true
}

type Reader struct {
	RegistryRoot, EnvelopeRoot, BlobRoot string
	// OpenBlob is an optional body-I/O dependency. Nil uses rooted OS I/O.
	OpenBlob func(root, path string) (BlobFile, error)
}
type Selection struct {
	ID     string
	Latest bool
	Turn   int
}
type Snapshot struct {
	RequestedID        string
	EngagementID       string
	FollowedWinner     bool
	Row                *registry.Row
	Envelope           *envelope.Envelope
	Turn               int
	AvailableTurns     []int
	OtherResponseTurns []int
	Body               []byte
	DigestVerified     bool
	ReadError          error
}

// MetadataUnavailable retains only an already securely acquired canonical row.
// It is not a result, envelope, body, completion, or execution capability.
type MetadataUnavailable struct{ Snapshot *Snapshot }

func (*MetadataUnavailable) Error() string { return "recorded result unavailable" }
func unavailableMetadata(snap *Snapshot, original error) error {
	if snap != nil {
		if _, ok := registry.MCPAdmissionOf(snap.Row); ok {
			return &MetadataUnavailable{Snapshot: snap}
		}
	}
	return original
}

// Read does not acknowledge, mutate rows, choose an older successful turn, or
// treat provider-authored response bytes as a trusted status projection.
func (r Reader) Read(q Selection) (*Snapshot, error) {
	id := q.ID
	if q.Latest {
		var err error
		id, err = LatestCapturedID(r.RegistryRoot, r.EnvelopeRoot)
		if err != nil {
			return nil, err
		}
	}
	out := &Snapshot{RequestedID: id, EngagementID: id}
	row, err := registry.LoadForReading(r.RegistryRoot, id)
	if err != nil {
		return out, err
	}
	resolved, parent := Winner(row)
	if parent {
		out.FollowedWinner = true
		if resolved == "" {
			out.Row = row
			return out, fmt.Errorf("parent engagement has no recorded winner")
		}
		id = resolved
		out.EngagementID = id
		row, err = registry.LoadForReading(r.RegistryRoot, id)
		if err != nil {
			return out, err
		}
	}
	out.Row = row
	env, turn, turns, err := LoadTurn(r.EnvelopeRoot, id, q.Turn)
	if err != nil {
		return out, err
	}
	out.Envelope, out.Turn, out.AvailableTurns = env, turn, turns
	out.Body, out.DigestVerified, out.ReadError = ReadBlobIn(r.BlobRoot, env)
	if !out.DigestVerified {
		out.Body = nil
	}
	if env.Response == nil {
		out.OtherResponseTurns = OtherResponseTurns(r.EnvelopeRoot, id, turns, turn)
	}
	return out, nil
}
