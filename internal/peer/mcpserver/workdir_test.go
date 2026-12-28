package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func requireMCPServerSymlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		if runtime.GOOS == "windows" && errors.Is(err, syscall.Errno(1314)) {
			t.Skipf("creating a symlink requires Windows Developer Mode or SeCreateSymbolicLinkPrivilege: %v", err)
		}
		t.Fatal(err)
	}
}

// canon makes t.TempDir() paths comparable with what selectWorkdir returns
// (macOS puts temp dirs behind the /var -> /private/var symlink).
func canon(t *testing.T, p string) string {
	t.Helper()
	c, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func mkdirs(t *testing.T, base string, names ...string) []string {
	t.Helper()
	var out []string
	for _, n := range names {
		p := filepath.Join(base, n)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		out = append(out, canon(t, p))
	}
	return out
}

func TestSelectWorkdirFollowsTheRuledOrder(t *testing.T) {
	base := t.TempDir()
	d := mkdirs(t, base, "a", "a/sub", "b", "outside", "parent", "parent/c")
	a, sub, b, outside, parent, c := d[0], d[1], d[2], d[3], d[4], d[5]
	t.Setenv("HOME", base)
	t.Setenv("USERPROFILE", base)
	homeRel := filepath.Join("a", "sub")
	link := filepath.Join(base, "a", "escape")
	requireMCPServerSymlink(t, outside, link)
	for _, tt := range []struct {
		name      string
		allow     []string
		roots     []string
		requested string
		era       requestEra
		want      string
		errHas    string
	}{
		{name: "no allowlist keeps the server folder", want: ""},
		{name: "no allowlist refuses workdir", requested: a, errHas: "--allow-workdir"},
		{name: "single allowed folder is the default", allow: []string{a}, want: a},
		{name: "several allowed folders need a choice", allow: []string{a, b}, errHas: "pass \"workdir\" as one of: " + a + ", " + b},
		{name: "workdir inside an allowed folder", allow: []string{a, b}, requested: sub, want: sub},
		{name: "workdir outside the allowlist", allow: []string{a}, requested: outside, errHas: "outside the allowed folders"},
		{name: "symlink out of an allowed folder", allow: []string{a}, requested: link, errHas: "outside the allowed folders"},
		{name: "relative workdir", allow: []string{a}, requested: "a", errHas: "not an absolute path"},
		{name: "workdir under ~/ resolves against HOME", allow: []string{a}, requested: "~/" + homeRel, want: sub},
		{name: "missing workdir", allow: []string{a}, requested: filepath.Join(a, "nope"), errHas: "does not exist"},
		{name: "workdir wins over legacy roots", allow: []string{a, b}, roots: []string{a}, requested: b, era: eraLegacy, want: b},
		{name: "only configured folder wins over legacy roots", allow: []string{a}, roots: []string{outside}, era: eraLegacy, want: a},
		{name: "legacy stale root cannot grant explicit workdir", allow: []string{a, b}, roots: []string{outside}, requested: outside, era: eraLegacy, errHas: "outside the allowed folders"},
		{name: "legacy root resolves several configured folders", allow: []string{a, b}, roots: []string{b, a}, era: eraLegacy, want: b},
		{name: "root above an allowed folder narrows to it", allow: []string{c, b}, roots: []string{parent}, era: eraLegacy, want: c},
		{name: "legacy roots never grant", allow: []string{a, b}, roots: []string{outside}, era: eraLegacy, errHas: "or pass \"workdir\" as one of: " + a + ", " + b},
		{name: "modern workdir wins over stale legacy roots", allow: []string{a, b}, roots: []string{a}, requested: b, era: eraModern, want: b},
		{name: "modern workdir outside the allowlist", allow: []string{a}, requested: outside, era: eraModern, errHas: "outside the allowed folders"},
		{name: "modern stale root cannot grant explicit workdir", allow: []string{a, b}, roots: []string{outside}, requested: outside, era: eraModern, errHas: "outside the allowed folders"},
		{name: "modern only configured folder wins over stale roots", allow: []string{a}, roots: []string{outside}, era: eraModern, want: a},
		{name: "modern era ignores legacy roots", allow: []string{a, b}, roots: []string{a}, era: eraModern, errHas: "pass \"workdir\" as one of"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := selectWorkdir(tt.allow, tt.roots, tt.requested, tt.era)
			if tt.errHas != "" {
				if err == nil || !strings.Contains(err.Error(), tt.errHas) {
					t.Fatalf("err=%v, want it to contain %q (got dir %q)", err, tt.errHas, got)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("got %q, %v; want %q", got, err, tt.want)
			}
		})
	}
}

func TestWorkdirOrderIsAppliedAtTheWire(t *testing.T) {
	srv, dirs := newWorkdirServer(t, succeedingLauncher(t))
	alpha, beta := dirs[0], dirs[1]
	srv.mu.Lock()
	srv.roots = []string{alpha}
	srv.mu.Unlock()
	var runDirs []string
	srv.cfg.RunCLI = func(ctx context.Context, args []string) ([]byte, []byte, error) {
		runDirs = append(runDirs, CLIDir(ctx))
		return []byte(presentationStatusJSON), nil, nil
	}
	var out bytes.Buffer
	srv.cfg.Stdout = &out
	responses := runLines(t, srv, &out,
		`{"jsonrpc":"2.0","id":"legacy-explicit","method":"tools/call","params":{"name":"peer_status","arguments":{"all":true,"workdir":`+quote(beta)+`}}}`,
		`{"jsonrpc":"2.0","id":"legacy-root","method":"tools/call","params":{"name":"peer_status","arguments":{"all":true}}}`,
		`{"jsonrpc":"2.0","id":"modern-explicit","method":"tools/call","params":{"name":"peer_status","arguments":{"all":true,"workdir":`+quote(beta)+`},"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`,
		`{"jsonrpc":"2.0","id":"modern","method":"tools/call","params":{"name":"peer_status","arguments":{"all":true},"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`,
	)
	byID := map[string]map[string]interface{}{}
	for _, response := range responses {
		id, _ := response["id"].(string)
		byID[id] = response
	}
	for _, id := range []string{"legacy-explicit", "legacy-root", "modern-explicit"} {
		if _, failed := byID[id]["error"]; failed {
			t.Fatalf("%s returned a JSON-RPC error: %+v", id, byID[id])
		}
	}
	if got, want := strings.Join(runDirs, ","), beta+","+alpha+","+beta; got != want {
		t.Fatalf("CLI directories = %q, want %q", got, want)
	}
	modern, ok := byID["modern"]["result"].(map[string]interface{})
	if !ok {
		t.Fatalf("modern response omitted its JSON result: %+v", byID["modern"])
	}
	if modern["isError"] != true || modern["resultType"] != resultTypeComplete {
		t.Fatalf("modern no-workdir request did not produce a decorated tool refusal: %+v", modern)
	}
	content, _ := modern["content"].([]interface{})
	if len(content) != 1 {
		t.Fatalf("modern refusal content = %+v, want one text block", modern["content"])
	}
	block, _ := content[0].(map[string]interface{})
	if text, _ := block["text"].(string); !strings.Contains(text, `pass "workdir" as one of`) {
		t.Fatalf("modern refusal did not name the explicit choice: %q", text)
	}
}

func newWorkdirServer(t *testing.T, launcher *fakeLauncher) (*Server, []string) {
	t.Helper()
	srv, _, _ := newTestServer(t, launcher)
	dirs := mkdirs(t, t.TempDir(), "alpha", "beta")
	srv.cfg.AllowWorkdirs = dirs
	state := emulatedState(t, srv)
	base := state.deps
	state.depsFor = func(dir string) AskDeps {
		d := base
		state := filepath.Join(dir, ".peerrobots")
		d.RegistryRoot = filepath.Join(state, "registry")
		d.BlobRoot = filepath.Join(state, "blobs")
		d.EnvelopeRoot = filepath.Join(state, "envelopes")
		d.ScratchRoot = filepath.Join(state, "scratch")
		d.LogDir = filepath.Join(state, "events")
		return d
	}
	srv.allow = srv.canonicalAllowlist()
	return srv, dirs
}

func succeedingLauncher(t *testing.T) *fakeLauncher {
	t.Helper()
	blob := filepath.Join(t.TempDir(), "response.txt")
	writeFile(t, blob, "answer")
	return &fakeLauncher{seat: "codex", invokeEnv: &envelope.Envelope{
		EnvelopeVersion: envelope.Version,
		Status:          envelope.StatusSuccess,
		Continuation:    envelope.NoneContinuation(),
		Model:           envelope.UnverifiedModel("test-model"),
		Usage:           envelope.UnreportedUsage(),
		Response:        &envelope.Response{SHA256: "deadbeef", Store: "test", BlobPath: blob, Bytes: 6},
	}}
}

func registryRows(t *testing.T, dir string) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, ".peerrobots", "registry"))
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func callTool(t *testing.T, srv *Server, name, args string) *toolResult {
	t.Helper()
	params, _ := json.Marshal(map[string]interface{}{"name": name, "arguments": json.RawMessage(args)})
	res, rpcErr := srv.handleToolsCall(context.Background(), params, eraLegacy)
	if rpcErr != nil {
		t.Fatalf("rpc error: %+v", rpcErr)
	}
	return res.(*toolResult)
}

func TestAskWorkdirPlacesStateInTheChosenFolder(t *testing.T) {
	srv, dirs := newWorkdirServer(t, succeedingLauncher(t))
	alpha, beta := dirs[0], dirs[1]

	refused := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi"}`)
	if !refused.IsError || !strings.Contains(refused.Content[0].Text, alpha) || !strings.Contains(refused.Content[0].Text, beta) {
		t.Fatalf("an ambiguous folder must be refused naming the choices: %+v", refused)
	}
	if registryRows(t, alpha)+registryRows(t, beta) != 0 {
		t.Fatal("a refused folder choice still minted an engagement")
	}

	ok := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi","workdir":`+quote(beta)+`}`)
	if ok.IsError {
		t.Fatalf("ask in an allowed folder failed: %+v", ok)
	}
	if registryRows(t, beta) == 0 || registryRows(t, alpha) != 0 {
		t.Fatalf("state did not follow workdir: alpha=%d beta=%d", registryRows(t, alpha), registryRows(t, beta))
	}

	outside := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi","workdir":`+quote(canon(t, t.TempDir()))+`}`)
	if !outside.IsError || !strings.Contains(outside.Content[0].Text, "outside the allowed folders") {
		t.Fatalf("a folder outside the allowlist was not refused: %+v", outside)
	}
}

func quote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

func TestReadToolsRunTheCLIInTheChosenFolder(t *testing.T) {
	srv, dirs := newWorkdirServer(t, succeedingLauncher(t))
	var gotDir string
	var gotArgs []string
	srv.cfg.RunCLI = func(ctx context.Context, args []string) ([]byte, []byte, error) {
		gotDir, gotArgs = CLIDir(ctx), args
		return []byte(presentationStatusJSON), nil, nil
	}
	res := callTool(t, srv, "peer_status", `{"all":true,"workdir":`+quote(dirs[1])+`}`)
	if res.IsError || gotDir != dirs[1] {
		t.Fatalf("peer_status ran in %q, want %q: %+v", gotDir, dirs[1], res)
	}
	if strings.Join(gotArgs, " ") != "status --json --all" {
		t.Fatalf("workdir leaked into the CLI argv: %q", gotArgs)
	}
	srv.cfg.RunCLI = func(ctx context.Context, args []string) ([]byte, []byte, error) {
		gotDir = CLIDir(ctx)
		return []byte(`{"engagement_id":"eng_x"}`), nil, nil
	}
	if res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi","detach":true,"workdir":`+quote(dirs[0])+`}`); res.IsError || gotDir != dirs[0] {
		t.Fatalf("detached ask ran in %q, want %q: %+v", gotDir, dirs[0], res)
	}
	if res := callTool(t, srv, "peer_doctor", `{"workdir":`+quote(dirs[0])+`}`); !res.IsError {
		t.Fatalf("peer_doctor accepted workdir: %+v", res)
	}
}

func TestWorkdirIsRefusedWithoutAnAllowlist(t *testing.T) {
	srv, _, _ := newTestServer(t, succeedingLauncher(t))
	called := false
	srv.cfg.RunCLI = func(ctx context.Context, args []string) ([]byte, []byte, error) {
		called = true
		return []byte(presentationStatusJSON), nil, nil
	}
	for _, name := range []string{"peer_ask", "peer_status"} {
		res := callTool(t, srv, name, `{"seat":"codex","request":"hi","workdir":"/tmp"}`)
		if !res.IsError || !strings.Contains(res.Content[0].Text, "--allow-workdir") {
			t.Fatalf("%s: workdir without an allowlist was not refused: %+v", name, res)
		}
	}
	if called {
		t.Fatal("a refused workdir still ran the CLI")
	}
}

func TestToolsListAdvertisesWorkdirOnlyWithAnAllowlist(t *testing.T) {
	srv, dirs := newWorkdirServer(t, succeedingLauncher(t))
	res, _ := srv.dispatch(context.Background(), rpcRequest{Method: "tools/list"}, eraLegacy)
	for _, tl := range res.(map[string]interface{})["tools"].([]tool) {
		props := tl.InputSchema.(map[string]interface{})["properties"].(map[string]interface{})
		_, has := props[workdirArg]
		if has != workdirTools[tl.Name] {
			t.Errorf("%s: workdir advertised=%v, want %v", tl.Name, has, workdirTools[tl.Name])
		}
		if has && !strings.Contains(props[workdirArg].(map[string]interface{})["description"].(string), dirs[0]) {
			t.Errorf("%s: workdir description does not name the allowed folders", tl.Name)
		}
		if has && strings.Contains(props[workdirArg].(map[string]interface{})["description"].(string), "host shares") {
			t.Errorf("%s: workdir description still says Roots make it optional", tl.Name)
		}
	}
	if _, leaked := peerAskTool.InputSchema.(map[string]interface{})["properties"].(map[string]interface{})[workdirArg]; leaked {
		t.Fatal("withWorkdir mutated the package-level peer_ask schema")
	}
}

func fileURI(p string) string {
	path := filepath.ToSlash(p)
	if filepath.VolumeName(p) != "" && !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

func TestFileURIWindowsDriveHasEmptyAuthority(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Windows drive-letter URI fixture")
	}
	got := fileURI(`C:\Users\example\project`)
	if got != "file:///C:/Users/example/project" {
		t.Fatalf("file URI = %q, want a file URI with an empty authority", got)
	}
	parsed, err := url.Parse(got)
	if err != nil || parsed.Host != "" || parsed.Path != "/C:/Users/example/project" {
		t.Fatalf("file URI did not parse as a local drive path: %+v, %v", parsed, err)
	}
}

func TestRootsAreRequestedAndChooseTheFolder(t *testing.T) {
	srv, dirs := newWorkdirServer(t, succeedingLauncher(t))
	var out strings.Builder
	srv.cfg.Stdout = &writerFunc{w: &out}
	srv.handleLine(context.Background(), `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{"roots":{"listChanged":true}}}}`)
	out.Reset()
	srv.handleLine(context.Background(), `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	var req map[string]interface{}
	if err := json.Unmarshal([]byte(strings.TrimSpace(out.String())), &req); err != nil || req["method"] != "roots/list" {
		t.Fatalf("no roots/list request after initialized: %q", out.String())
	}
	id, _ := json.Marshal(req["id"])
	out.Reset()
	srv.handleLine(context.Background(), `{"jsonrpc":"2.0","id":`+string(id)+`,"result":{"roots":[{"uri":"`+fileURI(dirs[1])+`"}]}}`)
	if out.Len() != 0 {
		t.Fatalf("the server answered the client's response: %q", out.String())
	}
	if res := callTool(t, srv, "peer_ask", `{"seat":"codex","request":"hi"}`); res.IsError {
		t.Fatalf("ask with one host root failed: %+v", res)
	}
	if registryRows(t, dirs[1]) == 0 || registryRows(t, dirs[0]) != 0 {
		t.Fatal("the host root did not choose the folder")
	}
	out.Reset()
	srv.handleLine(context.Background(), `{"jsonrpc":"2.0","method":"notifications/roots/list_changed"}`)
	if !strings.Contains(out.String(), `"roots/list"`) {
		t.Fatalf("list_changed did not re-request roots: %q", out.String())
	}
	srv.handleLine(context.Background(), `{"jsonrpc":"2.0","id":`+string(id)+`,"result":{"roots":[{"uri":"`+fileURI(dirs[0])+`"}]}}`)
	srv.mu.Lock()
	roots := append([]string(nil), srv.roots...)
	srv.mu.Unlock()
	if len(roots) != 1 || roots[0] != dirs[1] {
		t.Fatalf("a stale roots answer replaced the current one: %q", roots)
	}
}

func TestModernRootsNotificationsAreIgnored(t *testing.T) {
	srv, _ := newWorkdirServer(t, succeedingLauncher(t))
	var out strings.Builder
	srv.cfg.Stdout = &writerFunc{w: &out}
	srv.handleLine(context.Background(), `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{"roots":{}}}}`)
	out.Reset()
	srv.handleLine(context.Background(), `{"jsonrpc":"2.0","method":"notifications/roots/list_changed","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`)
	if out.Len() != 0 {
		t.Fatalf("modern roots notification sent a roots/list request: %q", out.String())
	}
}

func TestModernInitializeDoesNotRecordRootsCapability(t *testing.T) {
	srv, _ := newWorkdirServer(t, succeedingLauncher(t))
	var out strings.Builder
	srv.cfg.Stdout = &writerFunc{w: &out}
	srv.handleLine(context.Background(), `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":{"roots":{"listChanged":true}},"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`)
	srv.mu.Lock()
	rootsCapable := srv.rootsCapable
	srv.mu.Unlock()
	if rootsCapable {
		t.Fatal("modern initialize recorded deprecated Roots capability")
	}
	out.Reset()
	srv.handleLine(context.Background(), `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	if out.Len() != 0 {
		t.Fatalf("modern initialize enabled a later roots/list request: %q", out.String())
	}
}

func TestRootsAreNotRequestedWithoutCapabilityOrAllowlist(t *testing.T) {
	for _, tt := range []struct {
		name  string
		allow bool
		caps  string
	}{
		{"client without roots", true, `{}`},
		{"server without allowlist", false, `{"roots":{}}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var srv *Server
			if tt.allow {
				srv, _ = newWorkdirServer(t, succeedingLauncher(t))
			} else {
				srv, _, _ = newTestServer(t, succeedingLauncher(t))
			}
			var out strings.Builder
			srv.cfg.Stdout = &writerFunc{w: &out}
			srv.handleLine(context.Background(), `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"capabilities":`+tt.caps+`}}`)
			out.Reset()
			srv.handleLine(context.Background(), `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
			if out.Len() != 0 {
				t.Fatalf("server sent a request: %q", out.String())
			}
		})
	}
}

type writerFunc struct{ w *strings.Builder }

func (w *writerFunc) Write(p []byte) (int, error) { return w.w.Write(p) }

func TestInstructionsAreServedAtInitializeAndDiscover(t *testing.T) {
	srv, out, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	responses := runLines(t, srv, out,
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}}}`)
	golden, err := os.ReadFile(filepath.Join("testdata", "instructions.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range responses {
		got, _ := r["result"].(map[string]interface{})["instructions"].(string)
		if got != strings.TrimRight(string(golden), "\n") {
			t.Fatalf("response %d instructions drifted from testdata/instructions.txt:\n%s", i, got)
		}
	}
	text := string(golden)
	for _, want := range []string{"peer_doctor", "quota", "detach=true", "peer_status", "peer_result"} {
		if !strings.Contains(text, want) {
			t.Errorf("instructions omit %q", want)
		}
	}
	if strings.Contains(text, "PeerRobots-") {
		t.Error("instructions leak a tracker id")
	}
}

func TestInstructionPrefixIsSelfSufficient(t *testing.T) {
	srv, out, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	responses := runLines(t, srv, out, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	if len(responses) != 1 {
		t.Fatalf("responses=%v", responses)
	}
	result, ok := responses[0]["result"].(map[string]interface{})
	if !ok {
		t.Fatalf("initialize result=%v", responses[0])
	}
	got, ok := result["instructions"].(string)
	if !ok {
		t.Fatalf("initialize instructions=%v", result)
	}
	if len(got) < 512 {
		t.Fatalf("instructions are only %d bytes; need a 512-byte host prefix", len(got))
	}
	first512 := got[:512] // MCP hosts truncate by UTF-8 byte count, not runes.
	if !strings.HasPrefix(first512, "Start with peer_doctor:") {
		t.Errorf("first 512 instruction bytes must start doctor-first, got:\n%s", first512)
	}
	for _, want := range []string{"peer_doctor", "peer_ask", "peer_steer", "spend", "quota", "detach=true"} {
		if !strings.Contains(first512, want) {
			t.Errorf("first 512 instruction bytes omit %q:\n%s", want, first512)
		}
	}
	if !strings.HasSuffix(first512, ".") {
		t.Errorf("first 512 instruction bytes must end on a sentence boundary, got:\n%s", first512)
	}
}

func TestAttachmentNotFoundNamesTheFirstMissingAsWritten(t *testing.T) {
	dir := t.TempDir()
	srv, _, _ := newTestServer(t, &fakeLauncher{seat: "codex"})
	_, err := srv.freezeAttachments([]string{"dangling.md", "missing.md"}, dir)
	if err == nil || err.Error() != `attachment 1 ("dangling.md") not found in the project folder` {
		t.Fatalf("err = %v", err)
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err no longer matches os.ErrNotExist: %v", err)
	}
	t.Setenv("HOME", dir)
	if _, err := srv.freezeAttachments([]string{"~/missing.md"}, dir); err == nil || err.Error() != `attachment 1 ("~/missing.md") not found in the project folder` {
		t.Fatalf("home-relative err = %v", err)
	}
}

func TestWorkdirRefusesAFolderAJobPointedElsewhere(t *testing.T) {
	base := t.TempDir()
	dirs := mkdirs(t, base, "repo/.peerrobots/ask-at/ask-1/sub", "plain")
	srv := &Server{allow: []string{canon(t, base)}}
	for i, dir := range []string{filepath.Dir(dirs[0]), dirs[0], dirs[1]} {
		if err := os.WriteFile(filepath.Join(filepath.Dir(dirs[0]), ".git"), []byte("gitdir: /elsewhere"), 0o600); err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(map[string]string{workdirArg: dir})
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := srv.takeWorkdir("peer_ask", raw, eraLegacy); (err != nil) != (i < 2) {
			t.Errorf("%s: %v", dir, err)
		}
	}
}
