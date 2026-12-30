package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mattn/go-runewidth"
	"github.com/peerrobots/peerrobots/internal/peer/blob"
	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/reaper"
	"github.com/peerrobots/peerrobots/internal/peer/resultjson"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
)

const (
	layoutParent = "eng_01KVAA0000000000000PARENT1"
	layoutVoiceA = "eng_01KVAA0000000000000VOICEA2"
	layoutVoiceB = "eng_01KVAA0000000000000VOICEB3"
)

func layoutPage(t *testing.T, draw func(*os.File)) string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "page")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	draw(f)
	return readFile(t, f.Name())
}

func layoutEnvelope(status envelope.Status, answer string, blobRoot string) *envelope.Envelope {
	model := "gpt-6.1-terra"
	in, out := int64(3120), int64(281)
	env := &envelope.Envelope{Seat: "codex", Turn: 1, Status: status, StartedAt: "2026-12-22T09:00:00Z", EndedAt: "2026-12-22T09:04:12Z",
		Model: envelope.Model{Requested: model, Observed: &model, Verification: envelope.Observed},
		Usage: envelope.Usage{Availability: envelope.UsageReported, Input: &in, Output: &out}}
	if answer != "" {
		ref, err := blob.Write(blobRoot, []byte(answer))
		if err != nil {
			panic(err)
		}
		env.Response = &envelope.Response{SHA256: ref.SHA256, BlobPath: ref.Path, Bytes: ref.Bytes}
	}
	return env
}

func strp(s string) *string { return &s }
func i64p(n int64) *int64   { return &n }
func intp(n int) *int       { return &n }

func TestLayoutPages(t *testing.T) {
	oldTerminal, oldWidth, oldColour := isTerminal, terminalWidth, colourOn
	t.Cleanup(func() { isTerminal, terminalWidth, colourOn = oldTerminal, oldWidth, oldColour })
	isTerminal = func(*os.File) bool { return true }
	terminalWidth = func(*os.File) (int, error) { return 80, nil }
	colourOn = func(*os.File) bool { return false }
	t.Setenv("COLUMNS", "80")

	root := t.TempDir()
	base, head := strings.Repeat("a", 40), strings.Repeat("b", 40)
	refused := layoutEnvelope(envelope.StatusError, "", root)
	refused.Error = &envelope.Error{Code: "provider_exit", Message: "codex exited with status 1"}
	stat := engage.HarvestDiffstat{Files: 2, Insertions: 41, Deletions: 3}
	answered := &resultjson.Output{Seat: "codex", Status: "success", ResponseText: strp("Yes. fetchAll retries a cancelled request.\n"), ElapsedMS: i64p(12000),
		Model: envelope.Model{Requested: "gpt-6.1-terra", Observed: strp("gpt-6.1-terra"), Verification: envelope.Observed}}
	answered.Cost.Tokens, answered.Cost.ListEquivalentMicros = i64p(3401), i64p(15300)

	pages := []struct {
		name string
		draw func(*os.File)
	}{
		{"hire, one voice", func(w *os.File) {
			writeHireHuman(w, w, &engage.HireResult{Voices: []*engage.HireVoice{{EngagementID: layoutVoiceA, Workdir: "/work/shop-voice-a", Envelope: layoutEnvelope(envelope.StatusSuccess, "Added a retry cap.\n", root)}}}, root, "shop-1a2", layoutParent)
		}},
		{"hire, failed voice", func(w *os.File) {
			writeHireHuman(w, w, &engage.HireResult{Voices: []*engage.HireVoice{{EngagementID: layoutVoiceA, Workdir: "/work/shop-voice-a", Failed: true, Envelope: refused}}}, root, "shop-1a2", layoutParent)
		}},
		{"hire --detach", func(w *os.File) { writeHireStarted(w, layoutParent, "shop-1a2", 2) }},
		{"harvest", func(w *os.File) {
			writeHarvestHuman(w, &engage.HarvestResult{ParentEngagementID: layoutParent, ParentState: "idle", BeadID: strp("shop-1a2"), BaseRef: "main", BaseOID: &base, WinnerEngagementID: strp(layoutVoiceA), Voices: []engage.HarvestVoice{
				{EngagementID: layoutVoiceA, State: "idle", Branch: "peer/voice-a", HeadOID: &head, CommitsAheadOfBase: intp(1), Diffstat: &stat, HasResponse: true},
				{EngagementID: layoutVoiceB, State: "error", Branch: "peer/voice-b", WorktreeMissing: true, Error: &engage.HarvestVoiceError{Operation: "diffstat", Message: "bad revision"}},
			}})
		}},
		{"land --preview", func(w *os.File) {
			writeLandPreview(w, layoutParent, &engage.HireLandPreview{PreviewID: "lnd_4f2a", VoiceEngagementID: layoutVoiceA, BaseRef: "main", BaseOID: base, VoiceOID: head, Diffstat: stat, BeadID: strp("shop-1a2"), BeadAction: "close", ExpiresAt: "2026-12-22T10:15:00Z",
				Worktrees: []engage.HireLandWorktree{{EngagementID: layoutVoiceA, Disposition: "remove"}, {EngagementID: layoutVoiceB, Disposition: "archive"}}})
		}},
		{"land --apply", func(w *os.File) {
			writeLandReceipt(w, &engage.HireLandReceipt{Outcome: "landed", VoiceEngagementID: layoutVoiceA, BaseRef: "main", BaseOIDBefore: base, BaseOIDAfter: head, Bead: engage.HireLandBead{ID: strp("shop-1a2"), Status: "closed"},
				Worktrees: []engage.HireLandWorktreeResult{{EngagementID: layoutVoiceA, Status: "removed"}}})
		}},
		{"hire kill", func(w *os.File) {
			writeKillHuman(w, &engage.KillResult{ParentEngagementID: layoutParent, BeadID: strp("shop-1a2"), Outcome: "error", Voices: []engage.KillVoiceResult{
				{EngagementID: layoutVoiceA, Signalled: true, StateAfter: "error", Worktree: engage.KillWorktreeResult{PreservedDirty: true}},
				{EngagementID: layoutVoiceB, StateAfter: "idle", Worktree: engage.KillWorktreeResult{Removed: true}}}})
		}},
		{"reap --dry-run", func(w *os.File) {
			writeReapEntry(w, reapJSONEntry{EngagementID: layoutVoiceA, SizeBytes: 48 << 20, Verdict: "would_remove", Reason: "landed on main"})
			writeReapEntry(w, reapJSONEntry{EngagementID: layoutVoiceB, SizeBytes: 3 << 10, Verdict: "kept", Reason: "has uncommitted changes"})
			writeReapTotals(w, &reaper.WorktreeReapResult{WouldRemove: 1, Preserved: 1, ReclaimableBytes: 48 << 20}, true)
		}},
		{"panel with synthesis", func(w *os.File) {
			writeAskPanelText(w, w, askPanelOutput{ParentEngagementID: layoutParent, Voices: []askPanelVoice{
				{EngagementID: layoutVoiceA, Seat: "codex", Persona: strp("skeptic"), Status: "success", Result: answered},
				{Voice: 1, EngagementID: layoutVoiceB, Seat: "claude", Status: "timeout"},
			}, Synthesis: &askPanelSynthesis{EngagementID: layoutParent, Seat: "claude", Status: "success", Result: &resultjson.Output{Status: "success", ResponseText: strp("One voice answered. It found the retry bug.\n")}},
				Total: askPanelTotal{Voices: 2, Answered: 1, Failed: 1}})
		}},
		{"receipt", func(w *os.File) {
			in, out := int64(3120), int64(281)
			writeReceiptHuman(w, &resultread.Snapshot{}, resultjson.MetadataReceipt{Output: resultjson.Output{EngagementID: layoutVoiceA, Seat: "codex", Verb: "hire", Turn: 1, Status: "success", Model: answered.Model, ElapsedMS: i64p(252000),
				Usage: envelope.Usage{Availability: envelope.UsageReported, Input: &in, Output: &out}, Cost: answered.Cost}})
		}},
	}

	var got strings.Builder
	for _, p := range pages {
		page := layoutPage(t, p.draw)
		for _, line := range strings.Split(page, "\n") {
			if n := runewidth.StringWidth(line); n > layoutWidth && !strings.Contains(line, "/") && !strings.Contains(line, "peer hire") {
				t.Errorf("%s: %d columns: %q", p.name, n, line)
			}
		}
		got.WriteString("== " + p.name + "\n" + strings.ReplaceAll(page, root, "<root>") + "\n")
	}
	golden := filepath.Join("testdata", "layout.golden.txt")
	if os.Getenv("UPDATE_GOLDEN") == "1" {
		if err := os.WriteFile(golden, []byte(got.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, []byte(got.String())) {
		t.Fatalf("pages differ from %s:\n%s", golden, got.String())
	}
}
