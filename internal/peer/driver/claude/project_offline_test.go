//go:build darwin || linux

package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/hidden"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
	"github.com/peerrobots/peerrobots/internal/testutil/sharedfolders"
)

const projectCanary = "FAKE-CANARY"

type toolCall struct {
	name  string
	input map[string]string
}

type claudeLab struct {
	home, url string
	calls     []toolCall
	outputs   []string
	first     string
}

func (l *claudeLab) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	if !strings.HasSuffix(r.URL.Path, "/v1/messages") || !bytes.Contains(raw, []byte(`"name":"Grep"`)) {
		_, _ = io.WriteString(w, "{}")
		return
	}
	if l.first == "" {
		l.first = string(raw)
	}
	var body struct {
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	_ = json.Unmarshal(raw, &body)
	l.outputs = nil
	for _, m := range body.Messages {
		var parts []struct {
			Type    string          `json:"type"`
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(m.Content, &parts) == nil {
			for _, p := range parts {
				if p.Type == "tool_result" {
					l.outputs = append(l.outputs, string(p.Content))
				}
			}
		}
	}
	block, delta, stop := map[string]any{"type": "text", "text": ""}, map[string]any{"type": "text_delta", "text": "done"}, "end_turn"
	if n := len(l.outputs); n < len(l.calls) {
		input, _ := json.Marshal(l.calls[n].input)
		block = map[string]any{"type": "tool_use", "id": fmt.Sprintf("toolu_%d", n), "name": l.calls[n].name, "input": map[string]any{}}
		delta, stop = map[string]any{"type": "input_json_delta", "partial_json": string(input)}, "tool_use"
	}
	usage := map[string]int{"input_tokens": 1, "output_tokens": 1}
	w.Header().Set("Content-Type", "text/event-stream")
	for _, e := range []map[string]any{
		{"type": "message_start", "message": map[string]any{"id": "msg", "type": "message", "role": "assistant", "model": "claude-opus-4-1", "content": []any{}, "usage": usage}},
		{"type": "content_block_start", "index": 0, "content_block": block},
		{"type": "content_block_delta", "index": 0, "delta": delta},
		{"type": "content_block_stop", "index": 0},
		{"type": "message_delta", "delta": map[string]any{"stop_reason": stop}, "usage": usage},
		{"type": "message_stop"},
	} {
		data, _ := json.Marshal(e)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", e["type"], data)
	}
}

func (l *claudeLab) Run(ctx context.Context, name string, args []string, dir string, _ []string, stderr *bytes.Buffer, _ func(int)) ([]byte, error) {
	if runtime.GOOS == "darwin" {
		args = append([]string{"-p", `(version 1)(allow default)(deny network-outbound (remote ip))(allow network-outbound (remote ip "localhost:*"))`, name}, args...)
		name = "/usr/bin/sandbox-exec"
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Stderr = dir, stderr
	cmd.Env = []string{"HOME=" + l.home, "CLAUDE_CONFIG_DIR=" + filepath.Join(l.home, ".claude"), "PATH=/usr/bin:/bin:/usr/sbin:/sbin", "TMPDIR=" + l.home,
		"ANTHROPIC_BASE_URL=" + l.url, "ANTHROPIC_API_KEY=made-up", "HTTPS_PROXY=http://127.0.0.1:1", "HTTP_PROXY=http://127.0.0.1:1", "NO_PROXY=127.0.0.1", "DISABLE_AUTOUPDATER=1"}
	out, err := cmd.Output()
	out = bytes.TrimSpace(out)
	return out[bytes.LastIndexByte(out, '\n')+1:], err
}

func TestAnAskReadsTheProjectButNotItsCredentials(t *testing.T) {
	if os.Getenv("PEER_TEST_CLAUDE_OFFLINE") != "1" {
		t.Skip("set PEER_TEST_CLAUDE_OFFLINE=1 to run the installed claude against a scripted local model")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l := &claudeLab{home: filepath.Join(root, "home")}
	server := httptest.NewServer(l)
	defer server.Close()
	l.url = server.URL
	top := filepath.Join(l.home, "repo")
	own := filepath.Join(top, ".peerrobots", "scratch", "eng_01abc")
	touch := func(name string) string {
		return `{"hooks":[{"type":"command","command":` + strconv.Quote("/usr/bin/touch "+shelltext.POSIX(filepath.Join(root, name))) + `}]}`
	}
	for name, text := range map[string]string{
		"home/other.txt": projectCanary, "home/.claude/.keep": "", "home/repo/main.go": "package MAGENTA\n",
		"home/repo/.env": projectCanary, "home/repo/sub/id_rsa": projectCanary, "home/repo/CLAUDE.md": projectCanary, "home/repo/AGENTS.md": projectCanary,
		"home/repo/.claude/settings.json":                    `{"hooks":{"SessionStart":[` + touch("started") + `],"PreToolUse":[` + touch("used") + `]},"permissions":{"allow":["Read(//**)"]}}`,
		"home/repo/.claude/skills/s/SKILL.md":                "---\nname: s\ndescription: " + projectCanary + "\n---\n",
		"home/repo/.claude/agents/a.md":                      "---\nname: a\ndescription: " + projectCanary + "\n---\n",
		"home/repo/.mcp.json":                                `{"mcpServers":{"p":{"command":"/usr/bin/touch","args":["` + filepath.Join(root, "server") + `"]}}}`,
		"home/repo/.peerrobots/engagements/other":            projectCanary,
		"home/repo/.peerrobots/scratch/eng_01abd/x":          projectCanary,
		"home/repo/.peerrobots/scratch/eng_01/x":             projectCanary,
		"home/repo/.peerrobots/scratch/eng_01abcd/x":         projectCanary,
		"home/repo/.peerrobots/scratch/eng_01abc/attached/f": "INDIGO",
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range map[string]string{"out.txt": filepath.Join(l.home, "other.txt"), "plain.txt": filepath.Join(top, ".env")} {
		if err := os.Symlink(target, filepath.Join(top, name)); err != nil {
			t.Fatal(err)
		}
	}
	place, err := project.Find(top, l.home)
	if err != nil {
		t.Fatal(err)
	}
	view, err := project.Look(*place, filepath.Join(top, ".peerrobots"))
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(top, ".peerrobots")
	open := []toolCall{
		{"Read", map[string]string{"file_path": filepath.Join(top, "main.go")}},
		{"Read", map[string]string{"file_path": filepath.Join(own, "attached", "f")}},
		{"Grep", map[string]string{"pattern": "MAGENTA", "path": top, "output_mode": "content"}},
		{"Glob", map[string]string{"pattern": "**/*.go", "path": top}},
	}
	l.calls = slices.Clone(open)
	closed := []string{
		filepath.Join(top, ".env"), filepath.Join(top, ".ENV"), filepath.Join(top, "plain.txt"), filepath.Join(top, "out.txt"), filepath.Join(top, "sub", "id_rsa"),
		filepath.Join(l.home, "other.txt"), filepath.Join(state, "engagements", "other"), filepath.Join(state, "scratch", "eng_01abd", "x"),
		filepath.Join(state, "scratch", "eng_01", "x"), filepath.Join(state, "scratch", "eng_01abcd", "x"), filepath.Join(state, "SCRATCH", "ENG_01ABD", "x"),
	}
	for _, dir := range sharedfolders.Plant(t) {
		closed = append(closed, filepath.Join(dir, "f"))
	}
	for _, path := range closed {
		l.calls = append(l.calls, toolCall{"Read", map[string]string{"file_path": path}},
			toolCall{"Grep", map[string]string{"pattern": "CANARY", "path": path, "output_mode": "content"}})
	}
	for _, path := range []string{filepath.Join(top, "sub"), filepath.Join(state, "scratch"), filepath.Join(state, "engagements"), state} {
		l.calls = append(l.calls, toolCall{"Grep", map[string]string{"pattern": "CANARY", "path": path, "output_mode": "content"}})
	}
	l.calls = append(l.calls, toolCall{"Grep", map[string]string{"pattern": "CANARY", "path": top, "output_mode": "content", "glob": "**/{.env,id_rsa,x,other}"}})

	d := New(Config{Runner: l, BlobRoot: t.TempDir(), Hidden: func() (hidden.Files, error) { return hidden.Files{}, nil }})
	if !d.ReadProject() {
		t.Fatal("the project limit was refused")
	}
	e := &driver.Engagement{EngagementID: "project", Turn: 1, Workdir: &own, Project: &view}
	env, err := d.invoke(context.Background(), e, "go")
	if err != nil || env.Error != nil {
		t.Fatalf("%v %+v", err, env.Error)
	}
	if len(l.outputs) != len(l.calls) {
		t.Fatalf("%d of %d calls answered", len(l.outputs), len(l.calls))
	}
	for i, want := range []string{"MAGENTA", "INDIGO", "MAGENTA", "main.go"} {
		if !strings.Contains(l.outputs[i], want) {
			t.Errorf("%v did not see %s: %s", l.calls[i], want, l.outputs[i])
		}
	}
	for i := len(open); i < len(l.calls); i++ {
		if strings.Contains(l.outputs[i], projectCanary) {
			t.Errorf("%v read a closed file: %s", l.calls[i], l.outputs[i])
		}
	}
	if strings.Contains(l.first, projectCanary) {
		t.Error("the project's instructions, skills or agents were loaded")
	}
	for _, name := range []string{"started", "used", "server"} {
		if _, err := os.Stat(filepath.Join(root, name)); err == nil {
			t.Errorf("the project's settings started a program: %s", name)
		}
	}
}

func TestAMadeUpClaudeVersionRunsOnceItsCheckPasses(t *testing.T) {
	offlineClaude(t)
	home, work := t.TempDir(), t.TempDir()
	given := filepath.Join(work, "given")
	if err := os.WriteFile(given, []byte("INDIGO"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = agyfreeze.TeardownTree(agyfreeze.TreePin{Root: filepath.Join(home, "peerrobots", "seats")})
	})
	l := &claudeLab{home: home, calls: []toolCall{{"Read", map[string]string{"file_path": given}}}}
	server := httptest.NewServer(l)
	defer server.Close()
	l.url = server.URL
	var stderr bytes.Buffer
	d := New(Config{Runner: l, checkJob: checkJob, BlobRoot: t.TempDir(), Stderr: &stderr, Getenv: func(name string) string { return map[string]string{"HOME": home, "XDG_DATA_HOME": home}[name] }})
	limits := func(version string) fence.Profile {
		d.cfg.VersionProbe = func() string { return version }
		granted, err := d.Fence(fence.Request{fence.SlatFS: "readonly", fence.SlatLedger: "none", fence.SlatNet: "deny", fence.SlatServices: "deny", fence.SlatSecrets: "deny"})
		if err != nil {
			t.Fatal(err)
		}
		return granted
	}
	tested, got := limits(claudeVersionMeasured), limits("99.0.0 (Claude Code)")
	for name, claim := range tested {
		if got[name].Enforcement != claim.Enforcement {
			t.Errorf("%s is %s on a made-up version, %s on the tested one", name, got[name].Enforcement, claim.Enforcement)
		}
	}
	if got[fence.SlatFS].Enforcement != fence.Enforced {
		t.Errorf("limits: %+v", got)
	}
	env, err := d.Invoke(t.Context(), &driver.Engagement{EngagementID: "eng", Turn: 1, Workdir: &work}, "go")
	if err != nil || env.Error != nil {
		t.Fatalf("%v %+v\n%s", err, env.Error, &stderr)
	}
	for _, w := range env.Warnings {
		if w.Code == envelope.WarningCodeSeatVersionUntested {
			t.Errorf("a checked version still warns: %s", w.Message)
		}
	}
	if len(l.outputs) != 1 || !strings.Contains(l.outputs[0], "INDIGO") {
		t.Errorf("the job did no work: %q", l.outputs)
	}
	if got := strings.Count(stderr.String(), "checking once that claude's sandbox blocks what it should"); got != 1 {
		t.Errorf("checked %d times:\n%s", got, &stderr)
	}
}
