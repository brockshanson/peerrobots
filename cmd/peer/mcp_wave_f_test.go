package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/mcpserver"

	codexdriver "github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

// This test builds the real peer executable and gives it a filesystem-only
// fake seat. The release file is created only AFTER the MCP process exits,
// so no in-process goroutine can satisfy the detached completion witness.
func TestMCPDetachedLifecycleAndReadSurface(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake-seat script; native worker semantics have separate Windows coverage")
	}
	root := t.TempDir()
	binary := filepath.Join(root, "peer")
	build := exec.Command("go", "build", "-tags", "standins", "-ldflags", "-X github.com/peerrobots/peerrobots/internal/peer/buildinfo.Version=v9.8.7", "-o", binary, ".")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build actual CLI: %v %s", err, out)
	}
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	release := filepath.Join(root, "release")
	entered := filepath.Join(root, "entered")
	buildNativeSeat(t, filepath.Join(bin, "codex"), nativeSeatConfig{
		EnteredFile:  entered,
		WaitForFile:  release,
		ArtifactText: "durable MCP fixture answer",
		ResponseText: "durable MCP fixture answer",
	})
	if err := os.WriteFile(filepath.Join(bin, "copilot"), []byte("#!/bin/sh\nexit 127\n"), 0700); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(root, "state")
	useVendorSandbox(t, filepath.Join(root, "config"))
	env := []string{"HOME=" + root, "PATH=" + bin + ":/usr/bin:/bin", "PEERROBOTS_DIR=" + state, "XDG_CONFIG_HOME=" + filepath.Join(root, "config"), "TMPDIR=" + root}
	run := func(args ...string) ([]byte, []byte, error) {
		cmd := exec.Command(binary, args...)
		cmd.Dir = root
		cmd.Env = env
		var diag bytes.Buffer
		cmd.Stderr = &diag
		out, err := cmd.Output()
		return out, diag.Bytes(), err
	}
	check := checkMCPFormats(t, binary)
	rpc := func(lines ...string) []map[string]interface{} {
		cmd := exec.Command(binary, "mcp-serve")
		cmd.Dir = root
		cmd.Env = env
		cmd.Stdin = strings.NewReader(strings.Join(lines, "\n") + "\n")
		var diag bytes.Buffer
		cmd.Stderr = &diag
		raw, err := cmd.Output()
		if err != nil {
			t.Fatalf("MCP subprocess: %v %s", err, &diag)
		}
		t.Logf("raw JSON-RPC after process EOF: %s", raw)
		byID := map[string]map[string]interface{}{}
		for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte("\n")) {
			var response map[string]interface{}
			if err := json.Unmarshal(line, &response); err != nil {
				t.Fatal(err)
			}
			byID[fmt.Sprint(response["id"])] = response
		}
		var results []map[string]interface{}
		for _, line := range lines {
			var request map[string]interface{}
			if err := json.Unmarshal([]byte(line), &request); err != nil {
				t.Fatal(err)
			}
			id, ok := request["id"]
			if !ok {
				continue
			}
			response, ok := byID[fmt.Sprint(id)]
			if !ok {
				t.Fatalf("no response for request id %v", id)
			}
			if result, ok := response["result"].(map[string]interface{}); ok && request["method"] == "tools/call" {
				check(request["params"].(map[string]interface{})["name"].(string), result)
			}
			results = append(results, response)
		}
		if len(results) != len(byID) {
			t.Fatalf("got %d responses for %d requests: %s", len(byID), len(results), raw)
		}
		return results
	}
	resultText := func(response map[string]interface{}) string {
		t.Helper()
		result, ok := response["result"].(map[string]interface{})
		if !ok || result["isError"] == true {
			t.Fatalf("tool failed: %v", response)
		}
		blocks := result["content"].([]interface{})
		return blocks[0].(map[string]interface{})["text"].(string)
	}
	structuredResult := func(response map[string]interface{}) map[string]interface{} {
		t.Helper()
		result, ok := response["result"].(map[string]interface{})
		if !ok || result["isError"] == true {
			t.Fatalf("tool failed: %v", response)
		}
		structured, ok := result["structuredContent"].(map[string]interface{})
		if !ok {
			t.Fatalf("tool omitted structuredContent: %v", result)
		}
		return structured
	}
	responses := rpc(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seat":"codex","request":"offline fixture","detach":true}}}`)
	versionRaw, _, err := run("version", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var version map[string]interface{}
	if err := json.Unmarshal(versionRaw, &version); err != nil {
		t.Fatal(err)
	}
	info := responses[0]["result"].(map[string]interface{})["serverInfo"].(map[string]interface{})
	if info["version"] != version["version"] || info["version"] != "v9.8.7" {
		t.Fatalf("MCP/CLI version divergence: %v %v", info, version)
	}
	var receipt struct{ ID string }
	receipt.ID, _ = structuredResult(responses[1])["engagement_id"].(string)
	if !strings.HasPrefix(receipt.ID, "eng_") {
		t.Fatalf("no durable id: %+v", receipt)
	}
	if !strings.Contains(resultText(responses[1]), receipt.ID) {
		t.Fatalf("detached receipt text omits its id: %q", resultText(responses[1]))
	}
	deadline := time.Now().Add(60 * time.Second)
	for {
		if _, err := os.Stat(entered); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("detached provider never entered after MCP EOF")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if out, _, err := run("result", receipt.ID, "--json"); err == nil {
		t.Fatalf("answer appeared before release: %s", out)
	}
	if err := os.WriteFile(release, []byte("MCP exited"), 0600); err != nil {
		t.Fatal(err)
	}
	var expected []byte
	deadline = time.Now().Add(60 * time.Second)
	for {
		out, _, err := run("result", receipt.ID, "--json")
		if err == nil {
			expected = out
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("durable answer unavailable after MCP shutdown: %s", out)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !bytes.Contains(expected, []byte("durable MCP fixture answer")) {
		t.Fatalf("wrong captured answer: %s", expected)
	}
	snapshot := func() map[string]string {
		out := map[string]string{}
		err := filepath.WalkDir(state, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			rel, _ := filepath.Rel(state, path)
			out[rel] = fmt.Sprintf("%x:%s:%s", sha256.Sum256(data), info.Mode(), info.ModTime())
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	waitForDetachedState(t, filepath.Join(state, "registry"), receipt.ID, "idle")
	waitForLeaseReleased(t, filepath.Join(state, "registry"), receipt.ID)
	// Re-read the CLI answer at the terminal state. The first successful read
	// above can land between the answer being stored and the engagement turning
	// idle, so its JSON may still say "invoking"; comparing that against the
	// MCP reads below (always taken at idle) failed under CI load.
	// peer_result asks the CLI for one host-sized page; ask for the same one.
	page := strconv.Itoa(mcpserver.ResultPageBytes(os.Getenv))
	if out, _, err := run("result", receipt.ID, "--json", "--max-bytes", page); err != nil {
		t.Fatalf("CLI result at terminal state: %v", err)
	} else {
		expected = out
	}
	before := snapshot()
	reads := rpc(fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"peer_status","arguments":{"id":%q}}}`, receipt.ID), fmt.Sprintf(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"peer_result","arguments":{"id":%q}}}`, receipt.ID), `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"peer_result","arguments":{"latest":true}}}`)
	if !strings.Contains(resultText(reads[0]), receipt.ID) {
		t.Fatal("status cannot find detached id through shared root")
	}
	expectedLatest, _, lerr := run("result", "--latest", "--json", "--max-bytes", page)
	if lerr != nil {
		t.Fatalf("CLI result --latest at terminal state: %v", lerr)
	}
	decodeCLIResult := func(raw []byte) map[string]interface{} {
		t.Helper()
		var decoded map[string]interface{}
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("decode CLI result: %v\n%s", err, raw)
		}
		return decoded
	}
	assertMCPReceipt := func(m map[string]interface{}) {
		t.Helper()
		receipt, ok := m["receipt"].(map[string]interface{})
		if !ok || !strings.Contains(receipt["answerer"].(string), "OpenAI Codex") || !strings.Contains(receipt["record_location"].(string), "This chat (if any)") {
			t.Fatalf("MCP result omits its structured receipt: %v", m)
		}
	}
	readOne, readLatest := structuredResult(reads[1]), structuredResult(reads[2])
	if !reflect.DeepEqual(readOne, decodeCLIResult(expected)) || !reflect.DeepEqual(readLatest, decodeCLIResult(expectedLatest)) {
		t.Fatalf("MCP structured results differ from CLI: %v", reads)
	}
	assertMCPReceipt(readOne)
	assertMCPReceipt(readLatest)
	if !strings.HasPrefix(resultText(reads[1]), mcpserver.TrustLabelProviderAuthored+"\n\ndurable MCP fixture answer") || !strings.Contains(resultText(reads[1]), receipt.ID) {
		t.Fatalf("MCP result is not trust-labelled-then-answer-first and self-identifying: %q", resultText(reads[1]))
	}
	if after := snapshot(); !reflect.DeepEqual(before, after) {
		t.Fatalf("read-only tools mutated state: before=%v after=%v", before, after)
	}
	cliObject := func(args ...string) map[string]interface{} {
		t.Helper()
		out, _, err := run(args...)
		if err != nil {
			if exitErr, ok := err.(*exec.ExitError); !ok || exitErr.ExitCode() != 8 || args[0] != "doctor" {
				t.Fatalf("CLI %v: %v", args, err)
			}
		}
		return decodeCLIResult(out)
	}
	withoutClock := func(m map[string]interface{}) map[string]interface{} {
		t.Helper()
		if _, ok := m["freshness"].(map[string]interface{}); !ok {
			t.Fatalf("status object lacks its freshness capsule: %v", m)
		}
		copy := map[string]interface{}{}
		for k, v := range m {
			if k != "freshness" {
				copy[k] = v
			}
		}
		if rows, ok := copy["rows"].([]interface{}); ok {
			stripped := make([]interface{}, len(rows))
			for i, raw := range rows {
				row := map[string]interface{}{}
				for k, v := range raw.(map[string]interface{}) {
					if k != "elapsed_seconds" && k != "seconds_since_last_event" {
						row[k] = v
					}
				}
				stripped[i] = row
			}
			copy["rows"] = stripped
		}
		return copy
	}
	oneModel := rpc(
		fmt.Sprintf(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"peer_status","arguments":{"id":%q}}}`, receipt.ID),
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"peer_status","arguments":{"all":true,"limit":1}}}`,
		fmt.Sprintf(`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"peer_result","arguments":{"id":%q,"metadata_only":true}}}`, receipt.ID),
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"peer_doctor","arguments":{}}}`,
	)
	metadata := structuredResult(oneModel[2])
	metadataTurn, ok := metadata["turn"].(float64)
	if !ok {
		t.Fatalf("metadata-only result has no numeric turn: %v", metadata)
	}
	limits := "every requested limit enforced; file reads"
	if runtime.GOOS == "darwin" {
		limits = "not enforced on secrets (unbuilt); the agent was only asked to keep to these limits. File reads"
	}
	metadataWant := fmt.Sprintf("Metadata only; an answer is recorded (not opened). Read it with peer_result id %s turn %d. Fence: %s are limited separately: an ask to the project where peer can hold it there, a hire only by a role or policy. Warning: untested version: peer has not tested codex-cli 0.154.0, only %s; it still gets the same sandbox settings.", receipt.ID, int(metadataTurn), limits, codexdriver.CodexVersionMeasured())
	if got := resultText(oneModel[2]); got != metadataWant {
		t.Fatalf("metadata-only MCP text = %q, want %q", got, metadataWant)
	}
	for i, want := range []map[string]interface{}{
		withoutClock(cliObject("status", "--json", receipt.ID)),
		withoutClock(cliObject("status", "--json", "--all", "--limit", "1")),
		cliObject("result", "--json", receipt.ID, "--metadata-only"),
		cliObject("doctor", "--json"),
	} {
		got := structuredResult(oneModel[i])
		if i < 2 {
			got = withoutClock(got)
		} else if i == 2 {
			assertMCPReceipt(got)
		} else {
			for _, report := range []map[string]interface{}{got, want} {
				for _, seat := range report["seats"].([]interface{}) {
					if check, ok := seat.(map[string]interface{})["self_check"].(map[string]interface{}); ok {
						delete(check, "checked_at")
					}
				}
			}
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("tool %d structuredContent differs from the CLI object:\nmcp=%v\ncli=%v", i, got, want)
		}
	}
	pageObject := structuredResult(reads[1])
	locator, _ := pageObject["retrieval_uri"].(string)
	if !strings.HasPrefix(locator, "peer://engagements/"+receipt.ID+"/turns/") {
		t.Fatalf("peer_result carries no resolvable locator: %v", pageObject)
	}
	params, _ := json.Marshal(map[string]string{"uri": locator})
	read := rpc(fmt.Sprintf(`{"jsonrpc":"2.0","id":10,"method":"resources/read","params":%s}`, params))
	contents, _ := read[0]["result"].(map[string]interface{})["contents"].([]interface{})
	if len(contents) != 1 {
		t.Fatalf("resources/read %s: %v", locator, read[0])
	}
	var viaURI map[string]interface{}
	if err := json.Unmarshal([]byte(contents[0].(map[string]interface{})["text"].(string)), &viaURI); err != nil || !reflect.DeepEqual(viaURI, pageObject) {
		t.Fatalf("resource object differs from peer_result:\nuri=%v\ntool=%v", viaURI, pageObject)
	}
	out, diag, err := run("ask", "claude-consult", "fixture")
	if err == nil || !bytes.Contains(diag, []byte(`use "claude" instead`)) {
		t.Fatalf("CLI alias still admitted: %s %s %v", out, diag, err)
	}
	if after := snapshot(); !reflect.DeepEqual(before, after) {
		t.Fatal("alias rejection wrote state")
	}
}

type nativeSeatReply struct {
	When   string
	Text   string
	File   string
	Change string
}

type nativeSeatConfig struct {
	CallLog          string
	Replies          []nativeSeatReply
	PIDFile          string
	EnteredFile      string
	WaitForFile      string
	BriefFile        string
	ArtifactText     string
	ResponseText     string
	RawStdout        string
	SleepUntilKilled bool
	WorktreeFile     string
	WorktreeText     string
	CaptureLock      bool
	CommitMessage    string
}

func buildNativeSeat(t *testing.T, binary string, cfg nativeSeatConfig) {
	t.Helper()
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(t.TempDir(), "native-seat.go")
	if err := os.WriteFile(source, []byte(nativeSeatProgram), 0o600); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-ldflags", "-X main.configBase64="+base64.RawStdEncoding.EncodeToString(raw), "-o", binary, source)
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build native seat %s: %v\n%s", binary, err, out)
	}
}

const nativeSeatProgram = `package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

var configBase64 string

type config struct {
	CallLog string
	Replies []struct{When, Text, File, Change string}
	PIDFile          string
	EnteredFile      string
	WaitForFile      string
	BriefFile        string
	ArtifactText     string
	ResponseText     string
	RawStdout        string
	SleepUntilKilled bool
	WorktreeFile     string
	WorktreeText     string
	CaptureLock      bool
	CommitMessage    string
}

func write(path, text string) {
	if path != "" {
		_ = os.WriteFile(path, []byte(text), 0o600)
	}
}

func main() {
	var cfg config
	raw, err := base64.RawStdEncoding.DecodeString(configBase64)
	if err != nil || json.Unmarshal(raw, &cfg) != nil {
		os.Exit(90)
	}
	args := os.Args[1:]
	if len(args) == 1 && args[0] == "--version" {
		fmt.Println("codex-cli 0.154.0")
		return
	}
	if len(args) == 2 && args[0] == "login" && args[1] == "status" {
		fmt.Println("Logged in using ChatGPT")
		return
	}
	write(cfg.PIDFile, strconv.Itoa(os.Getpid()))
	write(cfg.EnteredFile, "entered\n")
	if cfg.WaitForFile != "" {
		for i := 0; i < 4500; i++ {
			if _, err := os.Stat(cfg.WaitForFile); err == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
			if i == 4499 {
				os.Exit(91)
			}
		}
	}
	if cfg.SleepUntilKilled {
		for i := 0; i < 1500; i++ {
			time.Sleep(20 * time.Millisecond)
		}
		os.Exit(91)
	}
	if cfg.RawStdout != "" {
		fmt.Print(cfg.RawStdout)
		return
	}
	if len(args) == 0 {
		return
	}
	brief := args[len(args)-1]
	if brief == "-" {
		b, err := io.ReadAll(os.Stdin)
		if err != nil {
			os.Exit(92)
		}
		brief = string(b)
	}
	write(cfg.BriefFile, brief)
	matched := ""
	for _, rule := range cfg.Replies {
		if strings.Contains(brief, rule.When) {
			matched = rule.When
			cfg.ArtifactText, cfg.ResponseText = rule.Text, rule.Text
			cfg.WorktreeFile, cfg.WorktreeText = rule.File, rule.Change
			break
		}
	}
	if cfg.CallLog != "" {
		log, err := os.OpenFile(cfg.CallLog, os.O_CREATE|os.O_APPEND|os.O_WRONLY,0600)
		if err != nil { os.Exit(93) }
		diff,_:=os.ReadFile("attached/review.diff")
		dir,_:=os.Getwd()
		call:=map[string]string{"match":matched,"id":os.Getenv("PEER_PARENT_ENGAGEMENT_ID"),"limits":os.Getenv("PEER_CALLER_LIMITS"),"dir":dir,"diff":string(diff)}
		if err:=json.NewEncoder(log).Encode(call); err!=nil { os.Exit(94) }
		if err:=log.Close();err!=nil { os.Exit(95) }
	}
	if len(cfg.Replies)>0 && matched=="" {
		fmt.Fprintln(os.Stderr,"unrecognized fixture turn")
		os.Exit(96)
	}
	for _, line := range strings.Split(brief, "\n") {
		path := strings.TrimSpace(line)
		if strings.HasSuffix(path, ".result") && strings.HasPrefix(path, "/") {
			write(path, cfg.ArtifactText)
		}
	}
	if cfg.WorktreeFile != "" {
		branch, _ := exec.Command("git", "branch", "--show-current").Output()
		write(cfg.WorktreeFile, strings.ReplaceAll(cfg.WorktreeText, "$BRANCH", strings.TrimSpace(string(branch))))
		if cfg.CaptureLock {
			lock, err := exec.Command("git", "rev-parse", "--git-path", "index.lock").Output()
			if err != nil { os.Exit(97) }
			path := strings.TrimSpace(string(lock))
			write(path,"fixture lock")
			old := time.Now().Add(-time.Minute)
			if os.Chtimes(path,old,old)!=nil { os.Exit(98) }
		} else {
			_ = exec.Command("git", "add", "-A").Run()
			_ = exec.Command("git", "-c", "user.name=Fixture", "-c", "user.email=fixture@example.com", "commit", "-q", "-m", cfg.CommitMessage).Run()
		}
	}
	if cfg.ResponseText != "" {
		fmt.Println("{\"type\":\"thread.started\",\"thread_id\":\"fixture-thread\"}")
		fmt.Println("{\"type\":\"turn.started\"}")
		fmt.Printf("{\"type\":\"item.completed\",\"item\":{\"type\":\"agent_message\",\"text\":%q}}\n", cfg.ResponseText)
		fmt.Println("{\"type\":\"turn.completed\",\"usage\":{\"input_tokens\":10,\"cached_input_tokens\":0,\"output_tokens\":2,\"reasoning_output_tokens\":0}}")
	}
}
`

func waitForLeaseReleased(t *testing.T, registryRoot, id string) {
	t.Helper()
	leasePath := filepath.Join(registryRoot, id+".lease.json")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		stopped, err := supervisor.LoadWorkerStopped(registryRoot, id)
		if _, lease := os.Stat(leasePath); os.IsNotExist(lease) && err == nil && stopped != nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("worker lease %s never released, or its stop never recorded", leasePath)
}
