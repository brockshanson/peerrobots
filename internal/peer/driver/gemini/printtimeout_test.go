package gemini

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
)

func TestResolvePrintTimeout_Precedence(t *testing.T) {
	env := func(vals map[string]string) func(string) string {
		return func(k string) string { return vals[k] }
	}

	t.Run("default when nothing decides", func(t *testing.T) {
		if got := resolvePrintTimeout(context.Background(), env(nil)); got != DefaultPrintTimeout {
			t.Fatalf("want %s, got %s", DefaultPrintTimeout, got)
		}
	})

	t.Run("default is above agy's own 5m ceiling", func(t *testing.T) {
		if DefaultPrintTimeout <= 5*time.Minute {
			t.Fatalf("DefaultPrintTimeout is %s, which is not above agy's own 5m default — sample0118 reproduces", DefaultPrintTimeout)
		}
	})

	t.Run("env overrides the default", func(t *testing.T) {
		if got := resolvePrintTimeout(context.Background(), env(map[string]string{printTimeoutEnv: "90s"})); got != 90*time.Second {
			t.Fatalf("want 90s, got %s", got)
		}
	})

	t.Run("unparseable env falls back rather than failing the run", func(t *testing.T) {
		for _, bad := range []string{"soon", "-5m", "0", "300"} {
			if got := resolvePrintTimeout(context.Background(), env(map[string]string{printTimeoutEnv: bad})); got != DefaultPrintTimeout {
				t.Fatalf("%q: want the default %s, got %s", bad, DefaultPrintTimeout, got)
			}
		}
	})

	t.Run("a caller's deadline wins over both", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		got := resolvePrintTimeout(ctx, env(map[string]string{printTimeoutEnv: "30m"}))
		if got >= time.Minute || got < 50*time.Second {
			t.Fatalf("want just under 1m (margin %s), got %s", printTimeoutMargin, got)
		}
	})

	t.Run("an expired deadline still yields a launchable value", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), -time.Hour)
		defer cancel()
		if got := resolvePrintTimeout(ctx, nil); got <= 0 {
			t.Fatalf("a non-positive --print-timeout would be rejected by agy as a bad flag, got %s", got)
		}
	})
}

func TestClassifyPrintTimeout(t *testing.T) {
	applied := 7 * time.Minute

	t.Run("a clean run is never a timeout", func(t *testing.T) {
		if err := classifyPrintTimeout(context.Background(), nil, "timeout waiting for response", applied); err != nil {
			t.Fatalf("want nil for a nil runErr, got %v", err)
		}
	})

	t.Run("an unexplained failure stays unexplained", func(t *testing.T) {
		err := classifyPrintTimeout(context.Background(), errors.New("exit status 1"), "agy: command not found", applied)
		if errors.Is(err, errPrintTimeout) {
			t.Fatalf("a bare non-zero exit must not be classified as a timeout, got %v", err)
		}
	})

	t.Run("the provider's own words are enough", func(t *testing.T) {
		err := classifyPrintTimeout(context.Background(), errors.New("exit status 1"), "agy: timeout waiting for response", applied)
		if !errors.Is(err, errPrintTimeout) {
			t.Fatalf("want a print-timeout classification, got %v", err)
		}
		if !strings.Contains(err.Error(), applied.String()) {
			t.Fatalf("the classified error must carry the ceiling that was in force, got %v", err)
		}
	})

	t.Run("an exceeded context deadline is enough", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), -time.Hour)
		defer cancel()
		if err := classifyPrintTimeout(ctx, errors.New("signal: killed"), "", applied); !errors.Is(err, errPrintTimeout) {
			t.Fatalf("want a print-timeout classification when this process gave up first, got %v", err)
		}
	})

	t.Run("a nil runErr with agy's post-1.1.28 partial-output warning is still a timeout", func(t *testing.T) {
		stderr := "[agy] print timeout after 3s with turn in progress; returning partial output\n"
		err := classifyPrintTimeout(context.Background(), nil, stderr, applied)
		if !errors.Is(err, errPrintTimeout) {
			t.Fatalf("want a print-timeout classification from the stderr warning alone (runErr nil), got %v", err)
		}
		if !strings.Contains(err.Error(), applied.String()) {
			t.Fatalf("the classified error must carry the ceiling that was in force, got %v", err)
		}
	})

	t.Run("a nil runErr with unrelated stderr stays a clean success", func(t *testing.T) {
		for _, stderr := range []string{
			"",
			"timeout waiting for response",
			"deadline exceeded",
			"agy: wrote partial results to cache",
			"[agy] resuming turn after a brief network blip",
		} {
			if err := classifyPrintTimeout(context.Background(), nil, stderr, applied); err != nil {
				t.Fatalf("stderr %q: want nil for a nil runErr with no partial-output warning, got %v", stderr, err)
			}
		}
	})
}

func TestInvokePassesPrintTimeout(t *testing.T) {
	runner := &fakeRunner{stdout: []byte(`{"status":"SUCCESS","response":"ok","conversation_id":"c1"}`)}
	d := newTestDriver(Config{Runner: runner, BlobRoot: t.TempDir(), Getenv: func(string) string { return "" }})
	if _, err := d.Invoke(context.Background(), &driver.Engagement{EngagementID: "e1", Seat: "gemini", OwnScratch: true}, "hi"); err != nil {
		t.Fatalf("Invoke: %v", err)
	}
	i := slices.Index(runner.gotArgs, "--print-timeout")
	if i < 0 || i+1 >= len(runner.gotArgs) {
		t.Fatalf("--print-timeout is absent from the invocation, which is sample0118 exactly: %v", runner.gotArgs)
	}
	if runner.gotArgs[i+1] != DefaultPrintTimeout.String() {
		t.Fatalf("want --print-timeout %s, got %s", DefaultPrintTimeout, runner.gotArgs[i+1])
	}
}

func TestPrintTimeoutFailureNamesTheCeiling(t *testing.T) {
	msg := printTimeoutMessage(9*time.Minute, "context deadline exceeded", "")
	for _, want := range []string{"9m0s", printTimeoutEnv, "agy stopped after its"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the timeout message must contain %q so the caller can act on it, got: %s", want, msg)
		}
	}
	if strings.Contains(msg, "Partial response") {
		t.Errorf("an empty partialResponse must not add a partial-response clause, got: %s", msg)
	}
}

func TestPrintTimeoutMessagePreservesPartialResponse(t *testing.T) {
	msg := printTimeoutMessage(3*time.Second, "[agy] print timeout after 3s with turn in progress; returning partial output", "here is the partial answer")
	if !strings.Contains(msg, "here is the partial answer") {
		t.Errorf("want the partial response text preserved in the timeout message, got: %s", msg)
	}
}

func TestInvoke_PrintTimeoutOnExitZero_PreservesPartialResponseAndHandle(t *testing.T) {
	root := t.TempDir()
	runner := &fakeRunner{
		stdout: []byte(`{"conversation_id":"conv-timeout-1","status":"SUCCESS","response":"partial answer before the wall","usage":{"input_tokens":5,"output_tokens":1}}`),
		stderr: "[agy] print timeout after 3s with turn in progress; returning partial output\n",
		err:    nil,
	}
	d := newTestDriver(Config{Runner: runner, BlobRoot: filepath.Join(root, "blobs"), Getenv: func(string) string { return "" }})

	env, err := d.Invoke(context.Background(), testEngagement(), "ping")
	if err != nil {
		t.Fatalf("Invoke returned error: %v", err)
	}
	if env.Error == nil || env.Error.Code != "print_timeout_exceeded" {
		t.Fatalf("want print_timeout_exceeded despite the exit-0 SUCCESS envelope, got %+v", env.Error)
	}
	if env.Error.ProviderHandle == nil || *env.Error.ProviderHandle != "conv-timeout-1" {
		t.Fatalf("want the conversation id preserved as a diagnostic ProviderHandle, got %+v", env.Error.ProviderHandle)
	}
	if !strings.Contains(env.Error.Message, "partial answer before the wall") {
		t.Fatalf("want the partial response text preserved rather than discarded (PRESERVE ruling), got %q", env.Error.Message)
	}
}
