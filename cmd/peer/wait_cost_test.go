package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/mcpserver"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/status"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
)

type waitCostCounters struct {
	materializations atomic.Int64
	wakeups          atomic.Int64
	bytesScanned     atomic.Int64
	cliCalls         atomic.Int64
	statusCalls      atomic.Int64
}

type waitCLIExitError struct {
	code int
}

func (e waitCLIExitError) Error() string { return fmt.Sprintf("exit %d", e.code) }
func (e waitCLIExitError) ExitCode() int { return e.code }

func setupQuietCallFixture(t testing.TB, id string, extraEventBytes int) (registryRoot, logDir string, eventLogBytes int64) {
	t.Helper()
	root := t.TempDir()
	registryRoot = filepath.Join(root, "registry")
	logDir = filepath.Join(root, "events")

	row := statusTestRow(id, registry.StateInvoking)
	if err := registry.Create(registryRoot, row); err != nil {
		t.Fatalf("create row: %v", err)
	}
	host, err := os.Hostname()
	if err != nil {
		host = "unknown"
	}
	lease := supervisor.Lease{
		LeaseSchemaVersion: supervisor.LeaseSchemaVersion,
		EngagementID:       id,
		Pid:                os.Getpid(),
		Host:               host,
		ClockSource:        "wall",
		RenewedAt:          time.Now().UTC().Format(time.RFC3339),
		LeaseExpiresAt:     time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
		LeaseTTLSeconds:    3600,
		RenewalCount:       0,
	}
	leaseData, err := json.Marshal(lease)
	if err != nil {
		t.Fatalf("marshal lease: %v", err)
	}
	if err := os.WriteFile(filepath.Join(registryRoot, id+".lease.json"), leaseData, 0o644); err != nil {
		t.Fatalf("write lease: %v", err)
	}

	if err := os.MkdirAll(logDir, 0o755); err != nil {
		t.Fatalf("mkdir logDir: %v", err)
	}
	var logBuf bytes.Buffer
	now := time.Now().UTC().Format(time.RFC3339)
	fmt.Fprintf(&logBuf, `{"engagement_id":%q,"event_type":"engagement_created","timestamp":%q,"writer_id":"w1","sequence_number":1,"data":{"seat":"codex"}}`+"\n", id, now)
	fmt.Fprintf(&logBuf, `{"engagement_id":%q,"event_type":"engagement_started","timestamp":%q,"writer_id":"w1","sequence_number":2,"data":{"seat":"codex"}}`+"\n", id, now)
	fmt.Fprintf(&logBuf, `{"engagement_id":%q,"event_type":"turn_started","timestamp":%q,"writer_id":"w1","sequence_number":3,"data":{"turn":1}}`+"\n", id, now)
	for logBuf.Len() < extraEventBytes {
		fmt.Fprintf(&logBuf, `{"engagement_id":"eng_prior_history","event_type":"turn_completed","timestamp":%q,"writer_id":"w0","sequence_number":1,"data":{"turn":1}}`+"\n", now)
	}
	eventsPath := filepath.Join(logDir, "events.jsonl")
	if err := os.WriteFile(eventsPath, logBuf.Bytes(), 0o644); err != nil {
		t.Fatalf("write events.jsonl: %v", err)
	}
	info, err := os.Stat(eventsPath)
	if err != nil {
		t.Fatalf("stat events.jsonl: %v", err)
	}
	return registryRoot, logDir, info.Size()
}

func withCountedWaitStatus(t testing.TB, eventsPath string, c *waitCostCounters) {
	t.Helper()
	origStatus := queryWaitStatus
	origReadiness := queryWaitReadiness
	t.Cleanup(func() {
		queryWaitStatus = origStatus
		queryWaitReadiness = origReadiness
	})
	queryWaitReadiness = func(opts status.Options) (status.Snapshot, error) {
		c.wakeups.Add(1)
		return origReadiness(opts)
	}
	queryWaitStatus = func(opts status.Options) (*status.Report, error) {
		c.materializations.Add(1)
		if info, err := os.Stat(eventsPath); err == nil {
			c.bytesScanned.Add(info.Size())
		}
		return origStatus(opts)
	}
}

func testStdioFiles(t testing.TB) (*os.File, *os.File) {
	t.Helper()
	dir := t.TempDir()
	out, err := os.Create(filepath.Join(dir, "stdout"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { out.Close() })
	errf, err := os.Create(filepath.Join(dir, "stderr"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { errf.Close() })
	return out, errf
}

func runQuietMCPWaitSeconds(t testing.TB, id, eventsPath string, waitSeconds int, withProgress bool, c *waitCostCounters) {
	t.Helper()
	var req string
	if withProgress {
		req = fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"_meta":{"progressToken":"tok-1"},"name":"peer_ask","arguments":{"seat":"codex","request":"quiet","wait_seconds":%d}}}`, waitSeconds)
	} else {
		req = fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seat":"codex","request":"quiet","wait_seconds":%d}}}`, waitSeconds)
	}
	var mcpOut, mcpErr bytes.Buffer
	srv := mcpserver.New(mcpserver.Config{
		Stdin:  strings.NewReader(req + "\n"),
		Stdout: &mcpOut,
		Stderr: &mcpErr,
		RunCLI: func(ctx context.Context, args []string) ([]byte, []byte, error) {
			c.cliCalls.Add(1)
			if len(args) == 0 {
				return nil, nil, fmt.Errorf("empty cli args")
			}
			switch args[0] {
			case "ask":
				return []byte(fmt.Sprintf(`{"engagement_id":%q}`, id)), nil, nil
			case "result":
				stdout, stderr := testStdioFiles(t)
				code := runResult(args[1:], stdout, stderr)
				outBytes, _ := os.ReadFile(stdout.Name())
				errBytes, _ := os.ReadFile(stderr.Name())
				if code != 0 {
					return outBytes, errBytes, waitCLIExitError{code: code}
				}
				return outBytes, errBytes, nil
			case "wait":
				stdout, stderr := testStdioFiles(t)
				code := runWait(args[1:], stdout, stderr)
				outBytes, _ := os.ReadFile(stdout.Name())
				errBytes, _ := os.ReadFile(stderr.Name())
				if code != 0 {
					return outBytes, errBytes, waitCLIExitError{code: code}
				}
				return outBytes, errBytes, nil
			case "status":
				c.statusCalls.Add(1)
				c.materializations.Add(1)
				if info, err := os.Stat(eventsPath); err == nil {
					c.bytesScanned.Add(info.Size())
				}
				stdout, stderr := testStdioFiles(t)
				code := runStatus(args[1:], stdout, stderr)
				outBytes, _ := os.ReadFile(stdout.Name())
				errBytes, _ := os.ReadFile(stderr.Name())
				if code != 0 {
					return outBytes, errBytes, waitCLIExitError{code: code}
				}
				return outBytes, errBytes, nil
			default:
				return nil, nil, fmt.Errorf("unexpected cli verb %q", args[0])
			}
		},
	})
	if err := srv.Run(context.Background()); err != nil {
		t.Fatalf("mcpserver.Run: %v (stderr=%s)", err, mcpErr.String())
	}
}

func TestWaitPathsCost_QuietCall(t *testing.T) {
	const id = "eng_wait_cost_quiet"
	registryRoot, logDir, logBytes := setupQuietCallFixture(t, id, 0)
	eventsPath := filepath.Join(logDir, "events.jsonl")
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEERROBOTS_LOG_DIR", logDir)

	{
		var c waitCostCounters
		withCountedWaitStatus(t, eventsPath, &c)
		stdout, stderr := testStdioFiles(t)
		code := runWait([]string{id, "--timeout", "500ms"}, stdout, stderr)
		if code != exitWaitTimeout {
			t.Fatalf("peer wait exit=%d, want %d", code, exitWaitTimeout)
		}
		mats := c.materializations.Load()
		wakes := c.wakeups.Load()
		scanned := c.bytesScanned.Load()
		t.Logf("peer wait (500ms): wakeups=%d materializations=%d bytes_scanned=%d (log=%dB)", wakes, mats, scanned, logBytes)
		if mats != 1 {
			t.Fatalf("peer wait 500ms materializations=%d, want one deadline report", mats)
		}
		if wakes < 5 || wakes > 15 {
			t.Fatalf("peer wait 500ms wakeups=%d, want [5,15] at 50ms poll cadence", wakes)
		}
		if scanned != mats*logBytes {
			t.Fatalf("peer wait bytes_scanned=%d, want %d (mats*logBytes)", scanned, mats*logBytes)
		}
	}

	{
		var c waitCostCounters
		withCountedWaitStatus(t, eventsPath, &c)
		stdout, stderr := testStdioFiles(t)
		code := runResult([]string{id, "--wait", "500ms"}, stdout, stderr)
		if code != exitWaitTimeout {
			t.Fatalf("peer result --wait exit=%d, want %d", code, exitWaitTimeout)
		}
		mats := c.materializations.Load()
		wakes := c.wakeups.Load()
		scanned := c.bytesScanned.Load()
		t.Logf("peer result --wait (500ms): wakeups=%d materializations=%d bytes_scanned=%d (log=%dB)", wakes, mats, scanned, logBytes)
		if mats != 1 {
			t.Fatalf("peer result --wait 500ms materializations=%d, want one deadline report", mats)
		}
		if wakes < 5 || wakes > 15 {
			t.Fatalf("peer result --wait 500ms wakeups=%d, want [5,15] at 50ms poll cadence", wakes)
		}
		if scanned != mats*logBytes {
			t.Fatalf("peer result --wait bytes_scanned=%d, want %d (mats*logBytes)", scanned, mats*logBytes)
		}
	}

	{
		var c waitCostCounters
		withCountedWaitStatus(t, eventsPath, &c)
		runQuietMCPWaitSeconds(t, id, eventsPath, 1, false, &c)
		mats := c.materializations.Load()
		wakes := c.wakeups.Load()
		scanned := c.bytesScanned.Load()
		t.Logf("mcp peer_ask (wait_seconds=1, no progress): cli_calls=%d wakeups=%d materializations=%d bytes_scanned=%d",
			c.cliCalls.Load(), wakes, mats, scanned)
		if mats != 1 {
			t.Fatalf("mcp peer_ask 1s materializations=%d, want one deadline report", mats)
		}
		if wakes < 10 || wakes > 25 {
			t.Fatalf("mcp peer_ask wakeups=%d, want [10,25] at 50ms poll cadence", wakes)
		}
		if scanned != mats*logBytes {
			t.Fatalf("mcp peer_ask bytes_scanned=%d, want %d (mats*logBytes)", scanned, mats*logBytes)
		}
		if c.cliCalls.Load() != 2 {
			t.Fatalf("mcp peer_ask cli_calls=%d, want 2 (ask --detach + result --wait)", c.cliCalls.Load())
		}
	}
}

func TestQuietWaitProgressHasBoundedStatusReads(t *testing.T) {
	const id = "eng_wait_cost_progress"
	registryRoot, logDir, logBytes := setupQuietCallFixture(t, id, 0)
	eventsPath := filepath.Join(logDir, "events.jsonl")
	t.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	t.Setenv("PEERROBOTS_LOG_DIR", logDir)
	var c waitCostCounters
	withCountedWaitStatus(t, eventsPath, &c)
	runQuietMCPWaitSeconds(t, id, eventsPath, 11, true, &c)
	mats, wakes, scans, calls := c.materializations.Load(), c.wakeups.Load(), c.bytesScanned.Load(), c.statusCalls.Load()
	t.Logf("11s with progress: %d wakeups, %d reports including %d progress reads, %d estimated bytes", wakes, mats, calls, scans)
	if calls != 1 || c.cliCalls.Load() != 3 || mats != calls+1 || scans != mats*logBytes || wakes < 2 || wakes > 225 {
		t.Fatalf("unexpected progress cost: %d wakeups, %d reports, %d progress reads, %d bytes", wakes, mats, calls, scans)
	}
}

func BenchmarkWaitPathsCost_Quiet45s(b *testing.B) {
	const id = "eng_wait_cost_45s"
	registryRoot, logDir, logBytes := setupQuietCallFixture(b, id, 0)
	eventsPath := filepath.Join(logDir, "events.jsonl")
	b.Setenv("PEER_REGISTRY_ROOT", registryRoot)
	b.Setenv("PEERROBOTS_LOG_DIR", logDir)

	b.Run("CLI_peer_wait_45s", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			var c waitCostCounters
			withCountedWaitStatus(b, eventsPath, &c)
			stdout, stderr := testStdioFiles(b)
			start := time.Now()
			code := runWait([]string{id, "--timeout", "45s"}, stdout, stderr)
			elapsed := time.Since(start)
			if code != exitWaitTimeout {
				b.Fatalf("peer wait exit=%d, want %d", code, exitWaitTimeout)
			}
			b.ReportMetric(float64(c.materializations.Load()), "materializations")
			b.ReportMetric(float64(c.wakeups.Load()), "wakeups")
			b.ReportMetric(float64(c.bytesScanned.Load()), "bytes_scanned")
			b.ReportMetric(float64(logBytes), "log_bytes")
			b.ReportMetric(float64(elapsed.Milliseconds()), "elapsed_ms")
		}
	})

	b.Run("CLI_peer_result_wait_45s", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			var c waitCostCounters
			withCountedWaitStatus(b, eventsPath, &c)
			stdout, stderr := testStdioFiles(b)
			start := time.Now()
			code := runResult([]string{id, "--wait", "45s"}, stdout, stderr)
			elapsed := time.Since(start)
			if code != exitWaitTimeout {
				b.Fatalf("peer result --wait exit=%d, want %d", code, exitWaitTimeout)
			}
			b.ReportMetric(float64(c.materializations.Load()), "materializations")
			b.ReportMetric(float64(c.wakeups.Load()), "wakeups")
			b.ReportMetric(float64(c.bytesScanned.Load()), "bytes_scanned")
			b.ReportMetric(float64(logBytes), "log_bytes")
			b.ReportMetric(float64(elapsed.Milliseconds()), "elapsed_ms")
		}
	})

	b.Run("MCP_peer_ask_wait_seconds_45_no_progress", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			var c waitCostCounters
			withCountedWaitStatus(b, eventsPath, &c)
			start := time.Now()
			runQuietMCPWaitSeconds(b, id, eventsPath, 45, false, &c)
			elapsed := time.Since(start)
			b.ReportMetric(float64(c.materializations.Load()), "materializations")
			b.ReportMetric(float64(c.wakeups.Load()), "wakeups")
			b.ReportMetric(float64(c.bytesScanned.Load()), "bytes_scanned")
			b.ReportMetric(float64(c.cliCalls.Load()), "cli_calls")
			b.ReportMetric(float64(elapsed.Milliseconds()), "elapsed_ms")
		}
	})

	b.Run("MCP_peer_ask_wait_seconds_45_with_progress", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			var c waitCostCounters
			withCountedWaitStatus(b, eventsPath, &c)
			start := time.Now()
			runQuietMCPWaitSeconds(b, id, eventsPath, 45, true, &c)
			elapsed := time.Since(start)
			b.ReportMetric(float64(c.materializations.Load()), "materializations")
			b.ReportMetric(float64(c.wakeups.Load()+c.statusCalls.Load()), "wakeups")
			b.ReportMetric(float64(c.bytesScanned.Load()), "bytes_scanned")
			b.ReportMetric(float64(c.cliCalls.Load()), "cli_calls")
			b.ReportMetric(float64(c.statusCalls.Load()), "progress_status_calls")
			b.ReportMetric(float64(elapsed.Milliseconds()), "elapsed_ms")
		}
	})
}
