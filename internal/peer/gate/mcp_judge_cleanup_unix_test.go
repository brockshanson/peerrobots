//go:build unix

package gate

import (
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestMCPJudgeActualChildCleanup(t *testing.T) {
	j, receipt, _ := fakeMCPJudge(t, "pipe_child")
	_, _, e := j.Judge(context.Background(), candidates("success", "success"))
	if e == nil {
		t.Fatal("inherited pipe must be a typed failure")
	}
	b, e := os.ReadFile(receipt + ".child")
	if e != nil {
		t.Fatal("child positive not observed", e)
	}
	pid, e := strconv.Atoi(string(b))
	if e != nil || pid < 1 {
		t.Fatal(string(b), e)
	}
	defer syscall.Kill(pid, syscall.SIGKILL)
	deadline := time.Now().Add(time.Second)
	for {
		e = syscall.Kill(pid, 0)
		if e == syscall.ESRCH {
			return
		}
		// A killed orphan can remain a zombie until the host reaps it; it cannot run.
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		out, _ := exec.CommandContext(ctx, "ps", "-p", strconv.Itoa(pid), "-o", "stat=").Output()
		cancel()
		if strings.HasPrefix(strings.TrimSpace(string(out)), "Z") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("owned child remains executing after judge returned", pid, string(out), e)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
