package codex

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/peerrobots/peerrobots/internal/peer/driver"
)

const (
	quotaStdout = `{"type":"thread.started","thread_id":"t1"}
{"type":"turn.started"}
{"type":"error","message":"You've hit your usage limit. Upgrade to Pro, or try again at 9:56 PM."}
{"type":"turn.failed","error":{"message":"You've hit your usage limit. Upgrade to Pro, or try again at 9:56 PM."}}`

	badModelStdout = `{"type":"thread.started","thread_id":"t2"}
{"type":"item.completed","item":{"id":"item_0","type":"error","message":"Model metadata for ` + "`no-such-model-9x`" + ` not found."}}
{"type":"turn.started"}
{"type":"turn.failed","error":{"message":"The 'no-such-model-9x' model is not supported when using Codex with a ChatGPT account."}}`

	sharedStderr = "Reading additional input from stdin...\nERROR codex_models_manager::cache: failed to load models cache: missing field `base_instructions`\n"
)

func TestFailureDetail_PrefersProviderReasonOverIncidentalStderr(t *testing.T) {
	for _, tc := range []struct {
		name   string
		stdout string
		want   string
	}{
		{"quota exhaustion", quotaStdout, "try again at 9:56 PM"},
		{"invalid model slug", badModelStdout, "not supported when using Codex with a ChatGPT account"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := parseJSONLEvents([]byte(tc.stdout))
			if res.failure == "" {
				t.Fatal("parseJSONLEvents did not capture the provider's failure account")
			}
			got := failureDetail(errors.New("exit status 1"), res, bytes.NewBufferString(sharedStderr))
			if !strings.Contains(got, tc.want) {
				t.Errorf("detail does not name the real cause\n got: %s\nwant substring: %s", got, tc.want)
			}
		})
	}
}

func TestFailureDetail_DistinguishesFaultsThatShareStderr(t *testing.T) {
	err := errors.New("exit status 1")
	quota := failureDetail(err, parseJSONLEvents([]byte(quotaStdout)), bytes.NewBufferString(sharedStderr))
	badModel := failureDetail(err, parseJSONLEvents([]byte(badModelStdout)), bytes.NewBufferString(sharedStderr))
	if quota == badModel {
		t.Fatalf("two unrelated faults produced identical caller-facing detail: %s", quota)
	}
}

func TestAModelThatCodexRefusesComesWithAWayOut(t *testing.T) {
	refused := "The 'no-such-model-9x' model is not supported when using Codex with a ChatGPT account."
	const choose, startAgain = "Choose another model with `--model` or PEER_MODEL_CODEX. `codex debug models`", "so start a new job. peer's default model is " + DefaultModel
	id := "t2"
	for name, c := range map[string]struct {
		stdout, stderr string
		exit           error
		want           bool
	}{
		"refused":           {badModelStdout, "", errors.New("exit status 1"), true},
		"refused, exit 0":   {badModelStdout, "", nil, true},
		"quota":             {quotaStdout, "", errors.New("exit status 1"), false},
		"only on stderr":    {quotaStdout, refused, errors.New("exit status 1"), false},
		"stderr, no reason": {"", refused, errors.New("exit status 1"), false},
	} {
		d := New(Config{Runner: &fakeRunner{stdout: []byte(c.stdout), stderr: []byte(c.stderr), err: c.exit}, BlobRoot: t.TempDir()})
		e := &driver.Engagement{EngagementID: "refused-model", Turn: 1, ModelRequested: "no-such-model-9x"}
		first, err := d.Invoke(t.Context(), e, "hi")
		if err != nil || first.Error == nil {
			t.Fatalf("%s: %v %+v", name, err, first)
		}
		e.Turn, e.Continuation = 2, &driver.EngagementContinuation{Kind: "thread", ID: &id}
		next, err := d.Resume(t.Context(), e, "hi")
		if err != nil || next.Error == nil {
			t.Fatalf("%s: %v %+v", name, err, next)
		}
		if strings.Contains(first.Error.Message, choose) != c.want || strings.Contains(first.Error.Message, startAgain) {
			t.Errorf("%s, new job: %s", name, first.Error.Message)
		}
		if strings.Contains(next.Error.Message, startAgain) != c.want || strings.Contains(next.Error.Message, choose) {
			t.Errorf("%s, follow-up: %s", name, next.Error.Message)
		}
	}
}

func TestParseJSONLEvents_TurnFailedOutranksEarlierErrorItem(t *testing.T) {
	res := parseJSONLEvents([]byte(badModelStdout))
	if strings.Contains(res.failure, "Model metadata") {
		t.Errorf("kept the advisory item.completed error instead of the terminal turn.failed verdict: %s", res.failure)
	}
}

func TestFailureDetail_FallsBackToStderrWhenProviderSaidNothing(t *testing.T) {
	got := failureDetail(errors.New("signal: killed"), turnResult{}, bytes.NewBufferString(sharedStderr))
	if !strings.Contains(got, "models cache") {
		t.Errorf("stderr fallback lost: %s", got)
	}
}
