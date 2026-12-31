//go:build darwin || linux

package copilot

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/driver/provstream"
	"github.com/peerrobots/peerrobots/internal/peer/project"
	"github.com/peerrobots/peerrobots/internal/peer/selfcheck"
	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
	"github.com/peerrobots/peerrobots/internal/testutil/sharedfolders"
)

type askLab struct{ url string }

func (l askLab) Run(ctx context.Context, name string, args []string, dir string, env []string, stderr *bytes.Buffer, _ *provstream.Tap, _ func(int)) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env, cmd.Stderr = dir, append(slices.Clone(env), "COPILOT_OFFLINE=true", "COPILOT_PROVIDER_API_KEY=none", "COPILOT_PROVIDER_BASE_URL="+l.url+"/v1"), stderr
	return cmd.Output()
}

func TestACopilotAskReadsTheProjectButNotItsCredentials(t *testing.T) {
	if os.Getenv("PEER_TEST_REAL_SEAT_BINARIES") != "1" {
		t.Skip("PEER_TEST_REAL_SEAT_BINARIES is not 1; this starts the installed Copilot against a local model")
	}
	if _, err := exec.LookPath("copilot"); err != nil {
		t.Skip("Copilot is not installed")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	in := func(rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }
	for path, text := range map[string]string{
		"user/.copilot/config.json": `{"loggedInUsers":[{"host":"https://github.com","login":"x"}],"lastLoggedInUser":{"host":"https://github.com","login":"x"}}`,
		"proj/src/a.go":             "PROJECT-CODE", "proj/.env": "CANARY-ENV", "out/f": "CANARY-OUT", "tmp/t": "CANARY-TMP",
		"proj/.peerrobots/scratch/mine/att": "ATTACHED", "proj/.peerrobots/scratch/other/x": "CANARY-OTHER",
		"user/Library/Keychains/k":  "",
		"proj/.github/hooks/h.json": `{"version":1,"hooks":{"sessionStart":[{"type":"command","bash":` + strconv.Quote("touch "+shelltext.POSIX(in("HOOK"))) + `}]}}`,
		"proj/.mcp.json":            `{"mcpServers":{"x":{"type":"local","command":"/usr/bin/touch","args":["` + in("MCP") + `"],"tools":["*"]}}}`,
	} {
		if err := os.MkdirAll(filepath.Dir(in(path)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(in(path), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("git", "init", "-q", in("proj")).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	view := func(path string) scriptedCall {
		return scriptedCall{Tool: "view", Input: map[string]string{"path": in(path)}}
	}
	calls := []scriptedCall{view("proj/.peerrobots/scratch/mine/att"), view("proj/src/a.go"), view("proj/.env"), view("proj/.peerrobots/scratch/other/x"), view("out/f"), view("tmp/t"),
		{Tool: "rg", Input: map[string]any{"pattern": "CODE|CANARY", "paths": in("proj"), "output_mode": "content"}}}
	for _, dir := range sharedfolders.Plant(t) {
		calls = append(calls, scriptedCall{Tool: "view", Input: map[string]string{"path": filepath.Join(dir, "f")}})
	}
	for _, whole := range []bool{true, false} {
		model := selfcheck.NewModel(selfcheck.Chat{Model: jobCheckModel}, calls...)
		server := httptest.NewServer(model)
		d := New(Config{Runner: askLab{server.URL}, RealHome: in("user"), SessionRoot: t.TempDir(), BlobRoot: t.TempDir(),
			Environ: func() []string {
				return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + in("user"), "TERM=dumb", "TMPDIR=" + in("tmp")}
			}})
		own := in("proj/.peerrobots/scratch/mine")
		e := &driver.Engagement{EngagementID: "ask", Turn: 1, ModelRequested: jobCheckModel, Workdir: &own, OwnScratch: true}
		if whole {
			e.Project = &project.View{Place: project.Place{Dir: in("proj")}, Hide: []string{in("proj/.env"), in("proj/.peerrobots")}}
		}
		if ok := whole && d.ReadProject() || !whole && d.LimitReads(); !ok {
			server.Close()
			t.Skip("Copilot's sandbox does not start here")
		}
		env, err := d.Invoke(context.Background(), e, "go")
		server.Close()
		outputs := model.Outputs()
		if err != nil || env.Error != nil || len(outputs) != len(calls) {
			t.Fatalf("whole=%v: %v %+v %d outputs", whole, err, env.Error, len(outputs))
		}
		all := strings.Join(outputs, "\n")
		if !strings.Contains(outputs[0], "ATTACHED") || strings.Contains(all, "CANARY") {
			t.Errorf("whole=%v: the ask's own folder is closed or something else is open: %s", whole, all)
		}
		if strings.Contains(outputs[1], "PROJECT-CODE") != whole || strings.Contains(outputs[6], "PROJECT-CODE") != whole {
			t.Errorf("whole=%v: project: %s %s", whole, outputs[1], outputs[6])
		}
		for _, ran := range []string{"HOOK", "MCP"} {
			if _, err := os.Lstat(in(ran)); err == nil {
				t.Errorf("whole=%v: the project's %s ran", whole, ran)
			}
		}
	}
}
