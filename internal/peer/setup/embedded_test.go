package setup

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/bridge"
)

func TestApplyWithNoCheckoutInstallsFromTheEmbeddedCopy(t *testing.T) {
	home := t.TempDir()
	sim := claudeSim()
	sim.version = "2.1.238"
	env := testEnvSim(t, home, map[string]*hostSim{"claude": sim})

	noCheckout := t.TempDir()
	t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(noCheckout))
	chdir(t, noCheckout)

	pl := planWith(t, env, installStep(), registerStep())
	r, err := Apply(env, pl, ApplyOptions{AllowDrift: true})
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	e := r.Entries[0]
	if e.Outcome != OutcomeApplied || e.State != StatePresent {
		t.Fatalf("outcome/state = %q/%q, want applied/present — an installed peer-setup still cannot install a bridge without a checkout: %s",
			e.Outcome, e.State, e.Message)
	}

	detail := e.Provenance.Detail
	if !strings.Contains(detail, "from this peer-setup binary's embedded copy") {
		t.Errorf("provenance detail does not say the payload came from the binary:\n%s", detail)
	}
	// The SOURCE half of the line must name the binary, not a scratch
	// directory. (The destination naturally sits under the test's temp
	// home, so this looks only at the text before " into ".)
	source := detail
	if i := strings.Index(detail, " into "); i >= 0 {
		source = detail[:i]
	}
	if strings.Contains(source, os.TempDir()) {
		t.Errorf("provenance names a temp directory as the source — gone by the time anyone reads the receipt:\n%s", detail)
	}

	// End to end: the hook the payload ships has to still be
	// executable on the other side of an embed.FS's 0444.
	script := filepath.Join(home, ".claude", "plugins", BridgePluginName, "plugins", "peer", "scripts", "session-reconcile.sh")
	info, err := os.Stat(script)
	if err != nil {
		t.Fatalf("stat the installed hook script: %v", err)
	}
	// NTFS has no exec bit, so the windows plugin runs this hook in exec
	// form (`peer status --session-hook`), not the script.
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o111 == 0 {
		t.Errorf("installed %s with mode %o — the SessionStart hook cannot run", script, info.Mode().Perm())
	}

	if _, err := os.Stat(filepath.Join(home, ".claude", "plugins", BridgePluginName, "plugins", "peer",
		filepath.FromSlash(bridge.CapabilityDocumentPath))); err != nil {
		t.Fatalf("no capability document in the embedded-source install: %v", err)
	}
	vr, err := Verify(env, VerifyOptions{Capabilities: []Capability{CapBridgeClaude}})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if got := vr.Entries[0].State; got != StatePresent {
		t.Errorf("verify reports the embedded-source bridge %q: %s", got, vr.Entries[0].Message)
	}
	if got := vr.Entries[0].Provenance.Method; got != MethodFunctional {
		t.Errorf("verify proved the bridge by %q, want %q", got, MethodFunctional)
	}
}

func TestEmbeddedIsTheLASTResortNotTheFirst(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)
	chdir(t, t.TempDir())

	payload := fakePayload(t)

	explicit, err := ResolvePayloadSource(env, payload)
	if err != nil {
		t.Fatalf("explicit resolution: %v", err)
	}
	if explicit.Embedded() || explicit.Dir != payload {
		t.Errorf("an explicit --payload resolved to %q (embedded=%v); the flag must win", explicit.Origin, explicit.Embedded())
	}

	envd := testEnv(t, home, nil, nil)
	envd.Getenv = func(k string) string {
		if k == PayloadEnvVar {
			return payload
		}
		return ""
	}
	fromEnv, err := ResolvePayloadSource(envd, "")
	if err != nil {
		t.Fatalf("env resolution: %v", err)
	}
	if fromEnv.Embedded() || fromEnv.Dir != payload {
		t.Errorf("$%s resolved to %q (embedded=%v); the env var must beat the embedded copy", PayloadEnvVar, fromEnv.Origin, fromEnv.Embedded())
	}

	checkout := t.TempDir()
	if err := os.WriteFile(filepath.Join(checkout, "go.mod"), []byte("module x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(checkout, payloadRelPath), 0o755); err != nil {
		t.Fatal(err)
	}
	chdir(t, checkout)
	fromCheckout, err := ResolvePayloadSource(env, "")
	if err != nil {
		t.Fatalf("checkout resolution: %v", err)
	}
	if fromCheckout.Embedded() {
		t.Errorf("a checkout was present and resolution still used the embedded copy (%q)", fromCheckout.Origin)
	}
}
