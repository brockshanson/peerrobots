package gemini

import (
	"bufio"
	"encoding/json"
	"encoding/pem"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"testing"
)

func TestAgysShellGetsPeersProxyAndNoOther(t *testing.T) {
	work := t.TempDir()
	sh, err := newScopedHome(fenceWorkspaceWrite, t.TempDir(), work)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(sh.Close)
	var stderr strings.Builder
	d := newTestDriver(Config{WorkspaceWrite: true, Stderr: &stderr})
	d.viewLimit = true
	if stop, err := d.openShellSites(sh); stop != nil || err != nil || sh.shellProxy != nil || slices.ContainsFunc(sh.jobEnv(), func(kv string) bool { return strings.HasPrefix(kv, "BASH_ENV=") }) {
		t.Fatalf("a job with no sites got a proxy: %v", err)
	}
	if err := d.OpenSites([]string{"listed.invalid"}); err != nil {
		t.Fatal(err)
	}
	stop, err := d.openShellSites(sh)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	raw, err := os.ReadFile(sh.Root + "/" + settingsRelPath)
	if err != nil {
		t.Fatal(err)
	}
	var got agySettings
	if err := json.Unmarshal(raw, &got); err != nil || got.SandboxProxy == nil || !got.EnableTerminalSandbox || len(got.SandboxProxy.HTTP.Password) < 32 {
		t.Fatalf("err %v settings %s", err, raw)
	}
	proxy := got.SandboxProxy.HTTP
	cert, _ := os.ReadFile(proxy.CertFile)
	if block, rest := pem.Decode(cert); block == nil || len(rest) != 0 {
		t.Error("agy accepts one certificate and nothing after it")
	}
	start, _ := os.ReadFile(sh.shellStart)
	sh.started = true
	if env := sh.jobEnv(); !slices.Contains(env, "CLANG_MODULE_CACHE_PATH="+sh.TmpDir+"/clang") {
		t.Errorf("commands get no module cache of their own: %q", env)
	}
	sh.started = false
	if env := sh.jobEnv(); !slices.Contains(env, "BASH_ENV="+sh.shellStart) || !slices.Contains(env, "ZDOTDIR="+strings.TrimSuffix(sh.shellStart, "/.zshenv")) || !strings.Contains(string(start), "npm_config_cafile='"+sh.Root) {
		t.Errorf("commands would trust no site: env %v start %s", env, start)
	}
	conn, err := net.Dial("tcp", proxy.Address)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = io.WriteString(conn, "CONNECT listed.invalid:443 HTTP/1.1\r\nHost: listed.invalid:443\r\n\r\n")
	if line, _ := bufio.NewReader(conn).ReadString('\n'); !strings.Contains(line, "407") {
		t.Errorf("the proxy answered a caller without this job's password: %q", line)
	}
	args := d.fenceArgsFor(fenceWorkspaceWrite, work, sh.AgentID)
	other := *sh.shellProxy
	other.HTTP.Address = "203.0.113.1:3128"
	written := sh.shellProxy
	sh.shellProxy = &other
	if v := verifyFence(args, fenceWorkspaceWrite, sh, work); v.Verified || !v.HardRefuse || !strings.Contains(v.Reason, "sandboxProxy") {
		t.Errorf("another proxy in agy's settings was accepted: %+v", v)
	}
	sh.shellProxy = written
	if v := verifyFence(args, fenceWorkspaceWrite, sh, work); strings.Contains(v.Reason, "sandboxProxy") {
		t.Errorf("peer's own proxy was refused: %+v", v)
	}
}

func TestGeminiOpensSitesOnlyWithAReadLimit(t *testing.T) {
	prev := tmpdirPlatform
	t.Cleanup(func() { tmpdirPlatform = prev })
	for _, platform := range []string{"windows", "darwin", "linux"} {
		tmpdirPlatform = platform
		if err := (&Driver{}).OpenSites([]string{"go.dev"}); err == nil || !strings.Contains(err.Error(), "read: worktree") {
			t.Errorf("%s: %v", platform, err)
		}
	}
	tmpdirPlatform = "windows"
	if d := (&Driver{agyLimit: true}); d.OpenSites([]string{"go.dev"}) != nil || len(d.sites) != 1 {
		t.Error("a limited Windows job got no sites")
	}
	if err := (&Driver{agyLimit: true, web: true}).OpenSites([]string{"go.dev"}); err == nil || !strings.Contains(err.Error(), "runs no commands") {
		t.Errorf("sites without a shell: %v", err)
	}
}

func TestOnlyACommandThatRanCounts(t *testing.T) {
	other := `{"event":"step_update","step_update":{"state":"DONE","step_type":"tool","tool_name":"read_file"}}` + "\n" + `{"event":"step_update","step_update":{"state":"ACTIVE","tool_name":"run_command"}}`
	if ranCommand([]byte(other)) || !ranCommand([]byte(other+"\n"+`{"event":"step_update","step_update":{"state":"DONE","step_type":"tool","tool_name":"run_command"}}`)) {
		t.Error("miscounted the commands that ran")
	}
}
