package signin

import (
	"bytes"
	"context"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestWatch_FakeSeatLoginURLStopsUnderFiveSeconds(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the portable fake seat uses sh")
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skipf("sh not on PATH: %v", err)
	}

	var stderr bytes.Buffer
	parent, parentCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer parentCancel()
	ctx, cancel, watchedStderr, watcher := Watch(parent, &stderr)
	defer cancel()

	start := time.Now()
	cmd := exec.CommandContext(ctx, "sh", "-c", "printf 'Authenticate at https://login.example.test/device\\n' >&2; exec sleep 30")
	cmd.Stderr = watchedStderr
	err := watcher.Result(cmd.Run())
	elapsed := time.Since(start)

	if !IsLoginURLError(err) {
		t.Fatalf("fake seat error = %T %v, want LoginURLError", err, err)
	}
	if elapsed >= 5*time.Second {
		t.Fatalf("login URL took %s, want a bounded failure below five seconds", elapsed)
	}
	if !strings.Contains(stderr.String(), "https://login.example.test/device") {
		t.Fatalf("stderr lost the login URL evidence: %q", stderr.String())
	}
}

func TestBrowserNoopEnv_IsLinuxOnlyAndReplacesAmbientValue(t *testing.T) {
	base := []string{"PATH=/bin", "BROWSER=firefox", "LANG=C"}
	linux := BrowserNoopEnv(base, "linux")
	if got := strings.Join(linux, "\x00"); strings.Count(got, "BROWSER=") != 1 || !strings.Contains(got, "BROWSER="+BrowserNoop) {
		t.Fatalf("linux env = %q, want exactly BROWSER=%s", linux, BrowserNoop)
	}
	for _, platform := range []string{"darwin", "windows"} {
		for _, kv := range BrowserNoopEnv(base, platform) {
			if strings.HasPrefix(kv, "BROWSER=") {
				t.Fatalf("%s env retained BROWSER: %q", platform, kv)
			}
		}
	}
	if !IsBrowserNoop("BROWSER", BrowserNoop, "linux") {
		t.Fatal("linux BROWSER no-op was rejected")
	}
	for _, platform := range []string{"darwin", "windows"} {
		if IsBrowserNoop("BROWSER", BrowserNoop, platform) {
			t.Fatalf("%s accepted a BROWSER no-op that BrowserNoopEnv never authors", platform)
		}
	}
}

func TestWatch_NilDestinationDoesNotBufferStderr(t *testing.T) {
	ctx, cancel, writer, watcher := Watch(context.Background(), nil)
	defer cancel()
	if watcher.dst != nil {
		t.Fatal("Watch(nil) allocated a stderr buffer instead of discarding it")
	}
	if _, err := writer.Write([]byte("Authenticate at https://login.example.test/device\n")); err != nil {
		t.Fatal(err)
	}
	if !IsLoginURLError(watcher.Result(nil)) {
		t.Fatal("discarded stderr lost login URL detection")
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("login URL did not cancel Watch context")
	}
}
