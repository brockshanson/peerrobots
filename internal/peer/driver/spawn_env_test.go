package driver

import (
	"errors"
	"reflect"
	"testing"
)

func TestFinalizeSpawnEnv_RejectsEveryCredentialShape(t *testing.T) {
	env := []string{
		"PATH=/bin",
		"ACME_API_KEY=key",
		"ACME_TOKEN=token",
		"ACME_SECRET=secret",
		"ACME_PASSWORD=password",
		"ACME_CREDENTIALS=credentials",
		"AWS_REGION=us-east-1",
		"ANTHROPIC_API_KEY=anthropic",
		"GOOGLE_APPLICATION_CREDENTIALS=/key.json",
		"CLAUDE_CODE_OAUTH_TOKEN=oauth",
		"ANTHROPIC_AUTH_TOKEN=auth",
		"OPENAI_API_KEY=openai",
		"CODEX_API_KEY=codex",
		"GEMINI_API_KEY=gemini",
		"GH_TOKEN=gh",
		"GITHUB_TOKEN=github",
		"COPILOT_GITHUB_TOKEN=copilot",
	}
	got, err := FinalizeSpawnEnv("codex", env)
	var denied *SecretEnvError
	if !errors.As(err, &denied) {
		t.Fatalf("FinalizeSpawnEnv error = %v, want SecretEnvError", err)
	}
	if denied.Seat != "codex" {
		t.Fatalf("denied seat = %q, want codex", denied.Seat)
	}
	if want := []string{"PATH=/bin"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("scrubbed env = %v, want %v", got, want)
	}
}

func TestFinalizeSpawnEnv_AllowsOrdinaryEnvironment(t *testing.T) {
	env := []string{"PATH=/bin", "HOME=/tmp", "LANG=C"}
	got, err := FinalizeSpawnEnv("gemini", env)
	if err != nil {
		t.Fatalf("FinalizeSpawnEnv: %v", err)
	}
	if !reflect.DeepEqual(got, env) {
		t.Fatalf("env = %v, want %v", got, env)
	}
}

func TestSpawnEnvExceptions_EmptyToday(t *testing.T) {
	for seat, names := range spawnEnvExceptions {
		if len(names) != 0 {
			t.Fatalf("%s exceptions = %v, want no credential exceptions", seat, names)
		}
	}
}
