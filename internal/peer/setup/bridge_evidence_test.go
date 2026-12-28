package setup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/bridge"
	"github.com/peerrobots/peerrobots/internal/peer/pluginpkg"
)

func plantClaudeCacheVersion(t *testing.T, home, version string, doc bridge.CapabilityDoc) string {
	t.Helper()
	p := filepath.Join(home, ".claude", "plugins", "cache", "peerrobots", "peer", version, filepath.FromSlash(bridge.CapabilityDocumentPath))
	writeDocAt(t, p, doc)
	return p
}

func plantOwnTree(t *testing.T, home string, doc bridge.CapabilityDoc) string {
	t.Helper()
	inst := pluginpkg.Installers["claude"]
	p := filepath.Join(home, ".claude", "plugins", BridgePluginName, filepath.FromSlash(inst.MarketplaceRootRel), filepath.FromSlash(inst.PluginDirRel), filepath.FromSlash(bridge.CapabilityDocumentPath))
	writeDocAt(t, p, doc)
	return p
}

func writeDocAt(t *testing.T, p string, doc bridge.CapabilityDoc) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func detectClaude(t *testing.T, home string, reg pluginpkg.Registration) HostDetection {
	t.Helper()
	sim := claudeSim()
	sim.reg = reg
	d, err := Detect(testEnvSim(t, home, map[string]*hostSim{"claude": sim}))
	if err != nil {
		t.Fatal(err)
	}
	return hostByID(t, d, "claude")
}

func TestUnmarkedStaleCacheIsNotABridge(t *testing.T) {
	home := t.TempDir()
	plantClaudeCacheVersion(t, home, "1.0.0", validDoc(bridge.ContractVersion, true))
	h := detectClaude(t, home, pluginpkg.RegistrationAbsent)
	if h.BridgeState != StateAbsent {
		t.Fatalf("bridge state %q, want absent", h.BridgeState)
	}
	if !strings.Contains(strings.Join(h.Notes, "\n"), "host cache cop(ies) ignored") {
		t.Fatalf("ignored cache not disclosed: %v", h.Notes)
	}
}

func TestOwnTreeIsEvidenceWithoutRegistration(t *testing.T) {
	home := t.TempDir()
	want := plantOwnTree(t, home, validDoc(bridge.ContractVersion, true))
	h := detectClaude(t, home, pluginpkg.RegistrationAbsent)
	if h.Bridge == nil || h.Bridge.CapabilityDocPath != want {
		t.Fatalf("own tree not used: %+v", h.Bridge)
	}
}

func TestEnabledHostPrefersItsLoadedCopy(t *testing.T) {
	home := t.TempDir()
	plantOwnTree(t, home, validDoc(bridge.ContractVersion, true))
	cache := plantClaudeCacheVersion(t, home, "1.0.0", validDoc(bridge.ContractVersion, true))
	h := detectClaude(t, home, pluginpkg.RegistrationEnabled)
	if h.Bridge == nil || h.Bridge.CapabilityDocPath != cache {
		t.Fatalf("loaded copy not preferred: %+v", h.Bridge)
	}
}

func TestTwoCacheVersionsAreAmbiguous(t *testing.T) {
	home := t.TempDir()
	a, b := validDoc(bridge.ContractVersion, true), validDoc(bridge.ContractVersion, true)
	a.PayloadDigest, b.PayloadDigest = "sha256:"+strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64)
	plantClaudeCacheVersion(t, home, "1.0.0", a)
	plantClaudeCacheVersion(t, home, "1.0.1", b)
	h := detectClaude(t, home, pluginpkg.RegistrationEnabled)
	if h.BridgeState != StateUnknown || !strings.Contains(strings.Join(h.Notes, "\n"), "ambiguous bridge: 2 copies") {
		t.Fatalf("state %q notes %v", h.BridgeState, h.Notes)
	}
	home2 := t.TempDir()
	plantClaudeCacheVersion(t, home2, "1.0.0", a)
	plantClaudeCacheVersion(t, home2, "1.0.1", a)
	if h := detectClaude(t, home2, pluginpkg.RegistrationEnabled); h.BridgeState == StateUnknown {
		t.Fatalf("identical copies reported ambiguous: %v", h.Notes)
	}
}

func TestIsOrphanedCacheSeparatesENOENT(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs POSIX permissions as a non-root user")
	}
	dir := t.TempDir()
	if o, err := isOrphanedCache(dir); o || err != nil {
		t.Fatalf("absent marker: %v %v", o, err)
	}
	locked := filepath.Join(dir, "locked")
	if err := os.Mkdir(locked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })
	if _, err := isOrphanedCache(locked); err == nil {
		t.Fatal("permission-denied stat reported as a clean 'not orphaned'")
	}
}

func TestOrphanedCacheIgnoredWhenRegistrationUnknown(t *testing.T) {
	home := t.TempDir()
	plantClaudeCache(t, home, validDoc(bridge.ContractVersion, true), true)
	sim := claudeSim()
	sim.listGarbage = true
	d, err := Detect(testEnvSim(t, home, map[string]*hostSim{"claude": sim}))
	if err != nil {
		t.Fatal(err)
	}
	h := hostByID(t, d, "claude")
	if h.BridgeRegistration != pluginpkg.RegistrationUnknown {
		t.Fatalf("precondition: registration %q, want unknown", h.BridgeRegistration)
	}
	if h.BridgeState != StateAbsent {
		t.Fatalf("orphaned cache counted as the bridge: state %q", h.BridgeState)
	}
}
