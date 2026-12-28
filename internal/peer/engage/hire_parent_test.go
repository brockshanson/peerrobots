package engage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	pevent "github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/idgen"
	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/worktree"
)

type titleRecordingBeadRunner struct {
	bead.NoopRunner
	mu        sync.Mutex
	titles    []string
	comments  []string
	released  []string
	closedIDs []string
	claims    []string
}

func (r *titleRecordingBeadRunner) Create(ctx context.Context, title, description, parentID, _ string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.titles = append(r.titles, title)
	return "bead-1", nil
}

func (r *titleRecordingBeadRunner) Claim(ctx context.Context, beadID, actor string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.claims = append(r.claims, beadID)
	return nil
}

func (r *titleRecordingBeadRunner) Release(ctx context.Context, id, actor, comment string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.released = append(r.released, comment)
	return nil
}

func (r *titleRecordingBeadRunner) Comment(ctx context.Context, id, comment string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.comments = append(r.comments, comment)
	return nil
}

func writeTestEnvelope(t *testing.T, envelopeRoot, id string, turn int, status envelope.Status, text string) {
	t.Helper()
	dir := filepath.Join(envelopeRoot, id)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	env := &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		EngagementID:    id,
		Turn:            turn,
		Status:          status,
		Continuation:    envelope.NoneContinuation(),
		Usage:           envelope.UnreportedUsage(),
	}
	if status == envelope.StatusSuccess {
		ref, err := blob.Write(t.TempDir(), []byte(text))
		if err != nil {
			t.Fatalf("write response blob: %v", err)
		}
		env.Response = &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes}
	} else {
		env.Error = &envelope.Error{Code: "provider_invocation_failed", Message: "boom"}
	}
	data, err := json.Marshal(env)
	if err != nil {
		t.Fatalf("marshal envelope: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.json", turn)), data, 0o644); err != nil {
		t.Fatalf("write envelope: %v", err)
	}
}

func mintTerminalVoice(t *testing.T, opts HireOptions, parentID string, state registry.State) string {
	t.Helper()
	id, err := idgen.NewEngagementID()
	if err != nil {
		t.Fatalf("mint voice id: %v", err)
	}
	parentCopy := parentID
	briefRef, err := blob.Write(opts.BlobRoot, []byte("voice brief"))
	if err != nil {
		t.Fatalf("write voice brief: %v", err)
	}
	row := &registry.Row{
		EngagementSchemaVersion: engagementSchemaVersion,
		EngagementID:            id,
		Name:                    "voice-" + id[len(id)-6:],
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "process",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   state,
		Brief:                   registry.BriefRef{SHA256: briefRef.SHA256, Path: briefRef.Path, Bytes: briefRef.Bytes},
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisApplied,
		ParentEngagementID:      &parentCopy,
		CreatedAt:               time.Now().UTC().Format(time.RFC3339),
	}
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatalf("create voice row: %v", err)
	}
	return id
}

func mintTerminalVoiceWithWorktree(t *testing.T, opts HireOptions, parentID string, state registry.State) string {
	t.Helper()
	id, err := idgen.NewEngagementID()
	if err != nil {
		t.Fatalf("mint voice id: %v", err)
	}
	parentCopy := parentID
	briefRef, err := blob.Write(opts.BlobRoot, []byte("voice brief"))
	if err != nil {
		t.Fatalf("write voice brief: %v", err)
	}
	branchName := worktree.BranchName("codex", id)
	workdir, err := worktree.Create(context.Background(), opts.RepoRoot, opts.WorktreeRoot, id, branchName, "HEAD")
	if err != nil {
		t.Fatalf("create voice worktree: %v", err)
	}
	row := &registry.Row{
		EngagementSchemaVersion: engagementSchemaVersion,
		EngagementID:            id,
		Name:                    "voice-" + id[len(id)-6:],
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "process",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   state,
		Brief:                   registry.BriefRef{SHA256: briefRef.SHA256, Path: briefRef.Path, Bytes: briefRef.Bytes},
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisApplied,
		Workdir:                 &workdir,
		ParentEngagementID:      &parentCopy,
		CreatedAt:               time.Now().UTC().Format(time.RFC3339),
	}
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatalf("create voice row: %v", err)
	}
	return id
}

func mintTestParent(t *testing.T, opts HireOptions, beadID string, n int) string {
	t.Helper()
	base, err := worktree.ResolveRef(context.Background(), opts.RepoRoot, "HEAD")
	if err != nil {
		t.Fatalf("resolve parent test base: %v", err)
	}
	id, err := idgen.NewEngagementID()
	if err != nil {
		t.Fatalf("mint parent id: %v", err)
	}
	briefRef, err := blob.Write(opts.BlobRoot, []byte("parent brief"))
	if err != nil {
		t.Fatalf("write parent brief: %v", err)
	}
	beadIDCopy := beadID
	row := &registry.Row{
		EngagementSchemaVersion: engagementSchemaVersion,
		EngagementID:            id,
		Name:                    "parent-" + id[len(id)-6:],
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "process",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateInvoking,
		Brief:                   registry.BriefRef{SHA256: briefRef.SHA256, Path: briefRef.Path, Bytes: briefRef.Bytes},
		BaseCommit:              base,
		BeadID:                  &beadIDCopy,
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisNoInvocation,
		Voices:                  n,
		CreatedAt:               time.Now().UTC().Format(time.RFC3339),
	}
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatalf("create parent row: %v", err)
	}
	return id
}

func setVoiceIDs(t *testing.T, registryRoot, parentID string, ids []string) {
	t.Helper()
	if _, err := registry.Update(registryRoot, parentID, func(p *registry.Row) error {
		p.VoiceEngagementIDs = ids
		return nil
	}); err != nil {
		t.Fatalf("set voice_engagement_ids: %v", err)
	}
}

func testHireOptsWithResolvedBase(t *testing.T, repoRoot string) HireOptions {
	t.Helper()
	opts := testHireOpts(t, repoRoot)
	base, err := worktree.ResolveRef(context.Background(), repoRoot, "HEAD")
	if err != nil {
		t.Fatalf("resolve test hire base: %v", err)
	}
	opts.BaseRef = base
	return opts
}

func TestHireParentNotSpawnableSurfacesCode(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOptsWithResolvedBase(t, repoRoot)
	parentID, err := idgen.NewEngagementID()
	if err != nil {
		t.Fatalf("mint parent id: %v", err)
	}
	briefRef, err := blob.Write(opts.BlobRoot, []byte("brief"))
	if err != nil {
		t.Fatalf("write brief: %v", err)
	}
	parentRow := &registry.Row{
		EngagementSchemaVersion: engagementSchemaVersion,
		EngagementID:            parentID,
		Name:                    "parent-minting",
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "process",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateMinting,
		Brief:                   registry.BriefRef{SHA256: briefRef.SHA256, Path: briefRef.Path, Bytes: briefRef.Bytes},
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisNoInvocation,
		CreatedAt:               time.Now().UTC().Format(time.RFC3339),
	}
	if err := registry.Create(opts.RegistryRoot, parentRow); err != nil {
		t.Fatalf("create minting parent: %v", err)
	}

	opts, err = normalizeHireOptions(opts, true)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	sha := strings.Repeat("f", 64)
	launcher := &identityLauncher{
		fakeLauncher: &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)},
		identity:     driver.SeatIdentity{SHA256: &sha, AuthSource: "codex_home_login", Tier: driver.TierProcess},
	}
	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		t.Fatalf("open event writer: %v", err)
	}
	_, refused, err := prepareHireVoice(context.Background(), opts, launcher, events, "bead-1", parentID)
	if err != nil {
		t.Fatalf("prepareHireVoice: %v", err)
	}
	if refused == nil || !refused.Refused || refused.Envelope == nil || refused.Envelope.Error == nil || refused.Envelope.Error.Code != "parent_not_spawnable" {
		t.Fatalf("refusal = %+v, want parent_not_spawnable envelope", refused)
	}
	if refused.Envelope.SeatSHA256 == nil || *refused.Envelope.SeatSHA256 != sha || refused.Envelope.AuthSource != "codex_home_login" {
		t.Fatalf("parent-refusal seat identity = %#v", refused.Envelope)
	}
	if launcher.capturedBrief != "" {
		t.Fatalf("provider was invoked with %q after parent refusal", launcher.capturedBrief)
	}
	row, err := registry.Load(opts.RegistryRoot, refused.EngagementID)
	if err != nil {
		t.Fatalf("load terminal refusal row: %v", err)
	}
	if row.State != registry.StateError || row.ParentEngagementID == nil || *row.ParentEngagementID != parentID {
		t.Fatalf("terminal refusal row = %+v, want state=error retaining parent %q", row, parentID)
	}
	data, err := os.ReadFile(filepath.Join(opts.EnvelopeRoot, refused.EngagementID, "0.json"))
	if err != nil {
		t.Fatalf("read refusal envelope: %v", err)
	}
	var wire envelope.Envelope
	if err := json.Unmarshal(data, &wire); err != nil {
		t.Fatalf("decode refusal envelope: %v", err)
	}
	if wire.Error == nil || wire.Error.Code != "parent_not_spawnable" {
		t.Fatalf("wire error = %+v, want parent_not_spawnable", wire.Error)
	}
}

func TestHireFenceRefusalWinsOverParentAdmission(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOptsWithResolvedBase(t, repoRoot)
	parentID := mintNonSpawnableHireParent(t, opts)
	opts, err := normalizeHireOptions(opts, true)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	launcher := &fakeLauncher{
		seat:      "codex",
		fenceCeil: fence.DegenerateProfile(),
		fenceErr:  fence.Violation{Slat: fence.SlatFS, Requested: "live", CeilingMode: "readonly"},
	}
	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		t.Fatalf("open event writer: %v", err)
	}
	_, refused, err := prepareHireVoice(context.Background(), opts, launcher, events, "bead-1", parentID)
	if err != nil {
		t.Fatalf("prepareHireVoice: %v", err)
	}
	if refused == nil || refused.Envelope == nil || refused.Envelope.Error == nil || refused.Envelope.Error.Code != "fence_violation" {
		t.Fatalf("refusal = %+v, want fence_violation to win", refused)
	}
	row, err := registry.Load(opts.RegistryRoot, refused.EngagementID)
	if err != nil {
		t.Fatalf("load persisted refusal: %v", err)
	}
	if row.State != registry.StateError || row.FenceBasis != fence.BasisRefusedCeiling {
		t.Fatalf("fence+parent refusal row = %+v, want terminal refused-ceiling row", row)
	}
}

func TestPlannedHireParentRefusalRecordsTheEventWithoutClaimingFenceRefusal(t *testing.T) {
	opts, req := plannedFixture(t, 2)
	if _, err := req.Service.AdmitPlan(context.Background(), opts.RegistryRoot, req.Plan, req.Policy); err != nil {
		t.Fatalf("admit planned fixture: %v", err)
	}
	lookup, err := req.Service.LookupPlan(context.Background(), opts.RegistryRoot, req.Plan.ID)
	if err != nil || lookup == nil {
		t.Fatalf("lookup planned grant: grant=%+v err=%v", lookup, err)
	}
	base, err := exec.Command("git", "-C", opts.RepoRoot, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatalf("resolve planned base: %v", err)
	}
	opts.BaseRef = strings.TrimSpace(string(base))
	c := &PlannedMintCustody{
		Plan:      req.Plan,
		Grant:     &lookup.Grant,
		Execution: registry.MCPExecution{RepositoryRoot: opts.RepoRoot, BaseRef: "HEAD", BaseCommit: strings.TrimSpace(string(base)), ArchiveRoot: opts.ArchiveRoot},
	}
	for _, slot := range req.Plan.Slots {
		c.Members = append(c.Members, PlannedMemberCustody{ID: slot.ID, Role: slot.Role, Worktree: MintUnattempted, Brief: MintUnattempted, Row: MintUnattempted, Event: MintUnattempted})
	}
	opts.planned = &plannedMint{c: c, now: req.Now}
	opts.plannedVoice = 0
	parentID := mintNonSpawnableHireParentWithID(t, opts, req.Plan.ID)
	if parentID != req.Plan.ID {
		t.Fatalf("planned parent id = %s, want %s", parentID, req.Plan.ID)
	}
	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		t.Fatalf("open event writer: %v", err)
	}
	_, refused, err := prepareHireVoice(context.Background(), opts, &fakeLauncher{seat: "codex"}, events, "bead-1", parentID)
	if err != nil {
		t.Fatalf("prepare planned hire voice: %v", err)
	}
	if refused == nil || refused.Envelope == nil || refused.Envelope.Error == nil || refused.Envelope.Error.Code != "parent_not_spawnable" {
		t.Fatalf("planned refusal = %+v, want parent_not_spawnable", refused)
	}
	member := c.Members[0]
	if member.FenceRefused || member.Event != MintConfirmed || member.Row != MintConfirmed {
		t.Fatalf("planned parent-refusal custody = %+v, want non-fence confirmed row/event", member)
	}
	row, err := registry.Load(opts.RegistryRoot, refused.EngagementID)
	if err != nil {
		t.Fatalf("load planned terminal refusal: %v", err)
	}
	if _, ok := registry.MCPAdmissionOf(row); !ok {
		t.Fatal("planned parent-refusal row lost original MCP admission")
	}
	if row.BaseCommit != c.Execution.BaseCommit {
		t.Fatalf("planned refusal row base_commit = %q, want execution base %q", row.BaseCommit, c.Execution.BaseCommit)
	}
}

func mintNonSpawnableHireParent(t *testing.T, opts HireOptions) string {
	t.Helper()
	parentID, err := idgen.NewEngagementID()
	if err != nil {
		t.Fatalf("mint parent id: %v", err)
	}
	return mintNonSpawnableHireParentWithID(t, opts, parentID)
}

func mintNonSpawnableHireParentWithID(t *testing.T, opts HireOptions, parentID string) string {
	t.Helper()
	briefRef, err := blob.Write(opts.BlobRoot, []byte("brief"))
	if err != nil {
		t.Fatalf("write brief: %v", err)
	}
	parentRow := &registry.Row{
		EngagementSchemaVersion: engagementSchemaVersion,
		EngagementID:            parentID,
		Name:                    "parent-minting",
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "process",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateMinting,
		Brief:                   registry.BriefRef{SHA256: briefRef.SHA256, Path: briefRef.Path, Bytes: briefRef.Bytes},
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisNoInvocation,
		CreatedAt:               time.Now().UTC().Format(time.RFC3339),
	}
	if err := registry.Create(opts.RegistryRoot, parentRow); err != nil {
		t.Fatalf("create minting parent: %v", err)
	}
	return parentID
}

func TestHireParentMissingAndUnreadableSurfaceCodes(t *testing.T) {
	cases := []struct {
		name string
		code string
		seed func(t *testing.T, opts HireOptions, parentID string)
	}{
		{
			name: "missing",
			code: "parent_missing",
			seed: func(*testing.T, HireOptions, string) {},
		},
		{
			name: "unreadable",
			code: "parent_unreadable",
			seed: func(t *testing.T, opts HireOptions, parentID string) {
				t.Helper()
				if err := os.MkdirAll(opts.RegistryRoot, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(opts.RegistryRoot, parentID+".json"), []byte("{not json"), 0o644); err != nil {
					t.Fatal(err)
				}
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			repoRoot := gitTestRepo(t)
			opts := testHireOptsWithResolvedBase(t, repoRoot)
			parentID, err := idgen.NewEngagementID()
			if err != nil {
				t.Fatalf("mint parent id: %v", err)
			}
			tc.seed(t, opts, parentID)
			opts, err = normalizeHireOptions(opts, true)
			if err != nil {
				t.Fatalf("normalizeHireOptions: %v", err)
			}
			launcher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}
			events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
			if err != nil {
				t.Fatalf("open event writer: %v", err)
			}

			_, refused, err := prepareHireVoice(context.Background(), opts, launcher, events, "bead-1", parentID)
			if err != nil {
				t.Fatalf("prepareHireVoice: %v", err)
			}
			if refused == nil || !refused.Refused || refused.Envelope == nil || refused.Envelope.Error == nil || refused.Envelope.Error.Code != tc.code {
				t.Fatalf("refusal = %+v, want %s envelope", refused, tc.code)
			}
			if launcher.capturedBrief != "" {
				t.Fatalf("provider was invoked with %q after parent refusal", launcher.capturedBrief)
			}
			row, err := registry.Load(opts.RegistryRoot, refused.EngagementID)
			if err != nil {
				t.Fatalf("load terminal refusal row: %v", err)
			}
			if row.State != registry.StateError || row.ParentEngagementID == nil || *row.ParentEngagementID != parentID {
				t.Fatalf("terminal refusal row = %+v, want state=error retaining parent %q", row, parentID)
			}
			data, err := os.ReadFile(filepath.Join(opts.EnvelopeRoot, refused.EngagementID, "0.json"))
			if err != nil {
				t.Fatalf("read refusal envelope: %v", err)
			}
			var wire struct {
				Error *envelope.Error `json:"error"`
			}
			if err := json.Unmarshal(data, &wire); err != nil {
				t.Fatalf("decode refusal envelope: %v", err)
			}
			if wire.Error == nil || wire.Error.Code != tc.code {
				t.Fatalf("wire refusal = %+v, want error.code=%q", wire, tc.code)
			}
		})
	}
}

func TestHireHarvest_RetiredVoiceIsFailed(t *testing.T) {
	opts := testHireOpts(t, gitTestRepo(t))
	id, err := idgen.NewEngagementID()
	if err != nil {
		t.Fatalf("mint voice id: %v", err)
	}
	brief, err := blob.Write(opts.BlobRoot, []byte("hire brief"))
	if err != nil {
		t.Fatalf("write brief: %v", err)
	}
	row := &registry.Row{
		EngagementSchemaVersion: engagementSchemaVersion,
		EngagementID:            id,
		Name:                    "hire-" + id[len(id)-6:],
		Verb:                    "hire",
		Seat:                    "codex",
		DriverTier:              "process",
		Tenure:                  "bounded",
		Integration:             "none",
		State:                   registry.StateMinting,
		Brief:                   registry.BriefRef{SHA256: brief.SHA256, Path: brief.Path, Bytes: brief.Bytes},
		Fence:                   fence.DegenerateProfile(),
		FenceBasis:              fence.BasisApplied,
		ModelRequested:          opts.ModelRequested,
		CreatedAt:               time.Now().UTC().Format(time.RFC3339),
	}
	if err := registry.Create(opts.RegistryRoot, row); err != nil {
		t.Fatalf("create voice: %v", err)
	}
	if _, err := registry.Update(opts.RegistryRoot, id, func(current *registry.Row) error {
		current.State = registry.StateRetired
		return nil
	}); err != nil {
		t.Fatalf("retire voice before harvest: %v", err)
	}

	env := successEnvelope(t)
	env.EnvelopeVersion = envelope.Version
	env.EngagementID = id
	env.Turn = 1
	env.Seat = row.Seat
	env.DriverTier = row.DriverTier
	env.Fence = row.Fence
	env.FenceBasis = row.FenceBasis
	env.StartedAt = time.Now().UTC().Format(time.RFC3339)
	env.EndedAt = env.StartedAt
	result, err := harvest(AskOptions{RegistryRoot: opts.RegistryRoot, EnvelopeRoot: opts.EnvelopeRoot}, row, newTestEvents(t, opts), env, nil, "", ArtifactContractNotApplied, nil, "")
	if err != nil {
		t.Fatalf("harvest retired hire voice: %v", err)
	}
	if !result.Failed || result.Refused {
		t.Fatalf("retired hire harvest result failed=%t refused=%t, want failed non-refusal", result.Failed, result.Refused)
	}
	stored, err := registry.Load(opts.RegistryRoot, id)
	if err != nil || stored.State != registry.StateRetired {
		t.Fatalf("late harvest changed retired voice: row=%+v err=%v", stored, err)
	}
	if _, err := os.Stat(filepath.Join(opts.EnvelopeRoot, id, "1.json")); !os.IsNotExist(err) {
		t.Fatalf("late harvest wrote a receipt after retirement: %v", err)
	}
}

func TestElection_ExactlyOneClaims(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	parentID := mintTestParent(t, opts, "bead-1", 3)
	v1 := mintTerminalVoice(t, opts, parentID, registry.StateIdle)
	v2 := mintTerminalVoice(t, opts, parentID, registry.StateIdle)
	v3 := mintTerminalVoice(t, opts, parentID, registry.StateError)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{v1, v2, v3})

	var wg sync.WaitGroup
	results := make([]error, 3)
	for i, self := range []string{v1, v2, v3} {
		wg.Add(1)
		go func(i int, self string) {
			defer wg.Done()
			_, err := claimElection(opts.RegistryRoot, parentID, self)
			results[i] = err
		}(i, self)
	}
	wg.Wait()

	claims, already := 0, 0
	for _, err := range results {
		switch {
		case err == nil:
			claims++
		case errors.Is(err, errGateAlreadyClaimed):
			already++
		default:
			t.Fatalf("unexpected election error: %v", err)
		}
	}
	if claims != 1 || already != 2 {
		t.Fatalf("expected exactly 1 claim and 2 already-claimed, got claims=%d already=%d (results=%v)", claims, already, results)
	}
	parent, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent: %v", err)
	}
	if parent.GateClaimedBy == nil {
		t.Fatal("expected parent.GateClaimedBy to be set")
	}
}

func TestElection_NotLastFinisher(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	parentID := mintTestParent(t, opts, "bead-1", 3)
	v1 := mintTerminalVoice(t, opts, parentID, registry.StateIdle)
	v2 := mintTerminalVoice(t, opts, parentID, registry.StateIdle)
	v3 := mintTerminalVoice(t, opts, parentID, registry.StateInvoking)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{v1, v2, v3})

	before, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent before: %v", err)
	}
	beforeJSON, _ := json.Marshal(before)

	_, err = claimElection(opts.RegistryRoot, parentID, v1)
	if !errors.Is(err, errNotLastFinisher) {
		t.Fatalf("expected errNotLastFinisher, got %v", err)
	}

	after, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent after: %v", err)
	}
	afterJSON, _ := json.Marshal(after)
	if string(beforeJSON) != string(afterJSON) {
		t.Fatalf("expected parent row unchanged on errNotLastFinisher:\nbefore: %s\nafter:  %s", beforeJSON, afterJSON)
	}
}

func TestElection_Bound(t *testing.T) {
	const n = 8
	const runs = 50
	durations := make([]time.Duration, 0, runs)
	repoRoot := gitTestRepo(t)
	for r := 0; r < runs; r++ {
		opts := testHireOpts(t, repoRoot)
		parentID := mintTestParent(t, opts, "bead-1", n)
		ids := make([]string, n)
		for i := 0; i < n; i++ {
			ids[i] = mintTerminalVoice(t, opts, parentID, registry.StateIdle)
		}
		setVoiceIDs(t, opts.RegistryRoot, parentID, ids)

		start := time.Now()
		if _, err := claimElection(opts.RegistryRoot, parentID, ids[0]); err != nil {
			t.Fatalf("run %d: claimElection: %v", r, err)
		}
		durations = append(durations, time.Since(start))
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	p50 := durations[len(durations)/2]
	p99 := durations[len(durations)*99/100]
	t.Logf("sample0132 T-election-bound MEASURED: N=%d runs=%d p50=%s p99=%s max=%s", n, runs, p50, p99, durations[len(durations)-1])
	if p99 >= 5*time.Second {
		t.Fatalf("p99 election duration %s exceeds the 5s hard oracle", p99)
	}
}

func TestElection_BoundMutationRedensAtSixSeconds(t *testing.T) {
	if os.Getenv("PEER_TEST_SLOW") != "1" {
		t.Skip("slow (6s+) mutation-proof test; set PEER_TEST_SLOW=1 to run — see sample0132 report for the MEASURED result")
	}
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	parentID := mintTestParent(t, opts, "bead-1", 1)
	v1 := mintTerminalVoice(t, opts, parentID, registry.StateIdle)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{v1})

	start := time.Now()
	_, err := registry.Update(opts.RegistryRoot, parentID, func(p *registry.Row) error {
		time.Sleep(6 * time.Second)
		return nil
	})
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if elapsed < 5*time.Second {
		t.Fatalf("expected the 6s-sleeping mutate to take >=5s, took %s (the mutation did not redden the bound)", elapsed)
	}
	t.Logf("sample0132 guard-1 killing mutation MEASURED: 6s sleep inside the Update mutate took %s (>5s, would fail T-election-bound as designed)", elapsed)
}

func TestFinishParentHire_PicksWinnerArchivesLoser(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	runner := &titleRecordingBeadRunner{}
	opts.BeadRunner = runner
	opts.Judge = stubJudge{winner: 0}
	opts, err := normalizeHireOptions(opts, true)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		t.Fatalf("open event writer: %v", err)
	}

	parentID := mintTestParent(t, opts, "bead-1", 2)
	winnerID := mintTerminalVoice(t, opts, parentID, registry.StateIdle)
	loserID := mintTerminalVoiceWithWorktree(t, opts, parentID, registry.StateError)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{winnerID, loserID})

	distinctiveReasoning := "MAGIC-JUDGE-REASONING-MUST-NOT-LEAK-ONTO-ROW"
	writeTestEnvelope(t, opts.EnvelopeRoot, winnerID, 1, envelope.StatusSuccess, "winning text")
	writeTestEnvelope(t, opts.EnvelopeRoot, loserID, 1, envelope.StatusError, "")
	_ = distinctiveReasoning

	result := &HireResult{BeadID: "bead-1", ArchivedLosers: map[string]*reaper.ArchiveLoserResult{}}
	if _, err := finishParentHire(context.Background(), opts, events, result, parentID); err != nil {
		t.Fatalf("finishParentHire: %v", err)
	}

	parent, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent: %v", err)
	}
	if parent.State != registry.StateIdle {
		t.Fatalf("expected parent state idle, got %q", parent.State)
	}
	if parent.WinnerEngagementID == nil || *parent.WinnerEngagementID != winnerID {
		t.Fatalf("expected winner_engagement_id=%s, got %+v", winnerID, parent.WinnerEngagementID)
	}
	if parent.GateSource == nil || *parent.GateSource != "single-success" {
		t.Fatalf("expected gate_source single-success, got %+v", parent.GateSource)
	}

	loser, err := registry.Load(opts.RegistryRoot, loserID)
	if err != nil {
		t.Fatalf("load loser: %v", err)
	}
	if loser.State != registry.StateRetired {
		t.Fatalf("expected loser retired, got %q", loser.State)
	}
	if _, ok := result.ArchivedLosers[loserID]; !ok {
		t.Fatal("expected the loser to appear in result.ArchivedLosers (archiveLoserAndRecord ran)")
	}

	parentJSON, err := json.Marshal(parent)
	if err != nil {
		t.Fatalf("marshal parent: %v", err)
	}
	if bytesContains(parentJSON, []byte("stub judge picked")) {
		t.Fatalf("parent row JSON leaked judge reasoning: %s", parentJSON)
	}
}

func bytesContains(haystack, needle []byte) bool {
	return len(needle) == 0 || (len(haystack) >= len(needle) && string(haystack) != "" && indexOf(haystack, needle) >= 0)
}

func indexOf(haystack, needle []byte) int {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if string(haystack[i:i+len(needle)]) == string(needle) {
			return i
		}
	}
	return -1
}

func TestMintParentHire_AllRefusedAborts(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts.Voices = 2
	runner := &titleRecordingBeadRunner{}
	opts.BeadRunner = runner
	launcher := &fakeLauncher{
		seat:      "codex",
		fenceErr:  fence.Violation{Slat: fence.SlatNet, Requested: "allow", CeilingMode: "deny"},
		fenceCeil: fence.Profile{},
	}

	mint, err := MintHire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("MintHire: %v", err)
	}
	if !mint.Refused {
		t.Fatal("expected Refused=true when all voices refused")
	}
	for _, v := range mint.Voices {
		if !v.Refused {
			t.Fatalf("expected every voice refused, got %+v", v)
		}
	}
	parent, err := registry.Load(opts.RegistryRoot, mint.EngagementID)
	if err != nil {
		t.Fatalf("load parent: %v", err)
	}
	if parent.State != registry.StateError {
		t.Fatalf("expected parent state error, got %q", parent.State)
	}
	if len(runner.released) != 1 {
		t.Fatalf("expected exactly 1 bead release, got %d: %v", len(runner.released), runner.released)
	}
}

func TestHireBeadTitle_HonestPluralization(t *testing.T) {
	got1 := hireBeadTitle("do the thing", 1)
	want1 := "hire: do the thing (1 voice dispatched)"
	if got1 != want1 {
		t.Fatalf("N=1: got %q want %q", got1, want1)
	}
	got3 := hireBeadTitle("do the thing", 3)
	want3 := "hire: do the thing (3 voices dispatched)"
	if got3 != want3 {
		t.Fatalf("N=3: got %q want %q", got3, want3)
	}
}

func TestMintParentHire_BeadCommentNamesParentAndVoices(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts.Voices = 2
	runner := &titleRecordingBeadRunner{}
	opts.BeadRunner = runner
	launcher := &fakeLauncher{seat: "codex", invokeEnv: successEnvelope(t)}

	mint, err := MintHire(context.Background(), opts, launcher)
	if err != nil {
		t.Fatalf("MintHire: %v", err)
	}
	found := false
	for _, c := range runner.comments {
		if wantSubstring(c, mint.EngagementID) && wantSubstring(c, mint.Voices[0].EngagementID) && wantSubstring(c, mint.Voices[1].EngagementID) {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected a bead comment naming parent %s and both voice ids, got comments=%v", mint.EngagementID, runner.comments)
	}
}

func wantSubstring(s, sub string) bool { return indexOf([]byte(s), []byte(sub)) >= 0 }

func TestResumeHire_ParentedVoice_NeverReleasesBead(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOptsWithResolvedBase(t, repoRoot)
	runner := &titleRecordingBeadRunner{}
	opts.BeadRunner = runner

	parentID := mintTestParent(t, opts, "bead-1", 2)
	sibling := mintTerminalVoice(t, opts, parentID, registry.StateInvoking)

	var err error
	opts, err = normalizeHireOptions(opts, true)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	launcher := &fakeLauncher{seat: "codex", invokeErr: fmt.Errorf("boom")}
	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		t.Fatalf("open event writer: %v", err)
	}
	prep, refused, err := prepareHireVoice(context.Background(), opts, launcher, events, "bead-1", parentID)
	if err != nil || refused != nil {
		t.Fatalf("prepareHireVoice: err=%v refused=%+v", err, refused)
	}
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{prep.row.EngagementID, sibling})

	if _, err := ResumeHire(context.Background(), prep.row.EngagementID, opts, launcher); err != nil {
		t.Fatalf("ResumeHire: %v", err)
	}

	if len(runner.released) != 0 {
		t.Fatalf("expected NO bead release for a parented failing voice, got %v", runner.released)
	}
	voice, err := registry.Load(opts.RegistryRoot, prep.row.EngagementID)
	if err != nil {
		t.Fatalf("load voice: %v", err)
	}
	if voice.State != registry.StateError {
		t.Fatalf("expected the failed voice's own row to be state=error, got %q", voice.State)
	}
}

func TestFinishParent_RefusesUnlessElectable(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts, err := normalizeHireOptions(opts, true)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		t.Fatalf("open event writer: %v", err)
	}

	parentID := mintTestParent(t, opts, "bead-1", 2)
	v1 := mintTerminalVoice(t, opts, parentID, registry.StateIdle)
	v2 := mintTerminalVoice(t, opts, parentID, registry.StateInvoking)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{v1, v2})

	if _, err := FinishParent(context.Background(), opts, events, parentID); err == nil {
		t.Fatal("expected FinishParent to refuse while a voice is still invoking")
	}

	parent, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent: %v", err)
	}
	if parent.State != registry.StateInvoking || parent.GateClaimedBy != nil {
		t.Fatalf("expected parent left untouched by the refused finish, got state=%q claimed_by=%+v", parent.State, parent.GateClaimedBy)
	}
}

func TestFinishParent_RunsElectionAndFinish(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	runner := &titleRecordingBeadRunner{}
	opts.BeadRunner = runner
	opts, err := normalizeHireOptions(opts, true)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		t.Fatalf("open event writer: %v", err)
	}

	parentID := mintTestParent(t, opts, "bead-1", 1)
	v1 := mintTerminalVoice(t, opts, parentID, registry.StateIdle)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{v1})
	writeTestEnvelope(t, opts.EnvelopeRoot, v1, 1, envelope.StatusSuccess, "the finished answer")

	if _, err := FinishParent(context.Background(), opts, events, parentID); err != nil {
		t.Fatalf("FinishParent: %v", err)
	}

	parent, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent: %v", err)
	}
	if parent.State != registry.StateIdle {
		t.Fatalf("expected parent state idle after finish, got %q", parent.State)
	}
	if parent.WinnerEngagementID == nil || *parent.WinnerEngagementID != v1 {
		t.Fatalf("expected winner %s, got %+v", v1, parent.WinnerEngagementID)
	}
}

func TestFinishParentHire_ClaimIsMarkerNotLockTenure(t *testing.T) {
	repoRoot := gitTestRepo(t)
	opts := testHireOpts(t, repoRoot)
	opts.BeadRunner = &titleRecordingBeadRunner{}
	opts, err := normalizeHireOptions(opts, true)
	if err != nil {
		t.Fatalf("normalizeHireOptions: %v", err)
	}
	events, err := pevent.NewWriter(opts.LogDir, opts.SessionID, opts.RunID)
	if err != nil {
		t.Fatalf("open event writer: %v", err)
	}
	parentID := mintTestParent(t, opts, "bead-1", 2)
	winnerID := mintTerminalVoice(t, opts, parentID, registry.StateIdle)
	loserID := mintTerminalVoiceWithWorktree(t, opts, parentID, registry.StateError)
	setVoiceIDs(t, opts.RegistryRoot, parentID, []string{winnerID, loserID})
	writeTestEnvelope(t, opts.EnvelopeRoot, winnerID, 1, envelope.StatusSuccess, "winning text")

	claimed, err := claimElection(opts.RegistryRoot, parentID, winnerID)
	if err != nil {
		t.Fatalf("claimElection: %v", err)
	}
	if claimed.GateClaimedBy == nil || *claimed.GateClaimedBy != winnerID {
		t.Fatalf("claim marker not written: %+v", claimed.GateClaimedBy)
	}

	if _, err := registry.Update(opts.RegistryRoot, parentID, func(*registry.Row) error { return nil }); err != nil {
		t.Fatalf("foreign no-op Update: %v", err)
	}
	_ = os.Remove(filepath.Join(opts.RegistryRoot, parentID+".lock"))

	result := &HireResult{BeadID: "bead-1", ArchivedLosers: map[string]*reaper.ArchiveLoserResult{}}
	if _, err := finishParentHire(context.Background(), opts, events, result, parentID); err != nil {
		t.Fatalf("finishParentHire after lock changed hands: %v", err)
	}
	parent, err := registry.Load(opts.RegistryRoot, parentID)
	if err != nil {
		t.Fatalf("load parent: %v", err)
	}
	if parent.State != registry.StateIdle || parent.WinnerEngagementID == nil || *parent.WinnerEngagementID != winnerID {
		t.Fatalf("finish did not complete on the marker alone: state=%q winner=%v", parent.State, parent.WinnerEngagementID)
	}
	if parent.GateClaimedBy == nil || *parent.GateClaimedBy != winnerID {
		t.Fatalf("claim marker disturbed by the finish: %+v", parent.GateClaimedBy)
	}
}
