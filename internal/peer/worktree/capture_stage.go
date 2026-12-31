package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/peerrobots/peerrobots/internal/peer/standin"
)

type captureStageMode uint8

const (
	captureStageAuto captureStageMode = iota
	captureStageBaseAttributes
	captureStageSelectiveFallback
)

type captureAttrSourceKey struct{}

type captureGitVersionKey struct{}

func withCaptureAttrSource(ctx context.Context, baseCommit string) context.Context {
	return context.WithValue(ctx, captureAttrSourceKey{}, baseCommit)
}

func withCaptureGitVersion(ctx context.Context, version string) context.Context {
	return context.WithValue(ctx, captureGitVersionKey{}, version)
}

func resolveCaptureBase(ctx context.Context, repoRoot, baseRef string) (string, error) {
	out, err := runBootstrapGit(ctx, repoRoot, "rev-parse", "--verify", "--end-of-options", baseRef+"^{commit}")
	if err != nil {
		return "", err
	}
	commit := strings.TrimSpace(out)
	if len(commit) < 40 {
		return "", fmt.Errorf("resolved base commit %q is not an object id", commit)
	}
	return commit, nil
}

// ResolveRef resolves ref to its full commit SHA from repoRoot, same bootstrap git as resolveCaptureBase.
func ResolveRef(ctx context.Context, repoRoot, ref string) (string, error) {
	return resolveCaptureBase(ctx, repoRoot, ref)
}

// LocalBranch returns the full refs/heads/ name ref denotes, following HEAD to
// its branch, or "" when ref is a commit, a tag, or a detached HEAD.
func LocalBranch(ctx context.Context, repoRoot, ref string) string {
	out, err := runBootstrapGit(ctx, repoRoot, "rev-parse", "--symbolic-full-name", "--verify", "--end-of-options", ref)
	if name := strings.TrimSpace(out); err == nil && strings.HasPrefix(name, "refs/heads/") {
		return name
	}
	return ""
}

// DiffEmpty reports whether baseRef and ref hold identical trees — a tree-id comparison, not a `git diff --quiet` exit
// code, so a real git failure is never confused with "no difference found". Independent of diff_shape/
// effect_observation's live dirty-worktree residue tracking (internal/peer/event/effect.go), which answers a
// different question entirely.
func DiffEmpty(ctx context.Context, repoRoot, baseRef, ref string) (bool, error) {
	baseTree, err := runBootstrapGit(ctx, repoRoot, "rev-parse", "--verify", "--end-of-options", baseRef+"^{tree}")
	if err != nil {
		return false, fmt.Errorf("worktree: diff-empty: resolve base tree %s: %w", baseRef, err)
	}
	refTree, err := runBootstrapGit(ctx, repoRoot, "rev-parse", "--verify", "--end-of-options", ref+"^{tree}")
	if err != nil {
		return false, fmt.Errorf("worktree: diff-empty: resolve ref tree %s: %w", ref, err)
	}
	return strings.TrimSpace(baseTree) == strings.TrimSpace(refTree), nil
}

func captureGitVersion(ctx context.Context, path string) (string, error) {
	if version, ok := ctx.Value(captureGitVersionKey{}).(string); ok {
		return version, nil
	}
	out, err := run(ctx, path, "git", "version")
	if err != nil {
		return "", err
	}
	fields := strings.Fields(out)
	if len(fields) < 3 || fields[0] != "git" || fields[1] != "version" {
		return "", fmt.Errorf("unexpected git version output %q", strings.TrimSpace(out))
	}
	return fields[2], nil
}

func parseCaptureGitVersion(version string) (int, int, error) {
	parts := strings.Split(version, ".")
	if len(parts) < 2 {
		return 0, 0, fmt.Errorf("unexpected Git version %q", version)
	}
	major, errMajor := strconv.Atoi(parts[0])
	minor, errMinor := strconv.Atoi(parts[1])
	if errMajor != nil || errMinor != nil {
		return 0, 0, fmt.Errorf("unexpected Git version %q", version)
	}
	return major, minor, nil
}

func gitSupportsAttrSource(ctx context.Context, path string) bool {
	version, err := captureGitVersion(ctx, path)
	if err != nil {
		return false
	}
	major, minor, err := parseCaptureGitVersion(version)
	return err == nil && (major > 2 || major == 2 && minor >= 40)
}

func resolveCaptureStageMode(ctx context.Context, path string, mode captureStageMode) (captureStageMode, error) {
	if mode != captureStageAuto {
		return mode, nil
	}
	version, err := captureGitVersion(ctx, path)
	if err != nil {
		return captureStageAuto, fmt.Errorf("determine installed Git version: %w; capture requires Git 2.40 or newer", err)
	}
	major, minor, err := parseCaptureGitVersion(version)
	if err != nil {
		return captureStageAuto, fmt.Errorf("determine installed Git version: %w; capture requires Git 2.40 or newer", err)
	}
	if major > 2 || major == 2 && minor >= 40 {
		return captureStageBaseAttributes, nil
	}
	if os.Getenv("PEER_CAPTURE_LEGACY_GIT") == "1" {
		return captureStageSelectiveFallback, nil
	}
	return captureStageAuto, fmt.Errorf("installed Git is %s; capture requires Git 2.40 or newer; upgrade Git or set PEER_CAPTURE_LEGACY_GIT=1 to opt in to unsafe legacy capture", version)
}

// CheckCaptureGit reports whether the installed Git can save a seat's work, so a hire refuses before it spends anything.
func CheckCaptureGit(ctx context.Context, path string) error {
	if _, err := standin.Find("git"); err != nil {
		return errors.New("Git is not installed; a hire needs Git 2.40 or newer")
	}
	_, err := resolveCaptureStageMode(ctx, path, captureStageAuto)
	return err
}

func attrSourceAddArgs(excludePaths []string) []string {
	args := []string{"add", "-A", "--sparse"}
	if len(excludePaths) == 0 {
		return args
	}
	args = append(args, "--", ".")
	for _, path := range excludePaths {
		args = append(args, ":(exclude,literal)"+path)
	}
	return args
}

func stageCapture(ctx context.Context, path, baseCommit string, excludePaths []string, mode captureStageMode) error {
	var err error
	mode, err = resolveCaptureStageMode(ctx, path, mode)
	if err != nil {
		return err
	}
	if mode == captureStageBaseAttributes {
		ctx = withCaptureAttrSource(ctx, baseCommit)
	}

	if err := dropNewGitlinks(ctx, path, baseCommit); err != nil {
		return err
	}
	switch mode {
	case captureStageBaseAttributes:
		nested, err := nestedRepositories(ctx, path)
		if err != nil {
			return err
		}
		skip := append(append([]string(nil), excludePaths...), nested...)
		if _, err := run(ctx, path, "git", attrSourceAddArgs(skip)...); err != nil {
			return err
		}
		if err := stageNestedPointers(ctx, path, nested); err != nil {
			return err
		}
	case captureStageSelectiveFallback:
		if err := stageCaptureFallback(ctx, path, baseCommit, excludePaths); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown capture staging mode %d", mode)
	}

	if err := dropNewGitlinks(ctx, path, baseCommit); err != nil {
		return err
	}
	return restoreExcludedIndexPaths(ctx, path, excludePaths)
}

// A submodule Git can't read keeps its old pointer, and nestedRepositories still names it.
func stageNestedPointers(ctx context.Context, path string, nested []string) error {
	modes, err := captureIndexModes(ctx, path)
	if err != nil {
		return err
	}
	for _, rel := range nested {
		switch modes[rel] {
		case "":
		case "160000":
			_ = updateCaptureIndexPaths(ctx, path, []string{rel})
		default:
			if _, err := run(ctx, path, "git", "update-index", "--force-remove", "--", rel); err != nil {
				return fmt.Errorf("stage deletion %q: %w", rel, err)
			}
		}
	}
	return nil
}

func dropNewGitlinks(ctx context.Context, path, baseCommit string) error {
	modes, err := captureIndexModes(ctx, path)
	if err != nil {
		return err
	}
	var links []string
	for rel, mode := range modes {
		if mode == "160000" {
			links = append(links, rel)
		}
	}
	if len(links) == 0 {
		return nil
	}
	out, err := run(ctx, path, "git", "ls-tree", "-r", "-z", "--full-tree", baseCommit)
	if err != nil {
		return fmt.Errorf("read base submodules: %w", err)
	}
	base := make(map[string]bool)
	for _, record := range splitNUL(out) {
		if meta, rel, ok := strings.Cut(record, "\t"); ok && strings.HasPrefix(meta, "160000 ") {
			base[rel] = true
		}
	}
	for _, rel := range links {
		if base[rel] {
			continue
		}
		if _, err := run(ctx, path, "git", "update-index", "--force-remove", "--", rel); err != nil {
			return fmt.Errorf("leave out nested repository %q: %w", rel, err)
		}
	}
	return nil
}

type indexEntry struct {
	mode string
	path string
}

func capturePaths(ctx context.Context, path string, excludePaths []string) ([]string, error) {
	args := []string{"ls-files", "-z", "--cached", "--others", "--exclude-standard"}
	if len(excludePaths) > 0 {
		args = append(args, "--", ".")
		for _, exclude := range excludePaths {
			args = append(args, ":(exclude,literal)"+exclude)
		}
	}
	out, err := run(ctx, path, "git", args...)
	if err != nil {
		return nil, fmt.Errorf("list capture paths: %w", err)
	}
	paths := splitNUL(out)
	sort.Strings(paths)
	return paths, nil
}

func stageCaptureFallback(ctx context.Context, path, baseCommit string, excludePaths []string) error {
	paths, err := capturePaths(ctx, path, excludePaths)
	if err != nil {
		return err
	}
	unsafe, err := filterSelectedPaths(ctx, path, baseCommit, paths)
	if err != nil {
		return err
	}
	if err := markChangedAttributeFiles(ctx, path, baseCommit, paths, unsafe); err != nil {
		return err
	}

	var normal, noFilters []string
	for _, rel := range paths {
		if strings.HasSuffix(rel, "/") {
			continue
		}
		if unsafe[rel] {
			noFilters = append(noFilters, rel)
		} else {
			normal = append(normal, rel)
		}
	}
	if err := stageCaptureNoFilters(ctx, path, noFilters); err != nil {
		return err
	}
	return stageCaptureNormal(ctx, path, normal)
}

func stageCaptureNormal(ctx context.Context, path string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	indexModes, err := captureIndexModes(ctx, path)
	if err != nil {
		return err
	}

	exact := make([]string, 0, len(paths))
	for _, rel := range paths {
		info, statErr := os.Lstat(filepath.Join(path, filepath.FromSlash(rel)))
		if statErr != nil && !capturePathMissing(statErr) {
			return fmt.Errorf("inspect capture path %q: %w", rel, statErr)
		}
		if statErr == nil && info.IsDir() {
			rel = strings.TrimSuffix(rel, "/")
			if indexModes[rel] == "160000" {
				exact = append(exact, rel)
				continue
			}
			if indexModes[rel] == "" {
				if captureIndexHasDescendant(indexModes, rel) {
					continue
				}
				exact = append(exact, rel)
				continue
			}
			if _, err := run(ctx, path, "git", "update-index", "--force-remove", "--", rel); err != nil {
				return fmt.Errorf("stage file-to-directory replacement %q: %w", rel, err)
			}
			continue
		}
		exact = append(exact, rel)
	}
	return updateCaptureIndexPaths(ctx, path, exact)
}

func updateCaptureIndexPaths(ctx context.Context, path string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	ordered := append([]string(nil), paths...)
	sort.SliceStable(ordered, func(i, j int) bool {
		return strings.Count(ordered[i], "/") > strings.Count(ordered[j], "/")
	})
	input := []byte(strings.Join(ordered, "\x00") + "\x00")
	args := []string{"update-index", "--add", "--remove", "-z", "--stdin"}
	if _, err := runEnvInput(ctx, path, nil, input, "git", args...); err != nil {
		return fmt.Errorf("stage exact capture paths: %w", err)
	}
	indexModes, err := captureIndexModes(ctx, path)
	if err != nil {
		return err
	}
	for _, rel := range paths {
		info, statErr := os.Lstat(filepath.Join(path, filepath.FromSlash(rel)))
		if capturePathMissing(statErr) {
			continue
		}
		if statErr != nil {
			return fmt.Errorf("verify exact capture path %q: %w", rel, statErr)
		}
		rel = strings.TrimSuffix(rel, "/")
		if info.IsDir() && indexModes[rel] != "160000" {
			return fmt.Errorf("exact capture path %q became a directory while staging", rel)
		}
	}
	return nil
}

func capturePathMissing(err error) bool {
	return os.IsNotExist(err) || errors.Is(err, syscall.ENOTDIR)
}

func captureIndexHasDescendant(indexModes map[string]string, rel string) bool {
	prefix := rel + "/"
	for indexed := range indexModes {
		if strings.HasPrefix(indexed, prefix) {
			return true
		}
	}
	return false
}

func stageCaptureNoFilters(ctx context.Context, path string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	indexModes, err := captureIndexModes(ctx, path)
	if err != nil {
		return err
	}

	fileMode := true
	if out, err := run(ctx, path, "git", "config", "--bool", "core.filemode"); err == nil {
		fileMode = strings.TrimSpace(out) != "false"
	}

	var additions []indexEntry
	var gitlinks []string
	for _, rel := range paths {
		info, statErr := os.Lstat(filepath.Join(path, filepath.FromSlash(rel)))
		if capturePathMissing(statErr) {
			if _, err := run(ctx, path, "git", "update-index", "--force-remove", "--", rel); err != nil {
				return fmt.Errorf("stage deletion %q: %w", rel, err)
			}
			continue
		}
		if statErr != nil {
			return fmt.Errorf("inspect capture path %q: %w", rel, statErr)
		}
		if info.IsDir() {
			rel = strings.TrimSuffix(rel, "/")
			if indexModes[rel] == "160000" {
				gitlinks = append(gitlinks, rel)
				continue
			}
			if indexModes[rel] == "" {
				return fmt.Errorf("capture path %q is an untracked directory without a nested repository", rel)
			}
			if _, err := run(ctx, path, "git", "update-index", "--force-remove", "--", rel); err != nil {
				return fmt.Errorf("stage file-to-directory replacement %q: %w", rel, err)
			}
			continue
		}
		mode, err := captureMode(info, indexModes[rel], fileMode)
		if err != nil {
			return fmt.Errorf("stage %q: %w", rel, err)
		}
		additions = append(additions, indexEntry{mode: mode, path: rel})
	}
	if err := updateCaptureIndexPaths(ctx, path, gitlinks); err != nil {
		return err
	}

	for _, entry := range additions {
		sha, err := captureBlob(ctx, path, entry.path, entry.mode)
		if err != nil {
			return err
		}
		cacheInfo := entry.mode + "," + sha + "," + entry.path
		if _, err := run(ctx, path, "git", "update-index", "--add", "--replace", "--cacheinfo", cacheInfo); err != nil {
			return fmt.Errorf("stage %q without filters: %w", entry.path, err)
		}
	}
	return nil
}

func filterSelectedPaths(ctx context.Context, path, baseCommit string, paths []string) (map[string]bool, error) {
	unsafe := make(map[string]bool)
	current, err := readFilterAttributes(ctx, path, nil, paths, false)
	if err != nil {
		return nil, fmt.Errorf("read worktree filter attributes: %w", err)
	}

	tempDir, err := os.MkdirTemp("", "peer-capture-index-")
	if err != nil {
		return nil, fmt.Errorf("create base attribute index: %w", err)
	}
	defer os.RemoveAll(tempDir)
	baseEnv := []string{"GIT_INDEX_FILE=" + filepath.Join(tempDir, "index")}
	if _, err := runEnv(ctx, path, baseEnv, "git", "read-tree", baseCommit); err != nil {
		return nil, fmt.Errorf("read base attribute tree: %w", err)
	}
	base, err := readFilterAttributes(ctx, path, baseEnv, paths, true)
	if err != nil {
		return nil, fmt.Errorf("read base filter attributes: %w", err)
	}

	for _, attrs := range []map[string]string{current, base} {
		for rel, value := range attrs {
			if value != "unspecified" && value != "unset" {
				unsafe[rel] = true
			}
		}
	}
	return unsafe, nil
}

func readFilterAttributes(ctx context.Context, path string, env []string, paths []string, cached bool) (map[string]string, error) {
	attrs := make(map[string]string)
	if len(paths) == 0 {
		return attrs, nil
	}
	input := []byte(strings.Join(paths, "\x00") + "\x00")
	args := []string{"check-attr", "-z"}
	if cached {
		args = append(args, "--cached")
	}
	args = append(args, "--stdin", "filter")
	out, err := runEnvInput(ctx, path, env, input, "git", args...)
	if err != nil {
		return nil, err
	}
	records := splitNUL(out)
	if len(records)%3 != 0 {
		return nil, fmt.Errorf("malformed check-attr output with %d fields", len(records))
	}
	for i := 0; i < len(records); i += 3 {
		if records[i+1] != "filter" {
			return nil, fmt.Errorf("unexpected attribute %q for %q", records[i+1], records[i])
		}
		attrs[records[i]] = records[i+2]
	}
	return attrs, nil
}

func markChangedAttributeFiles(ctx context.Context, path, baseCommit string, paths []string, unsafe map[string]bool) error {
	for _, rel := range paths {
		if unsafe[rel] || filepath.Base(filepath.FromSlash(rel)) != ".gitattributes" {
			continue
		}
		info, err := os.Lstat(filepath.Join(path, filepath.FromSlash(rel)))
		if os.IsNotExist(err) || err == nil && !info.Mode().IsRegular() {
			unsafe[rel] = true
			continue
		}
		if err != nil {
			return fmt.Errorf("inspect attribute file %q: %w", rel, err)
		}
		baseBlob, found, err := captureBaseBlob(ctx, path, baseCommit, rel)
		if err != nil {
			return err
		}
		if !found {
			unsafe[rel] = true
			continue
		}
		out, err := run(ctx, path, "git", "hash-object", "--path="+rel, "--", rel)
		if err != nil {
			return fmt.Errorf("normalize attribute file %q: %w", rel, err)
		}
		if strings.TrimSpace(out) != baseBlob {
			unsafe[rel] = true
		}
	}
	return nil
}

func captureBaseBlob(ctx context.Context, path, baseCommit, rel string) (string, bool, error) {
	out, err := run(ctx, path, "git", "ls-tree", "-z", baseCommit, "--", ":(literal)"+rel)
	if err != nil {
		return "", false, fmt.Errorf("read base entry %q: %w", rel, err)
	}
	records := splitNUL(out)
	if len(records) == 0 {
		return "", false, nil
	}
	meta, gotPath, ok := strings.Cut(records[0], "\t")
	fields := strings.Fields(meta)
	if !ok || gotPath != rel || len(fields) != 3 || fields[1] != "blob" {
		return "", false, fmt.Errorf("malformed base entry for %q: %q", rel, records[0])
	}
	return fields[2], true, nil
}

func restoreExcludedIndexPaths(ctx context.Context, path string, excludePaths []string) error {
	if len(excludePaths) == 0 {
		return nil
	}
	pathspecs := make([]string, 0, len(excludePaths))
	for _, exclude := range excludePaths {
		pathspecs = append(pathspecs, ":(literal)"+exclude)
	}
	lsFilesArgs := append([]string{"ls-files", "-z", "--cached", "--"}, pathspecs...)
	out, err := run(ctx, path, "git", lsFilesArgs...)
	if err != nil {
		return fmt.Errorf("list excluded index paths: %w", err)
	}
	seen := make(map[string]bool)
	for _, rel := range splitNUL(out) {
		if seen[rel] {
			continue
		}
		seen[rel] = true
		if _, err := run(ctx, path, "git", "update-index", "--force-remove", "--", rel); err != nil {
			return fmt.Errorf("remove excluded index path %q: %w", rel, err)
		}
	}

	lsTreeArgs := append([]string{"ls-tree", "-r", "-z", "HEAD", "--"}, pathspecs...)
	out, err = run(ctx, path, "git", lsTreeArgs...)
	if err != nil {
		return fmt.Errorf("read excluded HEAD paths: %w", err)
	}
	for _, record := range splitNUL(out) {
		meta, rel, ok := strings.Cut(record, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 || fields[1] == "tree" {
			return fmt.Errorf("malformed excluded HEAD entry %q", record)
		}
		cacheInfo := fields[0] + "," + fields[2] + "," + rel
		if _, err := run(ctx, path, "git", "update-index", "--add", "--replace", "--cacheinfo", cacheInfo); err != nil {
			return fmt.Errorf("restore excluded index path %q: %w", rel, err)
		}
	}
	return nil
}

func captureIndexModes(ctx context.Context, path string) (map[string]string, error) {
	out, err := run(ctx, path, "git", "ls-files", "--stage", "-z")
	if err != nil {
		return nil, fmt.Errorf("read capture index modes: %w", err)
	}
	modes := make(map[string]string)
	for _, record := range splitNUL(out) {
		meta, rel, ok := strings.Cut(record, "\t")
		fields := strings.Fields(meta)
		if !ok || len(fields) != 3 {
			return nil, fmt.Errorf("malformed ls-files --stage record %q", record)
		}
		if fields[2] == "0" || modes[rel] == "" {
			modes[rel] = fields[0]
		}
	}
	return modes, nil
}

func captureMode(info os.FileInfo, indexed string, fileMode bool) (string, error) {
	if info.Mode()&os.ModeSymlink != 0 {
		return "120000", nil
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("unsupported filesystem entry mode %s", info.Mode())
	}
	if indexed == "100644" || indexed == "100755" {
		if !fileMode {
			return indexed, nil
		}
	}
	if info.Mode().Perm()&0o111 != 0 {
		return "100755", nil
	}
	return "100644", nil
}

func captureBlob(ctx context.Context, root, rel, mode string) (string, error) {
	var (
		out string
		err error
	)
	if mode == "120000" {
		target, readErr := os.Readlink(filepath.Join(root, filepath.FromSlash(rel)))
		if readErr != nil {
			return "", fmt.Errorf("read symlink %q: %w", rel, readErr)
		}
		out, err = runEnvInput(ctx, root, nil, []byte(target), "git", "hash-object", "--no-filters", "-w", "--stdin")
	} else {
		out, err = run(ctx, root, "git", "hash-object", "--no-filters", "-w", "--", rel)
	}
	if err != nil {
		return "", fmt.Errorf("hash %q without filters: %w", rel, err)
	}
	sha := strings.TrimSpace(out)
	if len(sha) < 40 {
		return "", fmt.Errorf("hash %q returned invalid object id %q", rel, sha)
	}
	return sha, nil
}

func splitNUL(s string) []string {
	parts := strings.Split(s, "\x00")
	if len(parts) > 0 && parts[len(parts)-1] == "" {
		parts = parts[:len(parts)-1]
	}
	return parts
}
