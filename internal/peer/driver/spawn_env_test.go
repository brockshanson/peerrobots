package driver

import (
	"errors"
	"reflect"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/role"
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

func TestSpawnEnvExceptions_OnlyClaudesSetupToken(t *testing.T) {
	for seat, names := range spawnEnvExceptions {
		for name := range names {
			if seat != "claude" || name != "CLAUDE_CODE_OAUTH_TOKEN" {
				t.Errorf("%s may receive %s, want no exception but claude's own setup token", seat, name)
			}
		}
	}
}

func TestFinalizeSpawnEnv_OnlyClaudeMayHoldItsSetupToken(t *testing.T) {
	credentials := []string{"ACME_API_KEY", "ACME_TOKEN", "ACME_SECRET", "ACME_PASSWORD", "ACME_CREDENTIALS", "AWS_REGION", "CLAUDE_CODE_MESSAGING_TOKEN"}
	for name := range fixedCredentialEnvNames {
		credentials = append(credentials, name)
	}
	for _, seat := range []SeatID{"claude", "codex", "gemini", "copilot", "doctor", ""} {
		for _, name := range credentials {
			_, err := FinalizeSpawnEnv(seat, []string{"PATH=/bin", name + "=planted"})
			if allowed := seat == "claude" && name == "CLAUDE_CODE_OAUTH_TOKEN"; (err == nil) != allowed {
				t.Errorf("%q with %s: %v", seat, name, err)
			}
		}
	}
}

func TestWithCallerReplacesInheritedIdentityAndLimits(t *testing.T) {
	env := []string{"LANG=C", "PEER_CALLER_LIMITS=stale", "peer_parent_engagement_id=stale", "PATH=/bin", "peer_caller_limits=duplicate"}
	original := append([]string(nil), env...)
	caller := role.Caller{ID: "eng_01jq4z8k7m3fa9x2vb6ncwe7av", Limits: role.UnstatedLimits()}
	caller.Limits["write"] = "scratch"
	want := append([]string{"LANG=C", "PATH=/bin"}, caller.Env()...)
	if got := WithCaller(env, &Engagement{Caller: caller}); !reflect.DeepEqual(got, want) {
		t.Fatalf("seat received %q, want only its own grant in %q", got, want)
	}
	for _, launch := range []*Engagement{nil, {}} {
		if got := WithCaller(env, launch); !reflect.DeepEqual(got, []string{"LANG=C", "PATH=/bin"}) {
			t.Errorf("inherited a previous grant: %q", got)
		}
	}
	if !reflect.DeepEqual(env, original) {
		t.Fatalf("changed another launcher's input: %q", env)
	}
}
