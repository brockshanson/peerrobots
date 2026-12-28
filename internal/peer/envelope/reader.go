package envelope

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
)

// Turns lists the turn numbers with an envelope on disk under
// <root>/<id>, ascending. Filenames that are not "<n>.json" are ignored
// rather than erroring: the directory also carries sidecar files (a
// detached worker's stderr log, `.tmp` files mid-rename), and a reader
// that tripped over either would fail exactly while a run was finishing.
// A missing directory is not an error — it means no envelope has been
// written yet — and returns (nil, nil).
//
// It lives here, not in cmd/peer, so internal/peer/engage can share it.
func Turns(root, id string) ([]int, error) {
	dir := filepath.Join(root, id)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var turns []int
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".json") || strings.Contains(name, ".tmp") {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSuffix(name, ".json"))
		if err != nil || n < 1 {
			continue
		}
		turns = append(turns, n)
	}
	sort.Ints(turns)
	return turns, nil
}

// ReadTurn reads and decodes turn N of engagement id under root.
func ReadTurn(root, id string, turn int) (*Envelope, error) {
	data, err := fsutil.ReadFile(filepath.Join(root, id, strconv.Itoa(turn)+".json"))
	if err != nil {
		return nil, err
	}
	var env Envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, fmt.Errorf("envelope for turn %d is unreadable: %w", turn, err)
	}
	return &env, nil
}

// LoadLatest resolves the highest turn present for id under root and
// decodes it. Used by the election's finish path (engage/hire_parent.go),
// which always wants the most recent turn of a terminal voice, never a
// caller-selected one — cmd/peer's `result` verb layers turn selection
// (loadEnvelopeTurn) on top of Turns/ReadTurn for that reason instead of
// calling this.
func LoadLatest(root, id string) (*Envelope, error) {
	turns, err := Turns(root, id)
	if err != nil {
		return nil, err
	}
	if len(turns) == 0 {
		return nil, fmt.Errorf("envelope: no envelope written for %s", id)
	}
	return ReadTurn(root, id, turns[len(turns)-1])
}
