package mcpserver

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestResultLinksNameThisPageAndTheNext(t *testing.T) {
	structured := map[string]interface{}{
		"engagement_id": "eng_0123456789abcdefghjkmnpqr", "turn": float64(1),
		"retrieval_uri": "peer://engagements/eng_0123456789abcdefghjkmnpqr/turns/1/result?max_bytes=100&offset=0",
		"next":          map[string]interface{}{"uri": "peer://engagements/eng_0123456789abcdefghjkmnpqr/turns/1/result?expected_sha256=" + strings.Repeat("a", 64) + "&max_bytes=100&offset=100"},
	}
	links := resultLinks(structured)
	if len(links) != 2 || !strings.Contains(links[1].Name, "next page") {
		t.Fatalf("links = %+v", links)
	}
	for _, l := range links {
		if _, _, err := resourceArgv(l.URI); err != nil {
			t.Errorf("link %s is not a readable resource: %v", l.URI, err)
		}
		raw, _ := json.Marshal(l)
		var wire map[string]interface{}
		_ = json.Unmarshal(raw, &wire)
		if wire["type"] != "resource_link" || wire["uri"] != l.URI || wire["name"] == "" || wire["mimeType"] != resourceMIMEType {
			t.Errorf("wire = %s", raw)
		}
		if _, has := wire["text"]; has {
			t.Errorf("a resource_link carries text: %s", raw)
		}
	}
	if got := resultLinks(map[string]interface{}{"engagement_id": "eng_x"}); len(got) != 0 {
		t.Fatalf("a result without locators got links: %+v", got)
	}
}

func TestTextBlockWireIsUnchanged(t *testing.T) {
	raw, _ := json.Marshal(contentBlock{Type: "text", Text: "hi"})
	if string(raw) != `{"type":"text","text":"hi"}` {
		t.Fatalf("text block = %s", raw)
	}
	raw, _ = json.Marshal(contentBlock{Type: "text"})
	if string(raw) != `{"type":"text","text":""}` {
		t.Fatalf("empty text block = %s", raw)
	}
}

func TestPanelLinksEveryAnsweredVoice(t *testing.T) {
	var panel map[string]interface{}
	_ = json.Unmarshal([]byte(panelObject("running", 1)), &panel)
	panel["voices"].([]interface{})[0].(map[string]interface{})["engagement_id"] = "eng_0123456789abcdefghjkmnpqr"
	panel["voices"].([]interface{})[0].(map[string]interface{})["result"].(map[string]interface{})["turn"] = float64(1)
	links := panelLinks(panel)
	if len(links) != 1 || !strings.Contains(links[0].URI, "eng_0123456789abcdefghjkmnpqr/turns/1/result") {
		t.Fatalf("links = %+v", links)
	}
	if _, _, err := resourceArgv(links[0].URI); err != nil {
		t.Fatal(err)
	}
}
