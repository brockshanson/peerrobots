package copilot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
	"github.com/peerrobots/peerrobots/internal/peer/winshim"
)

func nativeCopilot(platform, path, goarch string) (string, error) {
	if platform == "darwin" {
		return driver.NPMCopilotProgram(path, platform)
	}
	if platform == "linux" && driver.NodeNeedsItsFolder("node") {
		native, err := driver.NPMCopilotProgram(path, platform)
		if errors.Is(err, driver.ErrNoNPMCopilot) {
			return path, nil
		}
		return native, err
	}
	if platform != "windows" {
		return path, nil
	}
	shim, err := winshim.ResolvePath(path)
	if err != nil {
		return "", fmt.Errorf("copilot: read npm shim: %w", err)
	}
	if shim.Shim == "" {
		return path, nil
	}
	if goarch != "amd64" {
		return "", fmt.Errorf("copilot: peer has measured Copilot on Windows only on amd64, not %s", goarch)
	}
	packageRoot, err := filepath.EvalSymlinks(filepath.Dir(shim.Args[0]))
	if err != nil {
		return "", fmt.Errorf("copilot: resolve npm package: %w", err)
	}
	const name = "copilot-win32-x64"
	for _, dir := range []string{filepath.Join(packageRoot, "node_modules", "@github", name), filepath.Join(filepath.Dir(packageRoot), name)} {
		native := filepath.Join(dir, "copilot.exe")
		if info, err := os.Stat(native); err == nil && info.Mode().IsRegular() {
			return native, nil
		}
	}
	return "", fmt.Errorf("copilot: npm package @github/%s is missing beside %s; reinstall with %s", name, packageRoot, CopilotInstallFix)
}

func (d *Driver) resolvedExecutable() string {
	resolved := driver.ResolveExecutable(d.binaryName())
	if _, ok := seatpaths.ParseStorePath(resolved); ok {
		return resolved
	}
	if native, err := nativeCopilot(d.cfg.Platform, resolved, runtime.GOARCH); err == nil {
		return native
	}
	return resolved
}

func scopedBinaryName(source string) string {
	if strings.EqualFold(filepath.Ext(source), ".exe") {
		return "copilot.exe"
	}
	return "copilot"
}

func linkExecutable(platform, source, target string) error {
	if err := symlinkFn(source, target); err == nil {
		return nil
	} else if !allowsCopiedScopedFile(platform) {
		return err
	}
	if resolved, err := filepath.EvalSymlinks(source); err == nil && os.Link(resolved, target) == nil {
		return nil
	}
	return linkOrCopy(platform, source, target)
}

// WindowsCredentialTarget names the entry `copilot login` stores for the config's last user.
func WindowsCredentialTarget(lastLoggedInUser json.RawMessage) string {
	var last struct{ Host, Login string }
	if json.Unmarshal(lastLoggedInUser, &last) != nil || last.Host == "" || last.Login == "" {
		return ""
	}
	return last.Host + ":" + last.Login + ":github.copilot-cli"
}

// WindowsCredentialLookup is the names-only listing for target; cmdkey never prints a stored secret.
func WindowsCredentialLookup(target string) (path string, args []string) {
	return filepath.Join(os.Getenv("SystemRoot"), "System32", "cmdkey.exe"), []string{"/list:" + target}
}

// WindowsCredentialListed reads that listing: cmdkey repeats the target once as a heading, found or not.
func WindowsCredentialListed(listing, target string) bool {
	return target != "" && strings.Count(listing, target) >= 2
}

func findWindowsCredentialMetadata(ctx context.Context, env []string, target string) error {
	if target == "" {
		return errors.New("the login config names no user")
	}
	path, args := WindowsCredentialLookup(target)
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		return err
	}
	if !WindowsCredentialListed(string(out), target) {
		return errors.New("no stored Windows credential for the last Copilot login")
	}
	return nil
}
