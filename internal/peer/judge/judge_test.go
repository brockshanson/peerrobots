package judge

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

const block = "Short review.\n```json\n" +
	`{"verdict":"revise","confidence":"medium","checks":[{"claim":"nil deref","file":"a.go","line":12,"result":"disputed","reason":"x is set on line 9"},{"claim":"it is slow","file":null,"line":null,"result":"unverifiable","reason":"no benchmark"}],"missed":[{"severity":"high","claim":"the lock is never released"}]}` +
	"\n```\n"

func fenced(body string) string { return "```json\n" + body + "\n```" }

func TestParseRefusesRatherThanGuessing(t *testing.T) {
	good := `{"verdict":"accept","confidence":"high","checks":[{"claim":"a","file":null,"line":null,"result":"confirmed","reason":"r"}],"missed":[]}`
	if v, err := Parse(fenced(good)); err != nil || v.Verdict != Accept {
		t.Fatalf("good block: %v %v", v, err)
	}
	check := func(c string) string {
		return `{"verdict":"revise","confidence":"low","checks":[` + c + `],"missed":[]}`
	}
	for name, answer := range map[string]string{
		"prose only":        "I accept this answer.",
		"two blocks":        fenced(good) + "\n" + fenced(good),
		"unknown key":       fenced(`{"verdict":"accept","confidence":"high","checks":[{"claim":"a","file":null,"line":null,"result":"confirmed","reason":"r"}],"missed":[],"score":9}`),
		"unknown verdict":   fenced(`{"verdict":"approve","confidence":"high","checks":[],"missed":[]}`),
		"no confidence":     fenced(`{"verdict":"accept","checks":[{"claim":"a","file":null,"line":null,"result":"confirmed","reason":"r"}],"missed":[]}`),
		"no checks":         fenced(`{"verdict":"accept","confidence":"high","missed":[]}`),
		"no missed":         fenced(`{"verdict":"accept","confidence":"high","checks":[{"claim":"a","file":null,"line":null,"result":"confirmed","reason":"r"}]}`),
		"accept unchecked":  fenced(`{"verdict":"accept","confidence":"high","checks":[],"missed":[]}`),
		"withdrawn below":   fenced(good) + "\nOn reflection I reject this answer.",
		"reject above":      `{"verdict": "reject"}` + "\n" + fenced(good),
		"reject elsewhere":  "```\n" + `{"Verdict":"reject"}` + "\n```\n" + fenced(good),
		"verdict twice":     fenced(strings.Replace(good, "{", `{"verdict":"reject",`, 1)),
		"escaped twice":     fenced(strings.Replace(good, "{", `{"\u0076erdict":"reject",`, 1)),
		"result twice":      fenced(strings.Replace(good, `"result"`, `"result":"disputed","Result"`, 1)),
		"trailing brace":    fenced(good + "}"),
		"trailing":          fenced(good + "{}"),
		"check result":      fenced(check(`{"claim":"a","file":null,"line":null,"result":"maybe","reason":"r"}`)),
		"check reason":      fenced(check(`{"claim":"a","file":null,"line":null,"result":"confirmed","reason":" "}`)),
		"check claim":       fenced(check(`{"claim":"","file":null,"line":null,"result":"confirmed","reason":"r"}`)),
		"line without file": fenced(check(`{"claim":"a","file":null,"line":3,"result":"confirmed","reason":"r"}`)),
		"line zero":         fenced(check(`{"claim":"a","file":"a.go","line":0,"result":"confirmed","reason":"r"}`)),
		"missed severity":   fenced(`{"verdict":"revise","confidence":"low","checks":[],"missed":[{"severity":"bad","claim":"a"}]}`),
	} {
		if v, err := Parse(answer); err == nil {
			t.Errorf("%s: parsed as %+v", name, v)
		} else if name == "two blocks" && !strings.Contains(err.Error(), "2 fenced json blocks") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestBuildNeverReadsAFailureAsAnAccept(t *testing.T) {
	prose := `The verdict is "accept".`
	for want, d := range map[string]Document{
		StatusUnparseable: Build(Judged{}, Judge{}, &prose, ""),
		StatusNoAnswer:    Build(Judged{}, Judge{}, nil, "timeout: too slow"),
	} {
		if d.Status != want || d.Verdict != nil || d.Confidence != nil || d.Checks != nil || d.Missed != nil || d.Error == "" {
			t.Errorf("%s: %+v", want, d)
		}
		if _, err := d.Critique(); err == nil {
			t.Errorf("%s has a critique", want)
		}
	}
}

func TestExamplesAreWhatBuildEmits(t *testing.T) {
	raw, err := os.ReadFile("../../../schemas/examples-judge.v1.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	model, other, no := "gpt-5.6-terra", "claude-opus-5-5", false
	judged := Judged{EngagementID: "eng_01hzy8v2q3r4s5t6v7w8x9y0za", Turn: 1, Seat: "codex", Model: &model, AnswerSHA256: strings.Repeat("0", 64)}
	by := Judge{EngagementID: "eng_01hzy8v2q3r4s5t6v7w8x9y0zb", Turn: 1, Seat: "claude", Model: &other, SameFamily: &no}
	accept, revise, prose := fenced(`{"verdict":"accept","confidence":"high","checks":[{"claim":"a","file":null,"line":null,"result":"confirmed","reason":"r"}],"missed":[]}`), block, "Looks good to me."
	none := by
	none.Turn, none.Model, none.SameFamily = 0, nil, nil
	want := []Document{
		Build(judged, by, &revise, ""), Build(judged, by, &accept, ""),
		Build(judged, by, &prose, ""), Build(judged, none, nil, ""),
	}
	want[1].AttachmentsMissing = []string{"01-a.go"}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != len(want) {
		t.Fatalf("%d example lines, want %d", len(lines), len(want))
	}
	for i, d := range want {
		b, _ := json.Marshal(d)
		if string(b) != lines[i] {
			t.Errorf("line %d:\n got %s\nwant %s", i+1, lines[i], b)
		}
	}
}

func TestCritiqueAsksTheSeatToCheckNotToComply(t *testing.T) {
	answer := strings.Replace(block, "x is set on line 9", `x is set\non line 9`, 1)
	d := Build(Judged{}, Judge{}, &answer, "")
	got, err := d.Critique()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Verdict: revise (medium confidence)", "It can be wrong.", "Disputed:\n- nil deref (a.go:12)\n  x is set on line 9\n", "Could not be checked:\n- it is slow\n", "Missing:\n- [high] the lock is never released\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("critique lacks %q:\n%s", want, got)
		}
	}
}

func TestFamilies(t *testing.T) {
	gpt, sonnet, odd := "gpt-5.6-terra", "claude-sonnet-5", "house-model"
	for _, tc := range []struct {
		seat      string
		observed  *string
		requested string
		want      string
	}{
		{"codex", &gpt, "", "openai"}, {"codex", nil, "o4-mini", "openai"}, {"codex", nil, "gpt-5.3-codex", "openai"},
		{"copilot", &sonnet, "auto", "claude"}, {"copilot", nil, "auto", ""}, {"gemini", nil, "", "gemini"},
		{"claude", &odd, "", "claude"},
	} {
		if got := FamilyOf(tc.seat, tc.observed, tc.requested); got != tc.want {
			t.Errorf("%+v = %q", tc, got)
		}
	}
	if SameFamily("", "claude") != nil || !*SameFamily("openai", "openai") || *SameFamily("openai", "claude") {
		t.Error("SameFamily")
	}
}
