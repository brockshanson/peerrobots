package gemini

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestDetectAgyVersion_RealSeatBinariesOptIn(t *testing.T) {
	requireRealSeatBinaries(t, "agy --version probe")
	if got := DetectAgyVersion(); got == "" {
		t.Fatal("real agy --version returned no recognizable version")
	}
}

// It also clears PEER_AGY_BIN for the test: CI exports it to a
// pinned agy, and an ambient value would outrank every PATH fake these tests
// stage (and send an Invoke to the real binary).
func resetAgyVersionCache(t *testing.T) {
	t.Helper()
	t.Setenv(agyBinEnv, "")
	clear := func() {
		agyVersionMu.Lock()
		agyVersionCache = map[agyVersionKey]string{}
		agyVersionMu.Unlock()
	}
	clear()
	t.Cleanup(clear)
}

func writeFakeSleepingAgy(t *testing.T, dir string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake agy is a shell script; not attempting a windows equivalent")
	}
	// exec, so the PID the timeout kills is the sleeping process. A child
	// sleep would outlive the shell with stdout open, and Output() would hang.
	script := "#!/bin/sh\nexec /bin/sleep 30\n"
	path := filepath.Join(dir, "agy")
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake agy: %v", err)
	}
}

func TestDetectAgyVersion_TimesOut(t *testing.T) {
	resetAgyVersionCache(t)
	isolateAgyLookup(t)

	dir := t.TempDir()
	writeFakeSleepingAgy(t, dir)
	t.Setenv("PATH", dir)

	oldTimeout := detectAgyVersionTimeout
	detectAgyVersionTimeout = 200 * time.Millisecond
	defer func() { detectAgyVersionTimeout = oldTimeout }()

	start := time.Now()
	got := DetectAgyVersion()
	elapsed := time.Since(start)

	if got != "" {
		t.Fatalf("DetectAgyVersion() = %q, want \"\" (timeout collapses to unmeasured)", got)
	}
	if elapsed > 5*time.Second {
		t.Fatalf("DetectAgyVersion() took %s, want well under 5s (timeout was %s) — the fake agy's sleep was not bounded",
			elapsed, detectAgyVersionTimeout)
	}
}
