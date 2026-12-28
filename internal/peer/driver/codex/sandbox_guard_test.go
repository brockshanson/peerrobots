package codex

import (
	"errors"
	"strings"
	"testing"
)

func TestClassifySandboxViability_Viable(t *testing.T) {
	v, reason := classifySandboxViability([]byte("some preamble\nPROBE_RC=0\n"), nil)
	if v != sandboxViable {
		t.Fatalf("expected sandboxViable, got %v (reason %q)", v, reason)
	}
	if reason != "" {
		t.Fatalf("expected empty reason for the viable case, got %q", reason)
	}
}

func TestClassifySandboxViability_Nested(t *testing.T) {
	for _, sig := range []string{"sandbox_apply", "Operation not permitted"} {
		out := []byte("codex: sandbox_apply failed: " + sig + ": denied")
		v, reason := classifySandboxViability(out, nil)
		if v != sandboxNested {
			t.Fatalf("signature %q: expected sandboxNested, got %v (reason %q)", sig, v, reason)
		}
		if !strings.Contains(reason, sig) {
			t.Fatalf("signature %q: expected reason to name the matched signature, got %q", sig, reason)
		}
	}
}

func TestClassifySandboxViability_UnknownFailure(t *testing.T) {
	cases := []struct {
		name string
		out  []byte
		err  error
	}{
		{"empty output, no error", []byte(""), nil},
		{"unrelated garbage output", []byte("codex: unexpected internal error 137"), nil},
		{"exec error, no sentinel", []byte(""), errors.New("exec: \"codex\": executable file not found in $PATH")},
	}
	for _, c := range cases {
		v, reason := classifySandboxViability(c.out, c.err)
		if v != sandboxUnknownFailure {
			t.Fatalf("%s: expected sandboxUnknownFailure, got %v (reason %q)", c.name, v, reason)
		}
		if reason == "" && c.err == nil && len(c.out) == 0 {
			continue
		}
	}
}

func TestDetectNestedSandboxEnv_O4a(t *testing.T) {
	fake := func(vals map[string]string) func(string) string {
		return func(k string) string { return vals[k] }
	}

	nested, reason := detectNestedSandboxEnv(fake(map[string]string{"CODEX_SANDBOX": "seatbelt"}))
	if !nested {
		t.Fatal("expected CODEX_SANDBOX=seatbelt to be detected as nested")
	}
	if !strings.Contains(reason, "CODEX_SANDBOX") {
		t.Fatalf("expected reason to name the marker, got %q", reason)
	}

	nested, reason = detectNestedSandboxEnv(fake(map[string]string{"CODEX_SANDBOX_NETWORK_DISABLED": "1"}))
	if !nested {
		t.Fatal("expected CODEX_SANDBOX_NETWORK_DISABLED=1 to be detected as nested")
	}
	if !strings.Contains(reason, "CODEX_SANDBOX_NETWORK_DISABLED") {
		t.Fatalf("expected reason to name the marker, got %q", reason)
	}

	nested, reason = detectNestedSandboxEnv(fake(map[string]string{}))
	if nested {
		t.Fatalf("expected no markers to report not-nested, got nested with reason %q", reason)
	}
	if reason != "" {
		t.Fatalf("expected empty reason when not nested, got %q", reason)
	}
}

func TestRequireFenceProbesEnabled_D8(t *testing.T) {
	fake := func(v string) func(string) string {
		return func(k string) string {
			if k == "PEER_TEST_REQUIRE_FENCE_PROBES" {
				return v
			}
			return ""
		}
	}
	cases := []struct {
		val  string
		want bool
	}{
		{"1", true},
		{"", false},
		{"0", false},
		{"true", false},
		{"yes", false},
	}
	for _, c := range cases {
		if got := requireFenceProbesEnabled(fake(c.val)); got != c.want {
			t.Fatalf("requireFenceProbesEnabled(%q)=%v, want %v", c.val, got, c.want)
		}
	}
}
