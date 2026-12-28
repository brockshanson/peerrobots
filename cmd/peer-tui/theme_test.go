package main

import (
	"testing"
	"unicode"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
	"github.com/peerrobots/peerrobots/internal/peer/seats"
)

func themedAgents() []string {
	agents := append([]string(nil), seats.Default().Names()...)
	return append(agents, "orchestrator")
}

func withGlyphs(t *testing.T, g glyphSet, fn func()) {
	t.Helper()
	prev := activeGlyphs
	activeGlyphs = g
	defer func() { activeGlyphs = prev }()
	fn()
}

func withPalette(t *testing.T, p palette, fn func()) {
	t.Helper()
	prev := activePalette
	applyPalette(p)
	defer applyPalette(prev)
	fn()
}

func TestAsciiRequested(t *testing.T) {
	cases := []struct {
		flag bool
		env  string
		want bool
	}{
		{false, "", false},
		{false, "0", false},
		{false, "false", false},
		{false, "no", false},
		{false, "off", false},
		{false, " OFF ", false},
		{false, "1", true},
		{false, "true", true},
		{false, "yes", true},
		{true, "", true},
		{true, "0", true},
	}
	for _, c := range cases {
		if got := asciiRequested(c.flag, c.env); got != c.want {
			t.Errorf("asciiRequested(%v, %q) = %v, want %v", c.flag, c.env, got, c.want)
		}
	}
}

func TestResolveGlyphs(t *testing.T) {
	if got := resolveGlyphs(false, ""); got.name != unicodeGlyphs.name {
		t.Errorf("default glyph set = %q, want %q", got.name, unicodeGlyphs.name)
	}
	if got := resolveGlyphs(true, ""); got.name != asciiGlyphs.name {
		t.Errorf("--ascii glyph set = %q, want %q", got.name, asciiGlyphs.name)
	}
	if got := resolveGlyphs(false, "1"); got.name != asciiGlyphs.name {
		t.Errorf("PEER_TUI_ASCII=1 glyph set = %q, want %q", got.name, asciiGlyphs.name)
	}
}

func TestAsciiGlyphsAreAscii(t *testing.T) {
	check := func(label, s string) {
		t.Helper()
		for _, r := range s {
			if r > unicode.MaxASCII || !unicode.IsPrint(r) {
				t.Errorf("ascii glyph %s = %q contains non-ASCII rune %q", label, s, r)
			}
		}
	}
	for k, v := range asciiGlyphs.agents {
		check("agents["+k+"]", v)
	}
	for k, v := range asciiGlyphs.ui {
		check("ui["+k+"]", v)
	}
	check("agentDefault", asciiGlyphs.agentDefault)

	for _, part := range []string{asciiBorder.Top, asciiBorder.Left, asciiBorder.TopLeft, asciiBorder.Middle} {
		check("border", part)
	}
	if paneBorder().TopLeft != lipglossRoundedTopLeft {
		t.Errorf("paneBorder() in unicode mode = %q, want rounded", paneBorder().TopLeft)
	}
	withGlyphs(t, asciiGlyphs, func() {
		if paneBorder().TopLeft != "+" {
			t.Error("ascii mode must use the ASCII border")
		}
	})
}

const lipglossRoundedTopLeft = "╭"

func TestAgentMarkersAreDistinctShapes(t *testing.T) {
	for _, g := range []glyphSet{unicodeGlyphs, asciiGlyphs} {
		withGlyphs(t, g, func() {
			seen := map[string]string{}
			for _, agent := range themedAgents() {
				marker := agentMarker(agent)
				if marker == "" {
					t.Fatalf("%s: no marker for %s", g.name, agent)
				}
				if other, dup := seen[marker]; dup {
					t.Errorf("%s: %s and %s share marker %q", g.name, agent, other, marker)
				}
				seen[marker] = agent
			}
			if marker := agentMarker("someone-else"); marker != g.agentDefault {
				t.Errorf("%s: unknown agent marker = %q, want %q", g.name, marker, g.agentDefault)
			}
			if agentMarker("CLAUDE") != agentMarker("claude") {
				t.Errorf("%s: agent lookup should be case-insensitive", g.name)
			}
		})
	}
}

func TestGlyphSetsHaveMatchingKeys(t *testing.T) {
	compare := func(label string, a, b map[string]string) {
		t.Helper()
		for k := range a {
			if _, ok := b[k]; !ok {
				t.Errorf("ascii glyph set is missing %s key %q", label, k)
			}
		}
		for k := range b {
			if _, ok := a[k]; !ok {
				t.Errorf("unicode glyph set is missing %s key %q", label, k)
			}
		}
	}
	compare("agents", unicodeGlyphs.agents, asciiGlyphs.agents)
	compare("ui", unicodeGlyphs.ui, asciiGlyphs.ui)
}

func TestActiveIndicator(t *testing.T) {
	if activeIndicator(false) != " " {
		t.Errorf("inactive indicator = %q, want a space", activeIndicator(false))
	}
	if activeIndicator(true) == " " || activeIndicator(true) == "" {
		t.Errorf("active indicator = %q, want a visible marker", activeIndicator(true))
	}
	withGlyphs(t, asciiGlyphs, func() {
		if activeIndicator(true) != ">" {
			t.Errorf("ascii active indicator = %q, want %q", activeIndicator(true), ">")
		}
	})
}

func TestResolveTheme(t *testing.T) {
	cases := map[string]string{
		"":               defaultPalette.name,
		"default":        defaultPalette.name,
		"nonsense":       defaultPalette.name,
		"high-contrast":  highContrastPalette.name,
		"High-Contrast":  highContrastPalette.name,
		" highcontrast ": highContrastPalette.name,
		"hc":             highContrastPalette.name,
	}
	for in, want := range cases {
		if got := resolveTheme(in).name; got != want {
			t.Errorf("resolveTheme(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPalettesAreCompleteAndDistinct(t *testing.T) {
	for name, p := range palettes {
		if p.name == "" {
			t.Errorf("palette %q has no name", name)
		}
		for _, agent := range themedAgents() {
			if _, ok := p.agents[agent]; !ok {
				t.Errorf("palette %s is missing a color for agent %s", p.name, agent)
			}
		}
		seen := map[string]string{}
		for agent, c := range p.agents {
			if other, dup := seen[string(c)]; dup {
				t.Errorf("palette %s: %s and %s share color %q", p.name, agent, other, string(c))
			}
			seen[string(c)] = agent
		}
	}
	if string(highContrastPalette.dim) == string(defaultPalette.dim) {
		t.Error("high-contrast palette should brighten the dim color")
	}
}

func TestApplyPaletteSwapsStyles(t *testing.T) {
	applyPalette(defaultPalette)
	before := agentColors["claude"].GetForeground()
	withPalette(t, highContrastPalette, func() {
		after := agentColors["claude"].GetForeground()
		if before == after {
			t.Error("applyPalette did not change the claude agent color")
		}
		if activePalette.name != highContrastPalette.name {
			t.Errorf("activePalette = %q, want %q", activePalette.name, highContrastPalette.name)
		}
		if !sectionTitleStyle.GetBold() {
			t.Error("cockpit section titles must stay bold in every palette — weight is their non-color cue")
		}
	})
	if agentColors["claude"].GetForeground() != before {
		t.Error("palette was not restored")
	}
}

func TestAgentStyleFallsBackToNeutral(t *testing.T) {
	applyPalette(defaultPalette)
	if agentStyle("claude").GetForeground() != agentColors["claude"].GetForeground() {
		t.Error("agentStyle should return the palette color for a known agent")
	}
	if agentStyle("GEMINI").GetForeground() != agentColors["gemini"].GetForeground() {
		t.Error("agentStyle should match case-insensitively")
	}
	if agentStyle("nobody").GetForeground() != defaultAgentStyle.GetForeground() {
		t.Error("agentStyle should fall back to the neutral style for unknown agents")
	}
}

func TestConfigureAppearanceFromEnv(t *testing.T) {
	prevGlyphs, prevPalette, prevMotion, prevProfile := activeGlyphs, activePalette, reducedMotion, lipgloss.ColorProfile()
	defer func() {
		activeGlyphs = prevGlyphs
		reducedMotion = prevMotion
		lipgloss.SetColorProfile(prevProfile)
		applyPalette(prevPalette)
	}()

	t.Setenv("PEER_TUI_ASCII", "1")
	t.Setenv("PEER_TUI_THEME", "high-contrast")
	configureAppearance(false)
	if activeGlyphs.name != asciiGlyphs.name {
		t.Errorf("PEER_TUI_ASCII=1 gave glyph set %q", activeGlyphs.name)
	}
	if activePalette.name != highContrastPalette.name {
		t.Errorf("PEER_TUI_THEME=high-contrast gave palette %q", activePalette.name)
	}

	t.Setenv("PEER_TUI_ASCII", "")
	t.Setenv("PEER_TUI_THEME", "")
	t.Setenv("PEER_TUI_REDUCED_MOTION", "1")
	t.Setenv("NO_COLOR", "1")
	// go test has no TTY, so force a color-capable renderer first. Otherwise
	// this check would pass even if configureAppearance stopped honoring
	// NO_COLOR because termenv would already have selected ASCII.
	lipgloss.SetColorProfile(termenv.TrueColor)
	configureAppearance(false)
	if activeGlyphs.name != unicodeGlyphs.name || activePalette.name != defaultPalette.name {
		t.Errorf("unset environment should give defaults, got %q / %q", activeGlyphs.name, activePalette.name)
	}
	if !reducedMotion {
		t.Error("PEER_TUI_REDUCED_MOTION=1 did not disable repeated motion")
	}
	if lipgloss.ColorProfile() != termenv.Ascii {
		t.Errorf("NO_COLOR=1 selected color profile %v, want ASCII/no-color", lipgloss.ColorProfile())
	}
	configureAppearance(true)
	if activeGlyphs.name != asciiGlyphs.name {
		t.Error("--ascii flag should force the ascii glyph set")
	}
}

func TestReducedMotionDoesNotRescheduleSpinner(t *testing.T) {
	prev := reducedMotion
	reducedMotion = true
	defer func() { reducedMotion = prev }()

	m := initialModel("")
	if cmd := m.spinnerTick(); cmd != nil {
		t.Fatal("reduced motion scheduled an initial spinner tick")
	}
	_, cmd := m.Update(spinner.TickMsg{})
	if cmd == nil {
		return
	}
	// tea.Batch returns a non-nil wrapper only when a command was appended.
	// Executing it would make this test depend on spinner timing, which is the
	// motion we are proving absent, so the exact nil contract is intentional.
	t.Fatal("reduced motion rescheduled a spinner tick")
}
