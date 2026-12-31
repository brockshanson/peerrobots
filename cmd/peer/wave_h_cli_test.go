package main

import (
	"encoding/json"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/status"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestWaveHFirstRun(t *testing.T) {
	out, errout := withFakeStdio(t, t.TempDir(), "")
	if code := run(nil, out, errout); code != exitOK {
		t.Fatalf("bare peer exit=%d", code)
	}
	screen := readFile(t, out.Name())
	if n := len(strings.Split(strings.TrimSpace(screen), "\n")); n > 8 {
		t.Fatalf("first run has %d lines", n)
	}
	if got := readFile(t, errout.Name()); got != "" {
		t.Fatalf("stderr=%q", got)
	}
	for _, match := range regexp.MustCompile(`(?m)^  peer ([a-z-]+)`).FindAllStringSubmatch(screen, -1) {
		verb := match[1]
		if _, known := helpTopics[verb]; !known {
			t.Errorf("first-run advertises unknown verb %q", verb)
		}
		o, e := withFakeStdio(t, t.TempDir(), "")
		if code := run([]string{"help", verb}, o, e); code != exitOK {
			t.Errorf("listed verb %s exit=%d", verb, code)
		}
	}
	for _, verb := range []string{"doctor", "ask", "result", "status", "help"} {
		if !strings.Contains(screen, "peer "+verb) {
			t.Errorf("first run lacks %s", verb)
		}
		o, e := withFakeStdio(t, t.TempDir(), "")
		if code := run([]string{"help", verb}, o, e); code != exitOK || readFile(t, o.Name()) == "" {
			t.Errorf("advertised verb %s does not resolve: %d", verb, code)
		}
	}
	if !strings.Contains(defaultHelpBody("result"), "To find an id: peer status --all.") {
		t.Error("result help does not route unknown-id recovery to the full listing")
	}
	for name, topic := range helpTopics {
		if strings.Contains(topic.Body, "\t") {
			t.Errorf("%s help holds a tab, which is how a stray line of code gets in", name)
		}
	}
	if len(helpGroups) == 0 || strings.Join(helpGroups[0].Names, ",") != "ask,nudge,judge,result,ack" {
		t.Error("core verbs must lead full index")
	}
}

func TestWaveHDefaultVerbScreens(t *testing.T) {
	for _, verb := range helpVerbNames() {
		t.Run(verb, func(t *testing.T) {
			out, errout := withFakeStdio(t, t.TempDir(), "")
			if code := run([]string{"help", verb}, out, errout); code != exitOK {
				t.Fatalf("help exit=%d", code)
			}
			screen := readFile(t, out.Name())
			if n := len(strings.Split(strings.TrimSpace(screen), "\n")); n > 30 {
				t.Errorf("default %s has %d lines (budget 30)", verb, n)
			}
			trackerShaped := regexp.MustCompile(`(?:PeerRobots|peerrobots)-[a-z0-9]{2,6}\b`)
			if !strings.HasPrefix(screen, "usage: peer "+verb) || strings.Count(screen, exitHelpLine) != 1 || trackerShaped.MatchString(screen) {
				t.Errorf("invalid default screen:\n%s", screen)
			}
			if !strings.Contains(screen, "peer help "+verb+" --long") {
				t.Error("missing rationale affordance")
			}
			for _, flag := range verbFlags[verb] {
				if !strings.Contains(screen, flag) {
					t.Errorf("missing accepted flag %s", flag)
				}
			}
			paragraphs := 0
			for _, block := range strings.Split(strings.TrimSpace(screen), "\n\n") {
				first := strings.Split(block, "\n")[0]
				if strings.HasPrefix(first, "usage:") || strings.HasPrefix(first, "  ") || strings.HasPrefix(first, "More: ") {
					continue
				}
				paragraphs++
				if n := len(strings.Split(block, "\n")); n > 5 {
					t.Errorf("explanatory paragraph has %d lines", n)
				}
			}
			if paragraphs > 1 {
				t.Errorf("%d explanatory paragraphs", paragraphs)
			}
			o, e := withFakeStdio(t, t.TempDir(), "")
			if code := run([]string{verb, "--help"}, o, e); code != exitOK || readFile(t, o.Name()) != screen {
				t.Errorf("--help route differs: exit=%d\n%s", code, readFile(t, o.Name()))
			}
		})
	}
}

func TestWaveHLongHelpPreservesRationale(t *testing.T) {
	for _, verb := range helpVerbNames() {
		t.Run(verb, func(t *testing.T) {
			want, ok := helpBody(verb)
			if !ok {
				t.Fatal("missing full body")
			}
			for _, args := range [][]string{{"help", verb, "--long"}, {"help", "--long", verb}} {
				o, e := withFakeStdio(t, t.TempDir(), "")
				if code := run(args, o, e); code != exitOK || readFile(t, o.Name()) != want {
					t.Errorf("long help lost content: %v code=%d\n%s", args, code, readFile(t, o.Name()))
				}
			}
		})
	}
	out, errout := withFakeStdio(t, t.TempDir(), "")
	if code := run([]string{"help", "--long"}, out, errout); code != exitUsage {
		t.Errorf("topicless long help exit=%d", code)
	}
	out, errout = withFakeStdio(t, t.TempDir(), "")
	run([]string{"help", "result"}, out, errout)
	if !strings.Contains(readFile(t, out.Name()), "--ack                  also mark it as seen") {
		t.Error("result paragraph lost")
	}
}

func TestWaveHUsageErrorsAreBounded(t *testing.T) {
	for _, verb := range helpVerbNames() {
		t.Run(verb, func(t *testing.T) {
			out, errout := withFakeStdio(t, t.TempDir(), "")
			args := []string{verb, "--wave-h-invalid"}
			if verb == "promote" || verb == "nudge" {
				args = []string{verb}
			}
			if verb == "help" {
				args = []string{"help", "statuz"}
			}
			if code := run(args, out, errout); code != exitUsage {
				t.Fatalf("usage exit=%d", code)
			}
			screen := readFile(t, errout.Name())
			if n := len(strings.Split(strings.TrimSpace(screen), "\n")); n > 3 {
				t.Errorf("usage has %d lines:\n%s", n, screen)
			}
			if !strings.Contains(screen, "usage: peer "+verb) || !strings.Contains(screen, "peer help "+verb) {
				t.Errorf("missing synopsis or help pointer:\n%s", screen)
			}
			if strings.Contains(screen, "More: ") {
				t.Error("usage dumped help")
			}
		})
	}
	for _, args := range [][]string{{"ask"}, {"ask", "codex", "hi", "--model"}, {"hire"}, {"hire", "claude-consult", "hi"}, {"status", "one", "two"}, {"completion"}, {"plugin"}, {"ledger"}} {
		o, e := withFakeStdio(t, t.TempDir(), "")
		if code := run(args, o, e); code != exitUsage {
			t.Errorf("%v exit=%d", args, code)
		}
		if screen := readFile(t, e.Name()); len(strings.Split(strings.TrimSpace(screen), "\n")) > 3 {
			t.Errorf("%v oversized usage:\n%s", args, screen)
		}
	}
}

func TestWaveHStatusHumanSuffixJSONFullID(t *testing.T) {
	root := t.TempDir()
	reg := filepath.Join(root, "registry")
	logs := filepath.Join(root, "events")
	if err := os.MkdirAll(reg, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(logs, 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PEER_REGISTRY_ROOT", reg)
	t.Setenv("PEERROBOTS_LOG_DIR", logs)
	id := "eng_0123456789abcdefghjkmnpqrs"
	row := statusTestRow(id, registry.StateIdle)
	row.Name = "ask-codex-mnpqrs"
	if err := registry.Save(reg, row); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"status", "--all"}, {"status", id}} {
		o, e := withFakeStdio(t, t.TempDir(), "")
		if code := run(args, o, e); code != exitOK {
			t.Fatalf("status exit=%d %s", code, readFile(t, e.Name()))
		}
		body := readFile(t, o.Name())
		if !regexp.MustCompile(`(?m)(?:^| )mnpqrs\s`).MatchString(body) {
			t.Errorf("human id was not a suffix:\n%s", body)
		}
	}
	verbose, verr := withFakeStdio(t, t.TempDir(), "")
	if code := run([]string{"status", id, "--verbose"}, verbose, verr); code != exitOK || !strings.Contains(readFile(t, verbose.Name()), "engagement_id:  mnpqrs\n") {
		t.Errorf("verbose id was not a suffix, exit=%d:\n%s", code, readFile(t, verbose.Name()))
	}
	o, e := withFakeStdio(t, t.TempDir(), "")
	if code := run([]string{"status", id, "--json"}, o, e); code != exitOK {
		t.Fatalf("json exit=%d", code)
	}
	var doc struct {
		Rows []struct {
			ID string `json:"engagement_id"`
		} `json:"rows"`
	}
	if err := json.Unmarshal([]byte(readFile(t, o.Name())), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Rows) != 1 || doc.Rows[0].ID != id {
		t.Fatalf("JSON lost full identity: %+v", doc)
	}
}

func TestWaveHStatusCommandsRemainActionable(t *testing.T) {
	clearStateAliases(t)
	root := t.TempDir()
	t.Setenv("PEERROBOTS_DIR", root)
	reg := filepath.Join(root, "registry")
	ids := []string{"eng_0123456789abcdefghjkmnpqrs", "eng_1123456789abcdefghjkmnpqrs"}
	for i, id := range ids {
		row := statusTestRow(id, registry.StateIdle)
		row.Name = []string{"fixture-first", "fixture-second"}[i]
		if err := registry.Create(reg, row); err != nil {
			t.Fatal(err)
		}
	}
	out, errout := withFakeStdio(t, t.TempDir(), "")
	if code := run([]string{"status", "--all"}, out, errout); code != exitOK {
		t.Fatalf("listing exit=%d", code)
	}
	listing := readFile(t, out.Name())
	t.Logf("human collision listing:\n%s", listing)
	shortRows := 0
	for _, line := range strings.Split(listing, "\n") {
		if strings.HasPrefix(line, "eng_") {
			shortRows++
		}
	}
	if shortRows != 2 {
		t.Fatalf("colliding short ids were not written in full: %s", listing)
	}
	commandRE := regexp.MustCompile(`(?m)^(eng_[a-z0-9]{26}) `)
	matches := commandRE.FindAllStringSubmatch(listing, -1)
	if len(matches) != 2 {
		t.Fatalf("need one full id per colliding row, got %d:\n%s", len(matches), listing)
	}
	seen := map[string]bool{}
	for _, match := range matches {
		id := match[1]
		seen[id] = true
		o, e := withFakeStdio(t, t.TempDir(), "")
		argv := []string{"status", id}
		if code := run(argv, o, e); code != exitOK {
			t.Fatalf("copyable command %q exit=%d: %s", match[0], code, readFile(t, e.Name()))
		}
		detail := readFile(t, o.Name())
		t.Logf("copied %s:\n%s", match[0], detail)
		if !regexp.MustCompile(`^codex  ask .*mnpqrs\n`).MatchString(detail) {
			t.Errorf("detail scan ID not short:\n%s", detail)
		}
		if !strings.Contains(detail, "peer result "+id) {
			t.Errorf("detail lost canonical read commands:\n%s", detail)
		}
		v, ve := withFakeStdio(t, t.TempDir(), "")
		if code := run(append(argv, "--verbose"), v, ve); code != exitOK || !strings.Contains(readFile(t, v.Name()), "peer result "+id) {
			t.Errorf("verbose detail lost canonical read commands, exit=%d:\n%s", code, readFile(t, v.Name()))
		}
		j, je := withFakeStdio(t, t.TempDir(), "")
		if code := run(append(argv, "--json"), j, je); code != exitOK {
			t.Fatalf("copied ID JSON exit=%d", code)
		}
		var doc struct {
			Rows []struct {
				ID   string `json:"engagement_id"`
				Name string `json:"name"`
			} `json:"rows"`
		}
		if err := json.Unmarshal([]byte(readFile(t, j.Name())), &doc); err != nil {
			t.Fatal(err)
		}
		if len(doc.Rows) != 1 || doc.Rows[0].ID != id {
			t.Fatalf("copied command selected wrong fixture: %+v", doc)
		}
		if (id == ids[0] && doc.Rows[0].Name != "fixture-first") || (id == ids[1] && doc.Rows[0].Name != "fixture-second") {
			t.Fatalf("collision confused row: %+v", doc)
		}
	}
	table, terr := withFakeStdio(t, t.TempDir(), "")
	if code := run([]string{"status", "--all", "--verbose"}, table, terr); code != exitOK {
		t.Fatalf("verbose listing exit=%d", code)
	}
	for _, id := range ids {
		if !seen[id] {
			t.Errorf("missing collision command for %s", id)
		}
		if text := readFile(t, table.Name()); !strings.Contains(text, "peer status "+id) {
			t.Errorf("verbose listing has no command for %s:\n%s", id, text)
		}
	}
	o, e := withFakeStdio(t, t.TempDir(), "")
	if code := run([]string{"status", "mnpqrs"}, o, e); code != exitRefused || !strings.Contains(readFile(t, e.Name()), ids[0]) || !strings.Contains(readFile(t, e.Name()), ids[1]) {
		t.Errorf("an ambiguous short id must be refused with both candidates, exit=%d", code)
	}
}

func TestWaveHParentReferencesKeepFullIDCommands(t *testing.T) {
	parent := "eng_0123456789abcdefghjkmnpqrs"
	winner := "eng_1123456789abcdefghjkmnpqrs"
	gate := "eng_2123456789abcdefghjkmnpqrs"
	voice := "eng_3123456789abcdefghjkmnpqrs"
	report := &status.Report{Snapshots: []status.Snapshot{{EngagementID: parent, HireParent: &status.HireParent{Voices: 1, WinnerEngagementID: winner, GateClaimedBy: gate, VoiceDetail: []status.HireVoiceDetail{{EngagementID: voice, State: registry.StateIdle, Terminal: true}}}}}}
	body := status.FormatDetail(report)
	t.Logf("human parent references:\n%s", body)
	for label, id := range map[string]string{"winner inspect": winner, "gate inspect": gate, "voice inspect": voice} {
		if !strings.Contains(body, label+": peer status "+id) {
			t.Errorf("%s lost follow-up command:\n%s", label, body)
		}
	}
	if !strings.Contains(body, "winner=mnpqrs, gate_claimed_by=mnpqrs") || !strings.Contains(body, "voice mnpqrs:") {
		t.Error("parent scan references no longer short")
	}
	encoded, err := status.FormatJSON(report)
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{parent, winner, gate, voice} {
		if !strings.Contains(encoded, id) {
			t.Errorf("JSON lost full parent reference %s", id)
		}
	}
}
