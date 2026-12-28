package main

import (
	"os"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

type glyphSet struct {
	name string

	agents       map[string]string
	agentDefault string

	ui map[string]string
}

var unicodeGlyphs = glyphSet{
	name: "unicode",
	agents: map[string]string{
		"claude":       "●",
		"gemini":       "▲",
		"codex":        "■",
		"copilot":      "⬟",
		"orchestrator": "◆",
	},
	agentDefault: "○",
	ui: map[string]string{
		"active":          "▸",
		"participants":    "👥",
		"clock":           "⏱",
		"messages":        "💬",
		"thinking":        "💭",
		"done":            "✅",
		"idle":            "○",
		"document":        "📋",
		"synthesis":       "🔗",
		"summary":         "📝",
		"status.active":   "●",
		"status.complete": "✓",
		"status.waiting":  "⋯",
		"status.failed":   "✗",
		"status.unknown":  "?",
		"rule":            "━",
		"hrule":           "─",
		"sep":             "│",
		"bullet":          "•",
		"dash":            "—",
		"selected":        "►",
		"warn":            "⚠",
		"bar.full":        "█",
		"bar.empty":       "░",
		"bar.progress":    "▓",
	},
}

var asciiGlyphs = glyphSet{
	name: "ascii",
	agents: map[string]string{
		"claude":       "*",
		"gemini":       "^",
		"codex":        "#",
		"copilot":      "%",
		"orchestrator": "@",
	},
	agentDefault: "-",
	ui: map[string]string{
		"active":          ">",
		"participants":    "who:",
		"clock":           "t",
		"messages":        "msg",
		"thinking":        "...",
		"done":            "[done]",
		"idle":            "[idle]",
		"document":        "[doc]",
		"synthesis":       "[syn]",
		"summary":         "[sum]",
		"status.active":   "*",
		"status.complete": "+",
		"status.waiting":  "...",
		"status.failed":   "x",
		"status.unknown":  "?",
		"rule":            "-",
		"hrule":           "-",
		"sep":             "|",
		"bullet":          "*",
		"dash":            "-",
		"selected":        ">",
		"warn":            "!",
		"bar.full":        "#",
		"bar.empty":       ".",
		"bar.progress":    "=",
	},
}

var activeGlyphs = unicodeGlyphs

func asciiRequested(flagASCII bool, env string) bool {
	if flagASCII {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "", "0", "false", "no", "off":
		return false
	}
	return true
}

func resolveGlyphs(flagASCII bool, env string) glyphSet {
	if asciiRequested(flagASCII, env) {
		return asciiGlyphs
	}
	return unicodeGlyphs
}

func agentMarker(agent string) string {
	if g, ok := activeGlyphs.agents[strings.ToLower(strings.TrimSpace(agent))]; ok {
		return g
	}
	return activeGlyphs.agentDefault
}

func uiGlyph(key string) string {
	if g, ok := activeGlyphs.ui[key]; ok {
		return g
	}
	return ""
}

func activeIndicator(isActive bool) string {
	if isActive {
		return uiGlyph("active")
	}
	return " "
}

// asciiBorder is lipgloss's box-drawing border rewritten in pure ASCII
// (lipgloss v1.0.0 ships no ASCII border of its own).
var asciiBorder = lipgloss.Border{
	Top:          "-",
	Bottom:       "-",
	Left:         "|",
	Right:        "|",
	TopLeft:      "+",
	TopRight:     "+",
	BottomLeft:   "+",
	BottomRight:  "+",
	MiddleLeft:   "+",
	MiddleRight:  "+",
	Middle:       "+",
	MiddleTop:    "+",
	MiddleBottom: "+",
}

func paneBorder() lipgloss.Border {
	if activeGlyphs.name == asciiGlyphs.name {
		return asciiBorder
	}
	return lipgloss.RoundedBorder()
}

type palette struct {
	name string

	agents       map[string]lipgloss.Color
	agentDefault lipgloss.Color

	dim         lipgloss.Color
	selectionBg lipgloss.Color
	title       lipgloss.Color

	border      lipgloss.Color
	focusCenter lipgloss.Color
	focusLog    lipgloss.Color

	spinner      lipgloss.Color
	sectionTitle lipgloss.Color
}

var defaultPalette = palette{
	name: "default",
	agents: map[string]lipgloss.Color{
		"claude":       lipgloss.Color("135"),
		"gemini":       lipgloss.Color("42"),
		"codex":        lipgloss.Color("33"),
		"copilot":      lipgloss.Color("208"),
		"orchestrator": lipgloss.Color("51"),
	},
	agentDefault: lipgloss.Color("252"),
	dim:          lipgloss.Color("241"),
	selectionBg:  lipgloss.Color("236"),
	title:        lipgloss.Color("229"),
	border:       lipgloss.Color("240"),
	focusCenter:  lipgloss.Color("135"),
	focusLog:     lipgloss.Color("42"),
	spinner:      lipgloss.Color("205"),
	sectionTitle: lipgloss.Color("135"),
}

// highContrastPalette trades the muted 240-series greys for bright, widely
// separated ANSI colors: every foreground here clears a 7:1 contrast ratio
// against a black terminal background, and no two adjacent roles share a hue.
var highContrastPalette = palette{
	name: "high-contrast",
	agents: map[string]lipgloss.Color{
		"claude":       lipgloss.Color("213"),
		"gemini":       lipgloss.Color("82"),
		"codex":        lipgloss.Color("87"),
		"copilot":      lipgloss.Color("220"),
		"orchestrator": lipgloss.Color("226"),
	},
	agentDefault: lipgloss.Color("231"),
	dim:          lipgloss.Color("250"),
	selectionBg:  lipgloss.Color("238"),
	title:        lipgloss.Color("231"),
	border:       lipgloss.Color("252"),
	focusCenter:  lipgloss.Color("213"),
	focusLog:     lipgloss.Color("82"),
	spinner:      lipgloss.Color("213"),
	sectionTitle: lipgloss.Color("213"),
}

var palettes = map[string]palette{
	"default":       defaultPalette,
	"high-contrast": highContrastPalette,
}

func resolveTheme(name string) palette {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "high-contrast", "highcontrast", "high_contrast", "hc", "contrast":
		return highContrastPalette
	default:
		return defaultPalette
	}
}

var activePalette = defaultPalette

var reducedMotion bool

func reducedMotionRequested(env string) bool {
	switch strings.ToLower(strings.TrimSpace(env)) {
	case "", "0", "false", "no", "off":
		return false
	default:
		return true
	}
}

func applyPalette(p palette) {
	activePalette = p

	agentColors = make(map[string]lipgloss.Style, len(p.agents))
	for name, c := range p.agents {
		agentColors[name] = lipgloss.NewStyle().Foreground(c)
	}
	defaultAgentStyle = lipgloss.NewStyle().Foreground(p.agentDefault)

	dimStyle = lipgloss.NewStyle().Foreground(p.dim)

	selectedStyle = lipgloss.NewStyle().
		Background(p.selectionBg).
		Bold(true)

	paneTitleStyle = lipgloss.NewStyle().Bold(true).Foreground(p.title)
	centerPaneFocused = lipgloss.NewStyle().
		Border(paneBorder()).
		BorderForeground(p.focusCenter)
	logPaneFocused = lipgloss.NewStyle().
		Border(paneBorder()).
		BorderForeground(p.focusLog)

	spinnerStyle = lipgloss.NewStyle().Foreground(p.spinner)
	sectionTitleStyle = lipgloss.NewStyle().Bold(true).Foreground(p.sectionTitle)
}

func agentStyle(agent string) lipgloss.Style {
	if s, ok := agentColors[strings.ToLower(strings.TrimSpace(agent))]; ok {
		return s
	}
	return defaultAgentStyle
}

func configureAppearance(flagASCII bool) {
	// Lipgloss normally discovers this lazily. Resolving it before the first
	// frame makes NO_COLOR deterministic even when an earlier library has
	// already asked the global renderer about the terminal.
	lipgloss.SetColorProfile(termenv.EnvColorProfile())
	activeGlyphs = resolveGlyphs(flagASCII, os.Getenv("PEER_TUI_ASCII"))
	reducedMotion = reducedMotionRequested(os.Getenv("PEER_TUI_REDUCED_MOTION"))
	applyPalette(resolveTheme(os.Getenv("PEER_TUI_THEME")))
}

func init() {
	applyPalette(defaultPalette)
}
