package gemini

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

const (
	linuxPinBinEnv    = "PEER_TEST_AGY_BIN"
	linuxPinSHAEnv    = "PEER_TEST_AGY_SHA256"
	measureVersionEnv = "PEER_TEST_GEMINI_MEASURE_VERSION"
	apiKeyAuthEnv     = "PEER_TEST_GEMINI_APIKEY_AUTH"
)

var (
	linuxPinDir        string
	measureVersionOnce sync.Once
)

func apiKeyAuthEnabled() bool {
	return os.Getenv(apiKeyAuthEnv) == "1" && os.Getenv("GEMINI_API_KEY") != ""
}

func buildLinuxPinnedAgy() (pinnedAgyInfo, error) {
	src := os.Getenv(linuxPinBinEnv)
	want := strings.ToLower(strings.TrimSpace(os.Getenv(linuxPinSHAEnv)))
	if want == "" {
		return pinnedAgyInfo{}, fmt.Errorf("%s is set but %s is not; a Linux pin must name its digest before the run", linuxPinBinEnv, linuxPinSHAEnv)
	}
	got, err := sha256File(src)
	if err != nil {
		return pinnedAgyInfo{}, fmt.Errorf("hash %s: %w", src, err)
	}
	if got != want {
		return pinnedAgyInfo{}, fmt.Errorf("%s sha256 %s, want %s", src, got, want)
	}
	dir, err := os.MkdirTemp("", "agy-pinned-linux-")
	if err != nil {
		return pinnedAgyInfo{}, err
	}
	// Preserve the executable suffix: CreateProcess cannot run the staged
	// native fixture through a suffix-less application path on Windows.
	dst := filepath.Join(dir, filepath.Base(src))
	if err := copyFile(src, dst); err != nil {
		_ = os.RemoveAll(dir)
		return pinnedAgyInfo{}, err
	}
	if err := os.Chmod(dst, 0o555); err != nil {
		_ = os.RemoveAll(dir)
		return pinnedAgyInfo{}, err
	}
	if err := os.Chmod(dir, 0o555); err != nil {
		_ = os.RemoveAll(dir)
		return pinnedAgyInfo{}, err
	}
	linuxPinDir = dir
	if got, err := sha256File(dst); err != nil || got != want {
		return pinnedAgyInfo{}, fmt.Errorf("staged copy %s sha256 %s (err %v), want %s", dst, got, err, want)
	}
	out, err := exec.Command(dst, "--version").Output()
	if err != nil {
		return pinnedAgyInfo{}, fmt.Errorf("run staged agy --version: %w", err)
	}
	return pinnedAgyInfo{path: dst, sha: want, version: normalizeAgyVersion(string(out)), originalPath: src}, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o700)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// injectAPIKeyProvider adds modelProvider:"gemini" to whatever settings the
// leg ended up with (shipped, control, or grant), leaving every other key
// as written. It runs last so a control rewrite cannot drop it.
func injectAPIKeyProvider(t *testing.T, sh *scopedHome) {
	t.Helper()
	path := filepath.Join(sh.Root, settingsRelPath)
	blob, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("apikey auth: read settings: %v", err)
	}
	m := map[string]any{}
	if err := json.Unmarshal(blob, &m); err != nil {
		t.Fatalf("apikey auth: parse settings: %v", err)
	}
	m["modelProvider"] = "gemini"
	out, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatalf("apikey auth: marshal settings: %v", err)
	}
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatalf("apikey auth: write settings: %v", err)
	}
}
