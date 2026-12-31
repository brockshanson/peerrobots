// Package effect samples bounded Git residue at the producer. Initial dirt is
// a baseline. LastEffectAt dates a witnessed change, never a file's write time.
//
// A hire/nudge lane's worktree HEAD is not stable across its own lifetime:
// the orchestrator's capture step (internal/peer/worktree.Capture) commits
// whatever the lane left onto the lane's branch, which advances that
// worktree's HEAD. An Observer that always diffs against "HEAD" would then
// report near-zero residue right after capture — the work did not shrink, it
// became the new HEAD. Passing a fixed baseRef to New compares against that
// immutable point instead, so the reported shape covers the captured commit
// plus any residue left after it, for the whole lane lifetime, running or
// captured.
package effect

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

const maxBytes = 8 << 20
const maxFiles = 4096
const sampleLimit = 2 * time.Second

type Snapshot struct {
	Availability string `json:"availability"`
	ObservedAt   string `json:"observed_at,omitempty"`
	LastEffectAt string `json:"last_effect_at,omitempty"`
	Added        *int   `json:"added,omitempty"`
	Deleted      *int   `json:"deleted,omitempty"`
	// Basis names what Added/Deleted were measured against: "head" (the
	// worktree's own, possibly-moving HEAD — the only option before a
	// baseRef was threaded in) or "base" (the fixed baseRef passed to New,
	// which keeps reading the same regardless of any capture commit).
	// Empty whenever Added/Deleted are nil.
	Basis string `json:"basis,omitempty"`
}
type Observer struct {
	mu          sync.Mutex
	repoRoot    string
	root        string
	readonly    bool
	baseRef     string
	excludeName string
	baseline    string
	last        string
	limit       time.Duration
}

// New observes the bounded Git residue of workdir, a worktree of repoRoot.
// Any other folder reads as unavailable: a seat may have built its repository. baseRef, when non-empty, is
// compared against for every sample instead of the worktree's own HEAD —
// pass the hire/nudge lane's base commit so a later capture (which advances
// HEAD) does not make the lane's work vanish from the report. Pass "" for a
// workdir with no separate base ref (a plain consultant ask).
//
// excludeName, when non-empty, names one untracked file at workdir's top
// level that is never counted — pass the engagement's own artifact marker
// (<engagement-id>.result) so it never inflates the reported shape.
func New(repoRoot, workdir string, readonly bool, baseRef, excludeName string) *Observer {
	return &Observer{repoRoot: repoRoot, root: workdir, readonly: readonly, baseRef: baseRef, excludeName: excludeName, limit: sampleLimit}
}

// Observe invalidates continuity after any failed sample: recovering cannot
// attribute intervening changes to a time we never witnessed. No disk writes.
func (o *Observer) Observe(ctx context.Context, at time.Time) Snapshot {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.readonly {
		return Snapshot{Availability: "suppressed"}
	}
	if !seatfile.Supported() {
		return Snapshot{Availability: "unavailable", ObservedAt: at.UTC().Format(time.RFC3339Nano)}
	}
	ctx, cancel := context.WithTimeout(ctx, o.limit)
	defer cancel()
	compareRef, basis := "HEAD", "head"
	if o.baseRef != "" {
		compareRef, basis = o.baseRef, "base"
	}
	lane, err := openLane(ctx, o.repoRoot, o.root)
	if err != nil {
		o.baseline, o.last = "", ""
		return Snapshot{Availability: "unavailable", ObservedAt: at.UTC().Format(time.RFC3339Nano)}
	}
	fp, plus, minus, err := sample(ctx, lane, o.root, compareRef, o.excludeName)
	if err == nil {
		fp2, p2, m2, e2 := sample(ctx, lane, o.root, compareRef, o.excludeName)
		if e2 != nil || fp2 != fp || p2 != plus || m2 != minus {
			err = errors.New("inconsistent sample")
		}
	}
	if err != nil {
		o.baseline = ""
		o.last = ""
		return Snapshot{Availability: "unavailable", ObservedAt: at.UTC().Format(time.RFC3339Nano)}
	}
	if o.baseline != "" && strings.SplitN(fp, "\x00", 2)[0] != strings.SplitN(o.baseline, "\x00", 2)[0] {
		o.last = ""
		o.baseline = ""
	}
	if o.baseline != "" && fp != o.baseline {
		o.last = at.UTC().Format(time.RFC3339Nano)
	}
	o.baseline = fp
	return Snapshot{Availability: "available", ObservedAt: at.UTC().Format(time.RFC3339Nano), LastEffectAt: o.last, Added: &plus, Deleted: &minus, Basis: basis}
}

type boundedBuffer struct {
	bytes.Buffer
	exceeded bool
}

func (b *boundedBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > maxBytes {
		b.exceeded = true
		return 0, errors.New("git output cap")
	}
	return b.Buffer.Write(p)
}

type watchedLane struct {
	worktree.Lane
	lineEndings []string
}

func openLane(ctx context.Context, repoRoot, root string) (watchedLane, error) {
	if repoRoot == "" {
		return watchedLane{}, errors.New("no owning repository")
	}
	lane, err := worktree.OpenLane(ctx, root, repoRoot)
	if err != nil {
		return watchedLane{}, err
	}
	return watchedLane{lane, lane.LineEndings(ctx)}, nil
}

func git(ctx context.Context, lane watchedLane, args ...string) ([]byte, error) {
	argv := append([]string{"--no-optional-locks", "-c", "core.untrackedCache=false", "-c", "core.quotePath=false", "-c", "diff.external="}, slices.Concat(lane.lineEndings, args)...)
	cmd := lane.Command(ctx, argv...)
	// System and global configuration and attributes cannot run tools.
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull, "GIT_OPTIONAL_LOCKS=0", "GIT_ATTR_NOSYSTEM=1")
	var out boundedBuffer
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil || out.exceeded {
		return nil, errors.New("git observation unavailable")
	}
	return out.Bytes(), nil
}
func sample(ctx context.Context, lane watchedLane, root, compareRef, excludeName string) (string, int, int, error) {
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", 0, 0, err
	}
	canonical, err = filepath.Abs(canonical)
	if err != nil {
		return "", 0, 0, err
	}
	top, err := git(ctx, lane, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", 0, 0, err
	}
	topPath, err := filepath.EvalSymlinks(strings.TrimSuffix(string(top), "\n"))
	if err != nil || topPath != canonical {
		return "", 0, 0, errors.New("not exact worktree")
	}
	// HEAD-bound tracked residue includes staged plus unstaged changes. Rebase/
	// commit changes reset the fingerprint too; timestamp is observation only.
	head, err := git(ctx, lane, "rev-parse", "--verify", "HEAD")
	if err != nil {
		return "", 0, 0, err
	}
	diff, err := git(ctx, lane, "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--numstat", "-z", compareRef, "--")
	if err != nil {
		return "", 0, 0, err
	}
	plus, minus, err := numstat(diff)
	if err != nil {
		return "", 0, 0, err
	}
	// Fingerprint bytes, not numstat shape. Binary/submodule changes are outside
	// the line-count contract and refuse the whole sample rather than imply 0.
	patch, err := git(ctx, lane, "diff", "--no-ext-diff", "--no-textconv", "--binary", "--no-renames", compareRef, "--")
	if err != nil {
		return "", 0, 0, err
	}
	if bytes.IndexByte(patch, 0) >= 0 || bytes.Contains(patch, []byte("Subproject commit ")) {
		return "", 0, 0, errors.New("submodule")
	}
	names, err := git(ctx, lane, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return "", 0, 0, err
	}
	h := sha256.New()
	h.Write(head)
	h.Write(patch)
	total := len(patch)
	files := bytes.Split(names, []byte{0})
	if len(files) > maxFiles {
		return "", 0, 0, errors.New("files cap")
	}
	for _, name := range files {
		if len(name) == 0 {
			continue
		}
		rel := string(name)
		if excludeName != "" && rel == excludeName {
			continue
		}
		if filepath.IsAbs(rel) || filepath.Clean(rel) != rel || rel == ".." || strings.HasPrefix(rel, "../") {
			return "", 0, 0, errors.New("path")
		}
		p := filepath.Join(canonical, rel)
		resolved, e := filepath.EvalSymlinks(p)
		if e != nil || resolved != p {
			return "", 0, 0, errors.New("symlink")
		}
		info, e := os.Lstat(p)
		if e != nil || !info.Mode().IsRegular() {
			return "", 0, 0, errors.New("file")
		}
		f, e := seatfile.Open(canonical, rel)
		if e != nil {
			return "", 0, 0, e
		}
		data, e := io.ReadAll(io.LimitReader(f, int64(maxBytes-total+1)))
		f.Close()
		if e != nil {
			return "", 0, 0, e
		}
		total += len(data)
		if total > maxBytes || bytes.IndexByte(data, 0) >= 0 {
			return "", 0, 0, errors.New("binary or cap")
		}
		h.Write(name)
		h.Write([]byte{0})
		h.Write(data)
		h.Write([]byte{0})
		n := bytes.Count(data, []byte{'\n'})
		if len(data) > 0 && data[len(data)-1] != '\n' {
			n++
		}
		plus += n
	}
	return string(head) + "\x00" + hex.EncodeToString(h.Sum(nil)), plus, minus, nil
}
func numstat(raw []byte) (int, int, error) {
	plus, minus := 0, 0
	for _, record := range bytes.Split(raw, []byte{0}) {
		if len(record) == 0 {
			continue
		}
		parts := bytes.SplitN(record, []byte{'\t'}, 3)
		if len(parts) != 3 || len(parts[2]) == 0 {
			return 0, 0, errors.New("numstat record")
		}
		a, e := strconv.Atoi(string(parts[0]))
		if e != nil || a < 0 {
			return 0, 0, errors.New("numstat addition")
		}
		d, e := strconv.Atoi(string(parts[1]))
		if e != nil || d < 0 || a > maxBytes || d > maxBytes || plus > maxBytes-a || minus > maxBytes-d {
			return 0, 0, fmt.Errorf("numstat count")
		}
		plus += a
		minus += d
	}
	return plus, minus, nil
}
