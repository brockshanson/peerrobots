package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/engage"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/role"
)

func TestParseHireAgents(t *testing.T) {
	who := func(agents []engage.HireAgent) string {
		var out []string
		for _, a := range agents {
			out = append(out, a.Seat+"/"+a.ModelRequested+"/"+a.EffortRequested)
		}
		return strings.Join(out, " ")
	}
	for _, c := range []struct {
		raw           string
		voices        int
		model, effort string
		want, refuse  string
	}{
		{raw: "codex", voices: 3, model: "m", effort: "high", want: "codex/m/high"},
		{raw: "claude", voices: 1, effort: "high", want: "claude//high"},
		{raw: "codex@m", voices: 2, want: "codex/m/"},
		{raw: "codex@m1,codex@m2,agy", voices: 1, effort: "low", want: "codex/m1/low codex/m2/low gemini//"},
		{raw: "codex,codex,claude", voices: 1, want: "codex// codex// claude//"},
		{raw: "codex,claude", voices: 2, refuse: "leave out --voices"},
		{raw: "codex,claude", voices: 1, model: "m", refuse: "codex@<model>,gemini"},
		{raw: "codex@m", voices: 1, model: "n", refuse: "already names a model"},
		{raw: "claude,gemini", voices: 1, effort: "high", refuse: "no codex"},
		{raw: "codex,codex,codex,codex,codex", voices: 1, refuse: "at most 4"},
		{raw: "codex,", voices: 1, refuse: "give one agent"},
		{raw: "codex, claude", voices: 1, refuse: "give one agent"},
		{raw: "codex@,claude", voices: 1, refuse: "nonempty model"},
	} {
		got, err := parseHireAgents(c.raw, c.voices, c.model, c.effort)
		if c.refuse != "" {
			if err == nil || !strings.Contains(err.Error(), c.refuse) {
				t.Errorf("%q: error %v, want %q", c.raw, err, c.refuse)
			}
		} else if err != nil || who(got) != c.want {
			t.Errorf("%q = %q, %v; want %q", c.raw, who(got), err, c.want)
		}
	}
}

func TestTheRoleChoosesEachAgentsModel(t *testing.T) {
	r, err := role.Parse([]byte(modelRole))
	if err != nil {
		t.Fatal(err)
	}
	who := []engage.HireAgent{{Seat: "codex"}, {Seat: "codex", ModelRequested: "mine"}, {Seat: "gemini"}}
	got, err := resolveHireAgents(who, r, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].ModelRequested != "from-role" || got[0].EffortRequested != "low" || got[1].ModelRequested != "mine" || got[2].ModelRequested == "from-role" {
		t.Errorf("the agents got %+v", got)
	}
}

func TestAnAgentThatCannotBeHiredIsARefusal(t *testing.T) {
	out, errout := withFakeStdio(t, t.TempDir(), "")
	err := fmt.Errorf("engage: hire: %w", &engage.HireAgentUnavailableError{Seat: "claude", Err: errors.New("claude has no sandbox")})
	if code := reportHireError(out, errout, err); code != exitRefused {
		t.Errorf("exit %d", code)
	}
	if text := readFile(t, errout.Name()); !strings.Contains(text, "nothing was started") || !strings.Contains(text, "claude has no sandbox") {
		t.Errorf("message %q", text)
	}
}

func TestOneHireGivesTheSameTaskToDifferentAgents(t *testing.T) {
	h := newHireDetachHarness(t)
	h.invokeTimeoutMS = 60000
	id, _ := h.runDetached(t, 2, "hire", "--detach", "codex@model-a,claude", "e2e hire brief")
	parent, err := registry.Load(h.registryRoot, id)
	if err != nil {
		t.Fatal(err)
	}
	if parent.Seat != "codex,claude" || parent.Voices != 2 || len(parent.VoiceEngagementIDs) != 2 {
		t.Fatalf("the hire's record is %+v", parent)
	}
	for i, want := range []string{"codex", "claude"} {
		voice := h.waitForState(t, parent.VoiceEngagementIDs[i], registry.StateInvoking)
		if voice.Seat != want || (voice.ModelRequested == "model-a") != (want == "codex") {
			t.Errorf("attempt %d is %s with model %q", i, voice.Seat, voice.ModelRequested)
		}
	}
	codex, claude := parent.VoiceEngagementIDs[0], parent.VoiceEngagementIDs[1]
	h.fail(t, codex)
	h.waitForAnyState(t, codex, registry.StateError, registry.StateRetired)
	h.release(t, claude)
	h.waitForState(t, claude, registry.StateIdle)
	done := h.waitForState(t, id, registry.StateIdle)
	if done.WinnerEngagementID == nil || *done.WinnerEngagementID != claude {
		t.Fatalf("winner %v, want %s", done.WinnerEngagementID, claude)
	}
	preview := h.land(t, id, "--preview", "--json")
	var plan struct {
		PreviewID string `json:"preview_id"`
	}
	if err := json.Unmarshal(preview, &plan); err != nil || plan.PreviewID == "" {
		t.Fatalf("preview %s, %v", preview, err)
	}
	h.land(t, id, "--apply", plan.PreviewID)
	if landed, err := os.ReadFile(filepath.Join(h.repoRoot, "claude.txt")); err != nil || string(landed) != "by claude\n" {
		t.Errorf("the base branch has %q, %v", landed, err)
	}
}

func (h *hireDetachHarness) land(t *testing.T, args ...string) []byte {
	t.Helper()
	cmd := h.command(append([]string{"hire", "land"}, args...)...)
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("hire land %v: %v\n%s%s", args, err, out, errBuf.String())
	}
	return out
}

func TestRedispatchRunsTheSameAgentsAgain(t *testing.T) {
	h := newHireDetachHarness(t)
	h.invokeTimeoutMS = 60000
	id, _ := h.runDetached(t, 3, "hire", "--detach", "codex@model-a,claude,codex@model-b", "e2e hire brief")
	parent, err := registry.Load(h.registryRoot, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, voice := range parent.VoiceEngagementIDs {
		h.waitForState(t, voice, registry.StateInvoking)
		h.fail(t, voice)
	}
	h.waitForState(t, id, registry.StateError)
	again, _ := h.runDetached(t, 3, "hire", "redispatch", id)
	next, err := registry.Load(h.registryRoot, again)
	if err != nil {
		t.Fatal(err)
	}
	var who []string
	for _, voice := range next.VoiceEngagementIDs {
		row := h.waitForState(t, voice, registry.StateInvoking)
		who = append(who, row.Seat+"@"+row.ModelRequested)
		if err := os.WriteFile(filepath.Join(h.releaseDir, voice+".fail"), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	h.waitForState(t, again, registry.StateError)
	if got := strings.Join(who, " "); got != "codex@model-a claude@ codex@model-b" || next.Seat != "codex,claude" {
		t.Errorf("redispatch ran %q as %q", got, next.Seat)
	}
}
