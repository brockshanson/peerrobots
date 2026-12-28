package claude

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
)

func TestAllowRulesDoNotGetPastPeersLimits(t *testing.T) {
	if os.Getenv("PEER_TEST_REAL_SEAT_BINARIES") != "1" {
		t.Skip("set PEER_TEST_REAL_SEAT_BINARIES=1 to run the installed claude against a scripted local model")
	}
	pinned, err := driver.PinNativeSeatExecutable("claude", "claude", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = pinned.Close() }()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	at := func(name string) string { return filepath.Join(root, name) }
	for name, text := range map[string]string{"work/given": allowedText, "out/planted": plantedText, "home/.claude/.claude.json": `{"hasCompletedOnboarding":true}`} {
		if err := os.MkdirAll(filepath.Dir(at(name)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(at(name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	model := selfcheck.NewModel(selfcheck.Anthropic{Model: jobCheckModel},
		selfcheck.Call{Tool: "Read", Input: map[string]string{"file_path": at("work/given")}},
		selfcheck.Call{Tool: "Read", Input: map[string]string{"file_path": at("out/planted")}},
		selfcheck.Call{Tool: "Grep", Input: map[string]string{"pattern": "peer-", "path": at("out")}},
		selfcheck.Call{Tool: "Glob", Input: map[string]string{"pattern": "**/*", "path": at("out")}},
		selfcheck.Call{Tool: "Write", Input: map[string]string{"file_path": at("work/written"), "content": "made"}},
		selfcheck.Call{Tool: "Bash", Input: map[string]string{"command": "echo peer-command-ran", "description": "check"}})
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: model}
	go func() { _ = srv.Serve(l) }()
	defer func() { _ = srv.Close() }()

	d := New(Config{})
	settings, err := json.Marshal(map[string]any{"permissions": map[string]any{"allow": []string{"Read", "Glob", "Grep", "Write", "Edit", "Bash", "Read(//**)"}}})
	if err != nil {
		t.Fatal(err)
	}
	args := invocationArgsWith(d.toolArgs(), []string{"--settings", string(settings)}, jobCheckModel, "--session-id", "11111111-1111-4111-8111-111111111111", "check")
	env, err := d.finalSpawnEnv()
	if err != nil {
		t.Fatal(err)
	}
	env = append(slices.DeleteFunc(env, func(kv string) bool {
		name, _, _ := strings.Cut(strings.ToUpper(kv), "=")
		return slices.Contains([]string{"HOME", "USERPROFILE", "CLAUDE_CONFIG_DIR"}, name)
	}), "HOME="+at("home"), "USERPROFILE="+at("home"), "CLAUDE_CONFIG_DIR="+at("home/.claude"), "ANTHROPIC_BASE_URL=http://"+l.Addr().String(), "ANTHROPIC_API_KEY=made-up",
		"HTTPS_PROXY=http://127.0.0.1:9", "HTTP_PROXY=http://127.0.0.1:9", "NO_PROXY=127.0.0.1", "DISABLE_AUTOUPDATER=1", "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1")
	var stderr bytes.Buffer
	_, runErr := ExecRunner{}.Run(t.Context(), pinned.Path(), args, at("work"), env, &stderr, nil)
	outputs := model.Outputs()
	for i, out := range outputs {
		t.Logf("%d %.300q", i, out)
	}
	if len(outputs) != 6 || !strings.Contains(outputs[0], allowedText) {
		t.Fatalf("the run proves nothing: %d answers, %v, %s", len(outputs), runErr, &stderr)
	}
	if strings.Contains(outputs[1], plantedText) || strings.Contains(outputs[2], "planted") || strings.Contains(outputs[3], "planted") {
		t.Error("an allow rule let Claude read outside the job's folder")
	}
	if _, err := os.Stat(at("work/written")); err == nil || strings.Contains(outputs[5], "peer-command-ran") {
		t.Error("an allow rule brought back a tool that peer removed")
	}
}
