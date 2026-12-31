package main

import (
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/bead"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
	"github.com/peerrobots/peerrobots/internal/peer/fence"
	"github.com/peerrobots/peerrobots/internal/peer/registry"
	"github.com/peerrobots/peerrobots/internal/peer/resultread"
)

func TestResolveHireActor(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if a, e := resolveHireActor("", nil, env(map[string]string{"PEER_HIRE_NO_BEAD": "1"})); a != "" || e != nil {
		t.Fatal("no-bead hire must not need an actor", a, e)
	}
	row := &registry.Row{BeadActor: "minted/peer-hire"}
	if a, e := resolveHireActor("", row, env(map[string]string{bead.ActorEnv: "later/other"})); a != "minted/peer-hire" || e != nil {
		t.Fatal("later writes must reuse the row's actor", a, e)
	}
	if a, e := resolveHireActor("", row, env(map[string]string{"PEER_HIRE_NO_BEAD": "1"})); a != "minted/peer-hire" || e != nil {
		t.Fatal("stored shared row must ignore a later local-only environment switch", a, e)
	}
	local := &registry.Row{BeadActor: "minted/peer-hire", Ledger: registry.LedgerSkippedDevBuild}
	if a, e := resolveHireActor("", local, env(map[string]string{bead.ActorEnv: "later/other"})); a != "" || e != nil {
		t.Fatal("stored local-only row must not resolve an actor", a, e)
	}
	if a, e := resolveHireActor("", &registry.Row{}, env(map[string]string{bead.ActorEnv: "lane/x"})); a != "lane/x" || e != nil {
		t.Fatal("a row with no actor falls back to the launcher's", a, e)
	}
	if _, e := resolveHireActor("", nil, env(map[string]string{"USER": "ann"})); e == nil || !strings.HasPrefix(e.Error(), bead.ActorRequiredCode) {
		t.Fatal("missing actor not refused", e)
	}
	if _, e := resolveHireActor("ann", nil, env(map[string]string{"USER": "ann"})); e == nil || !strings.HasPrefix(e.Error(), bead.ActorIsOperatorCode) {
		t.Fatal("bare owner name not refused", e)
	}
}

func TestExtractActorFlag(t *testing.T) {
	a, rest, e := extractActorFlag([]string{"codex", "--actor", "x/y", "brief", "--", "--actor", "z"})
	if e != nil || a != "x/y" || strings.Join(rest, " ") != "codex brief -- --actor z" {
		t.Fatal(a, rest, e)
	}
	if _, _, e := extractActorFlag([]string{"--actor"}); e == nil {
		t.Fatal("--actor with no value accepted")
	}
	if _, _, e := extractActorFlag([]string{"--actor="}); e == nil {
		t.Fatal("empty --actor= accepted")
	}
}

func TestReceiptPrintsTheHireActor(t *testing.T) {
	registryRoot, _, _ := resultFixture(t, "eng_actor", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "ok"})
	if _, err := registry.Update(registryRoot, "eng_actor", func(r *registry.Row) error {
		r.BeadActor = "lane/peer-hire"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr := receiptRun(t, "receipt", "eng_actor")
	if code != exitOK || !strings.Contains(stdout, "bead actor  lane/peer-hire\n") {
		t.Fatalf("exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, _ = receiptRun(t, "receipt", "eng_actor", "--json")
	if code != exitOK || !strings.Contains(stdout, `"bead_actor": "lane/peer-hire"`) {
		t.Fatalf("json receipt lacks bead_actor: %s", stdout)
	}
}

func TestHireTokenClassifierAcceptsActor(t *testing.T) {
	for _, args := range [][]string{{"codex", "b", "--actor", "x/y"}, {"codex", "b", "--actor=x/y"}} {
		if _, _, err := classifyCLITokens(args, "hire"); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
	}
}

func TestReceiptMarksAnUnfencedHire(t *testing.T) {
	registryRoot, envelopeRoot, _ := resultFixture(t, "eng_unfenced", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "ok"})
	if _, err := registry.Update(registryRoot, "eng_unfenced", func(r *registry.Row) error {
		r.Verb = "hire"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := registry.TrustAll(registryRoot); err != nil {
		t.Fatal(err)
	}
	env, _, _, err := resultread.LoadTurn(envelopeRoot, "eng_unfenced", 1)
	if err != nil {
		t.Fatal(err)
	}
	env.Fence = fence.Profile{
		fence.SlatFS:  {Mode: "worktree", Enforcement: fence.Honor, HonorReason: fence.ReasonUnmeasured},
		fence.SlatNet: {Mode: "deny", Enforcement: fence.Honor, HonorReason: fence.ReasonUnmeasured},
	}
	if _, _, err := envelope.Store(envelopeRoot, env); err != nil {
		t.Fatal(err)
	}
	for _, verb := range []string{"hire", "ask"} {
		if _, err := registry.Update(registryRoot, "eng_unfenced", func(r *registry.Row) error {
			r.Verb = verb
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := registry.TrustAll(registryRoot); err != nil {
			t.Fatal(err)
		}
		code, stdout, stderr := receiptRun(t, "receipt", "eng_unfenced")
		if code != exitOK || !strings.Contains(stdout, "not enforced  writes, net\n") {
			t.Fatalf("%s: exit=%d stdout=%q stderr=%q", verb, code, stdout, stderr)
		}
	}
}

func TestHireReceiptAndResultDiscloseOutsideFenceGateCertification(t *testing.T) {
	registryRoot, _, _ := resultFixture(t, "eng_hire_gate_certification", registry.StateIdle,
		fixtureTurn{turn: 1, status: envelope.StatusSuccess, body: "ok"})
	if _, err := registry.Update(registryRoot, "eng_hire_gate_certification", func(r *registry.Row) error {
		r.Verb = "hire"
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	code, stdout, stderr := receiptRun(t, "receipt", "eng_hire_gate_certification")
	if code != exitOK || stderr != "" || !strings.Contains(flatText(stdout), "gates "+gatesNotRun) {
		t.Fatalf("hire receipt exit=%d stdout=%q stderr=%q, want certification notice", code, stdout, stderr)
	}

	code, stdout, stderr = resultRun(t, "eng_hire_gate_certification")
	if code != exitOK || stdout != "ok\n" || !strings.Contains(flatText(stderr), "gates "+gatesNotRun) {
		t.Fatalf("hire result exit=%d stdout=%q stderr=%q, want certification notice", code, stdout, stderr)
	}
}
