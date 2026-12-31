package status

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

const panelID = "eng_panel"

var panelNow = time.Date(2026, 10, 17, 12, 0, 0, 0, time.UTC)

type panelFixture struct {
	root, manifest string
	parent         *registry.Row
}

func newPanelFixture(t *testing.T, withSynthesis bool) panelFixture {
	t.Helper()
	root := t.TempDir()
	ids := []string{"eng_a", "eng_b", "eng_c"}
	manifest := []engage.AskPlanManifestEntry{
		{Seat: "codex", Request: "q"},
		{Seat: "gemini", Request: "q", Voice: &engage.AskVoice{Persona: "skeptic"}},
		{Seat: "claude", Request: "q"},
	}
	if withSynthesis {
		ids = append(ids, "eng_s")
		manifest = append(manifest, engage.AskPlanManifestEntry{Seat: "codex", Synthesis: true})
	}
	manifest = append(manifest, engage.AskPlanManifestEntry{Seat: "external_file", External: &engage.AskExternalVoice{Label: "notes.md", SHA256: strings.Repeat("b", 64)}})
	raw, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "plan.blob")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	grant := askPlanAdmissionGrant(panelID, ids...)
	grant.RequestSHA256 = hex.EncodeToString(sum[:])

	parent := baseRow(panelID, registry.StateInvoking)
	parent.Seat, parent.ParentKind, parent.AskPlanRole = "orchestrator", "ask", "parent"
	parent.FenceBasis = fence.BasisNoInvocation
	parent.Voices, parent.VoiceEngagementIDs = len(ids), ids
	parent.AskPlanGrant = &grant
	parent.Brief = registry.BriefRef{SHA256: grant.RequestSHA256, Path: path, Bytes: int64(len(raw))}
	writeRow(t, root, parent)
	return panelFixture{root: root, manifest: path, parent: parent}
}

func (f panelFixture) voice(t *testing.T, index int, seat string, state registry.State) {
	t.Helper()
	row := baseRow(f.parent.VoiceEngagementIDs[index], state)
	row.Seat, row.AskPlanGrant, row.AskPlanRole = seat, f.parent.AskPlanGrant, f.parent.AskPlanGrant.Slots[index].Role
	row.ParentEngagementID = strPtr(panelID)
	if state != registry.StateMinting {
		row.Turns, row.Timing = 0, &registry.TurnTiming{Turn: 1, StartedAt: "2026-10-17T11:59:00.000Z"}
	}
	writeRow(t, f.root, row)
}

func (f panelFixture) query(t *testing.T) (*Report, *jsonPanel) {
	t.Helper()
	report, err := Query(Options{
		EngagementID: panelID, RegistryRoot: f.root, LeaseDir: f.root, Host: testLeaseHost,
		LogDir: filepath.Join(f.root, "no-events"), Now: func() time.Time { return panelNow },
		LoadEnvelope: func(_, id string) (*envelope.Envelope, error) {
			if id == "eng_a" {
				return &envelope.Envelope{Response: &envelope.Response{}}, nil
			}
			if id == "eng_b" {
				return &envelope.Envelope{Error: &envelope.Error{Code: "sign_in_required", Message: "free text stays out of status"}}, nil
			}
			return nil, os.ErrNotExist
		},
	})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	encoded, err := FormatJSON(report)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Rows []struct {
			Panel      *jsonPanel      `json:"panel"`
			HireParent json.RawMessage `json:"hire_parent"`
		} `json:"rows"`
	}
	if err := json.Unmarshal([]byte(encoded), &wire); err != nil {
		t.Fatal(err)
	}
	if len(wire.Rows) != 1 || wire.Rows[0].Panel == nil || wire.Rows[0].HireParent != nil {
		t.Fatalf("want one row with a panel and no hire_parent:\n%s", encoded)
	}
	return report, wire.Rows[0].Panel
}

func TestPanelListsEveryPlannedVoice(t *testing.T) {
	f := newPanelFixture(t, true)
	f.voice(t, 0, "codex", registry.StateIdle)
	f.voice(t, 1, "gemini", registry.StateInvoking)
	startLiveLease(t, f.root, "eng_b")
	f.voice(t, 2, "claude", registry.StateMinting)

	_, got := f.query(t)
	started := &jsonTiming{Turn: 1, StartedAt: "2026-10-17T11:59:00.000Z"}
	want := []jsonPanelVoice{
		{EngagementID: strPtr("eng_a"), Seat: "codex", State: "idle", Terminal: true, HasOutput: true, Timing: started},
		{EngagementID: strPtr("eng_b"), Seat: "gemini", Label: "skeptic", State: "invoking", LeaseState: "invoking", Timing: started},
		{EngagementID: strPtr("eng_c"), Seat: "claude", State: "minting", LeaseState: "never_started"},
		{EngagementID: strPtr("eng_s"), Seat: "codex", State: PanelVoiceNotStarted, Synthesis: true},
		{Seat: "external_file", Label: "notes.md", State: PanelVoiceSupplied, Terminal: true, HasOutput: true},
	}
	if got.PlanError != "" || !reflect.DeepEqual(got.Voices, want) {
		a, _ := json.MarshalIndent(got, "", " ")
		t.Fatalf("panel = %s\nwant voices %+v", a, want)
	}
}

func TestPanelWithoutSynthesisHasNoSynthesisVoice(t *testing.T) {
	f := newPanelFixture(t, false)
	_, got := f.query(t)
	for _, v := range got.Voices {
		if v.Synthesis {
			t.Fatalf("%+v is marked as a synthesis nobody asked for", v)
		}
	}
	if len(got.Voices) != 4 {
		t.Fatalf("got %d voices, want 3 seats and 1 file", len(got.Voices))
	}
}

func TestPanelReportsASynthesisThatNeverRan(t *testing.T) {
	f := newPanelFixture(t, true)
	record, _ := json.Marshal(registry.PanelSynthesis{PanelEngagementID: panelID, Seat: "codex", Status: "refused", Error: "needs two answers"})
	if err := os.WriteFile(registry.PanelSynthesisPath(f.root, panelID), record, 0o600); err != nil {
		t.Fatal(err)
	}
	_, got := f.query(t)
	if v := got.Voices[3]; !v.Synthesis || !v.Terminal || v.State != "error" || v.FailureReason != "needs two answers" {
		t.Fatalf("synthesis = %+v, want a finished failure with its reason", v)
	}
}

func TestPanelReportsADamagedPlan(t *testing.T) {
	f := newPanelFixture(t, true)
	f.voice(t, 0, "codex", registry.StateIdle)
	if err := os.WriteFile(f.manifest, []byte(`[]`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, got := f.query(t)
	if !strings.Contains(got.PlanError, "integrity") {
		t.Fatalf("plan_error = %q, want the integrity failure", got.PlanError)
	}
	if len(got.Voices) != 4 || got.Voices[0].Seat != "codex" || got.Voices[0].State != "idle" {
		t.Fatalf("voices = %+v, want the four reserved ids", got.Voices)
	}
}

func TestPanelRefusesAVoiceFromAnotherPanel(t *testing.T) {
	f := newPanelFixture(t, false)
	row := baseRow("eng_a", registry.StateIdle)
	writeRow(t, f.root, row)
	_, got := f.query(t)
	if v := got.Voices[0]; v.State != PanelVoiceUnreadable || !v.Terminal || v.HasOutput {
		t.Fatalf("voice = %+v, want unreadable", v)
	}
}

func TestPanelVoiceChangeMovesTheStatusVersion(t *testing.T) {
	f := newPanelFixture(t, false)
	before, _ := f.query(t)
	f.voice(t, 0, "codex", registry.StateIdle)
	after, _ := f.query(t)
	if before.StatusVersion == after.StatusVersion {
		t.Fatal("a finished voice left status_version unchanged")
	}
}

func TestPanelNamesWhyAVoiceFailed(t *testing.T) {
	for _, state := range []registry.State{registry.StateError, registry.StateRetired} {
		f := newPanelFixture(t, false)
		f.voice(t, 1, "gemini", state)
		_, got := f.query(t)
		if v := got.Voices[1]; v.FailureReason != "sign_in_required" || v.HasOutput {
			t.Fatalf("%s voice = %+v, want its error code and no output", state, v)
		}
	}
}

func TestPanelDisplayKeepsWireIdentityAndLinksTheMembers(t *testing.T) {
	f := newPanelFixture(t, true)
	f.voice(t, 0, "codex", registry.StateIdle)
	f.voice(t, 3, "codex", registry.StateInvoking)
	p, _ := f.query(t)
	for _, human := range []string{FormatTable(p, true), FormatDetail(p, true)} {
		if strings.Contains(human, "orchestrator") || !strings.Contains(human, "panel") {
			t.Errorf("panel described as a seat: %s", human)
		}
	}
	wire, err := FormatJSON(p)
	if err != nil || !strings.Contains(wire, `"orchestrator"`) {
		t.Fatalf("lost recorded seat: %s %v", wire, err)
	}
	for _, id := range []string{"eng_a", "eng_s"} {
		member, err := Query(Options{EngagementID: id, RegistryRoot: f.root, LogDir: t.TempDir(), LeaseDir: f.root, Host: testLeaseHost})
		if err != nil {
			t.Fatal(err)
		}
		for _, text := range []string{FormatTable(member, true), FormatDetail(member, true)} {
			if !strings.Contains(text, "peer status "+panelID) {
				t.Errorf("%s has no panel command: %s", id, text)
			}
		}
	}
}
