package resultread

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

type blobCounts struct{ Open, Stat, Read int }
type countedBlob struct {
	BlobFile
	counts *blobCounts
}

func (f *countedBlob) Stat() (os.FileInfo, error) { f.counts.Stat++; return f.BlobFile.Stat() }
func (f *countedBlob) Read(p []byte) (int, error) { f.counts.Read++; return f.BlobFile.Read(p) }

func TestMetadataSelectorNeverTouchesBlob(t *testing.T) {
	r, root := fixture(t)
	counts := &blobCounts{}
	r.OpenBlob = func(root, path string) (BlobFile, error) {
		counts.Open++
		f, err := openResponseBlob(root, path)
		if err != nil {
			return nil, err
		}
		return &countedBlob{BlobFile: f, counts: counts}, nil
	}
	positive, err := r.ReadPage(PageQuery{Selection: Selection{ID: "eng_one"}, MaxBytes: 5})
	if err != nil || positive.Text != "exact" || !positive.DigestVerified || counts.Open == 0 || counts.Stat == 0 || counts.Read == 0 {
		t.Fatalf("body positive control did not open/stat/read/hash: %+v %v", counts, err)
	}
	b, err := os.ReadFile(filepath.Join(r.EnvelopeRoot, "eng_one", "1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var env envelope.Envelope
	if err = json.Unmarshal(b, &env); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/unavailable/response", "invalid\x00path", filepath.Join(root, "missing-blob")} {
		env.Response.BlobPath = path
		writeJSON(t, filepath.Join(r.EnvelopeRoot, "eng_one", "1.json"), env)
		*counts = blobCounts{}
		before := inventory(t, root)
		meta, err := r.ReadMetadata(Selection{ID: "eng_one"})
		if err != nil || meta.Envelope == nil || meta.Body != nil || meta.DigestVerified || *counts != (blobCounts{}) {
			t.Fatalf("metadata touched blob for %q: %+v %v", path, counts, err)
		}
		if !reflect.DeepEqual(before, inventory(t, root)) {
			t.Fatal("metadata changed stores")
		}
	}
	t.Log("positive body: rooted open/stat/read and full-file digest observed; metadata poisoned paths: open0/stat0/read0, no hash input")
}

func TestMetadataSelectorRecordedWinnerAndFailedTurn(t *testing.T) {
	r, _ := fixture(t)
	parent := "eng_parent"
	winner := "eng_one"
	row, err := registry.Load(r.RegistryRoot, winner)
	if err != nil {
		t.Fatal(err)
	}
	row.ParentEngagementID = &parent
	writeJSON(t, filepath.Join(r.RegistryRoot, winner+".json"), row)
	p := registry.Row{EngagementID: parent, FenceBasis: fence.BasisNoInvocation, WinnerEngagementID: &winner, VoiceEngagementIDs: []string{winner}}
	writeJSON(t, filepath.Join(r.RegistryRoot, parent+".json"), p)
	meta, err := r.ReadMetadata(Selection{ID: parent})
	if err != nil || meta.RequestedID != parent || meta.EngagementID != winner || !meta.FollowedWinner {
		t.Fatal("recorded parent selection lost", err)
	}
	foreign := "eng_foreign"
	foreignRow := *row
	foreignRow.EngagementID = foreign
	writeJSON(t, filepath.Join(r.RegistryRoot, foreign+".json"), foreignRow)
	env := *meta.Envelope
	env.EngagementID = foreign
	writeJSON(t, filepath.Join(r.EnvelopeRoot, foreign, "1.json"), env)
	p.WinnerEngagementID = &foreign
	writeJSON(t, filepath.Join(r.RegistryRoot, parent+".json"), p)
	if _, err = r.ReadMetadata(Selection{ID: parent}); err == nil {
		t.Fatal("foreign recorded winner bypassed parent membership")
	}
	p.WinnerEngagementID = &winner
	writeJSON(t, filepath.Join(r.RegistryRoot, parent+".json"), p)
	wrong := "eng_other_parent"
	row.ParentEngagementID = &wrong
	writeJSON(t, filepath.Join(r.RegistryRoot, winner+".json"), row)
	if _, err = r.ReadMetadata(Selection{ID: parent}); err == nil {
		t.Fatal("winner backlink mismatch accepted")
	}
	row.ParentEngagementID = &parent
	writeJSON(t, filepath.Join(r.RegistryRoot, winner+".json"), row)
	env = *meta.Envelope
	env.Turn = 2
	env.Response = nil
	env.Status = envelope.StatusError
	env.Error = &envelope.Error{Code: "provider_failed", Message: "secret provider prose"}
	writeJSON(t, filepath.Join(r.EnvelopeRoot, winner, "2.json"), env)
	failed, err := r.ReadMetadata(Selection{ID: parent})
	if err != nil || failed.Turn != 2 || failed.Envelope.Response != nil || !reflect.DeepEqual(failed.OtherResponseTurns, []int{1}) {
		t.Fatal("latest failure silently substituted older body", err)
	}
	env.EngagementID = foreign
	writeJSON(t, filepath.Join(r.EnvelopeRoot, winner, "2.json"), env)
	if _, err = r.ReadMetadata(Selection{ID: winner, Turn: 2}); err == nil {
		t.Fatal("foreign envelope accepted")
	}
}

func TestReadOverviewPreservesRequestedSlotsWithoutOpeningBodies(t *testing.T) {
	r, _ := fixture(t)
	parentID := "eng_overview_parent"
	firstID := "eng_overview_first"
	refusedID := "eng_overview_refused"
	missingID := "eng_overview_missing"
	unavailableID := "eng_overview_unavailable"
	grant := admissionrecord.PlanGrant{
		RequestSHA256: strings.Repeat("a", 64), GrantVersion: 2, PlanID: parentID, Kind: admissionrecord.KindAskPlan,
		AdmittedAt: "2026-12-12T00:00:00Z", Mode: "enforced", Limit: 16, WindowSeconds: 60, CountBefore: 0, CountAfter: 4,
		CountUnit: admissionrecord.CountUnit, PoolScope: admissionrecord.PoolScope, ChargedUnits: 4,
		Slots: []admissionrecord.Slot{{ID: firstID, Role: "ask_0"}, {ID: refusedID, Role: "ask_1"}, {ID: missingID, Role: "ask_2"}, {ID: unavailableID, Role: "ask_3"}},
	}
	parent := &registry.Row{EngagementID: parentID, ParentKind: "ask", State: registry.StateIdle, Verb: "ask", DelegationID: "dlg_overview", VoiceEngagementIDs: []string{firstID, refusedID, missingID, unavailableID}, AskPlanGrant: &grant, AskPlanRole: "parent", FenceBasis: fence.BasisNoInvocation, CreatedAt: grant.AdmittedAt}
	first := &registry.Row{EngagementID: firstID, State: registry.StateIdle, Verb: "ask", ParentEngagementID: &parentID, AskPlanGrant: &grant, AskPlanRole: "ask_0", CreatedAt: grant.AdmittedAt}
	refused := &registry.Row{EngagementID: refusedID, State: registry.StateError, Verb: "ask", ParentEngagementID: &parentID, AskPlanGrant: &grant, AskPlanRole: "ask_1", CreatedAt: grant.AdmittedAt}
	for _, row := range []*registry.Row{parent, first, refused} {
		if err := registry.Create(r.RegistryRoot, row); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(r.RegistryRoot, unavailableID+".json"), 0o700); err != nil {
		t.Fatal(err)
	}
	ref, err := blob.Write(r.BlobRoot, []byte("answer\n"))
	if err != nil {
		t.Fatal(err)
	}
	response := &envelope.Response{SHA256: ref.SHA256, Store: blob.StoreName, BlobPath: ref.Path, Bytes: ref.Bytes}
	writeJSON(t, filepath.Join(r.EnvelopeRoot, firstID, "1.json"), &envelope.Envelope{EngagementID: firstID, Turn: 1, Status: envelope.StatusSuccess, Response: response})
	writeJSON(t, filepath.Join(r.EnvelopeRoot, refusedID, "1.json"), &envelope.Envelope{EngagementID: refusedID, Turn: 1, Status: envelope.StatusRefused, Error: &envelope.Error{Code: "provider_refusal", Message: "fixture"}})
	opened := 0
	r.OpenBlob = func(root, path string) (BlobFile, error) {
		opened++
		return openResponseBlob(root, path)
	}

	overview, err := r.ReadOverview(parentID)
	if err != nil {
		t.Fatal(err)
	}
	if opened != 0 || overview.Counts != (OverviewCounts{Requested: 4, Admitted: 2, Answered: 1}) {
		t.Fatalf("overview counts/body access = %+v opened=%d", overview.Counts, opened)
	}
	if len(overview.Slots) != 4 || overview.Slots[0].EngagementID != firstID || overview.Slots[0].Role != "ask_0" || overview.Slots[0].Evidence == nil || overview.Slots[0].Evidence.SHA256 != response.SHA256 || overview.Slots[0].AvailableTurns[0] != 1 {
		t.Fatalf("first requested slot lost metadata: %+v", overview.Slots)
	}
	if overview.Slots[1].ObservedState != string(envelope.StatusRefused) || overview.Slots[1].Evidence != nil || overview.Slots[2].State != "missing" || overview.Slots[2].EngagementID != missingID || overview.Slots[3].State != "unavailable" || overview.Slots[3].EngagementID != unavailableID {
		t.Fatalf("refused, missing, or unavailable slot collapsed: %+v", overview.Slots)
	}
	if overview.Slots[1].FailureReason != "provider_refusal" || strings.Contains(fmt.Sprint(overview), "fixture") {
		t.Fatalf("want the refusal code without the provider's message: %+v", overview.Slots[1])
	}
	if strings.Contains(fmt.Sprint(overview), response.BlobPath) {
		t.Fatal("metadata overview exposed a local response path")
	}
	page, err := r.ReadPage(PageQuery{Selection: Selection{ID: firstID}, MaxBytes: 16})
	if err != nil || page.Text != "answer\n" || opened != 1 {
		t.Fatalf("opening one selected answer touched another body: page=%+v opened=%d err=%v", page, opened, err)
	}
}

func TestOverviewPlanOrdersByTheGrantWhenASlotIsMissingFromVoiceEngagementIDs(t *testing.T) {
	s0, s1, s2 := "eng_overview_gap_0", "eng_overview_gap_1", "eng_overview_gap_2"
	parent := &registry.Row{
		EngagementID:       "eng_overview_gap_parent",
		VoiceEngagementIDs: []string{s0, s2},
		AskPlanGrant: &admissionrecord.PlanGrant{
			PlanID: "eng_overview_gap_parent",
			Slots:  []admissionrecord.Slot{{ID: s0, Role: "ask_0"}, {ID: s1, Role: "ask_1"}, {ID: s2, Role: "ask_2"}},
		},
	}
	ids, roles := parent.PlannedVoiceIDs()
	if !reflect.DeepEqual(ids, []string{s0, s1, s2}) {
		t.Fatalf("ids = %v, want requested plan order [%s %s %s]", ids, s0, s1, s2)
	}
	if roles[s0] != "ask_0" || roles[s1] != "ask_1" || roles[s2] != "ask_2" {
		t.Fatalf("roles = %v", roles)
	}
}

func TestReadOverviewAvailableTurnsNeverNullForAnAdmittedChildWithoutAnEnvelopeYet(t *testing.T) {
	r, _ := fixture(t)
	parentID := "eng_overview_inflight_parent"
	childID := "eng_overview_inflight_child"
	grant := admissionrecord.PlanGrant{
		RequestSHA256: strings.Repeat("a", 64), GrantVersion: 2, PlanID: parentID, Kind: admissionrecord.KindAskPlan,
		AdmittedAt: "2026-12-12T00:00:00Z", Mode: "enforced", Limit: 16, WindowSeconds: 60, CountBefore: 0, CountAfter: 1,
		CountUnit: admissionrecord.CountUnit, PoolScope: admissionrecord.PoolScope, ChargedUnits: 1,
		Slots: []admissionrecord.Slot{{ID: childID, Role: "ask_0"}},
	}
	parent := &registry.Row{EngagementID: parentID, ParentKind: "ask", State: registry.StateIdle, Verb: "ask", VoiceEngagementIDs: []string{childID}, AskPlanGrant: &grant, AskPlanRole: "parent", FenceBasis: fence.BasisNoInvocation, CreatedAt: grant.AdmittedAt}
	child := &registry.Row{EngagementID: childID, State: registry.StateInvoking, Verb: "ask", ParentEngagementID: &parentID, AskPlanGrant: &grant, AskPlanRole: "ask_0", CreatedAt: grant.AdmittedAt}
	for _, row := range []*registry.Row{parent, child} {
		if err := registry.Create(r.RegistryRoot, row); err != nil {
			t.Fatal(err)
		}
	}
	overview, err := r.ReadOverview(parentID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(overview)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"available_turns":null`) {
		t.Fatalf("available_turns serialized as null; schema requires an array: %s", raw)
	}
	if len(overview.Slots) != 1 || overview.Slots[0].AvailableTurns == nil || len(overview.Slots[0].AvailableTurns) != 0 {
		t.Fatalf("available_turns was not a non-nil empty slice: %+v", overview.Slots)
	}
	if overview.Slots[0].State != string(registry.StateInvoking) {
		t.Fatalf("an admitted child's observed state was overwritten before any envelope existed: state=%q", overview.Slots[0].State)
	}
}

func TestReadOverviewMarksForeignChildAndForeignEnvelopeUnavailable(t *testing.T) {
	r, _ := fixture(t)
	parentID := "eng_overview_foreign_parent"
	otherParentID := "eng_overview_other_parent"
	foreignChildID := "eng_overview_foreign_child"
	mismatchedEnvChildID := "eng_overview_envelope_mismatch_child"
	other := &registry.Row{EngagementID: otherParentID, State: registry.StateIdle, Verb: "hire", CreatedAt: "2026-12-12T00:00:00Z"}
	parent := &registry.Row{EngagementID: parentID, State: registry.StateIdle, Verb: "hire", VoiceEngagementIDs: []string{foreignChildID, mismatchedEnvChildID}, FenceBasis: fence.BasisNoInvocation, CreatedAt: "2026-12-12T00:00:00Z"}
	foreignChild := &registry.Row{EngagementID: foreignChildID, State: registry.StateIdle, Verb: "hire", ParentEngagementID: &otherParentID, CreatedAt: "2026-12-12T00:00:00Z"}
	mismatchedChild := &registry.Row{EngagementID: mismatchedEnvChildID, State: registry.StateIdle, Verb: "hire", ParentEngagementID: &parentID, CreatedAt: "2026-12-12T00:00:00Z"}
	for _, row := range []*registry.Row{other, parent, foreignChild, mismatchedChild} {
		if err := registry.Create(r.RegistryRoot, row); err != nil {
			t.Fatal(err)
		}
	}
	writeJSON(t, filepath.Join(r.EnvelopeRoot, mismatchedEnvChildID, "1.json"), &envelope.Envelope{EngagementID: "eng_someone_else", Turn: 1, Status: envelope.StatusSuccess})
	overview, err := r.ReadOverview(parentID)
	if err != nil {
		t.Fatal(err)
	}
	if len(overview.Slots) != 2 || overview.Slots[0].State != "unavailable" || overview.Slots[1].State != "unavailable" {
		t.Fatalf("a foreign child or foreign envelope was not marked unavailable: %+v", overview.Slots)
	}
	if overview.Slots[0].Evidence != nil || overview.Slots[1].Evidence != nil {
		t.Fatalf("an unavailable slot must carry no evidence: %+v", overview.Slots)
	}
}

func TestReadOverviewRejectsMoreSlotsThanMaxOverviewSlotsAllows(t *testing.T) {
	r, _ := fixture(t)
	parentID := "eng_overview_overflow_parent"
	n := MaxOverviewSlots + 1
	ids := make([]string, n)
	for i := 0; i < n; i++ {
		ids[i] = fmt.Sprintf("eng_overview_overflow_%02d", i)
	}
	parent := &registry.Row{EngagementID: parentID, State: registry.StateIdle, Verb: "hire", VoiceEngagementIDs: ids, FenceBasis: fence.BasisNoInvocation, CreatedAt: "2026-12-12T00:00:00Z"}
	if err := registry.Create(r.RegistryRoot, parent); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReadOverview(parentID); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("maximum is %d", MaxOverviewSlots)) {
		t.Fatalf("a panel over MaxOverviewSlots was not rejected: %v", err)
	}
}

func TestReadOverviewKeepsHireOutcomeEvidence(t *testing.T) {
	r, _ := fixture(t)
	parentID := "eng_hire_overview_parent"
	if err := registry.Create(r.RegistryRoot, &registry.Row{EngagementID: parentID, State: registry.StateIdle, Verb: "hire", FenceBasis: fence.BasisNoInvocation, VoiceEngagementIDs: []string{"eng_one"}, CreatedAt: "2026-12-12T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.Update(r.RegistryRoot, "eng_one", func(row *registry.Row) error {
		row.ParentEngagementID = &parentID
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	env, err := envelope.ReadTurn(r.EnvelopeRoot, "eng_one", 1)
	if err != nil {
		t.Fatal(err)
	}
	empty := false
	env.WorktreeCaptureSHA, env.DiffEmpty = strings.Repeat("c", 40), &empty
	writeJSON(t, filepath.Join(r.EnvelopeRoot, "eng_one", "1.json"), env)
	overview, err := r.ReadOverview(parentID)
	if err != nil {
		t.Fatal(err)
	}
	if overview.Parent.ParentKind != "hire" || overview.Counts != (OverviewCounts{Requested: 1, Admitted: 1, Answered: 1}) || len(overview.Slots) != 1 || overview.Slots[0].WorktreeCaptureSHA != env.WorktreeCaptureSHA || overview.Slots[0].DiffEmpty == nil || *overview.Slots[0].DiffEmpty {
		t.Fatalf("hire overview lost shared/capture-diff facts: %+v", overview)
	}
}

func TestOverviewRefusalAtTurnZeroAndByteLimit(t *testing.T) {
	r, _ := fixture(t)
	id := "eng_overview_no_admission"
	if err := registry.Create(r.RegistryRoot, &registry.Row{EngagementID: id, State: registry.StateError, Verb: "ask", Seat: "codex", CreatedAt: "2026-12-12T00:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	writeJSON(t, filepath.Join(r.EnvelopeRoot, id, "0.json"), envelope.Envelope{EngagementID: id, Status: envelope.StatusRefused})
	view, err := r.ReadOverview(id)
	if err != nil {
		t.Fatal(err)
	}
	if len(view.Slots) != 1 || view.Slots[0].ObservedState != "refused" || view.Counts.Answered != 0 || len(view.Slots[0].AvailableTurns) != 0 {
		t.Fatalf("refused turn became a readable answer: %+v", view)
	}
	if b, err := view.Marshal(); err != nil || len(b) == 0 {
		t.Fatalf("small overview: %v", err)
	}
	view.Slots[0].RoleName = strings.Repeat("x", MaxOverviewBytes)
	if b, err := view.Marshal(); err == nil || len(b) > 0 {
		t.Fatalf("oversized overview emitted %d bytes", len(b))
	}
}

func TestOverviewKeepsEarlierFailureOffANewTurn(t *testing.T) {
	env := &envelope.Envelope{Status: envelope.StatusError, Error: &envelope.Error{Code: "sign_in_required", Message: "private details"}}
	for _, state := range []string{"invoking", "minting", "error", "retired"} {
		slot := OverviewSlot{State: state}
		slot.observe(env)
		want := ""
		if state == "error" || state == "retired" {
			want = "sign_in_required"
		}
		if slot.ObservedState != string(env.Status) || slot.FailureReason != want {
			t.Fatalf("state %s: latest saved result and current failure were conflated: %+v", state, slot)
		}
	}
}
