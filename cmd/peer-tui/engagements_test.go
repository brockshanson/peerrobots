package main

import (
	"bytes"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/status"
)

var familyA = []string{
	"engagement_started", "engagement_captured", "engagement_failed",
	"workflow_launch_enriched", "workflow_terminated",
	"lease_renewed", "lease_state_changed",
}

// familyB is the shell-only orchestrator handoff/agent-lifecycle stream.
// Compatibility-ignored: it describes the orchestrator's view of a
// teammate, which has no representation in this binary's model.
var familyB = []string{
	"handoff_start", "handoff_invoke", "handoff_review", "handoff_complete",
	"agent_idle", "agent_nudged", "agent_retired",
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prevFlags := log.Flags()
	log.SetOutput(&buf)
	log.SetFlags(0)
	t.Cleanup(func() {
		log.SetOutput(os.Stderr)
		log.SetFlags(prevFlags)
	})
	return &buf
}

func feed(m model, eventType string) model {
	ev := Event{
		SchemaVersion: event.SchemaVersion,
		EventID:       "test-" + eventType,
		Timestamp:     "2026-08-18T10:00:00Z",
		EventType:     eventType,
		AgentID:       "codex",
		RoleID:        "peer",
	}
	next, _ := m.Update(eventMsg(ev))
	return next.(model)
}

func TestEventSwitch_EmittedTypesNeverReachTheUnhandledDefault(t *testing.T) {
	for _, family := range [][]string{familyA, familyB} {
		for _, typ := range family {
			t.Run(typ, func(t *testing.T) {
				buf := captureLog(t)
				m := initialModel("")
				_ = feed(m, typ)

				if got := buf.String(); strings.Contains(got, "unhandled event_type") {
					t.Fatalf("%s fell through to the unhandled default: %s\nEvery type peerrobots actually emits must be classified — Family A as a first-class read-model input, Family B as explicitly compatibility-ignored.", typ, got)
				}
			})
		}
	}
}

func TestEventSwitch_GenuinelyUnknownTypeStillLogs(t *testing.T) {
	buf := captureLog(t)
	m := initialModel("")
	_ = feed(m, "some_type_invented_after_this_test_was_written")

	if !strings.Contains(buf.String(), "unhandled event_type") {
		t.Fatal("a genuinely unknown event_type did not log — the default case is no longer a canary, and the next vocabulary addition will be absorbed in silence")
	}
}

func TestRedirectLog_DefaultsToDiscardNotStderr(t *testing.T) {
	t.Setenv(LogSinkEnv, "")

	closeLog := redirectLog()
	defer closeLog()

	log.Printf("peer-tui: this must go nowhere")

	if w := log.Writer(); w == os.Stderr {
		t.Fatal("log output is still os.Stderr — this is the writer that corrupts the alt screen")
	}
}

func TestRedirectLog_WritesToTheConfiguredFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "peer-tui.log")
	t.Setenv(LogSinkEnv, path)

	closeLog := redirectLog()
	log.Printf("peer-tui: unhandled event_type %q", "probe_type")
	closeLog()

	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("log sink was not created at %s: %v", path, err)
	}
	if !strings.Contains(string(body), "probe_type") {
		t.Fatalf("log sink does not contain the logged line: %q", body)
	}
}

func TestRedirectLog_UnopenableSinkFallsBackToDiscardNotStderr(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv(LogSinkEnv, filepath.Join(blocker, "peer-tui.log"))

	closeLog := redirectLog()
	defer closeLog()

	if w := log.Writer(); w == os.Stderr {
		t.Fatal("an unopenable log sink fell back to stderr — the fallback reintroduces the alt-screen corruption")
	}
}

func TestEngagementView_AppliesASuccessfulRead(t *testing.T) {
	var v engagementView
	v.apply(engagementsMsg{report: &status.Report{
		Snapshots: []status.Snapshot{
			{EngagementID: "eng_a", Disposition: status.DispositionActive},
			{EngagementID: "eng_b", Disposition: status.DispositionNeedsYou},
		},
		EventParseErrors:    2,
		EventFieldsRejected: 1,
	}})

	if !v.haveRead {
		t.Fatal("haveRead = false after a successful read")
	}
	if len(v.snapshots) != 2 {
		t.Fatalf("snapshots = %d, want 2", len(v.snapshots))
	}
	if v.parseErrors != 2 || v.fieldsRejected != 1 {
		t.Errorf("ingestion counters dropped: parseErrors=%d fieldsRejected=%d — a consumer that reads the snapshots but not the counters puts the boundary bypass back", v.parseErrors, v.fieldsRejected)
	}
	if v.checkedAt.IsZero() {
		t.Error("checkedAt not stamped — a renderer cannot say how old the list is")
	}
}

func TestEngagementView_FailedRefreshKeepsThePreviousList(t *testing.T) {
	var v engagementView
	v.apply(engagementsMsg{report: &status.Report{
		Snapshots: []status.Snapshot{{EngagementID: "eng_a", Disposition: status.DispositionActive}},
	}})

	v.apply(engagementsMsg{err: errors.New("registry unreadable")})

	if len(v.snapshots) != 1 {
		t.Fatalf("snapshots = %d after a failed refresh, want the previous 1 retained", len(v.snapshots))
	}
	if v.err == nil {
		t.Fatal("err = nil after a failed refresh — the failure must be carried, not swallowed")
	}

	v.apply(engagementsMsg{report: &status.Report{
		Snapshots: []status.Snapshot{{EngagementID: "eng_a", Disposition: status.DispositionRecent}},
	}})
	if v.err != nil {
		t.Fatalf("err = %v after a successful refresh, want nil", v.err)
	}
}

func TestEngagementRefreshMsg_SchedulesAnotherRead(t *testing.T) {
	m := initialModel("")
	next, cmd := m.Update(engagementRefreshMsg{})
	if _, ok := next.(model); !ok {
		t.Fatal("Update did not return the model")
	}
	if cmd == nil {
		t.Fatal("engagementRefreshMsg produced no command — the refresh loop dies after one tick and the projection silently freezes")
	}
}

func TestEngagementsMsg_IsAppliedThroughUpdate(t *testing.T) {
	m := initialModel("")
	next, _ := m.Update(engagementsMsg{report: &status.Report{
		Snapshots: []status.Snapshot{{EngagementID: "eng_wired", Disposition: status.DispositionNeedsYou}},
	}})
	got := next.(model)

	if len(got.engagements.snapshots) != 1 || got.engagements.snapshots[0].EngagementID != "eng_wired" {
		t.Fatal("engagementsMsg did not reach model.engagements — peer-tui is not consuming the shared read model")
	}
	rows := got.engagements.cockpitRows()
	if len(rows) != 1 || rows[0].bucket != cockpitNeedsYou {
		t.Fatal("the attention pile did not survive the trip through Update")
	}
}

func TestCockpitRendersTheThreeDispositionBuckets(t *testing.T) {
	m := initialModel("")
	m.ready = true
	m.width, m.height = 120, 32
	m.engagements.apply(engagementsMsg{report: &status.Report{Snapshots: []status.Snapshot{
		{EngagementID: "eng_needs", Name: "approve deploy", Seat: "codex", Disposition: status.DispositionNeedsYou, Recommendation: "Review the failed gate."},
		{EngagementID: "eng_active", Name: "build cockpit", Seat: "claude", Disposition: status.DispositionActive},
		{EngagementID: "eng_stale", Name: "find quiet worker", Seat: "gemini", Disposition: status.DispositionStale, Assessment: "No recent event."},
		{EngagementID: "eng_recent", Name: "inspect result", Seat: "codex", Disposition: status.DispositionRecent},
	}}})

	out := m.View()
	for _, want := range []string{
		"Needs you (1)",
		"Active (2)",
		"Recent (1)",
		"eng_needs",
		"eng_active",
		"eng_stale",
		"stale",
		"eng_recent",
		"Selected engagement",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("cockpit output is missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "[I] Infra") || strings.Contains(out, "[R] Peer") {
		t.Fatalf("legacy Infra/Peer panels remain co-equal top-level tabs:\n%s", out)
	}
}

func TestCockpitKeyboardNavigationCrossesBuckets(t *testing.T) {
	m := initialModel("")
	m.engagements.apply(engagementsMsg{report: &status.Report{Snapshots: []status.Snapshot{
		{EngagementID: "eng_a_recent", Disposition: status.DispositionRecent},
		{EngagementID: "eng_b_needs", Disposition: status.DispositionNeedsYou},
		{EngagementID: "eng_c_active", Disposition: status.DispositionActive},
	}}})

	for _, want := range []string{"eng_c_active", "eng_a_recent"} {
		next, _ := m.Update(tea.KeyMsg{Type: tea.KeyDown})
		m = next.(model)
		if got := m.selectedCockpitRow().snapshot.EngagementID; got != want {
			t.Fatalf("down selected %q, want %q", got, want)
		}
	}

	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyUp})
	m = next.(model)
	if got := m.selectedCockpitRow().snapshot.EngagementID; got != "eng_c_active" {
		t.Fatalf("up selected %q, want eng_c_active", got)
	}
}

func TestCockpitRefreshKeepsTheSelectedEngagementWhenEarlierRowsArrive(t *testing.T) {
	m := initialModel("")
	next, _ := m.Update(engagementsMsg{report: &status.Report{Snapshots: []status.Snapshot{
		{EngagementID: "eng_active", Disposition: status.DispositionActive},
		{EngagementID: "eng_recent", Disposition: status.DispositionRecent},
	}}})
	m = next.(model)
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = next.(model)
	if got := m.selectedCockpitRow().snapshot.EngagementID; got != "eng_recent" {
		t.Fatalf("before refresh selected %q, want eng_recent", got)
	}

	next, _ = m.Update(engagementsMsg{report: &status.Report{Snapshots: []status.Snapshot{
		{EngagementID: "eng_needs", Disposition: status.DispositionNeedsYou},
		{EngagementID: "eng_active", Disposition: status.DispositionActive},
		{EngagementID: "eng_recent", Disposition: status.DispositionRecent},
	}}})
	m = next.(model)
	if m.selectedCockpit != 2 || m.selectedCockpitID != "eng_recent" {
		t.Fatalf("refresh selection = index %d id %q, want index 2 / eng_recent", m.selectedCockpit, m.selectedCockpitID)
	}
	if got := m.selectedCockpitRow().snapshot.EngagementID; got != "eng_recent" {
		t.Fatalf("refresh silently moved selection to %q, want eng_recent", got)
	}
}

func TestCockpitRefreshClampsASelectionWhoseRowDisappeared(t *testing.T) {
	m := initialModel("")
	m.selectedCockpit = 2
	m.engagements.apply(engagementsMsg{report: &status.Report{Snapshots: []status.Snapshot{
		{EngagementID: "eng_one", Disposition: status.DispositionActive},
		{EngagementID: "eng_two", Disposition: status.DispositionRecent},
		{EngagementID: "eng_three", Disposition: status.DispositionRecent},
	}}})

	next, _ := m.Update(engagementsMsg{report: &status.Report{Snapshots: []status.Snapshot{
		{EngagementID: "eng_one", Disposition: status.DispositionActive},
	}}})
	got := next.(model)
	if got.selectedCockpit != 0 || got.selectedCockpitRow().snapshot.EngagementID != "eng_one" {
		t.Fatalf("refresh left selection detached: index=%d row=%q", got.selectedCockpit, got.selectedCockpitRow().snapshot.EngagementID)
	}
}

func TestCockpitNamesNextActionForEmptyStaleAndErrorStates(t *testing.T) {
	tests := []struct {
		name      string
		view      engagementView
		wantNext  string
		wantState string
	}{
		{
			name:      "empty",
			view:      engagementView{haveRead: true},
			wantNext:  "Next: run `peer ask`",
			wantState: "No engagements.",
		},
		{
			name: "stale snapshot",
			view: engagementView{
				haveRead:  true,
				snapshots: []status.Snapshot{{EngagementID: "eng_kept", Disposition: status.DispositionActive}},
				checkedAt: time.Now().Add(-2 * time.Minute),
				err:       errors.New("registry unreadable"),
			},
			wantNext:  "Next: run `peer status`",
			wantState: "Stale data — refresh failed: registry unreadable.",
		},
		{
			name:      "initial error",
			view:      engagementView{err: errors.New("registry unreadable")},
			wantNext:  "Next: run `peer status`",
			wantState: "Could not load engagements: registry unreadable.",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := initialModel("")
			m.ready = true
			m.width, m.height = 100, 24
			m.engagements = tt.view
			out := m.View()
			for _, want := range []string{tt.wantNext, tt.wantState} {
				if !strings.Contains(out, want) {
					t.Fatalf("state text is not actionable; want %q in:\n%s", want, out)
				}
			}
		})
	}
}

func TestCockpitShowsIngestionWarningsAndStaleSnapshotAge(t *testing.T) {
	m := initialModel("")
	m.engagements = engagementView{
		haveRead:       true,
		checkedAt:      time.Now().Add(-2 * time.Minute),
		snapshots:      []status.Snapshot{{EngagementID: "eng_kept", Disposition: status.DispositionActive}},
		parseErrors:    2,
		fieldsRejected: 3,
		logMissing:     true,
		err:            errors.New("registry unreadable"),
	}

	out := m.renderCockpitNotice()
	for _, want := range []string{
		"Last successful snapshot is",
		"old; snapshot retained",
		"2 event parse errors",
		"3 event fields rejected",
		"event log missing",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("notice is missing %q:\n%s", want, out)
		}
	}
}

func TestCockpitEmptyDetailDoesNotRepeatTheNoticeAction(t *testing.T) {
	for _, view := range []engagementView{
		{},
		{haveRead: true},
		{err: errors.New("registry unreadable")},
	} {
		m := initialModel("")
		m.engagements = view
		if detail := m.renderCockpitDetail(); detail != paneTitleStyle.Render("Selected engagement")+"\n\nNo engagement selected." {
			t.Fatalf("empty detail repeats or contradicts the notice action:\n%s", detail)
		}
	}
}

func TestCockpitViewportKeepsSelectedRowAndFooterVisible(t *testing.T) {
	m := initialModel("")
	next, _ := m.Update(tea.WindowSizeMsg{Width: 70, Height: 16})
	m = next.(model)

	snapshots := []status.Snapshot{{EngagementID: "eng_needs", Disposition: status.DispositionNeedsYou}}
	for i := 0; i < 20; i++ {
		snapshots = append(snapshots, status.Snapshot{
			EngagementID: fmt.Sprintf("eng_active_%02d", i),
			Disposition:  status.DispositionActive,
		})
	}
	snapshots = append(snapshots, status.Snapshot{EngagementID: "eng_recent", Disposition: status.DispositionRecent})
	next, _ = m.Update(engagementsMsg{report: &status.Report{Snapshots: snapshots}})
	m = next.(model)

	for i := 0; i < 11; i++ {
		next, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
		m = next.(model)
	}
	if got := m.selectedCockpitRow().snapshot.EngagementID; got != "eng_active_10" {
		t.Fatalf("selected row = %q, want eng_active_10", got)
	}
	if m.cockpitViewport.YOffset == 0 {
		t.Fatal("long cockpit list did not scroll to keep the selected row visible")
	}
	out := m.View()
	for _, want := range []string{"eng_active_10", "j/k select | g/G first/last | q quit"} {
		if !strings.Contains(out, want) {
			t.Errorf("small terminal output lost %q:\n%s", want, out)
		}
	}
}

func TestCockpitNarrowLayoutDoesNotForceTwentyColumns(t *testing.T) {
	m := initialModel("")
	m.ready = true
	m.width, m.height = 21, 16
	m.engagements.apply(engagementsMsg{report: &status.Report{Snapshots: []status.Snapshot{
		{EngagementID: "needs", Disposition: status.DispositionNeedsYou},
		{EngagementID: "active", Disposition: status.DispositionActive},
		{EngagementID: "recent", Disposition: status.DispositionRecent},
	}}})
	if got := m.cockpitLayout().listWidth; got != 19 {
		t.Fatalf("21-column terminal got list width %d, want 19 inside the two-column border", got)
	}
	out := m.View()
	assertCockpitFrameFits(t, out, m.width, m.height)
	if !strings.Contains(out, "Needs you (1)") {
		t.Errorf("narrow frame did not render its first bucket:\n%s", out)
	}
}

func TestCockpitNarrowDetailPrioritizesNextAction(t *testing.T) {
	m := initialModel("")
	m.ready = true
	m.width, m.height = 58, 18
	m.engagements.apply(engagementsMsg{report: &status.Report{Snapshots: []status.Snapshot{{
		EngagementID:   "eng_narrow",
		Disposition:    status.DispositionNeedsYou,
		Assessment:     strings.Repeat("assessment ", 20),
		Recommendation: strings.Repeat("recommendation ", 20),
	}}}})

	layout := m.cockpitLayout()
	if !layout.showDetail || layout.detailHeight != 2 {
		t.Fatalf("narrow layout = %+v, want a two-line detail viewport", layout)
	}
	out := m.View()
	if !strings.Contains(out, "Next: run `peer status eng_narrow`") {
		t.Fatalf("narrow detail clipped the selected engagement's next action:\n%s", out)
	}
	if strings.Contains(out, "assessment: ") || strings.Contains(out, "recommendation: ") {
		t.Fatalf("narrow detail displayed optional fields before its next action:\n%s", out)
	}
}

func TestCockpitWrapsStaleNoticeWithinNarrowFrame(t *testing.T) {
	m := initialModel("")
	m.ready = true
	m.width, m.height = 60, 24
	m.engagements = engagementView{
		haveRead:       true,
		checkedAt:      time.Now().Add(-2 * time.Minute),
		snapshots:      []status.Snapshot{{EngagementID: "eng_kept", Disposition: status.DispositionActive}},
		parseErrors:    2,
		fieldsRejected: 3,
		logMissing:     true,
		err:            errors.New("registry unreadable"),
	}

	out := m.View()
	assertCockpitFrameFits(t, out, m.width, m.height)
	lines := strings.Split(out, "\n")
	if len(lines) < 2 || !strings.Contains(lines[1], "Next:") {
		t.Fatalf("the stale frame did not lead with its next action:\n%s", out)
	}
	if !strings.Contains(out, "Next: run `peer status`") {
		t.Fatalf("the stale frame lost the peer status action:\n%s", out)
	}
}

func TestCockpitTruncatesLongRowsBeforeViewport(t *testing.T) {
	m := initialModel("")
	next, _ := m.Update(tea.WindowSizeMsg{Width: 40, Height: 20})
	m = next.(model)

	snapshots := []status.Snapshot{{EngagementID: "eng_needs", Disposition: status.DispositionNeedsYou}}
	for i := 0; i < 14; i++ {
		snapshots = append(snapshots, status.Snapshot{
			EngagementID: fmt.Sprintf("eng_active_%02d", i),
			Name:         strings.Repeat("a long engagement name ", 5),
			Assessment:   strings.Repeat("an assessment that must stay on one row ", 3),
			Disposition:  status.DispositionActive,
		})
	}
	next, _ = m.Update(engagementsMsg{report: &status.Report{Snapshots: snapshots}})
	m = next.(model)
	for i := 0; i < 11; i++ {
		next, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
		m = next.(model)
	}

	if !strings.Contains(m.cockpitViewport.View(), "eng_active_10") {
		t.Fatalf("selected long row is outside the viewport:\n%s", m.cockpitViewport.View())
	}
	for _, line := range strings.Split(m.cockpitViewport.View(), "\n") {
		if got := lipgloss.Width(line); got > m.cockpitViewport.Width {
			t.Fatalf("viewport line width = %d, want at most %d: %q", got, m.cockpitViewport.Width, line)
		}
	}
	assertCockpitFrameFits(t, m.View(), m.width, m.height)
}

func assertCockpitFrameFits(t *testing.T, frame string, width, height int) {
	t.Helper()
	lines := strings.Split(frame, "\n")
	if len(lines) > height {
		t.Fatalf("frame is %d lines tall in a %d-line terminal:\n%s", len(lines), height, frame)
	}
	for i, line := range lines {
		if got := lipgloss.Width(line); got > width {
			t.Fatalf("frame line %d is %d columns wide in a %d-column terminal: %q", i, got, width, line)
		}
	}
}

func TestCockpitKeepsThreeBucketsInAuditedAppearanceModes(t *testing.T) {
	m := initialModel("")
	m.ready = true
	m.width, m.height = 58, 32
	m.engagements.apply(engagementsMsg{report: &status.Report{Snapshots: []status.Snapshot{
		{EngagementID: "eng_needs", Disposition: status.DispositionNeedsYou},
		{EngagementID: "eng_active", Disposition: status.DispositionActive},
		{EngagementID: "eng_recent", Disposition: status.DispositionRecent},
	}}})

	for _, tc := range []struct {
		name         string
		glyphs       glyphSet
		palette      palette
		colorProfile termenv.Profile
		wantANSI     bool
		dropped      int64
	}{
		{name: "ascii no-color", glyphs: asciiGlyphs, palette: defaultPalette, colorProfile: termenv.Ascii, dropped: 1},
		{name: "high contrast", glyphs: unicodeGlyphs, palette: highContrastPalette, colorProfile: termenv.TrueColor, wantANSI: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			previousProfile := lipgloss.ColorProfile()
			previousDrops := atomic.LoadInt64(&eventDropCount)
			defer func() {
				lipgloss.SetColorProfile(previousProfile)
				atomic.StoreInt64(&eventDropCount, previousDrops)
			}()
			atomic.StoreInt64(&eventDropCount, tc.dropped)
			lipgloss.SetColorProfile(tc.colorProfile)
			withGlyphs(t, tc.glyphs, func() {
				withPalette(t, tc.palette, func() {
					out := m.View()
					for _, want := range []string{"Needs you (1)", "Active (1)", "Recent (1)", "eng_needs", "eng_active", "eng_recent", "Selected engagement"} {
						if !strings.Contains(out, want) {
							t.Errorf("%s lost %q:\n%s", tc.name, want, out)
						}
					}
					if tc.glyphs.name == asciiGlyphs.name {
						for _, r := range out {
							if r > unicode.MaxASCII {
								t.Errorf("%s output contains non-ASCII rune %q:\n%s", tc.name, r, out)
							}
						}
					}
					if tc.colorProfile == termenv.Ascii && strings.Contains(out, "\x1b[") {
						t.Errorf("%s output contains an ANSI color escape:\n%s", tc.name, out)
					}
					if tc.wantANSI && !strings.Contains(out, "\x1b[") {
						t.Errorf("%s did not render a color escape under TrueColor; this does not exercise the high-contrast palette:\n%s", tc.name, out)
					}
				})
			})
		})
	}
}
