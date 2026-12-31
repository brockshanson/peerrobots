package main

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/peerrobots/peerrobots/internal/peer/status"
)

const engagementRefreshInterval = 5 * time.Second

type engagementsMsg struct {
	report *status.Report
	err    error
}

type engagementView struct {
	snapshots []status.Snapshot

	checkedAt time.Time
	haveRead  bool

	err error

	parseErrors    int
	fieldsRejected int
	logMissing     bool
}

type cockpitBucket string

const (
	cockpitNeedsYou cockpitBucket = "Needs you"
	cockpitActive   cockpitBucket = "Active"
	cockpitRecent   cockpitBucket = "Recent"
)

type cockpitRow struct {
	bucket   cockpitBucket
	snapshot status.Snapshot
}

func (v engagementView) cockpitRows() []cockpitRow {
	rows := make([]cockpitRow, 0, len(v.snapshots))
	for _, snapshot := range v.snapshots {
		bucket := cockpitActive
		switch {
		case snapshot.Disposition.NeedsAttention():
			bucket = cockpitNeedsYou
		case snapshot.Disposition.Terminal():
			bucket = cockpitRecent
		}
		rows = append(rows, cockpitRow{bucket: bucket, snapshot: snapshot})
	}
	sort.SliceStable(rows, func(i, j int) bool {
		return cockpitBucketRank(rows[i].bucket) < cockpitBucketRank(rows[j].bucket)
	})
	return rows
}

func cockpitBucketRank(bucket cockpitBucket) int {
	switch bucket {
	case cockpitNeedsYou:
		return 0
	case cockpitActive:
		return 1
	case cockpitRecent:
		return 2
	default:
		return 3
	}
}

func (m model) cockpitSelectionIndex(rows []cockpitRow) int {
	if len(rows) == 0 {
		return -1
	}
	if m.selectedCockpitID != "" {
		for i, row := range rows {
			if row.snapshot.EngagementID == m.selectedCockpitID {
				return i
			}
		}
	}
	if m.selectedCockpit < 0 {
		return 0
	}
	if m.selectedCockpit >= len(rows) {
		return len(rows) - 1
	}
	return m.selectedCockpit
}

func (m *model) reconcileCockpitSelection() {
	rows := m.engagements.cockpitRows()
	selected := m.cockpitSelectionIndex(rows)
	if selected < 0 {
		m.selectedCockpit = 0
		m.selectedCockpitID = ""
		return
	}
	m.selectedCockpit = selected
	m.selectedCockpitID = rows[selected].snapshot.EngagementID
}

func (m model) selectedCockpitRow() cockpitRow {
	rows := m.engagements.cockpitRows()
	selected := m.cockpitSelectionIndex(rows)
	if selected < 0 {
		return cockpitRow{}
	}
	return rows[selected]
}

func (m *model) moveCockpitSelection(delta int) {
	rows := m.engagements.cockpitRows()
	if len(rows) == 0 {
		m.selectedCockpit = 0
		m.selectedCockpitID = ""
		return
	}
	m.reconcileCockpitSelection()
	m.selectedCockpit += delta
	if m.selectedCockpit < 0 {
		m.selectedCockpit = 0
	}
	if m.selectedCockpit >= len(rows) {
		m.selectedCockpit = len(rows) - 1
	}
	m.selectedCockpitID = rows[m.selectedCockpit].snapshot.EngagementID
	m.syncCockpitViewports()
}

func (m *model) selectCockpitBoundary(last bool) {
	rows := m.engagements.cockpitRows()
	if len(rows) == 0 {
		m.selectedCockpit = 0
		m.selectedCockpitID = ""
		return
	}
	if last {
		m.selectedCockpit = len(rows) - 1
	} else {
		m.selectedCockpit = 0
	}
	m.selectedCockpitID = rows[m.selectedCockpit].snapshot.EngagementID
	m.syncCockpitViewports()
}

func (m model) renderCockpit() string {
	layout := m.cockpitLayout()
	notice := m.renderCockpitNoticeForWidth(m.width)
	listPane := centerPaneFocused.Width(layout.listWidth).Height(layout.listHeight).Render(m.cockpitListViewport(layout).View())
	if !layout.showDetail {
		return notice + "\n" + listPane
	}
	detailPane := logPaneFocused.Width(layout.detailWidth).Height(layout.detailHeight).Render(m.cockpitDetailViewportForRender(layout).View())
	if layout.wide {
		return notice + "\n" + lipgloss.JoinHorizontal(lipgloss.Top, listPane, detailPane)
	}
	return notice + "\n" + listPane + "\n" + detailPane
}

func (m model) renderCockpitNoticeForWidth(width int) string {
	return lipgloss.NewStyle().Width(max(1, width)).Render(m.renderCockpitNotice())
}

type cockpitPaneLayout struct {
	wide                      bool
	showDetail                bool
	listWidth, listHeight     int
	detailWidth, detailHeight int
}

func (m model) cockpitLayout() cockpitPaneLayout {
	width, height := m.width, m.height
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}

	noticeHeight := lipgloss.Height(m.renderCockpitNoticeForWidth(width))
	footerHeight := lipgloss.Height(lipgloss.NewStyle().Width(width).Render(m.renderFooter()))

	if width >= 80 {
		listOuterWidth := width * 3 / 5
		detailOuterWidth := width - listOuterWidth
		return cockpitPaneLayout{
			wide:         true,
			showDetail:   true,
			listWidth:    max(1, listOuterWidth-2),
			detailWidth:  max(1, detailOuterWidth-2),
			listHeight:   max(1, height-noticeHeight-footerHeight-6),
			detailHeight: max(1, height-noticeHeight-footerHeight-6),
		}
	}

	paneWidth := max(1, width-2)
	if height < noticeHeight+footerHeight+11 {
		return cockpitPaneLayout{
			listWidth:  paneWidth,
			listHeight: max(1, height-noticeHeight-footerHeight-5),
		}
	}

	availableInnerHeight := height - noticeHeight - footerHeight - 9
	detailHeight := max(1, availableInnerHeight/3)
	return cockpitPaneLayout{
		showDetail:   true,
		listWidth:    paneWidth,
		listHeight:   max(1, availableInnerHeight-detailHeight),
		detailWidth:  paneWidth,
		detailHeight: detailHeight,
	}
}

func (m model) cockpitListViewport(layout cockpitPaneLayout) viewport.Model {
	v := m.cockpitViewport
	if v.Width != layout.listWidth || v.Height != layout.listHeight {
		v = viewport.New(layout.listWidth, layout.listHeight)
	}
	v.SetContent(m.renderCockpitList(layout.listWidth))
	m.keepCockpitSelectionVisible(&v)
	return v
}

func (m model) cockpitDetailViewportForRender(layout cockpitPaneLayout) viewport.Model {
	v := m.cockpitDetailViewport
	if v.Width != layout.detailWidth || v.Height != layout.detailHeight {
		v = viewport.New(layout.detailWidth, layout.detailHeight)
	}
	v.SetContent(lipgloss.NewStyle().Width(layout.detailWidth).Render(m.renderCockpitDetail()))
	return v
}

func (m *model) syncCockpitViewports() {
	layout := m.cockpitLayout()
	m.cockpitViewport = m.cockpitListViewport(layout)
	if layout.showDetail {
		m.cockpitDetailViewport = m.cockpitDetailViewportForRender(layout)
		m.cockpitDetailViewport.GotoTop()
	}
}

func (m model) keepCockpitSelectionVisible(v *viewport.Model) {
	rows := m.engagements.cockpitRows()
	selected := m.cockpitSelectionIndex(rows)
	if selected < 0 || v.Height < 1 {
		return
	}
	selectedLine := cockpitRowLine(rows, selected)
	if selectedLine < v.YOffset {
		v.SetYOffset(selectedLine)
	} else if selectedLine >= v.YOffset+v.Height {
		v.SetYOffset(selectedLine - v.Height + 1)
	}
}

func cockpitRowLine(rows []cockpitRow, selected int) int {
	line := 1
	for _, bucket := range []cockpitBucket{cockpitNeedsYou, cockpitActive, cockpitRecent} {
		line += 2
		count := 0
		for _, row := range rows {
			if row.bucket == bucket {
				count++
			}
		}
		if count == 0 {
			line++
			continue
		}
		for i, row := range rows {
			if row.bucket != bucket {
				continue
			}
			if i == selected {
				return line
			}
			line++
		}
	}
	return 0
}

func (m model) renderCockpitNotice() string {
	var notice string
	switch {
	case m.engagements.err != nil && !m.engagements.haveRead:
		notice = fmt.Sprintf("Next: run `peer status` to inspect the registry. Could not load engagements: %v.", m.engagements.err)
	case m.engagements.err != nil:
		age := "unknown age"
		if !m.engagements.checkedAt.IsZero() {
			age = time.Since(m.engagements.checkedAt).Round(time.Second).String() + " old"
		}
		notice = fmt.Sprintf("Next: run `peer status` to inspect the registry. Stale data %s refresh failed: %v. Last successful snapshot is %s; snapshot retained.", uiGlyph("dash"), m.engagements.err, age)
	case !m.engagements.haveRead:
		notice = "Next: wait for the first status snapshot. Loading engagements."
	case len(m.engagements.snapshots) == 0:
		notice = "Next: run `peer ask` to start a bounded consultation. No engagements."
	default:
		notice = "Engagements: use j/k or up/down to select; q quits."
	}
	return notice + m.renderCockpitIngestionNotice()
}

func (m model) renderCockpitIngestionNotice() string {
	var gaps []string
	if m.engagements.parseErrors > 0 {
		gaps = append(gaps, fmt.Sprintf("%d event parse errors", m.engagements.parseErrors))
	}
	if m.engagements.fieldsRejected > 0 {
		gaps = append(gaps, fmt.Sprintf("%d event fields rejected", m.engagements.fieldsRejected))
	}
	if m.engagements.logMissing {
		gaps = append(gaps, "event log missing")
	}
	if len(gaps) == 0 {
		return ""
	}
	return " Ingestion warning: " + strings.Join(gaps, "; ") + "."
}

func (m model) renderCockpitList(width int) string {
	rows := m.engagements.cockpitRows()
	selected := m.cockpitSelectionIndex(rows)
	var out []string
	out = append(out, truncateCockpitLine(paneTitleStyle.Render("Engagements"), width))

	for _, bucket := range []cockpitBucket{cockpitNeedsYou, cockpitActive, cockpitRecent} {
		count := 0
		for _, row := range rows {
			if row.bucket == bucket {
				count++
			}
		}
		out = append(out, "", truncateCockpitLine(sectionTitleStyle.Render(fmt.Sprintf("%s (%d)", bucket, count)), width))
		if count == 0 {
			out = append(out, truncateCockpitLine(dimStyle.Render("  None."), width))
			continue
		}
		for i, row := range rows {
			if row.bucket != bucket {
				continue
			}
			line := m.renderCockpitRow(row, i == selected, width)
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

func (m model) renderCockpitRow(row cockpitRow, selected bool, width int) string {
	name := row.snapshot.Name
	if name == "" {
		name = row.snapshot.EngagementID
	}
	meta := []string{string(row.snapshot.Disposition), row.snapshot.EngagementID}
	if row.snapshot.Seat != "" {
		meta = append(meta, row.snapshot.Seat)
	}
	line := fmt.Sprintf("%s [%s] %s", activeIndicator(selected), strings.Join(meta, " / "), name)
	if assessment := cockpitTrim(row.snapshot.Assessment, 44); assessment != "" {
		line += " " + uiGlyph("dash") + " " + assessment
	}
	line = truncateCockpitLine(line, width)
	if selected {
		return selectedStyle.Render(line)
	}
	return line
}

func truncateCockpitLine(line string, width int) string {
	tail := "…"
	if activeGlyphs.name == asciiGlyphs.name {
		tail = "..."
	}
	return ansi.Truncate(line, max(1, width), tail)
}

func (m model) renderCockpitDetail() string {
	row := m.selectedCockpitRow()
	if row.snapshot.EngagementID == "" {
		return paneTitleStyle.Render("Selected engagement") + "\n\nNo engagement selected."
	}

	snapshot := row.snapshot
	lines := []string{
		paneTitleStyle.Render("Selected engagement"),
		"Next: run `peer status " + snapshot.EngagementID + "` for evidence.",
		"",
		"id: " + snapshot.EngagementID,
		"disposition: " + string(snapshot.Disposition),
	}
	if snapshot.Name != "" {
		lines = append(lines, "name: "+snapshot.Name)
	}
	if snapshot.Seat != "" {
		lines = append(lines, "agent: "+snapshot.Seat)
	}
	if snapshot.DriverTier != "" {
		lines = append(lines, "driver: "+snapshot.DriverTier)
	}
	if snapshot.State != "" {
		lines = append(lines, "state: "+string(snapshot.State))
	}
	if snapshot.Assessment != "" {
		lines = append(lines, "", "assessment: "+snapshot.Assessment)
	}
	if snapshot.Recommendation != "" {
		lines = append(lines, "recommendation: "+snapshot.Recommendation)
	}
	return strings.Join(lines, "\n")
}

func cockpitTrim(s string, limit int) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit-3]) + "..."
}

func (v *engagementView) apply(msg engagementsMsg) {
	if msg.err != nil {
		v.err = msg.err
		return
	}
	v.err = nil
	if msg.report == nil {
		return
	}
	v.snapshots = msg.report.Snapshots
	v.parseErrors = msg.report.EventParseErrors
	v.fieldsRejected = msg.report.EventFieldsRejected
	v.logMissing = msg.report.EventLogMissing
	v.checkedAt = time.Now()
	v.haveRead = true
}

func refreshEngagements(logPath string) tea.Cmd {
	return func() tea.Msg {
		logDir := ""
		if logPath != "" {
			logDir = filepath.Dir(logPath)
		}
		report, err := status.Query(status.Options{
			LogDir:          logDir,
			IncludeTerminal: true,
		})
		return engagementsMsg{report: report, err: err}
	}
}

func engagementTick() tea.Cmd {
	return tea.Tick(engagementRefreshInterval, func(time.Time) tea.Msg {
		return engagementRefreshMsg{}
	})
}

type engagementRefreshMsg struct{}
