package codex

import (
	"bytes"
	"errors"
	"strings"
	"testing"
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
