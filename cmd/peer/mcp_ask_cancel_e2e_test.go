//go:build unix

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
)

func TestMCPAskCancelStopsTheSeat(t *testing.T) {
	root := t.TempDir()
	t.Cleanup(func() {
		agyfreeze.SweepStale(root, "peer-seat-frozen-", func(int) bool { return false })
	})
	binary := filepath.Join(root, "peer")
	if out, err := exec.Command("go", "build", "-tags", "standins", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build actual CLI: %v %s", err, out)
	}
	bin := filepath.Join(root, "bin")
	if err := os.Mkdir(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(root, "seat.pid")
	buildNativeSeat(t, filepath.Join(bin, "codex"), nativeSeatConfig{
		PIDFile:          pidFile,
		SleepUntilKilled: true,
	})
	state := filepath.Join(root, "state")
	useVendorSandbox(t, filepath.Join(root, "config"))
	env := []string{"HOME=" + root, "PATH=" + bin + ":/usr/bin:/bin", "PEERROBOTS_DIR=" + state, "XDG_CONFIG_HOME=" + filepath.Join(root, "config"), "TMPDIR=" + root}

	cmd := exec.Command(binary, "mcp-serve")
	cmd.Dir = root
	cmd.Env = env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	lines := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 1<<20), 1<<20)
		for sc.Scan() {
			lines <- sc.Text()
		}
		close(lines)
	}()
	fmt.Fprintln(stdin, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"peer_ask","arguments":{"seat":"codex","request":"slow fixture","wait_seconds":60}}}`)

	var seatPid int
	deadline := time.Now().Add(20 * time.Second)
	for seatPid == 0 {
		if raw, err := os.ReadFile(pidFile); err == nil {
			seatPid, _ = strconv.Atoi(strings.TrimSpace(string(raw)))
		}
		if time.Now().After(deadline) {
			t.Fatal("the fake seat never started")
		}
		time.Sleep(20 * time.Millisecond)
	}

	cancelled := time.Now()
	fmt.Fprintln(stdin, `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1,"reason":"AbortError: user-cancel"}}`)
	status := func() map[string]interface{} {
		c := exec.Command(binary, "status", "--json", "--all")
		c.Dir, c.Env = root, env
		out, _ := c.Output()
		var report map[string]interface{}
		_ = json.Unmarshal(out, &report)
		return report
	}
	var row map[string]interface{}
	for {
		gone := syscall.Kill(seatPid, 0) != nil
		report := status()
		rows, _ := report["rows"].([]interface{})
		if len(rows) == 1 {
			row, _ = rows[0].(map[string]interface{})
		}
		if gone && row != nil && row["retire_reason"] == "cancelled" {
			break
		}
		if time.Since(cancelled) > 10*time.Second {
			t.Fatalf("10 s after the cancel: seat gone=%v, status row=%v", gone, row)
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Logf("cancel to seat stopped and status cancelled: %v", time.Since(cancelled).Round(time.Millisecond))

	fmt.Fprintln(stdin, `{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	_ = stdin.Close()
	var got []string
	for line := range lines {
		got = append(got, line)
	}
	_ = cmd.Wait()
	for _, line := range got {
		var m struct {
			ID json.RawMessage `json:"id"`
		}
		if json.Unmarshal([]byte(line), &m) == nil && string(m.ID) == "1" {
			t.Fatalf("the cancelled request was answered: %s", line)
		}
	}
	if len(got) != 1 {
		t.Fatalf("responses = %q, want only the ping", got)
	}
}
