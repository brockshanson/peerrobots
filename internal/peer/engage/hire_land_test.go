package engage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hireauth"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/testutil/fakecli"
)

type landLedger struct {
	mintLedgerProbe
	closes   []string
	closeErr error
}

func (l *landLedger) Close(_ context.Context, id, _ string) error {
	l.closes = append(l.closes, id)
	return l.closeErr
}

type landFixture struct {
	opts    HireOptions
	family  string
	voices  []string
	repo    string
	baseRef string
	ledger  *landLedger
}

func newLandFixture(t *testing.T, n int, terminal bool) *landFixture {
	t.Helper()
	opts, req := plannedFixture(t, n)
	opts.BaseRef = gitOutputForHarvest(t, opts.RepoRoot, "symbolic-ref", "--short", "HEAD")
	ledger := &landLedger{}
	original := plannedRuntime(t, ledger)
	var rt *hireauth.Runtime
	req.PrepareRuntime = func(ctx context.Context, c PlannedHireContext) (*hireauth.Runtime, error) {
		r, e := original(ctx, c)
		rt = r
		return r, e
	}
	res, err := MintPlannedHire(context.Background(), opts, &fakeLauncher{seat: "codex"}, req)
	if err != nil {
		t.Fatal(err)
	}
	cfg := rt.Config()
	opts.MCPConfig = &cfg
	opts.RepoRoot = cfg.RepositoryRoot
	opts.RegistryRoot = cfg.RegistryRoot
	opts.WorktreeRoot = cfg.WorktreeRoot
	opts.ArchiveRoot = cfg.ArchiveRoot
	opts.BlobRoot = cfg.BlobRoot
	opts.EnvelopeRoot = cfg.EnvelopeRoot
	opts.LogDir = cfg.LogDir
	fx := &landFixture{opts: opts, family: res.EngagementID, repo: cfg.RepositoryRoot, ledger: ledger}
	fx.baseRef = gitOutputForHarvest(t, fx.repo, "symbolic-ref", "HEAD")
	if n == 1 {
		fx.voices = []string{res.EngagementID}
	}
	for _, v := range res.Voices {
		fx.voices = append(fx.voices, v.EngagementID)
	}
	for i, id := range fx.voices {
		commitInWorktree(t, fx.workdir(t, id), fmt.Sprintf("voice-%d.txt", i))
	}
	if !terminal {
		return fx
	}
	h3Terminal(t, opts, res, n)
	if n > 1 {
		fx.opts.mcpJudge = &h3Judge{}
		if _, err := FinishParent(context.Background(), fx.opts, h3Events(t, fx.opts), fx.family); err != nil {
			t.Fatal(err)
		}
	}
	return fx
}

func (fx *landFixture) workdir(t *testing.T, id string) string {
	t.Helper()
	row, err := registry.Load(fx.opts.RegistryRoot, id)
	if err != nil || row.Workdir == nil {
		t.Fatalf("voice %s has no workdir: %v", id, err)
	}
	return *row.Workdir
}

func (fx *landFixture) tip(t *testing.T, ref string) string {
	t.Helper()
	return gitOutputForHarvest(t, fx.repo, "rev-parse", ref)
}

func (fx *landFixture) branch(t *testing.T, id string) string {
	t.Helper()
	row, err := registry.Load(fx.opts.RegistryRoot, id)
	if err != nil {
		t.Fatal(err)
	}
	return "refs/heads/hire/" + row.Seat + "-" + id
}

func validateHireLand(t *testing.T, value interface{}) {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node unavailable for schema validation")
	}
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	root, _ := filepath.Abs("../../..")
	script := `const fs=require('fs');const Ajv=require('ajv/dist/2020');const ajv=new Ajv({strict:false});const v=ajv.compile(JSON.parse(fs.readFileSync('schemas/peer-hire-land.v1.json')));const r=JSON.parse(fs.readFileSync(0,'utf8'));if(!v(r))throw Error(JSON.stringify(v.errors));`
	cmd := exec.Command(node, "-e", script)
	cmd.Dir = root
	cmd.Stdin = strings.NewReader(string(raw))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("hire land object violates schemas/peer-hire-land.v1.json: %v %s\n%s", err, out, raw)
	}
}

func TestHireLand_HappyPaths(t *testing.T) {
	for _, tc := range []struct {
		name     string
		voices   int
		override int
		source   string
		keep     bool
	}{
		{name: "one voice", voices: 1, override: -1, source: "sole_voice"},
		{name: "two voices winner", voices: 2, override: -1, source: "winner"},
		{name: "two voices override", voices: 2, override: 1, source: "override"},
		{name: "one voice kept", voices: 1, override: -1, source: "sole_voice", keep: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newLandFixture(t, tc.voices, true)
			chosen := fx.voices[0]
			lo := HireLandOptions{KeepWorktree: tc.keep}
			if tc.override >= 0 {
				chosen = fx.voices[tc.override]
				lo.Voice = chosen
			}
			voiceTip := fx.tip(t, fx.branch(t, chosen))
			baseBefore := fx.tip(t, fx.baseRef)
			workdirs := map[string]string{}
			for _, id := range fx.voices {
				workdirs[id] = fx.workdir(t, id)
			}
			preview, err := PreviewHireLand(context.Background(), fx.opts, fx.voices[0], lo)
			if err != nil {
				t.Fatal(err)
			}
			validateHireLand(t, preview)
			if preview.VoiceEngagementID != chosen || preview.VoiceSource != tc.source || preview.BaseRef != fx.baseRef || preview.BaseOID != baseBefore || preview.VoiceOID != voiceTip || preview.RefMove != "merge_ff_only" {
				t.Fatalf("preview = %+v", preview)
			}
			if preview.Diffstat.Files == 0 || preview.Diffstat.Insertions == 0 {
				t.Fatalf("preview diffstat = %+v", preview.Diffstat)
			}
			if HireLandBinding(preview) != preview.PreviewID+":"+preview.EffectsDigest || len(preview.EffectsDigest) != 64 {
				t.Fatalf("binding = %q", HireLandBinding(preview))
			}
			if fx.tip(t, fx.baseRef) != baseBefore || len(fx.ledger.closes) != 0 {
				t.Fatal("preview changed state")
			}
			receipt, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, HireLandOptions{})
			if err != nil {
				t.Fatal(err)
			}
			validateHireLand(t, receipt)
			if got := fx.tip(t, fx.baseRef); got != voiceTip || receipt.BaseOIDAfter != voiceTip || receipt.BaseOIDBefore != baseBefore {
				t.Fatalf("base = %s want %s; receipt %+v", got, voiceTip, receipt)
			}
			gitOutputForHarvest(t, fx.repo, "cat-file", "-e", voiceTip+"^{commit}")
			branchLeft := gitOutputForHarvest(t, fx.repo, "for-each-ref", fx.branch(t, chosen))
			if tc.keep == (branchLeft == "") {
				t.Fatalf("landed branch after land (keep=%v): %q", tc.keep, branchLeft)
			}
			if len(fx.ledger.closes) != 1 || receipt.Bead.Status != "closed" {
				t.Fatalf("closes = %v bead = %+v", fx.ledger.closes, receipt.Bead)
			}
			if len(receipt.Worktrees) != tc.voices {
				t.Fatalf("worktrees = %+v", receipt.Worktrees)
			}
			for _, w := range receipt.Worktrees {
				wantStatus, wantBranch := "kept", "branch_kept"
				if w.EngagementID == chosen && !tc.keep {
					wantStatus, wantBranch = "removed", "branch_deleted"
				}
				if _, statErr := os.Stat(workdirs[w.EngagementID]); (statErr == nil) != (wantStatus == "kept") {
					t.Fatalf("worktree %s on disk = %v, want status %s", w.EngagementID, statErr, wantStatus)
				}
				if w.Status != wantStatus || w.Proof != "archived" || w.Branch != wantBranch || (w.Reason != nil) != (wantStatus == "removed") || w.Archive == nil {
					t.Fatalf("worktree result = %+v", w)
				}
				if w.Reason != nil && !strings.Contains(*w.Reason, "ignored files included, are in "+w.Archive.TarPath) {
					t.Fatalf("worktree result = %+v", w)
				}
				for _, p := range landArchiveFiles(t, w.Archive) {
					if _, err := os.Stat(p); err != nil {
						t.Fatalf("archive missing: %v", err)
					}
				}
			}
			for _, id := range append([]string{fx.family}, fx.voices...) {
				row, err := registry.Load(fx.opts.RegistryRoot, id)
				if err != nil || row.HarvestedAt == nil || *row.HarvestedAt == "" {
					t.Fatalf("landed hire %s still waits to be looked at: %+v %v", id, row, err)
				}
			}
			again, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, HireLandOptions{})
			if err != nil {
				t.Fatal(err)
			}
			first, _ := json.Marshal(receipt)
			second, _ := json.Marshal(again)
			if string(first) != string(second) || len(fx.ledger.closes) != 1 {
				t.Fatalf("replay differs:\n%s\n%s", first, second)
			}
		})
	}
}

func TestHireLandPreviewDigestBindsDiffstat(t *testing.T) {
	fx := newLandFixture(t, 1, true)
	preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	original := preview.EffectsDigest
	preview.Diffstat.Insertions++
	if got := landDigest(preview); got == original {
		t.Fatalf("diffstat mutation left effects digest unchanged: %s", got)
	}
}

func TestHireLand_RefusesPostRunFenceDowngrade(t *testing.T) {
	fx := newLandFixture(t, 1, true)
	voice := fx.voices[0]
	env, err := envelope.LoadLatest(fx.opts.EnvelopeRoot, voice)
	if err != nil {
		t.Fatal(err)
	}
	env.Fence = fence.Profile(fence.HonorAll(map[fence.Slat]string{
		fence.SlatFS:       "worktree",
		fence.SlatLedger:   "none",
		fence.SlatNet:      "deny",
		fence.SlatServices: "deny",
		fence.SlatSecrets:  "deny",
	}, "fixture post-run hash mismatch", fence.ReasonUnmeasured))
	env.FenceBasis = fence.BasisApplied
	env.FenceDowngrade = postRunHashDowngradeRecord(fence.Request{
		fence.SlatFS:       "worktree",
		fence.SlatLedger:   "none",
		fence.SlatNet:      "deny",
		fence.SlatServices: "deny",
		fence.SlatSecrets:  "deny",
	})
	if _, _, err := envelope.Store(fx.opts.EnvelopeRoot, env); err != nil {
		t.Fatal(err)
	}

	baseBefore := fx.tip(t, fx.baseRef)
	_, err = PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
	if got := landCode(err); got != LandPostRunFenceDowngraded {
		t.Fatalf("land refusal = %q (%v), want %q", got, err, LandPostRunFenceDowngraded)
	}
	if got := fx.tip(t, fx.baseRef); got != baseBefore {
		t.Fatalf("base changed despite post-run downgrade: got %s, want %s", got, baseBefore)
	}
}

func TestHireLand_TaintedHireRefusesNudgeAndLand(t *testing.T) {
	fx := newLandFixture(t, 1, true)
	voice := fx.voices[0]
	if _, err := registry.Update(fx.opts.RegistryRoot, voice, func(row *registry.Row) error {
		row.State = registry.StateError
		row.Fence = postRunHashDowngrade(fence.Request{
			fence.SlatFS:       "worktree",
			fence.SlatLedger:   "none",
			fence.SlatNet:      "deny",
			fence.SlatServices: "deny",
			fence.SlatSecrets:  "deny",
		})
		row.PostRunFenceDowngrade = postRunHashDowngradeRecord(fence.Request{
			fence.SlatFS:       "worktree",
			fence.SlatLedger:   "none",
			fence.SlatNet:      "deny",
			fence.SlatServices: "deny",
			fence.SlatSecrets:  "deny",
		})
		return nil
	}); err != nil {
		t.Fatalf("taint voice: %v", err)
	}

	_, err := Nudge(context.Background(), voice, "clean follow-up cannot launder the prior turn", NudgeOptions{
		RegistryRoot: fx.opts.RegistryRoot,
		EnvelopeRoot: fx.opts.EnvelopeRoot,
		BlobRoot:     fx.opts.BlobRoot,
		LogDir:       fx.opts.LogDir,
	})
	var nudgeErr *NudgeAdmissionError
	if !errors.As(err, &nudgeErr) || nudgeErr.Reason != "post_run_binary_identity_changed" {
		t.Fatalf("nudge error = %v, want typed post-run taint refusal", err)
	}

	baseBefore := fx.tip(t, fx.baseRef)
	_, err = PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
	if got := landCode(err); got != LandPostRunFenceDowngraded {
		t.Fatalf("land refusal = %q (%v), want %q", got, err, LandPostRunFenceDowngraded)
	}
	if got := fx.tip(t, fx.baseRef); got != baseBefore {
		t.Fatalf("base changed despite durable post-run taint: got %s, want %s", got, baseBefore)
	}
}

func TestHireLand_RefusesUnreadableEnvelope(t *testing.T) {
	for _, tc := range []struct {
		name  string
		write func(t *testing.T, path string)
	}{
		{name: "missing", write: func(t *testing.T, path string) {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "corrupt", write: func(t *testing.T, path string) {
			if err := os.WriteFile(path, []byte("{"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newLandFixture(t, 1, true)
			voice := fx.voices[0]
			path := filepath.Join(fx.opts.EnvelopeRoot, voice, "1.json")
			tc.write(t, path)
			baseBefore := fx.tip(t, fx.baseRef)
			_, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
			if got := landCode(err); got != LandEnvelopeUnreadable {
				t.Fatalf("land refusal = %q (%v), want %q", got, err, LandEnvelopeUnreadable)
			}
			if got := fx.tip(t, fx.baseRef); got != baseBefore {
				t.Fatalf("base changed despite unreadable receipt: got %s, want %s", got, baseBefore)
			}
		})
	}
}

func landCode(err error) string {
	if r, ok := AsHireLandRefusal(err); ok {
		return r.Code
	}
	return fmt.Sprintf("not a refusal: %v", err)
}

func TestHireLand_Refusals(t *testing.T) {
	commitOnBase := func(t *testing.T, fx *landFixture) {
		if err := os.WriteFile(filepath.Join(fx.repo, "base.txt"), []byte("moved\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		gitOutputForHarvest(t, fx.repo, "add", "base.txt")
		gitOutputForHarvest(t, fx.repo, "commit", "-qm", "base moved")
	}
	for _, tc := range []struct {
		name          string
		terminal      bool
		beforePreview func(*testing.T, *landFixture, *HireLandOptions)
		beforeApply   func(*testing.T, *landFixture, *HireLandOptions, *string)
		want          string
	}{
		{name: "not terminal", terminal: false, want: LandNotTerminal},
		{name: "not a member", terminal: true, beforePreview: func(t *testing.T, fx *landFixture, lo *HireLandOptions) {
			lo.Voice = "eng_00000000000000000000000000"
		}, want: LandNotAMember},
		{name: "base moved before preview", terminal: true, beforePreview: func(t *testing.T, fx *landFixture, _ *HireLandOptions) {
			commitOnBase(t, fx)
		}, want: LandBaseMoved},
		{name: "base moved after preview", terminal: true, beforeApply: func(t *testing.T, fx *landFixture, _ *HireLandOptions, _ *string) {
			commitOnBase(t, fx)
		}, want: LandBaseMoved},
		{name: "voice moved", terminal: true, beforeApply: func(t *testing.T, fx *landFixture, _ *HireLandOptions, _ *string) {
			commitInWorktree(t, fx.workdir(t, fx.voices[0]), "late.txt")
		}, want: LandVoiceMoved},
		{name: "not fast forward", terminal: true, beforePreview: func(t *testing.T, fx *landFixture, _ *HireLandOptions) {
			dir := fx.workdir(t, fx.voices[0])
			orphan := gitOutputForHarvest(t, dir, "commit-tree", "HEAD^{tree}", "-m", "orphan")
			gitOutputForHarvest(t, dir, "reset", "-q", "--hard", orphan)
		}, want: LandNotFastForward},
		{name: "target dirty", terminal: true, beforePreview: func(t *testing.T, fx *landFixture, _ *HireLandOptions) {
			if err := os.WriteFile(filepath.Join(fx.repo, "README.md"), []byte("dirty\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, want: LandTargetDirty},
		{name: "base checked out elsewhere", terminal: true, beforePreview: func(t *testing.T, fx *landFixture, _ *HireLandOptions) {
			gitOutputForHarvest(t, fx.repo, "checkout", "-q", "--detach")
			gitOutputForHarvest(t, fx.repo, "worktree", "add", "-q", filepath.Join(t.TempDir(), "other"), strings.TrimPrefix(fx.baseRef, "refs/heads/"))
		}, want: LandBaseCheckedOutElsewhere},
		{name: "base not checked out", terminal: true, beforePreview: func(t *testing.T, fx *landFixture, _ *HireLandOptions) {
			gitOutputForHarvest(t, fx.repo, "checkout", "-q", "--detach")
		}, want: LandBaseNotCheckedOut},
		{name: "preview expired", terminal: true, beforeApply: func(t *testing.T, fx *landFixture, lo *HireLandOptions, _ *string) {
			lo.Now = func() time.Time { return time.Now().Add(HireLandPreviewTTL + time.Minute) }
		}, want: LandPreviewExpired},
		{name: "preview unknown", terminal: true, beforeApply: func(t *testing.T, fx *landFixture, _ *HireLandOptions, id *string) {
			*id = "lnd_" + strings.Repeat("0", 32)
		}, want: LandPreviewUnknown},
		{name: "preview altered", terminal: true, beforeApply: func(t *testing.T, fx *landFixture, _ *HireLandOptions, id *string) {
			path := filepath.Join(landStateDir(fx.opts), *id+".preview.json")
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(strings.Replace(string(data), "merge_ff_only", "update_ref", 1)), 0o644); err != nil {
				t.Fatal(err)
			}
		}, want: LandPreviewUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newLandFixture(t, 1, tc.terminal)
			lo := HireLandOptions{}
			if tc.beforePreview != nil {
				tc.beforePreview(t, fx, &lo)
			}
			baseBefore := fx.tip(t, fx.baseRef)
			preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, lo)
			if tc.beforeApply == nil {
				if landCode(err) != tc.want {
					t.Fatalf("preview refusal = %s, want %s", landCode(err), tc.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			id := preview.PreviewID
			applyOpts := HireLandOptions{}
			tc.beforeApply(t, fx, &applyOpts, &id)
			baseBefore = fx.tip(t, fx.baseRef)
			_, err = ApplyHireLand(context.Background(), fx.opts, fx.family, id, applyOpts)
			if landCode(err) != tc.want {
				t.Fatalf("apply refusal = %s, want %s", landCode(err), tc.want)
			}
			if fx.tip(t, fx.baseRef) != baseBefore || len(fx.ledger.closes) != 0 {
				t.Fatal("refused apply changed the base or the bead")
			}
			if _, err := os.Stat(fx.workdir(t, fx.voices[0])); err != nil {
				t.Fatalf("refused apply removed a worktree: %v", err)
			}
			if _, err := os.Stat(filepath.Join(landStateDir(fx.opts), preview.PreviewID+".journal.jsonl")); !os.IsNotExist(err) {
				t.Fatalf("refused apply journaled: %v", err)
			}
		})
	}
}

type editingLauncher struct{ *fakeLauncher }

func (l editingLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	if err := os.WriteFile(filepath.Join(*e.Workdir, "feature.txt"), []byte(e.EngagementID+"\n"), 0o644); err != nil {
		return nil, err
	}
	return l.fakeLauncher.Invoke(ctx, e, brief)
}

func plainHire(t *testing.T, repo, base string) (HireOptions, *HireResult, *landLedger) {
	t.Helper()
	ledger := &landLedger{}
	opts := testHireOpts(t, repo)
	opts.BaseRef, opts.BeadRunner = base, ledger
	result, err := Hire(context.Background(), opts, editingLauncher{&fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}})
	if err != nil {
		t.Fatal(err)
	}
	opts.BaseRef = ""
	return opts, result, ledger
}

func TestHireLand_PlainHireLandsOnTheBranchItStartedFrom(t *testing.T) {
	repo := gitTestRepo(t)
	branch := gitOutputForHarvest(t, repo, "symbolic-ref", "HEAD")
	before := gitOutputForHarvest(t, repo, "rev-parse", "HEAD")
	opts, result, ledger := plainHire(t, repo, "")
	id := result.Voices[0].EngagementID
	row, err := registry.Load(opts.RegistryRoot, id)
	if err != nil || row.BaseBranch != branch || row.BaseCommit != before {
		t.Fatalf("recorded base = %q at %q, err %v; want %q at %q", row.BaseBranch, row.BaseCommit, err, branch, before)
	}
	preview, err := PreviewHireLand(context.Background(), opts, id, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	validateHireLand(t, preview)
	if preview.BaseRef != branch || preview.RecordedBaseOID != before || preview.VoiceOID == before {
		t.Fatalf("preview = %+v", preview)
	}
	if got := gitOutputForHarvest(t, repo, "rev-parse", "HEAD"); got != before {
		t.Fatalf("preview moved %s to %s", branch, got)
	}
	receipt, err := ApplyHireLand(context.Background(), opts, id, preview.PreviewID, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	validateHireLand(t, receipt)
	if got := gitOutputForHarvest(t, repo, "rev-parse", branch); got != preview.VoiceOID {
		t.Fatalf("%s = %s, want the hire's tip %s", branch, got, preview.VoiceOID)
	}
	if data, err := os.ReadFile(filepath.Join(repo, "feature.txt")); err != nil || string(data) != id+"\n" {
		t.Fatalf("landed file = %q, %v", data, err)
	}
	if len(ledger.closes) != 1 {
		t.Fatalf("bead closes = %v", ledger.closes)
	}
}

type sparseLauncher struct{ editingLauncher }

func (l sparseLauncher) Invoke(ctx context.Context, e *driver.Engagement, brief string) (*envelope.Envelope, error) {
	if err := os.MkdirAll(filepath.Join(*e.Workdir, "left-out"), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(*e.Workdir, "left-out", "new.txt"), []byte("new\n"), 0o644); err != nil {
		return nil, err
	}
	return l.editingLauncher.Invoke(ctx, e, brief)
}

func TestHireLand_SparseCheckoutKeepsTheWholeHire(t *testing.T) {
	repo := gitTestRepo(t)
	for _, name := range []string{"left-out/old.txt", "in/old.txt"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(repo, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		commitInWorktree(t, repo, name)
	}
	gitOutputForHarvest(t, repo, "sparse-checkout", "set", "in")
	opts := testHireOpts(t, repo)
	opts.BeadRunner = &landLedger{}
	result, err := Hire(context.Background(), opts, sparseLauncher{editingLauncher{&fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}}})
	if err != nil {
		t.Fatal(err)
	}
	id := result.Voices[0].EngagementID
	row, err := registry.Load(opts.RegistryRoot, id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(*row.Workdir, "left-out", "old.txt")); !os.IsNotExist(err) {
		t.Fatalf("the hire's folder is not sparse, so the test shows nothing: %v", err)
	}
	preview, err := PreviewHireLand(context.Background(), opts, id, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := ApplyHireLand(context.Background(), opts, id, preview.PreviewID, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(receipt.Worktrees) != 1 || receipt.Worktrees[0].Status != "removed" {
		t.Errorf("worktrees = %+v", receipt.Worktrees)
	}
	files := strings.Fields(gitOutputForHarvest(t, repo, "ls-tree", "-r", "--name-only", "HEAD"))
	for _, want := range []string{"left-out/old.txt", "left-out/new.txt", "in/old.txt", "feature.txt"} {
		if !slices.Contains(files, want) {
			t.Errorf("the landed commit lacks %s: %v", want, files)
		}
	}
}

func TestHireLand_PlainHireNeverMovesAnotherBranch(t *testing.T) {
	for _, tc := range []struct {
		name, base string
		before     []string
		after      func(t *testing.T, repo string, opts *HireOptions)
		want       string
	}{
		{name: "hired from a commit", base: "HEAD~0", want: LandNoRecordedBase},
		{name: "hired from a detached checkout", before: []string{"checkout", "-q", "--detach"}, want: LandNoRecordedBase},
		{name: "hired from a tag", before: []string{"tag", "v0"}, base: "v0", want: LandNoRecordedBase},
		{name: "another branch checked out since", after: func(t *testing.T, repo string, _ *HireOptions) {
			gitOutputForHarvest(t, repo, "checkout", "-q", "-b", "other")
		}, want: LandBaseNotCheckedOut},
		{name: "run from another repository", after: func(t *testing.T, _ string, opts *HireOptions) {
			opts.RepoRoot = gitTestRepo(t)
		}, want: LandVoiceMoved},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := gitTestRepo(t)
			if tc.before != nil {
				gitOutputForHarvest(t, repo, tc.before...)
			}
			opts, result, _ := plainHire(t, repo, tc.base)
			if tc.after != nil {
				tc.after(t, repo, &opts)
			}
			refs := gitOutputForHarvest(t, repo, "for-each-ref")
			_, err := PreviewHireLand(context.Background(), opts, result.Voices[0].EngagementID, HireLandOptions{})
			if landCode(err) != tc.want {
				t.Fatalf("refusal = %s (%v), want %s", landCode(err), err, tc.want)
			}
			if got := gitOutputForHarvest(t, repo, "for-each-ref"); got != refs {
				t.Fatalf("a refused preview moved a ref:\n%s\n%s", refs, got)
			}
		})
	}
}

func TestHireLand_RowWithoutABaseBranchIsRefused(t *testing.T) {
	opts, result, _ := plainHire(t, gitTestRepo(t), "")
	id := result.Voices[0].EngagementID
	if _, err := registry.Update(opts.RegistryRoot, id, func(r *registry.Row) error {
		r.BaseBranch = ""
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := PreviewHireLand(context.Background(), opts, id, HireLandOptions{}); landCode(err) != LandNoRecordedBase {
		t.Fatalf("refusal = %s", landCode(err))
	}
}

var errLandCrash = errors.New("injected crash")

func TestHireLand_CrashAtEveryStepConverges(t *testing.T) {
	for _, step := range []string{"started", "ref_move", "ref_moved", "bead_close", "bead_closed", "archive_completed", "landed_worktree_removed", "worktrees_archived"} {
		t.Run(step, func(t *testing.T) {
			fx := newLandFixture(t, 2, true)
			voiceTip := fx.tip(t, fx.branch(t, fx.voices[0]))
			preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
			if err != nil {
				t.Fatal(err)
			}
			crash := HireLandOptions{crashAfter: func(s string) error {
				if s == step {
					return errLandCrash
				}
				return nil
			}}
			if _, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, crash); !errors.Is(err, errLandCrash) {
				t.Fatalf("crash not injected: %v", err)
			}
			receipt, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, HireLandOptions{})
			if err != nil {
				t.Fatalf("resume after %s: %v", step, err)
			}
			if fx.tip(t, fx.baseRef) != voiceTip || receipt.Outcome != "landed" {
				t.Fatalf("resume did not land: %+v", receipt)
			}
			if len(fx.ledger.closes) != 1 {
				t.Fatalf("bead closed %d times", len(fx.ledger.closes))
			}
			for _, w := range receipt.Worktrees {
				want := "kept"
				if w.EngagementID == fx.voices[0] {
					want = "removed"
				}
				if w.Status != want || w.Archive == nil {
					t.Fatalf("worktree result after %s: %+v", step, w)
				}
				for _, p := range landArchiveFiles(t, w.Archive) {
					if _, err := os.Stat(p); err != nil {
						t.Fatalf("archive after %s missing: %v", step, err)
					}
				}
			}
			replay, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, HireLandOptions{})
			if err != nil {
				t.Fatal(err)
			}
			a, _ := json.Marshal(receipt)
			b, _ := json.Marshal(replay)
			if string(a) != string(b) {
				t.Fatalf("replay differs:\n%s\n%s", a, b)
			}
		})
	}
}

func TestHireLand_NeverTouchesRemotes(t *testing.T) {
	fx := newLandFixture(t, 2, true)
	gitOutputForHarvest(t, fx.repo, "remote", "add", "origin", filepath.Join(t.TempDir(), "nowhere.git"))
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	shim := t.TempDir()
	log := filepath.Join(shim, "git.log")
	fakecli.Install(t, shim, "git", fakecli.Config{PassThrough: realGit, Record: &fakecli.Record{Path: log, Append: true, Args: "space"}})
	t.Setenv("PATH", shim+string(os.PathListSeparator)+os.Getenv("PATH"))
	preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	_, applyErr := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, HireLandOptions{})
	data, err := os.ReadFile(log)
	if err != nil || len(data) == 0 {
		t.Fatalf("git shim saw nothing: %v", err)
	}
	forbidden := map[string]bool{"push": true, "fetch": true, "pull": true, "remote": true, "ls-remote": true, "clone": true, "send-pack": true, "fetch-pack": true}
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		for _, word := range strings.Fields(line) {
			if forbidden[word] {
				t.Fatalf("land invoked a remote git operation: git %s", line)
			}
		}
	}
	if applyErr != nil {
		t.Fatal(applyErr)
	}
}

func TestHireLand_HeldLockRefusesSecondApply(t *testing.T) {
	fx := newLandFixture(t, 1, true)
	preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	release, err := landAcquire(landStateDir(fx.opts), landFamilyKey(fx.family))
	if err != nil {
		t.Fatal(err)
	}
	_, err = ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, HireLandOptions{})
	if landCode(err) != LandApplyInProgress || len(fx.ledger.closes) != 0 || fx.tip(t, fx.baseRef) != preview.BaseOID {
		t.Fatalf("apply under a held lock: %s closes=%d", landCode(err), len(fx.ledger.closes))
	}
	release()
	if _, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, HireLandOptions{}); err != nil {
		t.Fatal(err)
	}
}

func TestHireLand_RunnerErrorIsUnconfirmedAndNeverRetried(t *testing.T) {
	fx := newLandFixture(t, 1, true)
	fx.ledger.closeErr = errors.New("bd: connection reset after write")
	preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Bead.Status != "close_unconfirmed" || receipt.Bead.Error == nil || !strings.Contains(*receipt.Bead.Error, "connection reset") {
		t.Fatalf("bead = %+v", receipt.Bead)
	}
	validateHireLand(t, receipt)
	fx.ledger.closeErr = nil
	if _, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, HireLandOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(fx.ledger.closes) != 1 {
		t.Fatalf("runner called %d times", len(fx.ledger.closes))
	}
}

func TestHireLand_TornJournalTailIsRecovered(t *testing.T) {
	fx := newLandFixture(t, 1, true)
	preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(landStateDir(fx.opts), preview.PreviewID+".journal.jsonl")
	if err := os.WriteFile(journal, []byte("{\"step\":\"started\",\"at\":\"2026-12-07T00:00:00Z\"}\n{\"step\":\"ref_mo"), 0o644); err != nil {
		t.Fatal(err)
	}
	receipt, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Outcome != "landed" || fx.tip(t, fx.baseRef) != preview.VoiceOID || len(fx.ledger.closes) != 1 {
		t.Fatalf("receipt = %+v", receipt)
	}
}

func TestHireLand_DirectoryIsSyncedAfterCreateAndRename(t *testing.T) {
	fx := newLandFixture(t, 1, true)
	preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	original := landSyncDir
	t.Cleanup(func() { landSyncDir = original })
	var synced []string
	landSyncDir = func(dir string) error {
		synced = append(synced, dir)
		return original(dir)
	}
	if _, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, HireLandOptions{}); err != nil {
		t.Fatal(err)
	}
	dir := landStateDir(fx.opts)
	archive, _ := filepath.Abs(fx.opts.ArchiveRoot)
	want := []string{dir, dir, archive, dir}
	if strings.Join(synced, "|") != strings.Join(want, "|") {
		t.Fatalf("directory syncs = %v, want claim rename, journal create, archive, receipt rename: %v", synced, want)
	}
}

func TestHireLand_MoveBoundaryRechecks(t *testing.T) {
	for _, tc := range []struct {
		name string
		race func(*testing.T, *landFixture)
		want string
	}{
		{name: "untracked file in the voice's path", race: func(t *testing.T, fx *landFixture) {
			if err := os.WriteFile(filepath.Join(fx.repo, "voice-0.txt"), []byte("mine\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, want: LandTargetDirty},
		{name: "tracked edit elsewhere", race: func(t *testing.T, fx *landFixture) {
			if err := os.WriteFile(filepath.Join(fx.repo, "README.md"), []byte("edited\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, want: LandTargetDirty},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newLandFixture(t, 1, true)
			preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
			if err != nil {
				t.Fatal(err)
			}
			lo := HireLandOptions{crashAfter: func(step string) error {
				if step == "pre_move" {
					tc.race(t, fx)
				}
				return nil
			}}
			_, err = ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, lo)
			if landCode(err) != tc.want {
				t.Fatalf("refusal = %s, want %s", landCode(err), tc.want)
			}
			if fx.tip(t, fx.baseRef) != preview.BaseOID || len(fx.ledger.closes) != 0 {
				t.Fatal("a raced move changed the base or the bead")
			}
			if strings.Contains(gitOutputForHarvest(t, fx.repo, "reflog", "show", "--format=%gs", fx.baseRef), "merge") {
				t.Fatal("base reflog shows a land move for a race caught before it")
			}
		})
	}
}

func TestHireLand_PreviewRefusesUntrackedCollision(t *testing.T) {
	fx := newLandFixture(t, 1, true)
	if err := os.WriteFile(filepath.Join(fx.repo, "voice-0.txt"), []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{}); landCode(err) != LandTargetDirty {
		t.Fatalf("refusal = %s", landCode(err))
	}
}

func landCrashAt(step string) HireLandOptions {
	return HireLandOptions{crashAfter: func(s string) error {
		if s == step {
			return errLandCrash
		}
		return nil
	}}
}

func TestHireLand_SecondPreviewCannotCloseTheBeadAgain(t *testing.T) {
	fx := newLandFixture(t, 1, true)
	a, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	b, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyHireLand(context.Background(), fx.opts, fx.family, a.PreviewID, landCrashAt("ref_moved")); !errors.Is(err, errLandCrash) {
		t.Fatalf("crash not injected: %v", err)
	}
	if _, err := ApplyHireLand(context.Background(), fx.opts, fx.family, b.PreviewID, HireLandOptions{}); landCode(err) != LandFamilyClaimed {
		t.Fatalf("second preview's apply = %s", landCode(err))
	}
	if _, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{}); landCode(err) != LandFamilyClaimed {
		t.Fatalf("preview of a landing family = %s", landCode(err))
	}
	if _, err := ApplyHireLand(context.Background(), fx.opts, fx.family, a.PreviewID, HireLandOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyHireLand(context.Background(), fx.opts, fx.family, b.PreviewID, HireLandOptions{}); landCode(err) != LandFamilyClaimed {
		t.Fatalf("second preview after landing = %s", landCode(err))
	}
	if len(fx.ledger.closes) != 1 {
		t.Fatalf("bead closed %d times across two previews", len(fx.ledger.closes))
	}
}

func TestHireLand_ArchiveIsSyncedBeforeItIsJournaled(t *testing.T) {
	fx := newLandFixture(t, 1, true)
	preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	original := landSyncFile
	t.Cleanup(func() { landSyncFile = original })
	synced := map[string]bool{}
	landSyncFile = func(path string) error {
		synced[path] = true
		return original(path)
	}
	journal := filepath.Join(landStateDir(fx.opts), preview.PreviewID+".journal.jsonl")
	checked := false
	lo := HireLandOptions{crashAfter: func(step string) error {
		if step != "archive_completed" {
			return nil
		}
		data, err := os.ReadFile(journal)
		if err != nil {
			return err
		}
		lines := bytes.Split(bytes.TrimSpace(data), []byte("\n"))
		var e landJournalEntry
		if err := json.Unmarshal(lines[len(lines)-1], &e); err != nil || e.Archive == nil {
			return fmt.Errorf("last journal record is not an archive: %s", lines[len(lines)-1])
		}
		if (e.Archive.BundlePath != "" && !synced[e.Archive.BundlePath]) || !synced[e.Archive.TarPath] || e.HeadOID == "" {
			return fmt.Errorf("archive journaled before its bytes were synced: %+v", e)
		}
		checked = true
		return nil
	}}
	if _, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, lo); err != nil || !checked {
		t.Fatalf("apply: %v checked=%v", err, checked)
	}
}

func TestHireLand_CorruptArchiveHaltsRecovery(t *testing.T) {
	fx := newLandFixture(t, 1, true)
	preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, landCrashAt("archive_completed")); !errors.Is(err, errLandCrash) {
		t.Fatalf("crash not injected: %v", err)
	}
	if err := os.RemoveAll(fx.workdir(t, fx.voices[0])); err != nil {
		t.Fatal(err)
	}
	matches, err := filepath.Glob(filepath.Join(fx.opts.ArchiveRoot, fx.voices[0]+"-*.tar.gz"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("archive tar: %v %v", matches, err)
	}
	f, err := os.OpenFile(matches[0], os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.Write([]byte("x"))
	f.Close()
	if _, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, HireLandOptions{}); err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("recovery accepted a corrupt archive: %v", err)
	}
	if _, err := os.Stat(filepath.Join(landStateDir(fx.opts), preview.PreviewID+".receipt.json")); !os.IsNotExist(err) {
		t.Fatalf("receipt published over a corrupt archive: %v", err)
	}
}

func TestHireLand_ExternallyRemovedCheckoutKeepsItsArchive(t *testing.T) {
	fx := newLandFixture(t, 1, true)
	path := fx.workdir(t, fx.voices[0])
	preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{KeepWorktree: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, landCrashAt("archive_completed")); !errors.Is(err, errLandCrash) {
		t.Fatalf("crash not injected: %v", err)
	}
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	receipt, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	w := receipt.Worktrees[0]
	if w.Status != "absent" || w.Proof != "archived" || w.Branch != "branch_kept" || w.Archive == nil {
		t.Fatalf("receipt = %+v", w)
	}
}

func TestHireLand_IgnoredFileAfterArchiveSurvives(t *testing.T) {
	fx := newLandFixture(t, 1, true)
	path := fx.workdir(t, fx.voices[0])
	exclude := filepath.Join(gitOutputForHarvest(t, fx.repo, "rev-parse", "--absolute-git-dir"), "info", "exclude")
	if err := os.MkdirAll(filepath.Dir(exclude), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exclude, []byte("late.ignored\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{KeepWorktree: true})
	if err != nil {
		t.Fatal(err)
	}
	late := filepath.Join(path, "late.ignored")
	lo := HireLandOptions{crashAfter: func(step string) error {
		if step == "archive_completed" {
			return os.WriteFile(late, []byte("written after the archive\n"), 0o644)
		}
		return nil
	}}
	if _, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, lo); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(late); err != nil || string(data) != "written after the archive\n" {
		t.Fatalf("ignored file created after the archive was lost: %v", err)
	}
}

func TestHireLand_BranchSwitchDuringMergeIsWrongBranchMoved(t *testing.T) {
	fx := newLandFixture(t, 1, true)
	preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	original := landGit
	t.Cleanup(func() { landGit = original })
	landGit = func(ctx context.Context, dir string, args ...string) (string, error) {
		if len(args) > 0 && args[0] == "merge" {
			gitOutputForHarvest(t, fx.repo, "checkout", "-q", "-b", "sibling")
		}
		return original(ctx, dir, args...)
	}
	_, err = ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, HireLandOptions{})
	if landCode(err) != LandWrongBranchMoved || !strings.Contains(err.Error(), "refs/heads/sibling") {
		t.Fatalf("refusal = %s (%v)", landCode(err), err)
	}
	if len(fx.ledger.closes) != 0 || fx.tip(t, fx.baseRef) != preview.BaseOID {
		t.Fatalf("closes=%d base=%s after a wrong-branch move", len(fx.ledger.closes), fx.tip(t, fx.baseRef))
	}
	landGit = original
	gitOutputForHarvest(t, fx.repo, "checkout", "-q", strings.TrimPrefix(fx.baseRef, "refs/heads/"))
	if _, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, HireLandOptions{}); landCode(err) != LandWrongBranchMoved || len(fx.ledger.closes) != 0 {
		t.Fatalf("later apply = %s closes=%d", landCode(err), len(fx.ledger.closes))
	}
}

func TestHireLand_PublishDurabilityIsPinnedPerPlatform(t *testing.T) {
	want := "file_and_directory_fsync"
	if runtime.GOOS == "windows" {
		want = "file_fsync_only"
	}
	if HireLandPublishDurability != want {
		t.Fatalf("durability = %s, want %s", HireLandPublishDurability, want)
	}
	if runtime.GOOS == "windows" {
		if err := landSyncDirOS(t.TempDir()); err != nil {
			t.Fatal(err)
		}
	}
}

func (fx *landFixture) writeMarker(t *testing.T, content string) {
	t.Helper()
	id := fx.voices[0]
	if err := os.WriteFile(artifactPath(fx.workdir(t, id), id), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestHireLand_ResponseMarker(t *testing.T) {
	for _, tc := range []struct {
		name    string
		content string
		extra   bool
		want    string
	}{
		{name: "stored marker lands", content: "fixture answer 0"},
		{name: "marker plus another untracked file", content: "fixture answer 0", extra: true, want: LandVoiceMoved},
		{name: "marker that is not the stored response", content: "something else", want: LandVoiceMoved},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := newLandFixture(t, 1, true)
			path := fx.workdir(t, fx.voices[0])
			fx.writeMarker(t, tc.content)
			if tc.extra {
				if err := os.WriteFile(filepath.Join(path, "stray.txt"), []byte("x\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
			if tc.want != "" {
				if landCode(err) != tc.want {
					t.Fatalf("preview refusal = %s, want %s", landCode(err), tc.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			receipt, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, HireLandOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) || receipt.Worktrees[0].Status != "removed" || fx.tip(t, fx.baseRef) != preview.VoiceOID {
				t.Fatalf("marker hire did not land: %+v stat=%v", receipt.Worktrees[0], err)
			}
		})
	}
}

func TestHireLand_GitRefusalKeepsTheLandedWorktreeWithAReason(t *testing.T) {
	fx := newLandFixture(t, 1, true)
	path := fx.workdir(t, fx.voices[0])
	preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	lo := HireLandOptions{crashAfter: func(step string) error {
		if step == "archive_completed" {
			return os.WriteFile(filepath.Join(path, "late-untracked.txt"), []byte("mine\n"), 0o644)
		}
		return nil
	}}
	receipt, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, lo)
	if err != nil {
		t.Fatal(err)
	}
	w := receipt.Worktrees[0]
	if w.Status != "kept" || w.Branch != "branch_kept" || w.Reason == nil || !strings.HasPrefix(*w.Reason, "kept: ") {
		t.Fatalf("receipt = %+v", w)
	}
	if _, err := os.Stat(filepath.Join(path, "late-untracked.txt")); err != nil {
		t.Fatalf("untracked file lost: %v", err)
	}
	if gitOutputForHarvest(t, fx.repo, "for-each-ref", fx.branch(t, fx.voices[0])) == "" {
		t.Fatal("branch deleted although its worktree was kept")
	}
	validateHireLand(t, receipt)
}

func TestHireLand_CrashBetweenRemovalAndBranchDeleteResumes(t *testing.T) {
	fx := newLandFixture(t, 1, true)
	path := fx.workdir(t, fx.voices[0])
	branch := fx.branch(t, fx.voices[0])
	preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, landCrashAt("landed_worktree_removed")); !errors.Is(err, errLandCrash) {
		t.Fatalf("crash not injected: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) || gitOutputForHarvest(t, fx.repo, "for-each-ref", branch) == "" {
		t.Fatal("crash point is not between removal and branch delete")
	}
	receipt, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if w := receipt.Worktrees[0]; w.Status != "removed" || w.Branch != "branch_deleted" || w.Archive == nil {
		t.Fatalf("receipt = %+v", w)
	}
	if gitOutputForHarvest(t, fx.repo, "for-each-ref", branch) != "" {
		t.Fatal("branch survived the resumed land")
	}
	gitOutputForHarvest(t, fx.repo, "cat-file", "-e", preview.VoiceOID+"^{commit}")
}

func TestHireLand_TrackedBytesHiddenAfterArchivingKeepTheWorktree(t *testing.T) {
	for _, flag := range []string{"--skip-worktree", "--assume-unchanged"} {
		t.Run(flag, func(t *testing.T) {
			fx := newLandFixture(t, 1, true)
			path := fx.workdir(t, fx.voices[0])
			preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
			if err != nil {
				t.Fatal(err)
			}
			lo := HireLandOptions{crashAfter: func(step string) error {
				if step != "archive_completed" {
					return nil
				}
				gitOutputForHarvest(t, path, "update-index", flag, "voice-0.txt")
				return os.WriteFile(filepath.Join(path, "voice-0.txt"), []byte("written after the archive\n"), 0o644)
			}}
			receipt, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, lo)
			if err != nil {
				t.Fatal(err)
			}
			if w := receipt.Worktrees[0]; w.Status != "kept" || w.Branch != "branch_kept" || w.Reason == nil {
				t.Fatalf("receipt = %+v", w)
			}
			if data, err := os.ReadFile(filepath.Join(path, "voice-0.txt")); err != nil || string(data) != "written after the archive\n" {
				t.Fatalf("hidden tracked bytes lost: %q %v", data, err)
			}
			if gitOutputForHarvest(t, fx.repo, "for-each-ref", fx.branch(t, fx.voices[0])) == "" {
				t.Fatal("branch deleted")
			}
		})
	}
}

func landArchiveFiles(t *testing.T, a *HireLandArchive) []string {
	t.Helper()
	if a.BundlePath == "" && a.ContainedIn == "" {
		t.Fatalf("archive holds neither a bundle nor a containing branch: %+v", a)
	}
	if a.BundlePath == "" {
		return []string{a.TarPath}
	}
	return []string{a.BundlePath, a.TarPath}
}

func TestHireLand_RecoveryRefusesWhenTheContainingBranchNoLongerHoldsTheTip(t *testing.T) {
	fx := newLandFixture(t, 1, true)
	path := fx.workdir(t, fx.voices[0])
	preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{KeepWorktree: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, landCrashAt("archive_completed")); !errors.Is(err, errLandCrash) {
		t.Fatalf("crash not injected: %v", err)
	}
	journal, err := readLandJournal(filepath.Join(landStateDir(fx.opts), preview.PreviewID+".journal.jsonl"), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	archived := journal.findLast("archive_completed", fx.voices[0])
	if archived == nil || archived.Archive.BundlePath != "" || archived.Archive.ContainedIn != fx.baseRef {
		t.Fatalf("a landed voice must be archived without a bundle, contained in %s: %+v", fx.baseRef, archived)
	}
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	gitOutputForHarvest(t, fx.repo, "reset", "-q", "--hard", preview.BaseOID)
	if _, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, HireLandOptions{}); err == nil || !strings.Contains(err.Error(), "no longer contains") {
		t.Fatalf("recovery accepted custody the containing branch no longer holds: %v", err)
	}
}

func TestHireLand_LaneDeletionHoldsTheContainingBranch(t *testing.T) {
	fx := newLandFixture(t, 1, true)
	branch := fx.branch(t, fx.voices[0])
	preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	lo := HireLandOptions{crashAfter: func(step string) error {
		if step == "pre_branch_delete" {
			gitOutputForHarvest(t, fx.repo, "update-ref", fx.baseRef, preview.BaseOID, preview.VoiceOID)
		}
		return nil
	}}
	receipt, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, lo)
	if err != nil {
		t.Fatal(err)
	}
	if w := receipt.Worktrees[0]; w.Branch != "branch_kept" || w.Reason == nil || !strings.Contains(*w.Reason, "moved") {
		t.Fatalf("receipt = %+v", w)
	}
	if got := gitOutputForHarvest(t, fx.repo, "rev-parse", branch); got != preview.VoiceOID {
		t.Fatalf("lane = %s, want it kept at %s", got, preview.VoiceOID)
	}
}

func TestHireLand_ReplaceRefsCannotFakeContainmentForBranchDeletion(t *testing.T) {
	fx := newLandFixture(t, 1, true)
	branch := fx.branch(t, fx.voices[0])
	preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, landCrashAt("landed_worktree_removed")); !errors.Is(err, errLandCrash) {
		t.Fatalf("crash not injected: %v", err)
	}
	tree := gitOutputForHarvest(t, fx.repo, "rev-parse", preview.VoiceOID+"^{tree}")
	stray := gitOutputForHarvest(t, fx.repo, "commit-tree", tree, "-m", "unrelated work")
	gitOutputForHarvest(t, fx.repo, "update-ref", branch, stray, preview.VoiceOID)
	parent := gitOutputForHarvest(t, fx.repo, "rev-parse", preview.VoiceOID+"^")
	gitOutputForHarvest(t, fx.repo, "replace", "--graft", preview.VoiceOID, parent, stray)
	receipt, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if w := receipt.Worktrees[0]; w.Branch != "branch_kept" {
		t.Fatalf("a replace ref faked containment and the lane was deleted: %+v", w)
	}
	if got := gitOutputForHarvest(t, fx.repo, "rev-parse", branch); got != stray {
		t.Fatalf("lane = %s, want it kept at %s", got, stray)
	}
}

func TestHireLand_GraftsKeepTheLandedWorktree(t *testing.T) {
	fx := newLandFixture(t, 1, true)
	path := fx.workdir(t, fx.voices[0])
	preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	grafts := gitOutputForHarvest(t, fx.repo, "rev-parse", "--path-format=absolute", "--git-path", "info/grafts")
	if err := os.MkdirAll(filepath.Dir(grafts), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(grafts, []byte("\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	receipt, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if w := receipt.Worktrees[0]; w.Status != "kept" || w.Branch != "branch_kept" || w.Reason == nil || !strings.Contains(*w.Reason, "info/grafts") {
		t.Fatalf("receipt = %+v", w)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("worktree removed: %v", err)
	}
}

func TestHireLand_RunsNoHooks(t *testing.T) {
	fx := newLandFixture(t, 1, true)
	hooks, canary := t.TempDir(), filepath.Join(t.TempDir(), "ran")
	for _, name := range []string{"post-merge", "post-index-change", "reference-transaction"} {
		if err := os.WriteFile(filepath.Join(hooks, name), []byte("#!/bin/sh\necho "+name+" >> '"+filepath.ToSlash(canary)+"'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	gitOutputForHarvest(t, fx.repo, "config", "core.hooksPath", hooks)
	preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyHireLand(context.Background(), fx.opts, fx.family, preview.PreviewID, HireLandOptions{}); err != nil {
		t.Fatal(err)
	}
	if ran, err := os.ReadFile(canary); err == nil {
		t.Fatalf("landing ran hooks: %s", ran)
	}
	gitOutputForHarvest(t, fx.repo, "update-ref", "refs/heads/control", "HEAD")
	if _, err := os.Stat(canary); err != nil {
		t.Fatalf("the hooks never run, so this proves nothing: %v", err)
	}
}
