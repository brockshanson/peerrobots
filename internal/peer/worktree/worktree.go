// Package worktree manages the git worktrees hire uses for fs=worktree
// engagements. It exists because the only prior art in this repo,
// lib/handoff-worktree.sh's cleanup_worktree (`:336-366`), is exactly the
// irreversible pattern this package is designed against: force-remove,
// recursive rm -rf fallback, force branch delete, no dirty check, archive
// AFTER destruction, every error swallowed with `|| true`.
//
// This package inverts that order structurally, not just by convention:
// Destroy refuses to run at all unless the caller already holds a verified
// Archive result, and it never removes anything it has not first checked
// for dirty/unmerged content.
package worktree

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/fsutil"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/standin"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"
)

// DefaultRoot is where hire-created worktrees live, mirroring the
// .peerrobots/* convention registry/blob already use.
//
// LATENT COUPLING: this MUST stay a path relative to the repo, i.e. inside
// it. `npx jest` (and any other Node CLI) resolves `node_modules` by
// walking upward from cwd; a fenced hire worktree has no `node_modules` of
// its own (gitignored, and `worktree.Create` runs no `npm install`), so it
// works ONLY because DefaultRoot nests it under the repo root, where
// upward resolution finds the repo's own node_modules. With net access
// denied from inside a fenced worktree, that upward walk is the only path
// left — `npx` cannot fall back to fetching a package over the network. If
// WorktreeRoot is ever pointed outside the repo, `npx jest` inside a hire
// worktree stops working, silently, for a reason this comment is the only
// record of.
const DefaultRoot = ".peerrobots/worktrees"

// DefaultArchiveRoot is where preserved bundles/tarballs land before a
// destroy is permitted.
const DefaultArchiveRoot = ".peerrobots/archive"

func run(ctx context.Context, dir string, name string, args ...string) (string, error) {
	return runEnv(ctx, dir, nil, name, args...)
}

// Physical ancestry and archive reads must ignore both replacement refs and
// legacy grafts. The explicit null file also overrides inherited GIT_GRAFT_FILE.
func runPhysicalGit(ctx context.Context, dir string, args ...string) (string, error) {
	return runEnv(ctx, dir, []string{"GIT_GRAFT_FILE=" + os.DevNull, "GIT_NO_REPLACE_OBJECTS=1"}, "git", append([]string{"--no-replace-objects"}, args...)...)
}

func runEnv(ctx context.Context, dir string, extraEnv []string, name string, args ...string) (string, error) {
	return runEnvInput(ctx, dir, extraEnv, nil, name, args...)
}

func runEnvInput(ctx context.Context, dir string, extraEnv []string, input []byte, name string, args ...string) (string, error) {
	args, extraEnv, pinned := pinnedGit(ctx, dir, name, args, extraEnv)
	base := os.Environ()
	if pinned {
		base = seatfile.WithoutGitEnv(base)
	}
	said := strings.Join(args, " ")
	if name == "git" {
		// A hooks folder kept in the repository would hold the hire's version of the hooks.
		args = append([]string{"-c", seatfile.NoHooks}, args...)
	}
	cmd := standin.Exec(ctx, name, args...)
	cmd.Dir = dir
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	// Remove falls back to matching the text of git's refusal of a locked
	// worktree, so git must speak English whatever the caller's locale.
	cmd.Env = append(append(base, "LC_ALL=C"), extraEnv...)
	var out, stderr bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%s %s: %w: %s", name, said, err, strings.TrimSpace(stderr.String()))
	}
	return out.String(), nil
}

// Create makes a new git worktree under root, checked out on a fresh branch
// off baseRef, and returns its absolute path. repoRoot must be the toplevel
// of the git checkout that owns root (git worktree add requires an
// in-repo invocation).
func Create(ctx context.Context, repoRoot, root, engagementID, branchName, baseRef string) (path string, err error) {
	if baseRef == "" {
		baseRef = "HEAD"
	}
	absRoot := root
	if !filepath.IsAbs(absRoot) {
		absRoot = filepath.Join(repoRoot, root)
	}
	if err := stateroot.MkdirAll(absRoot, 0o755); err != nil {
		return "", fmt.Errorf("worktree: mkdir %s: %w", absRoot, err)
	}
	path = filepath.Join(absRoot, engagementID)
	if _, err := run(ctx, repoRoot, "git", "-c", "core.longpaths=true", "worktree", "add", "-b", branchName, path, baseRef); err != nil {
		return "", fmt.Errorf("worktree: create %s: %w", path, err)
	}
	Remember(path)
	return path, nil
}

// CaptureResult reports what Capture did, so a caller can tell "the lane
// committed its own work" from "the lane left bytes and we committed them"
// from "there was nothing to capture" — three outcomes that a bare error
// return would flatten into one.
type CaptureResult struct {
	// Captured is true when this call created a commit.
	Captured bool
	// CommitSHA is the commit Capture created, empty when it created none.
	CommitSHA string
	// FilesChanged is how many paths the capture commit touched.
	FilesChanged int
	// AlreadyClean is true when the worktree had no uncommitted or
	// untracked content — the lane either committed its own work or did
	// nothing at all. Ahead disambiguates those two.
	AlreadyClean bool
	// Ahead is how many commits the branch is ahead of baseRef afterwards.
	Ahead int
	// NestedRepositories are not in the commit: their files stay in the lane.
	NestedRepositories []string
	SignedByPeer       bool
}

// Capture commits whatever the engagement left in the worktree, from the
// orchestrator's own process.
//
// A dispatched lane that runs git itself can lose its work entirely: a
// linked worktree does not own its index — git keeps it under the MAIN
// repository's .git/worktrees/<name>/, which is outside the directory a
// worktree-fenced seat is permitted to write. A sandboxed lane running
// `git add` there fails with
//
//	Unable to create '<repo>/.git/worktrees/<name>/index.lock': Operation not permitted
//
// so a sandboxed lane can edit files perfectly well and then cannot commit
// them — the work exists on disk and has no way out.
//
// The fix is to stop asking the lane to run git. The lane writes bytes; the
// orchestrator — which is not inside the seat's sandbox — turns those bytes
// into a commit on the lane's own branch. This is the "no git in the lane"
// retrieval contract.
//
// Capture is deliberately additive: it never resets or checks out the
// worktree, and if the lane DID manage to commit, safe staging produces no
// index delta and Capture reports AlreadyClean without creating a commit.
// Being unable to capture is reported as an error but is not destructive.
//
// Git 2.40+ pins attributes to the immutable base. Older Git is refused unless
// PEER_CAPTURE_LEGACY_GIT=1 accepts a fallback whose index writes can re-hash
// racily clean entries through the lane's current, potentially hostile attributes.
//
// excludePaths names paths, relative to path, that must never enter the
// capture commit even though they are exactly the kind of untracked
// content capture would otherwise pick up — today, hire's assigned-artifact
// marker file: its blob in the CAS is the durable record, and the delivered
// branch is not the right place for a second copy. The attr-source path
// excludes it before filtering; both paths then reset its index entry to HEAD.
// repoRoot anchors git on the operator's admin dir: the lane's .git is seat-writable on some fences.
func Capture(ctx context.Context, repoRoot, path, branchName, baseRef, message string, excludePaths ...string) (CaptureResult, error) {
	return capture(ctx, repoRoot, path, branchName, baseRef, message, captureStageAuto, excludePaths...)
}

func capture(ctx context.Context, repoRoot, path, branchName, baseRef, message string, stageMode captureStageMode, excludePaths ...string) (CaptureResult, error) {
	if baseRef == "" {
		baseRef = "HEAD"
	}
	res := CaptureResult{}
	baseCommit, err := resolveCaptureBase(ctx, repoRoot, baseRef)
	if err != nil {
		return res, fmt.Errorf("worktree: capture: resolve base %s: %w", baseRef, err)
	}
	ctx, err = pinLane(ctx, repoRoot, path)
	if err == nil {
		err = checkLaneHEAD(ctx, branchName)
	}
	if err != nil {
		return res, fmt.Errorf("worktree: capture: %w", err)
	}
	stageMode, err = resolveCaptureStageMode(ctx, path, stageMode)
	if err != nil {
		return res, fmt.Errorf("worktree: capture: %w", err)
	}
	if stageMode == captureStageBaseAttributes {
		ctx = withCaptureAttrSource(ctx, baseCommit)
	}

	ahead, err := captureAhead(ctx, path, branchName, baseRef)
	if err != nil {
		return res, fmt.Errorf("worktree: capture: compare %s against %s: %w", branchName, baseRef, err)
	}
	res.Ahead = ahead

	if err := refuseJunctions(ctx, path); err != nil {
		return res, fmt.Errorf("worktree: capture: %w", err)
	}
	if err := stageCapture(ctx, path, baseCommit, excludePaths, stageMode); err != nil {
		return res, fmt.Errorf("worktree: capture: stage %s: %w", path, err)
	}
	if err := stagedFilesAreHere(ctx, path); err != nil {
		return res, fmt.Errorf("worktree: capture: %w", err)
	}
	if err := checkLaneHEAD(ctx, branchName); err != nil {
		return res, fmt.Errorf("worktree: capture: %w", err)
	}

	if res.NestedRepositories, err = nestedRepositories(ctx, path); err != nil {
		return res, fmt.Errorf("worktree: capture: %w", err)
	}
	staged, err := run(ctx, path, "git", "diff", "--cached", "--name-only", "-z")
	if err != nil {
		return res, fmt.Errorf("worktree: capture: list staged %s: %w", path, err)
	}
	names := splitNUL(staged)
	if len(names) == 0 {
		res.AlreadyClean = true
		return res, nil
	}
	res.FilesChanged = len(names)

	if message == "" {
		message = "chore(hire): capture lane work"
	}
	tree, err := run(ctx, path, "git", "write-tree")
	if err != nil {
		return res, fmt.Errorf("worktree: capture: write tree %s: %w", path, err)
	}
	parent, err := run(ctx, path, "git", "rev-parse", "HEAD")
	if err != nil {
		return res, fmt.Errorf("worktree: capture: resolve parent %s: %w", path, err)
	}
	parent = strings.TrimSpace(parent)
	identity, byPeer := commitIdentity(ctx, path)
	sha, err := runEnv(ctx, path, identity, "git", "commit-tree", strings.TrimSpace(tree), "-p", parent, "-m", message)
	if err != nil {
		return res, fmt.Errorf("worktree: capture: commit tree %s: %w", path, err)
	}
	sha = strings.TrimSpace(sha)
	if err := checkLaneHEAD(ctx, branchName); err != nil {
		return res, fmt.Errorf("worktree: capture: %w", err)
	}
	if _, err := run(ctx, path, "git", "update-ref", "refs/heads/"+branchName, sha, parent); err != nil {
		return res, fmt.Errorf("worktree: capture: advance %s: %w", branchName, err)
	}
	res.CommitSHA = sha
	res.Captured, res.SignedByPeer = true, byPeer

	if after, err := captureAhead(ctx, path, branchName, baseRef); err == nil {
		res.Ahead = after
	}
	return res, nil
}

const PeerIdentity = "peer <peer@peerrobots.invalid>"

func commitIdentity(ctx context.Context, path string) (env []string, byPeer bool) {
	peerName, peerEmail, _ := strings.Cut(strings.TrimSuffix(PeerIdentity, ">"), " <")
	for _, who := range []string{"GIT_AUTHOR_", "GIT_COMMITTER_"} {
		if _, err := run(ctx, path, "git", "var", who+"IDENT"); err == nil {
			continue
		}
		name, email := os.Getenv(who+"NAME"), os.Getenv(who+"EMAIL")
		if name == "" || email == "" {
			name, email, byPeer = peerName, peerEmail, true
		}
		env = append(env, who+"NAME="+name, who+"EMAIL="+email)
	}
	return env, byPeer
}

func captureAhead(ctx context.Context, path, branchName, baseRef string) (int, error) {
	root, err := primaryRootChecked(ctx, path)
	if err != nil {
		return 0, err
	}
	out, err := runBootstrapGit(ctx, root, "--no-replace-objects", "rev-list", "--count", "--end-of-options", baseRef+".."+branchName)
	if err != nil {
		return 0, err
	}
	ahead, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil || ahead < 0 {
		return 0, fmt.Errorf("invalid ahead count %q", out)
	}
	return ahead, nil
}

// BranchName is the canonical branch-name convention for a hired voice.
// Keeping it here means archival and creation address the same branch.
func BranchName(seat, engagementID string) string {
	return "hire/" + seat + "-" + engagementID
}

// Status reports whether path has uncommitted/untracked content, and how
// many commits its branch is ahead of baseRef — the two facts Destroy must
// check before touching anything.
type Status struct {
	Dirty        bool
	AheadOfBase  int
	StatusOutput string
}

func primaryRoot(ctx context.Context, anyPathInRepo string) string {
	root := anyPathInRepo
	if worktrees, err := run(ctx, anyPathInRepo, "git", "worktree", "list", "--porcelain"); err == nil {
		for _, line := range strings.Split(worktrees, "\n") {
			if first, ok := strings.CutPrefix(line, "worktree "); ok {
				root = first
				break
			}
		}
	}
	return root
}

// primaryRootChecked is the destructive-inspection path: failure cannot
// silently turn a primary HEAD comparison into a linked worktree comparison.
func primaryRootChecked(ctx context.Context, path string) (string, error) {
	out, err := run(ctx, path, "git", "worktree", "list", "--porcelain")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		if root, ok := strings.CutPrefix(line, "worktree "); ok && root != "" {
			return root, nil
		}
	}
	return "", fmt.Errorf("worktree: primary worktree missing from Git listing")
}

func Inspect(ctx context.Context, repoRoot, path, branchName, baseRef string) (Status, error) {
	if baseRef == "" {
		baseRef = "HEAD"
	}
	ctx, err := pinLane(ctx, repoRoot, path)
	if err != nil {
		return Status{}, err
	}
	out, err := authoritativeStatus(ctx, path)
	if err != nil {
		return Status{}, fmt.Errorf("worktree: status %s: %w", path, err)
	}
	dirty := strings.TrimSpace(out) != ""

	aheadDir, err := primaryRootChecked(ctx, path)
	if err != nil {
		return Status{Dirty: dirty, StatusOutput: out}, err
	}
	aheadOut, err := runPhysicalGit(ctx, aheadDir, "rev-list", "--count", "--end-of-options", baseRef+".."+branchName)
	if err != nil {
		return Status{Dirty: dirty, StatusOutput: out}, fmt.Errorf("worktree: compare %s against %s: %w", branchName, baseRef, err)
	}
	ahead, err := strconv.Atoi(strings.TrimSpace(aheadOut))
	if err != nil || ahead < 0 {
		return Status{Dirty: dirty, StatusOutput: out}, fmt.Errorf("worktree: invalid ahead count %q", aheadOut)
	}
	return Status{Dirty: dirty, AheadOfBase: ahead, StatusOutput: out}, nil
}

// Archive is preserve-before-destroy's "preserve" half: a git bundle of the
// branch (covers every commit, reachable regardless of whether the
// worktree survives) plus a tarball of the working tree AS IS (covers
// uncommitted and untracked content a bundle cannot). Both are written and
// their existence verified BEFORE this function returns success — Destroy
// requires this result, not a promise that it ran.
type Archive struct {
	BundlePath string
	TarPath    string
	// BundleSHA256 / TarSHA256 are the custody identity of the two files.
	// They are computed by reading each file back after it is written,
	// which is a STRICTLY STRONGER existence check than an os.Stat: a
	// bundle that merely stat's but cannot be read would otherwise pass.
	// Both are lowercase hex, matching the sha256 pattern every schema in
	// schemas/ uses.
	BundleSHA256 string
	TarSHA256    string
	// ContainedIn names the non-hire local branch whose tip (ContainedInOID)
	// already contained the archived branch tip, in which case no bundle is
	// written and BundlePath is empty. Otherwise the bundle is thin: it holds
	// only the commits no non-hire local branch has, so it verifies and
	// restores only into this repository.
	ContainedIn    string
	ContainedInOID string
	// ArchivedTip is the branch tip this archive preserves.
	ArchivedTip string
	// ManifestPath is the JSON record of what this archive holds.
	ManifestPath string
}

// ArchiveManifest is the on-disk record written beside every archive.
type ArchiveManifest struct {
	Branch         string  `json:"branch"`
	Tip            string  `json:"tip"`
	ContainedIn    *string `json:"contained_in"`
	ContainedInOID *string `json:"contained_in_oid"`
	Bundle         *string `json:"bundle"`
	BundleSHA256   *string `json:"bundle_sha256"`
	Thin           bool    `json:"thin"`
	Tar            string  `json:"tar"`
	TarSHA256      string  `json:"tar_sha256"`
}

// DirectNonHireBranches lists the local branches that can hold custody of a
// hire lane's commits: direct refs (not symbolic aliases) outside hire/*,
// optionally only those containing commit, as refname to OID pairs in order.
func DirectNonHireBranches(ctx context.Context, dir, commit string) ([][2]string, error) {
	args := []string{"for-each-ref", "--format=%(refname) %(objectname) %(symref)"}
	if commit != "" {
		args = append(args, "--contains", commit)
	}
	out, err := runPhysicalGit(ctx, dir, append(args, "refs/heads/")...)
	if err != nil {
		return nil, err
	}
	var refs [][2]string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && !strings.HasPrefix(fields[0], "refs/heads/hire/") {
			refs = append(refs, [2]string{fields[0], fields[1]})
		}
	}
	return refs, nil
}

func archiveContainingBranch(ctx context.Context, dir, tip string) (string, string, error) {
	refs, err := DirectNonHireBranches(ctx, dir, tip)
	if err != nil || len(refs) == 0 {
		return "", "", err
	}
	return refs[0][0], refs[0][1], nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func reserveArchive(root, id string, now time.Time) (string, error) {
	for ; ; now = now.Add(time.Nanosecond) {
		stem := filepath.Join(root, id+"-"+now.UTC().Format("20060102T150405.000000000Z"))
		if err := os.Mkdir(stem+".partial", 0o700); os.IsExist(err) {
			continue
		} else if err != nil {
			return "", err
		}
		_, err := os.Lstat(stem + ".manifest.json")
		if os.IsNotExist(err) {
			return stem, nil
		}
		if removeErr := os.Remove(stem + ".partial"); removeErr != nil {
			return "", removeErr
		}
		if err != nil {
			return "", err
		}
	}
}

// DoIn writes preservation artifacts under archiveRoot. A relative archiveRoot
// is resolved once against repoRoot before git bundle runs, so the bundle
// and the tarball (written in-process, writeTarball) land in the same place.
func DoIn(ctx context.Context, repoRoot, path, branchName, archiveRoot, engagementID string) (Archive, error) {
	absRepoRoot, err := filepath.Abs(repoRoot)
	if err != nil {
		return Archive{}, fmt.Errorf("worktree: resolve repo root %s: %w", repoRoot, err)
	}
	absArchiveRoot := archiveRoot
	if !filepath.IsAbs(absArchiveRoot) {
		absArchiveRoot = filepath.Join(absRepoRoot, absArchiveRoot)
	}
	if err := stateroot.MkdirAll(absArchiveRoot, 0o755); err != nil {
		return Archive{}, fmt.Errorf("worktree: mkdir archive root %s: %w", absArchiveRoot, err)
	}
	stem, err := reserveArchive(absArchiveRoot, engagementID, time.Now())
	if err != nil {
		return Archive{}, fmt.Errorf("worktree: reserve archive: %w", err)
	}
	defer os.Remove(stem + ".partial")
	bundlePath, tarPath := stem+".bundle", stem+".tar.gz"

	if ctx, err = pinLane(ctx, absRepoRoot, path); err != nil {
		return Archive{}, err
	}
	branchRef := "refs/heads/" + strings.TrimPrefix(branchName, "refs/heads/")
	tipOut, err := runPhysicalGit(ctx, path, "rev-parse", "--verify", branchRef+"^{commit}")
	if err != nil {
		return Archive{}, fmt.Errorf("worktree: read %s before archiving: %w", branchRef, err)
	}
	tip := strings.TrimSpace(tipOut)
	containedIn, containedOID, err := archiveContainingBranch(ctx, path, tip)
	if err != nil {
		return Archive{}, fmt.Errorf("worktree: find a branch containing %s: %w", tip, err)
	}
	bundleSHA := ""
	if containedIn == "" {
		bases, err := DirectNonHireBranches(ctx, path, "")
		if err != nil {
			return Archive{}, fmt.Errorf("worktree: list custody branches: %w", err)
		}
		revs := []string{"bundle", "create", bundlePath, branchRef}
		for _, base := range bases {
			revs = append(revs, "^"+base[1])
		}
		if _, err := runPhysicalGit(ctx, path, revs...); err != nil {
			if !strings.Contains(err.Error(), "empty bundle") {
				return Archive{}, fmt.Errorf("worktree: bundle create for %s: %w", branchName, err)
			}
			if containedIn, containedOID, err = archiveContainingBranch(ctx, path, tip); err != nil || containedIn == "" {
				return Archive{}, fmt.Errorf("worktree: %s has no unique commits but no branch contains %s", branchRef, tip)
			}
		}
	}
	if containedIn != "" {
		bundlePath = ""
	} else {
		if _, err := runPhysicalGit(ctx, path, "bundle", "verify", "--quiet", bundlePath); err != nil {
			return Archive{}, fmt.Errorf("worktree: bundle %s does not verify against this repository: %w", bundlePath, err)
		}
		heads, err := runPhysicalGit(ctx, path, "bundle", "list-heads", bundlePath, branchRef)
		if err != nil || strings.TrimSpace(heads) != tip+" "+branchRef {
			return Archive{}, fmt.Errorf("worktree: bundle %s does not hold %s at %s", bundlePath, branchRef, tip)
		}
		if bundleSHA, err = fileSHA256(bundlePath); err != nil {
			return Archive{}, fmt.Errorf("worktree: bundle %s did not verify after create: %w", bundlePath, err)
		}
	}

	stagedTar := filepath.Join(stem+".partial", "worktree")
	defer os.Remove(stagedTar)
	if err := writeTarball(ctx, stagedTar, path); err != nil {
		return Archive{}, fmt.Errorf("worktree: tar %s: %w", path, err)
	}
	tarSHA, err := fileSHA256(stagedTar)
	if err != nil {
		return Archive{}, fmt.Errorf("worktree: tarball %s did not verify after create: %w", tarPath, err)
	}
	if err := fsutil.RenameReplace(stagedTar, tarPath); err != nil {
		return Archive{}, fmt.Errorf("worktree: publish tarball %s: %w", tarPath, err)
	}

	archive := Archive{
		BundlePath:     bundlePath,
		TarPath:        tarPath,
		BundleSHA256:   bundleSHA,
		TarSHA256:      tarSHA,
		ContainedIn:    containedIn,
		ContainedInOID: containedOID,
		ArchivedTip:    tip,
		ManifestPath:   stem + ".manifest.json",
	}
	manifest := ArchiveManifest{Branch: branchRef, Tip: tip, Tar: tarPath, TarSHA256: tarSHA, Thin: bundlePath != ""}
	if containedIn != "" {
		manifest.ContainedIn, manifest.ContainedInOID = &containedIn, &containedOID
	} else {
		manifest.Bundle, manifest.BundleSHA256 = &bundlePath, &bundleSHA
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return Archive{}, err
	}
	if err := fsutil.WriteFile(archive.ManifestPath, append(data, '\n'), 0o600); err != nil {
		return Archive{}, fmt.Errorf("worktree: write archive manifest: %w", err)
	}
	return archive, nil
}

func archiveContainmentHolds(ctx context.Context, dir string, archive Archive, tip string) error {
	if archive.ContainedIn == "" || archive.ContainedInOID == "" {
		return fmt.Errorf("worktree: archive has neither a bundle nor a containing branch")
	}
	current, err := runPhysicalGit(ctx, dir, "rev-parse", "--verify", archive.ContainedIn+"^{commit}")
	if err != nil || strings.TrimSpace(current) != archive.ContainedInOID {
		return fmt.Errorf("worktree: %s moved since archiving; the archive no longer proves custody", archive.ContainedIn)
	}
	if _, err := runPhysicalGit(ctx, dir, "merge-base", "--is-ancestor", tip, archive.ContainedInOID); err != nil {
		return fmt.Errorf("worktree: %s does not contain %s", archive.ContainedIn, tip)
	}
	return nil
}

// RemoveOptions gates Remove's checkout-only removal. Force and Locked are
// deliberately separate approvals rather than one combined bool: a dirty
// worktree and a locked worktree are different hazards (uncommitted content
// vs. another process's claim on the checkout), and a caller should have to
// say which one it is overriding.
type RemoveOptions struct {
	// Force allows removing a worktree with uncommitted/untracked content.
	// Maps to a single `git worktree remove --force`.
	Force bool
	// Locked allows removing a worktree git has locked (`git worktree
	// lock`). git refuses a locked worktree unless --force is given TWICE;
	// Remove requires this explicit opt-in rather than either silently
	// retrying with double-force on any failure, or leaving the caller to
	// pass some raw force-count — a lock is a distinct signal (something
	// else may still be using this checkout) worth a name of its own:
	// "ask for it explicitly" over "silently blow through it", for the
	// same reason the package doc comment's irreversibility design holds —
	// a removal this irreversible-adjacent should never happen as a side
	// effect of an unrelated flag.
	Locked bool
}

// ErrLocked is returned when path is a locked worktree and opts.Locked was
// not set. Wrapping git's own failure in a sentinel lets a caller branch on
// "this needs the Locked opt" instead of string-matching git's stderr.
var ErrLocked = fmt.Errorf("worktree: path is locked; pass RemoveOptions{Locked: true} to override")

func resolvePath(p string) string {
	if resolved, err := seatfile.RealPath(p); err == nil {
		return resolved
	}
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}

func worktreeIsLocked(ctx context.Context, dir, path string) bool {
	resolvedPath := resolvePath(path)
	out, err := run(ctx, dir, "git", "worktree", "list", "--porcelain")
	if err != nil {
		return false
	}
	inEntry := false
	for _, line := range strings.Split(out, "\n") {
		if wt, ok := strings.CutPrefix(line, "worktree "); ok {
			inEntry = resolvePath(wt) == resolvedPath
			continue
		}
		if line == "" {
			inEntry = false
			continue
		}
		if inEntry && (line == "locked" || strings.HasPrefix(line, "locked ")) {
			return true
		}
	}
	return false
}

// Remove removes ONLY the worktree checkout at path — never the branch,
// which is the one thing Destroy does that this function must not: hire's
// KILL --remove-worktrees needs to reclaim a voice's disk usage without
// destroying the branch ref HARVEST reads afterward (the "commits survive
// worktree removal" invariant — see removeVoiceWorktree's doc comment in
// hire_parent.go for the full account of why Destroy was wrong for that
// call site).
//
// Like Destroy, it resolves the repository's primary root from path
// itself — never trust repoRoot as-passed, since a caller's cwd may
// already be inside a linked worktree — rather than from the repoRoot
// argument, which is accepted only for signature symmetry with
// Destroy/DoIn.
//
// It is idempotent: a path that no longer exists is a silent success, not
// an error — but "gone" here means gone from git's own bookkeeping too.
// If path was removed out from under git (rm -rf rather than `worktree
// remove`), git still carries a stale registration under
// `.git/worktrees/<id>` that marks the branch checked out there; left in
// place, that stale entry gets a later `worktree add` of the SAME branch
// refused even though the directory itself is long gone. So the
// already-gone case runs `git worktree prune` (from the primary root,
// resolved via repoRoot since path no longer exists to resolve from)
// before returning, which is also the one job repoRoot itself has here.
// `prune` is repo-global — it is not scoped to path — but that is safe: git
// holds a `locked` file in a worktree's admin dir for the duration of
// `worktree add`'s own init, and `prune` skips locked entries outright, so
// this can never reap a worktree that is concurrently being created.
func Remove(ctx context.Context, repoRoot, path string, opts RemoveOptions) error {
	defer Forget(path)
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			pruneRoot := primaryRoot(ctx, repoRoot)
			if _, perr := run(ctx, pruneRoot, "git", "worktree", "prune"); perr != nil {
				return fmt.Errorf("worktree: prune stale registration for already-gone %s: %w", path, perr)
			}
			return nil
		}
		return fmt.Errorf("worktree: stat %s: %w", path, err)
	}

	ctx, err := pinLane(ctx, repoRoot, path)
	if err != nil {
		return err
	}
	root := primaryRoot(ctx, path)

	if !opts.Locked && worktreeIsLocked(ctx, root, path) {
		return ErrLocked
	}

	args := []string{"worktree", "remove"}
	switch {
	case opts.Locked:
		args = append(args, "--force", "--force")
	case opts.Force:
		args = append(args, "--force")
	}
	args = append(args, path)

	if !opts.Force && !opts.Locked {
		if err := refuseJunctions(ctx, path); err != nil {
			return fmt.Errorf("worktree: remove %s: %w", path, err)
		}
	}
	err = WithoutJunctions(path, func() error {
		_, err := run(ctx, root, "git", args...)
		return err
	})
	if err != nil {
		if !opts.Locked && strings.Contains(err.Error(), "locked working tree") {
			return fmt.Errorf("%w: %s", ErrLocked, err)
		}
		return fmt.Errorf("worktree: remove %s: %w", path, err)
	}
	return nil
}

// DestroyOptions gates the one irreversible act this package exposes.
type DestroyOptions struct {
	// Landing is an exact-tree proof supplied only by the product reaper.
	// Other callers retain the explicit destructive gate for unmerged work.
	Landing *LandingProof
	// Archive must be a result already returned (and its paths already
	// os.Stat-verified by the caller) from Do — Destroy re-verifies it
	// again itself so a caller cannot bypass preservation by constructing
	// a zero-value Archive.
	Archive Archive
	// Destructive must be true to remove a dirty worktree or delete a
	// branch carrying unmerged commits. A clean worktree on an
	// already-merged branch does not need it.
	Destructive bool
	// Actor is the human-attributable identity approving a destructive
	// removal — recorded by the caller as an event; required (non-empty)
	// whenever Destructive is true.
	Actor string
}

// ErrNeedsDestructive is returned when Destroy would remove dirty content
// or an unmerged branch without Destructive+Actor set.
var ErrNeedsDestructive = fmt.Errorf("worktree: refusing to remove dirty/unmerged content without --destructive and an actor (O3)")

// Destroy removes the worktree and deletes its branch — the ONLY function
// in this package permitted to do either. It never swallows an error: any
// failure from git is returned, not logged-and-continued.
func Destroy(ctx context.Context, repoRoot, path, branchName, baseRef string, opts DestroyOptions) error {
	defer Forget(path)
	if opts.Archive.TarPath == "" || (opts.Archive.BundlePath == "" && opts.Archive.ContainedIn == "") {
		return fmt.Errorf("worktree: Destroy called with no Archive result — preserve before destroy is not optional")
	}
	ctx, err := pinLane(ctx, repoRoot, path)
	if err != nil {
		return err
	}
	if opts.Archive.BundlePath == "" && opts.Landing == nil {
		tip, err := runPhysicalGit(ctx, path, "rev-parse", "--verify", "refs/heads/"+branchName+"^{commit}")
		if err != nil {
			return fmt.Errorf("worktree: read %s before destroy: %w", branchName, err)
		}
		if err := archiveContainmentHolds(ctx, path, opts.Archive, strings.TrimSpace(tip)); err != nil {
			return err
		}
	} else if opts.Archive.BundlePath != "" {
		if _, err := os.Stat(opts.Archive.BundlePath); err != nil {
			return fmt.Errorf("worktree: archive bundle %s does not exist, refusing to destroy: %w", opts.Archive.BundlePath, err)
		}
	}
	if _, err := os.Stat(opts.Archive.TarPath); err != nil {
		return fmt.Errorf("worktree: archive tarball %s does not exist, refusing to destroy: %w", opts.Archive.TarPath, err)
	}

	st, err := Inspect(ctx, repoRoot, path, branchName, baseRef)
	if err != nil {
		return fmt.Errorf("worktree: inspect before destroy: %w", err)
	}
	if opts.Landing != nil {
		if st.Dirty {
			return ErrNeedsDestructive
		}
		return destroyLanded(ctx, path, branchName, baseRef, opts.Archive, opts.Landing, func(lockedCtx context.Context, root string) error {
			if err := refuseJunctions(lockedCtx, path); err != nil {
				return err
			}
			return WithoutJunctions(path, func() error {
				_, err := run(lockedCtx, root, "git", "worktree", "remove", path)
				return err
			})
		})
	}
	needsDestructive := st.Dirty || st.AheadOfBase > 0
	if needsDestructive && (!opts.Destructive || opts.Actor == "") {
		return ErrNeedsDestructive
	}

	root := primaryRoot(ctx, path)

	removeArgs := []string{"worktree", "remove"}
	if needsDestructive {
		removeArgs = append(removeArgs, "--force")
	}
	removeArgs = append(removeArgs, path)
	if err := WithoutJunctions(path, func() error {
		_, err := run(ctx, root, "git", removeArgs...)
		return err
	}); err != nil {
		return fmt.Errorf("worktree: remove %s: %w", path, err)
	}
	if _, err := run(ctx, root, "git", "branch", "-d", branchName); err != nil {
		if !needsDestructive {
			return fmt.Errorf("worktree: delete branch %s: %w", branchName, err)
		}
		if _, err := run(ctx, root, "git", "branch", "-D", branchName); err != nil {
			return fmt.Errorf("worktree: force-delete branch %s: %w", branchName, err)
		}
	}
	return nil
}

// VerifyArchiveManifest parses an archive manifest and checks that what it
// claims still holds: the tarball's hash, and either the bundle's hash, its
// archived head and its prerequisites in this repository, or a direct
// non-hire branch that still contains the archived tip.
func VerifyArchiveManifest(ctx context.Context, dir, manifestPath string) (*ArchiveManifest, error) {
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, err
	}
	var m ArchiveManifest
	if err := json.Unmarshal(data, &m); err != nil || m.Tip == "" || m.Branch == "" || m.Tar == "" {
		return nil, fmt.Errorf("worktree: archive manifest %s is incomplete", manifestPath)
	}
	if sha, err := fileSHA256(m.Tar); err != nil || sha != m.TarSHA256 {
		return nil, fmt.Errorf("worktree: archive tarball %s does not match its manifest", m.Tar)
	}
	if m.Bundle != nil {
		if sha, err := fileSHA256(*m.Bundle); err != nil || m.BundleSHA256 == nil || sha != *m.BundleSHA256 {
			return nil, fmt.Errorf("worktree: archive bundle %s does not match its manifest", *m.Bundle)
		}
		if _, err := runPhysicalGit(ctx, dir, "bundle", "verify", "--quiet", *m.Bundle); err != nil {
			return nil, fmt.Errorf("worktree: archive bundle %s no longer verifies: %w", *m.Bundle, err)
		}
		heads, err := runPhysicalGit(ctx, dir, "bundle", "list-heads", *m.Bundle, m.Branch)
		if err != nil || strings.TrimSpace(heads) != m.Tip+" "+m.Branch {
			return nil, fmt.Errorf("worktree: archive bundle %s does not hold %s", *m.Bundle, m.Tip)
		}
		return &m, nil
	}
	if m.ContainedIn == nil {
		return nil, fmt.Errorf("worktree: archive manifest %s has neither a bundle nor a containing branch", manifestPath)
	}
	refs, err := DirectNonHireBranches(ctx, dir, m.Tip)
	if err != nil {
		return nil, err
	}
	for _, ref := range refs {
		if ref[0] == *m.ContainedIn {
			return &m, nil
		}
	}
	return nil, fmt.Errorf("worktree: %s no longer contains %s", *m.ContainedIn, m.Tip)
}

var pinCheckHook func(index int)

// BundlePrerequisitePins returns, for a thin bundle, the direct non-hire
// branches that keep every prerequisite commit reachable, each with the OID
// taken from one ref snapshot; containment is computed against those OIDs,
// so a deletion transaction that verifies exactly these pairs holds every
// prerequisite. A prerequisite no snapshotted branch holds is an error.
func BundlePrerequisitePins(ctx context.Context, dir, bundlePath string) ([][2]string, error) {
	data, err := os.ReadFile(bundlePath)
	if err != nil {
		return nil, err
	}
	header, _, ok := strings.Cut(string(data), "\n\n")
	if !ok {
		return nil, fmt.Errorf("worktree: bundle %s has no readable header", bundlePath)
	}
	snapshot, err := DirectNonHireBranches(ctx, dir, "")
	if err != nil {
		return nil, err
	}
	var pins [][2]string
	pinned := map[string]bool{}
	index := 0
	for _, line := range strings.Split(header, "\n") {
		if !strings.HasPrefix(line, "-") {
			continue
		}
		fields := strings.Fields(strings.TrimPrefix(line, "-"))
		if len(fields) == 0 {
			continue
		}
		if pinCheckHook != nil {
			pinCheckHook(index)
		}
		index++
		held := false
		for _, ref := range snapshot {
			if _, err := runPhysicalGit(ctx, dir, "merge-base", "--is-ancestor", fields[0], ref[1]); err == nil {
				if !pinned[ref[0]] {
					pinned[ref[0]] = true
					pins = append(pins, ref)
				}
				held = true
				break
			}
		}
		if !held {
			return nil, fmt.Errorf("worktree: no direct non-hire branch holds the bundle's prerequisite %s", fields[0])
		}
	}
	return pins, nil
}

// UnsafeHistory refuses pruning in a repository whose commit graph Git may
// rewrite on read: one with an info/grafts file, or a shallow clone.
func UnsafeHistory(ctx context.Context, dir string) error {
	grafts, err := run(ctx, dir, "git", "rev-parse", "--path-format=absolute", "--git-path", "info/grafts")
	if err != nil {
		return err
	}
	if _, err := os.Stat(strings.TrimSpace(grafts)); err == nil {
		return fmt.Errorf("worktree: %s exists; refusing to prune a repository whose history grafts can rewrite", strings.TrimSpace(grafts))
	}
	shallow, err := runPhysicalGit(ctx, dir, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return err
	}
	if strings.TrimSpace(shallow) == "true" {
		return fmt.Errorf("this repository is a shallow clone, so peer can't check that finished work is saved elsewhere; run git fetch --unshallow, then try again")
	}
	return nil
}
