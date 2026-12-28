package status

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

const (
	changedPathTimeout   = 2 * time.Second
	changedPathByteLimit = 1 << 20
	changedPathLimit     = 512
)

var fullCommitOID = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// PathOverlap is an observed intersection in active/captured hires' changed paths.
// It is a warning, not an ownership claim; it is computed before pagination.
type PathOverlap struct {
	Path          string
	EngagementIDs []string
}

// ChangedPath is deliberately a named boundary record rather than a bare
// []string on Snapshot. Adding metadata to an observed path must be reviewed
// by boundary_test alongside the path itself; it cannot slip over the status
// reducer as an unbounded primitive slice.
type ChangedPath struct {
	Path string `json:"path"`
}

func changedPathSnapshots(paths []string) []ChangedPath {
	if paths == nil {
		return nil
	}
	out := make([]ChangedPath, 0, len(paths))
	for _, changedPath := range paths {
		out = append(out, ChangedPath{Path: changedPath})
	}
	return out
}

func changedPathsAgainstBase(repoRoot, workdir, baseCommit string) ([]string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), changedPathTimeout)
	defer cancel()
	return changedPathsAgainstBaseContext(ctx, repoRoot, workdir, baseCommit)
}

func changedPathsAgainstBaseContext(ctx context.Context, repoRoot, workdir, baseCommit string) ([]string, error) {
	if workdir == "" || !fullCommitOID.MatchString(baseCommit) {
		return nil, errors.New("changed paths unavailable")
	}
	anchors := []string{filepath.Dir(workdir), "."}
	if repoRoot != "" {
		anchors = []string{repoRoot}
	}
	lane, err := worktree.OpenLane(ctx, workdir, anchors...)
	if err != nil {
		return nil, errors.New("changed paths unavailable")
	}
	diff, err := changedPathsGit(ctx, lane,
		"diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--name-only", "-z", baseCommit, "--")
	if err != nil {
		return nil, err
	}
	untracked, err := changedPathsGit(ctx, lane, "ls-files", "--others", "--exclude-standard", "--full-name", "-z")
	if err != nil {
		return nil, err
	}

	paths := make(map[string]struct{}, len(diff)+len(untracked))
	for _, list := range [][]string{diff, untracked} {
		for _, changedPath := range list {
			changedPath = strings.TrimSuffix(changedPath, "/")
			if !safeChangedPath(changedPath) {
				return nil, errors.New("changed path is not a clean worktree-relative path")
			}
			paths[changedPath] = struct{}{}
			if len(paths) > changedPathLimit {
				return nil, errors.New("changed path count exceeds status limit")
			}
		}
	}
	out := make([]string, 0, len(paths))
	for changedPath := range paths {
		out = append(out, changedPath)
	}
	sort.Strings(out)
	return out, nil
}

func changedPathsGit(ctx context.Context, lane worktree.Lane, args ...string) ([]string, error) {
	argv := append([]string{
		"--no-optional-locks",
		"-c", "core.untrackedCache=false",
		"-c", "core.quotePath=false",
		"-c", "diff.external=",
	}, append(lane.LineEndings(ctx), args...)...)
	cmd := lane.Command(ctx, argv...)
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull, "GIT_OPTIONAL_LOCKS=0", "GIT_ATTR_NOSYSTEM=1")
	var out changedPathBuffer
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	if err := cmd.Run(); err != nil || out.exceeded {
		return nil, errors.New("changed paths unavailable")
	}
	return parseChangedPaths(out.Bytes())
}

type changedPathBuffer struct {
	bytes.Buffer
	exceeded bool
}

func (b *changedPathBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > changedPathByteLimit {
		b.exceeded = true
		return 0, errors.New("changed path output exceeds status limit")
	}
	return b.Buffer.Write(p)
}

func parseChangedPaths(raw []byte) ([]string, error) {
	if len(raw) == 0 {
		return []string{}, nil
	}
	parts := bytes.Split(raw, []byte{0})
	if len(parts) == 0 || len(parts[len(parts)-1]) != 0 {
		return nil, errors.New("changed path output is not NUL-delimited")
	}
	paths := make([]string, 0, len(parts)-1)
	for _, part := range parts[:len(parts)-1] {
		if len(part) == 0 {
			return nil, errors.New("changed path output contains an empty path")
		}
		paths = append(paths, string(part))
	}
	return paths, nil
}

func safeChangedPath(changedPath string) bool {
	if changedPath == "" || strings.HasPrefix(changedPath, "/") || path.Clean(changedPath) != changedPath {
		return false
	}
	return changedPath != ".." && !strings.HasPrefix(changedPath, "../")
}

func pathOverlapsOf(snapshots []Snapshot) []PathOverlap {
	paths := map[string]map[string]struct{}{}
	for _, snapshot := range snapshots {
		if !snapshotParticipatesInOverlap(&snapshot) {
			continue
		}
		for _, observedPath := range snapshot.ChangedPaths {
			changedPath := observedPath.Path
			ids := paths[changedPath]
			if ids == nil {
				ids = map[string]struct{}{}
				paths[changedPath] = ids
			}
			ids[snapshot.EngagementID] = struct{}{}
		}
	}

	overlaps := make([]PathOverlap, 0)
	for changedPath, ids := range paths {
		if len(ids) < 2 {
			continue
		}
		overlap := PathOverlap{Path: changedPath, EngagementIDs: make([]string, 0, len(ids))}
		for id := range ids {
			overlap.EngagementIDs = append(overlap.EngagementIDs, id)
		}
		sort.Strings(overlap.EngagementIDs)
		overlaps = append(overlaps, overlap)
	}
	sort.Slice(overlaps, func(i, j int) bool { return overlaps[i].Path < overlaps[j].Path })
	return overlaps
}

func snapshotParticipatesInOverlap(snapshot *Snapshot) bool {
	return snapshotRequiresPathObservation(snapshot) && snapshot.ChangedPaths != nil
}

func snapshotRequiresPathObservation(snapshot *Snapshot) bool {
	if snapshot.pathObservationNotApplicable || snapshot.Verb != "hire" || snapshot.Harvested {
		return false
	}
	return !snapshot.State.Terminal() || snapshot.Lifecycle.CapturedAt != "" || snapshot.Outcome != nil
}

func pathOverlapsCompleteOf(snapshots []Snapshot) bool {
	for i := range snapshots {
		if snapshotRequiresPathObservation(&snapshots[i]) && snapshots[i].ChangedPaths == nil {
			return false
		}
	}
	return true
}

func pathOverlapsForSnapshots(overlaps []PathOverlap, snapshots []Snapshot) []PathOverlap {
	visible := make(map[string]struct{}, len(snapshots))
	for _, snapshot := range snapshots {
		visible[snapshot.EngagementID] = struct{}{}
	}
	out := make([]PathOverlap, 0, len(overlaps))
	for _, overlap := range overlaps {
		for _, id := range overlap.EngagementIDs {
			if _, ok := visible[id]; ok {
				out = append(out, overlap)
				break
			}
		}
	}
	return out
}
