package main

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestInitialModelLandsOnCockpit(t *testing.T) {
	m := initialModel("")
	next, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	out := next.(model).View()
	if !strings.Contains(out, "Needs you (0)") {
		t.Fatalf("initial frame did not render the engagement cockpit:\n%s", out)
	}
	if strings.Contains(out, "[I] Infra") || strings.Contains(out, "[R] Peer") {
		t.Fatalf("initial frame restored a legacy top-level tab:\n%s", out)
	}
}
