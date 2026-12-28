package codex

import (
	"context"
	"errors"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
	"github.com/peerrobots/peerrobots/internal/peer/envelope"
)

func TestResume_ReiteratesModelAndRetainsTheInvocationFence(t *testing.T) {
	workdir := t.TempDir()
	threadID := "thread-prior-turn"
	fr := &fakeRunner{}
	d := New(Config{Runner: fr, WorkspaceWrite: true, BlobRoot: t.TempDir()})
	e := &driver.Engagement{
		EngagementID:   "resume-argv",
		Turn:           2,
		ModelRequested: "gpt-5.6-codex",
		Workdir:        &workdir,
		Continuation:   &driver.EngagementContinuation{Kind: "thread", ID: &threadID},
	}

	env, err := d.Resume(context.Background(), e, "continue the bounded task")
	if err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if env.Status != envelope.StatusSuccess {
		t.Fatalf("Resume status = %q, want success (error=%+v)", env.Status, env.Error)
	}
	if fr.gotDir != workdir {
		t.Fatalf("Resume Runner directory = %q, want engagement workdir %q", fr.gotDir, workdir)
	}
	requireSandbox(t, fr.gotArgs, "workspace-write")
	if !hasArgSequence(fr.gotArgs, "resume", threadID) {
		t.Fatalf("Resume names no thread: args = %v", fr.gotArgs)
	}
	if !hasArgPair(fr.gotArgs, "--model", "gpt-5.6-codex") {
		t.Fatalf("Resume did not re-pass the engagement model; args = %v", fr.gotArgs)
	}
	for _, pair := range [][2]string{
		{"--skip-git-repo-check", ""},
		{"--strict-config", ""},
		{"--json", ""},
		{"-c", "features.memories=false"},
		{"-c", "project_doc_max_bytes=0"},
		{"-c", "project_root_markers=[]"},
		{ignoreUserConfigFlag, ""},
	} {
		if pair[1] == "" {
			if indexOf(fr.gotArgs, pair[0]) == -1 {
				t.Fatalf("Resume args omit required %q: %v", pair[0], fr.gotArgs)
			}
			continue
		}
		if !hasArgPair(fr.gotArgs, pair[0], pair[1]) {
			t.Fatalf("Resume args omit required pair %q %q: %v", pair[0], pair[1], fr.gotArgs)
		}
	}
	if fr.gotArgs[len(fr.gotArgs)-1] != "continue the bounded task" {
		t.Fatalf("Resume message must remain the trailing positional, args = %v", fr.gotArgs)
	}
	if env.Continuation.ID == nil || *env.Continuation.ID != "t1" {
		t.Fatalf("Resume did not reuse normal response thread-id extraction: continuation = %+v", env.Continuation)
	}
}

func TestResume_PreservesPriorContinuationOnProviderFailure(t *testing.T) {
	threadID := "thread-retryable"
	fr := &fakeRunner{
		stdout: []byte(`{"type":"thread.started","thread_id":"thread-retryable"}` + "\n"),
		err:    errors.New("fixture provider failed"),
	}
	d := New(Config{Runner: fr, BlobRoot: t.TempDir()})
	e := &driver.Engagement{
		EngagementID:   "resume-failure",
		Turn:           2,
		ModelRequested: "gpt-5.6-codex",
		Continuation:   &driver.EngagementContinuation{Kind: "thread", ID: &threadID},
	}

	env, err := d.Resume(context.Background(), e, "retry later")
	if err != nil {
		t.Fatalf("Resume returned Go error: %v", err)
	}
	if env.Status != envelope.StatusError || env.Error == nil || env.Error.Code != "provider_invocation_failed" {
		t.Fatalf("Resume failure envelope = %+v, want provider_invocation_failed", env)
	}
	if env.Continuation.ID == nil || *env.Continuation.ID != threadID {
		t.Fatalf("Resume failure discarded the prior continuation: %+v", env.Continuation)
	}
}

func TestResume_MissingWorkdirPreservesPriorContinuation(t *testing.T) {
	threadID := "thread-workdir-required"
	d := New(Config{Runner: &fakeRunner{}, WorkspaceWrite: true, BlobRoot: t.TempDir()})
	e := &driver.Engagement{
		EngagementID:   "resume-workdir-failure",
		Turn:           2,
		ModelRequested: "gpt-5.6-codex",
		Continuation:   &driver.EngagementContinuation{Kind: "thread", ID: &threadID},
	}

	env, err := d.Resume(context.Background(), e, "cannot safely pick a cwd")
	if err != nil {
		t.Fatalf("Resume returned Go error: %v", err)
	}
	if env.Status != envelope.StatusError || env.Error == nil || env.Error.Code != "driver_contract_violation" {
		t.Fatalf("Resume failure envelope = %+v, want driver_contract_violation", env)
	}
	if env.Continuation.ID == nil || *env.Continuation.ID != threadID {
		t.Fatalf("Resume workspace guard discarded the prior continuation: %+v", env.Continuation)
	}
}

func TestResume_ReadOnlyUsesInvokeCWD(t *testing.T) {
	workdir := t.TempDir()
	threadID := "thread-read-only-workdir"
	fr := &fakeRunner{}
	d := New(Config{Runner: fr, BlobRoot: t.TempDir()})
	e := &driver.Engagement{
		EngagementID:   "resume-read-only-workdir",
		Turn:           2,
		ModelRequested: "gpt-5.6-codex",
		Workdir:        &workdir,
		Continuation:   &driver.EngagementContinuation{Kind: "thread", ID: &threadID},
	}

	if _, err := d.Resume(context.Background(), e, "match Invoke's read-only cwd"); err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if fr.gotDir != "" {
		t.Fatalf("Resume Runner directory = %q, want empty dir so it inherits the same process cwd as read-only Invoke", fr.gotDir)
	}
}

func TestResume_RejectsNonThreadContinuationWithDefaultModel(t *testing.T) {
	continuationID := "not-a-codex-thread"
	d := New(Config{Runner: &fakeRunner{}, BlobRoot: t.TempDir()})
	e := &driver.Engagement{
		EngagementID: "resume-non-thread-continuation",
		Turn:         2,
		Continuation: &driver.EngagementContinuation{Kind: "conversation", ID: &continuationID},
	}

	env, err := d.Resume(context.Background(), e, "do not call Codex")
	if err != nil {
		t.Fatalf("Resume returned Go error: %v", err)
	}
	if env.Status != envelope.StatusError || env.Error == nil || env.Error.Code != "driver_contract_violation" {
		t.Fatalf("Resume failure envelope = %+v, want driver_contract_violation", env)
	}
	if env.Model.Requested != DefaultModel {
		t.Fatalf("Resume contract failure model = %q, want default %q", env.Model.Requested, DefaultModel)
	}
}

func TestResume_UsesDefaultModelWhenRequestIsEmpty(t *testing.T) {
	threadID := "thread-default-model"
	fr := &fakeRunner{}
	d := New(Config{Runner: fr, BlobRoot: t.TempDir()})
	e := &driver.Engagement{
		EngagementID: "resume-default-model",
		Turn:         2,
		Continuation: &driver.EngagementContinuation{Kind: "thread", ID: &threadID},
	}

	if _, err := d.Resume(context.Background(), e, "continue with the configured default"); err != nil {
		t.Fatalf("Resume returned error: %v", err)
	}
	if !hasArgPair(fr.gotArgs, "--model", DefaultModel) {
		t.Fatalf("Resume with empty ModelRequested must pass DefaultModel %q, args = %v", DefaultModel, fr.gotArgs)
	}
}

func hasArgPair(args []string, first, second string) bool {
	for i := 0; i+1 < len(args); i++ {
		if args[i] == first && args[i+1] == second {
			return true
		}
	}
	return false
}

func hasArgSequence(args []string, want ...string) bool {
	if len(want) == 0 {
		return true
	}
	for start := 0; start+len(want) <= len(args); start++ {
		matched := true
		for offset, arg := range want {
			if args[start+offset] != arg {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}
