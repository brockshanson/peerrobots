//go:build unix

package leash_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver/claude"
	"github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	"github.com/peerrobots/peerrobots/internal/peer/driver/copilot"
	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/driver/leash"
)

const standInPeer = "PEER_TEST_LEASH"

const seat = `set -m
sleep 300 & echo $! >> "$1/pids"
sh -c 'set -m; sleep 300 & echo $! >> "$1/pids"; wait' sh "$1" &
echo $$ >> "$1/pids"
wait`

func TestMain(m *testing.M) {
	mode := os.Getenv(standInPeer)
	if mode == "" {
		os.Exit(m.Run())
	}
	dir := os.Args[1]
	ctx, args, env, said := context.Background(), []string{"-c", seat, "sh", dir}, []string{"PATH=/usr/bin:/bin"}, &bytes.Buffer{}
	switch mode {
	case "codex":
		_, _ = codex.ExecRunner{}.Run(ctx, "/bin/sh", args, dir, env, said, nil, nil)
	case "gemini":
		_, _ = gemini.ExecRunner{}.Run(ctx, "/bin/sh", args, dir, env, said, nil, nil)
	case "copilot":
		_, _ = copilot.ExecRunner{}.Run(ctx, "/bin/sh", args, dir, env, said, nil, nil)
	case "claude":
		_, _ = claude.ExecRunner{}.Run(ctx, "/bin/sh", args, dir, env, said, nil)
	case "none", "released":
		cmd := exec.Command("/bin/sh", args...)
		if err := cmd.Start(); err != nil {
			os.Exit(1)
		}
		if mode == "released" {
			leash.Hold(cmd.Process.Pid)()
		}
		_ = cmd.Wait()
	}
}

func alive(pids []int) (left []int) {
	for _, pid := range pids {
		if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
			left = append(left, pid)
		}
	}
	return left
}

func TestASeatEndsWhenPeerIsKilled(t *testing.T) {
	for mode, survives := range map[string]bool{"codex": false, "gemini": false, "copilot": false, "claude": false, "none": true, "released": true} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			peer := exec.Command(os.Args[0], dir)
			peer.Env = append(os.Environ(), standInPeer+"="+mode)
			if err := peer.Start(); err != nil {
				t.Fatal(err)
			}
			var pids []int
			for wait := time.Now().Add(20 * time.Second); len(pids) < 3 && time.Now().Before(wait); time.Sleep(20 * time.Millisecond) {
				raw, _ := os.ReadFile(filepath.Join(dir, "pids"))
				pids = nil
				for _, field := range strings.Fields(string(raw)) {
					pid, _ := strconv.Atoi(field)
					pids = append(pids, pid)
				}
			}
			t.Cleanup(func() {
				for _, pid := range alive(pids) {
					_ = syscall.Kill(pid, syscall.SIGKILL)
				}
			})
			time.Sleep(300 * time.Millisecond)
			_ = peer.Process.Kill()
			_ = peer.Wait()
			if len(pids) != 3 {
				t.Fatalf("the stand-in seat started %d programs", len(pids))
			}
			if survives {
				time.Sleep(2 * time.Second)
				if left := alive(pids); len(left) != 3 {
					t.Errorf("only %v of %v are left, so this test can't tell a leash from luck", left, pids)
				}
				return
			}
			left := pids
			for wait := time.Now().Add(10 * time.Second); len(left) > 0 && time.Now().Before(wait); time.Sleep(20 * time.Millisecond) {
				left = alive(pids)
			}
			if len(left) > 0 {
				t.Errorf("%v still run after peer was killed", left)
			}
		})
	}
}
