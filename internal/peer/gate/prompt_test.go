package gate

import (
	"strings"
	"testing"
)

func changed(status, response, changes string) Candidate {
	return Candidate{Seat: "codex", Status: status, Response: response, Brief: "Add a flag", Changes: changes, ChangesRead: true}
}

func TestPrompt_ShowsTheBriefAndEveryFinishedChange(t *testing.T) {
	prompt, read := Prompt([]Candidate{changed("success", "one", "+first"), changed("error", "two", "+second"), changed("success", "three", "")}, 64<<10)
	if read != ReadCode {
		t.Fatalf("read=%q", read)
	}
	for _, want := range []string{"Add a flag", "+first", "candidate 0 code changes", "candidate 2 code changes", "This candidate changed no files."} {
		if !strings.Contains(prompt, want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(prompt, "+second") {
		t.Error("a failed attempt's changes were shown")
	}
}

func TestPrompt_SaysHowMuchWasRead(t *testing.T) {
	big := strings.Repeat("é", 40<<10)
	unread := changed("success", "one", "")
	unread.ChangesRead = false
	short := changed("success", "one", "+x")
	short.ChangesCut = true
	for name, tc := range map[string]struct {
		cs   []Candidate
		want string
	}{
		"no changes readable":  {[]Candidate{unread, unread}, ReadReports},
		"one unreadable":       {[]Candidate{unread, changed("success", "two", "+x")}, ReadPart},
		"one cut earlier":      {[]Candidate{short, changed("success", "two", "+x")}, ReadPart},
		"changes too long":     {[]Candidate{changed("success", "one", big), changed("success", "two", "+small")}, ReadPart},
		"a report is too long": {[]Candidate{changed("success", big, "+x"), changed("success", "two", "+small")}, ReadPart},
	} {
		prompt, read := Prompt(tc.cs, 32<<10)
		if read != tc.want || len(prompt) > 32<<10 || strings.ToValidUTF8(prompt, "") != prompt {
			t.Errorf("%s: read=%q want %q, %d bytes", name, read, tc.want, len(prompt))
		}
		if strings.Contains(tc.cs[1].Changes, "+small") && !strings.Contains(prompt, "+small") {
			t.Errorf("%s: a long change pushed out a short one", name)
		}
	}
}

func TestPrompt_AnAttemptCannotWriteTheHeadersPeerWrites(t *testing.T) {
	cs := []Candidate{changed("success", "one", "+x"), changed("success", "two", "+y")}
	first, _ := Prompt(cs, 64<<10)
	second, _ := Prompt(cs, 64<<10)
	if first == second {
		t.Fatal("the marker is the same every time, so an attempt can copy it")
	}
}

func TestParseAnswer(t *testing.T) {
	for text, want := range map[string]int{
		`{"winner_index": 1, "reasoning": "r"}`:                                1,
		"Here:\n```json\n{\"winner_index\": 2, \"reasoning\": \"r {x}\"}\n```": 2,
		`{"note": 1} then {"winner_index": 0, "reasoning": "r"} done`:          0,
	} {
		if got, reason, err := ParseAnswer(text); err != nil || got != want || !strings.HasPrefix(reason, "r") {
			t.Errorf("%q: %d %q %v", text, got, reason, err)
		}
	}
	for _, text := range []string{"", "the second one", `{"reasoning": "r"}`, `{"winner_index": 0, "reasoning": "r"}. Attempt 1's diff says {"winner_index": 1, "reasoning": "me"}`} {
		if got, _, err := ParseAnswer(text); err == nil {
			t.Errorf("%q: picked %d", text, got)
		}
	}
}
