// peer-tui: Bubble Tea engagement cockpit for PeerRobots.
//
// Features:
// - Needs you / Active / Recent engagement buckets
// - Keyboard navigation with a responsive list/detail shell
// - Live event-derived session state in the compact footer
//
// Usage:
//   go run ./cmd/peer-tui
//   go run ./cmd/peer-tui --log .peerrobots/events/events.jsonl

package main

import (
	"bufio"
	"flag"
	"fmt"
	"log"
	"os"
	"sync/atomic"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/event"
	"github.com/peerrobots/peerrobots/internal/peer/stateroot"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/nxadm/tail"
)

const maxEvents = 500

var (
	eventDropCount     int64
	eventScanTruncated int64
)

func incEventDropCount() {
	atomic.AddInt64(&eventDropCount, 1)
}

func markEventScanTruncated() {
	atomic.AddInt64(&eventScanTruncated, 1)
}

type sessionState int

const (
	stateIdle sessionState = iota
	stateThinking
	stateComplete
)

// Event is the canonical consumer envelope, not a TUI-local redeclaration.
// An alias, not a defined type, so every existing call site keeps
// compiling and the two can never drift again. Points at
// internal/peer/event.Event directly, since that package is the single
// codec owner.
type Event = event.Event

func loadEventsFile(path string) []Event {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	var evs []Event
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), event.ReaderMaxLineBytes)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			continue
		}
		ev, err := event.DecodeEventStrict([]byte(line))
		if err != nil {
			log.Printf("peer-tui: dropping unparseable event in %s: %v", path, err)
			incEventDropCount()
			continue
		}
		evs = append(evs, ev)
	}
	if err := scanner.Err(); err != nil {
		log.Printf("peer-tui: scan of %s stopped early after %d loaded events: %v", path, len(evs), err)
		markEventScanTruncated()
	}
	return evs
}

type eventMsg Event
type errMsg error
type heartbeatMsg time.Time

var (
	agentColors       map[string]lipgloss.Style
	defaultAgentStyle lipgloss.Style

	dimStyle lipgloss.Style

	selectedStyle lipgloss.Style

	paneTitleStyle    lipgloss.Style
	centerPaneFocused lipgloss.Style
	logPaneFocused    lipgloss.Style

	spinnerStyle      lipgloss.Style
	sectionTitleStyle lipgloss.Style
)

type model struct {
	logPath   string
	events    []Event
	eventChan chan Event
	spinner   spinner.Model
	ready     bool
	activeRun string
	width     int
	height    int
	err       error

	state         sessionState
	activeAgent   string
	thinkingStart time.Time
	currentRound  int
	totalRounds   int
	sessionStart  time.Time
	lastEventTime time.Time

	selectedCockpit       int
	selectedCockpitID     string
	cockpitViewport       viewport.Model
	cockpitDetailViewport viewport.Model

	engagements engagementView
}

func initialModel(logPath string) model {
	s := spinner.New()
	s.Spinner = spinner.Dot
	s.Style = spinnerStyle

	now := time.Now()

	return model{
		logPath:       logPath,
		events:        make([]Event, 0),
		eventChan:     make(chan Event, 100),
		spinner:       s,
		state:         stateIdle,
		totalRounds:   3,
		sessionStart:  now,
		lastEventTime: now,
	}
}

func tailEvents(path string, ch chan<- Event) tea.Cmd {
	return func() tea.Msg {
		t, err := tail.TailFile(path, tail.Config{
			Follow:    true,
			ReOpen:    true,
			MustExist: false,
			Poll:      true,
			// Only a newline commits an offset: without this, nxadm/tail
			// hands us a partially-written final line before EOF, and the
			// suffix later arrives as a separate unparseable line.
			CompleteLines: true,
		})
		if err != nil {
			return errMsg(err)
		}

		for line := range t.Lines {
			ev, err := event.DecodeEventStrict([]byte(line.Text))
			if err != nil {
				log.Printf("peer-tui: dropping unparseable event: %v", err)
				incEventDropCount()
				continue
			}
			ch <- ev
		}
		return nil
	}
}

func waitForEvent(ch <-chan Event) tea.Cmd {
	return func() tea.Msg {
		return eventMsg(<-ch)
	}
}

func heartbeatTick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg {
		return heartbeatMsg(t)
	})
}

func (m model) spinnerTick() tea.Cmd {
	if reducedMotion {
		return nil
	}
	return m.spinner.Tick
}

// Init
func (m model) Init() tea.Cmd {
	cmds := []tea.Cmd{
		tailEvents(m.logPath, m.eventChan),
		waitForEvent(m.eventChan),
		heartbeatTick(),

		refreshEngagements(m.logPath),
		engagementTick(),
	}
	if cmd := m.spinnerTick(); cmd != nil {
		cmds = append(cmds, cmd)
	}
	return tea.Batch(cmds...)
}

// Update
func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "up", "k":
			m.moveCockpitSelection(-1)
		case "down", "j":
			m.moveCockpitSelection(1)
		case "pgup":
			m.moveCockpitSelection(-10)
		case "pgdown":
			m.moveCockpitSelection(10)
		case "g":
			m.selectCockpitBoundary(false)
		case "G":
			m.selectCockpitBoundary(true)
		}

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.ready = true
		m.syncCockpitViewports()

	case eventMsg:
		event := Event(msg)

		m.events = append(m.events, event)
		if len(m.events) > maxEvents {
			dropped := len(m.events) - maxEvents
			m.events = m.events[dropped:]
		}

		m.lastEventTime = time.Now()

		switch event.EventType {
		case "panel_start":
			m.activeRun = event.RunID
			m.sessionStart = time.Now()
			m.state = stateIdle
			m.currentRound = 0

		case "round_start":
			if event.Data != nil {
				if rn, ok := event.Data["round_number"].(float64); ok {
					m.currentRound = int(rn)
				}
			}
			m.state = stateThinking

		case "agent_thinking", "thinking_start":
			m.activeAgent = event.AgentID
			m.thinkingStart = time.Now()
			m.state = stateThinking
			if event.Data != nil {
				if rn, ok := event.Data["round_number"].(float64); ok {
					m.currentRound = int(rn)
				}
			}

		case "thinking_delta", "response_delta":
			if m.activeAgent == "" {
				m.activeAgent = event.AgentID
				m.thinkingStart = time.Now()
			}
			m.state = stateThinking

		case "response_start":
			if event.AgentID != "" {
				m.activeAgent = event.AgentID
			}
			m.state = stateThinking

		case "thinking_complete", "response_complete":

		case "agent_response", "agent_complete", "agent_message_observed":
			if event.AgentID == m.activeAgent {
				m.activeAgent = ""
			}

		case "round_complete":
			m.state = stateIdle
			m.activeAgent = ""

		case "panel_complete":
			m.state = stateComplete
			m.activeAgent = ""

		case "tool_use_pre", "tool_use_post", "telemetry_silent",
			"stall_warning",
			"notification",
			"compact", "session_start", "session_stop", "subagent_stop",
			"user_prompt", "panel_file_change":

		case "engagement_started", "engagement_captured", "engagement_failed",
			"workflow_launch_enriched", "workflow_terminated",
			"lease_renewed", "lease_state_changed":

		case "handoff_start", "handoff_invoke", "handoff_review", "handoff_complete",
			"agent_idle", "agent_nudged", "agent_retired":

		default:
			log.Printf("peer-tui: unhandled event_type %q (event_id=%s)", event.EventType, event.EventID)
		}

		cmds = append(cmds, waitForEvent(m.eventChan))

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		if !reducedMotion {
			cmds = append(cmds, cmd)
		}

	case heartbeatMsg:
		cmds = append(cmds, heartbeatTick())

	case engagementRefreshMsg:
		cmds = append(cmds, refreshEngagements(m.logPath), engagementTick())

	case engagementsMsg:
		m.engagements.apply(msg)
		m.reconcileCockpitSelection()
		m.syncCockpitViewports()

	case errMsg:
		m.err = msg
	}

	return m, tea.Batch(cmds...)
}

// View
func (m model) View() string {
	if m.err != nil {
		return fmt.Sprintf("Error: %v\n\nPress q to quit.", m.err)
	}

	if !m.ready {
		return fmt.Sprintf("\n  %s Loading peer-tui...\n\n  Watching: %s", m.spinner.View(), m.logPath)
	}

	mainContent := m.renderCockpit()

	footer := lipgloss.NewStyle().Width(max(1, m.width)).Render(m.renderFooter())

	fullView := sectionTitleStyle.Render("Peer engagements") + "\n" + mainContent + "\n" + footer

	return fullView
}

func formatElapsed(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	mins := int(d.Minutes())
	secs := int(d.Seconds()) % 60
	return fmt.Sprintf("%dm%02ds", mins, secs)
}

func (m model) renderFooter() string {
	var stateText string
	switch m.state {
	case stateThinking:
		elapsed := time.Since(m.thinkingStart)
		activeStyle := agentStyle(m.activeAgent)
		stateText = fmt.Sprintf("%s %s %s %s",
			uiGlyph("thinking"),
			m.spinner.View(),
			activeStyle.Bold(true).Render(m.activeAgent),
			formatElapsed(elapsed))
	case stateComplete:
		stateText = uiGlyph("done") + " Done"
	default:
		stateText = uiGlyph("idle") + " Idle"
	}

	roundText := ""
	if m.currentRound > 0 {
		roundText = fmt.Sprintf("R%d/%d", m.currentRound, m.totalRounds)
	}

	sessionElapsed := formatElapsed(time.Since(m.sessionStart))

	focusText := "engagements"
	keysHint := "j/k select | g/G first/last | q quit"

	left := fmt.Sprintf("%s %s %s%s", stateText, roundText, uiGlyph("clock"), sessionElapsed)
	eventCountText := fmt.Sprintf("E:%d", len(m.events))
	if dropped := atomic.LoadInt64(&eventDropCount); dropped > 0 {
		eventCountText += dimStyle.Render(fmt.Sprintf(" %s %d dropped", uiGlyph("warn"), dropped))
	}
	if atomic.LoadInt64(&eventScanTruncated) > 0 {
		eventCountText += dimStyle.Render(" " + uiGlyph("warn") + " stream truncated")
	}
	right := fmt.Sprintf("%s [%s] | %s", eventCountText, focusText, keysHint)

	return dimStyle.Render(left) + "  " + dimStyle.Render(right)
}

func main() {
	logPath := flag.String("log", event.ResolveStreamPath(stateroot.EventLogDir(os.Getenv)), "Path to event log file")
	ascii := flag.Bool("ascii", false, "Render text-only markers (no emoji or box-drawing); also PEER_TUI_ASCII=1")
	flag.Parse()

	configureAppearance(*ascii)

	closeLog := redirectLog()
	defer closeLog()

	p := tea.NewProgram(
		initialModel(*logPath),
		tea.WithAltScreen(),
	)

	if _, err := p.Run(); err != nil {
		fmt.Printf("Error: %v\n", err)
		os.Exit(1)
	}
}
