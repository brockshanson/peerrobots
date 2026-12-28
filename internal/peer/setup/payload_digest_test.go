package setup

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/bridge"
	"github.com/peerrobots/peerrobots/internal/peer/pluginpkg"
)

func installedClaudeDoc(t *testing.T, home string) bridge.CapabilityDoc {
	t.Helper()
	p := filepath.Join(home, ".claude", "plugins", BridgePluginName, "plugins", "peer", filepath.FromSlash(bridge.CapabilityDocumentPath))
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read installed capability document: %v", err)
	}
	var doc bridge.CapabilityDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("installed capability document: %v", err)
	}
	return doc
}

func mustEmitDigest(t *testing.T, payloadDir string) string {
	t.Helper()
	d, err := pluginpkg.EmitDigest(os.DirFS(payloadDir), "claude")
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func installClaudeFrom(t *testing.T, home string, sim *hostSim, payloadDir string) Env {
	t.Helper()
	env := withPayloadEnv(testEnvSim(t, home, map[string]*hostSim{"claude": sim}), payloadDir)
	pl := planWith(t, env, installStep(), registerStep())
	if _, err := Apply(env, pl, ApplyOptions{PayloadDir: payloadDir}); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	return env
}

func TestApplyStampsThePayloadDigestDetectionExpects(t *testing.T) {
	home := t.TempDir()
	payload := fakePayload(t)
	env := installClaudeFrom(t, home, claudeSim(), payload)

	want := mustEmitDigest(t, payload)
	if got := installedClaudeDoc(t, home).PayloadDigest; got != want {
		t.Fatalf("installed payload_digest = %q, want %q", got, want)
	}

	d, err := Detect(env)
	if err != nil {
		t.Fatal(err)
	}
	h := hostByID(t, d, "claude")
	if h.BridgeState != StatePresent || h.Bridge == nil || h.Bridge.PayloadDrift {
		t.Fatalf("same payload: state=%q bridge=%+v, want present without drift", h.BridgeState, h.Bridge)
	}
	pl, err := BuildPlan(env, d, PresetClaude)
	if err != nil {
		t.Fatal(err)
	}
	if s := stepByID(t, pl, "bridge.claude"); s.Effect != EffectNone {
		t.Errorf("same payload: bridge step %q (%s), want none", s.Effect, s.Summary)
	}
	if s := stepByID(t, pl, "bridge.claude.register"); s.Effect != EffectNone {
		t.Errorf("same payload: register step %q (%s), want none", s.Effect, s.Summary)
	}
}

func TestChangedPayloadUnderTheSameContractIsReplaced(t *testing.T) {
	home := t.TempDir()
	sim := claudeSim()
	payloadA := fakePayload(t)
	installClaudeFrom(t, home, sim, payloadA)

	payloadB := fakePayload(t)
	if err := os.WriteFile(filepath.Join(payloadB, "commands", "ask.md"), []byte("# ask\nnew text in v-next\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	digestA, digestB := mustEmitDigest(t, payloadA), mustEmitDigest(t, payloadB)
	if digestA == digestB {
		t.Fatal("fixture: the two payloads digest the same, so this test proves nothing")
	}
	env := withPayloadEnv(testEnvSim(t, home, map[string]*hostSim{"claude": sim}), payloadB)

	d, err := Detect(env)
	if err != nil {
		t.Fatal(err)
	}
	h := hostByID(t, d, "claude")
	if h.Bridge == nil || h.Bridge.Skew != SkewMatched {
		t.Fatalf("fixture: contract should still match, got %+v", h.Bridge)
	}
	if h.BridgeState != StateStale || !h.Bridge.PayloadDrift {
		t.Fatalf("payload changed under the same contract: state=%q drift=%v, want stale with drift", h.BridgeState, h.Bridge.PayloadDrift)
	}
	if h.Bridge.PayloadDigest != digestA || h.Bridge.ExpectedPayloadDigest != digestB {
		t.Errorf("digests = installed %q expected %q, want %q and %q", h.Bridge.PayloadDigest, h.Bridge.ExpectedPayloadDigest, digestA, digestB)
	}

	vr, err := Verify(env, VerifyOptions{Capabilities: []Capability{CapBridgeClaude}})
	if err != nil {
		t.Fatal(err)
	}
	if v := vr.Entries[0]; v.State != StateStale || !strings.Contains(v.Message, "payload") {
		t.Errorf("verify on a drifted bridge: state=%q message %q, want stale naming the payload", v.State, v.Message)
	}

	pl, err := BuildPlan(env, d, PresetClaude)
	if err != nil {
		t.Fatal(err)
	}
	install, register := stepByID(t, pl, "bridge.claude"), stepByID(t, pl, "bridge.claude.register")
	if install.Effect != EffectModify || !strings.Contains(install.Because, "payload digest") {
		t.Fatalf("bridge step = %q because %q, want modify naming the payload digest", install.Effect, install.Because)
	}
	if register.Effect != EffectModify {
		t.Fatalf("register step = %q (%s), want modify: the host still loads its copy of the old tree", register.Effect, register.Summary)
	}

	r, err := Apply(env, planWith(t, env, install, register), ApplyOptions{PayloadDir: payloadB})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if e := entryFor(t, r, "bridge.claude"); e.Outcome != OutcomeApplied {
		t.Errorf("bridge step outcome = %q: %s", e.Outcome, e.Message)
	}
	reg := entryFor(t, r, "bridge.claude.register")
	if reg.Outcome != OutcomeApplied || !strings.Contains(reg.Message, "taken down first") {
		t.Errorf("register outcome = %q message %q, want applied after taking the old registration down", reg.Outcome, reg.Message)
	}
	var uninstalled bool
	for _, c := range sim.calls {
		if len(c) >= 2 && c[0] == "plugin" && c[1] == "uninstall" {
			uninstalled = true
		}
	}
	if !uninstalled {
		t.Error("the host was never asked to uninstall the old registration, so its cached copy was never refreshed")
	}
	if got := installedClaudeDoc(t, home).PayloadDigest; got != digestB {
		t.Errorf("after apply, installed payload_digest = %q, want %q", got, digestB)
	}

	d, err = Detect(env)
	if err != nil {
		t.Fatal(err)
	}
	if h := hostByID(t, d, "claude"); h.BridgeState != StatePresent || h.Bridge.PayloadDrift {
		t.Fatalf("after apply: state=%q drift=%v, want present", h.BridgeState, h.Bridge.PayloadDrift)
	}
	pl, err = BuildPlan(env, d, PresetClaude)
	if err != nil {
		t.Fatal(err)
	}
	if s := stepByID(t, pl, "bridge.claude"); s.Effect != EffectNone {
		t.Errorf("re-plan after repair: bridge step %q, want none", s.Effect)
	}
}

func TestBridgeWithoutAPayloadDigestIsReplacedOnce(t *testing.T) {
	home := t.TempDir()
	plantBridge(t, home, ".claude", validDoc(bridge.ContractVersion, true))
	env := testEnv(t, home,
		map[string]string{"claude": "/usr/bin/claude"},
		map[string]string{"/usr/bin/claude": "2.1.238"})

	d, err := Detect(env)
	if err != nil {
		t.Fatal(err)
	}
	h := hostByID(t, d, "claude")
	if h.BridgeState != StateStale || !h.Bridge.PayloadDrift || h.Bridge.PayloadDigest != "" {
		t.Fatalf("legacy bridge: state=%q bridge=%+v, want stale with drift and no installed digest", h.BridgeState, h.Bridge)
	}
	var noted bool
	for _, n := range h.Notes {
		noted = noted || strings.Contains(n, "no payload digest")
	}
	if !noted {
		t.Errorf("notes %q do not say the bridge predates payload digests", h.Notes)
	}

	plantBridge(t, home, ".claude", currentDoc(t, "claude"))
	d, err = Detect(env)
	if err != nil {
		t.Fatal(err)
	}
	if h := hostByID(t, d, "claude"); h.BridgeState != StatePresent {
		t.Fatalf("after stamping: state=%q, want present", h.BridgeState)
	}
}

func TestHostThatKeepsAStaleCacheIsNotReportedCurrent(t *testing.T) {
	home := t.TempDir()
	payloadA := fakePayload(t)
	sim := claudeSim()
	installClaudeFrom(t, home, sim, payloadA)

	cacheDoc := filepath.Join(home, ".claude", "plugins", "cache", "peerrobots", "peer", "1.0.0", filepath.FromSlash(bridge.CapabilityDocumentPath))
	if err := os.MkdirAll(filepath.Dir(cacheDoc), 0o755); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(installedClaudeDoc(t, home))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cacheDoc, raw, 0o644); err != nil {
		t.Fatal(err)
	}

	payloadB := fakePayload(t)
	if err := os.WriteFile(filepath.Join(payloadB, "commands", "ask.md"), []byte("# ask\nchanged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := withPayloadEnv(testEnvSim(t, home, map[string]*hostSim{"claude": sim}), payloadB)
	d, err := Detect(env)
	if err != nil {
		t.Fatal(err)
	}
	pl, err := BuildPlan(env, d, PresetClaude)
	if err != nil {
		t.Fatal(err)
	}
	r, _ := Apply(env, planWith(t, env, stepByID(t, pl, "bridge.claude"), stepByID(t, pl, "bridge.claude.register")), ApplyOptions{PayloadDir: payloadB})
	reg := entryFor(t, r, "bridge.claude.register")
	if reg.State != StateStale || !strings.Contains(reg.Message, "not the one just installed") {
		t.Fatalf("register with a host that kept its old cache: state=%q outcome=%q message %q, want a stale failure naming the cache", reg.State, reg.Outcome, reg.Message)
	}
}

func TestCodexTreeInstallStampsTheShippedTreesDigest(t *testing.T) {
	home := t.TempDir()
	sim := registeredCodexSim()
	sim.reg = pluginpkg.RegistrationAbsent
	sim.marketplaceAdded = false
	env := testEnvSim(t, home, map[string]*hostSim{"codex": sim})

	src, err := ResolveCodexTreeSource(env, "")
	if err != nil {
		t.Fatal(err)
	}
	want, err := checkedInTreeDigest(src.FS, "codex")
	if err != nil {
		t.Fatal(err)
	}

	install := Step{ID: "bridge.codex", Kind: "plugin_tree_install", Host: "codex", Capability: CapBridgeCodex, Effect: EffectCreate, Summary: "copy the tree", Reversible: true}
	register := Step{ID: "bridge.codex.register", Kind: "plugin_register", Host: "codex", Capability: CapBridgeCodex, Effect: EffectCreate, Summary: "register", Reversible: true}
	if _, err := Apply(env, planWith(t, env, install, register), ApplyOptions{}); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	d, err := Detect(env)
	if err != nil {
		t.Fatal(err)
	}
	h := hostByID(t, d, "codex")
	if h.Bridge == nil || h.Bridge.PayloadDigest != want {
		t.Fatalf("codex installed payload_digest = %+v, want %q", h.Bridge, want)
	}
	if h.BridgeState != StatePresent || h.Bridge.PayloadDrift {
		t.Fatalf("codex after install: state=%q drift=%v, want present", h.BridgeState, h.Bridge.PayloadDrift)
	}
}

func TestFailedReinstallAfterTakeDownSaysTheHostLostItsRegistration(t *testing.T) {
	home := t.TempDir()
	sim := claudeSim()
	installClaudeFrom(t, home, sim, fakePayload(t))

	payloadB := fakePayload(t)
	if err := os.WriteFile(filepath.Join(payloadB, "commands", "ask.md"), []byte("# ask\nchanged again\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	env := withPayloadEnv(testEnvSim(t, home, map[string]*hostSim{"claude": sim}), payloadB)
	d, err := Detect(env)
	if err != nil {
		t.Fatal(err)
	}
	pl, err := BuildPlan(env, d, PresetClaude)
	if err != nil {
		t.Fatal(err)
	}
	frozen := planWith(t, env, stepByID(t, pl, "bridge.claude"), stepByID(t, pl, "bridge.claude.register"))
	sim.failVerb = "plugin install peer@peerrobots --scope user"
	r, _ := Apply(env, frozen, ApplyOptions{PayloadDir: payloadB})
	reg := entryFor(t, r, "bridge.claude.register")
	if reg.Outcome != OutcomeFailed {
		t.Fatalf("register outcome = %q, want failed: the host refused the reinstall", reg.Outcome)
	}
	if !strings.Contains(reg.Message, "not restored") || !strings.Contains(reg.Message, "the host refused") {
		t.Fatalf("register message %q must say the old registration is gone AND keep the host's own complaint", reg.Message)
	}
}

func plantClaudeCache(t *testing.T, home string, doc bridge.CapabilityDoc, orphaned bool) {
	t.Helper()
	dir := filepath.Join(home, ".claude", "plugins", "cache", "peerrobots", "peer", "1.0.0")
	p := filepath.Join(dir, filepath.FromSlash(bridge.CapabilityDocumentPath))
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
	if orphaned {
		if err := os.WriteFile(filepath.Join(dir, orphanedCacheMarker), []byte("1793149999999\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestReinstallAfterUninstallIgnoresClaudesOrphanedCache(t *testing.T) {
	home := t.TempDir()
	payload := fakePayload(t)
	doc := validDoc(bridge.ContractVersion, true)
	doc.PayloadDigest = mustEmitDigest(t, payload)
	plantClaudeCache(t, home, doc, true)
	sim := claudeSim()
	env := withPayloadEnv(testEnvSim(t, home, map[string]*hostSim{"claude": sim}), payload)

	d, err := Detect(env)
	if err != nil {
		t.Fatal(err)
	}
	if h := hostByID(t, d, "claude"); h.BridgeState != StateAbsent {
		t.Fatalf("only an orphaned cache on disk: bridge state %q, want absent", h.BridgeState)
	}
	pl, err := BuildPlan(env, d, PresetClaude)
	if err != nil {
		t.Fatal(err)
	}
	install, register := stepByID(t, pl, "bridge.claude"), stepByID(t, pl, "bridge.claude.register")
	if install.Effect != EffectCreate || register.Effect != EffectCreate {
		t.Fatalf("fresh plan over an orphaned cache: bridge %q register %q, want create/create", install.Effect, register.Effect)
	}
	r, err := Apply(env, planWith(t, env, install, register), ApplyOptions{PayloadDir: payload})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	for _, id := range []string{"bridge.claude", "bridge.claude.register"} {
		if e := entryFor(t, r, id); e.Outcome != OutcomeApplied {
			t.Errorf("%s outcome %q: %s", id, e.Outcome, e.Message)
		}
	}
}

func TestUnorphanedCacheStillCountsAsInstalled(t *testing.T) {
	home := t.TempDir()
	payload := fakePayload(t)
	doc := validDoc(bridge.ContractVersion, true)
	doc.PayloadDigest = mustEmitDigest(t, payload)
	plantClaudeCache(t, home, doc, false)
	sim := claudeSim()
	sim.reg = pluginpkg.RegistrationEnabled
	env := withPayloadEnv(testEnvSim(t, home, map[string]*hostSim{"claude": sim}), payload)
	d, err := Detect(env)
	if err != nil {
		t.Fatal(err)
	}
	if h := hostByID(t, d, "claude"); h.BridgeState != StatePresent {
		t.Fatalf("a live cache copy: bridge state %q, want present", h.BridgeState)
	}
}
