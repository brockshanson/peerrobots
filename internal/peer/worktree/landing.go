package worktree

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
)

// LandingProof binds a conservative content proof to immutable objects and the
// refs that named them. Its fields are private: a caller cannot authorize a
// branch deletion by asserting that some patch looked equivalent.
type LandingProof struct {
	path, branch, branchRef, branchOID string
	base, baseOID, baseRef, baseRefOID string
	baseHead                           string
}

// ProveLanded requires every path changed since the unique fork to have the
// exact lane object and mode in the target. Raw tree objects avoid merge drivers,
// attributes and patch-id's whitespace equivalence. Uncertainty is a refusal.
func ProveLanded(ctx context.Context, repoRoot, path, branch, base string) (*LandingProof, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if base == "" {
		base = "HEAD"
	}
	ctx, err := pinLane(ctx, repoRoot, path)
	if err != nil {
		return nil, err
	}
	root, err := primaryRootChecked(ctx, path)
	if err != nil {
		return nil, err
	}
	oid := func(dir, ref string) (string, error) {
		out, err := runPhysicalGit(ctx, dir, "rev-parse", "--verify", "--end-of-options", ref)
		return strings.TrimSpace(out), err
	}
	branchRef := "refs/heads/" + branch
	if _, err := runPhysicalGit(ctx, root, "check-ref-format", branchRef); err != nil {
		return nil, err
	}
	branchSymbolic, err := symbolicName(ctx, root, branchRef)
	if err != nil {
		return nil, err
	}
	if branchSymbolic != "" {
		return nil, fmt.Errorf("worktree: symbolic lane ref is not a landing proof")
	}
	lane, err := oid(root, branchRef+"^{commit}")
	if err != nil {
		return nil, err
	}
	rawBase, err := oid(root, base)
	if err != nil {
		return nil, err
	}
	target, err := oid(root, rawBase+"^{commit}")
	if err != nil {
		return nil, err
	}
	name, err := runPhysicalGit(ctx, root, "rev-parse", "--symbolic-full-name", "--verify", "--end-of-options", base)
	if err != nil {
		return nil, err
	}
	name = strings.TrimSpace(name)
	baseHead := ""
	if base == "HEAD" {
		name = "HEAD"
		baseHead, err = symbolicName(ctx, root, "HEAD")
		if err != nil {
			return nil, err
		}
	} else if name == "" {
		// An object ID is immutable. An expression like main~1 is not a ref we
		// can hold while deleting, so retain the work rather than infer custody.
		if !isObjectPrefix(base, rawBase) {
			return nil, fmt.Errorf("worktree: base expression %q cannot be locked", base)
		}
	} else if !strings.HasPrefix(name, "refs/") {
		return nil, fmt.Errorf("worktree: unsupported base ref %q", name)
	}
	head, err := oid(path, "HEAD")
	if err != nil {
		return nil, err
	}
	sym, err := runPhysicalGit(ctx, path, "symbolic-ref", "-q", "HEAD")
	if err != nil || strings.TrimSpace(sym) != branchRef || head != lane {
		return nil, fmt.Errorf("worktree: lane HEAD does not match proved branch")
	}
	forks, err := runPhysicalGit(ctx, root, "merge-base", "--all", target, lane)
	if err != nil {
		return nil, err
	}
	fork := strings.Fields(forks)
	if len(fork) != 1 {
		return nil, fmt.Errorf("worktree: ambiguous fork points")
	}
	forkTree, err := landingTree(ctx, root, fork[0])
	if err != nil {
		return nil, err
	}
	laneTree, err := landingTree(ctx, root, lane)
	if err != nil {
		return nil, err
	}
	targetTree, err := landingTree(ctx, root, target)
	if err != nil {
		return nil, err
	}
	paths := make(map[string]bool)
	for path := range forkTree {
		paths[path] = true
	}
	for path := range laneTree {
		paths[path] = true
	}
	for path := range paths {
		before, beforeOK := forkTree[path]
		after, afterOK := laneTree[path]
		if beforeOK == afterOK && before == after {
			continue
		}
		landed, landedOK := targetTree[path]
		if afterOK != landedOK || after != landed {
			return nil, fmt.Errorf("worktree: lane net change is not already in target tree: %q", path)
		}
	}
	return &LandingProof{path: path, branch: branch, branchRef: branchRef, branchOID: lane, base: base, baseOID: target, baseRef: name, baseRefOID: rawBase, baseHead: baseHead}, nil
}

// NUL records and the first tab preserve arbitrary Git path bytes. Recursive
// leaf entries include blobs, symlinks and gitlinks; absence represents deletion.
func landingTree(ctx context.Context, root, ref string) (map[string]string, error) {
	out, err := runPhysicalGit(ctx, root, "ls-tree", "-r", "-z", "--full-tree", ref)
	if err != nil {
		return nil, err
	}
	entries := make(map[string]string)
	for out != "" {
		record, rest, ok := strings.Cut(out, "\x00")
		if !ok {
			return nil, fmt.Errorf("worktree: unterminated tree entry")
		}
		meta, path, ok := strings.Cut(record, "\t")
		if !ok || path == "" || len(strings.Fields(meta)) != 3 {
			return nil, fmt.Errorf("worktree: invalid tree entry")
		}
		if _, exists := entries[path]; exists {
			return nil, fmt.Errorf("worktree: duplicate tree entry")
		}
		entries[path] = meta
		out = rest
	}
	return entries, nil
}

// Exit 1 means an ordinary direct ref; other Git failures are uncertainty.
func symbolicName(ctx context.Context, dir, ref string) (string, error) {
	out, err := runPhysicalGit(ctx, dir, "symbolic-ref", "-q", ref)
	if err == nil {
		return strings.TrimSpace(out), nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return "", nil
	}
	return "", err
}

func isObjectPrefix(input, full string) bool {
	if len(input) < 4 || !strings.HasPrefix(full, input) {
		return false
	}
	for _, c := range input {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func destroyLanded(ctx context.Context, path, branch, base string, archive Archive, p *LandingProof, remove func(context.Context, string) error) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if base == "" {
		base = "HEAD"
	}
	if p.path != path || p.branch != branch || p.base != base {
		return fmt.Errorf("worktree: landing proof belongs to different inputs")
	}
	root, err := primaryRootChecked(ctx, path)
	if err != nil {
		return err
	}
	// Git's ref transaction holds primary HEAD when it verifies HEAD, but
	// does not hold the linked worktree's HEAD. Reserve that exact lock too.
	lockName, err := runPhysicalGit(ctx, path, "rev-parse", "--git-path", "HEAD.lock")
	if err != nil {
		return err
	}
	lockPath := strings.TrimSpace(lockName)
	if !filepath.IsAbs(lockPath) {
		lockPath = filepath.Join(path, lockPath)
	}
	lock, err := os.OpenFile(lockPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("worktree: reserve lane HEAD: %w", err)
	}
	owned, err := lock.Stat()
	if err != nil {
		lock.Close()
		return err
	}
	// Reservation is the owned pathname; closing permits Windows directory removal.
	closeErr := lock.Close()
	defer func() {
		if current, err := os.Stat(lockPath); err == nil && os.SameFile(owned, current) {
			_ = os.Remove(lockPath)
		}
	}()
	if closeErr != nil {
		return closeErr
	}
	head, err := runPhysicalGit(ctx, path, "rev-parse", "--verify", "HEAD")
	if err != nil || strings.TrimSpace(head) != p.branchOID {
		return fmt.Errorf("worktree: lane HEAD changed after landing proof")
	}
	sym, err := runPhysicalGit(ctx, path, "symbolic-ref", "-q", "HEAD")
	if err != nil || strings.TrimSpace(sym) != p.branchRef {
		return fmt.Errorf("worktree: lane HEAD ref changed after landing proof")
	}
	if archive.TarSHA256 == "" || (archive.BundlePath != "" && archive.BundleSHA256 == "") {
		return fmt.Errorf("worktree: landing cleanup requires archive custody hashes")
	}
	artifacts := []struct{ path, sha string }{{archive.TarPath, archive.TarSHA256}}
	if archive.BundlePath != "" {
		artifacts = append(artifacts, struct{ path, sha string }{archive.BundlePath, archive.BundleSHA256})
	}
	for _, artifact := range artifacts {
		sha, err := fileSHA256(artifact.path)
		if err != nil || sha != artifact.sha {
			return fmt.Errorf("worktree: landing archive custody changed: %s", artifact.path)
		}
	}
	if archive.BundlePath == "" {
		if archive.ContainedIn == "" || archive.ContainedInOID == "" {
			return fmt.Errorf("worktree: archive has neither a bundle nor a containing branch")
		}
		if _, err := runPhysicalGit(ctx, root, "merge-base", "--is-ancestor", p.branchOID, archive.ContainedInOID); err != nil {
			return fmt.Errorf("worktree: %s at %s does not contain the proved branch tip", archive.ContainedIn, archive.ContainedInOID)
		}
	} else if archived, err := runPhysicalGit(ctx, root, "bundle", "list-heads", archive.BundlePath, p.branchRef); err != nil || strings.TrimSpace(archived) != p.branchOID+" "+p.branchRef {
		return fmt.Errorf("worktree: archive does not contain proved branch tip")
	}
	cmd := exec.CommandContext(ctx, "git", "--no-replace-objects", "-c", seatfile.NoHooks, "update-ref", "--stdin")
	cmd.Dir = root
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	// EOF lets Git abort a prepared transaction and release its own locks.
	// Killing it immediately on cancellation would strand those locks.
	cmd.Cancel = func() error { _ = stdin.Close(); return nil }
	cmd.WaitDelay = time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return err
	}
	var diagnostic bytes.Buffer
	cmd.Stderr = &diagnostic
	if err := cmd.Start(); err != nil {
		stdin.Close()
		return err
	}
	waited := false
	defer func() {
		if !waited {
			_, _ = io.WriteString(stdin, "abort\n")
			_ = stdin.Close()
			_ = cmd.Wait()
		}
	}()
	reader := bufio.NewReader(stdout)
	finishError := func(stage string, cause error) error {
		_ = stdin.Close()
		waitErr := cmd.Wait()
		waited = true
		return fmt.Errorf("worktree: landing ref %s: %v (%v): %s", stage, cause, waitErr, strings.TrimSpace(diagnostic.String()))
	}
	protocol := "start\ndelete " + p.branchRef + " " + p.branchOID + "\n"
	if p.baseRef != "" {
		protocol += "verify " + p.baseRef + " " + p.baseRefOID + "\n"
	}
	if archive.BundlePath == "" {
		sameAsBase := archive.ContainedIn == p.baseRef || (p.baseRef == "HEAD" && archive.ContainedIn == p.baseHead)
		if !sameAsBase {
			protocol += "verify " + archive.ContainedIn + " " + archive.ContainedInOID + "\n"
		} else if archive.ContainedInOID != p.baseRefOID {
			return finishError("prepare", fmt.Errorf("%s moved between the archive and the landing proof", archive.ContainedIn))
		}
	}
	if archive.BundlePath != "" {
		pins, err := BundlePrerequisitePins(ctx, root, archive.BundlePath)
		if err != nil {
			return finishError("prepare", err)
		}
		if landedPinnedHook != nil {
			landedPinnedHook()
		}
		for _, pin := range pins {
			if pin[0] == p.baseRef || (p.baseRef == "HEAD" && pin[0] == p.baseHead) {
				if pin[1] != p.baseRefOID {
					return finishError("prepare", fmt.Errorf("%s moved between the landing proof and the prerequisite snapshot", pin[0]))
				}
				continue
			}
			protocol += "verify " + pin[0] + " " + pin[1] + "\n"
		}
	}
	protocol += "prepare\n"
	if _, err := io.WriteString(stdin, protocol); err != nil {
		return finishError("prepare", err)
	}
	for _, want := range []string{"start: ok\n", "prepare: ok\n"} {
		line, err := reader.ReadString('\n')
		if err != nil || line != want {
			return finishError("prepare", fmt.Errorf("ack=%q error=%v", line, err))
		}
	}
	if p.baseRef == "HEAD" {
		sym, err := symbolicName(ctx, root, "HEAD")
		if err != nil || sym != p.baseHead {
			return fmt.Errorf("worktree: base HEAD ref changed after landing proof")
		}
	}
	// A checkout racing our HEAD lock may already have changed index/files
	// before Git refused its HEAD update. Never force removal past that dirt.
	status, err := authoritativeStatus(ctx, path)
	if err != nil || strings.TrimSpace(status) != "" {
		return fmt.Errorf("worktree: lane became dirty before landing cleanup")
	}
	if err := remove(ctx, root); err != nil {
		return fmt.Errorf("worktree: remove proved landed worktree: %w", err)
	}
	if _, err := io.WriteString(stdin, "commit\n"); err != nil {
		return finishError("commit", err)
	}
	line, err := reader.ReadString('\n')
	if err != nil || line != "commit: ok\n" {
		return finishError("commit", fmt.Errorf("ack=%q error=%v", line, err))
	}
	_ = stdin.Close()
	err = cmd.Wait()
	waited = true
	if err != nil {
		return fmt.Errorf("worktree: landing ref commit: %w", err)
	}
	return nil
}

// Index flags can hide local content from status, so they are refused, except on
// a file that a sparse checkout leaves out. A nested repository always counts as
// dirt: asking it would run programs its config names.
func authoritativeStatus(ctx context.Context, path string) (string, error) {
	out, err := runPhysicalGit(ctx, path, "-c", "core.untrackedCache=false", "ls-files", "-v", "-z")
	if err != nil {
		return "", err
	}
	sparse, _ := runPhysicalGit(ctx, path, "config", "--type=bool", "core.sparseCheckout")
	for out != "" {
		record, rest, ok := strings.Cut(out, "\x00")
		if !ok || len(record) < 3 || record[1] != ' ' {
			return "", fmt.Errorf("worktree: invalid index entry")
		}
		_, statErr := os.Lstat(filepath.Join(path, filepath.FromSlash(record[2:])))
		leftOut := strings.TrimSpace(sparse) == "true" && capturePathMissing(statErr)
		if record[0] == 'S' && !leftOut || record[0] >= 'a' && record[0] <= 'z' {
			return "", fmt.Errorf("worktree: index flags may hide local content")
		}
		out = rest
	}
	status, err := runPhysicalGit(ctx, path, "--no-optional-locks", "-c", "core.untrackedCache=false", "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return "", err
	}
	nested, err := nestedRepositories(ctx, path)
	if err != nil {
		return "", err
	}
	for _, rel := range nested {
		status = strings.Replace(status, "?? "+rel+"/\n", "", 1)
		status += fmt.Sprintf("?? %s/ (a Git repository of its own; move everything out of it, .git included, and leave the folder empty)\n", rel)
	}
	return status, nil
}

// RefuseHiddenOrDirty is the final removal gate destroyLanded applies: it
// refuses index flags that can hide tracked bytes and any tracked or
// untracked change. Ignored files are not dirt.
func RefuseHiddenOrDirty(ctx context.Context, repoRoot, path string) error {
	ctx, err := pinLane(ctx, repoRoot, path)
	if err != nil {
		return err
	}
	status, err := authoritativeStatus(ctx, path)
	if err != nil {
		return err
	}
	if strings.TrimSpace(status) != "" {
		return fmt.Errorf("worktree: %s has local changes: %q", path, strings.TrimSpace(status))
	}
	return nil
}

var landedPinnedHook func()
