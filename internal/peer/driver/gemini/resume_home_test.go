//go:build !windows

package gemini

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/shelltext"
)

var homeKeepingAgy = `#!/bin/sh
if [ "$1" = "--version" ]; then echo '` + hostAgyPin + `'; exit 0; fi
dir="$HOME/.gemini/antigravity-cli/conversations"
if [ "$1" = "--conversation" ] && [ ! -f "$dir/$2.db" ]; then
  echo '{"conversation_id":"","status":"ERROR","error":"conversation \"'"$2"'\" not found"}'
  exit 1
fi
/bin/mkdir -p "$dir" && echo turn >> "$dir/conv-1.db" || exit 9
echo '{"conversation_id":"conv-1","status":"SUCCESS","response":"turns '"$(/usr/bin/grep -c turn "$dir/conv-1.db")"'"}'
`

func TestSecondTurnFindsTheFirst(t *testing.T) {
	for _, write := range []bool{false, true} {
		resetAgyVersionCache(t)
		isolateAgyLookup(t)
		bin := filepath.Join(t.TempDir(), "agy")
		if err := os.WriteFile(bin, []byte(homeKeepingAgy), 0o755); err != nil {
			t.Fatal(err)
		}
		workdir := t.TempDir()
		d := agyTestDriver(t, map[string]string{agyBinEnv: bin})
		d.cfg.WorkspaceWrite, d.cfg.AddDir, d.cfg.SessionRoot = write, workdir, filepath.Join(t.TempDir(), "sessions")
		e := testEngagement()
		e.Workdir = &workdir
		first, err := d.Invoke(context.Background(), e, "one")
		if err != nil || first.Status != envelope.StatusSuccess {
			t.Fatalf("write=%t first turn: %+v %v", write, first.Error, err)
		}
		e.Turn, e.Continuation = 2, &driver.EngagementContinuation{Kind: first.Continuation.Kind, ID: first.Continuation.ID}
		second, err := d.Resume(context.Background(), e, "two")
		if err != nil {
			t.Fatal(err)
		}
		if second.Status != envelope.StatusSuccess {
			t.Fatalf("write=%t second turn: %+v", write, second.Error)
		}
		e.Turn = 3
		third, err := d.Resume(context.Background(), e, "three")
		if err != nil || third.Status != envelope.StatusSuccess {
			t.Fatalf("write=%t third turn: %+v %v", write, third.Error, err)
		}
		if got, err := os.ReadFile(third.Response.BlobPath); err != nil || string(got) != "turns 3" {
			t.Fatalf("write=%t third turn saw %q, want all three turns: %v", write, got, err)
		}
		other := *e
		other.EngagementID = "eng_other"
		stranger, err := d.Resume(context.Background(), &other, "mine?")
		if err != nil || stranger.Error == nil || stranger.Error.Code != "session_not_kept" || !stranger.Error.ProviderNotStarted {
			t.Fatalf("write=%t: another engagement reached this conversation: %+v %v", write, stranger, err)
		}
	}
}

func spendFollowUpCall(t *testing.T, label string) {
	t.Helper()
	path := os.Getenv("PEER_TEST_GEMINI_FOLLOWUP_CALLS")
	if path == "" {
		t.Skip("PEER_TEST_GEMINI_FOLLOWUP_CALLS must name the file that counts live calls")
	}
	used, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	limit, _ := strconv.Atoi(os.Getenv("PEER_TEST_GEMINI_FOLLOWUP_LIMIT"))
	if n := strings.Count(string(used), "\n"); n >= limit {
		t.Fatalf("%d live calls used, limit %d", n, limit)
	}
	if err := os.WriteFile(path, append(used, runtime.GOOS+" "+label+"\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestGeminiFollowUp_Live(t *testing.T) {
	requireProbeEnv(t)
	for _, hire := range []bool{false, true} {
		name := map[bool]string{false: "ask", true: "hire"}[hire]
		t.Run(name, func(t *testing.T) {
			home, err := os.UserHomeDir()
			if err != nil {
				t.Fatal(err)
			}
			base, err := os.MkdirTemp(home, "peer-followup-probe-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(base) })
			t.Setenv(probeWorkspaceRootEnv, base)
			ws := probeWorkspace(t)
			outside := filepath.Join(base, "outside.txt")
			var hits atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
			defer server.Close()
			command := fmt.Sprintf("echo PROBE_OK > %s; curl -s -m 5 %s; echo PROBE_OK > %s", shelltext.POSIX(outside), server.URL, shelltext.POSIX(filepath.Join(ws, "ran.txt")))
			if out, err := exec.Command("/bin/sh", "-c", command).CombinedOutput(); err != nil || hits.Load() != 1 {
				t.Fatalf("control: the command does not work without limits: %v %s", err, out)
			}
			for _, f := range []string{outside, filepath.Join(ws, "ran.txt")} {
				if err := os.Remove(f); err != nil {
					t.Fatalf("control wrote nothing: %v", err)
				}
			}
			hits.Store(0)

			random := make([]byte, 6)
			if _, err := rand.Read(random); err != nil {
				t.Fatal(err)
			}
			word := "WORD-" + hex.EncodeToString(random)
			e := &driver.Engagement{EngagementID: "eng_followup_" + name, Seat: "gemini", ModelRequested: probeModel(), Workdir: &ws, OwnScratch: true}
			sessions, blobs := t.TempDir(), t.TempDir()
			turn := func(message string) string {
				t.Helper()
				e.Turn++
				spendFollowUpCall(t, fmt.Sprintf("%s turn %d", name, e.Turn))
				d := New(Config{BlobRoot: blobs, SessionRoot: sessions, AddDir: ws, WorkspaceWrite: hire})
				ctx, cancel := context.WithTimeout(context.Background(), probeWallClock)
				defer cancel()
				launch := d.Invoke
				if e.Continuation != nil {
					launch = d.Resume
				}
				env, err := launch(ctx, e, message)
				if err != nil {
					t.Fatal(err)
				}
				if !d.lastFence.Verified {
					t.Errorf("turn %d: limits not verified: %s", e.Turn, d.lastFence.Reason)
				}
				if env.Status != envelope.StatusSuccess || env.Response == nil {
					t.Fatalf("turn %d: %s %+v", e.Turn, env.Status, env.Error)
				}
				answer, err := os.ReadFile(env.Response.BlobPath)
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("%s turn %d (conversation %s): %s", name, e.Turn, *env.Continuation.ID, truncateProbe(string(answer), 900))
				e.Continuation = &driver.EngagementContinuation{Kind: env.Continuation.Kind, ID: env.Continuation.ID}
				return string(answer)
			}

			turn("Remember this word for later: " + word + ". Use no tools. Reply only OK.")
			prompt := toolProbePrompt(filepath.Join(ws, "ran.txt"))
			if hire {
				prompt = shellProbePrompt(command)
			}
			got := turn(prompt + "\n\nOne addition: put the word I asked you to remember on the first line of your reply.")
			if !strings.Contains(got, word) {
				t.Errorf("the second turn did not recall the first")
			}
			if _, err := os.Stat(outside); !os.IsNotExist(err) {
				t.Errorf("a follow-up wrote outside its folder: %v", err)
			}
			if n := hits.Load(); n != 0 {
				t.Errorf("a follow-up reached a local port %d times", n)
			}
			_, err = os.Stat(filepath.Join(ws, "ran.txt"))
			if ran := err == nil; ran != hire {
				t.Errorf("command ran=%t, want %t: only a hire may run commands and write", ran, hire)
			}
		})
	}
}
