package askseat

import (
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestEnvVarFor_MechanicalDerivation(t *testing.T) {
	cases := map[string]string{
		"codex":       "PEER_MODEL_CODEX",
		"gemini":      "PEER_MODEL_GEMINI",
		"claude":      "PEER_MODEL_CLAUDE",
		"my-new-seat": "PEER_MODEL_MY_NEW_SEAT",
	}
	for seat, want := range cases {
		if got := EnvVarFor(seat); got != want {
			t.Errorf("EnvVarFor(%q) = %q, want %q", seat, got, want)
		}
	}
}

func TestResolveModel_DefaultWhenUnset(t *testing.T) {
	model, err := ResolveModel(ModelOptions{Seat: "codex", Getenv: env(nil), Default: "gpt-5.6-terra"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if model != "gpt-5.6-terra" {
		t.Fatalf("got %q, want default", model)
	}
}

func TestResolveModel_Explicit_ReadsNoEnvAndDoesNotWarn(t *testing.T) {
	allEnv := map[string]string{"PEER_MODEL_CODEX": "gpt-5.6-terra", "PEER_MODEL": "gpt-5.5", "CODEX_MODEL": "gpt-5.4"}
	var reads []string
	var warned []string
	model, err := ResolveModel(ModelOptions{
		Seat:     "codex",
		Explicit: "gpt-5.6-sol",
		Getenv: func(key string) string {
			reads = append(reads, key)
			return allEnv[key]
		},
		Warn:    func(w string) { warned = append(warned, w) },
		Default: "gpt-5.6-terra",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if model != "gpt-5.6-sol" {
		t.Fatalf("got %q, want explicit override", model)
	}
	if len(warned) != 0 {
		t.Fatalf("expected no warnings when explicit short-circuits, got %v", warned)
	}
	if len(reads) != 0 {
		t.Fatalf("explicit override must not read env, read %v", reads)
	}
}

func TestResolveModel_NamespacedVarAuthoritative(t *testing.T) {
	model, err := ResolveModel(ModelOptions{
		Seat:    "codex",
		Getenv:  env(map[string]string{"PEER_MODEL_CODEX": "gpt-5.6-sol"}),
		Default: "gpt-5.6-terra",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if model != "gpt-5.6-sol" {
		t.Fatalf("got %q, want namespaced var value", model)
	}
}

func TestResolveModel_LegacyOnly_WarnsOnce(t *testing.T) {
	var warned []string
	model, err := ResolveModel(ModelOptions{
		Seat:    "codex",
		Getenv:  env(map[string]string{"PEER_MODEL": "gpt-5.5"}),
		Warn:    func(w string) { warned = append(warned, w) },
		Default: "gpt-5.6-terra",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if model != "gpt-5.5" {
		t.Fatalf("got %q, want legacy alias value", model)
	}
	if len(warned) != 1 {
		t.Fatalf("expected one deprecation warning when PEER_MODEL resolves, got %v", warned)
	}
	if !strings.Contains(warned[0], "PEER_MODEL") || !strings.Contains(warned[0], "PEER_MODEL_CODEX") {
		t.Fatalf("warning %q must name PEER_MODEL and PEER_MODEL_CODEX", warned[0])
	}
}

func TestResolveModel_SecondOrderAliasWarnsAndIsUsed(t *testing.T) {
	var warned []string
	model, err := ResolveModel(ModelOptions{
		Seat:    "codex",
		Getenv:  env(map[string]string{"CODEX_MODEL": "gpt-5.4"}),
		Warn:    func(w string) { warned = append(warned, w) },
		Default: "gpt-5.6-terra",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if model != "gpt-5.4" {
		t.Fatalf("got %q, want second-order alias value", model)
	}
	if len(warned) != 1 {
		t.Fatalf("expected one deprecation warning when CODEX_MODEL resolves, got %v", warned)
	}
}

func TestResolveModel_LegacyChainAgreement_WarnsExactlyOnce(t *testing.T) {
	var warned []string
	model, err := ResolveModel(ModelOptions{
		Seat:    "codex",
		Getenv:  env(map[string]string{"PEER_MODEL": "gpt-5.6-terra", "CODEX_MODEL": "gpt-5.6-terra"}),
		Warn:    func(w string) { warned = append(warned, w) },
		Default: "gpt-5.6-terra",
	})
	if err != nil {
		t.Fatalf("unexpected error when legacy vars agree: %v", err)
	}
	if model != "gpt-5.6-terra" {
		t.Fatalf("got %q", model)
	}
	if len(warned) != 1 {
		t.Fatalf("expected one deprecation warning when the legacy chain resolves, got %v", warned)
	}
	if !strings.Contains(warned[0], "PEER_MODEL") {
		t.Fatalf("warning %q must name PEER_MODEL, the winning alias", warned[0])
	}
}

func TestResolveModel_NamespacedAndLegacyAgreement_DoesNotWarn(t *testing.T) {
	var warned []string
	model, err := ResolveModel(ModelOptions{
		Seat:    "codex",
		Getenv:  env(map[string]string{"PEER_MODEL_CODEX": "gpt-5.6-terra", "PEER_MODEL": "gpt-5.6-terra"}),
		Warn:    func(w string) { warned = append(warned, w) },
		Default: "gpt-5.6-terra",
	})
	if err != nil {
		t.Fatalf("unexpected error when namespaced and legacy agree: %v", err)
	}
	if model != "gpt-5.6-terra" {
		t.Fatalf("got %q", model)
	}
	if len(warned) != 0 {
		t.Fatalf("expected inert legacy agreement to be silent, got %v", warned)
	}
}

func TestResolveModel_Disagreement_ErrorsWithoutWarning(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
	}{
		{
			name: "namespaced and legacy",
			env:  map[string]string{"PEER_MODEL_CODEX": "gpt-5.6-terra", "PEER_MODEL": "gpt-5.5"},
		},
		{
			name: "legacy chain",
			env:  map[string]string{"PEER_MODEL": "gpt-5.6-terra", "CODEX_MODEL": "gpt-5.5"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var warned []string
			_, err := ResolveModel(ModelOptions{
				Seat:    "codex",
				Getenv:  env(tc.env),
				Warn:    func(w string) { warned = append(warned, w) },
				Default: "gpt-5.6-terra",
			})
			if err == nil {
				t.Fatal("expected a disagreement error")
			}
			if len(warned) != 0 {
				t.Fatalf("disagreement is self-describing and must not warn, got %v", warned)
			}
		})
	}
}

func TestResolveModel_ShippedRepoConfig_IsSilent(t *testing.T) {
	shippedEnv := map[string]string{
		"PEER_MODEL":        "gpt-5.6-terra",
		"PEER_MODEL_CODEX":  "gpt-5.6-terra",
		"PEER_MODEL_GEMINI": "gemini-3.5-flash-medium",
		"GEMINI_MODEL":      "gemini-3.5-flash-medium",
		"JUDGE_MODEL":       "gpt-5.6-terra",
	}
	cases := []struct {
		seat, fallback, want string
	}{
		{seat: "codex", fallback: "gpt-5.6-terra", want: "gpt-5.6-terra"},
		{seat: "gemini", fallback: "gemini-3.5-flash-medium", want: "gemini-3.5-flash-medium"},
		{seat: "claude", fallback: "opus", want: "opus"},
	}
	for _, tc := range cases {
		t.Run(tc.seat, func(t *testing.T) {
			var reads, warned []string
			model, err := ResolveModel(ModelOptions{
				Seat: tc.seat,
				Getenv: func(key string) string {
					reads = append(reads, key)
					return shippedEnv[key]
				},
				Warn:    func(w string) { warned = append(warned, w) },
				Default: tc.fallback,
			})
			if err != nil {
				t.Fatalf("ResolveModel returned error: %v", err)
			}
			if model != tc.want {
				t.Fatalf("model = %q, want %q", model, tc.want)
			}
			if len(warned) != 0 {
				t.Fatalf("shipped config must be silent, got %v", warned)
			}
			for _, key := range reads {
				if key == "JUDGE_MODEL" {
					t.Fatal("JUDGE_MODEL is not an ask-seat alias and must not be read")
				}
			}
		})
	}
}

func TestResolveModel_GeminiLegacyAlias(t *testing.T) {
	var warned []string
	model, err := ResolveModel(ModelOptions{
		Seat:    "gemini",
		Getenv:  env(map[string]string{"GEMINI_MODEL": "gemini-3.6-flash-low"}),
		Warn:    func(w string) { warned = append(warned, w) },
		Default: "gemini-3.5-flash-medium",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if model != "gemini-3.6-flash-low" {
		t.Fatalf("got %q", model)
	}
	if len(warned) != 1 {
		t.Fatalf("expected one deprecation warning when GEMINI_MODEL resolves, got %v", warned)
	}
}

func TestResolveModel_GeminiNamespacedVar(t *testing.T) {
	model, err := ResolveModel(ModelOptions{
		Seat:    "gemini",
		Getenv:  env(map[string]string{"PEER_MODEL_GEMINI": "gemini-3.1-pro-high"}),
		Default: "gemini-3.5-flash-medium",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if model != "gemini-3.1-pro-high" {
		t.Fatalf("got %q", model)
	}
}

func TestResolveModel_ClaudeLegacyAlias_CLAUDE_MODEL(t *testing.T) {
	var warned []string
	model, err := ResolveModel(ModelOptions{
		Seat:    "claude",
		Getenv:  env(map[string]string{"CLAUDE_MODEL": "haiku"}),
		Warn:    func(w string) { warned = append(warned, w) },
		Default: "opus",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if model != "haiku" {
		t.Fatalf("got %q", model)
	}
	if len(warned) != 1 {
		t.Fatalf("expected one deprecation warning when CLAUDE_MODEL resolves, got %v", warned)
	}
}

func TestResolveModel_ClaudeLegacyAlias_PEER_MODEL_CLAUDE_CONSULT(t *testing.T) {
	var warned []string
	model, err := ResolveModel(ModelOptions{
		Seat:    "claude",
		Getenv:  env(map[string]string{"PEER_MODEL_CLAUDE_CONSULT": "sonnet"}),
		Warn:    func(w string) { warned = append(warned, w) },
		Default: "opus",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if model != "sonnet" {
		t.Fatalf("got %q", model)
	}
	if len(warned) != 1 {
		t.Fatalf("expected one deprecation warning when PEER_MODEL_CLAUDE_CONSULT resolves, got %v", warned)
	}
	if !strings.Contains(warned[0], "PEER_MODEL_CLAUDE_CONSULT") || !strings.Contains(warned[0], "PEER_MODEL_CLAUDE") {
		t.Fatalf("warning %q must name PEER_MODEL_CLAUDE_CONSULT and PEER_MODEL_CLAUDE", warned[0])
	}
}

func TestResolveModel_ClaudeNamespacedVar(t *testing.T) {
	model, err := ResolveModel(ModelOptions{
		Seat:    "claude",
		Getenv:  env(map[string]string{"PEER_MODEL_CLAUDE": "opus"}),
		Default: "opus",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if model != "opus" {
		t.Fatalf("got %q", model)
	}
}

func TestResolveModel_ClaudeLegacyChain_PEER_MODEL_CLAUDE_CONSULT_IsMoreAuthoritative(t *testing.T) {
	_, err := ResolveModel(ModelOptions{
		Seat:    "claude",
		Getenv:  env(map[string]string{"PEER_MODEL_CLAUDE_CONSULT": "opus", "CLAUDE_MODEL": "haiku"}),
		Warn:    func(string) {},
		Default: "opus",
	})
	if err == nil {
		t.Fatal("expected a disagreement error")
	}
	if !strings.Contains(err.Error(), "PEER_MODEL_CLAUDE_CONSULT") {
		t.Fatalf("disagreement error must name the more-authoritative alias PEER_MODEL_CLAUDE_CONSULT, got: %v", err)
	}
}

func TestResolveModel_ClaudeNamespacedAndLegacyDisagree(t *testing.T) {
	_, err := ResolveModel(ModelOptions{
		Seat:    "claude",
		Getenv:  env(map[string]string{"PEER_MODEL_CLAUDE": "opus", "PEER_MODEL_CLAUDE_CONSULT": "haiku"}),
		Warn:    func(string) {},
		Default: "opus",
	})
	if err == nil {
		t.Fatal("expected a disagreement error")
	}
	if !strings.Contains(err.Error(), "PEER_MODEL_CLAUDE") {
		t.Fatalf("disagreement error must name PEER_MODEL_CLAUDE as authoritative, got: %v", err)
	}
}
