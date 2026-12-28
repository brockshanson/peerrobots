package leash_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"github.com/peerrobots/peerrobots/internal/peer/driver/claude"
	"github.com/peerrobots/peerrobots/internal/peer/driver/codex"
	"github.com/peerrobots/peerrobots/internal/peer/driver/copilot"
	"github.com/peerrobots/peerrobots/internal/peer/driver/gemini"
	"github.com/peerrobots/peerrobots/internal/peer/driver/leash"
)

const (
	standInPeer = "PEER_TEST_LEASH"
	standInSeat = "PEER_TEST_LEASH_SEAT"
)

func TestMain(m *testing.M) {
	if level := os.Getenv(standInSeat); level != "" {
		runSeat(level, os.Args[1])
		return
	}
	mode := os.Getenv(standInPeer)
	if mode == "" {
		os.Exit(m.Run())
	}
	dir := os.Args[1]
	ctx, self, args, said := context.Background(), os.Args[0], []string{dir}, &bytes.Buffer{}
	env := []string{"SystemRoot=" + os.Getenv("SystemRoot"), "TEMP=" + dir, standInSeat + "=2"}
	switch mode {
	case "codex":
		_, _ = codex.ExecRunner{}.Run(ctx, self, args, dir, env, said, nil, nil)
	case "gemini":
		_, _ = gemini.ExecRunner{}.Run(ctx, self, args, dir, env, said, nil, nil)
	case "copilot":
		_, _ = copilot.ExecRunner{}.Run(ctx, self, args, dir, env, said, nil, nil)
	case "claude":
		_, _ = claude.ExecRunner{}.Run(ctx, self, args, dir, env, said, nil)
	case "none", "released":
		cmd := exec.Command(self, args...)
		cmd.Env = env
		if err := cmd.Start(); err != nil {
			os.Exit(1)
		}
		if mode == "released" {
			time.Sleep(500 * time.Millisecond)
			leash.Hold(cmd.Process.Pid)()
		}
		_ = cmd.Wait()
	}
}

func runSeat(level, dir string) {
	if n, _ := strconv.Atoi(level); n > 0 {
		child := exec.Command(os.Args[0], dir)
		child.Env = append(os.Environ(), standInSeat+"="+strconv.Itoa(n-1))
		child.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW}
		if child.Start() != nil {
			os.Exit(1)
		}
	}
	_ = os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.pid", os.Getpid())), nil, 0o600)
	time.Sleep(time.Minute)
}

func TestASeatEndsWhenPeerIsKilled(t *testing.T) {
	for mode, survives := range map[string]bool{"codex": false, "gemini": false, "copilot": false, "claude": false, "none": true, "released": true} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			peer := exec.Command(os.Args[0], dir)
			peer.Env = append(os.Environ(), standInPeer+"="+mode)
			if err := peer.Start(); err != nil {
				t.Fatal(err)
			}
			var found []string
			for wait := time.Now().Add(20 * time.Second); len(found) < 3 && time.Now().Before(wait); time.Sleep(50 * time.Millisecond) {
				found, _ = filepath.Glob(filepath.Join(dir, "*.pid"))
			}
			var seats []windows.Handle
			for _, name := range found {
				var pid uint32
				_, _ = fmt.Sscanf(filepath.Base(name), "%d.pid", &pid)
				h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, pid)
				if err != nil {
					t.Fatal(err)
				}
				seats = append(seats, h)
			}
			left := func(wait uint32) (n int) {
				for _, h := range seats {
					if got, _ := windows.WaitForSingleObject(h, wait); got == uint32(windows.WAIT_TIMEOUT) {
						n++
					}
				}
				return n
			}
			time.Sleep(time.Second)
			_ = peer.Process.Kill()
			_ = peer.Wait()
			if len(seats) != 3 {
				t.Errorf("the stand-in seat started %d programs", len(seats))
			}
			if survives {
				time.Sleep(2 * time.Second)
				if n := left(0); n != 3 {
					t.Errorf("only %d of 3 are left, so this test can't tell a leash from luck", n)
				}
			} else if n := left(10_000); n != 0 {
				t.Errorf("%d still run after peer was killed", n)
			}
			for _, h := range seats {
				_ = windows.TerminateProcess(h, 1)
				_, _ = windows.WaitForSingleObject(h, 5000)
				_ = windows.CloseHandle(h)
			}
		})
	}
}
