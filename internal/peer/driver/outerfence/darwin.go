package outerfence

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

//go:embed gemini_outer_fs.sb
var darwinProfile []byte

var darwinProfileSHA256 = func() string {
	sum := sha256.Sum256(darwinProfile)
	return hex.EncodeToString(sum[:])
}()

// DarwinProfileSHA256 returns the embedded outer Seatbelt profile's content hash.
func DarwinProfileSHA256() string { return darwinProfileSHA256 }

// MaterializeDarwinProfile writes the embedded profile to dir for sandbox-exec.
func MaterializeDarwinProfile(dir string) (string, error) {
	path := filepath.Join(dir, "gemini_outer_fs.sb")
	if err := os.WriteFile(path, darwinProfile, 0o600); err != nil {
		return "", fmt.Errorf("materialize outer seatbelt profile: %w", err)
	}
	return path, nil
}

// DarwinWrapperArgv renders sandbox-exec's profile and root parameters around program.
func DarwinWrapperArgv(profilePath, worktree, homeDir, tmpdirReal, program string) []string {
	return []string{
		"-f", profilePath,
		"-D", "WORKTREE=" + worktree,
		"-D", "HOME_DIR=" + homeDir,
		"-D", "TMPDIR_REAL=" + tmpdirReal,
		program,
	}
}

// ResolveSandboxExec finds sandbox-exec on PATH or at fallbackPath.
func ResolveSandboxExec(fallbackPath string) (string, error) {
	if path, err := exec.LookPath("sandbox-exec"); err == nil {
		return path, nil
	}
	if _, err := os.Stat(fallbackPath); err != nil {
		return "", fmt.Errorf("sandbox-exec not found on PATH and not present at %s: %w", fallbackPath, err)
	}
	return fallbackPath, nil
}

// RealTempDir resolves TMPDIR, or the process temp directory when it is unset.
func RealTempDir(getenv func(string) string) (string, error) {
	dir := getenv("TMPDIR")
	if dir == "" {
		dir = os.TempDir()
	}
	return filepath.EvalSymlinks(dir)
}

// DarwinProfileMatches reports whether path contains the embedded profile unchanged.
func DarwinProfileMatches(path string) (bool, error) {
	profile, err := os.ReadFile(path)
	if err != nil {
		return false, err
	}
	sum := sha256.Sum256(profile)
	return hex.EncodeToString(sum[:]) == darwinProfileSHA256, nil
}
