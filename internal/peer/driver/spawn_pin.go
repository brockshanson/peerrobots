package driver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/peerrobots/peerrobots/internal/agyfreeze"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/seatpaths"
	"github.com/peerrobots/peerrobots/internal/peer/seatstore"
	"github.com/peerrobots/peerrobots/internal/peer/supervisor"
	"github.com/peerrobots/peerrobots/internal/peer/wsl"
)

// SeatBinaryReason identifies why Peer refused a program before it could be
// handed to a provider runner. Callers can distinguish an operator's shim
// from a missing or unsupported executable without parsing an error string.
type SeatBinaryReason string

const (
	SeatBinaryUnresolved          SeatBinaryReason = "unresolved"
	SeatBinaryShim                SeatBinaryReason = "shim"
	SeatBinaryNotNative           SeatBinaryReason = "not_native"
	SeatBinaryCodexPackageMissing SeatBinaryReason = "codex_platform_package_missing"
	SeatBinaryCodexNativeMissing  SeatBinaryReason = "codex_native_missing"
	SeatBinaryCodexLayoutMissing  SeatBinaryReason = "codex_layout_missing"
	SeatBinaryPinFailed           SeatBinaryReason = "pin_failed"
	SeatBinaryChanged             SeatBinaryReason = "changed_since_fence"
	SeatBinaryStoredChanged       SeatBinaryReason = "stored_copy_changed"
	SeatBinaryWindowsSide         SeatBinaryReason = "seat_binary_windows_side"
	SeatBinaryNodeLibrary         SeatBinaryReason = "node_library_missing"
	frozenSeatPrefix                               = "peer-seat-frozen-"
)

var seatPinPIDAlive = supervisor.DefaultPidProbe

// SeatBinaryError is the typed refusal for a selected seat executable.
type SeatBinaryError struct {
	Seat   string
	Path   string
	Reason SeatBinaryReason
	Err    error
}

func (e *SeatBinaryError) Error() string {
	if e == nil {
		return ""
	}
	where := e.Path
	if where == "" {
		where = "the selected command"
	}
	switch e.Reason {
	case SeatBinaryUnresolved:
		return fmt.Sprintf("%s: refusing to spawn %s because it could not be resolved to an executable file", e.Seat, where)
	case SeatBinaryShim:
		return fmt.Sprintf("%s: refusing to spawn shim %s as an agent binary, because peer can't tell which program it starts. If a version manager installed it, set a default version outside every project, because peer ignores a project's choice. Or install the agent with npm or its own installer, and put that folder before this one on PATH", e.Seat, where)
	case SeatBinaryNotNative:
		return fmt.Sprintf("%s: refusing to spawn non-native executable %s as an agent binary", e.Seat, where)
	case SeatBinaryCodexPackageMissing:
		return fmt.Sprintf("%s: Codex npm platform package is missing for %s: %v", e.Seat, where, e.Err)
	case SeatBinaryCodexNativeMissing:
		return fmt.Sprintf("%s: Codex native binary is missing for %s: %v", e.Seat, where, e.Err)
	case SeatBinaryCodexLayoutMissing:
		return fmt.Sprintf("%s: Codex native layout is incomplete for %s: %v", e.Seat, where, e.Err)
	case SeatBinaryPinFailed:
		return fmt.Sprintf("%s: could not prepare verified executable %s: %v", e.Seat, where, e.Err)
	case SeatBinaryChanged:
		return fmt.Sprintf("%s: refusing to spawn %s because its SHA-256 changed since Fence: %v", e.Seat, where, e.Err)
	case SeatBinaryNodeLibrary:
		return fmt.Sprintf("%s: peer runs a private copy of Node, and a copy of %s can't start without its folder (%v). Run `npm uninstall -g @github/copilot`, then `curl -fsSL https://gh.io/copilot-install | bash`, which needs no Node", e.Seat, where, e.Err)
	case SeatBinaryStoredChanged:
		return fmt.Sprintf("%s: refusing to run %s: %v; run `peer seat list`", e.Seat, where, e.Err)
	case SeatBinaryWindowsSide:
		return fmt.Sprintf("%s: refusing Windows-side agent binary %s under WSL2\nfix: install the Linux build inside the distro", e.Seat, where)
	default:
		return fmt.Sprintf("%s: refusing selected executable %s", e.Seat, where)
	}
}

// ReasonText is the diagnostic without a remediation suffix. Consumers that
// render fix fields separately must not embed a newline-bearing Error value.
func (e *SeatBinaryError) ReasonText() string {
	if e == nil {
		return ""
	}
	if e.Reason == SeatBinaryWindowsSide {
		where := e.Path
		if where == "" {
			where = "the selected command"
		}
		return fmt.Sprintf("%s: refusing Windows-side agent binary %s under WSL2", e.Seat, where)
	}
	return e.Error()
}

func (e *SeatBinaryError) Unwrap() error { return e.Err }

// SeatExecutableResolver is an optional runner capability used by hermetic
// native fake seats. Production runners do not implement it: their requested
// command must resolve normally, so a shell or package-manager shim cannot
// enter the production path through a test seam.
type SeatExecutableResolver interface {
	SeatExecutable(name string) string
}

// PinnedExecutable is a copied, SHA-256-attested executable. The caller must
// run Path directly, verify it after the run, then Close it. On macOS the copy
// is uchg-frozen against the ordinary self-updater; on Linux and Windows the
// before/after hashes detect a changed copy rather than claiming prevention.
type PinnedExecutable struct {
	pin                agyfreeze.Pin
	tree               *agyfreeze.TreePin
	treeExecutable     string
	source             string
	managedPackageRoot string
}

func (p PinnedExecutable) Path() string {
	if p.tree != nil {
		return filepath.Join(p.tree.Root, filepath.FromSlash(p.treeExecutable))
	}
	return p.pin.Path
}

func (p PinnedExecutable) SHA256() string {
	if p.tree != nil {
		return p.tree.Files[p.treeExecutable]
	}
	return p.pin.SHA
}
func (p PinnedExecutable) Source() string { return p.source }

func (p PinnedExecutable) InstallSHA256() string {
	if p.tree == nil {
		return p.pin.SHA
	}
	all := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(p.tree.Files)) {
		if name != agyfreeze.OwnerFile {
			fmt.Fprintf(all, "%q %s\n", name, p.tree.Files[name])
		}
	}
	return hex.EncodeToString(all.Sum(nil))
}

// Verify checks the same staged executable both immediately before and after
// the provider run. The caller decides how a post-run mismatch changes the
// captured envelope; it must not silently retain an enforced fence claim.
func (p PinnedExecutable) Verify() error {
	if p.tree != nil {
		if err := p.tree.Verify(); err != nil {
			return fmt.Errorf("verify pinned layout: %w", err)
		}
		return nil
	}
	ok, actual, err := p.pin.Verify()
	if err != nil {
		return fmt.Errorf("verify pinned SHA-256: %w", err)
	}
	if !ok {
		return fmt.Errorf("pinned SHA-256 changed (got %s, want %s)", actual, p.pin.SHA)
	}
	return nil
}

func (p PinnedExecutable) Close() error {
	if p.tree != nil {
		return agyfreeze.TeardownTree(*p.tree)
	}
	return agyfreeze.Teardown(p.pin)
}

// SpawnEnv returns the environment that the executable's own package-manager
// wrapper would have created. Native Codex installs deliberately receive no
// additional variables. managerSource is Peer’s parent environment: it is
// consulted only to select the recreated manager marker and never reaches the
// child. The package-manager markers are rebuilt rather than inherited so
// stale BUN/PNPM/VITE_PLUS markers cannot misdescribe an npm install.
func (p PinnedExecutable) SpawnEnv(base, managerSource []string) []string {
	const packageRoot = "CODEX_MANAGED_PACKAGE_ROOT"
	managedNames := []string{
		packageRoot,
		"CODEX_MANAGED_BY_NPM",
		"CODEX_MANAGED_BY_BUN",
		"CODEX_MANAGED_BY_PNPM",
		"CODEX_MANAGED_BY_VITE_PLUS",
		"npm_config_user_agent",
	}
	out := make([]string, 0, len(base)+2)
	for _, entry := range base {
		name, _, ok := strings.Cut(entry, "=")
		if ok && containsEnvName(managedNames, name) {
			continue
		}
		out = append(out, entry)
	}
	if p.managedPackageRoot == "" {
		return out
	}
	managedBy := codexManagerMarker(managerSource)
	return append(out, packageRoot+"="+p.managedPackageRoot, managedBy+"=1")
}

const (
	codexManagedByNPM      = "CODEX_MANAGED_BY_NPM"
	codexManagedByBun      = "CODEX_MANAGED_BY_BUN"
	codexManagedByPNPM     = "CODEX_MANAGED_BY_PNPM"
	codexManagedByVitePlus = "CODEX_MANAGED_BY_VITE_PLUS"
)

func codexManagerMarker(env []string) string {
	for _, entry := range env {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || !strings.EqualFold(name, "npm_config_user_agent") {
			continue
		}
		value = strings.ToLower(value)
		switch {
		case strings.HasPrefix(value, "bun/"):
			return codexManagedByBun
		case strings.HasPrefix(value, "pnpm/"):
			return codexManagedByPNPM
		case strings.HasPrefix(value, "vite-plus/"), strings.HasPrefix(value, "vite+/"):
			return codexManagedByVitePlus
		}
	}
	return codexManagedByNPM
}

func containsEnvName(names []string, name string) bool {
	for _, candidate := range names {
		if strings.EqualFold(candidate, name) {
			return true
		}
	}
	return false
}

// VerifyPinnedSeatIdentity refuses to pair a Fence-time capability grant with
// changed bytes at the same source path. A changed path is a distinct spawn
// identity and must not inherit the old version-derived grant; callers retain
// their existing path-change behavior for that case.
func VerifyPinnedSeatIdentity(seat, source, sha, fencePath, fenceSHA string) error {
	if fencePath == "" || source != fencePath {
		return nil
	}
	if fenceSHA == "" {
		return &SeatBinaryError{Seat: seat, Path: source, Reason: SeatBinaryChanged, Err: errors.New("Fence-time SHA-256 is unavailable")}
	}
	if sha == "" || sha != fenceSHA {
		return &SeatBinaryError{Seat: seat, Path: source, Reason: SeatBinaryChanged,
			Err: fmt.Errorf("got %s, want Fence-time %s", sha, fenceSHA)}
	}
	return nil
}

// PinNativeSeatExecutable stages an immutable private copy of a native seat
// command. resolver cannot bypass the native-header or shim checks.
func PinNativeSeatExecutable(seat, command string, resolver any) (PinnedExecutable, error) {
	resolved, err := resolveSeatBinary(seat, command, resolver, wsl.Current())
	if err != nil {
		return PinnedExecutable{}, err
	}
	stored, want, err := StoredSeat(seat, command, resolved)
	if err != nil {
		return PinnedExecutable{}, err
	}
	sweepStaleFrozenSeatExecutables(os.TempDir())
	return pinNativeResolvedExecutable(seat, resolved, want, stored)
}

// StoredSeat returns the seat store entry that a resolved command came from
// and the digest it must have, or nil when it did not come from the store. The command is checked as well
// as the resolved path: a stored file replaced by a link resolves to a path
// outside the store and would otherwise run unchecked.
func StoredSeat(seat, command, resolved string) (*seatstore.Entry, string, error) {
	path := resolved
	if _, ok := seatpaths.ParseStorePath(command); ok && ResolveExecutable(command) == resolved {
		path = command
	}
	e, ok, err := seatstore.ForPath(path)
	if err != nil {
		return nil, "", &SeatBinaryError{Seat: seat, Path: path, Reason: SeatBinaryStoredChanged, Err: err}
	}
	if !ok {
		return nil, "", nil
	}
	ref, _ := seatpaths.ParseStorePath(path)
	return &e, e.Files[ref.Rel], nil
}

func resolveSeatBinary(seat, command string, resolver any, wslInfo wsl.Info) (string, error) {
	resolved := ResolveSeatExecutable(command, resolver)
	if resolved == "" {
		reason := SeatBinaryUnresolved
		if RealCommand(command) == "" {
			reason = SeatBinaryShim
		}
		return "", &SeatBinaryError{Seat: seat, Path: command, Reason: reason}
	}
	if err := RefuseWindowsSideSeatBinary(seat, resolved, wslInfo); err != nil {
		return "", err
	}
	return resolved, nil
}

// RefuseWindowsSideSeatBinary rejects a resolved WSL path that would invoke
// the Windows host outside Peer’s namespaces. Callers must pass the path after
// symlink resolution; ResolveSeatExecutable and the Gemini binder do that.
func RefuseWindowsSideSeatBinary(seat, resolved string, wslInfo wsl.Info) error {
	if !wslInfo.Detected || (!windowsSideWSLPath(resolved) && !windowsPEBinary(resolved)) {
		return nil
	}
	return &SeatBinaryError{Seat: seat, Path: resolved, Reason: SeatBinaryWindowsSide}
}

func windowsPEBinary(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	header := make([]byte, 2)
	n, err := io.ReadFull(f, header)
	return err == nil && n == len(header) && string(header) == "MZ"
}

func windowsSideWSLPath(resolved string) bool {
	path := filepath.ToSlash(filepath.Clean(resolved))
	lower := strings.ToLower(path)
	if strings.HasSuffix(lower, ".exe") {
		return true
	}
	parts := strings.Split(path, "/")
	return len(parts) >= 4 && parts[0] == "" && strings.EqualFold(parts[1], "mnt") && len(parts[2]) == 1 &&
		((parts[2][0] >= 'a' && parts[2][0] <= 'z') || (parts[2][0] >= 'A' && parts[2][0] <= 'Z'))
}

// ResolveSeatExecutable first consults the runner's native-fixture seam. A
// fake Runner is therefore authoritative during tests: no host-installed
// command can be resolved before the fixture has a chance to name its own
// binary. Production runners do not implement SeatExecutableResolver and use
// normal OS command resolution.
func ResolveSeatExecutable(command string, resolver any) string {
	if fixture, ok := resolver.(SeatExecutableResolver); ok {
		if resolved := ResolveExecutable(fixture.SeatExecutable(command)); resolved != "" {
			return resolved
		}
	}
	return ResolveExecutable(command)
}

// CodexHelper is the program that runs Codex's JavaScript tool.
const CodexHelper = "codex-code-mode-host"

// CodexResolvedExecutable describes the native program and, when required,
// the layout that must move with it. The npm launcher is inspected but never
// executed: the only executable selected here is a native binary.
type CodexResolvedExecutable struct {
	Path               string
	LayoutRoot         string
	LayoutExecutable   string
	ManagedPackageRoot string
	// Beside is the helper that a single-file Codex finds in its own folder.
	Beside []string
}

// ResolveCodexSeatExecutable implements the @openai/codex npm launcher's
// platform-package selection without starting node. Non-Codex scripts remain
// shims. The fallback root/vendor layout is intentionally accepted because it
// is the launcher's documented fallback when its optional platform package is
// not present.
func ResolveCodexSeatExecutable(command string, resolver any) (CodexResolvedExecutable, error) {
	return resolveCodexSeatExecutableForPlatform(command, resolver, wsl.Current(), runtime.GOOS, runtime.GOARCH)
}

func resolveCodexSeatExecutable(command string, resolver any, wslInfo wsl.Info) (CodexResolvedExecutable, error) {
	return resolveCodexSeatExecutableForPlatform(command, resolver, wslInfo, runtime.GOOS, runtime.GOARCH)
}

func resolveCodexSeatExecutableForPlatform(command string, resolver any, wslInfo wsl.Info, goos, goarch string) (CodexResolvedExecutable, error) {
	resolved, err := resolveSeatBinary("codex", command, resolver, wslInfo)
	if err != nil {
		return CodexResolvedExecutable{}, err
	}
	f, err := os.Open(resolved)
	if err != nil {
		return CodexResolvedExecutable{}, &SeatBinaryError{Seat: "codex", Path: resolved, Reason: SeatBinaryUnresolved, Err: err}
	}
	defer f.Close()
	if isNativeExecutable(f) {
		layout, rel, err := nativeCodexLayout(resolved, goos)
		if err != nil {
			return CodexResolvedExecutable{}, &SeatBinaryError{Seat: "codex", Path: resolved, Reason: SeatBinaryCodexLayoutMissing, Err: err}
		}
		found := CodexResolvedExecutable{Path: resolved, LayoutRoot: layout, LayoutExecutable: rel}
		helper := filepath.Join(filepath.Dir(resolved), CodexHelper+filepath.Ext(codexNativeName(goos)))
		if info, err := os.Stat(helper); layout == "" && err == nil && info.Mode().IsRegular() {
			found.Beside, found.LayoutExecutable = []string{helper}, filepath.Base(resolved)
		}
		return found, nil
	}
	packageRoot, ok := codexPackageRoot(resolved)
	if !ok {
		packageRoot, ok = codexWindowsNPMShimPackageRoot(resolved, goos)
	}
	if !ok {
		if !isCredentialShim(resolved, f) {
			return CodexResolvedExecutable{}, &SeatBinaryError{Seat: "codex", Path: resolved, Reason: SeatBinaryNotNative}
		}
		return CodexResolvedExecutable{}, &SeatBinaryError{Seat: "codex", Path: resolved, Reason: SeatBinaryShim}
	}
	native, err := resolveCodexNPMNative(resolved, packageRoot, goos, goarch)
	if err != nil {
		return CodexResolvedExecutable{}, err
	}
	if err := RefuseWindowsSideSeatBinary("codex", native.Path, wslInfo); err != nil {
		return CodexResolvedExecutable{}, err
	}
	return native, nil
}

// PinCodexSeatExecutable stages a complete Codex runtime layout when the
// selected binary needs one. The native binary's SHA-256 remains the seat
// identity; TreePin additionally verifies the sibling set that the binary
// actually executes beside.
func PinCodexSeatExecutable(command string, resolver any) (PinnedExecutable, error) {
	return pinCodexSeatExecutableForPlatform(command, resolver, wsl.Current(), runtime.GOOS, runtime.GOARCH)
}

func pinCodexSeatExecutableForPlatform(command string, resolver any, wslInfo wsl.Info, goos, goarch string) (PinnedExecutable, error) {
	resolved, err := resolveCodexSeatExecutableForPlatform(command, resolver, wslInfo, goos, goarch)
	if err != nil {
		return PinnedExecutable{}, err
	}
	stored, want, err := StoredSeat("codex", command, resolved.Path)
	if err != nil {
		return PinnedExecutable{}, err
	}
	sweepStaleFrozenSeatExecutables(os.TempDir())
	var tree agyfreeze.TreePin
	switch {
	case resolved.LayoutRoot != "":
		tree, err = agyfreeze.StageTreeAndFreeze(resolved.LayoutRoot, frozenSeatPrefix)
	case len(resolved.Beside) > 0:
		tree, err = agyfreeze.StageFilesAndFreeze(append([]string{resolved.Path}, resolved.Beside...), frozenSeatPrefix)
	default:
		return pinNativeResolvedExecutable("codex", resolved.Path, want, stored)
	}
	if err != nil {
		return PinnedExecutable{}, &SeatBinaryError{Seat: "codex", Path: resolved.Path, Reason: SeatBinaryPinFailed, Err: err}
	}
	pinned := PinnedExecutable{
		tree:               &tree,
		treeExecutable:     resolved.LayoutExecutable,
		source:             resolved.Path,
		managedPackageRoot: resolved.ManagedPackageRoot,
	}
	if stored != nil {
		if err := checkStoredTree(stored, tree, ""); err != nil {
			_ = pinned.Close()
			return PinnedExecutable{}, &SeatBinaryError{Seat: "codex", Path: resolved.Path, Reason: SeatBinaryStoredChanged, Err: err}
		}
	}
	if err := pinned.Verify(); err != nil {
		_ = pinned.Close()
		return PinnedExecutable{}, &SeatBinaryError{Seat: "codex", Path: resolved.Path, Reason: SeatBinaryPinFailed, Err: err}
	}
	return pinned, nil
}

type codexPackageManifest struct {
	Name string          `json:"name"`
	Bin  json.RawMessage `json:"bin"`
}

func codexPackageRoot(wrapper string) (string, bool) {
	wrapper, err := filepath.EvalSymlinks(wrapper)
	if err != nil {
		return "", false
	}
	for dir := filepath.Dir(wrapper); ; {
		manifest, err := os.ReadFile(filepath.Join(dir, "package.json"))
		if err == nil {
			var pkg codexPackageManifest
			if json.Unmarshal(manifest, &pkg) != nil || pkg.Name != "@openai/codex" {
				return "", false
			}
			bin, ok := codexBinEntry(pkg.Bin)
			if !ok {
				return "", false
			}
			entry, err := filepath.EvalSymlinks(filepath.Join(dir, bin))
			if err != nil || entry != wrapper {
				return "", false
			}
			real, err := filepath.EvalSymlinks(dir)
			if err != nil {
				return "", false
			}
			return real, true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", false
		}
		dir = parent
	}
}

func codexWindowsNPMShimPackageRoot(shim, goos string) (string, bool) {
	if goos != "windows" {
		return "", false
	}
	shim, err := filepath.EvalSymlinks(shim)
	if err != nil {
		return "", false
	}
	switch strings.ToLower(filepath.Ext(shim)) {
	case "", ".cmd", ".ps1":
	default:
		return "", false
	}
	packageRoot, err := filepath.EvalSymlinks(filepath.Join(filepath.Dir(shim), "node_modules", "@openai", "codex"))
	if err != nil || !codexPackageManifestNamesEntry(packageRoot) {
		return "", false
	}
	contents, err := os.ReadFile(shim)
	if err != nil || !codexNPMShimReferencesEntry(string(contents)) {
		return "", false
	}
	return packageRoot, true
}

func codexPackageManifestNamesEntry(packageRoot string) bool {
	manifest, err := os.ReadFile(filepath.Join(packageRoot, "package.json"))
	if err != nil {
		return false
	}
	var pkg codexPackageManifest
	if json.Unmarshal(manifest, &pkg) != nil || pkg.Name != "@openai/codex" {
		return false
	}
	bin, ok := codexBinEntry(pkg.Bin)
	return ok && filepath.ToSlash(filepath.Clean(bin)) == "bin/codex.js"
}

func codexNPMShimReferencesEntry(contents string) bool {
	entry := "node_modules/@openai/codex/bin/codex.js"
	normalized := strings.NewReplacer("\\\\", "/", "\\", "/").Replace(strings.ToLower(contents))
	for _, prefix := range []string{"%dp0%/", "%~dp0/", "%~dp0", "$basedir/", "${basedir}/"} {
		if strings.Contains(normalized, prefix+entry) {
			return true
		}
	}
	return false
}

func codexBinEntry(raw json.RawMessage) (string, bool) {
	var single string
	if json.Unmarshal(raw, &single) == nil && single != "" {
		return single, true
	}
	var named map[string]string
	if json.Unmarshal(raw, &named) == nil && named["codex"] != "" {
		return named["codex"], true
	}
	return "", false
}

func resolveCodexNPMNative(wrapper, packageRoot, goos, goarch string) (CodexResolvedExecutable, error) {
	platformPackage, triple, err := codexNPMPlatform(goos, goarch)
	if err != nil {
		return CodexResolvedExecutable{}, &SeatBinaryError{Seat: "codex", Path: wrapper, Reason: SeatBinaryCodexPackageMissing, Err: err}
	}
	platformRoot := findCodexPlatformPackage(packageRoot, platformPackage)
	layoutRoot := ""
	if platformRoot != "" {
		layoutRoot = filepath.Join(platformRoot, "vendor", triple)
	} else {
		layoutRoot = filepath.Join(packageRoot, "vendor", triple)
		if _, fallbackErr := os.Stat(layoutRoot); fallbackErr != nil {
			return CodexResolvedExecutable{}, &SeatBinaryError{Seat: "codex", Path: wrapper, Reason: SeatBinaryCodexPackageMissing,
				Err: fmt.Errorf("neither %s nor fallback %s is available", platformPackage, layoutRoot)}
		}
	}

	binary := filepath.Join(layoutRoot, "bin", codexNativeName(goos))
	if info, statErr := os.Stat(binary); statErr != nil || info.IsDir() {
		if statErr == nil {
			statErr = errors.New("path is a directory")
		}
		return CodexResolvedExecutable{}, &SeatBinaryError{Seat: "codex", Path: binary, Reason: SeatBinaryCodexNativeMissing, Err: statErr}
	}
	if err := validateCodexLayout(layoutRoot, binary, goos); err != nil {
		return CodexResolvedExecutable{}, &SeatBinaryError{Seat: "codex", Path: binary, Reason: SeatBinaryCodexLayoutMissing, Err: err}
	}
	return CodexResolvedExecutable{
		Path:               binary,
		LayoutRoot:         layoutRoot,
		LayoutExecutable:   filepath.ToSlash(filepath.Join("bin", codexNativeName(goos))),
		ManagedPackageRoot: packageRoot,
	}, nil
}

func findCodexPlatformPackage(packageRoot, platformPackage string) string {
	for dir := packageRoot; ; {
		candidate := filepath.Join(dir, "node_modules", filepath.FromSlash(platformPackage))
		manifest := filepath.Join(candidate, "package.json")
		if info, err := os.Stat(manifest); err == nil && !info.IsDir() {
			return candidate
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func codexNPMPlatform(goos, goarch string) (platformPackage, triple string, err error) {
	type platform struct{ packageName, triple string }
	platforms := map[string]platform{
		"linux/amd64":   {"@openai/codex-linux-x64", "x86_64-unknown-linux-musl"},
		"linux/arm64":   {"@openai/codex-linux-arm64", "aarch64-unknown-linux-musl"},
		"darwin/amd64":  {"@openai/codex-darwin-x64", "x86_64-apple-darwin"},
		"darwin/arm64":  {"@openai/codex-darwin-arm64", "aarch64-apple-darwin"},
		"windows/amd64": {"@openai/codex-win32-x64", "x86_64-pc-windows-msvc"},
		"windows/arm64": {"@openai/codex-win32-arm64", "aarch64-pc-windows-msvc"},
	}
	if p, ok := platforms[goos+"/"+goarch]; ok {
		return p.packageName, p.triple, nil
	}
	return "", "", fmt.Errorf("unsupported platform %s/%s", goos, goarch)
}

func codexNativeName(goos string) string {
	if goos == "windows" {
		return "codex.exe"
	}
	return "codex"
}

func nativeCodexLayout(native, goos string) (layoutRoot, executableRel string, err error) {
	binDir := filepath.Dir(native)
	if filepath.Base(binDir) != "bin" {
		return "", "", nil
	}
	root := filepath.Dir(binDir)
	marker := filepath.Join(root, "codex-package.json")
	if info, statErr := os.Stat(marker); statErr != nil {
		if os.IsNotExist(statErr) && !hasCodexLayoutSiblings(root) {
			return "", "", nil
		}
		return "", "", fmt.Errorf("missing codex-package.json: %w", statErr)
	} else if info.IsDir() {
		return "", "", errors.New("codex-package.json is a directory")
	}
	if validateErr := validateCodexLayout(root, native, goos); validateErr != nil {
		return "", "", validateErr
	}
	return root, filepath.ToSlash(filepath.Join("bin", filepath.Base(native))), nil
}

func hasCodexLayoutSiblings(root string) bool {
	for _, name := range []string{"codex-resources", "codex-path"} {
		if info, err := os.Stat(filepath.Join(root, name)); err == nil && info.IsDir() {
			return true
		}
	}
	return false
}

func validateCodexLayout(root, native, goos string) error {
	for _, dir := range []string{"codex-resources", "codex-path"} {
		info, err := os.Stat(filepath.Join(root, dir))
		if err != nil || !info.IsDir() {
			if err == nil {
				err = errors.New("not a directory")
			}
			return fmt.Errorf("missing %s: %w", dir, err)
		}
	}
	// The macOS cask legitimately omits bwrap, so its absence is not checked.
	rg := "rg"
	if goos == "windows" {
		rg += ".exe"
	}
	for _, file := range []string{"codex-package.json", filepath.Join("codex-path", rg)} {
		info, err := os.Stat(filepath.Join(root, file))
		if err != nil || info.IsDir() {
			if err == nil {
				err = errors.New("path is a directory")
			}
			return fmt.Errorf("missing %s: %w", file, err)
		}
	}
	return nil
}

// A SIGKILL between pinning and Close cannot run teardown, so the next pin
// clears the copies a dead peer process left.
func sweepStaleFrozenSeatExecutables(tempDir string) {
	agyfreeze.SweepStale(tempDir, frozenSeatPrefix, seatPinPIDAlive)
}

// The signature binds Info.plist, so macOS kills a copy of the inner file alone.
func macOSAppBundle(executable, goos string) (root, rel string, ok bool) {
	macOSDir := filepath.Dir(executable)
	contents := filepath.Dir(macOSDir)
	root = filepath.Dir(contents)
	if goos != "darwin" || filepath.Base(macOSDir) != "MacOS" || filepath.Base(contents) != "Contents" || filepath.Ext(root) != ".app" {
		return "", "", false
	}
	if info, err := os.Stat(filepath.Join(contents, "_CodeSignature", "CodeResources")); err != nil || !info.Mode().IsRegular() {
		return "", "", false
	}
	return root, "Contents/MacOS/" + filepath.Base(executable), true
}

// The Fence-time hash covers only the inner executable; its signature seals the rest of the bundle to it.
func verifyAppSignature(bundle string) error {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "--deep", "--strict", bundle).CombinedOutput()
	if err != nil {
		return fmt.Errorf("verify app bundle signature: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func checkStoredTree(stored *seatstore.Entry, tree agyfreeze.TreePin, prefix string) error {
	copied := make(map[string]string, len(tree.Files))
	for name, sha := range tree.Files {
		if name != agyfreeze.OwnerFile {
			copied[strings.TrimPrefix(name, prefix)] = sha
		}
	}
	if saved := stored.Files[agyfreeze.OwnerFile]; saved != "" && copied[agyfreeze.OwnerFile] == "" {
		copied[agyfreeze.OwnerFile] = saved
	}
	return stored.CheckFiles(copied)
}

func pinNativeResolvedExecutable(seat, resolved, want string, stored *seatstore.Entry) (PinnedExecutable, error) {
	f, err := os.Open(resolved)
	if err != nil {
		return PinnedExecutable{}, &SeatBinaryError{Seat: seat, Path: resolved, Reason: SeatBinaryUnresolved, Err: err}
	}
	defer f.Close()
	if isCredentialShim(resolved, f) {
		return PinnedExecutable{}, &SeatBinaryError{Seat: seat, Path: resolved, Reason: SeatBinaryShim}
	}
	if !isNativeExecutable(f) {
		return PinnedExecutable{}, &SeatBinaryError{Seat: seat, Path: resolved, Reason: SeatBinaryNotNative}
	}
	pinned := PinnedExecutable{source: resolved}
	bundle, executable, ok := macOSAppBundle(resolved, runtime.GOOS)
	if stored != nil && stored.Node == "" && len(stored.Files) > 1 {
		bundle, executable, ok = stored.Tree(), stored.Command, true
	}
	if ok {
		tree, treeErr := agyfreeze.StageAppBundleAndFreeze(bundle, frozenSeatPrefix)
		pinned.tree, pinned.treeExecutable, err = &tree, filepath.Base(bundle)+"/"+executable, treeErr
		if err == nil {
			if stored != nil {
				if changed := checkStoredTree(stored, tree, filepath.Base(bundle)+"/"); changed != nil {
					return PinnedExecutable{}, &SeatBinaryError{Seat: seat, Path: resolved, Reason: SeatBinaryStoredChanged, Err: errors.Join(changed, pinned.Close())}
				}
			}
			if err = verifyAppSignature(filepath.Join(tree.Root, filepath.Base(bundle))); err != nil {
				err = errors.Join(err, pinned.Close())
			}
		}
	} else {
		pinned.pin, err = agyfreeze.StageAndFreeze(resolved, frozenSeatPrefix, want)
	}
	if errors.Is(err, agyfreeze.ErrSHAMismatch) {
		return PinnedExecutable{}, &SeatBinaryError{Seat: seat, Path: resolved, Reason: SeatBinaryStoredChanged, Err: err}
	}
	if err != nil {
		return PinnedExecutable{}, &SeatBinaryError{Seat: seat, Path: resolved, Reason: SeatBinaryPinFailed, Err: err}
	}
	if err := pinned.Verify(); err != nil {
		_ = pinned.Close()
		return PinnedExecutable{}, &SeatBinaryError{Seat: seat, Path: resolved, Reason: SeatBinaryPinFailed, Err: err}
	}
	return pinned, nil
}

// PinnedCopilotExecutable keeps Copilot's package entry in place so relative
// imports continue to resolve from its installed package tree. Native Copilot
// is copied like every other seat. A node entry is the explicit exception:
// Peer pins the native node interpreter while hashing the package entry before
// and after the run.
type PinnedCopilotExecutable struct {
	entryPath string
	entrySHA  string
	native    *PinnedExecutable
	node      *PinnedExecutable
}

func (p PinnedCopilotExecutable) EntrySHA256() string { return p.entrySHA }
func (p PinnedCopilotExecutable) EntryPath() string   { return p.entryPath }

func (p PinnedCopilotExecutable) Program() string {
	if p.native != nil {
		return p.native.Path()
	}
	return p.entryPath
}

func (p PinnedCopilotExecutable) NodePath() string {
	if p.node != nil {
		return p.node.Path()
	}
	return ""
}

func (p PinnedCopilotExecutable) NodeSHA256() string {
	if p.node == nil {
		return ""
	}
	return p.node.SHA256()
}

func (p PinnedCopilotExecutable) Command(args []string) (string, []string) {
	if p.node != nil {
		return p.node.Path(), append([]string{p.entryPath}, args...)
	}
	return p.native.Path(), args
}

func (p PinnedCopilotExecutable) Verify() error {
	if p.native != nil {
		return p.native.Verify()
	}
	got, err := sha256File(p.entryPath)
	if err != nil {
		return fmt.Errorf("verify Copilot package entry SHA-256: %w", err)
	}
	if got != p.entrySHA {
		return fmt.Errorf("Copilot package entry SHA-256 changed (got %s, want %s)", got, p.entrySHA)
	}
	return p.node.Verify()
}

func (p PinnedCopilotExecutable) Close() error {
	var err error
	if p.native != nil {
		err = p.native.Close()
	}
	if p.node != nil {
		err = errors.Join(err, p.node.Close())
	}
	return err
}

// PinCopilotExecutable allows only Copilot's documented node package entry as
// the script exception. .cmd/.bat and every other script remain typed shim
// refusals. nodeCommand is the private, already-resolved node link from the
// scoped Copilot home, not a second unpinned PATH lookup.
func PinCopilotExecutable(command, nodeCommand string, resolver any) (PinnedCopilotExecutable, error) {
	resolved, err := resolveSeatBinary("copilot", command, resolver, wsl.Current())
	if err != nil {
		return PinnedCopilotExecutable{}, err
	}
	f, err := os.Open(resolved)
	if err != nil {
		return PinnedCopilotExecutable{}, &SeatBinaryError{Seat: "copilot", Path: resolved, Reason: SeatBinaryUnresolved, Err: err}
	}
	defer f.Close()
	if !isCredentialShim(resolved, f) {
		if !isNativeExecutable(f) {
			return PinnedCopilotExecutable{}, &SeatBinaryError{Seat: "copilot", Path: resolved, Reason: SeatBinaryNotNative}
		}
		stored, want, err := StoredSeat("copilot", command, resolved)
		if err != nil {
			return PinnedCopilotExecutable{}, err
		}
		native, err := pinNativeResolvedExecutable("copilot", resolved, want, stored)
		if err != nil {
			return PinnedCopilotExecutable{}, err
		}
		return PinnedCopilotExecutable{entryPath: resolved, entrySHA: native.SHA256(), native: &native}, nil
	}
	if !isNodePackageEntry(resolved) {
		return PinnedCopilotExecutable{}, &SeatBinaryError{Seat: "copilot", Path: resolved, Reason: SeatBinaryShim}
	}
	entrySHA, err := sha256File(resolved)
	if err != nil {
		return PinnedCopilotExecutable{}, &SeatBinaryError{Seat: "copilot", Path: resolved, Reason: SeatBinaryPinFailed, Err: err}
	}
	node, err := PinNativeSeatExecutable("copilot node", nodeCommand, resolver)
	if err != nil {
		return PinnedCopilotExecutable{}, err
	}
	if missing := missingLibrary(node.Path()); missing != nil {
		return PinnedCopilotExecutable{}, errors.Join(&SeatBinaryError{Seat: "copilot", Path: node.Source(), Reason: SeatBinaryNodeLibrary, Err: missing}, node.Close())
	}
	pinned := PinnedCopilotExecutable{entryPath: resolved, entrySHA: entrySHA, node: &node}
	if err := pinned.Verify(); err != nil {
		_ = pinned.Close()
		return PinnedCopilotExecutable{}, &SeatBinaryError{Seat: "copilot", Path: resolved, Reason: SeatBinaryPinFailed, Err: err}
	}
	return pinned, nil
}

func isNodePackageEntry(path string) bool {
	if ext := strings.ToLower(filepath.Ext(path)); ext == ".cmd" || ext == ".bat" {
		return false
	}
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	header := make([]byte, 128)
	n, err := f.Read(header)
	if err != nil && err != io.EOF {
		return false
	}
	line, _, _ := strings.Cut(string(header[:n]), "\n")
	if !strings.HasPrefix(line, "#!") {
		return false
	}
	for _, field := range strings.Fields(strings.TrimPrefix(line, "#!")) {
		if filepath.Base(field) == "node" {
			return true
		}
	}
	return false
}

func sha256File(path string) (string, error) {
	return agyfreeze.SHA256File(path)
}

// DowngradeBinaryIdentityFence retains captured provider output but removes
// every structural claim when the executable observed after a provider run no
// longer matches the executable Peer verified before that run.
func DowngradeBinaryIdentityFence(e *Engagement, env *envelope.Envelope, seat string, verifyErr error) *envelope.Envelope {
	if env == nil || verifyErr == nil {
		return env
	}
	msg := fmt.Sprintf("%s: agent executable SHA-256 verification failed after the provider run; retaining the captured result and continuation but marking every fence limit not enforced: %v", seat, verifyErr)
	var grant fence.Profile
	if e != nil {
		grant = e.Fence
	}
	if !fence.IsComplete(grant) {
		grant = env.Fence
	}
	if !fence.IsComplete(grant) {
		env.Fence = fence.DegenerateProfile()
	} else {
		downgraded := make(fence.Profile, len(fence.AllSlats))
		slats := make([]envelope.FenceSlatDowngrade, 0, len(fence.AllSlats))
		for _, slat := range fence.AllSlats {
			downgraded[slat] = fence.SlatProfile{Mode: grant[slat].Mode, Enforcement: fence.Honor, HonorReason: fence.ReasonUnmeasured, Detail: fence.Detail(msg)}
			slats = append(slats, envelope.FenceSlatDowngrade{Slat: slat, Preflight: grant[slat].Enforcement, Invoke: fence.Honor})
		}
		env.Fence = downgraded
		env.FenceBasis = fence.BasisApplied
		env.FenceDowngrade = &envelope.FenceDowngrade{Reason: envelope.FenceDowngradeReasonBinaryIdentityChanged, Slats: slats}
	}
	if env.FenceDowngrade == nil {
		env.FenceDowngrade = &envelope.FenceDowngrade{Reason: envelope.FenceDowngradeReasonBinaryIdentityChanged}
	}
	return env
}
