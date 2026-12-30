package codex

import (
	"bytes"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

const offerToolTERM = "peer-codex-offer-"

var baseURL = regexp.MustCompile(`base_url="(http://127\.0\.0\.1:\d+/v1)"`)

// offerTool stands in for Codex: it asks the check's server for one answer and offers it these tools.
func offerTool(tools string) int {
	at := baseURL.FindStringSubmatch(strings.Join(os.Args, "\n"))
	if at == nil {
		return 3
	}
	var body bytes.Buffer
	body.WriteString(`{"input":[],"tools":[{"type":"function","name":"exec"}`)
	for _, name := range strings.Split(tools, ",") {
		body.WriteString(`,{"type":"function","name":"` + name + `"}`)
	}
	body.WriteString(`]}`)
	client := http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{}}
	resp, err := client.Post(at[1]+"/responses", "application/json", &body)
	if err != nil {
		return 4
	}
	_ = resp.Body.Close()
	return 0
}

// Recorded 2026-12-28 on Linux from the first request that each version sent to a local server, and 2026-12-29 for gpt-6.1-terra, the first model with the last two common tools.
func TestPeerKnowsTheToolsThatRecentCodexVersionsOffer(t *testing.T) {
	common := []string{"exec", "wait", "followup_task", "interrupt_agent", "list_agents", "send_message", "spawn_agent", "wait_agent", "request_user_input_async", "sleep"}
	for version, added := range map[string]string{"0.175.0": "request_user_input", "0.177.3": "list_agent_models", "0.180.0": "list_agent_models"} {
		for _, tool := range append(slices.Clone(common), added) {
			if !slices.Contains(knownTools, tool) {
				t.Errorf("Codex %s offers %q, so its check would refuse every job", version, tool)
			}
		}
	}
}
