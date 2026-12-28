package selfcheck

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func post(t *testing.T, url string, body any) (int, string) {
	t.Helper()
	raw, _ := json.Marshal(body)
	r, err := http.Post(url, "application/json", strings.NewReader(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Body.Close() }()
	text, _ := io.ReadAll(r.Body)
	return r.StatusCode, string(text)
}

func TestTheModelAsksForEachCallInTurn(t *testing.T) {
	type m = map[string]any
	for name, c := range map[string]struct {
		format  Format
		request func(outputs []string) any
		forms   [2]string
	}{
		"responses": {Responses{}, func(outputs []string) any {
			input := []any{m{"type": "additional_tools", "tools": []m{{"type": "namespace", "name": "functions", "tools": []m{{"type": "custom", "name": "edit"}}}}}}
			for _, o := range outputs {
				input = append(input, m{"type": "function_call_output", "output": o})
			}
			return m{"input": input, "tools": []m{{"type": "function", "name": "run"}, {"type": "web_search"}}}
		}, [2]string{`"arguments":"{\"cmd\":\"x\"}"`, `"input":"free text"`}},
		"chat": {Chat{Model: "m"}, func(outputs []string) any {
			messages := []any{m{"role": "user", "content": "go"}}
			for _, o := range outputs {
				messages = append(messages, m{"role": "tool", "content": o})
			}
			return m{"messages": messages, "tools": []m{{"type": "function", "function": m{"name": "run"}}, {"type": "custom", "custom": m{"name": "edit"}}, {"type": "web_search"}}}
		}, [2]string{`"arguments":"{\"cmd\":\"x\"}"`, `"input":"free text"`}},
		"messages": {Anthropic{Model: "m"}, func(outputs []string) any {
			messages := []any{m{"role": "user", "content": "go"}}
			for _, o := range outputs {
				messages = append(messages, m{"role": "user", "content": []m{{"type": "text", "text": "x"}, {"type": "tool_result", "content": o}}})
			}
			return m{"messages": messages, "tools": []m{{"name": "run"}, {"name": "edit"}, {"name": "web_search", "type": "web_search_1"}}}
		}, [2]string{`"partial_json":"{\"cmd\":\"x\"}"`, `"partial_json":"free text"`}},
	} {
		model := NewModel(c.format, Call{Tool: "run", Input: map[string]string{"cmd": "x"}}, Call{Tool: "edit", Input: "free text"})
		server := httptest.NewServer(model)
		url := server.URL + c.format.Path()
		for i, want := range []string{c.forms[0], c.forms[0], c.forms[1], "done"} {
			outputs := [][]string{nil, nil, {"one"}, {"one", "two"}}[i]
			if status, got := post(t, url, c.request(outputs)); status != 200 || !strings.Contains(got, want) {
				t.Errorf("%s: request %d: %d %s", name, i, status, got)
			}
		}
		if got := model.Outputs(); !slices.Equal(got, []string{`"one"`, `"two"`}) {
			t.Errorf("%s: outputs %q", name, got)
		}
		model.Script(Call{Tool: "edit", Input: "again"})
		if _, got := post(t, url, c.request([]string{"one", "two"})); !strings.Contains(got, "again") {
			t.Errorf("%s: the next job did not start its own script: %s", name, got)
		}
		_, _ = post(t, url, c.request([]string{"one", "two", "three"}))
		if got := model.Outputs(); model.Earlier() != 2 || !slices.Equal(got, []string{`"three"`}) {
			t.Errorf("%s: %d earlier, outputs %q", name, model.Earlier(), got)
		}
		if got := model.UnknownTools("run", "edit"); !slices.Equal(got, []string{"web_search"}) {
			t.Errorf("%s: unknown tools %q", name, got)
		}
		if got := model.Tools(); len(got) != 3 || !slices.Contains(got, "edit") {
			t.Errorf("%s: tools %q", name, got)
		}
		if status, _ := post(t, url, "not an object"); status != http.StatusBadRequest {
			t.Errorf("%s: an unreadable request got %d", name, status)
		}
		if status, _ := post(t, server.URL+"/elsewhere", m{}); status != http.StatusNotFound || !model.Visited("/elsewhere") || model.Visited("/other") {
			t.Errorf("%s: another address: %d", name, status)
		}
		server.Close()
	}
}

func TestTheModelLeavesSideRequestsOutOfTheScript(t *testing.T) {
	model := NewModel(Chat{}, Call{Tool: "run", Input: map[string]string{}})
	server := httptest.NewServer(model)
	defer server.Close()
	url := server.URL + Chat{}.Path()
	if _, got := post(t, url, map[string]any{"messages": []any{}}); !strings.Contains(got, "done") {
		t.Errorf("a request without tools got a call: %s", got)
	}
	if _, got := post(t, url, map[string]any{"messages": []any{}, "tools": []any{map[string]string{"type": "x"}}}); !strings.Contains(got, "tool_calls") {
		t.Errorf("the script did not start: %s", got)
	}
}
