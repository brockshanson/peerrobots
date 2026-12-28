package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

type reviewCaptureLauncher struct {
	askJSONTestLauncher
	attachments map[string][]byte
	calls       int
	request     string
}

func (l *reviewCaptureLauncher) Invoke(ctx context.Context, engagement *driver.Engagement, request string) (*envelope.Envelope, error) {
	l.calls++
	l.request = request
	if engagement.Workdir == nil {
		return nil, fmt.Errorf("review fixture received no scratch directory")
	}
	entries, err := os.ReadDir(filepath.Join(*engagement.Workdir, "attached"))
	if err != nil {
		return nil, err
	}
	l.attachments = make(map[string][]byte, len(entries))
	for _, entry := range entries {
		data, err := os.ReadFile(filepath.Join(*engagement.Workdir, "attached", entry.Name()))
		if err != nil {
			return nil, err
		}
		l.attachments[entry.Name()] = data
	}
	return l.askJSONTestLauncher.Invoke(ctx, engagement, request)
}

func reviewHarness(t *testing.T) (*reviewCaptureLauncher, *os.File, *os.File) {
	t.Helper()
	root := t.TempDir()
	for key, dir := range map[string]string{"PEER_REGISTRY_ROOT": "registry", "PEER_BLOB_ROOT": "blobs", "PEER_ENVELOPE_ROOT": "envelopes", "PEER_SCRATCH_ROOT": "scratch", "PEERROBOTS_LOG_DIR": "events"} {
		t.Setenv(key, filepath.Join(root, dir))
	}
	launcher := &reviewCaptureLauncher{}
	old := resolveAskLauncher
	t.Cleanup(func() { resolveAskLauncher = old })
	resolveAskLauncher = func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		if seat != "codex" {
			return nil, "", "", fmt.Errorf("unexpected seat %q", seat)
		}
		return launcher, model, effort, nil
	}
	return launcher, newTestOutput(t), newTestOutput(t)
}

func reviewGitFixture(t *testing.T, files int) string {
	t.Helper()
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		command := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	run("init", "-q")
	if err := os.WriteFile(filepath.Join(repo, "changed.txt"), []byte("before\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "deleted.txt"), []byte("gone\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "binary.bin"), []byte{0, 1, 2}, 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "first")
	if files == 0 {
		if err := os.WriteFile(filepath.Join(repo, "changed.txt"), []byte("after\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "added.txt"), []byte("added\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(repo, "deleted.txt")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, "binary.bin"), []byte{0, 3, 4}, 0o600); err != nil {
			t.Fatal(err)
		}
	} else {
		for i := 0; i < files; i++ {
			if err := os.WriteFile(filepath.Join(repo, fmt.Sprintf("review-%02d.txt", i)), []byte("review\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	run("add", "-A")
	run("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "second")
	return repo
}

func attachmentNamesFromReceipt(t *testing.T, askRaw string) []string {
	t.Helper()
	var ask struct {
		EngagementID string `json:"engagement_id"`
		ResponseText string `json:"response_text"`
	}
	if err := json.Unmarshal([]byte(askRaw), &ask); err != nil {
		t.Fatalf("decode ask JSON: %v\n%s", err, askRaw)
	}
	if ask.EngagementID == "" || !strings.Contains(ask.ResponseText, "review.diff is the change") {
		t.Fatalf("ask JSON omitted its review preamble: %s", askRaw)
	}
	stdout, stderr := newTestOutput(t), newTestOutput(t)
	if code := runReceipt([]string{ask.EngagementID, "--json"}, stdout, stderr); code != exitOK {
		t.Fatalf("receipt exit=%d stderr=%s", code, readTestFile(t, stderr))
	}
	var receipt struct {
		Attachments []struct {
			Name string `json:"name"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal([]byte(readTestFile(t, stdout)), &receipt); err != nil {
		t.Fatalf("decode receipt JSON: %v", err)
	}
	names := make([]string, len(receipt.Attachments))
	for i, attachment := range receipt.Attachments {
		names[i] = attachment.Name
	}
	return names
}

func TestAskReviewAttachesDiffPostChangeFilesAndNotesBinary(t *testing.T) {
	repo := reviewGitFixture(t, 0)
	t.Chdir(repo)
	launcher, stdout, stderr := reviewHarness(t)
	if code := runAsk([]string{"codex", "review", "--review", "HEAD~1", "--json"}, stdout, stderr); code != exitOK {
		t.Fatalf("exit=%d stderr=%s", code, readTestFile(t, stderr))
	}
	if launcher.calls != 1 {
		t.Fatalf("provider calls=%d, want 1", launcher.calls)
	}
	if diff, ok := launcher.attachments["review.diff"]; !ok || !strings.Contains(string(diff), "changed.txt") || !strings.Contains(string(diff), "deleted.txt") {
		t.Fatalf("review.diff did not retain the complete change: %q", diff)
	}
	values := map[string]bool{}
	for name, data := range launcher.attachments {
		values[string(data)] = true
		if strings.Contains(name, "deleted") || strings.Contains(name, "binary") {
			t.Fatalf("deleted or binary file attached as %q", name)
		}
	}
	for _, want := range []string{"after\n", "added\n"} {
		if !values[want] {
			t.Fatalf("post-change bytes %q missing from %#v", want, launcher.attachments)
		}
	}
	if !strings.Contains(launcher.request, "review.diff is the change HEAD~1...HEAD; the other review attachments are the post-change files.") || !strings.Contains(launcher.request, `Note: binary post-change files were skipped: "binary.bin".`) {
		t.Fatalf("review preamble missing from provider request: %q", launcher.request)
	}
	var output struct {
		ReviewSkipped []string `json:"review_skipped"`
	}
	if err := json.Unmarshal([]byte(readTestFile(t, stdout)), &output); err != nil {
		t.Fatal(err)
	}
	if len(output.ReviewSkipped) != 1 || output.ReviewSkipped[0] != "binary.bin" {
		t.Fatalf("review_skipped wire field = %#v", output.ReviewSkipped)
	}
	names := attachmentNamesFromReceipt(t, readTestFile(t, stdout))
	if len(names) != 3 || names[0] != "review.diff" {
		t.Fatalf("wire attachments=%v, want review.diff plus two post-change files", names)
	}
	humanOut, humanErr := newTestOutput(t), newTestOutput(t)
	if code := runAsk([]string{"codex", "review", "--review", "HEAD~1"}, humanOut, humanErr); code != exitOK {
		t.Fatalf("human exit=%d stderr=%s", code, readTestFile(t, humanErr))
	}
	if got := readTestFile(t, humanErr); !strings.Contains(got, `peer ask: Note: binary post-change files were skipped: "binary.bin".`) {
		t.Fatalf("human output omitted skipped binary note: %q", got)
	}
}

func TestAskReviewDiffOnlyAttachesOnlyTheDiff(t *testing.T) {
	repo := reviewGitFixture(t, 0)
	t.Chdir(repo)
	launcher, stdout, stderr := reviewHarness(t)
	if code := runAsk([]string{"codex", "review", "--review=HEAD~1", "--review-diff-only", "--json"}, stdout, stderr); code != exitOK {
		t.Fatalf("exit=%d stderr=%s", code, readTestFile(t, stderr))
	}
	if len(launcher.attachments) != 1 {
		t.Fatalf("captured attachments=%#v, want exactly review.diff", launcher.attachments)
	}
	names := attachmentNamesFromReceipt(t, readTestFile(t, stdout))
	if len(names) != 1 || names[0] != "review.diff" {
		t.Fatalf("wire attachments=%v, want exactly review.diff", names)
	}
}

func TestLoadReviewSourceAcceptsSingleAndExplicitRanges(t *testing.T) {
	repo := reviewGitFixture(t, 0)
	for _, input := range []string{"HEAD~1", "HEAD~1..HEAD", "HEAD~1...HEAD"} {
		t.Run(input, func(t *testing.T) {
			review, err := loadReviewSource(repo, input)
			if err != nil {
				t.Fatal(err)
			}
			if review.EndCommit == "" || len(review.Diff) == 0 || !strings.Contains(review.Range, "HEAD") {
				t.Fatalf("review source=%+v", review)
			}
		})
	}
}

func TestLoadReviewSourceKeepsGitWarningsOutOfReviewInputs(t *testing.T) {
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		command := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	run("init", "-q")
	for _, name := range []string{"first.txt", "second.txt"} {
		if err := os.WriteFile(filepath.Join(repo, name), []byte(strings.Repeat("unchanged line\n", 40)+"before\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run("add", ".")
	run("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "first")
	for _, pair := range [][2]string{{"first.txt", "renamed-first.txt"}, {"second.txt", "renamed-second.txt"}} {
		if err := os.Rename(filepath.Join(repo, pair[0]), filepath.Join(repo, pair[1])); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, pair[1]), []byte(strings.Repeat("unchanged line\n", 40)+"after\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run("add", "-A")
	run("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "second")
	run("config", "diff.renameLimit", "1")

	review, err := loadReviewSource(repo, "HEAD~1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(review.Diff), "diff --git ") {
		t.Fatalf("review.diff started with non-patch bytes: %q", review.Diff)
	}
	if strings.Contains(string(review.Diff), "warning:") {
		t.Fatalf("review.diff retained Git diagnostics: %q", review.Diff)
	}
	if len(review.Paths) != 2 || review.Paths[0] != "renamed-first.txt" || review.Paths[1] != "renamed-second.txt" {
		t.Fatalf("renamed paths = %q", review.Paths)
	}
}

func TestAskReviewUsesCommittedEndContentWhenHeadFileIsDirty(t *testing.T) {
	repo := reviewGitFixture(t, 0)
	if err := os.WriteFile(filepath.Join(repo, "changed.txt"), []byte("uncommitted\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	launcher, stdout, stderr := reviewHarness(t)
	if code := runAsk([]string{"codex", "review", "--review", "HEAD~1", "--json"}, stdout, stderr); code != exitOK {
		t.Fatalf("exit=%d stderr=%s", code, readTestFile(t, stderr))
	}
	found := false
	for _, data := range launcher.attachments {
		if string(data) == "after\n" {
			found = true
		}
	}
	if !found {
		t.Fatalf("dirty HEAD file did not use its committed review content: %#v", launcher.attachments)
	}
}

func TestAskReviewRefusesCountOverflowBeforeProvider(t *testing.T) {
	repo := reviewGitFixture(t, 65)
	t.Chdir(repo)
	launcher, stdout, stderr := reviewHarness(t)
	humanOut, humanErr := newTestOutput(t), newTestOutput(t)
	if code := runAsk([]string{"codex", "review", "--review", "HEAD~1"}, humanOut, humanErr); code != exitUsage {
		t.Fatalf("human exit=%d stderr=%s", code, readTestFile(t, humanErr))
	}
	if got := readTestFile(t, humanErr); !strings.Contains(got, "66 files") || !strings.Contains(got, "Use --review-diff-only") {
		t.Fatalf("human overflow refusal = %q", got)
	}
	if code := runAsk([]string{"codex", "review", "--review", "HEAD~1", "--json"}, stdout, stderr); code != exitUsage {
		t.Fatalf("exit=%d stderr=%s", code, readTestFile(t, stderr))
	}
	if launcher.calls != 0 {
		t.Fatalf("provider called %d times after overflow", launcher.calls)
	}
	var output askCLIError
	if err := json.Unmarshal([]byte(readTestFile(t, stdout)), &output); err != nil {
		t.Fatal(err)
	}
	if output.Error.Code != "review_refused" || !strings.Contains(output.Error.Message, "66 files") || !strings.Contains(output.Error.Message, "--review-diff-only") {
		t.Fatalf("overflow JSON=%s", readTestFile(t, stdout))
	}
}

func TestAskReviewBadRangeRefusesBeforeProvider(t *testing.T) {
	repo := reviewGitFixture(t, 0)
	t.Chdir(repo)
	launcher, stdout, stderr := reviewHarness(t)
	humanOut, humanErr := newTestOutput(t), newTestOutput(t)
	if code := runAsk([]string{"codex", "review", "--review", "not-a-revision"}, humanOut, humanErr); code != exitUsage {
		t.Fatalf("human exit=%d stderr=%s", code, readTestFile(t, humanErr))
	}
	if got := readTestFile(t, humanErr); !strings.Contains(got, "peer ask: review refused:") || !strings.Contains(got, "ambiguous argument") {
		t.Fatalf("human bad-range refusal = %q", got)
	}
	if code := runAsk([]string{"codex", "review", "--review", "not-a-revision", "--json"}, stdout, stderr); code != exitUsage {
		t.Fatalf("exit=%d stderr=%s", code, readTestFile(t, stderr))
	}
	if launcher.calls != 0 {
		t.Fatalf("provider called %d times for a bad range", launcher.calls)
	}
	var output askCLIError
	if err := json.Unmarshal([]byte(readTestFile(t, stdout)), &output); err != nil {
		t.Fatal(err)
	}
	if output.Error.Code != "review_refused" || !strings.Contains(output.Error.Message, "ambiguous argument") {
		t.Fatalf("bad-range JSON=%s", readTestFile(t, stdout))
	}
}

func TestAskReviewRefusesEmptyRangeBeforeProvider(t *testing.T) {
	repo := reviewGitFixture(t, 0)
	t.Chdir(repo)
	launcher, stdout, stderr := reviewHarness(t)
	if code := runAsk([]string{"codex", "review", "--review", "HEAD", "--json"}, stdout, stderr); code != exitUsage {
		t.Fatalf("exit=%d stderr=%s", code, readTestFile(t, stderr))
	}
	if launcher.calls != 0 {
		t.Fatalf("provider called %d times for an empty range", launcher.calls)
	}
	var output askCLIError
	if err := json.Unmarshal([]byte(readTestFile(t, stdout)), &output); err != nil {
		t.Fatal(err)
	}
	if output.Error.Code != "review_refused" || !strings.Contains(output.Error.Message, "range \"HEAD...HEAD\" has no changes") {
		t.Fatalf("empty-range JSON=%s", readTestFile(t, stdout))
	}
}

func TestAskReviewOversizedDiffDoesNotRecommendDiffOnly(t *testing.T) {
	repo := reviewGitFixture(t, 0)
	large := strings.Repeat("line\n", engage.AttachmentFileLimit/len("line\n")+1)
	if err := os.WriteFile(filepath.Join(repo, "changed.txt"), []byte(large), 0o600); err != nil {
		t.Fatal(err)
	}
	commit := exec.Command("git", "-C", repo, "add", "changed.txt")
	if output, err := commit.CombinedOutput(); err != nil {
		t.Fatalf("git add: %v\n%s", err, output)
	}
	commit = exec.Command("git", "-C", repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "oversized")
	if output, err := commit.CombinedOutput(); err != nil {
		t.Fatalf("git commit: %v\n%s", err, output)
	}
	t.Chdir(repo)
	launcher, stdout, stderr := reviewHarness(t)
	if code := runAsk([]string{"codex", "review", "--review", "HEAD~1", "--json"}, stdout, stderr); code != exitUsage {
		t.Fatalf("exit=%d stderr=%s", code, readTestFile(t, stderr))
	}
	if launcher.calls != 0 {
		t.Fatalf("provider called %d times for an oversized diff", launcher.calls)
	}
	var output askCLIError
	if err := json.Unmarshal([]byte(readTestFile(t, stdout)), &output); err != nil {
		t.Fatal(err)
	}
	if output.Error.Code != "review_refused" || !strings.Contains(output.Error.Message, "review.diff is") || strings.Contains(output.Error.Message, "Use --review-diff-only") || !strings.Contains(output.Error.Message, "cannot make this review set fit") {
		t.Fatalf("oversized-diff JSON=%s", readTestFile(t, stdout))
	}
}

func TestAskReviewCombinesExplicitAttachments(t *testing.T) {
	repo := reviewGitFixture(t, 0)
	if err := os.WriteFile(filepath.Join(repo, "extra.md"), []byte("explicit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(repo)
	launcher, stdout, stderr := reviewHarness(t)
	if code := runAsk([]string{"codex", "review", "--attach", "extra.md", "--review", "HEAD~1", "--json"}, stdout, stderr); code != exitOK {
		t.Fatalf("exit=%d stderr=%s", code, readTestFile(t, stderr))
	}
	if !strings.Contains(string(launcher.attachments["01-extra.md"]), "explicit") || launcher.attachments["review.diff"] == nil {
		t.Fatalf("explicit and review attachments did not compose: %#v", launcher.attachments)
	}
	names := attachmentNamesFromReceipt(t, readTestFile(t, stdout))
	if len(names) != 4 || names[0] != "01-extra.md" || names[1] != "review.diff" {
		t.Fatalf("wire attachments=%v, want explicit and review files", names)
	}
}

func TestAskReviewCountLimitDoesNotRecommendDiffOnlyWithSixtyFourExplicitAttachments(t *testing.T) {
	repo := reviewGitFixture(t, 0)
	args := []string{"codex", "review", "--review", "HEAD~1", "--json"}
	for i := 0; i < 64; i++ {
		name := fmt.Sprintf("explicit-%02d.txt", i)
		if err := os.WriteFile(filepath.Join(repo, name), []byte("explicit\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		args = append(args, "--attach", name)
	}
	t.Chdir(repo)
	launcher, stdout, stderr := reviewHarness(t)
	if code := runAsk(args, stdout, stderr); code != exitUsage {
		t.Fatalf("exit=%d stderr=%s", code, readTestFile(t, stderr))
	}
	if launcher.calls != 0 {
		t.Fatalf("provider called %d times after a combined-limit refusal", launcher.calls)
	}
	var output askCLIError
	if err := json.Unmarshal([]byte(readTestFile(t, stdout)), &output); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.Error.Message, "67 files") || !strings.Contains(output.Error.Message, "64 explicit attachment(s)") || !strings.Contains(output.Error.Message, "remove --attach files") || strings.Contains(output.Error.Message, "Use --review-diff-only") {
		t.Fatalf("combined-limit JSON=%s", readTestFile(t, stdout))
	}
}

func TestAskReviewRefusesOversizedPostChangeFileBeforeProvider(t *testing.T) {
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		command := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	run("init", "-q")
	before := strings.Repeat("line\n", engage.AttachmentFileLimit/len("line\n"))
	if err := os.WriteFile(filepath.Join(repo, "large.txt"), []byte(before), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "large.txt")
	run("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "first")
	if err := os.WriteFile(filepath.Join(repo, "large.txt"), []byte(before+"xy"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "large.txt")
	run("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "second")
	t.Chdir(repo)
	launcher, stdout, stderr := reviewHarness(t)
	if code := runAsk([]string{"codex", "review", "--review", "HEAD~1", "--json"}, stdout, stderr); code != exitUsage {
		t.Fatalf("exit=%d stderr=%s", code, readTestFile(t, stderr))
	}
	if launcher.calls != 0 {
		t.Fatalf("provider called %d times after a post-change file limit refusal", launcher.calls)
	}
	var output askCLIError
	if err := json.Unmarshal([]byte(readTestFile(t, stdout)), &output); err != nil {
		t.Fatal(err)
	}
	if output.Error.Code != "review_refused" || !strings.Contains(output.Error.Message, `post-change file "large.txt"`) || !strings.Contains(output.Error.Message, "Use --review-diff-only") {
		t.Fatalf("post-change limit JSON=%s", readTestFile(t, stdout))
	}
}

func TestReviewPathDecodersHandleCopyAndBinaryRenameRecords(t *testing.T) {
	paths, err := reviewChangedPaths([]byte("C100\x00old/main.go\x00new/main.go\x00"))
	if err != nil || len(paths) != 1 || paths[0] != "new/main.go" {
		t.Fatalf("copy paths = %q, %v", paths, err)
	}
	binaries, err := reviewBinaryPaths([]byte("-\t-\t\x00old.bin\x00new.bin\x00"))
	if err != nil || len(binaries) != 1 || binaries[0] != "new.bin" {
		t.Fatalf("binary rename paths = %q, %v", binaries, err)
	}
}

func TestAskReviewUsesRenamedPostChangePath(t *testing.T) {
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		command := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	run("init", "-q")
	if err := os.MkdirAll(filepath.Join(repo, "first"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "first", "main.go"), []byte("package sample\n\nfunc Value() string { return \"before\" }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "first")
	if err := os.MkdirAll(filepath.Join(repo, "second"), 0o700); err != nil {
		t.Fatal(err)
	}
	run("mv", "first/main.go", "second/main.go")
	if err := os.WriteFile(filepath.Join(repo, "second", "main.go"), []byte("package sample\n\nfunc Value() string { return \"after\" }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", "-A")
	run("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "second")
	t.Chdir(repo)
	launcher, stdout, stderr := reviewHarness(t)
	if code := runAsk([]string{"codex", "review", "--review", "HEAD~1", "--json"}, stdout, stderr); code != exitOK {
		t.Fatalf("exit=%d stderr=%s", code, readTestFile(t, stderr))
	}
	if got := string(launcher.attachments["review-01-second_main.go"]); !strings.Contains(got, "after") {
		t.Fatalf("renamed post-change file was not attached: %#v", launcher.attachments)
	}
	if !strings.Contains(launcher.request, `review-01-second_main.go = "second/main.go"`) {
		t.Fatalf("review preamble omitted renamed path: %q", launcher.request)
	}
}

func TestAskReviewNamesDuplicateBasenamesByRepositoryPath(t *testing.T) {
	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		command := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	run("init", "-q")
	if err := os.WriteFile(filepath.Join(repo, ".keep"), []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "first")
	for path, data := range map[string]string{"cmd/peer/main.go": "package peer\n", "internal/x/main.go": "package x\n"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(repo, path)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repo, path), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	run("add", ".")
	run("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "second")
	t.Chdir(repo)
	launcher, stdout, stderr := reviewHarness(t)
	if code := runAsk([]string{"codex", "review", "--review", "HEAD~1", "--json"}, stdout, stderr); code != exitOK {
		t.Fatalf("exit=%d stderr=%s", code, readTestFile(t, stderr))
	}
	want := map[string]string{
		"review-01-cmd_peer_main.go":   "package peer\n",
		"review-02-internal_x_main.go": "package x\n",
	}
	for name, data := range want {
		if got := string(launcher.attachments[name]); got != data {
			t.Fatalf("attachment %s = %q, want %q; all=%#v", name, got, data, launcher.attachments)
		}
	}
	for _, path := range []string{"cmd/peer/main.go", "internal/x/main.go"} {
		if !strings.Contains(launcher.request, `= "`+path+`"`) {
			t.Fatalf("review preamble omitted %q: %q", path, launcher.request)
		}
	}
}

func TestAskReviewSkipsSubmodulePointerChanges(t *testing.T) {
	child := t.TempDir()
	childRun := func(args ...string) {
		t.Helper()
		command := exec.Command("git", append([]string{"-C", child}, args...)...)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("child git %v: %v\n%s", args, err, output)
		}
	}
	childRun("init", "-q")
	if err := os.WriteFile(filepath.Join(child, "child.txt"), []byte("first\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	childRun("add", ".")
	childRun("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "first")
	childHead := func() string {
		output, err := exec.Command("git", "-C", child, "rev-parse", "HEAD").Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(output))
	}

	repo := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		command := exec.Command("git", append([]string{"-C", repo}, args...)...)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	run("init", "-q")
	run("update-index", "--add", "--cacheinfo", "160000,"+childHead()+",submodule")
	run("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "first")
	if err := os.WriteFile(filepath.Join(child, "child.txt"), []byte("second\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	childRun("add", ".")
	childRun("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "second")
	run("update-index", "--cacheinfo", "160000,"+childHead()+",submodule")
	run("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "second")

	t.Chdir(repo)
	launcher, stdout, stderr := reviewHarness(t)
	if code := runAsk([]string{"codex", "review", "--review", "HEAD~1", "--json"}, stdout, stderr); code != exitOK {
		t.Fatalf("exit=%d stderr=%s", code, readTestFile(t, stderr))
	}
	if launcher.attachments["review.diff"] == nil || strings.Contains(launcher.request, `review-01-submodule =`) {
		t.Fatalf("submodule pointer was not left to review.diff: attachments=%#v request=%q", launcher.attachments, launcher.request)
	}
	var output struct {
		ReviewSkipped []string `json:"review_skipped"`
	}
	if err := json.Unmarshal([]byte(readTestFile(t, stdout)), &output); err != nil {
		t.Fatal(err)
	}
	if len(output.ReviewSkipped) != 1 || output.ReviewSkipped[0] != "submodule" || !strings.Contains(launcher.request, `Note: submodule post-change files were skipped: "submodule".`) {
		t.Fatalf("submodule skip report = %#v request=%q", output.ReviewSkipped, launcher.request)
	}
}

func TestAskReviewComposesWithSeats(t *testing.T) {
	repo := reviewGitFixture(t, 0)
	t.Chdir(repo)
	_, stdout, stderr := reviewHarness(t)
	t.Setenv("PEER_ASK_LIMIT", "2")
	resolveAskLauncher = func(seat, model, effort string, _ func(string) string, _ io.Writer) (driver.Launcher, string, string, error) {
		return &multiTestLauncher{seat: driver.SeatID(seat)}, model, effort, nil
	}
	if code := runAsk([]string{"--seats", "codex,gemini", "review", "--review", "HEAD~1", "--json"}, stdout, stderr); code != exitOK {
		t.Fatalf("exit=%d stderr=%s", code, readTestFile(t, stderr))
	}
	var output struct {
		Voices []struct {
			Attachments []struct {
				Name string `json:"name"`
			} `json:"attachments"`
			Result struct {
				ResponseText string `json:"response_text"`
			} `json:"result"`
		} `json:"voices"`
	}
	if err := json.Unmarshal([]byte(readTestFile(t, stdout)), &output); err != nil {
		t.Fatal(err)
	}
	if len(output.Voices) != 2 {
		t.Fatalf("panel voices = %#v", output.Voices)
	}
	for i, voice := range output.Voices {
		if len(voice.Attachments) != 3 || voice.Attachments[0].Name != "review.diff" || !strings.Contains(voice.Result.ResponseText, "review.diff is the change HEAD~1...HEAD") {
			t.Fatalf("voice %d did not receive the complete review set: %#v", i, voice)
		}
	}
}

func TestDefaultAskHelpAlignsReviewOptions(t *testing.T) {
	help := defaultVerbHelp["ask"]
	for description := range map[string]bool{
		"attach a diff and the files it changed": true,
	} {
		line := ""
		for _, candidate := range strings.Split(help, "\n") {
			if strings.Contains(candidate, description) {
				line = candidate
				break
			}
		}
		if index := strings.Index(line, description); index != 39 {
			t.Fatalf("%q starts at byte %d in %q, want 39", description, index, line)
		}
	}
}
