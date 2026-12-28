package setup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClassifySplitsUnauthorizedFromUnhealthy(t *testing.T) {
	code := func(n int) *int { return &n }

	cases := []struct {
		name     string
		exit     *int
		output   string
		runErr   error
		want     State
		wantKind Outcome
	}{
		{
			name: "clean exit is present",
			exit: code(0), output: "claude 2.1.238",
			want: StatePresent, wantKind: OutcomeUnchanged,
		},
		{
			name: "expired oauth is unauthorized, not unhealthy",
			exit: code(1), output: "Failed to authenticate: OAuth session expired and could not be refreshed",
			want: StateUnauthorized, wantKind: OutcomeUnavailable,
		},
		{
			name: "credits wall is unauthorized — the tool works, the account will not let it",
			exit: code(1), output: "API Error: Usage credits required for 1M context",
			want: StateUnauthorized, wantKind: OutcomeUnavailable,
		},
		{
			name: "gemini free-tier refusal is unauthorized",
			exit: code(1), output: "IneligibleTierError: please migrate to Antigravity",
			want: StateUnauthorized, wantKind: OutcomeUnavailable,
		},
		{
			name: "generic 401 is unauthorized",
			exit: code(1), output: "request failed with status 401",
			want: StateUnauthorized, wantKind: OutcomeUnavailable,
		},
		{
			name: "case does not matter",
			exit: code(1), output: "NOT LOGGED IN",
			want: StateUnauthorized, wantKind: OutcomeUnavailable,
		},
		{
			name: "a non-auth failure is unhealthy",
			exit: code(2), output: "panic: runtime error: invalid memory address",
			want: StateUnhealthy, wantKind: OutcomeFailed,
		},
		{
			name: "an empty failure is unhealthy, not unauthorized",
			exit: code(127), output: "",
			want: StateUnhealthy, wantKind: OutcomeFailed,
		},
		{
			name: "a binary that will not execute is unavailable",
			exit: nil, output: "", runErr: os.ErrPermission,
			want: StateUnavailable, wantKind: OutcomeUnavailable,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := probeResult{argv: []string{"claude", "--version"}, output: tc.output, exitCode: tc.exit, err: tc.runErr}
			got, outcome, msg := classify(p, "Claude Code", "/usr/local/bin/claude")
			if got != tc.want {
				t.Fatalf("state = %q, want %q (output %q)", got, tc.want, tc.output)
			}
			if outcome != tc.wantKind {
				t.Fatalf("outcome = %q, want %q", outcome, tc.wantKind)
			}
			if msg == "" {
				t.Fatal("classify returned no message; an operator gets no action from a bare state")
			}
			if got == StateUnauthorized && !strings.Contains(msg, "not signed in") {
				t.Fatalf("unauthorized message does not disclaim peer fault: %s", msg)
			}
		})
	}
}

func TestClassifyOnlyFunctionalProducesProbeOnlyStates(t *testing.T) {
	code := 1
	p := probeResult{argv: []string{"claude", "--version"}, output: "not logged in", exitCode: &code}

	state, _, _ := classify(p, "Claude Code", "/bin/claude")
	if !state.ProbeOnly() {
		t.Fatalf("state %q is not probe-only; the test fixture no longer exercises the invariant", state)
	}
	prov := p.provenance("2026-08-21T00:00:00Z")
	if !prov.Method.ProvesFunction() {
		t.Fatalf("a probe-only state was recorded with method %q, which cannot have observed it", prov.Method)
	}
}

func TestProvenanceRecordsAReproducibleCheck(t *testing.T) {
	code := 0
	p := probeResult{argv: []string{"/usr/local/bin/claude", "--version"}, output: "2.1.238", exitCode: &code}
	prov := p.provenance("2026-08-21T00:00:00Z")

	if len(prov.Command) != 2 || prov.Command[0] != "/usr/local/bin/claude" {
		t.Fatalf("provenance command = %v, want the full argv", prov.Command)
	}
	if prov.ExitCode == nil || *prov.ExitCode != 0 {
		t.Fatal("provenance dropped the exit code; 0 and 'no probe ran' must not be the same value")
	}
	if prov.Evidence != "2.1.238" {
		t.Fatalf("provenance evidence = %q, want the probe output", prov.Evidence)
	}
}

func TestEvidenceIsBounded(t *testing.T) {
	huge := strings.Repeat("x", EvidenceLimit*3)
	got := boundEvidence(huge)
	if len(got) <= EvidenceLimit {
		t.Fatalf("bounded evidence is %d bytes, expected the marker to push it just past the limit", len(got))
	}
	if len(got) > EvidenceLimit+32 {
		t.Fatalf("bounded evidence is %d bytes, far past the %d limit", len(got), EvidenceLimit)
	}
	if !strings.Contains(got, "truncated") {
		t.Fatal("evidence was truncated silently; a reader would believe they have the whole answer")
	}
}

func TestVerifyProducesFunctionalProvenanceForHosts(t *testing.T) {
	home := t.TempDir()
	claudeCmd := writeExecutable(t, home, "claude")
	env := testEnv(t, home,
		map[string]string{"claude": claudeCmd},
		map[string]string{claudeCmd: "2.1.238"})

	r, err := Verify(env, VerifyOptions{Capabilities: []Capability{CapBridgeClaude}})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if len(r.Entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(r.Entries))
	}
	e := r.Entries[0]

	if e.State != StateAbsent {
		t.Fatalf("state = %q, want absent (host healthy, no bridge document)", e.State)
	}
	if e.Provenance.Method != MethodDocument {
		t.Fatalf("method = %q, want document", e.Provenance.Method)
	}
	if !strings.Contains(e.Message, "peer-setup apply") {
		t.Fatalf("message gives no remedy: %s", e.Message)
	}
}

func TestVerifyReportsUnauthorizedHostWithoutBlamingPeer(t *testing.T) {
	home := t.TempDir()
	claudeCmd := writeExecutable(t, home, "claude")

	env := testEnv(t, home, map[string]string{"claude": claudeCmd}, nil)
	env.Run = func(name string, args ...string) ([]byte, error) {
		return []byte("Failed to authenticate: OAuth session expired"), exitErrorFor(t, 1)
	}
	// Detection classifies a failing version query as unavailable, so
	// point verify at a host detection that IS present by letting
	// detection succeed first.
	detectEnv := testEnv(t, home, map[string]string{"claude": claudeCmd}, map[string]string{claudeCmd: "2.1.238"})
	d, err := Detect(detectEnv)
	if err != nil {
		t.Fatal(err)
	}

	e := verifyBridge(env, d, "claude", Entry{Capability: CapBridgeClaude, Provenance: Provenance{At: "2026-08-21T00:00:00Z"}})
	if e.State != StateUnauthorized {
		t.Fatalf("state = %q, want unauthorized", e.State)
	}
	if e.Provenance.Method != MethodFunctional {
		t.Fatalf("method = %q, want functional — nothing else could have observed this", e.Provenance.Method)
	}
	if strings.Contains(strings.ToLower(e.Message), "peer failed") {
		t.Fatalf("message blames peer for a provider credential problem: %s", e.Message)
	}
}

func TestReceiptHealthyTreatsUnknownAsNotHealthy(t *testing.T) {
	for _, st := range []State{StateUnknown, StateUnauthorized, StateUnhealthy, StateAbsent, StateUnavailable, StateStale} {
		r := Receipt{Entries: []Entry{{State: st}}}
		if ReceiptHealthy(r) {
			t.Errorf("ReceiptHealthy with a %q entry = true, want false", st)
		}
	}
	if !ReceiptHealthy(Receipt{Entries: []Entry{{State: StatePresent}}}) {
		t.Error("ReceiptHealthy with only present entries = false, want true")
	}
}

func TestVerifyNeverRecordsCredentialMaterial(t *testing.T) {
	home := t.TempDir()
	claudeCmd := writeExecutable(t, home, "claude")

	secret := "sk-ant-SUPERSECRET-DO-NOT-COPY"
	env := testEnv(t, home,
		map[string]string{"claude": claudeCmd},
		map[string]string{claudeCmd: "2.1.238"})
	env.Getenv = func(string) string { return secret }

	r, err := Verify(env, VerifyOptions{Capabilities: []Capability{CapBridgeClaude, CapRuntime}})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	raw, err := marshalReceipt(r)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), secret) {
		t.Fatalf("the receipt carries a value read from the environment:\n%s", raw)
	}
}

func TestDefaultReceiptPathIsHomeAnchored(t *testing.T) {
	home := t.TempDir()
	env := testEnv(t, home, nil, nil)

	first, err := DefaultReceiptPath(env)
	if err != nil {
		t.Fatal(err)
	}
	chdir(t, t.TempDir())
	second, err := DefaultReceiptPath(env)
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("receipt path moved with the working directory:\n %s\n %s", first, second)
	}
	if want := filepath.Join(home, ReceiptRelPath); first != want {
		t.Fatalf("receipt path = %s, want %s", first, want)
	}
}
