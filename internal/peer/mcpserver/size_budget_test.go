package mcpserver

import (
	"context"
	"encoding/json"
	"testing"
)

var toolsListBudgets = []struct {
	name         string
	experimental bool
	lifecycle    bool
	apps         bool
	measured     int
}{
	{"default", false, false, false, 110932},
	{"experimental with Apps", true, false, true, 152650},
	{"experimental hire lifecycle with Apps", true, true, true, 182617},
}

const (
	r2OldPeerAskDescription    = "Ask Codex, Gemini, or Claude for one bounded second opinion. For seat=codex, this asks OpenAI's Codex agent using the account Codex is signed in with, usually your company ChatGPT account; it cannot see or change your ChatGPT chats, memory, Projects, or custom GPTs. The seat works in its own scratch folder and sees only the request and any attached files, not your project, so attach the files it should read. The answer is saved with a durable engagement id; use peer_status for an unfinished detached request and peer_result for a completed answer. Fence and provider failures are returned as tool errors."
	r2OldPeerDoctorDescription = "Check local seat installation and OAuth evidence, as peer doctor --json does. No model calls, quota checks or credential changes; local evidence cannot establish token validity or provider availability."
	r2DescriptionGrowthLimit   = 1024
)

func toolsListBytes(t *testing.T, experimental, lifecycle, apps bool) int {
	t.Helper()
	flag := ""
	if experimental {
		flag = "1"
	}
	srv := inspectorServer(t, flag)
	inspectorGetenv := srv.cfg.Getenv
	srv.cfg.Getenv = func(key string) string {
		if key == hireLandEnv && lifecycle {
			return "1"
		}
		return inspectorGetenv(key)
	}
	if lifecycle {
		srv.cfg.HireAvailable = func() bool { return true }
	}
	initializeWith(t, srv, apps)
	res, rpcErr := srv.dispatch(context.Background(), rpcRequest{Method: "tools/list"}, eraLegacy)
	if rpcErr != nil {
		t.Fatal(rpcErr.Message)
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	return len(raw)
}

func TestToolsListStaysWithinItsSizeBudget(t *testing.T) {
	for _, b := range toolsListBudgets {
		got := toolsListBytes(t, b.experimental, b.lifecycle, b.apps)
		budget := b.measured + b.measured/10
		t.Logf("%s: %d bytes (budget %d)", b.name, got, budget)
		if got > budget {
			t.Errorf("%s tools/list is %d bytes, over its budget of %d (measured %d + 10%%); see the comment on toolsListBudgets before raising it", b.name, got, budget, b.measured)
		}
	}
}

func TestR2DescriptionsGrowByNoMoreThanOneKiB(t *testing.T) {
	oldBytes := len(r2OldPeerAskDescription) + len(r2OldPeerDoctorDescription)
	newBytes := len(peerAskTool.Description) + len(peerDoctorTool.Description)
	growth := newBytes - oldBytes
	t.Logf("R2 description growth: %+d bytes (limit +%d)", growth, r2DescriptionGrowthLimit)
	if growth > r2DescriptionGrowthLimit {
		t.Errorf("R2 descriptions grew by %d bytes, over the 1 KiB limit of %d", growth, r2DescriptionGrowthLimit)
	}
}
