package engage

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/admissionrecord"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hashutil"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
)

func TestAJobFromElsewhereIsNotLandedKilledOrNudged(t *testing.T) {
	fx := newLandFixture(t, 1, true)
	tip := fx.tip(t, fx.baseRef)
	before, err := registry.LoadForReading(fx.opts.RegistryRoot, fx.voices[0])
	if err != nil || before.Workdir == nil {
		t.Fatalf("%+v %v", before, err)
	}
	preview, err := PreviewHireLand(context.Background(), fx.opts, fx.family, HireLandOptions{})
	if err != nil {
		t.Fatal("the user's own job can't be landed:", err)
	}
	running, err := registry.LoadForReading(fx.opts.RegistryRoot, fx.family)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PrepareRecoveredHireOptions(context.Background(), running, fx.opts); err != nil {
		t.Fatal("the user's own job has no authority:", err)
	}
	scratch := t.TempDir()
	history := filepath.Join(scratch, fx.voices[0], historyFolder)
	if err := os.MkdirAll(history, 0o700); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)
	ctx := context.Background()
	for name, act := range map[string]func() error{
		"land preview": func() error {
			_, err := PreviewHireLand(ctx, fx.opts, fx.family, HireLandOptions{})
			return err
		},
		"an interrupted land": func() error {
			_, _, err := ClaimedHireLand(fx.opts, fx.voices[0])
			return err
		},
		"land": func() error {
			_, err := ApplyHireLand(ctx, fx.opts, fx.family, preview.PreviewID, HireLandOptions{})
			return err
		},
		"kill": func() error {
			_, err := KillParentHire(ctx, fx.opts, newTestEvents(t, fx.opts), fx.family, true)
			return err
		},
		"nudge": func() error {
			_, err := Nudge(ctx, fx.voices[0], "go on", NudgeOptions{RegistryRoot: fx.opts.RegistryRoot, EnvelopeRoot: fx.opts.EnvelopeRoot, BlobRoot: fx.opts.BlobRoot, LogDir: fx.opts.LogDir})
			return err
		},
	} {
		var foreign *registry.ForeignRecordError
		if err := act(); !errors.As(err, &foreign) {
			t.Errorf("%s: %v, want a refusal that names %s", name, err, registry.TrustCommand)
		}
	}
	if _, err := PrepareRecoveredHireOptions(ctx, running, fx.opts); err == nil {
		t.Error("a hire works with attempts that aren't the user's")
	}
	if sweepHistory(fx.opts.RegistryRoot, scratch); !isFolder(history) {
		t.Error("a job that isn't the user's got a folder deleted")
	}
	elsewhere := fx.opts
	elsewhere.RepoRoot = t.TempDir()
	if shown, err := HarvestParentHire(ctx, elsewhere, fx.family); err != nil || shown.BaseOID != nil || shown.BaseError == nil || !strings.Contains(shown.BaseError.Message, registry.TrustCommand) {
		t.Errorf("harvest opened the repository that the record names: %+v %v", shown, err)
	}
	if fx.tip(t, fx.baseRef) != tip {
		t.Error("the branch moved")
	}
	if _, err := os.Stat(*before.Workdir); err != nil {
		t.Error("the job's folder is gone:", err)
	}
}

func isFolder(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func TestAPanelFromElsewhereListsOnlyItsIDs(t *testing.T) {
	root := t.TempDir()
	plan := filepath.Join(root, "plan")
	raw := []byte(`[{"seat":"codex"}]`)
	if err := os.WriteFile(plan, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	at, sum := "2026-12-27T00:00:00Z", hashutil.SHA256Hex(raw)
	grant := admissionrecord.PlanGrant{GrantVersion: 2, Kind: admissionrecord.KindAskPlan, PlanID: "eng_parent", RequestSHA256: sum, AdmittedAt: at, Mode: "enforced", Limit: 24, WindowSeconds: 3600, CountAfter: 1, CountUnit: admissionrecord.CountUnit, PoolScope: admissionrecord.PoolScope, ChargedUnits: 1, Slots: []admissionrecord.Slot{{ID: "eng_one", Role: "ask_0"}}}
	if err := registry.Create(root, &registry.Row{EngagementSchemaVersion: registry.SchemaVersion, EngagementID: "eng_parent", Verb: "ask", CreatedAt: at, ParentKind: "ask", AskPlanGrant: &grant, AskPlanRole: "parent",
		State: registry.StateInvoking, FenceBasis: fence.BasisNoInvocation, VoiceEngagementIDs: []string{"eng_one"}, Brief: registry.BriefRef{Path: plan, SHA256: sum, Bytes: int64(len(raw))}}); err != nil {
		t.Fatal(err)
	}
	read := func() ([]PlannedAskVoice, error) {
		t.Helper()
		row, err := registry.LoadForReading(root, "eng_parent")
		if err != nil {
			t.Fatal(err)
		}
		return PlannedAskVoices(row)
	}
	if voices, err := read(); err != nil || len(voices) != 1 || voices[0].Seat != "codex" {
		t.Fatalf("the user's own panel: %+v %v", voices, err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("APPDATA", home)
	var foreign *registry.ForeignRecordError
	if voices, err := read(); !errors.As(err, &foreign) || len(voices) != 1 || voices[0].EngagementID != "eng_one" || voices[0].Seat != "" {
		t.Errorf("a panel from elsewhere: %+v %v", voices, err)
	}
}
