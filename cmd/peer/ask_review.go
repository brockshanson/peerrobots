package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/seatfile"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

type reviewFlags struct {
	Range    string
	DiffOnly bool
}

func extractReviewFlags(args []string) (flags reviewFlags, rest []string, err error) {
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		switch {
		case arg == "--review":
			if flags.Range != "" {
				return reviewFlags{}, nil, fmt.Errorf("--review may be given only once")
			}
			i++
			if i >= len(args) || args[i] == "" || strings.HasPrefix(args[i], "-") {
				return reviewFlags{}, nil, fmt.Errorf("--review requires a range")
			}
			flags.Range = args[i]
		case strings.HasPrefix(arg, "--review="):
			if flags.Range != "" {
				return reviewFlags{}, nil, fmt.Errorf("--review may be given only once")
			}
			flags.Range = strings.TrimPrefix(arg, "--review=")
			if flags.Range == "" {
				return reviewFlags{}, nil, fmt.Errorf("--review requires a range")
			}
		case arg == "--review-diff-only":
			if flags.DiffOnly {
				return reviewFlags{}, nil, fmt.Errorf("--review-diff-only may be given only once")
			}
			flags.DiffOnly = true
		default:
			rest = append(rest, arg)
		}
	}
	if flags.DiffOnly && flags.Range == "" {
		return reviewFlags{}, nil, fmt.Errorf("--review-diff-only requires --review <rev>")
	}
	return flags, rest, nil
}

type reviewSource struct {
	Range        string
	EndCommit    string
	Diff         []byte
	Paths        []string
	BinaryPaths  []string
	GitlinkPaths []string
}

func loadReviewSource(workspace, input string) (reviewSource, error) {
	rangeSpec, endRef, err := normalizeReviewRange(input)
	if err != nil {
		return reviewSource{}, err
	}
	diff, err := reviewGit(workspace, "diff", "--no-ext-diff", "--no-color", "--no-textconv", "-M", "--end-of-options", rangeSpec)
	if err != nil {
		return reviewSource{}, fmt.Errorf("review %q: %w", rangeSpec, err)
	}
	nameStatus, err := reviewGit(workspace, "diff", "--no-ext-diff", "--name-status", "-z", "-M", "--end-of-options", rangeSpec)
	if err != nil {
		return reviewSource{}, fmt.Errorf("review %q: %w", rangeSpec, err)
	}
	paths, err := reviewChangedPaths(nameStatus)
	if err != nil {
		return reviewSource{}, fmt.Errorf("review %q: decode changed paths: %w", rangeSpec, err)
	}
	numstat, err := reviewGit(workspace, "diff", "--no-ext-diff", "--no-textconv", "--numstat", "-z", "-M", "--end-of-options", rangeSpec)
	if err != nil {
		return reviewSource{}, fmt.Errorf("review %q: %w", rangeSpec, err)
	}
	binaries, err := reviewBinaryPaths(numstat)
	if err != nil {
		return reviewSource{}, fmt.Errorf("review %q: decode binary paths: %w", rangeSpec, err)
	}
	raw, err := reviewGit(workspace, "diff", "--no-ext-diff", "--raw", "-z", "-M", "--end-of-options", rangeSpec)
	if err != nil {
		return reviewSource{}, fmt.Errorf("review %q: %w", rangeSpec, err)
	}
	gitlinks, err := reviewGitlinkPaths(raw)
	if err != nil {
		return reviewSource{}, fmt.Errorf("review %q: decode submodule paths: %w", rangeSpec, err)
	}
	end, err := reviewGit(workspace, "rev-parse", "--verify", "--end-of-options", endRef+"^{commit}")
	if err != nil {
		return reviewSource{}, fmt.Errorf("review %q: %w", rangeSpec, err)
	}
	return reviewSource{
		Range:        rangeSpec,
		EndCommit:    strings.TrimSpace(string(end)),
		Diff:         diff,
		Paths:        paths,
		BinaryPaths:  binaries,
		GitlinkPaths: gitlinks,
	}, nil
}

func normalizeReviewRange(input string) (rangeSpec, endRef string, err error) {
	if input == "" || strings.HasPrefix(input, "-") {
		return "", "", fmt.Errorf("--review requires a Git revision or A..B/A...B range")
	}
	if strings.Count(input, "...") == 1 {
		parts := strings.SplitN(input, "...", 2)
		if parts[0] == "" || parts[1] == "" {
			return "", "", fmt.Errorf("--review range %q must name revisions on both sides of ...", input)
		}
		return input, parts[1], nil
	}
	if strings.Count(input, "..") == 1 {
		parts := strings.SplitN(input, "..", 2)
		if parts[0] == "" || parts[1] == "" {
			return "", "", fmt.Errorf("--review range %q must name revisions on both sides of ..", input)
		}
		return input, parts[1], nil
	}
	if strings.Contains(input, "..") {
		return "", "", fmt.Errorf("--review range %q is not A..B or A...B", input)
	}
	return input + "...HEAD", "HEAD", nil
}

func reviewGit(workspace string, args ...string) ([]byte, error) {
	command := worktree.CallerGit(context.Background(), workspace, args...)
	command.Env = append(command.Env, "GIT_OPTIONAL_LOCKS=0")
	var stderr bytes.Buffer
	command.Stderr = &stderr
	output, err := command.Output()
	if err == nil {
		return output, nil
	}
	detail := strings.TrimSpace(stderr.String())
	if detail == "" {
		detail = err.Error()
	}
	return nil, fmt.Errorf("git %s: %s", strings.Join(args, " "), detail)
}

func reviewChangedPaths(raw []byte) ([]string, error) {
	fields := bytes.Split(raw, []byte{0})
	seen := map[string]bool{}
	var paths []string
	for i := 0; i < len(fields)-1; {
		status := string(fields[i])
		i++
		if status == "" || i >= len(fields) {
			return nil, fmt.Errorf("name-status record")
		}
		code := status[0]
		var post []byte
		if code == 'R' || code == 'C' {
			if i+1 >= len(fields) {
				return nil, fmt.Errorf("rename record")
			}
			i++
			post = fields[i]
			i++
		} else {
			post = fields[i]
			i++
		}
		if code == 'D' {
			continue
		}
		path := string(post)
		if !reviewPathIsLocal(path) {
			return nil, fmt.Errorf("unsafe path %q", path)
		}
		if !seen[path] {
			seen[path] = true
			paths = append(paths, path)
		}
	}
	return paths, nil
}

func reviewBinaryPaths(raw []byte) ([]string, error) {
	fields := bytes.Split(raw, []byte{0})
	seen := map[string]bool{}
	var paths []string
	for i := 0; i < len(fields)-1; {
		header := string(fields[i])
		i++
		pieces := strings.SplitN(header, "\t", 3)
		if len(pieces) != 3 {
			return nil, fmt.Errorf("numstat record")
		}
		path := pieces[2]
		if path == "" {
			if i+1 >= len(fields) {
				return nil, fmt.Errorf("numstat rename record")
			}
			i++
			path = string(fields[i])
			i++
		}
		if pieces[0] != "-" || pieces[1] != "-" {
			continue
		}
		if !reviewPathIsLocal(path) {
			return nil, fmt.Errorf("unsafe path %q", path)
		}
		if !seen[path] {
			seen[path] = true
			paths = append(paths, path)
		}
	}
	return paths, nil
}

func reviewGitlinkPaths(raw []byte) ([]string, error) {
	fields := bytes.Split(raw, []byte{0})
	seen := map[string]bool{}
	var paths []string
	for i := 0; i < len(fields)-1; {
		header := string(fields[i])
		i++
		pieces := strings.Fields(header)
		if len(pieces) != 5 || !strings.HasPrefix(pieces[0], ":") || pieces[4] == "" || i >= len(fields) {
			return nil, fmt.Errorf("raw record")
		}
		code := pieces[4][0]
		var post []byte
		if code == 'R' || code == 'C' {
			if i+1 >= len(fields) {
				return nil, fmt.Errorf("raw rename record")
			}
			i++
			post = fields[i]
			i++
		} else {
			post = fields[i]
			i++
		}
		if pieces[1] != "160000" {
			continue
		}
		path := string(post)
		if !reviewPathIsLocal(path) {
			return nil, fmt.Errorf("unsafe path %q", path)
		}
		if !seen[path] {
			seen[path] = true
			paths = append(paths, path)
		}
	}
	return paths, nil
}

func reviewPathIsLocal(path string) bool {
	local := filepath.FromSlash(path)
	clean := filepath.Clean(local)
	return path != "" && !filepath.IsAbs(local) && clean != ".." && !strings.HasPrefix(clean, ".."+string(filepath.Separator))
}

type reviewAttachmentSet struct {
	Attachments []engage.FrozenAttachment
	Preamble    string
	Skipped     []string
	Notices     []string
}

func addReviewAttachments(workspace string, existing []engage.FrozenAttachment, flags reviewFlags) (reviewAttachmentSet, error) {
	if flags.Range == "" {
		return reviewAttachmentSet{Attachments: existing}, nil
	}
	review, err := loadReviewSource(workspace, flags.Range)
	if err != nil {
		return reviewAttachmentSet{}, err
	}
	changed, err := reviewGit(workspace, "diff", "--no-ext-diff", "--name-only", "--no-renames", "-z", "--end-of-options", review.Range)
	if err != nil {
		return reviewAttachmentSet{}, fmt.Errorf("review %q: %w", review.Range, err)
	}
	if err := engage.CheckReviewPaths(workspace, strings.FieldsFunc(string(changed), func(r rune) bool { return r == 0 })); err != nil {
		return reviewAttachmentSet{}, fmt.Errorf("review %q: %w", review.Range, err)
	}
	if len(review.Diff) == 0 {
		return reviewAttachmentSet{}, fmt.Errorf("review range %q has no changes", review.Range)
	}
	binary := make(map[string]bool, len(review.BinaryPaths))
	for _, path := range review.BinaryPaths {
		binary[path] = true
	}
	gitlinks := make(map[string]bool, len(review.GitlinkPaths))
	for _, path := range review.GitlinkPaths {
		gitlinks[path] = true
	}
	postPaths := make([]string, 0, len(review.Paths))
	binaryPaths := make([]string, 0, len(review.BinaryPaths))
	gitlinkPaths := make([]string, 0, len(review.GitlinkPaths))
	if !flags.DiffOnly {
		for _, path := range review.Paths {
			if binary[path] {
				binaryPaths = append(binaryPaths, path)
				continue
			}
			if gitlinks[path] {
				gitlinkPaths = append(gitlinkPaths, path)
				continue
			}
			postPaths = append(postPaths, path)
		}
	} else {
		for _, path := range review.Paths {
			if binary[path] {
				binaryPaths = append(binaryPaths, path)
			}
			if gitlinks[path] {
				gitlinkPaths = append(gitlinkPaths, path)
			}
		}
	}
	if total := len(existing) + 1 + len(postPaths); total > engage.AttachmentCountLimit {
		return reviewAttachmentSet{}, reviewCountLimitError(len(existing), len(postPaths), flags)
	}

	attachments, err := engage.AddSyntheticAttachment(existing, "review.diff", review.Diff)
	if err != nil {
		return reviewAttachmentSet{}, reviewLimitError(err, existing, "", flags)
	}
	head := ""
	if !flags.DiffOnly && len(postPaths) > 0 {
		headBytes, headErr := reviewGit(workspace, "rev-parse", "--verify", "HEAD^{commit}")
		if headErr != nil {
			return reviewAttachmentSet{}, fmt.Errorf("review %q: %w", review.Range, headErr)
		}
		head = strings.TrimSpace(string(headBytes))
	}
	for i, path := range postPaths {
		data, err := reviewPostChangeBytes(workspace, review.EndCommit, head, path)
		if err != nil {
			return reviewAttachmentSet{}, fmt.Errorf("review %q: read post-change file %q: %w", review.Range, path, err)
		}
		attachments, err = engage.AddSyntheticAttachment(attachments, reviewAttachmentName(i+1, path), data)
		if err != nil {
			return reviewAttachmentSet{}, reviewLimitError(err, attachments, path, flags)
		}
	}

	var preamble strings.Builder
	if flags.DiffOnly {
		fmt.Fprintf(&preamble, "review.diff is the change %s; --review-diff-only omitted post-change file attachments.\n", review.Range)
	} else {
		fmt.Fprintf(&preamble, "review.diff is the change %s; the other review attachments are the post-change files.\n", review.Range)
		for i, path := range postPaths {
			fmt.Fprintf(&preamble, "%s = %q\n", reviewAttachmentName(i+1, path), path)
		}
	}
	notices := []string{}
	if notice := reviewSkippedNotice("binary", binaryPaths); notice != "" {
		notices = append(notices, notice)
		preamble.WriteString(notice)
		preamble.WriteByte('\n')
	}
	if notice := reviewSkippedNotice("submodule", gitlinkPaths); notice != "" {
		notices = append(notices, notice)
		preamble.WriteString(notice)
		preamble.WriteByte('\n')
	}
	return reviewAttachmentSet{
		Attachments: attachments,
		Preamble:    preamble.String(),
		Skipped:     append(append([]string{}, binaryPaths...), gitlinkPaths...),
		Notices:     notices,
	}, nil
}

func reviewSkippedNotice(kind string, paths []string) string {
	if len(paths) == 0 {
		return ""
	}
	var notice strings.Builder
	fmt.Fprintf(&notice, "Note: %s post-change files were skipped: ", kind)
	for i, path := range paths {
		if i > 0 {
			notice.WriteString(", ")
		}
		notice.WriteString(strconv.Quote(path))
	}
	notice.WriteByte('.')
	return notice.String()
}

func reviewCountLimitError(explicit, postChanges int, flags reviewFlags) error {
	total := explicit + 1 + postChanges
	message := fmt.Sprintf("review attachment set has %d files: %d explicit attachment(s), 1 review.diff, and %d post-change file(s); the limit is %d files.", total, explicit, postChanges, engage.AttachmentCountLimit)
	return errors.New(message + reviewLimitRemedy(flags, postChanges > 0 && explicit+1 <= engage.AttachmentCountLimit))
}

func reviewLimitError(err error, existing []engage.FrozenAttachment, path string, flags reviewFlags) error {
	var limit *engage.AttachmentLimitError
	if !errors.As(err, &limit) {
		return fmt.Errorf("review attachment set refused: %w", err)
	}
	name := "review.diff"
	if path != "" {
		name = "post-change file " + strconv.Quote(path)
	}
	attachmentBytes := 0
	for _, attachment := range existing {
		attachmentBytes += int(attachment.Metadata.Size)
	}
	var message string
	switch limit.Kind {
	case "file":
		message = fmt.Sprintf("review attachment set refused: %s is %d bytes; the per-file limit is %d bytes. The review set would have %d files totaling %d bytes.", name, limit.Size, limit.Limit, len(existing)+1, attachmentBytes+limit.Size)
	case "total":
		message = fmt.Sprintf("review attachment set refused: adding %s (%d bytes) makes the review set %d bytes across %d files; the total limit is %d bytes.", name, limit.Size, limit.Total, limit.Count, limit.Limit)
	case "count":
		message = fmt.Sprintf("review attachment set refused: adding %s makes %d files; the limit is %d files.", name, limit.Count, limit.Limit)
	default:
		return fmt.Errorf("review attachment set refused: %w", err)
	}
	return errors.New(message + reviewLimitRemedy(flags, path != ""))
}

func reviewLimitRemedy(flags reviewFlags, postChange bool) string {
	if postChange && !flags.DiffOnly {
		return " Use --review-diff-only to attach only review.diff."
	}
	return " Select a smaller range or remove --attach files; --review-diff-only cannot make this review set fit."
}

func reviewPostChangeBytes(workspace, endCommit, head, path string) ([]byte, error) {
	if endCommit == head {
		clean, err := reviewWorktreePathClean(workspace, endCommit, path)
		if err != nil {
			return nil, err
		}
		if clean {
			if data, err := readReviewWorktreeFile(workspace, path); err == nil {
				return data, nil
			}
		}
	}
	return reviewGit(workspace, "show", "--no-textconv", endCommit+":"+path)
}

func reviewWorktreePathClean(workspace, endCommit, path string) (bool, error) {
	command := worktree.CallerGit(context.Background(), workspace, "diff", "--no-ext-diff", "--no-textconv", "--quiet", endCommit, "--", path)
	command.Env = append(command.Env, "GIT_OPTIONAL_LOCKS=0")
	output, err := command.CombinedOutput()
	if err == nil {
		return true, nil
	}
	if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 1 {
		return false, nil
	}
	detail := strings.TrimSpace(string(output))
	if detail == "" {
		detail = err.Error()
	}
	return false, fmt.Errorf("git diff --quiet: %s", detail)
}

func readReviewWorktreeFile(workspace, path string) ([]byte, error) {
	if !reviewPathIsLocal(path) {
		return nil, fmt.Errorf("unsafe path")
	}
	return seatfile.Read(workspace, filepath.FromSlash(path))
}

func reviewAttachmentName(index int, changedPath string) string {
	var name strings.Builder
	for _, char := range filepath.ToSlash(changedPath) {
		if char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '.' || char == '-' || char == '_' {
			name.WriteRune(char)
		} else if char == '/' {
			name.WriteByte('_')
		} else {
			name.WriteByte('_')
		}
		if name.Len() >= 72 {
			break
		}
	}
	if name.Len() == 0 {
		name.WriteString("file")
	}
	return fmt.Sprintf("review-%02d-%s", index, name.String())
}
