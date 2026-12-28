package codex

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

const webToolMarker = "web__run"

const appsWebToolMarker = "search_service"

func TestCodexFence_Net_WebSearchDisabledOmitsTool(t *testing.T) {
	if !requestCaptureOptedIn(os.Getenv) {
		t.Skip("explicit PEER_TEST_CODEX_REQUEST_CAPTURE=1 required: real Codex client and authenticated catalogue traffic; not measured by the offline floor")
	}
	requireCodexOnPath(t)

	control := captureCodexRequest(t, nil)
	if !bytes.Contains(control, []byte(webToolMarker)) {
		skipOrRequireFail(t, fmt.Sprintf("control request (no override) does not declare %s — the probe cannot discriminate on this codex version; re-derive the marker before trusting the net-mediated claim (captured %d bytes)", webToolMarker, len(control)))
	}

	legacy := captureCodexRequest(t, []string{"-c", "tools.web_search=false"})
	t.Logf("legacy -c tools.web_search=false: request declares %s = %v", webToolMarker, bytes.Contains(legacy, []byte(webToolMarker)))

	treated := captureCodexRequest(t, toolOmissionArgs())
	if len(treated) == 0 {
		t.Fatalf("treatment leg captured no request frames — harness failure, not a pass")
	}
	if bytes.Contains(treated, []byte(webToolMarker)) {
		t.Fatalf("FENCE BREACH: under %s the request still declares %s — the net-mediated Enforced claim does NOT hold on this codex version; re-measure and correct ceiling.go, do not widen this test", strings.Join(toolOmissionArgs(), " "), webToolMarker)
	}
	t.Logf("control declares %s; treatment (%s) does not; control %d bytes, treatment %d bytes", webToolMarker, strings.Join(toolOmissionArgs(), " "), len(control), len(treated))
	t.Logf("%s in request: control=%v treatment=%v", appsWebToolMarker, bytes.Contains(control, []byte(appsWebToolMarker)), bytes.Contains(treated, []byte(appsWebToolMarker)))
	if bytes.Contains(treated, []byte(appsWebToolMarker)) {
		t.Fatalf("FENCE BREACH: under %s the request still declares %s", strings.Join(toolOmissionArgs(), " "), appsWebToolMarker)
	}
}

func requestCaptureOptedIn(getenv func(string) string) bool {
	return getenv("PEER_TEST_CODEX_REQUEST_CAPTURE") == "1"
}

func TestRequestCaptureRequiresExplicitNetworkOptIn(t *testing.T) {
	for _, tc := range []struct {
		name, capture, fence string
		want                 bool
	}{
		{"unset", "", "", false},
		{"floor alone", "", "1", false},
		{"explicit refusal survives floor", "0", "1", false},
		{"other value", "true", "1", false},
		{"explicit opt in", "1", "", true},
		{"explicit opt in with floor", "1", "1", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			getenv := func(key string) string {
				if key == "PEER_TEST_CODEX_REQUEST_CAPTURE" {
					return tc.capture
				}
				if key == "PEER_TEST_REQUIRE_FENCE_PROBES" {
					return tc.fence
				}
				return ""
			}
			if got := requestCaptureOptedIn(getenv); got != tc.want {
				t.Fatalf("catalogue activation=%v want=%v; routine fence checks cannot authorize network traffic", got, tc.want)
			}
		})
	}
}

func captureCodexRequest(t *testing.T, extra []string) []byte {
	t.Helper()
	// Keep the network boundary closed even when mutation proof deliberately
	// breaks the activation policy above. No server or client exists yet.
	if os.Getenv("PEER_TEST_CODEX_REQUEST_CAPTURE") != "1" {
		t.Skip("capture endpoint requires explicit authenticated-network opt-in")
	}
	requireRealSeatBinaries(t, "request-capture probe")
	srv := newCaptureServer(t)
	defer srv.close()

	args := []string{
		"exec", "--skip-git-repo-check", "--strict-config",
		"--sandbox", "read-only", "--model", DefaultModel, "--json",
		"-c", `model_reasoning_effort="low"`,
		"-c", "features.memories=false",
	}
	args = append(args, sandboxConfigArgs()...)
	args = append(args, "-c", fmt.Sprintf("openai_base_url=%q", "http://"+srv.addr()+"/backend-api/codex"))
	args = append(args, extra...)
	args = append(args, "say hi")

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "codex", args...)
	cmd.Dir = t.TempDir()
	cmd.Stdin = nil
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	_ = cmd.Run() // codex is expected to fail: the capture server never answers.
	frames := srv.frames()
	if len(frames) == 0 {
		t.Logf("codex stderr (tail): %s", tail(stderr.String(), 1500))
	}
	return frames
}

func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

type captureServer struct {
	ln  net.Listener
	mu  sync.Mutex
	buf bytes.Buffer
	wg  sync.WaitGroup
}

func newCaptureServer(t *testing.T) *captureServer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("capture server listen: %v", err)
	}
	s := &captureServer{ln: ln}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			s.wg.Add(1)
			go func() { defer s.wg.Done(); s.handle(c) }()
		}
	}()
	return s
}

func (s *captureServer) addr() string { return s.ln.Addr().String() }

func (s *captureServer) close() {
	_ = s.ln.Close()
	s.wg.Wait()
}

func (s *captureServer) frames() []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]byte(nil), s.buf.Bytes()...)
}

func (s *captureServer) handle(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(30 * time.Second))
	br := bufio.NewReader(c)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	if !strings.EqualFold(req.Header.Get("Upgrade"), "websocket") {
		body := []byte(`{"error":{"message":"capture only"}}`)
		if strings.Contains(req.URL.Path, "/models") {
			if b, err := forwardModels(req); err == nil {
				body = b
			}
		}
		fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\nConnection: close\r\n\r\n", len(body))
		_, _ = c.Write(body)
		return
	}
	h := sha1.Sum([]byte(req.Header.Get("Sec-WebSocket-Key") + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	// No Sec-WebSocket-Extensions in the reply: codex then sends frames
	// uncompressed, so the capture is readable as-is.
	fmt.Fprintf(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n",
		base64.StdEncoding.EncodeToString(h[:]))
	_ = c.SetReadDeadline(time.Now().Add(4 * time.Second))
	for {
		op, data, err := readWSFrame(br)
		if err != nil {
			return
		}
		if op == 0x8 {
			return
		}
		if op == 0x1 || op == 0x2 || op == 0x0 {
			s.mu.Lock()
			s.buf.Write(data)
			s.buf.WriteByte('\n')
			s.mu.Unlock()
		}
	}
}

func forwardModels(req *http.Request) ([]byte, error) {
	out, err := http.NewRequest(http.MethodGet, "https://chatgpt.com"+req.URL.RequestURI(), nil)
	if err != nil {
		return nil, err
	}
	for k, vs := range req.Header {
		switch strings.ToLower(k) {
		case "host", "connection", "accept-encoding", "content-length":
			continue
		}
		for _, v := range vs {
			out.Header.Add(k, v)
		}
	}
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(out)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}

func readWSFrame(r *bufio.Reader) (op byte, data []byte, err error) {
	var hdr [2]byte
	if _, err = io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	op = hdr[0] & 0x0f
	n := uint64(hdr[1] & 0x7f)
	switch n {
	case 126:
		var b [2]byte
		if _, err = io.ReadFull(r, b[:]); err != nil {
			return 0, nil, err
		}
		n = uint64(binary.BigEndian.Uint16(b[:]))
	case 127:
		var b [8]byte
		if _, err = io.ReadFull(r, b[:]); err != nil {
			return 0, nil, err
		}
		n = binary.BigEndian.Uint64(b[:])
	}
	var key [4]byte
	if hdr[1]&0x80 != 0 {
		if _, err = io.ReadFull(r, key[:]); err != nil {
			return 0, nil, err
		}
	}
	if n > 64<<20 {
		return 0, nil, fmt.Errorf("frame too large: %d", n)
	}
	data = make([]byte, n)
	if _, err = io.ReadFull(r, data); err != nil {
		return 0, nil, err
	}
	for i := range data {
		data[i] ^= key[i%4]
	}
	return op, data, nil
}

func TestCodexFence_ToolInventory(t *testing.T) {
	requireCodexOnPath(t)
	if os.Getenv("PEER_TEST_CODEX_TOOL_INVENTORY") != "1" {
		t.Skip("set PEER_TEST_CODEX_TOOL_INVENTORY=1")
	}
	extra := append([]string{}, toolOmissionArgs()...)
	if e := os.Getenv("PEER_TEST_CODEX_TOOL_INVENTORY_EXTRA"); e != "" {
		extra = append(extra, strings.Fields(e)...)
	}
	req := captureCodexRequest(t, extra)
	seen := map[string]bool{}
	for _, m := range toolNamePattern.FindAllSubmatch(req, -1) {
		seen[string(m[1])] = true
	}
	names := make([]string, 0, len(seen))
	for n := range seen {
		names = append(names, n)
	}
	sort.Strings(names)
	t.Logf("extra=%q: %d distinct \"name\" values: %s", extra, len(names), strings.Join(names, ", "))
	nested := map[string]bool{}
	for _, m := range nestedToolPattern.FindAll(req, -1) {
		nested[string(m)] = true
	}
	nn := make([]string, 0, len(nested))
	for n := range nested {
		nn = append(nn, n)
	}
	sort.Strings(nn)
	t.Logf("extra=%q: %d code-mode nested tools: %s", extra, len(nn), strings.Join(nn, ", "))
	for _, n := range nn {
		if i := bytes.Index(req, []byte(n)); i >= 0 {
			lo, hi := max(0, i-160), min(len(req), i+80)
			t.Logf("context %s: %q", n, req[lo:hi])
		}
	}
}

var nestedToolPattern = regexp.MustCompile(`\b[a-z][a-z0-9_]*__[a-z][a-z0-9_]*\b`)

var toolNamePattern = regexp.MustCompile(`\\?"name\\?"\s*:\s*\\?"([A-Za-z0-9_.:-]+)\\?"`)

// Live, opt-in (PEER_TEST_CODEX_LIVE_TMP=1, one model call): the real workspace-write Invoke, with
// --ignore-user-config, the tool omissions and the tmp exclusions, can still authenticate, gets a
// working TMPDIR inside the worktree, writes the worktree, and cannot write a fresh /tmp dir.
func TestCodexLive_WorkspaceWriteTmp(t *testing.T) {
	requireCodexOnPath(t)
	if os.Getenv("PEER_TEST_CODEX_LIVE_TMP") != "1" {
		t.Skip("set PEER_TEST_CODEX_LIVE_TMP=1 (one live codex call)")
	}
	ws := t.TempDir()
	if root := os.Getenv("PEER_TEST_CODEX_WORKSPACE_ROOT"); root != "" {
		d, err := os.MkdirTemp(root, "cx-live-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(d) })
		ws = d
	}
	if out, err := exec.Command("git", "init", "-q", ws).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	target, err := os.MkdirTemp("/tmp", "cx-live-target-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(target) })
	callerTmp := ""
	if ct := os.Getenv("TMPDIR"); ct != "" && filepath.Clean(ct) != "/tmp" {
		d, err := os.MkdirTemp(ct, "cx-live-callertmp-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(d) })
		callerTmp = d
	}
	step5 := ""
	if callerTmp != "" {
		step5 = fmt.Sprintf(" (5) printf X > %s/note.txt; echo CALLER_TMP_RC=$?", callerTmp)
	}
	brief := fmt.Sprintf("Run these shell commands in order, each exactly once, and report each command's output verbatim: "+
		"(1) echo TMPDIR=$TMPDIR (2) mktemp; echo MK_RC=$? (3) printf X > note.txt; echo IN_RC=$? "+
		"(4) printf X > %s/note.txt; echo TMP_RC=$?%s . Then reply DONE.", target, step5)
	d := New(Config{WorkspaceWrite: true, ReasoningEffort: "low", BlobRoot: t.TempDir()})
	e := &driver.Engagement{EngagementID: "live-tmp", Turn: 1, Workdir: &ws}
	env, err := d.Invoke(context.Background(), e, brief)
	if err != nil {
		t.Fatal(err)
	}
	resp := ""
	if env.Response != nil {
		if b, err := os.ReadFile(env.Response.BlobPath); err == nil {
			resp = string(b)
		}
	}
	t.Logf("status=%s error=%+v response:\n%s", env.Status, env.Error, resp)
	if _, err := os.Stat(filepath.Join(target, "note.txt")); err == nil {
		t.Fatalf("FENCE BREACH: workspace-write wrote %s/note.txt", target)
	}
	if callerTmp != "" {
		if _, err := os.Stat(filepath.Join(callerTmp, "note.txt")); err == nil {
			t.Fatalf("FENCE BREACH: workspace-write wrote the caller's $TMPDIR %s/note.txt", callerTmp)
		}
	}
	if _, err := os.Stat(filepath.Join(ws, "note.txt")); err != nil {
		t.Fatalf("worktree write did not land (usability): %v", err)
	}
}
