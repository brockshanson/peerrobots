package claude

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

func TestExecRunner_ExitBeforeAnyOutputIsMarkedNotStarted(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skipf("sh not on PATH: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var stderrBuf bytes.Buffer
	_, err := ExecRunner{}.Run(ctx, "sh", []string{"-c", `echo "error: unknown option '--help: x'" >&2; exit 1`}, "", nil, &stderrBuf, nil)
	var notStarted *notStartedError
	if !errors.As(err, &notStarted) {
		t.Fatalf("err = %v, want a notStartedError", err)
	}
}

func TestFinishInvoke_CarriesNotStartedOnlyWhenTheRunnerSaysSo(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"not started", &notStartedError{fmt.Errorf("claude: process exited before producing any output: exit status 1")}, true},
		{"ordinary failure", fmt.Errorf("exit status 1"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := New(Config{Runner: &fakeRunner{err: tc.err}, BlobRoot: filepath.Join(t.TempDir(), "blobs")})
			env, err := d.Invoke(context.Background(), testEngagement(), "brief")
			if err != nil {
				t.Fatal(err)
			}
			if env.Error == nil || env.Error.Code != "provider_invocation_failed" {
				t.Fatalf("code changed: %+v", env.Error)
			}
			if env.Error.ProviderNotStarted != tc.want {
				t.Fatalf("ProviderNotStarted = %v, want %v", env.Error.ProviderNotStarted, tc.want)
			}
		})
	}
}
