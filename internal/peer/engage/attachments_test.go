package engage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/askbudget"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/role"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

func requireEngageSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
			t.Skipf("creating a symlink requires Windows Developer Mode or SeCreateSymbolicLinkPrivilege: %v", err)
		}
		t.Fatal(err)
	}
}

func TestAttachmentsFrozenCopiesAndSafeNames(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "nested")
	os.Mkdir(nested, 0700)
	name := "a\n--evil.txt"
	if runtime.GOOS == "windows" {
		name = "--evil.txt"
	}
	path := filepath.Join(root, name)
	os.WriteFile(path, []byte("original"), 0600)
	inputs, err := FreezeAttachments([]string{filepath.Join("..", name), filepath.Join("..", name)}, nested, root)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(path, []byte("changed"), 0600)
	os.Remove(path)
	for i := 0; i < 2; i++ {
		scratch := t.TempDir()
		metadata, brief, err := copyAttachments(scratch, inputs, false)
		if err != nil {
			t.Fatal(err)
		}
		if len(metadata) != 2 || metadata[0].Name == metadata[1].Name || strings.HasPrefix(metadata[0].Name, "--") || strings.Contains(brief, root) || strings.Contains(brief, "\n--evil") {
			t.Fatalf("unsafe metadata/preamble: %+v %q", metadata, brief)
		}
		for _, a := range metadata {
			b, e := os.ReadFile(filepath.Join(scratch, "attached", a.Name))
			if e != nil || string(b) != "original" {
				t.Fatalf("snapshot changed: %q %v", b, e)
			}
		}
		if err := verifyAttachments(scratch, metadata); err != nil {
			t.Fatal(err)
		}
		os.Chmod(filepath.Join(scratch, "attached", metadata[0].Name), 0600)
		os.WriteFile(filepath.Join(scratch, "attached", metadata[0].Name), []byte("tampered"), 0600)
		if verifyAttachments(scratch, metadata) == nil {
			t.Fatal("tampered durable copy admitted")
		}
	}
}

func TestAttachmentsBoundedAndConfined(t *testing.T) {
	root := t.TempDir()
	alias := filepath.Join(t.TempDir(), "workspace-alias")
	requireEngageSymlink(t, root, alias)
	os.WriteFile(filepath.Join(root, "alias-input"), []byte("inside"), 0600)
	if _, err := FreezeAttachments([]string{"alias-input"}, alias, root); err != nil {
		t.Fatalf("logical caller path inside canonical workspace refused: %v", err)
	}
	if _, err := FreezeAttachments([]string{filepath.Join(alias, "alias-input")}, root, root); err != nil {
		t.Fatalf("absolute logical caller path inside canonical workspace refused: %v", err)
	}
	outside := filepath.Join(t.TempDir(), "secret")
	os.WriteFile(outside, []byte("secret"), 0600)
	requireEngageSymlink(t, outside, filepath.Join(root, "escape"))
	os.Mkdir(filepath.Join(root, "dir"), 0700)
	for _, name := range []string{"escape", "dir"} {
		if _, err := FreezeAttachments([]string{name}, root, root); err == nil {
			t.Fatalf("accepted %s", name)
		}
	}
	for _, n := range []int{0, AttachmentFileLimit, AttachmentFileLimit + 1} {
		os.WriteFile(filepath.Join(root, "file"), bytes.Repeat([]byte("x"), n), 0600)
		got, err := FreezeAttachments([]string{"file"}, root, root)
		if n <= AttachmentFileLimit && (err != nil || len(got) != 1) {
			t.Fatalf("valid %d: %v", n, err)
		}
		if n > AttachmentFileLimit && err == nil {
			t.Fatal("file cap ignored")
		}
	}
	os.WriteFile(filepath.Join(root, "file"), bytes.Repeat([]byte("x"), AttachmentFileLimit), 0600)
	paths := make([]string, 9)
	for i := range paths {
		paths[i] = "file"
	}
	if _, err := FreezeAttachments(paths, root, root); err == nil || !strings.Contains(err.Error(), "total") {
		t.Fatalf("aggregate cap: %v", err)
	}
	paths = make([]string, 65)
	if _, err := FreezeAttachments(paths, root, root); err == nil {
		t.Fatal("count cap ignored")
	}
	os.WriteFile(filepath.Join(root, "small"), []byte("ok"), 0600)
	requireEngageSymlink(t, "small", filepath.Join(root, "internal"))
	if _, err := FreezeAttachments([]string{"internal"}, root, root); err != nil {
		t.Fatalf("contained symlink: %v", err)
	}
}

func TestAttachmentOutsideWorkspaceNamesGivenPathAndResolvedRoot(t *testing.T) {
	root := t.TempDir()
	alias := filepath.Join(t.TempDir(), "workspace-alias")
	requireEngageSymlink(t, root, alias)
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := FreezeAttachments([]string{outside}, alias, alias)
	if err == nil {
		t.Fatal("outside attachment was accepted")
	}
	resolved, resolveErr := filepath.EvalSymlinks(root)
	if resolveErr != nil {
		t.Fatal(resolveErr)
	}
	want := fmt.Sprintf("attachment 1 (%s) is outside %s: run peer from a folder that contains the file, or copy it in.", outside, resolved)
	if err.Error() != want {
		t.Fatalf("outside workspace error = %q\nwant %q", err, want)
	}
	var typed AttachmentOutsideWorkspace
	if !errors.As(err, &typed) || typed.Path != outside || typed.Workspace != resolved {
		t.Fatalf("outside workspace error lost typed custody: %#v", typed)
	}
}

func TestFreezeBytesRejectsFileLimit(t *testing.T) {
	_, err := FreezeBytes("review.diff", bytes.Repeat([]byte("x"), AttachmentFileLimit+1))
	var limit *AttachmentLimitError
	if !errors.As(err, &limit) || limit.Kind != "file" || limit.Name != "review.diff" || limit.Size != AttachmentFileLimit+1 || limit.Limit != AttachmentFileLimit {
		t.Fatalf("file limit error = %#v", err)
	}
}

func TestAddSyntheticAttachmentRejectsCountLimit(t *testing.T) {
	inputs := make([]FrozenAttachment, AttachmentCountLimit)
	for i := range inputs {
		inputs[i].Metadata.Name = fmt.Sprintf("input-%02d", i)
	}
	_, err := AddSyntheticAttachment(inputs, "review.diff", []byte("diff"))
	var limit *AttachmentLimitError
	if !errors.As(err, &limit) || limit.Kind != "count" || limit.Count != AttachmentCountLimit+1 || limit.Limit != AttachmentCountLimit {
		t.Fatalf("count limit error = %#v", err)
	}
}

func TestAddSyntheticAttachmentRejectsTotalLimit(t *testing.T) {
	inputs := make([]FrozenAttachment, 0, AttachmentTotalLimit/AttachmentFileLimit)
	for i := 0; i < AttachmentTotalLimit/AttachmentFileLimit; i++ {
		attachment, err := FreezeBytes(fmt.Sprintf("input-%02d", i), bytes.Repeat([]byte("x"), AttachmentFileLimit))
		if err != nil {
			t.Fatal(err)
		}
		inputs = append(inputs, attachment)
	}
	_, err := AddSyntheticAttachment(inputs, "review.diff", []byte("x"))
	var limit *AttachmentLimitError
	if !errors.As(err, &limit) || limit.Kind != "total" || limit.Name != "review.diff" || limit.Size != 1 || limit.Total != AttachmentTotalLimit+1 || limit.Limit != AttachmentTotalLimit {
		t.Fatalf("total limit error = %#v", err)
	}
}

func TestAddSyntheticAttachmentRejectsDuplicateName(t *testing.T) {
	attachment, err := FreezeBytes("review.diff", []byte("before"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = AddSyntheticAttachment([]FrozenAttachment{attachment}, "review.diff", []byte("after"))
	if err == nil || !strings.Contains(err.Error(), `attachment name "review.diff" is already in use`) {
		t.Fatalf("duplicate-name error = %v", err)
	}
}

func TestAttachmentsMintResumeUsesDurableCopies(t *testing.T) {
	root := t.TempDir()
	source := filepath.Join(root, "input")
	os.WriteFile(source, []byte("durable input"), 0600)
	inputs, err := FreezeAttachments([]string{"input"}, root, root)
	if err != nil {
		t.Fatal(err)
	}
	opts := testOpts(t, "read the attached input")
	opts.Attachments = inputs
	launcher := &briefDrivenLauncher{seat: "codex"}
	result, err := MintAsk(opts, launcher)
	if err != nil {
		t.Fatal(err)
	}
	row, err := registry.Load(opts.RegistryRoot, result.EngagementID)
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(source)
	opts.Attachments = nil
	completed, err := ResumeAsk(context.Background(), result.EngagementID, opts, launcher)
	if err != nil {
		t.Fatal(err)
	}
	if len(completed.Envelope.Attachments) != 1 || completed.Envelope.Attachments[0].Size != 13 {
		t.Fatalf("attachment envelope metadata %+v", completed.Envelope.Attachments)
	}
	brief, _ := os.ReadFile(row.Brief.Path)
	if !strings.Contains(string(brief), "- "+filepath.Join(*row.Workdir, "attached", "01-input")+" (") || strings.Contains(string(brief), source) ||
		!strings.Contains(string(brief), "names one of them by another path, read the copy here instead:") {
		t.Fatalf("durable brief %q", brief)
	}
	if _, err := ResumeAsk(context.Background(), result.EngagementID, opts, launcher); err == nil {
		t.Fatal("completed row relaunched")
	}
}

func TestAskPlanAdmissionErrorBoundaryRetainsUncertainIdentity(t *testing.T) {
	for _, scenario := range []struct {
		name     string
		err      error
		retained bool
	}{
		{"uncertain", fmt.Errorf("wrapped: %w", &askbudget.Error{Code: "budget_io_error", Uncertain: true}), true},
		{"refusal", &askbudget.Error{Code: "budget_exceeded"}, false},
		{"config", &askbudget.Error{Code: "budget_config_invalid"}, false},
		{"precommit", &askbudget.Error{Code: "budget_io_error"}, false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			opts := testOpts(t, "frozen caller request")
			calls := 0
			var request askbudget.AskPlanRequest
			opts.admitPlan = func(_ context.Context, root string, q askbudget.AskPlanRequest, _ askbudget.Policy) (askbudget.AskPlanAdmission, error) {
				calls++
				if root != opts.RegistryRoot {
					t.Fatal("admission routed outside shared root")
				}
				request = q
				return askbudget.AskPlanAdmission{Decision: askbudget.Decision{Admitted: true}}, scenario.err
			}
			first, second := &fakeLauncher{seat: "codex"}, &fakeLauncher{seat: "gemini"}
			plan, err := MintAskPlan(context.Background(), []AskOptions{opts, opts}, []driver.Launcher{first, second})
			if err != scenario.err || calls != 1 || first.capturedBrief != "" || second.capturedBrief != "" {
				t.Fatalf("error retried or dispatched: %v calls%d", err, calls)
			}
			if scenario.retained {
				if plan == nil || plan.ReservationState != "uncertain" || plan.ParentReady || plan.ParentID != request.ParentID || plan.RequestSHA256 != request.RequestSHA256 || len(plan.Children) != 2 || plan.Children[0].EngagementID != request.Children[0] || plan.Children[1].EngagementID != request.Children[1] {
					t.Fatalf("uncertain MintAskPlan lost caller identities/digest: %+v", plan)
				}
			} else if plan != nil {
				t.Fatalf("proven failure fabricated reservation: %+v", plan)
			}
			if _, e := os.Stat(opts.RegistryRoot); !os.IsNotExist(e) {
				t.Fatalf("errored admission created execution rows/state: %v", e)
			}
		})
	}
}

func TestMintAskPlan_NonEnforcedFenceChildAcceptsLegacyArtifactBrief(t *testing.T) {
	opts := testOpts(t, "review this plan child")
	opts.BudgetGetenv = func(key string) string {
		if key == "PEER_ASK_LIMIT" {
			return "off"
		}
		return ""
	}
	second := opts
	second.Seat = "gemini"
	launchers := []*fakeLauncher{
		{seat: "codex", fsHonorOnly: true},
		{seat: "gemini", fsHonorOnly: true},
	}

	plan, err := MintAskPlan(context.Background(), []AskOptions{opts, second}, []driver.Launcher{launchers[0], launchers[1]})
	if err != nil {
		t.Fatalf("MintAskPlan: %v", err)
	}
	if !plan.ParentReady || len(plan.Children) != 2 {
		t.Fatalf("mint did not produce two resumable children: %+v", plan)
	}

	for i, child := range plan.Children {
		row, err := registry.Load(opts.RegistryRoot, child.EngagementID)
		if err != nil {
			t.Fatalf("load child %d: %v", i, err)
		}
		if row.Workdir == nil || row.Fence[fence.SlatFS].Enforcement != fence.Honor {
			t.Fatalf("child %d did not retain the honor grant and workdir: %+v", i, row)
		}
		brief, err := os.ReadFile(row.Brief.Path)
		if err != nil {
			t.Fatalf("read child %d brief: %v", i, err)
		}
		if strings.Contains(string(brief), "ASSIGNED OUTPUT PATH") {
			t.Fatalf("fresh honor child %d received an artifact preamble: %q", i, brief)
		}
		if err := verifyAskManifest(opts.RegistryRoot, row, brief, launchers[i]); err != nil {
			t.Fatalf("fresh honor child %d did not verify: %v", i, err)
		}

		legacyBrief := briefArtifactPreamble(launchers[i], artifactPath(*row.Workdir, row.EngagementID)) + plan.Options[i].Request
		if err := verifyAskManifest(opts.RegistryRoot, row, []byte(legacyBrief), launchers[i]); err != nil {
			t.Fatalf("pre-sample0130 honor child %d did not verify its durable legacy brief: %v", i, err)
		}

		row.Fence[fence.SlatFS] = fence.SlatProfile{Mode: row.Fence[fence.SlatFS].Mode, Enforcement: fence.Brokered}
		if err := verifyAskManifest(opts.RegistryRoot, row, []byte(legacyBrief), launchers[i]); err != nil {
			t.Fatalf("pre-sample0130 brokered child %d did not verify its durable legacy brief: %v", i, err)
		}
	}
}

func TestOriginalRequestDropsWhatPeerPutInFront(t *testing.T) {
	scratch := t.TempDir()
	place := &project.Place{Dir: "/srv/app"}
	ran := testRole(t, nil, "")
	input := FrozenAttachment{Metadata: envelope.Attachment{Name: "01-a.txt", Size: 1, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("a")))}, data: []byte("a")}
	for _, inPrompt := range []bool{false, true} {
		folder := filepath.Join(scratch, fmt.Sprint(inPrompt))
		if err := os.Mkdir(folder, 0o700); err != nil {
			t.Fatal(err)
		}
		files, preamble, err := copyAttachments(folder, []FrozenAttachment{input}, inPrompt)
		if err != nil || preamble == "" {
			t.Fatal(preamble, err)
		}
		row := &registry.Row{EngagementID: "eng_01hzy8v2q3r4s5t6v7w8x9y0za", Workdir: &folder, Attachments: files, Project: place, ReadLimit: role.ReadProject, Role: roleRecord(ran)}
		brief := assignedArtifactPreamble(artifactPath(folder, row.EngagementID)) + projectPreamble(place, row.ReadLimit) + preamble + ran.Compose("the question")
		if request, persona, err := OriginalRequest(row, brief); request != "the question" || persona != ran.Persona || err != nil {
			t.Errorf("text in prompt %v: %q, role %q, %v", inPrompt, request, persona, err)
		}
	}
}
