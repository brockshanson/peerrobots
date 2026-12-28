package codex

import (
	"context"
	"errors"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envallow"
	"github.com/peerrobots/peerrobots/internal/peer/envallow/envallowtest"
)

func TestInvoke_DropsForgedLoaderVariables(t *testing.T) {
	for k, v := range envallowtest.Forged {
		t.Setenv(k, v)
	}
	fr := &fakeRunner{}
	d := New(Config{Runner: fr, BlobRoot: t.TempDir()})
	if _, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "e1", Turn: 1}, "ask"); err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	if fr.gotEnv == nil {
		t.Fatal("Invoke never reached the runner")
	}
	if got := envallowtest.Leaks(fr.gotEnv); len(got) > 0 {
		t.Fatalf("spawned env carried forged variables: %v", got)
	}
}

func TestInvokeAndResume_RefuseFinalSpawnEnvError(t *testing.T) {
	for _, tc := range []struct {
		name string
		call func(*Driver, *driver.Engagement) error
		e    *driver.Engagement
	}{
		{"invoke", func(d *Driver, e *driver.Engagement) error {
			_, err := d.Invoke(context.Background(), e, "offline")
			return err
		}, &driver.Engagement{EngagementID: "final-invoke", Turn: 1}},
		{"resume", func(d *Driver, e *driver.Engagement) error {
			_, err := d.Resume(context.Background(), e, "offline")
			return err
		}, func() *driver.Engagement {
			id := "thread-final"
			return &driver.Engagement{EngagementID: "final-resume", Turn: 2, Continuation: &driver.EngagementContinuation{Kind: "thread", ID: &id}}
		}()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fr := &fakeRunner{}
			d := New(Config{Runner: fr, BlobRoot: t.TempDir()})
			d.spawnEnvFinalizer = func(_ driver.SeatID, env []string) ([]string, error) {
				return env, &driver.SecretEnvError{Seat: d.Seat(), Names: []string{"OPENAI_API_KEY"}}
			}
			var denied *driver.SecretEnvError
			if err := tc.call(d, tc.e); !errors.As(err, &denied) {
				t.Fatalf("error = %v, want SecretEnvError", err)
			}
			if fr.called {
				t.Fatal("runner was called after the final environment guard refused")
			}
		})
	}
}

func TestNew_RefusesCredentialAfterSeatEnvironmentBuilder(t *testing.T) {
	originalNames, originalSet := secretsAllowlist, secretsAllowlistSet
	secretsAllowlist = append(append([]string(nil), secretsAllowlist...), "OPENAI_API_KEY")
	secretsAllowlistSet = envallow.NewSet(secretsAllowlist...)
	t.Cleanup(func() { secretsAllowlist, secretsAllowlistSet = originalNames, originalSet })

	fr := &fakeRunner{}
	d := New(Config{Runner: fr, BlobRoot: t.TempDir(), Environ: func() []string {
		return []string{"PATH=/usr/bin", "HOME=/h", "OPENAI_API_KEY=must-not-spawn"}
	}})
	_, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "final-real", Turn: 1}, "offline")
	var denied *driver.SecretEnvError
	if !errors.As(err, &denied) {
		t.Fatalf("Invoke error = %v, want SecretEnvError", err)
	}
	if fr.called {
		t.Fatal("runner was called after New's real final environment guard refused")
	}
}

func TestSecretsAllowlist_AdmitsNoLoaderPrefix(t *testing.T) {
	for _, name := range secretsAllowlist {
		if envallowtest.LoaderPrefixed(name) {
			t.Fatalf("allowlist admits loader variable %q", name)
		}
	}
}
