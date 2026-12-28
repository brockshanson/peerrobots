package codex

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Opt-in twice: PEER_TEST_CODEX_REQUEST_CAPTURE=1 (authenticated catalogue
// traffic) and PEER_TEST_CODEX_INPUT_VOLUME=1. PEER_TEST_CODEX_INPUT_VOLUME_OUT
// keeps the raw frames; PEER_TEST_CODEX_INPUT_VOLUME_EXTRA adds a leg with
// extra space-separated argv, for hunting the next lever.
func TestCodexInputVolume_PrefixBreakdown(t *testing.T) {
	if os.Getenv("PEER_TEST_CODEX_INPUT_VOLUME") != "1" {
		t.Skip("set PEER_TEST_CODEX_INPUT_VOLUME=1 (and PEER_TEST_CODEX_REQUEST_CAPTURE=1)")
	}
	if !requestCaptureOptedIn(os.Getenv) {
		t.Skip("PEER_TEST_CODEX_REQUEST_CAPTURE=1 required")
	}
	requireCodexOnPath(t)

	repo := t.TempDir()
	marker := fmt.Sprintf("PEER-sample0088-REPO-AGENTS-MARKER-%d", time.Now().UnixNano())
	if out, err := exec.Command("git", "init", "-q", repo).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	if err := os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("# Repo rules\n\n"+marker+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(repo, ".peerrobots", "scratch", "probe")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	control := captureFirstRequest(t, dir, nil)
	shipped := captureFirstRequest(t, dir, seatContextArgs())
	if len(control) == 0 || len(shipped) == 0 {
		t.Fatalf("no request frame captured (control %d B, shipped %d B): harness failure, not a measurement", len(control), len(shipped))
	}
	t.Logf("control (pre-sample0088 argv): %s", describePrefix(control))
	t.Logf("shipped: %s", describePrefix(shipped))
	if !bytes.Contains(control, []byte(marker)) {
		t.Skip("control request does not carry the repo AGENTS.md marker; the probe cannot discriminate on this codex version")
	}
	if bytes.Contains(shipped, []byte(marker)) {
		t.Fatalf("shipped argv (%s) still injects the repo AGENTS.md into the request", strings.Join(seatContextArgs(), " "))
	}
	if x := os.Getenv("PEER_TEST_CODEX_INPUT_VOLUME_EXTRA"); x != "" {
		extra := append(seatContextArgs(), strings.Fields(x)...)
		t.Logf("shipped + %s: %s", x, describePrefix(captureFirstRequest(t, dir, extra)))
	}
}

func captureFirstRequest(t *testing.T, dir string, extra []string) []byte {
	t.Helper()
	srv := newCaptureServer(t)
	defer srv.close()
	args := []string{
		"exec", "--skip-git-repo-check", "--strict-config", ignoreUserConfigFlag,
		"--sandbox", "read-only", "--model", DefaultModel, "--json",
		"-c", `model_reasoning_effort="low"`,
		"-c", "features.memories=false",
	}
	args = append(args, sandboxConfigArgs()...)
	args = append(args, toolOmissionArgs()...)
	args = append(args, "-c", fmt.Sprintf("openai_base_url=%q", "http://"+srv.addr()+"/backend-api/codex"))
	args = append(args, extra...)
	args = append(args, "--", "say hi")

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "codex", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	_ = cmd.Run() // expected to fail: the capture server never answers.
	frames := srv.frames()
	if out := os.Getenv("PEER_TEST_CODEX_INPUT_VOLUME_OUT"); out != "" {
		_ = os.WriteFile(filepath.Join(out, fmt.Sprintf("frames-%d.jsonl", time.Now().UnixNano())), frames, 0o644)
	}
	best := turnRequestFrame(frames)
	if best == nil {
		t.Logf("codex stderr (tail): %s", tail(stderr.String(), 1500))
	}
	return best
}

// turnRequestFrame picks the turn's request out of the captured frames.
// The first frame is a generate:false prewarm carrying only the tools and
// base prompt, so "first frame with input" measures the wrong request; the
// turn's real request (prefix plus the user message) is the largest.
func turnRequestFrame(frames []byte) []byte {
	var best []byte
	for _, line := range bytes.Split(frames, []byte("\n")) {
		if bytes.Contains(line, []byte(`"input"`)) && len(line) > len(best) {
			best = line
		}
	}
	return best
}

func TestTurnRequestFrame_SkipsPrewarm(t *testing.T) {
	prewarm := `{"type":"response.create","generate":false,"input":[{"role":"developer"}]}`
	turn := `{"type":"response.create","input":[{"role":"developer"},{"role":"user","content":[{"text":"say hi"}]}]}`
	got := turnRequestFrame([]byte(prewarm + "\n" + turn + "\n" + prewarm + "\n"))
	if string(got) != turn {
		t.Fatalf("picked %s, want the turn request", got)
	}
	if turnRequestFrame([]byte(`{"type":"ping"}`)) != nil {
		t.Fatal("a capture with no request frame must yield nil, not a measurement")
	}
}

func describePrefix(frame []byte) string {
	var req struct {
		Input []json.RawMessage `json:"input"`
	}
	if err := json.Unmarshal(frame, &req); err != nil {
		return fmt.Sprintf("unparseable frame (%d bytes): %v", len(frame), err)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "frame=%dB items=%d", len(frame), len(req.Input))
	for i, raw := range req.Input {
		var it struct {
			Type    string `json:"type"`
			Role    string `json:"role"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		_ = json.Unmarshal(raw, &it)
		head := ""
		if len(it.Content) > 0 {
			head = headOf(it.Content[0].Text, 60)
		}
		fmt.Fprintf(&b, "\n  input[%d] %s/%s %dB %q", i, it.Type, it.Role, len(raw), head)
	}
	fmt.Fprintf(&b, "\n  ~tokens(frame/4, estimate)=%d", len(frame)/4)
	return b.String()
}

func headOf(s string, n int) string {
	s = strings.ReplaceAll(s, "\n", " ")
	if len(s) > n {
		return s[:n]
	}
	return s
}
